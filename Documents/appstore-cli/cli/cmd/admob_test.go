package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/admob"
)

func fakeAdMob(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/accounts":
			io.WriteString(w, `{"account":[{"name":"accounts/pub-1","publisherId":"pub-1","currencyCode":"USD","reportingTimeZone":"America/Los_Angeles"}]}`)
		case r.URL.Path == "/v1/accounts/pub-1/apps":
			io.WriteString(w, `{"apps":[{"appId":"ca-app-pub-1~10","platform":"ANDROID","linkedAppInfo":{"appStoreId":"org.dallaslabs.cabinetdoors","displayName":"Cabinet Doors"}},{"appId":"ca-app-pub-1~11","platform":"IOS","manualAppInfo":{"displayName":"Unlinked"}}]}`)
		case strings.HasSuffix(r.URL.Path, "networkReport:generate") || strings.HasSuffix(r.URL.Path, "mediationReport:generate"):
			io.WriteString(w, `[{"header":{"localizationSettings":{"currencyCode":"USD"}}},
			{"row":{"dimensionValues":{"APP":{"value":"ca-app-pub-1~10","displayLabel":"Cabinet Doors"}},"metricValues":{"ESTIMATED_EARNINGS":{"microsValue":"12500000"},"IMPRESSIONS":{"integerValue":"900"},"MATCH_RATE":{"doubleValue":0.8}}}},
			{"row":{"dimensionValues":{"APP":{"value":"ca-app-pub-1~11"}},"metricValues":{"ESTIMATED_EARNINGS":{"microsValue":"1000000"},"IMPRESSIONS":{"integerValue":"10"}}}},
			{"footer":{"matchingRowCount":"2"}}]`)
		default:
			t.Errorf("unexpected AdMob request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	old := newAdMobClient
	newAdMobClient = func(ctx context.Context) (*admob.Client, error) {
		return admob.NewClientWithHTTP(srv.Client(), srv.URL+"/v1"), nil
	}
	t.Cleanup(func() { newAdMobClient = old; srv.Close() })
}

func TestAdMobAppsAndReports(t *testing.T) {
	newFixture(t)
	fakeAdMob(t)
	env, code := runJSON(t, "admob", "apps")
	apps := resultOf(t, env)["apps"].([]any)
	if code != 0 || apps[0].(map[string]any)["alias"] != "cabinet-doors" || apps[1].(map[string]any)["registered"] != false {
		t.Fatalf("apps: %d %v", code, mustJSON(env))
	}
	env, code = runJSON(t, "admob", "report", "--app", "cabinet-doors", "--period", "30d")
	r := resultOf(t, env)
	rows := r["rows"].([]any)
	if code != 0 || len(rows) != 1 || r["totals"].(map[string]any)["ESTIMATED_EARNINGS"] != 12.5 || r["totals"].(map[string]any)["IMPRESSIONS"] != 900.0 {
		t.Fatalf("report: %d %v", code, mustJSON(env))
	}
	// apps without a registry alias are never dropped from the report: their earnings are rows and are summed apart
	env, code = runJSON(t, "admob", "report", "--period", "30d")
	r = resultOf(t, env)
	if code != 0 || len(r["rows"].([]any)) != 2 || r["unregistered_earnings"] != 1.0 || r["registered_earnings"] != 12.5 || r["unregistered_apps"] != 1.0 || r["totals"].(map[string]any)["ESTIMATED_EARNINGS"] != 13.5 {
		t.Fatalf("unregistered apps must be included: %d %v", code, mustJSON(env))
	}
	un := r["rows"].([]any)[1].(map[string]any)
	if un["registered"] != false || un["app_name"] != "Unlinked" || un["alias"] != nil {
		t.Fatalf("unregistered row: %v", un)
	}
	env, code = runJSON(t, "admob", "mediation", "--period", "7d")
	if code != 0 || len(resultOf(t, env)["rows"].([]any)) != 2 {
		t.Fatalf("mediation: %d %v", code, mustJSON(env))
	}
	if _, code := runJSON(t, "admob", "report", "--period", "0d"); code != 2 {
		t.Fatalf("period: %d", code)
	}
}

func TestAdMobWithoutCredentialsIsHumanAction(t *testing.T) {
	newFixture(t)
	dir := t.TempDir()
	t.Setenv("ADMOB_TOKEN_FILE", filepath.Join(dir, "none.json"))
	t.Setenv("ADMOB_CLIENT_FILE", "")
	t.Setenv("ADMOB_CLIENT_ID", "")
	env, code := runJSON(t, "admob", "apps")
	if code != 5 || errCode(env) != "HUMAN_ACTION_REQUIRED" || !strings.Contains(mustJSON(env["error"]), "ADMOB_CLIENT_FILE") {
		t.Fatalf("no client: %d %v", code, mustJSON(env["error"]))
	}
	old := loadAdMobConfig
	loadAdMobConfig = func() (admob.ClientConfig, error) {
		return admob.ClientConfig{ClientID: "id", TokenURL: "http://127.0.0.1:1"}, nil
	}
	t.Cleanup(func() { loadAdMobConfig = old })
	env, code = runJSON(t, "admob", "report")
	if code != 5 || errCode(env) != "HUMAN_ACTION_REQUIRED" || !strings.Contains(mustJSON(env["error"]), "appctl admob login") {
		t.Fatalf("no token: %d %v", code, mustJSON(env["error"]))
	}
}

func TestAdMobLoginPrintsURLAndStoresOnlyARefreshToken(t *testing.T) {
	newFixture(t)
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "admob-token.json")
	t.Setenv("ADMOB_TOKEN_FILE", tokenFile)
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("code") != "the-code" || r.Form.Get("code_verifier") == "" || !strings.HasPrefix(r.Form.Get("redirect_uri"), "http://127.0.0.1:") {
			t.Errorf("exchange form: %v", r.Form)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"a","refresh_token":"r-token","token_type":"Bearer","expires_in":3600}`)
	}))
	defer tok.Close()
	old := loadAdMobConfig
	loadAdMobConfig = func() (admob.ClientConfig, error) {
		return admob.ClientConfig{ClientID: "cid", ClientSecret: "x", AuthURL: "https://accounts.example/auth", TokenURL: tok.URL}, nil
	}
	t.Cleanup(func() { loadAdMobConfig = old })
	env, code := runJSON(t, "admob", "login", "--no-wait")
	r := resultOf(t, env)
	u, _ := r["authorization_url"].(string)
	if code != 0 || r["state"] != "pending" || !strings.Contains(u, "scope=https%3A%2F%2Fwww.googleapis.com%2Fauth%2Fadmob.readonly") || !strings.Contains(u, "code_challenge_method=S256") {
		t.Fatalf("login url: %d %v", code, mustJSON(env))
	}
	env, code = runJSON(t, "admob", "login", "--code", "http://127.0.0.1:1/?state=s&code=the-code")
	if code != 0 || resultOf(t, env)["state"] != "authorized" {
		t.Fatalf("code: %d %v", code, mustJSON(env))
	}
	if strings.Contains(mustJSON(env), "r-token") {
		t.Fatal("the refresh token must never be printed")
	}
	st, err := os.Stat(tokenFile)
	if err != nil || st.Mode().Perm() != 0o600 || !admob.HasToken() {
		t.Fatalf("token file: %v %v", err, st)
	}
	if _, err := os.Stat(tokenFile + ".pending"); err == nil {
		t.Fatal("the pending PKCE file must be removed")
	}
}
