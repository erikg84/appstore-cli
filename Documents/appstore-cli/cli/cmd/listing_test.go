package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	androidpublisher "google.golang.org/api/androidpublisher/v3"
	"google.golang.org/api/option"

	"github.com/dallaslabs/appctl/core/play"
)

func usePlayListing(t *testing.T) *[]string {
	t.Helper()
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case r.Method == "POST" && strings.HasSuffix(p, "/edits"):
			io.WriteString(w, `{"id":"e1"}`)
		case r.Method == "DELETE":
			w.WriteHeader(204)
		case strings.HasSuffix(p, "/details"):
			io.WriteString(w, `{"defaultLanguage":"en-US","contactWebsite":"https://example.org","contactEmail":"a@example.org"}`)
		case strings.HasSuffix(p, "/listings"):
			io.WriteString(w, `{"listings":[{"language":"en-US","title":"Cabinet Doors","shortDescription":"short","fullDescription":"full"},{"language":"es-419","title":"Puertas","shortDescription":"corto","fullDescription":"largo"}]}`)
		case strings.Contains(p, "/listings/") && strings.Count(p, "/") > 6:
			if strings.HasSuffix(p, "/listings/en-US/phoneScreenshots") {
				io.WriteString(w, `{"images":[{"id":"1","url":"https://img/1"},{"id":"2","url":"https://img/2"}]}`)
			} else {
				io.WriteString(w, `{}`)
			}
		default:
			t.Errorf("unexpected Play request %s %s", r.Method, p)
			w.WriteHeader(404)
		}
	}))
	svc, err := androidpublisher.NewService(context.Background(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	old := newPlayClient
	newPlayClient = func() (*play.Client, error) { return play.NewClientForService(svc), nil }
	t.Cleanup(func() { newPlayClient = old; srv.Close() })
	return &calls
}

func listingASCRoutes() map[string]string {
	return map[string]string{
		"GET /v1/apps/6755406345/appInfos":                          `{"data":[{"id":"ai1","attributes":{"appStoreState":"READY_FOR_SALE"},"relationships":{"primaryCategory":{"data":{"id":"UTILITIES"}},"secondaryCategory":{"data":null}}}]}`,
		"GET /v1/appInfos/ai1/appInfoLocalizations":                 `{"data":[{"attributes":{"locale":"en-US","name":"Cabinet Doors","subtitle":"Calc","privacyPolicyUrl":"https://example.org/privacy"}},{"attributes":{"locale":"es-MX","name":"Puertas"}}]}`,
		"GET /v1/apps/6755406345/appStoreVersions":                  `{"data":[{"id":"v2","attributes":{"platform":"IOS","versionString":"5.0.1","appStoreState":"READY_FOR_SALE"}},{"id":"v3","attributes":{"platform":"IOS","versionString":"5.1.0","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`,
		"GET /v1/appStoreVersions/v3/appStoreVersionLocalizations":  `{"data":[{"id":"l1","attributes":{"locale":"en-US","description":"desc","keywords":"a,b","whatsNew":"new","supportUrl":"https://example.org/s"}},{"id":"l2","attributes":{"locale":"es-MX","description":"d2"}}]}`,
		"GET /v1/appStoreVersionLocalizations/l1/appScreenshotSets": `{"data":[{"attributes":{"screenshotDisplayType":"APP_IPHONE_67"},"relationships":{"appScreenshots":{"data":[{"id":"s1"},{"id":"s2"},{"id":"s3"}]}}}]}`,
		"GET /v1/appStoreVersionLocalizations/l2/appScreenshotSets": `{"data":[]}`,
	}
}

func TestListingShowBothStores(t *testing.T) {
	newFixture(t)
	calls := usePlayListing(t)
	useASC(t, listingASCRoutes())
	env, code := runJSON(t, "listing", "show", "cabinet-doors")
	r := resultOf(t, env)
	g, a := r["google"].(map[string]any), r["apple"].(map[string]any)
	if code != 0 || len(g["listings"].([]any)) != 2 || g["default_language"] != "en-US" {
		t.Fatalf("google: %d %v %v", code, mustJSON(g), env["error"])
	}
	imgs := g["images"].([]any)
	if len(imgs) != 1 || imgs[0].(map[string]any)["count"] != 2.0 || imgs[0].(map[string]any)["type"] != "phoneScreenshots" {
		t.Fatalf("images: %v", imgs)
	}
	// the transient edit is deleted again: no write call besides the edit that is discarded
	last := (*calls)[len(*calls)-1]
	if !strings.HasPrefix(last, "DELETE ") {
		t.Fatalf("the edit must be deleted: %v", *calls)
	}
	// Apple prefers the editable version over the live one
	if a["version"] != "5.1.0" || a["primary_category"] != "UTILITIES" || len(a["info_localizations"].([]any)) != 2 {
		t.Fatalf("apple: %v", mustJSON(a))
	}
	loc := a["localizations"].([]any)[0].(map[string]any)
	if loc["description"] != "desc" || loc["screenshot_sets"].([]any)[0].(map[string]any)["count"] != 3.0 {
		t.Fatalf("localization: %v", loc)
	}
	if len(r["limitations"].([]any)) == 0 {
		t.Fatal("limitations must be listed")
	}
	// --locale filters both stores, and an unknown locale warns
	env, code = runJSON(t, "listing", "show", "cabinet-doors", "--locale", "es-419")
	if g := resultOf(t, env)["google"].(map[string]any); len(g["listings"].([]any)) != 1 || code != 0 {
		t.Fatalf("locale filter: %d %v", code, mustJSON(g))
	}
	env, _ = runJSON(t, "listing", "show", "cabinet-doors", "--store", "ios", "--locale", "xx-XX")
	if !strings.Contains(mustJSON(env["warnings"]), "LOCALE_NOT_FOUND") {
		t.Fatalf("unknown locale must warn: %v", env["warnings"])
	}
}
