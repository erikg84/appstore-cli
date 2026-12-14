package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/config"
	"github.com/spf13/cobra"
)

func TestParseStoreSpellings(t *testing.T) {
	cases := map[string]string{"": "", "apple": "apple", "ios": "apple", "IOS": "apple", "app-store": "apple", "google": "google", "android": "google", "play": "google", "google-play": "google", "all": "all", "both": "all"}
	for in, want := range cases {
		got, err := parseStore(in)
		if err != nil || got != want {
			t.Errorf("parseStore(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	_, err := parseStore("windows")
	for _, w := range []string{"apple", "ios", "google", "android", "all", "both"} {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Fatalf("error must list %q: %v", w, err)
		}
	}
	if _, err := parseOneStore("all"); err == nil {
		t.Fatal("a single-store command must refuse all")
	}
	for _, p := range [][2]string{{"apple", "ios"}, {"ios", "ios"}, {"google", "android"}, {"android", "android"}, {"all", "both"}, {"both", "both"}} {
		if got, _ := normalizeStore(p[0]); got != p[1] {
			t.Errorf("normalizeStore(%q) = %q want %q", p[0], got, p[1])
		}
	}
	for _, in := range [][]string{{"apple", "android"}, {"both"}, {"all"}, {"ios", "google"}} {
		if got, err := normalizeStores(in, config.App{ASCAppID: "1", PlayPackage: "p"}, config.Profile{IOS: &config.IOSProfile{}, Android: &config.AndroidProfile{}}); err != nil || len(got) != 2 {
			t.Errorf("normalizeStores(%v): %v %v", in, got, err)
		}
	}
}

// Every command with a --store/--stores flag must say which values it takes, both spellings included.
func TestStoreFlagsAcceptBothSpellings(t *testing.T) {
	seen := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, name := range []string{"store", "stores"} {
			f := c.Flags().Lookup(name)
			if f == nil {
				continue
			}
			seen++
			u := strings.ToLower(f.Usage)
			if !strings.Contains(u, "apple") || !strings.Contains(u, "ios") || !strings.Contains(u, "google") || !strings.Contains(u, "android") {
				t.Errorf("%s --%s usage must list apple|ios and google|android: %q", c.CommandPath(), name, f.Usage)
			}
		}
		for _, k := range c.Commands() {
			walk(k)
		}
	}
	walk(newRootCmd())
	if seen < 10 {
		t.Fatalf("expected many --store flags, saw %d", seen)
	}
}

func TestReviewsPlayWindowWarning(t *testing.T) {
	fixNow(t)
	useASC(t, map[string]string{"GET /v1/apps/6754580293/customerReviews": reviewsJSON})
	usePlay(t, "{}", "")
	journalSeed(t)
	for _, st := range []string{"android", "google"} {
		root := newTestRoot(newReviewsCmd())
		out, _, code, _ := runRootFull(t, root, "reviews", "list", "venus", "--store", st, "-o", "json")
		if code != 0 {
			t.Fatalf("%s exit %d: %s", st, code, out)
		}
		var e struct {
			Result   json.RawMessage `json:"result"`
			Warnings []struct {
				Code        string `json:"code"`
				NextActions []struct {
					Command string `json:"command"`
				} `json:"next_actions"`
			} `json:"warnings"`
		}
		if err := json.Unmarshal([]byte(out), &e); err != nil {
			t.Fatal(err)
		}
		var arr []any
		if json.Unmarshal(e.Result, &arr) != nil {
			t.Fatalf("result must stay a bare array: %s", e.Result)
		}
		found := false
		for _, w := range e.Warnings {
			if w.Code == "PLAY_REVIEWS_7_DAY_WINDOW" && len(w.NextActions) > 0 && w.NextActions[0].Command == "appctl help reviews" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: missing PLAY_REVIEWS_7_DAY_WINDOW warning with next action: %s", st, out)
		}
	}
	// iOS only: no Play warning
	root := newTestRoot(newReviewsCmd())
	out, _, _, _ := runRootFull(t, root, "reviews", "list", "venus", "--store", "ios", "-o", "json")
	if strings.Contains(out, "PLAY_REVIEWS_7_DAY_WINDOW") {
		t.Fatal("an iOS-only listing must not warn about Play")
	}
	// the help and the catalog explain it
	if h, _, _, _ := runRootFull(t, newRootCmd(), "help", "reviews"); !strings.Contains(h, "7 days") || !strings.Contains(h, "Play Console") || !strings.Contains(h, "result_shape") && !strings.Contains(h, "RESULT SHAPE") {
		t.Fatalf("reviews help must document the window and the result shape: %s", h)
	}
}
