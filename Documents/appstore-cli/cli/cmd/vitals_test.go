package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/play"
)

type vitalsFake struct {
	status int
	paths  []string
	bodies []string
}

// usePlayReporting points newPlayClient at a fake Play Developer Reporting API.
func usePlayReporting(t *testing.T, status int) *vitalsFake {
	t.Helper()
	f := &vitalsFake{status: status}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		f.bodies = append(f.bodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		if f.status != 200 {
			w.WriteHeader(f.status)
			io.WriteString(w, `{"error":{"code":`+http.StatusText(f.status)+`,"message":"The caller does not have permission"}}`)
			return
		}
		switch {
		case r.Method == "GET":
			io.WriteString(w, `{"name":"x","freshnessInfo":{"freshnesses":[{"aggregationPeriod":"DAILY","latestEndTime":{"year":2026,"month":12,"day":10}},{"aggregationPeriod":"HOURLY","latestEndTime":{"year":2026,"month":12,"day":11}}]}}`)
		default:
			io.WriteString(w, `{"rows":[
 {"startTime":{"year":2026,"month":12,"day":8},"metrics":[{"metric":"crashRate","decimalValue":{"value":"0.0100"}},{"metric":"distinctUsers","decimalValue":{"value":"120"}}]},
 {"startTime":{"year":2026,"month":12,"day":9},"metrics":[{"metric":"crashRate","decimalValue":{"value":"0.0125"}},{"metric":"userPerceivedCrashRate","decimalValue":{"value":"0.004"}},{"metric":"distinctUsers","decimalValue":{"value":"130"}}]}]}`)
		}
	}))
	old := newPlayClient
	newPlayClient = func() (*play.Client, error) { return play.NewClientForReporting(srv.Client(), srv.URL), nil }
	t.Cleanup(func() { newPlayClient = old; srv.Close() })
	return f
}

const (
	perfJSON = `{"productData":[{"platform":"IOS","metricCategories":[
 {"identifier":"LAUNCH","metrics":[{"identifier":"timeToFirstDrawKey","unit":{"identifier":"ms"},"datasets":[{"filterCriteria":{"percentile":"percentile50","device":"all_iPhones"},"points":[{"version":"1.0","value":900},{"version":"1.1","value":850,"goal":"good"}]}]}]},
 {"identifier":"HANG","metrics":[{"identifier":"hangRate","unit":{"identifier":"s/h"},"datasets":[{"filterCriteria":{"percentile":"percentile90"},"points":[{"version":"1.1","value":1.5}]}]}]}]}]}`
	buildsJSON = `{"data":[{"id":"b-latest","type":"builds"}]}`
	sigsJSON   = `{"data":[{"attributes":{"diagnosticType":"HANGS","signature":"main thread blocked in X","weight":0.4}},{"attributes":{"diagnosticType":"HANGS","signature":"Y","weight":0.6}}]}`
)

func TestVitalsPlayAndApple(t *testing.T) {
	newFixture(t)
	f := usePlayReporting(t, 200)
	useASC(t, map[string]string{
		"GET /v1/apps/6755406345/perfPowerMetrics": perfJSON,
		"GET /v1/builds": buildsJSON,
		"GET /v1/builds/b-latest/diagnosticSignatures": sigsJSON,
	})
	// Google crash: freshness first, then a daily query ending at the freshness date
	env, code := runJSON(t, "vitals", "cabinet-doors", "--metric", "crash", "--days", "7")
	r := resultOf(t, env)
	g := r["google"].(map[string]any)
	latest := g["latest"].(map[string]any)
	if code != 0 || latest["crashRate"] != 0.0125 || g["freshness"] != "2026-12-09" || len(g["points"].([]any)) != 2 || r["apple"] != nil {
		t.Fatalf("google: %d %v %v", code, mustJSON(g), env["error"])
	}
	if len(f.paths) != 2 || f.paths[0] != "GET /v1beta1/apps/org.dallaslabs.cabinetdoors/crashRateMetricSet" || f.paths[1] != "POST /v1beta1/apps/org.dallaslabs.cabinetdoors/crashRateMetricSet:query" {
		t.Fatalf("calls: %v", f.paths)
	}
	if !strings.Contains(f.bodies[1], `"2026-`) && !strings.Contains(f.bodies[1], `"year":2026`) || !strings.Contains(f.bodies[1], "America/Los_Angeles") {
		t.Fatalf("query body: %s", f.bodies[1])
	}
	// Apple: latest points per metric and signatures sorted by weight; --metric hangs filters
	env, code = runJSON(t, "vitals", "cabinet-doors", "--store", "ios")
	a := resultOf(t, env)["apple"].(map[string]any)
	if code != 0 || len(a["metrics"].([]any)) != 2 || a["build_id"] != "b-latest" || a["diagnostic_signatures"].([]any)[0].(map[string]any)["signature"] != "Y" {
		t.Fatalf("apple: %d %v", code, mustJSON(a))
	}
	first := a["metrics"].([]any)[0].(map[string]any)
	if first["value"] != 850.0 || first["goal"] != "good" {
		t.Fatalf("the newest point must win: %v", first)
	}
	env, _ = runJSON(t, "vitals", "cabinet-doors", "--metric", "hangs")
	if am := resultOf(t, env)["apple"].(map[string]any)["metrics"].([]any); len(am) != 1 {
		t.Fatalf("hangs filter: %v", am)
	}
	// metric and store must agree
	if _, code := runJSON(t, "vitals", "cabinet-doors", "--store", "ios", "--metric", "crash"); code != 2 {
		t.Fatalf("mixed metric/store must be a usage error, got %d", code)
	}
	if _, code := runJSON(t, "vitals", "cabinet-doors", "--metric", "bogus"); code != 2 {
		t.Fatalf("unknown metric: %d", code)
	}
}

func TestVitalsFailuresAreClear(t *testing.T) {
	newFixture(t)
	// Play 403: the exact console grant, not UPSTREAM_REJECTED
	usePlayReporting(t, 403)
	env, code := runJSON(t, "vitals", "cabinet-doors", "--metric", "anr")
	if code != 5 || errCode(env) != "HUMAN_ACTION_REQUIRED" || !strings.Contains(mustJSON(env["error"]), "View app quality information") {
		t.Fatalf("403: %d %v", code, env["error"])
	}
	// Play 404 is VITALS_UNAVAILABLE
	usePlayReporting(t, 404)
	env, code = runJSON(t, "vitals", "cabinet-doors", "--metric", "crash")
	if code != 0 || resultOf(t, env)["stores"].([]any)[0].(map[string]any)["status"] != "insufficient_data" {
		t.Fatalf("404 is insufficient data, not a failure: %d %v", code, mustJSON(env))
	}
	// Apple 404 and one store failing while the other works is partial (exit 7)
	usePlayReporting(t, 200)
	useASC(t, map[string]string{"GET /v1/apps/6755406345/perfPowerMetrics": "404", "GET /v1/builds": `{"data":[]}`})
	env, code = runJSON(t, "vitals", "cabinet-doors")
	if code != 0 {
		t.Fatalf("no data on one store is not a failure: %d %v", code, env["verdict"])
	}
	stores := resultOf(t, env)["stores"].([]any)
	if stores[0].(map[string]any)["status"] != "ok" || stores[1].(map[string]any)["status"] != "insufficient_data" || stores[1].(map[string]any)["error_code"] != "VITALS_UNAVAILABLE" {
		t.Fatalf("stores: %v", stores)
	}
}
