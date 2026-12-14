package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/asc"
)

// fakeAppleInstalls serves an analytics request with the download and installation/deletion reports; instances maps a
// report id to its instance list JSON and segments maps an instance id to its tab-separated body.
func fakeAppleInstalls(t *testing.T, instances map[string]string, segments map[string]string) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("installs is read-only: %s %s", r.Method, r.URL.Path)
		}
		p := r.URL.Path
		switch {
		case p == "/v1/apps/6755406345/analyticsReportRequests":
			io.WriteString(w, `{"data":[{"id":"rq1","attributes":{"accessType":"ONGOING"}}]}`)
		case p == "/v1/analyticsReportRequests/rq1/reports":
			name := r.URL.Query().Get("filter[name]")
			id := map[string]string{asc.ReportAppDownloads: "rdl", asc.ReportInstallationDeletion: "rdel"}[name]
			io.WriteString(w, `{"data":[{"id":"`+id+`","attributes":{"name":"`+name+`"}}]}`)
		case strings.HasPrefix(p, "/v1/analyticsReports/") && strings.HasSuffix(p, "/instances"):
			body, ok := instances[strings.Split(p, "/")[3]]
			if !ok {
				body = `{"data":[]}`
			}
			io.WriteString(w, body)
		case strings.HasPrefix(p, "/v1/analyticsReportInstances/"):
			id := strings.Split(p, "/")[3]
			io.WriteString(w, `{"data":[{"attributes":{"url":"`+srv.URL+`/seg/`+id+`"}}]}`)
		case strings.HasPrefix(p, "/seg/"):
			io.WriteString(w, segments[strings.TrimPrefix(p, "/seg/")])
		default:
			t.Errorf("unexpected %s", p)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	key := writeTestKey(t)
	old := newAnalyticsClient
	newAnalyticsClient = func() *asc.Client { return asc.NewClientWithBaseURL("K", "I", key, srv.URL) }
	t.Cleanup(func() { newAnalyticsClient = old })
}

func warningCodes(env map[string]any) []string {
	var out []string
	ws, _ := env["warnings"].([]any)
	for _, w := range ws {
		if m, ok := w.(map[string]any); ok {
			out = append(out, m["code"].(string))
		}
	}
	return out
}

// MO-41: an app whose Apple analytics have no rows yields no iOS row (IOS_INSTALLS_NO_DATA), never a row of zeros with
// an empty date; real rows carry null for what Apple does not report.
func TestInstallsIOSNoDataIsNoRowNotZeros(t *testing.T) {
	newFixture(t)
	fakeAppleInstalls(t, nil, nil)
	env, code := runJSON(t, "installs", "cabinet-doors", "202612", "--store", "ios")
	rows, _ := env["result"].([]any)
	if code != 0 || rows == nil || len(rows) != 0 || !strings.Contains(strings.Join(warningCodes(env), ","), "IOS_INSTALLS_NO_DATA") {
		t.Fatalf("no data: %d %v", code, mustJSON(env))
	}

	newFixture(t)
	fakeAppleInstalls(t,
		map[string]string{
			"rdl":  `{"data":[{"id":"i1","attributes":{"granularity":"DAILY","processingDate":"2026-12-13"}},{"id":"i0","attributes":{"granularity":"DAILY","processingDate":"2026-10-01"}}]}`,
			"rdel": `{"data":[{"id":"j1","attributes":{"granularity":"DAILY","processingDate":"2026-12-13"}}]}`,
		},
		map[string]string{
			"i1": "Date\tDownload Type\tTerritory\tCounts\n2026-12-11\tFirst-time download\tUS\t2\n2026-12-12\tAuto-update\tUS\t5\n",
			"j1": "Date\tEvent\tDownload Type\tTerritory\tCounts\n2026-12-12\tDelete\t\tUS\t1\n",
		})
	env, code = runJSON(t, "installs", "cabinet-doors", "202612", "--store", "ios")
	js := mustJSON(env["result"])
	if code != 0 || len(warningCodes(env)) != 0 ||
		js != `[{"activeDevices":null,"app":"cabinet-doors","date":"2026-12-11","dimValue":"","dimension":"","installs":2,"source":"ios","uninstalls":null},{"activeDevices":null,"app":"cabinet-doors","date":"2026-12-12","dimValue":"","dimension":"","installs":0,"source":"ios","uninstalls":1}]` {
		t.Fatalf("rows: %d %v", code, mustJSON(env))
	}
	for _, r := range env["result"].([]any) {
		if r.(map[string]any)["date"] == "" {
			t.Fatalf("empty date row: %v", js)
		}
	}
}
