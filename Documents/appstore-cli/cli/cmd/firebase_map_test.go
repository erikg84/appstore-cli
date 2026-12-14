package cmd

import (
	"errors"
	"github.com/dallaslabs/appctl/core/config"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dallaslabs/appctl/core/firebase"
)

type fbFake struct {
	mu       sync.Mutex
	paths    []string
	projects []string

	adcOK       bool
	noRows      bool
	zeroRow     bool
	crashFree   string
	emptyProp   bool // GA4 answers dimension-less reports with an all-zero row for a property without events
	noProps     bool
	crashStatus int
	crashBody   string
}

func useFirebase(t *testing.T) *fbFake {
	t.Helper()
	f := &fbFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		body := string(rawBody)
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, ":runReport") && f.noRows:
			io.WriteString(w, `{"metricHeaders":[{"name":"activeUsers"}],"rowCount":0}`)
		case strings.HasSuffix(r.URL.Path, ":runReport") && f.emptyProp:
			switch {
			case strings.Contains(body, "userEngagementDuration"):
				io.WriteString(w, `{"metricHeaders":[{"name":"sessions"},{"name":"userEngagementDuration"},{"name":"averageSessionDuration"},{"name":"totalRevenue"},{"name":"crashFreeUsersRate"}],"rows":[{"metricValues":[{"value":"0"},{"value":"0"},{"value":"0"},{"value":"0"},{"value":"1"}]}]}`)
			case strings.Contains(body, `"date"`):
				io.WriteString(w, `{"dimensionHeaders":[{"name":"date"}],"metricHeaders":[{"name":"activeUsers"}],"rowCount":0}`)
			default:
				io.WriteString(w, `{"metricHeaders":[{"name":"activeUsers"}],"rows":[{"metricValues":[{"value":"0"}]}]}`)
			}
		case strings.HasSuffix(r.URL.Path, ":runReport") && strings.Contains(body, "userEngagementDuration"):
			// recorded shape of the GA4 totals report (no dimensions): one row, string values, seconds
			switch {
			case f.zeroRow:
				io.WriteString(w, `{"metricHeaders":[{"name":"sessions"},{"name":"userEngagementDuration"},{"name":"averageSessionDuration"},{"name":"totalRevenue"}],"rows":[{"metricValues":[{"value":"0"},{"value":"0"},{"value":"0"},{"value":"0"}]}]}`)
			case f.crashFree != "":
				io.WriteString(w, `{"metricHeaders":[{"name":"sessions"},{"name":"userEngagementDuration"},{"name":"averageSessionDuration"},{"name":"totalRevenue"},{"name":"crashFreeUsersRate"}],"rows":[{"metricValues":[{"value":"600"},{"value":"54000"},{"value":"90"},{"value":"0"},{"value":"`+f.crashFree+`"}]}]}`)
			default:
				io.WriteString(w, `{"metricHeaders":[{"name":"sessions"},{"name":"userEngagementDuration"},{"name":"averageSessionDuration"},{"name":"totalRevenue"}],"rows":[{"metricValues":[{"value":"600"},{"value":"54000"},{"value":"90"},{"value":"5"}]}]}`)
			}
		case strings.HasSuffix(r.URL.Path, ":runReport") && strings.Contains(body, `"date"`):
			// daily report: 3 days of activity inside a 30 day window
			if f.zeroRow {
				io.WriteString(w, `{"dimensionHeaders":[{"name":"date"}],"metricHeaders":[{"name":"activeUsers"}],"rows":[{"dimensionValues":[{"value":"20261201"}],"metricValues":[{"value":"0"}]}]}`)
				return
			}
			io.WriteString(w, `{"dimensionHeaders":[{"name":"date"}],"metricHeaders":[{"name":"activeUsers"}],"rows":[{"dimensionValues":[{"value":"20261201"}],"metricValues":[{"value":"300"}]},{"dimensionValues":[{"value":"20261202"}],"metricValues":[{"value":"330"}]},{"dimensionValues":[{"value":"20261203"}],"metricValues":[{"value":"270"}]}]}`)
		case strings.HasSuffix(r.URL.Path, ":runReport") && strings.Contains(body, `"activeUsers"`):
			// 28 day unique users, no dimensions
			if f.zeroRow {
				io.WriteString(w, `{"metricHeaders":[{"name":"activeUsers"}],"rows":[{"metricValues":[{"value":"0"}]}]}`)
				return
			}
			io.WriteString(w, `{"metricHeaders":[{"name":"activeUsers"}],"rows":[{"metricValues":[{"value":"1500"}]}]}`)
		case strings.HasSuffix(r.URL.Path, ":runReport"):
			io.WriteString(w, `{"metricHeaders":[{"name":"totalRevenue"},{"name":"purchaseRevenue"},{"name":"totalAdRevenue"}],"rows":[{"metricValues":[{"value":"12.5"},{"value":"10"},{"value":"2.5"}]}]}`)
		case strings.HasSuffix(r.URL.Path, "/androidApps"):
			io.WriteString(w, `{"apps":[{"appId":"1:111:android:abc","packageName":"com.dallaslabs.venus"},{"appId":"1:111:android:def","packageName":"other.pkg"}]}`)
		case strings.HasSuffix(r.URL.Path, "/reports/topIssues"):
			if f.crashStatus != 0 {
				w.WriteHeader(f.crashStatus)
				io.WriteString(w, f.crashBody)
				return
			}
			io.WriteString(w, `{"groups":[{"issue":{"id":"i1","title":"NPE","errorType":"FATAL"},"metrics":[{"eventsCount":"4","impactedUsersCount":"3","totalUsersCount":"100"}]}]}`)
		case r.URL.Path == "/v1beta/accountSummaries" && f.noProps:
			io.WriteString(w, `{}`)
		case r.URL.Path == "/v1beta/accountSummaries":
			io.WriteString(w, `{"accountSummaries":[{"account":"accounts/1","displayName":"Dallas","propertySummaries":[{"property":"properties/424242424","displayName":"Venus - GA4"}]}]}`)
		default:
			t.Errorf("unexpected Firebase request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	oldADC := newFirebaseADCClient
	newFirebaseADCClient = func(project string) (*firebase.Client, error) {
		if !f.adcOK {
			return nil, errors.New("no adc in tests")
		}
		okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"groups":[{"issue":{"id":"i9","title":"ADC"},"metrics":[{"eventsCount":"2","impactedUsersCount":"1"}]}]}`)
		}))
		t.Cleanup(okSrv.Close)
		return firebase.NewClientWithHTTP(project, okSrv.Client(), okSrv.URL), nil
	}
	t.Cleanup(func() { newFirebaseADCClient = oldADC })
	old := newFirebaseClient
	newFirebaseClient = func(keyFile, project string) (*firebase.Client, error) {
		f.mu.Lock()
		f.projects = append(f.projects, project)
		f.mu.Unlock()
		return firebase.NewClientWithHTTP(project, srv.Client(), srv.URL), nil
	}
	t.Cleanup(func() { newFirebaseClient = old; srv.Close() })
	return f
}

// G2: every app resolves its own project and property; nothing needs the process-wide FIREBASE_PROJECT_ID.
func TestFirebasePerAppResolution(t *testing.T) {
	newFixture(t)
	t.Setenv("FIREBASE_PROJECT_ID", "")
	t.Setenv("FIREBASE_APPS_FILE", filepath.Join(t.TempDir(), "none.json"))
	f := useFirebase(t)

	// the registry knows the project of venus, but no GA4 property yet: metrics refuses with the exact fix
	env, code := runJSON(t, "firebase", "metrics", "--app", "venus")
	if code != 5 || errCode(env) != "FIREBASE_PROJECT_UNMAPPED" || !strings.Contains(mustJSON(env["error"]), "appctl project set venus --ga4-property") {
		t.Fatalf("unmapped ga4: %d %v", code, env["error"])
	}
	// crashes only need the project
	env, code = runJSON(t, "firebase", "crashes", "--app", "venus", "--days", "7")
	if code != 0 || f.projects[len(f.projects)-1] != "venuscare-49a7b" || f.paths[len(f.paths)-1] != "/v1alpha/projects/111/apps/1:111:android:abc/reports/topIssues" {
		t.Fatalf("crashes: %d %v %v %v", code, env["error"], f.projects, f.paths)
	}
	// an app without any mapping
	env, code = runJSON(t, "firebase", "crashes", "--app", "polity-now")
	if code != 5 || errCode(env) != "FIREBASE_PROJECT_UNMAPPED" {
		t.Fatalf("polity-now: %d %v", code, env["error"])
	}
	// the property comes from the saved profile; the project from the registry
	env, code = runJSON(t, "project", "set", "venus", "--ga4-property", "424242424", "--yes")
	if code != 0 {
		t.Fatalf("project set: %d %v", code, env["error"])
	}
	env, code = runJSON(t, "firebase", "metrics", "--app", "venus")
	if code != 0 || f.paths[len(f.paths)-1] != "/v1beta/properties/424242424:runReport" {
		t.Fatalf("metrics: %d %v %v", code, env["error"], f.paths)
	}
	// revenue is real GA4 data now, not a zeroed stub
	env, code = runJSON(t, "firebase", "revenue", "--app", "venus", "--period", "30d")
	r := resultOf(t, env)
	if code != 0 || r["total_usd"] != 12.5 || r["iap_usd"] != 10.0 || r["ads_usd"] != 2.5 || r["period"] != "30d" {
		t.Fatalf("revenue: %d %v %v", code, r, env["error"])
	}
	// an env override wins over the profile
	t.Setenv("APPCTL_GA4_PROPERTY_VENUS", "999999")
	runJSON(t, "firebase", "metrics", "--app", "venus")
	if f.paths[len(f.paths)-1] != "/v1beta/properties/999999:runReport" {
		t.Fatalf("env override: %v", f.paths)
	}
	// the registry rows (with a retired test app, which all-apps commands skip)
	useRetiredApp(t)
	env, code = runJSON(t, "firebase", "map")
	rows := resultOf(t, env)["apps"].([]any)
	status := map[string]string{}
	for _, x := range rows {
		m := x.(map[string]any)
		status[m["alias"].(string)], _ = m["status"].(string)
	}
	if code != 0 || status["venus"] != "mapped" || status["polity-now"] != "unmapped" || status[retiredAlias] != "" || status["quake"] != "project-only" {
		t.Fatalf("map: %v", status)
	}
	if !strings.Contains(mustJSON(env["warnings"]), "APPS_RETIRED_SKIPPED") {
		t.Fatalf("retired apps are skipped with a note: %v", env["warnings"])
	}
	// an explicit alias still reaches a retired app
	if env, _ = runJSON(t, "firebase", "map", "--app", retiredAlias); len(resultOf(t, env)["apps"].([]any)) != 1 {
		t.Fatalf("explicit retired alias: %v", mustJSON(env))
	}
	// discovery lists the property ids the service account sees
	env, code = runJSON(t, "firebase", "map", "--discover")
	if code != 0 || !strings.Contains(mustJSON(resultOf(t, env)["ga4_properties"]), "424242424") {
		t.Fatalf("discover: %d %v", code, env["error"])
	}
	// apps carries the ids for consumers
	env, _ = runJSON(t, "apps")
	if !strings.Contains(mustJSON(env["result"]), `"firebaseProject":"venuscare-49a7b"`) {
		t.Fatalf("apps lacks the firebase project: %s", mustJSON(env["result"]))
	}
}

func TestProjectSetRejectsKeysAsFirebaseIds(t *testing.T) {
	newFixture(t)
	for _, args := range [][]string{{"--firebase-project", "AIzaSyDexampleexampleexampleexample00"}, {"--ga4-property", "properties/abc"}} {
		env, code := runJSON(t, append([]string{"project", "set", "venus"}, append(args, "--yes")...)...)
		if code != 2 {
			t.Fatalf("%v: want usage error, got %d %v", args, code, env["error"])
		}
	}
}

// G2/GA4: discovery with a service account that is not a user on any property says so explicitly.
func TestFirebaseDiscoverNoPropertiesWarns(t *testing.T) {
	newFixture(t)
	t.Setenv("FIREBASE_APPS_FILE", filepath.Join(t.TempDir(), "none.json"))
	f := useFirebase(t)
	f.noProps = true
	env, code := runJSON(t, "firebase", "map", "--discover")
	if code != 0 || !strings.Contains(mustJSON(env["warnings"]), "GA4_NO_PROPERTIES") || !strings.Contains(mustJSON(env["warnings"]), "Property access management") {
		t.Fatalf("zero properties must warn: %d %v", code, mustJSON(env))
	}
}

// Retired registry apps are skipped by every all-apps command and stay reachable by alias.
func TestRetiredAppsAreSkippedInAllCommands(t *testing.T) {
	newFixture(t)
	useRetiredApp(t)
	noPublicDates(t)
	routes := map[string]string{}
	for _, a := range config.Apps {
		if a.ASCAppID != "" {
			routes["GET /v1/apps/"+a.ASCAppID+"/analyticsReportRequests"] = `{"data":[{"id":"x","attributes":{"accessType":"ONGOING"}}]}`
		}
	}
	useASC(t, routes)
	useAnalyticsFromASC(t)
	env, _ := runJSON(t, "reports", "apple", "analytics-setup", "--all")
	items := mustJSON(resultOf(t, env)["items"])
	if strings.Contains(items, `"`+retiredAlias+`"`) || !strings.Contains(mustJSON(env["warnings"]), "APPS_RETIRED_SKIPPED") {
		t.Fatalf("analytics-setup --all: %v %v", items, env["warnings"])
	}
	env, _ = runJSON(t, "apps")
	if !strings.Contains(mustJSON(env["result"]), `"retired":true`) {
		t.Fatalf("apps must show retired: %v", mustJSON(env["result"]))
	}
	// snake and kmp-demo were removed from the built-in registry (MO-19); the retired mechanism stays for future apps
	for _, alias := range []string{"snake", "kmp-demo"} {
		if _, ok := config.Apps[alias]; ok {
			t.Fatalf("%s must not be in the registry", alias)
		}
	}
}

// Crashlytics moved to the v1alpha reports API: the app id comes from the shared registry file, 403 names the role,
// a disabled API names the gcloud command.
func TestFirebaseCrashesV1alpha(t *testing.T) {
	newFixture(t)
	file := filepath.Join(t.TempDir(), "firebase-apps.json")
	os.WriteFile(file, []byte(`{"apps":{"venus":{"firebase_project":"venuscare-49a7b","android_package":"com.dallaslabs.venus","firebase_app_id_android":"1:222:android:fff"}}}`), 0o600)
	t.Setenv("FIREBASE_APPS_FILE", file)
	f := useFirebase(t)
	env, code := runJSON(t, "firebase", "crashes", "--app", "venus")
	r := resultOf(t, env)
	if code != 0 || f.paths[len(f.paths)-1] != "/v1alpha/projects/222/apps/1:222:android:fff/reports/topIssues" || r["total_crashes"] != 4.0 || r["affected_users"] != 3.0 || r["crash_free_rate"] != 0.97 {
		t.Fatalf("crashes: %d %v %v", code, mustJSON(env), f.paths)
	}
	f.crashStatus, f.crashBody = 403, `{"error":{"code":403,"message":"denied","status":"PERMISSION_DENIED"}}`
	env, code = runJSON(t, "firebase", "crashes", "--app", "venus")
	if code != 5 || errCode(env) != "HUMAN_ACTION_REQUIRED" || !strings.Contains(mustJSON(env["error"]), "roles/firebasecrashlytics.viewer") {
		t.Fatalf("403: %d %v", code, mustJSON(env["error"]))
	}
	// the service account lacks the role but gcloud application-default credentials work: fall back, with a warning
	f.adcOK = true
	env, code = runJSON(t, "firebase", "crashes", "--app", "venus")
	if code != 0 || resultOf(t, env)["total_crashes"] != 2.0 || !strings.Contains(mustJSON(env["warnings"]), "FIREBASE_CREDENTIAL_FALLBACK") {
		t.Fatalf("adc fallback: %d %v", code, mustJSON(env))
	}
	f.adcOK = false
	f.crashStatus, f.crashBody = 403, `{"error":{"code":403,"message":"Firebase Crashlytics API has not been used in project 983 before or it is disabled.","status":"PERMISSION_DENIED","details":[{"reason":"SERVICE_DISABLED","metadata":{"service":"firebasecrashlytics.googleapis.com","consumer":"projects/983"}}]}}`
	env, code = runJSON(t, "firebase", "crashes", "--app", "venus")
	if code != 5 || !strings.Contains(mustJSON(env["error"]), "gcloud services enable firebasecrashlytics.googleapis.com --project 983") {
		t.Fatalf("disabled: %d %v", code, mustJSON(env["error"]))
	}
}

// Retention is not computed by GA4 runReport: it is null with a warning, never 0.
func TestFirebaseMetricsRetentionIsNullNotZero(t *testing.T) {
	newFixture(t)
	t.Setenv("FIREBASE_APPS_FILE", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("APPCTL_GA4_PROPERTY_VENUS", "424242424")
	useFirebase(t)
	env, code := runJSON(t, "firebase", "metrics", "--app", "venus")
	r := resultOf(t, env)
	for _, k := range []string{"retention_d1", "retention_d7", "retention_d30", "crash_free_rate"} {
		v, present := r[k]
		if !present || v != nil {
			t.Fatalf("%s must be null, got %v (present=%v)", k, v, present)
		}
	}
	if code != 0 || !strings.Contains(mustJSON(env["warnings"]), "METRICS_NOT_COMPUTED") || !strings.Contains(mustJSON(r["not_computed"]), "retention_d30") {
		t.Fatalf("warning: %d %v", code, mustJSON(env))
	}
}

// GA4 "no rows" means no data, not zero users; a real 0 from a returned row stays 0.
func TestFirebaseMetricsNoRowsIsNullNotZero(t *testing.T) {
	newFixture(t)
	t.Setenv("FIREBASE_APPS_FILE", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("APPCTL_GA4_PROPERTY_VENUS", "424242424")
	f := useFirebase(t)
	f.noRows = true
	env, code := runJSON(t, "firebase", "metrics", "--app", "venus")
	r := resultOf(t, env)
	for _, k := range []string{"dau", "mau", "avg_session_duration_s", "revenue_usd", "arpu_usd"} {
		if v, present := r[k]; !present || v != nil {
			t.Fatalf("%s must be null on a report without rows, got %v (present=%v)", k, v, present)
		}
	}
	if code != 0 || r["no_data"] != true || !strings.Contains(mustJSON(env["warnings"]), "GA4_NO_DATA") {
		t.Fatalf("no rows: %d %v", code, mustJSON(env))
	}
	env, _ = runJSON(t, "firebase", "revenue", "--app", "venus")
	if resultOf(t, env)["no_data"] != true || !strings.Contains(mustJSON(env["warnings"]), "GA4_NO_DATA") {
		t.Fatalf("revenue without rows: %v", mustJSON(env))
	}
	// a returned row with real zeros stays 0 and does not warn GA4_NO_DATA
	f.noRows, f.zeroRow = false, true
	env, code = runJSON(t, "firebase", "metrics", "--app", "venus")
	r = resultOf(t, env)
	if code != 0 || r["dau"] != 0.0 || r["mau"] != 0.0 || r["revenue_usd"] != 0.0 || r["no_data"] != nil || strings.Contains(mustJSON(env["warnings"]), "GA4_NO_DATA") {
		t.Fatalf("real zero: %d %v", code, mustJSON(env))
	}
}

// Definitions: DAU is the mean of daily active users, MAU the unique users over 28 days, the session
// length is seconds per session, and crash-free is a fraction (a percentage from GA4 is normalized).
func TestFirebaseMetricsDefinitions(t *testing.T) {
	newFixture(t)
	t.Setenv("FIREBASE_APPS_FILE", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("APPCTL_GA4_PROPERTY_VENUS", "424242424")
	f := useFirebase(t)
	env, code := runJSON(t, "firebase", "metrics", "--app", "venus", "--days", "30")
	r := resultOf(t, env)
	// (300+330+270)/30 days = 30; the daily values are never summed into MAU
	if code != 0 || r["dau"] != 30.0 || r["mau"] != 1500.0 {
		t.Fatalf("dau/mau: %d %v", code, mustJSON(r))
	}
	// 54000 engagement seconds / 600 sessions = 90 seconds, not 54000 and not 54000/days
	if r["avg_session_duration_s"] != 90.0 || strings.Contains(mustJSON(env["warnings"]), "GA4_SESSION_DURATION_IMPLAUSIBLE") {
		t.Fatalf("session: %v", mustJSON(env))
	}
	if r["crash_free_rate"] != nil {
		t.Fatalf("crash_free_rate without the metric must be null: %v", r["crash_free_rate"])
	}
	f.crashFree = "0.992"
	env, _ = runJSON(t, "firebase", "metrics", "--app", "venus")
	if v := resultOf(t, env)["crash_free_rate"]; v != 0.992 {
		t.Fatalf("fraction kept as is: %v", v)
	}
	f.crashFree = "99.2"
	env, _ = runJSON(t, "firebase", "metrics", "--app", "venus")
	if v := resultOf(t, env)["crash_free_rate"]; v != 0.992 {
		t.Fatalf("percentage normalized to a fraction: %v", v)
	}
}

// A property that never received an event still answers dimension-less reports with one row of zeros
// (and crash-free 1): that is "no data", not 0 users and 100% crash-free.
func TestFirebaseMetricsEmptyPropertyIsNoData(t *testing.T) {
	newFixture(t)
	t.Setenv("FIREBASE_APPS_FILE", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("APPCTL_GA4_PROPERTY_VENUS", "424242424")
	f := useFirebase(t)
	f.emptyProp = true
	env, _ := runJSON(t, "firebase", "metrics", "--app", "venus")
	r := resultOf(t, env)
	for _, k := range []string{"dau", "mau", "avg_session_duration_s", "crash_free_rate", "revenue_usd"} {
		if v, present := r[k]; !present || v != nil {
			t.Fatalf("%s must be null for an empty property, got %v", k, v)
		}
	}
	if r["no_data"] != true || !strings.Contains(mustJSON(env["warnings"]), "GA4_NO_DATA") {
		t.Fatalf("empty property: %v", mustJSON(env))
	}
}
