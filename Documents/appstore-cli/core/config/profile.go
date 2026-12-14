package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Keystore describes how an Android app's Play upload key is found and checked.
// It never holds a password: PasswordEnv/KeyPasswordEnv only NAME the
// environment variables (or gradle/zshrc-style properties) that may hold one.
type Keystore struct {
	Path           string   `json:"path,omitempty"`          // preferred absolute path (may use ~)
	FileNames      []string `json:"file_names,omitempty"`    // basenames to look for when Path is missing
	Alias          string   `json:"alias,omitempty"`         // key alias inside the keystore
	ExpectedSHA1   string   `json:"expected_sha1,omitempty"` // SHA1 Play expects for the upload key
	PasswordEnv    []string `json:"password_env,omitempty"`  // names of variables that may hold the store password
	KeyPasswordEnv []string `json:"key_password_env,omitempty"`
	Note           string   `json:"note,omitempty"` // e.g. a wrong manifest entry
}

// AndroidProfile is everything appctl needs to build and verify an AAB.
type AndroidProfile struct {
	Module           string   `json:"module,omitempty"`             // gradle module, e.g. androidApp
	BuildTask        string   `json:"build_task,omitempty"`         // e.g. :androidApp:bundleRelease
	TestTasks        []string `json:"test_tasks,omitempty"`         // unit-test tasks run before the build
	GradleFile       string   `json:"gradle_file,omitempty"`        // file holding versionCode/versionName (repo relative)
	AABPath          string   `json:"aab_path,omitempty"`           // where bundleRelease writes the AAB (repo relative)
	SigningMode      string   `json:"signing_mode,omitempty"`       // keystore.properties | gradle-properties
	SigningPropsFile string   `json:"signing_props_file,omitempty"` // repo relative, for keystore.properties mode
	PropPrefix       string   `json:"prop_prefix,omitempty"`        // gradle-properties mode, e.g. WEEKEND_RELEASE
	ChangelogDir     string   `json:"changelog_dir,omitempty"`      // Play changelogs/<versionCode>.txt directory (repo relative)
	Keystore         Keystore `json:"keystore"`
}

// IOSProfile is everything appctl needs to archive, sign and verify an IPA.
type IOSProfile struct {
	Project          string `json:"project,omitempty"`   // .xcodeproj (repo relative)
	Workspace        string `json:"workspace,omitempty"` // .xcworkspace (repo relative), optional
	Scheme           string `json:"scheme,omitempty"`
	Configuration    string `json:"configuration,omitempty"`
	Destination      string `json:"destination,omitempty"` // default generic/platform=iOS
	BundleID         string `json:"bundle_id,omitempty"`
	TeamID           string `json:"team_id,omitempty"`
	SigningHost      string `json:"signing_host,omitempty"` // ssh alias holding the Distribution identity
	XcconfigFile     string `json:"xcconfig_file,omitempty"`
	PbxprojFile      string `json:"pbxproj_file,omitempty"`
	ReleaseNotesFile string `json:"release_notes_file,omitempty"` // fastlane metadata release_notes.txt (repo relative)
}

// Profile is the per-app project profile (repo, build and signing facts).
type Profile struct {
	App       string            `json:"app"`
	Repos     map[string]string `json:"repos,omitempty"` // ssh host alias -> repo path ("*" = any host)
	OwnerRepo bool              `json:"owner_repo"`      // true: pushing to origin main is allowed (erikg84/*)
	Changelog string            `json:"changelog,omitempty"`
	Android   *AndroidProfile   `json:"android,omitempty"`
	IOS       *IOSProfile       `json:"ios,omitempty"`
	Notes     []string          `json:"notes,omitempty"`
	Source    string            `json:"source,omitempty"` // seed | file (not persisted)
	LastScan  string            `json:"last_scan,omitempty"`
	// FirebaseProject / GA4Property override the registry for `appctl firebase ...` (ids only, never keys).
	FirebaseProject string `json:"firebase_project,omitempty"`
	GA4Property     string `json:"ga4_property,omitempty"`
	// CommitIgnore are path patterns (glob, matched against the path and its base name)
	// that `release run --commit-dirty` never commits (build outputs).
	CommitIgnore []string `json:"commit_ignore,omitempty"`
}

// seedProfiles are the pre-seeded project profiles. `appctl project init`
// refines them by scanning the repo; `project set` overrides single fields.
var seedProfiles = map[string]Profile{
	"weekend-playbook": {
		App: "weekend-playbook", OwnerRepo: true, Changelog: "CHANGELOG.md",
		Repos: map[string]string{"macbook-pro": "/Volumes/Repository/project/WeekendPlaybook"},
		Android: &AndroidProfile{Module: "androidApp", BuildTask: ":androidApp:bundleRelease", GradleFile: "androidApp/build.gradle.kts",
			TestTasks: []string{":core:playbook-engine:testDebugUnitTest"}, AABPath: "androidApp/build/outputs/bundle/release/androidApp-release.aab",
			SigningMode: "gradle-properties", PropPrefix: "WEEKEND_RELEASE", ChangelogDir: "fastlane/metadata/android/en-US/changelogs",
			Keystore: Keystore{Path: "~/android-keystore-keys/weekend-playbook-keystore.jks", FileNames: []string{"weekend-playbook-keystore.jks"}, Alias: "upload",
				ExpectedSHA1: "7E:C2:CC:A6:61:44:C7:9E:C6:B6:24:91:B7:A1:AA:0D:59:3E:4A:CE",
				PasswordEnv:  []string{"WEEKEND_RELEASE_STORE_PASSWORD"}, KeyPasswordEnv: []string{"WEEKEND_RELEASE_KEY_PASSWORD"},
				Note: "The credentials manifest points weekend-playbook at ~/android-keystore-keys/weekendplayboo-key-store.jks; that entry is WRONG (a different key). The Play upload key is weekend-playbook-keystore.jks, alias upload."}},
		IOS: &IOSProfile{Project: "iosApp/iosApp.xcodeproj", Scheme: "iosApp", Configuration: "Release", BundleID: "org.dallaslabs.weekendplaybook",
			XcconfigFile: "iosApp/Configuration/Config.xcconfig", PbxprojFile: "iosApp/iosApp.xcodeproj/project.pbxproj",
			ReleaseNotesFile: "fastlane/metadata/en-US/release_notes.txt", SigningHost: "mac-studio"},
	},
	"cabinet-doors": {
		App: "cabinet-doors", OwnerRepo: true, Changelog: "CHANGELOG.md",
		Repos: map[string]string{"macbook-pro": "/Volumes/Repository/project/cabinetdoors-cmp"},
		Android: &AndroidProfile{Module: "androidApp", BuildTask: ":androidApp:bundleRelease", GradleFile: "androidApp/build.gradle.kts",
			AABPath: "androidApp/build/outputs/bundle/release/androidApp-release.aab", SigningMode: "keystore.properties",
			SigningPropsFile: "androidApp/keystore.properties", PropPrefix: "CABINETDOORS_RELEASE", ChangelogDir: "fastlane/metadata/android/en-US/changelogs",
			Keystore: Keystore{Path: "~/android-keystore-keys/cabinetdoors-upload-key.jks", FileNames: []string{"cabinetdoors-upload-key.jks"}, Alias: "upload",
				ExpectedSHA1: "8F:29:F3:BB:67:1B:8D:CF:D5:D0:43:EC:E0:EE:78:A5:F1:DF:77:E6",
				PasswordEnv:  []string{"CABINETDOORS_RELEASE_STORE_PASSWORD"}, KeyPasswordEnv: []string{"CABINETDOORS_RELEASE_KEY_PASSWORD"}}},
		IOS: &IOSProfile{Project: "iosApp/iosApp.xcodeproj", Scheme: "iosApp", Configuration: "Release", BundleID: "org.dallaslabs.cabinetdoors.cabinetdoors",
			TeamID: "347T4ZL3BX", XcconfigFile: "iosApp/Configuration/Config.xcconfig", PbxprojFile: "iosApp/iosApp.xcodeproj/project.pbxproj",
			ReleaseNotesFile: "fastlane/metadata/en-US/release_notes.txt", SigningHost: "mac-studio"},
	},
	// Inferred from the repo layout and the exported RELEASE_* variables; refine with `appctl project init`.
	"iss-spotter":  inferred("iss-spotter", "ISSSpotterAppCMP", "ISS_RELEASE", "iss-spotter-store-key.jks"),
	"polity-now":   inferred("polity-now", "PolityNowCMP", "ESTADO_RELEASE", "polity-now-store-key.jks"),
	"quake":        inferred("quake", "QuakeCompanionCMP", "QUAKE_RELEASE", "quaker-companion-store-key.jks"),
	"rendergenie":  inferred("rendergenie", "RenderGenie-cmp", "RENDERGENIE_RELEASE", "rendergenie-key-store.jks"),
	"overheadview": inferred("overheadview", "overhead-android", "OVERHEAD_RELEASE", "overhead-key-store.jks"),
	"task-helper":  inferred("task-helper", "TaskHelper", "AUTOANDROID_RELEASE", "taskhelper-keystore.jks"),
}

func inferred(alias, dir, prefix, jks string) Profile {
	return Profile{App: alias, OwnerRepo: true, Changelog: "CHANGELOG.md",
		Repos: map[string]string{"macbook-pro": "/Volumes/Repository/project/" + dir},
		Notes: []string{"inferred seed: run `appctl project init " + alias + "` to scan the repo and confirm"},
		Android: &AndroidProfile{Module: "androidApp", BuildTask: ":androidApp:bundleRelease", GradleFile: "androidApp/build.gradle.kts",
			AABPath: "androidApp/build/outputs/bundle/release/androidApp-release.aab", SigningMode: "gradle-properties", PropPrefix: prefix,
			Keystore: Keystore{Path: "~/android-keystore-keys/" + jks, FileNames: []string{jks}, Alias: "upload",
				PasswordEnv: []string{prefix + "_STORE_PASSWORD"}, KeyPasswordEnv: []string{prefix + "_KEY_PASSWORD"}}}}
}

// HostAlias names this machine for profile repo lookups: APPCTL_HOST, else the
// short hostname (matched by substring, so "Eriks-MacBook-Pro.local" is macbook-pro).
func HostAlias() string {
	if h := strings.TrimSpace(os.Getenv("APPCTL_HOST")); h != "" {
		return strings.ToLower(h)
	}
	h, _ := os.Hostname()
	return strings.ToLower(strings.TrimSuffix(h, ".local"))
}

// ExpandHome replaces a leading ~ with the home directory.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// RepoPath resolves the repo path for this host ("" when none is recorded).
func (p Profile) RepoPath() string {
	host := HostAlias()
	keys := make([]string, 0, len(p.Repos))
	for k := range p.Repos {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k != "*" && (host == k || strings.Contains(host, k)) {
			return ExpandHome(p.Repos[k])
		}
	}
	if v, ok := p.Repos["*"]; ok {
		return ExpandHome(v)
	}
	return ""
}

// ProfilesDir is where `project init|set` persist profiles (under stateDir).
func ProfilesDir(stateDir string) string { return filepath.Join(stateDir, "projects") }

// LoadProfile returns the persisted profile when one exists, else the seed.
// found is false when neither exists.
func LoadProfile(stateDir, alias string) (Profile, bool) {
	if raw, err := os.ReadFile(filepath.Join(ProfilesDir(stateDir), alias+".json")); err == nil {
		var p Profile
		if json.Unmarshal(raw, &p) == nil {
			p.App, p.Source = alias, "file"
			return p, true
		}
	}
	if p, ok := seedProfiles[alias]; ok {
		p = cloneProfile(p)
		p.Source = "seed"
		return p, true
	}
	return Profile{App: alias}, false
}

// SaveProfile persists a profile (no secrets by construction).
func SaveProfile(stateDir string, p Profile) (string, error) {
	dir := ProfilesDir(stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p.Source = ""
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, p.App+".json")
	return path, os.WriteFile(path, append(raw, '\n'), 0o600)
}

// SeedAliases lists the aliases that ship with a seed profile.
func SeedAliases() []string {
	out := make([]string, 0, len(seedProfiles))
	for k := range seedProfiles {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func cloneProfile(p Profile) Profile {
	raw, _ := json.Marshal(p)
	var c Profile
	_ = json.Unmarshal(raw, &c)
	return c
}
