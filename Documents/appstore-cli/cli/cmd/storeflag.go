package cmd

import (
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
)

// Every --store / --stores flag accepts both vocabularies: the App Store is "apple" or "ios", Google Play is
// "google", "android" or "play", and "all" or "both" mean the two stores. This is the single parser.
const storeAcceptedText = "apple (or ios), google (or android, play), all (or both)"

// storeUsage is the description of a --store flag that takes one store or both.
func storeUsage(def string) string {
	return "Store: apple|ios, google|android|play, or all|both (default " + def + ")"
}

// storeUsageOne is the description of a --store flag that takes exactly one store.
func storeUsageOne(def string) string {
	return "Store: apple|ios or google|android|play (default " + def + ")"
}

// parseStore returns "", "apple", "google" or "all".
func parseStore(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case "apple", "ios", "app-store", "appstore", "asc":
		return "apple", nil
	case "google", "android", "play", "google-play", "googleplay":
		return "google", nil
	case "all", "both":
		return "all", nil
	}
	return "", apperr.Usage("invalid store %q: accepted values are %s", raw, storeAcceptedText)
}

// parseOneStore is parseStore for commands that act on a single store ("" and "all" are refused).
func parseOneStore(raw string) (string, error) {
	c, err := parseStore(raw)
	if err != nil {
		return "", err
	}
	if c == "all" {
		return "", apperr.Usage("this command works on one store: use apple (or ios) or google (or android, play), not %q", strings.TrimSpace(raw))
	}
	return c, nil
}
