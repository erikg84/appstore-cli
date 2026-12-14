package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/apperr"
)

// Reviews of legacy apps that are not in the registry: --package / --app-id / --bundle-id.

func reviewCount(t *testing.T, e envOut) int {
	t.Helper()
	var rs []map[string]any
	if err := json.Unmarshal(e.Result, &rs); err != nil {
		t.Fatalf("result is not a review array: %v %s", err, e.Result)
	}
	return len(rs)
}

func TestReviewsTargetFlagsUsage(t *testing.T) {
	rec := useASC(t, map[string]string{})
	prec := usePlay(t, `{"tracks":[]}`, "")
	journalSeed(t)
	cases := [][]string{
		{"reviews", "list", "venus", "--package", "com.legacy.app"}, // alias and flag
		{"reviews", "list"},                                              // neither
		{"reviews"},                                                      // neither (bare form)
		{"reviews", "venus", "--app-id", "123"},                          // alias and flag (bare form)
		{"reviews", "list", "--package", "not a package"},                // bad package
		{"reviews", "list", "--package", "nodots"},                       // bad package
		{"reviews", "list", "--app-id", "abc"},                           // non-numeric app id
		{"reviews", "list", "--app-id", "123", "--bundle-id", "com.x.y"}, // two Apple selectors
		{"reviews", "list", "--bundle-id", "bad bundle"},                 // bad bundle id
		{"reviews", "list", "a", "b"},                                    // two aliases
		{"reviews", "reply-status", "venus", "--package", "com.legacy.app", "--review", "gp1"},
		{"reviews", "reply-status", "--review", "gp1"},
	}
	for _, c := range cases {
		e, code, _ := run3(t, append(c, "-o", "json")...)
		if code != apperr.ExitUsage || e.Error == nil {
			t.Fatalf("%v: exit %d %+v", c, code, e.Error)
		}
	}
	if len(rec.calls) != 0 || len(prec.calls) != 0 {
		t.Fatalf("usage errors must not reach a store: asc=%v play=%v", rec.calls, prec.calls)
	}
}

func TestReviewsListUnregisteredPackage(t *testing.T) {
	rec := useASC(t, map[string]string{}) // any App Store call fails the test
	prec := usePlay(t, `{"tracks":[]}`, "")
	journalSeed(t)
	const pkg = "com.legacy.notregistered"
	for _, args := range [][]string{{"reviews", "list", "--package", pkg}, {"reviews", "--package", pkg}} {
		e, code, out := run3(t, append(args, "-o", "json")...)
		if code != 0 || reviewCount(t, e) != 1 {
			t.Fatalf("%v: exit %d %+v\n%s", args, code, e.Error, out)
		}
		hasWindow := false
		for _, w := range e.Warnings {
			hasWindow = hasWindow || w.Code == "PLAY_REVIEWS_7_DAY_WINDOW"
		}
		if !hasWindow {
			t.Fatalf("Play listing must carry PLAY_REVIEWS_7_DAY_WINDOW: %+v", e.Warnings)
		}
		if !strings.Contains(out, `"store": "android"`) && !strings.Contains(out, `"store":"android"`) {
			t.Fatalf("review record shape changed: %s", out)
		}
	}
	found := false
	for _, c := range prec.calls {
		found = found || (strings.HasPrefix(c, "GET ") && strings.Contains(c, "/applications/"+pkg+"/reviews"))
	}
	if !found || len(prec.mutations()) != 0 || len(rec.calls) != 0 {
		t.Fatalf("play=%v asc=%v", prec.calls, rec.calls)
	}
	// asking for the App Store with only a package is a not-found, not a call
	e, code, _ := run3(t, "reviews", "list", "--package", pkg, "--store", "ios", "-o", "json")
	if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeNoASCID {
		t.Fatalf("exit %d %+v", code, e.Error)
	}
}

func TestReviewsListUnregisteredAppIDAndBundle(t *testing.T) {
	fixNow(t)
	rec := useASC(t, map[string]string{
		"GET /v1/apps/999000111/customerReviews": reviewsJSON,
		"GET /v1/apps":                           `{"data":[{"id":"999000111","attributes":{"name":"Legacy","bundleId":"com.legacy.ios"}}]}`,
	})
	prec := usePlay(t, `{"tracks":[]}`, "")
	journalSeed(t)
	e, code, _ := run3(t, "reviews", "list", "--app-id", "999000111", "-o", "json")
	if code != 0 || reviewCount(t, e) != 3 {
		t.Fatalf("app-id: exit %d %+v", code, e.Error)
	}
	e, code, _ = run3(t, "reviews", "list", "--bundle-id", "com.legacy.ios", "--unanswered", "-o", "json")
	if code != 0 || reviewCount(t, e) != 2 {
		t.Fatalf("bundle-id: exit %d %+v", code, e.Error)
	}
	if len(prec.calls) != 0 || len(rec.mutations()) != 0 {
		t.Fatalf("only App Store reads expected: play=%v asc=%v", prec.calls, rec.mutations())
	}
	e, code, _ = run3(t, "reviews", "list", "--app-id", "999000111", "--store", "android", "-o", "json")
	if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeNoPlayPackage {
		t.Fatalf("exit %d %+v", code, e.Error)
	}
	useASC(t, map[string]string{"GET /v1/apps": `{"data":[]}`})
	e, code, _ = run3(t, "reviews", "list", "--bundle-id", "com.nobody.here", "-o", "json")
	if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeUnknownApp {
		t.Fatalf("unknown bundle: exit %d %+v", code, e.Error)
	}
}

func TestReviewsListUnknownAliasStillNotFound(t *testing.T) {
	useASC(t, map[string]string{})
	journalSeed(t)
	e, code, _ := run3(t, "reviews", "list", "com.legacy.notregistered", "-o", "json")
	if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeUnknownApp {
		t.Fatalf("the positional form stays alias-only: exit %d %+v", code, e.Error)
	}
}

func TestReviewsReplyStatusUnregisteredPackage(t *testing.T) {
	rec := useASC(t, map[string]string{})
	prec := usePlay(t, `{"tracks":[]}`, "")
	journalSeed(t)
	e, code, _ := run3(t, "reviews", "reply-status", "--package", "com.legacy.notregistered", "--review", "gp1", "-o", "json")
	var st reviewStatusResult
	json.Unmarshal(e.Result, &st)
	if code != 0 || st.Store != "google" || st.App != "com.legacy.notregistered" || st.State != "NONE" {
		t.Fatalf("exit %d %+v %+v", code, e.Error, st)
	}
	if len(rec.calls) != 0 || len(prec.mutations()) != 0 || !strings.Contains(strings.Join(prec.calls, " "), "/applications/com.legacy.notregistered/reviews/gp1") {
		t.Fatalf("play=%v asc=%v", prec.calls, rec.calls)
	}
	e, code, _ = run3(t, "reviews", "reply-status", "--package", "com.legacy.notregistered", "--store", "apple", "--review", "rv1", "-o", "json")
	if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeNoASCID {
		t.Fatalf("exit %d %+v", code, e.Error)
	}
}
