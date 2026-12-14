package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dallaslabs/appctl/core/asc"
)

func useAnalyticsFromASC(t *testing.T) {
	t.Helper()
	old := newAnalyticsClient
	newAnalyticsClient = func() *asc.Client { return newASCClient() }
	t.Cleanup(func() { newAnalyticsClient = old })
}

func forbiddenAPIError() error { return &asc.APIError{Method: "GET", Path: "/v1/x", Status: 403} }

func analyticsRoutes() map[string]string {
	return map[string]string{
		"GET /v1/apps/6755406345/analyticsReportRequests": `{"data":[{"id":"rq1","attributes":{"accessType":"ONGOING"}}]}`,
		"GET /v1/analyticsReportRequests/rq1/reports":     `{"data":[{"id":"r1","attributes":{"name":"App Downloads Standard","category":"COMMERCE"}},{"id":"r2","attributes":{"name":"App Sessions Standard","category":"APP_USAGE"}}]}`,
		"GET /v1/analyticsReports/r1/instances":           `{"data":[{"id":"i1","attributes":{"granularity":"DAILY","processingDate":"2026-12-10"}},{"id":"i2","attributes":{"granularity":"DAILY","processingDate":"2026-12-11"}}]}`,
		"GET /v1/analyticsReportInstances/i2/segments":    `{"data":[]}`,
	}
}

func TestAnalyticsReadNeverCreates(t *testing.T) {
	newFixture(t)
	rec := useASC(t, analyticsRoutes())
	useAnalyticsFromASC(t)
	env, code := runJSON(t, "reports", "apple", "analytics", "cabinet-doors")
	r := resultOf(t, env)
	if code != 0 || len(r["reports"].([]any)) != 2 || len(r["requests"].([]any)) != 1 {
		t.Fatalf("listing: %d %v", code, mustJSON(env))
	}
	env, code = runJSON(t, "reports", "apple", "analytics", "cabinet-doors", "--report", "downloads")
	r = resultOf(t, env)
	if code != 0 || r["instance"].(map[string]any)["id"] != "i2" {
		t.Fatalf("newest instance: %d %v", code, mustJSON(env))
	}
	if m := rec.mutations(); len(m) != 0 {
		t.Fatalf("the read path must never write: %v", m)
	}
	// no ONGOING request: HUMAN_ACTION_REQUIRED, still no POST
	rec = useASC(t, map[string]string{"GET /v1/apps/6755406345/analyticsReportRequests": `{"data":[]}`})
	useAnalyticsFromASC(t)
	env, code = runJSON(t, "reports", "apple", "analytics", "cabinet-doors")
	if code != 5 || errCode(env) != "HUMAN_ACTION_REQUIRED" || !strings.Contains(mustJSON(env), "analytics-setup") {
		t.Fatalf("no request: %d %v", code, mustJSON(env))
	}
	if m := rec.mutations(); len(m) != 0 {
		t.Fatalf("no POST: %v", m)
	}
}

func TestAnalyticsMissingAdminRole(t *testing.T) {
	newFixture(t)
	useASC(t, map[string]string{"GET /v1/apps/6755406345/analyticsReportRequests": "404"})
	useAnalyticsFromASC(t)
	// a 403 from Apple is mapped to the role step
	err := analyticsErr(forbiddenAPIError())
	if !strings.Contains(err.Error(), "Admin role") {
		t.Fatalf("role: %v", err)
	}
}

func TestAnalyticsSetupIsIdempotentAndGated(t *testing.T) {
	newFixture(t)
	routes := map[string]string{
		"GET /v1/apps/6755406345/analyticsReportRequests": `{"data":[]}`,
		"POST /v1/analyticsReportRequests":                `{"data":{"id":"rqNEW","type":"analyticsReportRequests"}}`,
	}
	rec := useASC(t, routes)
	useAnalyticsFromASC(t)
	// dry run: lists, never creates
	env, code := runJSON(t, "reports", "apple", "analytics-setup", "cabinet-doors")
	it := resultOf(t, env)["items"].([]any)[0].(map[string]any)
	if it["status"] != "would_create" {
		t.Fatalf("dry run: %d %v", code, mustJSON(env))
	}
	if m := rec.mutations(); len(m) != 0 {
		t.Fatalf("dry run created: %v", m)
	}
	// --yes creates once
	env, code = runJSON(t, "reports", "apple", "analytics-setup", "cabinet-doors", "--yes")
	it = resultOf(t, env)["items"].([]any)[0].(map[string]any)
	if code != 0 || it["status"] != "created" || it["request_id"] != "rqNEW" {
		t.Fatalf("create: %d %v", code, mustJSON(env))
	}
	// existing ONGOING request: reported, never duplicated
	rec = useASC(t, map[string]string{"GET /v1/apps/6755406345/analyticsReportRequests": `{"data":[{"id":"rqOLD","attributes":{"accessType":"ONGOING"}}]}`})
	useAnalyticsFromASC(t)
	env, code = runJSON(t, "reports", "apple", "analytics-setup", "cabinet-doors", "--yes")
	it = resultOf(t, env)["items"].([]any)[0].(map[string]any)
	if code != 0 || it["status"] != "exists" || it["request_id"] != "rqOLD" {
		t.Fatalf("idempotent: %d %v", code, mustJSON(env))
	}
	if m := rec.mutations(); len(m) != 0 {
		t.Fatalf("duplicate created: %v", m)
	}
	if _, code := runJSON(t, "reports", "apple", "analytics-setup"); code != 2 {
		t.Fatalf("usage: %d", code)
	}
}

// G13: history backfill pages the instances, de-duplicates by id, filters by --since, caps by --instances, and
// reports one broken instance without losing the others.
func TestAnalyticsHistoryBackfill(t *testing.T) {
	newFixture(t)
	var srv *httptest.Server
	var mu sync.Mutex
	var methods []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/apps/6755406345/analyticsReportRequests":
			io.WriteString(w, `{"data":[{"id":"rq1","attributes":{"accessType":"ONGOING"}}]}`)
		case r.URL.Path == "/v1/analyticsReportRequests/rq1/reports":
			io.WriteString(w, `{"data":[{"id":"r1","attributes":{"name":"App Downloads Standard","category":"COMMERCE"}}]}`)
		case r.URL.Path == "/v1/analyticsReports/r1/instances":
			if r.URL.Query().Get("cursor") == "" {
				io.WriteString(w, `{"data":[{"id":"i3","attributes":{"granularity":"DAILY","processingDate":"2026-12-03"}},{"id":"i2","attributes":{"granularity":"DAILY","processingDate":"2026-12-02"}}],"links":{"next":"`+srv.URL+`/v1/analyticsReports/r1/instances?cursor=p2"}}`)
			} else {
				io.WriteString(w, `{"data":[{"id":"i2","attributes":{"granularity":"DAILY","processingDate":"2026-12-02"}},{"id":"i1","attributes":{"granularity":"DAILY","processingDate":"2026-11-20"}}],"links":{}}`)
			}
		case strings.HasPrefix(r.URL.Path, "/v1/analyticsReportInstances/") && strings.HasSuffix(r.URL.Path, "/segments"):
			id := strings.Split(r.URL.Path, "/")[3]
			io.WriteString(w, `{"data":[{"attributes":{"url":"`+srv.URL+`/seg/`+id+`"}}]}`)
		case strings.HasPrefix(r.URL.Path, "/seg/"):
			if strings.HasSuffix(r.URL.Path, "i2") {
				w.WriteHeader(500)
				io.WriteString(w, "boom")
				return
			}
			io.WriteString(w, "Date,Counts\n2026-12-01,5\n2026-12-01,6\n")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	key := writeTestKey(t)
	old := newAnalyticsClient
	newAnalyticsClient = func() *asc.Client { return asc.NewClientWithBaseURL("K", "I", key, srv.URL) }
	defer func() { newAnalyticsClient = old }()

	env, code := runJSON(t, "reports", "apple", "analytics", "cabinet-doors", "--report", "downloads", "--since", "2026-12-01", "--limit", "0")
	r := resultOf(t, env)
	hist := r["history"].([]any)
	// i3 and i2 match --since (i2 only once despite both pages); i1 is older
	if len(hist) != 2 || len(r["instances"].([]any)) != 2 {
		t.Fatalf("history: %d %v", code, mustJSON(env))
	}
	first := hist[0].(map[string]any)
	if first["instance"].(map[string]any)["id"] != "i3" || first["row_count"] != 2.0 || first["segments"] != 1.0 {
		t.Fatalf("newest first: %v", first)
	}
	if hist[1].(map[string]any)["error"] == nil || code != 7 {
		t.Fatalf("a broken instance is reported and partial: %d %v", code, hist[1])
	}
	env, code = runJSON(t, "reports", "apple", "analytics", "cabinet-doors", "--report", "downloads", "--instances", "1")
	hist = resultOf(t, env)["history"].([]any)
	if code != 0 || len(hist) != 1 || hist[0].(map[string]any)["instance"].(map[string]any)["id"] != "i3" {
		t.Fatalf("--instances: %d %v", code, mustJSON(env))
	}
	for _, m := range methods {
		if m != "GET" {
			t.Fatalf("history is read-only: %v", methods)
		}
	}
	if _, code := runJSON(t, "reports", "apple", "analytics", "cabinet-doors", "--report", "downloads", "--since", "12/01"); code != 2 {
		t.Fatalf("bad since: %d", code)
	}
	if _, code := runJSON(t, "reports", "apple", "analytics", "cabinet-doors", "--report", "downloads", "--granularity", "HOURLY"); code != 2 {
		t.Fatalf("bad granularity: %d", code)
	}
}
