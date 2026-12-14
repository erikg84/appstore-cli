package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dallaslabs/appctl/core/firebase"
)

type fbFake struct {
	mu       sync.Mutex
	paths    []string
	projects []string
}

func useFirebase(t *testing.T) *fbFake {
	t.Helper()
	f := &fbFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, ":runReport"):
			io.WriteString(w, `{"metricHeaders":[{"name":"totalRevenue"},{"name":"purchaseRevenue"},{"name":"totalAdRevenue"}],"rows":[{"metricValues":[{"value":"12.5"},{"value":"10"},{"value":"2.5"}]}]}`)
		case strings.HasSuffix(r.URL.Path, ":queryCrashlytics"):
			io.WriteString(w, `{"issues":[{"issueId":"i1","title":"NPE","events":{"count":"4","affectedUsers":"3"}}]}`)
		case r.URL.Path == "/v1beta/accountSummaries":
			io.WriteString(w, `{"accountSummaries":[{"account":"accounts/1","displayName":"Dallas","propertySummaries":[{"property":"properties/424242424","displayName":"Venus - GA4"}]}]}`)
		default:
			t.Errorf("unexpected Firebase request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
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
	f := useFirebase(t)

	// the registry knows the project of venus, but no GA4 property yet: metrics refuses with the exact fix
	env, code := runJSON(t, "firebase", "metrics", "--app", "venus")
	if code != 5 || errCode(env) != "FIREBASE_PROJECT_UNMAPPED" || !strings.Contains(mustJSON(env["error"]), "appctl project set venus --ga4-property") {
		t.Fatalf("unmapped ga4: %d %v", code, env["error"])
	}
	// crashes only need the project
	env, code = runJSON(t, "firebase", "crashes", "--app", "venus", "--days", "7")
	if code != 0 || f.projects[len(f.projects)-1] != "venuscare-49a7b" || f.paths[len(f.paths)-1] != "/v1beta/projects/venuscare-49a7b:queryCrashlytics" {
		t.Fatalf("crashes: %d %v %v %v", code, env["error"], f.projects, f.paths)
	}
	// an app without any mapping
	env, code = runJSON(t, "firebase", "crashes", "--app", "snake")
	if code != 5 || errCode(env) != "FIREBASE_PROJECT_UNMAPPED" {
		t.Fatalf("snake: %d %v", code, env["error"])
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
	// the registry rows
	env, code = runJSON(t, "firebase", "map")
	rows := resultOf(t, env)["apps"].([]any)
	status := map[string]string{}
	for _, x := range rows {
		m := x.(map[string]any)
		status[m["alias"].(string)], _ = m["status"].(string)
	}
	if code != 0 || status["venus"] != "mapped" || status["snake"] != "unmapped" || status["quake"] != "project-only" {
		t.Fatalf("map: %v", status)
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
