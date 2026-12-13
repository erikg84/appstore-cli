package cmd

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/testfixture"
)

func TestProjectCommands(t *testing.T) {
	f := newFixture(t)
	env, code := runJSON(t, "project", "show", fixAlias)
	if code != 0 {
		t.Fatalf("show: %d %v", code, env)
	}
	r := resultOf(t, env)
	if r["app"] != fixAlias {
		t.Fatalf("show: %v", r)
	}
	// set is a dry run without --yes, writes with --yes
	env, _ = runJSON(t, "project", "set", fixAlias, "--changelog", "NEWS.md")
	if env["mode"] != "dry-run" {
		t.Fatalf("set dry run: %v", env["mode"])
	}
	env, code = runJSON(t, "project", "set", fixAlias, "--changelog", "NEWS.md", "--yes")
	if code != 0 || env["mode"] != "applied" {
		t.Fatalf("set --yes: %d %v", code, env)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("APPCTL_HOME"), "projects", fixAlias+".json")); err != nil {
		t.Fatalf("profile not written: %v", err)
	}
	env, _ = runJSON(t, "project", "set", fixAlias, "--changelog", "CHANGELOG.md", "--yes")
	// check: passes the keystore fingerprint with the password env set
	keytoolExec = nil
	env, code = runJSON(t, "project", "check", fixAlias)
	if code != 0 && code != 5 {
		t.Fatalf("check: %d %v", code, env)
	}
	checks := resultOf(t, env)["checks"].([]any)
	var ks map[string]any
	for _, c := range checks {
		if m := c.(map[string]any); m["name"] == "android.keystore" {
			ks = m
		}
	}
	if ks == nil || ks["verdict"] != "pass" {
		t.Fatalf("keystore check: %v", ks)
	}
	// wrong expected key => PROJECT_CHECK_FAILED with the right file named in the fix
	p := f.Prof
	p.Android.Keystore.ExpectedSHA1 = "7E:C2:CC:A6:61:44:C7:9E:C6:B6:24:91:B7:A1:AA:0D:59:3E:4A:CE"
	saveProf(t, p)
	env, code = runJSON(t, "project", "check", fixAlias)
	if code != 5 || errCode(env) != "PROJECT_CHECK_FAILED" {
		t.Fatalf("wrong key: %d %v", code, env["error"])
	}
	if strings.Contains(mustJSON(env), f.StorePW) {
		t.Fatal("password leaked")
	}
	// unknown app
	env, code = runJSON(t, "project", "show", "nosuch")
	if code != 3 {
		t.Fatalf("unknown: %d", code)
	}
}

func TestProjectCheckFrictions(t *testing.T) {
	f := newFixture(t)
	// stale doc path warning + stale profile path + --record
	_ = os.WriteFile(filepath.Join(f.Repo, "RELEASE_AUTOMATION.md"), []byte("keystore at /Volumes/NOPE-DRIVE/keys/old.jks\n"), 0o644)
	p := f.Prof
	p.Android.Keystore.Path = filepath.Join(filepath.Dir(f.KS), "moved", "gone.jks")
	p.Android.Keystore.FileNames = []string{"upload.jks"}
	saveProf(t, p)
	t.Setenv("PATH", os.Getenv("PATH")) // tools check reads PATH
	env, _ := runJSON(t, "project", "check", fixAlias, "--record")
	names := mustJSON(env)
	for _, want := range []string{"android.keystore_doc", "NOPE-DRIVE", "tools."} {
		if !strings.Contains(names, want) {
			t.Errorf("check output lacks %q: %s", want, names)
		}
	}
	prof, _ := loadProfile(fixAlias)
	if prof.Android.Keystore.Path != f.KS {
		t.Errorf("--record did not store the found path: %s", prof.Android.Keystore.Path)
	}
	// expected SHA1 seeded from the journal of a successful upload when the profile lacks it
	p = f.Prof
	p.Android.Keystore.ExpectedSHA1 = ""
	saveProf(t, p)
	seedUploadJournal(t, fixAlias, f.SHA1)
	env, _ = runJSON(t, "project", "check", fixAlias)
	if !strings.Contains(mustJSON(env), "android.expected_sha1") {
		t.Errorf("expected sha1 not seeded from the journal: %s", mustJSON(env))
	}
}

func TestVersionCommands(t *testing.T) {
	f := newFixture(t)
	env, code := runJSON(t, "version", "show", fixAlias, "--offline")
	if code != 0 {
		t.Fatalf("show: %d %v", code, env)
	}
	// bump dry run changes nothing
	notes := "Fixes the cut list"
	env, code = runJSON(t, "version", "bump", fixAlias, "--to", "1.1.0", "--notes", notes, "--offline")
	r := resultOf(t, env)
	if code != 0 || r["written"] == true {
		t.Fatalf("dry run: %d %v", code, r)
	}
	if raw, _ := os.ReadFile(filepath.Join(f.Repo, "app/build.gradle.kts")); strings.Contains(string(raw), "1.1.0") {
		t.Fatal("dry run edited files")
	}
	env, code = runJSON(t, "version", "bump", fixAlias, "--to", "1.1.0", "--notes", notes, "--offline", "--yes")
	if code != 0 {
		t.Fatalf("bump: %d %v", code, env)
	}
	gradle, _ := os.ReadFile(filepath.Join(f.Repo, "app/build.gradle.kts"))
	if !strings.Contains(string(gradle), `versionName = "1.1.0"`) || !strings.Contains(string(gradle), "versionCode = 6") {
		t.Fatalf("gradle: %s", gradle)
	}
	xc, _ := os.ReadFile(filepath.Join(f.Repo, "ios/Config.xcconfig"))
	if !strings.Contains(string(xc), "1.1.0") || !strings.Contains(string(xc), "= 8") {
		t.Fatalf("xcconfig: %s", xc)
	}
	if b, err := os.ReadFile(filepath.Join(f.Repo, "fastlane/android/changelogs/6.txt")); err != nil || !strings.Contains(string(b), notes) {
		t.Fatalf("play changelog: %v %s", err, b)
	}
	if b, _ := os.ReadFile(filepath.Join(f.Repo, "CHANGELOG.md")); !strings.Contains(string(b), "1.1.0") {
		t.Fatalf("CHANGELOG: %s", b)
	}
	// idempotent
	env, code = runJSON(t, "version", "bump", fixAlias, "--to", "1.1.0", "--notes", notes, "--offline", "--yes")
	if code != 0 {
		t.Fatalf("rerun: %d %v", code, env)
	}
	// Play notes limit
	env, code = runJSON(t, "version", "bump", fixAlias, "--to", "1.2.0", "--notes", strings.Repeat("x", 501), "--offline", "--yes")
	if code == 0 || errCode(env) != "NOTES_TOO_LONG" {
		t.Fatalf("limit: %d %v", code, env["error"])
	}
	// commit; push refused for a non-owner repo
	env, code = runJSON(t, "version", "bump", fixAlias, "--to", "1.2.0", "--notes", notes, "--offline", "--yes", "--commit", "--push")
	if code == 0 || errCode(env) != "GIT_PUSH_REFUSED" {
		t.Fatalf("push: %d %v", code, env["error"])
	}
}

func TestKeystoreCommands(t *testing.T) {
	f := newFixture(t)
	env, code := runJSON(t, "keystore", "verify", fixAlias)
	if code != 0 {
		t.Fatalf("verify: %d %v", code, env)
	}
	env, code = runJSON(t, "keystore", "resolve", fixAlias)
	if code != 0 {
		t.Fatalf("resolve: %d %v", code, env)
	}
	raw := mustJSON(env)
	if !strings.Contains(raw, "FIX_RELEASE_STORE_PASSWORD") {
		t.Errorf("resolve must name the env var: %s", raw)
	}
	if strings.Contains(raw, f.StorePW) || strings.Contains(raw, f.KeyPW) {
		t.Fatal("resolve leaked a password")
	}
	env, code = runJSON(t, "keystore", "find", fixAlias, "--dir", filepath.Dir(f.KS))
	if code != 0 || !strings.Contains(mustJSON(env), "upload.jks") {
		t.Fatalf("find: %d %v", code, env)
	}
	p := f.Prof
	p.Android.Keystore.ExpectedSHA1 = "7E:C2:CC:A6:61:44:C7:9E:C6:B6:24:91:B7:A1:AA:0D:59:3E:4A:CE"
	saveProf(t, p)
	env, code = runJSON(t, "keystore", "verify", fixAlias)
	if code != 5 || errCode(env) != "KEYSTORE_WRONG_KEY" {
		t.Fatalf("wrong key: %d %v", code, env["error"])
	}
	// fetch is a dry run without --yes (local copy via an unreachable host fails cleanly)
	env, code = runJSON(t, "keystore", "fetch", fixAlias, "--host", "localhost")
	if code == 0 && env["mode"] != "dry-run" {
		t.Fatalf("fetch dry run: %v", env["mode"])
	}
}

// fakeGradle fabricates a signed AAB (and unit-test XML) like a real bundleRelease would.
func fakeGradle(t *testing.T, f *fixApp, code string) func(s procSpec) (procResult, error) {
	return func(s procSpec) (procResult, error) {
		if s.Name == "ssh" || s.Name == "scp" {
			return procResult{}, nil
		}
		joined := strings.Join(s.Args, " ")
		if strings.Contains(joined, "testDebugUnitTest") {
			dir := filepath.Join(s.Dir, "app", "build", "test-results", "testDebugUnitTest")
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, "TEST-a.xml"), []byte(`<testsuite name="a" tests="4" failures="0" errors="0" skipped="1"></testsuite>`), 0o644)
		}
		if strings.Contains(joined, "bundleRelease") {
			// secrets must arrive via env, never argv
			if strings.Contains(joined, f.StorePW) {
				t.Errorf("password on the command line")
			}
			aab := writeAAB(t, "com.fix.app", code, map[string][]byte{"META-INF/UPLOAD.RSA": testfixture.PKCS7(f.Cert)})
			dst := filepath.Join(s.Dir, "app/build/outputs/bundle/release/app-release.aab")
			_ = os.MkdirAll(filepath.Dir(dst), 0o755)
			b, _ := os.ReadFile(aab)
			_ = os.WriteFile(dst, b, 0o644)
		}
		return procResult{Tail: "BUILD SUCCESSFUL"}, nil
	}
}

func TestBuildAndroid(t *testing.T) {
	f := newFixture(t)
	// the fixture AAB has versionName 3.1.4 (writeAAB): align the repo to it
	gp := filepath.Join(f.Repo, "app/build.gradle.kts")
	b, _ := os.ReadFile(gp)
	_ = os.WriteFile(gp, []byte(strings.ReplaceAll(strings.ReplaceAll(string(b), `"1.0.0"`, `"3.1.4"`), "versionCode = 5", "versionCode = 314")), 0o644)
	runGit(t, f.Repo, "commit", "-qam", "align")
	fp := useProc(t, fakeGradle(t, f, "314"))
	art := filepath.Join(t.TempDir(), "out")
	env, code := runJSON(t, "build", "android", fixAlias, "--clean-clone", "--test", "--artifact-dir", art)
	if code != 0 {
		t.Fatalf("build: %d %v\n%v", code, env["error"], fp.names())
	}
	r := resultOf(t, env)
	arts, _ := r["artifacts"].([]any)
	if len(arts) != 1 || arts[0].(map[string]any)["kind"] != "aab" || arts[0].(map[string]any)["sha256"] == "" {
		t.Fatalf("artifacts: %v", r["artifacts"])
	}
	tests := r["tests"].(map[string]any)
	if tests["tests"].(float64) != 4 || len(tests["modules"].([]any)) != 1 {
		t.Fatalf("tests: %v", tests)
	}
	if r["clean_clone"] != true {
		t.Fatal("not a clean clone")
	}
	sawClone := false
	for _, c := range fp.Calls {
		if c.Name != "git" && strings.HasSuffix(c.Dir, "repo") {
			t.Errorf("gradle ran in the source checkout, not the clone: %s", c.Dir)
		}
		for _, e := range c.Env {
			if strings.Contains(e, "FIX_RELEASE_STORE_PASSWORD=") || strings.Contains(e, "ORG_GRADLE_PROJECT_FIX_RELEASE_STORE_PASSWORD=") {
				sawClone = true
			}
		}
	}
	if !sawClone {
		t.Error("signing secrets were not handed to gradle through the environment")
	}
	if strings.Contains(mustJSON(env), f.StorePW) {
		t.Fatal("password in the envelope")
	}
	// a wrong expected key fails verification loudly
	p := f.Prof
	p.Android.Keystore.ExpectedSHA1 = ""
	saveProf(t, p)
	env, code = runJSON(t, "build", "android", fixAlias, "--expect-code", "999", "--artifact-dir", art)
	if code == 0 || errCode(env) != "BUILD_ARTIFACT_MISMATCH" {
		t.Fatalf("mismatch: %d %v", code, env["error"])
	}
}

func TestBuildIOS(t *testing.T) {
	f := newFixture(t)
	useProc(t, func(s procSpec) (procResult, error) {
		for i, a := range s.Args {
			if a == "-archivePath" && i+1 < len(s.Args) {
				app := filepath.Join(s.Args[i+1], "Products", "Applications", "scheme-named.app")
				_ = os.MkdirAll(app, 0o755)
				_ = os.WriteFile(filepath.Join(app, "Info.plist"), []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.fix.app</string><key>CFBundleShortVersionString</key><string>1.0.0</string><key>CFBundleVersion</key><string>7</string></dict></plist>`), 0o644)
			}
		}
		return procResult{}, nil
	})
	_ = f
	env, code := runJSON(t, "build", "ios", fixAlias, "--expect-version", "1.0.0", "--expect-build", "7")
	if code != 0 {
		t.Fatalf("build ios: %d %v", code, env["error"])
	}
	arts := resultOf(t, env)["artifacts"].([]any)
	if len(arts) != 1 || arts[0].(map[string]any)["kind"] != "xcarchive" {
		t.Fatalf("artifacts: %v", arts)
	}
	env, code = runJSON(t, "build", "ios", fixAlias, "--expect-build", "99")
	if code == 0 || errCode(env) != "BUILD_ARTIFACT_MISMATCH" {
		t.Fatalf("mismatch: %d %v", code, env["error"])
	}
	_ = zip.Store
}
