package cmd

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/keystore"
	"github.com/dallaslabs/appctl/core/testfixture"
)

const fixAlias = "fixapp"

// fixApp is a throwaway git repo with gradle + xcconfig version files, a real JKS
// upload keystore and a saved project profile, registered as app "fixapp".
type fixApp struct {
	Repo, KS, SHA1 string
	Cert           testfixture.Cert
	StorePW, KeyPW string
	Prof           config.Profile
}

func pieces(a, b string) string { return a + "-" + b }

// retiredAlias is a test-only retired registry app: dead store ids, skipped by all-apps commands, reachable by alias.
const retiredAlias = "retired-fixture"

func useRetiredApp(t *testing.T) {
	t.Helper()
	config.Apps[retiredAlias] = config.App{Name: "Retired Fixture", ASCAppID: "999000111", PlayPackage: "com.fix.retired", Retired: true, RetiredNote: "test fixture: dead store ids"}
	t.Cleanup(func() { delete(config.Apps, retiredAlias) })
}

func newFixture(t *testing.T) *fixApp {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPCTL_HOME", filepath.Join(home, "state"))
	t.Setenv("APPCTL_HOST", "testhost")
	t.Setenv("ANDROID_HOME", filepath.Join(home, "sdk"))
	_ = os.MkdirAll(filepath.Join(home, "sdk"), 0o755)
	config.Apps[fixAlias] = config.App{Name: "Fix App", ASCAppID: "111", PlayPackage: "com.fix.app"}
	t.Cleanup(func() { delete(config.Apps, fixAlias) })

	f := &fixApp{Repo: filepath.Join(home, "repo")}
	w := func(rel, content string, mode os.FileMode) {
		p := filepath.Join(f.Repo, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	w("app/build.gradle.kts", "android {\n  defaultConfig {\n    applicationId = \"com.fix.app\"\n    versionCode = 5\n    versionName = \"1.0.0\"\n  }\n}\n", 0o644)
	w("gradlew", "#!/bin/sh\n", 0o755)
	w("ios/Config.xcconfig", "MARKETING_VERSION = 1.0.0\nCURRENT_PROJECT_VERSION = 7\n", 0o644)
	_ = os.MkdirAll(filepath.Join(f.Repo, "ios", "Fix.xcodeproj"), 0o755)
	w("ios/Fix.xcodeproj/.keep", "", 0o644)
	w("CHANGELOG.md", "# Changelog\n\n", 0o644)
	w(".gitignore", "build/\nlocal.properties\nkeystore.properties\n", 0o644)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "t@example.invalid"}, {"config", "user.name", "t"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = f.Repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	// keystore
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(11), Subject: pkix.Name{CommonName: "fixture upload"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	pk, _ := x509.MarshalPKCS8PrivateKey(k)
	f.StorePW, f.KeyPW = pieces("st", "one-pw"), pieces("ke", "y-two-pw")
	f.KS = filepath.Join(home, "android-keystore-keys", "upload.jks")
	_ = os.MkdirAll(filepath.Dir(f.KS), 0o755)
	_ = os.WriteFile(f.KS, keystore.BuildJKS("upload", der, pk, f.StorePW, f.KeyPW), 0o600)
	sum := sha1.Sum(der)
	f.SHA1 = fingerprintColon(sum[:])
	f.Cert = testfixture.Cert{DER: der, SHA1: f.SHA1}
	t.Setenv("FIX_RELEASE_STORE_PASSWORD", f.StorePW)
	t.Setenv("FIX_RELEASE_KEY_PASSWORD", f.KeyPW)

	f.Prof = config.Profile{App: fixAlias, OwnerRepo: false, Changelog: "CHANGELOG.md", Repos: map[string]string{"*": f.Repo},
		Android: &config.AndroidProfile{Module: "app", BuildTask: ":app:bundleRelease", GradleFile: "app/build.gradle.kts", AABPath: "app/build/outputs/bundle/release/app-release.aab",
			SigningMode: "gradle-properties", PropPrefix: "FIX_RELEASE", ChangelogDir: "fastlane/android/changelogs", TestTasks: []string{":app:testDebugUnitTest"},
			Keystore: config.Keystore{Path: f.KS, Alias: "upload", ExpectedSHA1: f.SHA1, PasswordEnv: []string{"FIX_RELEASE_STORE_PASSWORD"}, KeyPasswordEnv: []string{"FIX_RELEASE_KEY_PASSWORD"}}},
		IOS: &config.IOSProfile{Project: "ios/Fix.xcodeproj", Scheme: "Fix", Configuration: "Release", BundleID: "com.fix.app", TeamID: "TEAM123456", SigningHost: "signhost",
			XcconfigFile: "ios/Config.xcconfig", ReleaseNotesFile: "fastlane/ios/release_notes.txt"}}
	if _, err := config.SaveProfile(journal.Dir(), f.Prof); err != nil {
		t.Fatal(err)
	}
	return f
}

func fingerprintColon(b []byte) string {
	var parts []string
	for _, c := range b {
		parts = append(parts, fmt.Sprintf("%02X", c))
	}
	return strings.Join(parts, ":")
}

// fakeProc replaces the process seam; the handler may fabricate artifacts.
type fakeProc struct {
	mu    sync.Mutex
	Calls []procSpec
}

func (f *fakeProc) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.Calls {
		out = append(out, c.Name+" "+strings.Join(c.Args, " "))
	}
	return out
}

func useProc(t *testing.T, h func(s procSpec) (procResult, error)) *fakeProc {
	t.Helper()
	fp := &fakeProc{}
	old := runProc
	runProc = func(ctx context.Context, s procSpec) (procResult, error) {
		fp.mu.Lock()
		fp.Calls = append(fp.Calls, s)
		fp.mu.Unlock()
		if s.Name == "git" {
			return realRunProc(ctx, s)
		}
		return h(s)
	}
	t.Cleanup(func() { runProc = old })
	return fp
}

// runJSON runs the full command tree with -o json and returns the envelope.
func runJSON(t *testing.T, args ...string) (map[string]any, int) {
	t.Helper()
	out, _, code, _ := runRootFull(t, newRootCmd(), append(args, "-o", "json")...)
	return onlyOneJSONObject(t, out), code
}

func resultOf(t *testing.T, env map[string]any) map[string]any {
	t.Helper()
	r, _ := env["result"].(map[string]any)
	if r == nil {
		t.Fatalf("no result: %v", env)
	}
	return r
}

func errCode(env map[string]any) string {
	if e, ok := env["error"].(map[string]any); ok {
		s, _ := e["code"].(string)
		return s
	}
	return ""
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func saveProf(t *testing.T, p config.Profile) {
	t.Helper()
	if _, err := config.SaveProfile(journal.Dir(), p); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func seedUploadJournal(t *testing.T, app, signer string) {
	t.Helper()
	if err := journal.Append(journal.Record{SchemaVersion: 1, RunID: "seed", TS: time.Now().UTC().Format(time.RFC3339Nano), Command: "upload", App: app, Store: "google",
		Mode: "applied", Outcome: journal.OutcomeOK, Artifact: &journal.Artifact{Name: "x.aab", SignerSHA1: signer}}); err != nil {
		t.Fatal(err)
	}
}
