package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// FirebaseAppEntry is one app of the shared Firebase registry file (~/.config/dallaslabs/firebase-apps.json, override
// FIREBASE_APPS_FILE) that crashctl and perfctl read too. Field names are compatible with theirs. Ids only, never keys.
type FirebaseAppEntry struct {
	FirebaseProject      string `json:"firebase_project"`
	AndroidPackage       string `json:"android_package"`
	FirebaseAppIDAndroid string `json:"firebase_app_id_android"`
	IOSBundleID          string `json:"ios_bundle_id"`
	FirebaseAppIDIOS     string `json:"firebase_app_id_ios"`
}

// FirebaseAppsFile is the registry path in use.
func FirebaseAppsFile() string {
	if f := strings.TrimSpace(os.Getenv("FIREBASE_APPS_FILE")); f != "" {
		return f
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "dallaslabs", "firebase-apps.json")
}

// FirebaseApp returns the shared registry entry of an alias (read-only; false when the file or alias is missing).
func FirebaseApp(alias string) (FirebaseAppEntry, bool) {
	data, err := os.ReadFile(FirebaseAppsFile())
	if err != nil {
		return FirebaseAppEntry{}, false
	}
	var doc struct {
		Apps map[string]FirebaseAppEntry `json:"apps"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return FirebaseAppEntry{}, false
	}
	e, ok := doc.Apps[alias]
	return e, ok
}
