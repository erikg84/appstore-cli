package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/play"
)

func noPublicDates(t *testing.T) {
	t.Helper()
	oa, op := appleRelease, playUpdatedOn
	appleRelease = func(id, c string) (string, string, error) { return "2.0", "2026-12-12T10:00:00Z", nil }
	playUpdatedOn = func(pkg string) (string, error) { return "2026-12-11", nil }
	t.Cleanup(func() { appleRelease, playUpdatedOn = oa, op })
}

// G10: an app outside the registry is checked by package / bundle id.
func TestPublishedByPackageAndBundleID(t *testing.T) {
	newFixture(t)
	noPublicDates(t)
	rec := useASC(t, map[string]string{
		"GET /v1/apps":                      `{"data":[{"id":"777","attributes":{"name":"Pillbox","bundleId":"org.example.pillbox"}}]}`,
		"GET /v1/apps/777/appStoreVersions": `{"data":[{"id":"v1","attributes":{"platform":"IOS","versionString":"2.0","appStoreState":"READY_FOR_SALE"}}]}`,
	})
	_ = rec
	usePlay(t, `{"tracks":[{"track":"production","releases":[{"name":"2.0","status":"completed","versionCodes":["9"]}]}]}`, "")
	env, code := runJSON(t, "published", "--package", "org.example.pillbox", "--bundle-id", "org.example.pillbox")
	rows := env["result"].([]any)
	if code != 0 || len(rows) != 2 {
		t.Fatalf("rows: %d %v %v", code, mustJSON(rows), env["error"])
	}
	for _, r := range rows {
		m := r.(map[string]any)
		if m["app"] != "org.example.pillbox" || m["version"] != "2.0" {
			t.Fatalf("row: %v", m)
		}
	}
	// a bundle id the account does not have is a row with a note, not an error
	useASC(t, map[string]string{"GET /v1/apps": `{"data":[]}`})
	env, code = runJSON(t, "published", "--bundle-id", "org.example.nothing")
	if code != 0 || !strings.Contains(mustJSON(env["result"]), "no app with this bundle id") {
		t.Fatalf("unknown bundle: %d %v", code, mustJSON(env["result"]))
	}
	// alias and ids are mutually exclusive
	if _, code := runJSON(t, "published", "venus", "--package", "x.y.z"); code != 2 {
		t.Fatalf("alias with --package: %d", code)
	}
}

func TestAppsDiscover(t *testing.T) {
	newFixture(t)
	useASC(t, map[string]string{
		"GET /v1/apps": `{"data":[{"id":"6755406345","attributes":{"name":"Cabinet Doors Calculator","bundleId":"org.dallaslabs.cabinetdoors"}},{"id":"999","attributes":{"name":"Pillbox","bundleId":"org.example.pillbox"}}],"links":{}}`,
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1beta1/apps:search" {
			t.Errorf("unexpected %s", r.URL.Path)
		}
		io.WriteString(w, `{"apps":[{"packageName":"org.dallaslabs.cabinetdoors","displayName":"Cabinet Doors"},{"packageName":"org.example.abraca","displayName":"AbracaFlash"}]}`)
	}))
	defer srv.Close()
	old := newPlayClient
	newPlayClient = func() (*play.Client, error) { return play.NewClientForReporting(srv.Client(), srv.URL), nil }
	defer func() { newPlayClient = old }()
	env, code := runJSON(t, "apps", "discover")
	r := resultOf(t, env)
	if code != 0 || r["registered"] != 2.0 || r["unregistered"] != 2.0 {
		t.Fatalf("discover: %d %v %v", code, mustJSON(r), env["error"])
	}
	apps := r["apps"].([]any)
	first := apps[0].(map[string]any)
	if first["registered"] != false {
		t.Fatalf("unregistered apps come first: %v", mustJSON(apps))
	}
	if !strings.Contains(mustJSON(r["notes"]), "no API lists every app") {
		t.Fatalf("the Play limitation must be stated: %v", r["notes"])
	}
	if !strings.Contains(mustJSON(apps), `"alias":"cabinet-doors"`) {
		t.Fatalf("alias mapping: %v", mustJSON(apps))
	}
	// one store failing is partial
	useASC(t, map[string]string{"GET /v1/apps": "404"})
	env, code = runJSON(t, "apps", "discover")
	if code != 7 {
		t.Fatalf("partial: %d %v", code, env["error"])
	}
}
