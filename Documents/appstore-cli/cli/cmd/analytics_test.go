package cmd

import (
	"strings"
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
