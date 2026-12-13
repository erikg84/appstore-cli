package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/testfixture"
)

func ascSigningRoutes(bundle string, profiles int) map[string]string {
	prof := func(id, state string) string {
		return `{"id":"` + id + `","attributes":{"name":"fix appstore","profileState":"` + state + `","profileType":"IOS_APP_STORE","expirationDate":"2099-06-01T00:00:00Z"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"bi"}},"certificates":{"data":[{"type":"certificates","id":"c1"}]}}}`
	}
	var ps []string
	for i := 0; i < profiles; i++ {
		ps = append(ps, prof("p"+string(rune('1'+i)), "ACTIVE"))
	}
	return map[string]string{
		"GET /v1/certificates": `{"data":[{"id":"c1","attributes":{"certificateType":"IOS_DISTRIBUTION","displayName":"Dist","expirationDate":"2099-06-01T00:00:00Z"}}]}`,
		"GET /v1/profiles":     `{"data":[` + strings.Join(ps, ",") + `],"included":[{"type":"bundleIds","id":"bi","attributes":{"identifier":"` + bundle + `"}}]}`,
	}
}

func writeArchive(t *testing.T, bundle, version, build string) string {
	dir := filepath.Join(t.TempDir(), "My.xcarchive")
	app := filepath.Join(dir, "Products", "Applications", "scheme-named.app")
	_ = os.MkdirAll(app, 0o755)
	_ = os.WriteFile(filepath.Join(app, "Info.plist"), []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>`+bundle+`</string><key>CFBundleShortVersionString</key><string>`+version+`</string><key>CFBundleVersion</key><string>`+build+`</string></dict></plist>`), 0o644)
	return dir
}

func TestSignIOS(t *testing.T) {
	f := newFixture(t)
	_ = f
	appleEnv(t)
	archive := writeArchive(t, "com.fix.app", "1.0.0", "7")

	// no Distribution profile for the bundle: refuse, never create, ssh untouched
	useASC(t, ascSigningRoutes("com.other.app", 1))
	fp := useProc(t, func(procSpec) (procResult, error) { return procResult{}, nil })
	env, code := runJSON(t, "sign", "ios", fixAlias, "--archive", archive)
	if code != 5 || errCode(env) != "SIGN_PRECONDITION_FAILED" {
		t.Fatalf("refusal: %d %v", code, env["error"])
	}
	if len(fp.Calls) != 0 {
		t.Fatalf("a refused signing must not touch any host: %v", fp.names())
	}
	// duplicate ACTIVE profiles are a blocker with signing profiles delete as next action
	useASC(t, ascSigningRoutes("com.fix.app", 2))
	env, code = runJSON(t, "sign", "ios", fixAlias, "--archive", archive)
	if code != 5 || !strings.Contains(mustJSON(env), "signing profiles delete") {
		t.Fatalf("clutter: %d %v", code, mustJSON(env["error"]))
	}
	// dry run: preflight passes, plan printed, still nothing executed
	useASC(t, ascSigningRoutes("com.fix.app", 1))
	env, code = runJSON(t, "sign", "ios", fixAlias, "--archive", archive)
	if code != 0 || env["mode"] != "dry-run" || len(resultOf(t, env)["plan"].([]any)) < 3 {
		t.Fatalf("dry run: %d %v", code, env)
	}
	if len(fp.Calls) != 0 {
		t.Fatalf("dry run executed %v", fp.names())
	}

	// locked keychain: export fails -> HUMAN_ACTION_REQUIRED with the exact command and a resume command
	locked := true
	ipaPath := ""
	useASC(t, ascSigningRoutes("com.fix.app", 1))
	useProc(t, func(s procSpec) (procResult, error) {
		switch {
		case s.Name == "ssh" && strings.Contains(s.Stdin, "exportArchive"):
			if locked {
				return procResult{Tail: "error: errSecInternalComponent\nCodesign failed"}, errors.New("exit 70")
			}
			return procResult{Tail: "** EXPORT SUCCEEDED **"}, nil
		case s.Name == "ssh" && strings.Contains(s.Stdin, "find "):
			return procResult{Tail: "/tmp/appctl-x/export/scheme-named.ipa"}, nil
		case s.Name == "scp" && strings.Contains(strings.Join(s.Args, " "), "scheme-named.ipa"):
			ipaPath = s.Args[len(s.Args)-1]
			_ = testfixture.WriteIPA(ipaPath, testfixture.IPAOptions{BundleID: "com.fix.app", Version: "1.0.0", Build: "7", ProfileName: "p", ProfileType: "app-store", ProfileExpires: nowFn().AddDate(1, 0, 0)})
		}
		return procResult{}, nil
	})
	env, code = runJSON(t, "sign", "ios", fixAlias, "--archive", archive, "--host", "signhost", "--yes")
	if code != 5 || errCode(env) != "HUMAN_ACTION_REQUIRED" {
		t.Fatalf("locked: %d %v", code, env["error"])
	}
	b := resultOf(t, env)["blocked"].(map[string]any)
	acts, _ := b["human_actions"].([]any)
	if len(acts) == 0 || !strings.Contains(acts[0].(string), "security unlock-keychain") || !strings.Contains(acts[0].(string), "signhost") {
		t.Fatalf("human actions: %v", b)
	}
	resume, _ := b["resume_command"].(string)
	if !strings.Contains(resume, "sign ios --resume") {
		t.Fatalf("resume: %v", resume)
	}
	id := strings.Fields(strings.TrimPrefix(resume, "appctl sign ios --resume "))[0]
	// the human unlocks; resume completes: IPA verified by content, validated, artifacts listed
	locked = false
	env, code = runJSON(t, "sign", "ios", "--resume", id, "--yes")
	if code != 0 {
		t.Fatalf("resume: %d %v", code, env["error"])
	}
	r := resultOf(t, env)
	arts := r["artifacts"].([]any)
	if r["validated"] != true || len(arts) != 1 || arts[0].(map[string]any)["kind"] != "ipa" || ipaPath == "" {
		t.Fatalf("resume result: %v", r)
	}
	// host check: unlocked / locked / no identity
	for _, c := range []struct {
		tail string
		want int
	}{{"IDENTITY ABC\nUNLOCKED", 0}, {"IDENTITY ABC\nerrSecInternalComponent\nLOCKED", 5}, {"NO_IDENTITY", 5}} {
		tail := c.tail
		useProc(t, func(s procSpec) (procResult, error) { return procResult{Tail: tail}, nil })
		env, code = runJSON(t, "sign", "ios", fixAlias, "--check-host", "--host", "signhost")
		if code != c.want {
			t.Fatalf("check-host %q: %d %v", c.tail, code, env["error"])
		}
	}
	if !strings.Contains(mustJSON(env), "signing certs list") {
		t.Fatalf("no identity next action: %v", env["error"])
	}
}

func TestReleaseRunFlow(t *testing.T) {
	f := newFixture(t)
	config.Apps[fixAlias] = config.App{Name: "Fix App", PlayPackage: "com.fix.app"} // Google only: no Apple fakes needed
	gp := filepath.Join(f.Repo, "app/build.gradle.kts")
	b, _ := os.ReadFile(gp)
	_ = os.WriteFile(gp, []byte(strings.ReplaceAll(strings.ReplaceAll(string(b), `"1.0.0"`, `"3.1.4"`), "versionCode = 5", "versionCode = 314")), 0o644)
	runGit(t, f.Repo, "commit", "-qam", "align")
	notes := filepath.Join(t.TempDir(), "notes.txt")
	_ = os.WriteFile(notes, []byte("Fixes the cut list"), 0o644)
	useProc(t, fakeGradle(t, f, "314"))
	rec := usePlay(t, `{"tracks":[{"track":"internal","releases":[{"name":"3.0","status":"completed","versionCodes":["300"]}]}]}`, "")
	base := []string{"release", "run", fixAlias, "--version", "3.1.4", "--stores", "google", "--notes-file", notes, "--skip-diagnose", "--skip-verify", "--phased-release"}

	// plan: read-only
	env, code := runJSON(t, base...)
	if code != 0 || env["mode"] != "dry-run" {
		t.Fatalf("plan: %d %v", code, env)
	}
	r := resultOf(t, env)
	steps := stepsByID(r)
	if steps["version"]["status"] != "skipped" || steps["build_android"]["status"] != "would-run" || steps["upload_android"]["status"] != "would-run" {
		t.Fatalf("plan steps: %v", r["steps"])
	}
	if r["flags"].(map[string]any)["phased_release"] != true {
		t.Fatal("phased release flag not recorded")
	}
	if rec.has(":commit") {
		t.Fatal("the plan committed to Play")
	}

	// execute
	env, code = runJSON(t, append(base, "--yes")...)
	if code != 0 {
		t.Fatalf("run: %d %v", code, env["error"])
	}
	r = resultOf(t, env)
	steps = stepsByID(r)
	if r["status"] != "done" || steps["build_android"]["status"] != "done" || steps["upload_android"]["status"] != "done" || !rec.has(":commit") {
		t.Fatalf("run result: %v", r)
	}
	runID := r["run_id"].(string)
	env, _ = runJSON(t, "release", "runs")
	if !strings.Contains(mustJSON(env), runID) {
		t.Fatalf("runs does not list %s", runID)
	}
	// the journal has a record per step
	env, _ = runJSON(t, "journal", "--app", fixAlias, "--limit", "50")
	if !strings.Contains(mustJSON(env), "release run:upload_android") || !strings.Contains(mustJSON(env), "build android:bundle") {
		t.Fatalf("journal lacks step records")
	}

	// idempotent: once Play lists 314, a fresh run uploads nothing
	testPlayBundles = `{"bundles":[{"versionCode":314}]}`
	t.Cleanup(func() { testPlayBundles = `{}` })
	rec2 := usePlay(t, `{"tracks":[]}`, "")
	env, code = runJSON(t, append(base, "--yes")...)
	steps = stepsByID(resultOf(t, env))
	if code != 0 || steps["upload_android"]["status"] != "skipped" || rec2.has(":commit") {
		t.Fatalf("not idempotent: %d %v", code, steps["upload_android"])
	}

	// dirty tree: exactly two next actions
	_ = os.WriteFile(filepath.Join(f.Repo, "wip.txt"), []byte("work in progress"), 0o644)
	_ = os.WriteFile(filepath.Join(f.Repo, "app-release.aab"), []byte("x"), 0o644) // build output: ignored
	env, code = runJSON(t, append(base, "--yes")...)
	if code != 5 || errCode(env) != "GIT_DIRTY_TREE" {
		t.Fatalf("dirty: %d %v", code, env["error"])
	}
	na := env["error"].(map[string]any)["next_actions"].([]any)
	if len(na) != 2 || !strings.Contains(mustJSON(na[0]), "--commit-dirty") || !strings.Contains(mustJSON(na[1]), "--from-clean-clone") || strings.Contains(mustJSON(env["error"]), "app-release.aab") {
		t.Fatalf("dirty next actions: %v", na)
	}
	rc := &relCtx{run: &relRun{}, repo: f.Repo, prof: f.Prof}
	if d := dirtyPaths(rc); len(d) != 1 || d[0] != "wip.txt" {
		t.Fatalf("dirty paths: %v", d)
	}
	// a clean clone needs the bump committed
	env, code = runJSON(t, append(base, "--from-clean-clone")...)
	if code != 2 {
		t.Fatalf("clean clone without commit: %d", code)
	}

	// 403 wrong key: recovery points at keystore find/verify
	e := androidUploadError(&relCtx{run: &relRun{ID: "r1"}, alias: fixAlias}, errors.New(apperr.Lookup(apperr.CodePlayWrongSigningKey).Example))
	ae := apperr.Classify(e, "google", nil)
	if !strings.Contains(mustJSON(ae.NextActions), "keystore find") {
		t.Fatalf("wrong-key recovery: %v", ae.NextActions)
	}
	// age-rating pause never chooses a value
	ab := ageRatingBlock(fixAlias, []string{"socialMedia"}, "appctl release resume r1 --yes")
	if ab.Code != apperr.CodeHumanActionRequired || !strings.Contains(mustJSON(ab.NextActions), "age-rating set") || !strings.Contains(mustJSON(ab.NextActions), "owner decides") || strings.Contains(mustJSON(ab.NextActions), "--value false") {
		t.Fatalf("age-rating block: %v", ab.NextActions)
	}
	// abort deletes recorded open edits
	run, _ := loadRun(runID)
	run.OpenEdits = []string{"edit1"}
	run.save()
	rec3 := usePlay(t, `{"tracks":[]}`, "")
	env, code = runJSON(t, "release", "abort", runID, "--yes")
	if code != 0 || !rec3.has("DELETE ") {
		t.Fatalf("abort: %d %v", code, env["error"])
	}
	env, code = runJSON(t, "release", "resume", "no-such-run", "--yes")
	if code != 3 || errCode(env) != "RELEASE_RUN_NOT_FOUND" {
		t.Fatalf("missing run: %d %v", code, env["error"])
	}
}

func stepsByID(r map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, s := range r["steps"].([]any) {
		m := s.(map[string]any)
		out[m["id"].(string)] = m
	}
	return out
}
