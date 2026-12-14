package config

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type App struct {
	Name              string
	ASCAppID          string
	PlayPackage       string
	FirebaseProjectID string // GCP project ID for Firebase APIs (e.g. "dallaslabs-issspotter")
	GA4PropertyID     string // GA4 property ID (e.g. "123456789") linked to this Firebase app
	// UploadKeySHA1 is the SHA1 fingerprint of the Play upload key bundles of
	// this app must be signed with (optional; `appctl diagnose --aab` compares
	// against it). The environment variable APPCTL_UPLOAD_KEY_SHA1_<ALIAS>
	// (alias upper-cased, non-alphanumerics as _) overrides it.
	UploadKeySHA1 string
	// Retired marks an app whose store ids are dead (kept for history, reachable by explicit alias). Commands that
	// iterate over every app skip retired ones and say so.
	Retired     bool
	RetiredNote string
}

// ActiveAliases returns the sorted aliases of the apps that are not retired; retired returns the skipped ones.
func ActiveAliases() (active, retired []string) {
	for alias, a := range Apps {
		if a.Retired {
			retired = append(retired, alias)
		} else {
			active = append(active, alias)
		}
	}
	sort.Strings(active)
	sort.Strings(retired)
	return active, retired
}

var Apps = map[string]App{
	"venus":            {Name: "Venus Companion", ASCAppID: "6754580293", PlayPackage: "com.dallaslabs.venus", FirebaseProjectID: "venuscare-49a7b"},
	"polity-now":       {Name: "Polity Now", ASCAppID: "6758637143", PlayPackage: "org.dallaslabs.estado"},
	"iss-spotter":      {Name: "ISSSpotterApp", ASCAppID: "6757094244", PlayPackage: "org.dallaslabs.issspotter", FirebaseProjectID: "iss-spotter-f1cb2"},
	"quake":            {Name: "Quake Companion", ASCAppID: "6758176095", PlayPackage: "org.dallaslabs.quakealert", FirebaseProjectID: "quake-companion"},
	"cabinet-doors":    {Name: "Cabinet Doors Calculator", ASCAppID: "6755406345", PlayPackage: "org.dallaslabs.cabinetdoors", FirebaseProjectID: "cabinet-doors-calculator"},
	"snake":            {Name: "SnakeInTheGrass", ASCAppID: "6472907910", PlayPackage: "com.bluecodingriver.snake-game-ios", Retired: true, RetiredNote: "dead store ids: Play rejects the package as invalid, App Store Connect has no such app"},
	"kmp-demo":         {Name: "KmpPushNotificationDemo", ASCAppID: "6759348156", PlayPackage: "", Retired: true, RetiredNote: "dead store id: App Store Connect has no such app"},
	"overheadview":     {Name: "OverheadView", ASCAppID: "6780033985", PlayPackage: "org.dallaslabs.overhead", FirebaseProjectID: "overhead-499219"},
	"weekend-playbook": {Name: "Weekend Playbook", ASCAppID: "6782692329", PlayPackage: "org.dallaslabs.weekendplaybook", FirebaseProjectID: "weekend-playbook-500112"},
	"rendergenie":      {Name: "RenderGenie", ASCAppID: "6782605777", PlayPackage: "org.dallaslabs.rendergenie", FirebaseProjectID: "render-genie"},
	"task-helper":      {Name: "Task Helper", ASCAppID: "", PlayPackage: "org.dallaslabs.autoandroid", FirebaseProjectID: "dallaslabs-autoandroid"},
}

type Credentials struct {
	ASCKeyID             string
	ASCIssuerID          string
	ASCKeyFile           string
	ASCAnalyticsKeyID    string
	ASCAnalyticsIssuerID string
	ASCAnalyticsKeyFile  string
	ASCVendorID          string
	PlayKeyFile          string
	FirebaseProjectID    string // env: FIREBASE_PROJECT_ID
}

func Load() Credentials {
	home, _ := os.UserHomeDir()
	ascKeyID := getenv("ASC_KEY_ID", "746FSCD2PK")
	ascIssuerID := getenv("ASC_ISSUER_ID", "e68d90fb-c9b8-41dd-ad08-947afe7459ae")
	ascKeyFile := getenv("ASC_KEY_FILE", filepath.Join(home, "Downloads", "AuthKey_746FSCD2PK.p8"))

	analyticsKeyID := getenv("ASC_ANALYTICS_KEY_ID", "79PWD5WB3S")
	analyticsIssuerID := getenv("ASC_ANALYTICS_ISSUER_ID", ascIssuerID)
	analyticsKeyFile := getenv("ASC_ANALYTICS_KEY_FILE", filepath.Join(home, "Downloads", "AuthKey_79PWD5WB3S.p8"))

	return Credentials{
		ASCKeyID:             ascKeyID,
		ASCIssuerID:          ascIssuerID,
		ASCKeyFile:           ascKeyFile,
		ASCAnalyticsKeyID:    analyticsKeyID,
		ASCAnalyticsIssuerID: analyticsIssuerID,
		ASCAnalyticsKeyFile:  analyticsKeyFile,
		ASCVendorID:          getenv("ASC_VENDOR_ID", "92547182"),
		PlayKeyFile:          getenv("PLAY_KEY_FILE", filepath.Join(home, "Downloads", "play-service-account.json")),
		FirebaseProjectID:    getenv("FIREBASE_PROJECT_ID", ""),
	}
}

// UploadKeySHA1 returns the configured expected upload-key SHA1 for an alias
// ("" when none is configured), preferring the environment override.
func UploadKeySHA1(alias string) string {
	var env strings.Builder
	for _, r := range strings.ToUpper(alias) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			env.WriteRune(r)
		} else {
			env.WriteByte('_')
		}
	}
	if v := os.Getenv("APPCTL_UPLOAD_KEY_SHA1_" + env.String()); v != "" {
		return v
	}
	return Apps[alias].UploadKeySHA1
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
