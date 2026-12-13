package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/dallaslabs/appctl/core/project"
	"github.com/spf13/cobra"
)

type moduleTests struct {
	Module   string `json:"module"`
	Tests    int    `json:"tests"`
	Failures int    `json:"failures"`
	Errors   int    `json:"errors"`
	Skipped  int    `json:"skipped"`
}

// artifactRef is a produced file, found and described in Go (never by shell globs).
type artifactRef struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func newArtifactRef(path, kind string) artifactRef {
	a := artifactRef{Path: path, Kind: kind}
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		a.Size, a.SHA256 = st.Size(), fileSHA256(path)
	}
	return a
}

type testSummary struct {
	Modules  []moduleTests `json:"modules"`
	Tasks    []string      `json:"tasks"`
	Suites   int           `json:"suites"`
	Tests    int           `json:"tests"`
	Failures int           `json:"failures"`
	Errors   int           `json:"errors"`
	Skipped  int           `json:"skipped"`
}

type verifyRow struct {
	Field    string `json:"field"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	OK       bool   `json:"ok"`
}

type buildPhase struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // done | skipped | failed
	Seconds int64  `json:"seconds,omitempty"`
}

type buildSigning struct {
	Keystore    string `json:"keystore"`
	Alias       string `json:"alias"`
	SHA1        string `json:"sha1"`
	StoreSource string `json:"store_password_source"`
	KeySource   string `json:"key_password_source"`
}

type buildResult struct {
	App        string        `json:"app"`
	Platform   string        `json:"platform"`
	RunID      string        `json:"run_id"`
	Source     string        `json:"source"`
	CleanClone bool          `json:"clean_clone"`
	DirtyPaths int           `json:"dirty_paths"`
	Commit     string        `json:"commit,omitempty"`
	Tests      *testSummary  `json:"tests,omitempty"`
	Artifacts  []artifactRef `json:"artifacts"`
	Artifact   string        `json:"artifact,omitempty"`
	SHA256     string        `json:"sha256,omitempty"`
	Verify     []verifyRow   `json:"verify"`
	Signing    *buildSigning `json:"signing,omitempty"`
	Log        string        `json:"log,omitempty"`
	Phases     []buildPhase  `json:"phases"`
	Next       []string      `json:"next,omitempty"`
}

type buildState struct {
	ID       string          `json:"id"`
	App      string          `json:"app"`
	Platform string          `json:"platform"`
	Work     string          `json:"work"`
	Done     map[string]bool `json:"done"`
	Artifact string          `json:"artifact,omitempty"`
}

func buildsDir() string { return filepath.Join(journal.Dir(), "builds") }

func (s *buildState) save() {
	_ = os.MkdirAll(filepath.Join(buildsDir(), s.ID), 0o700)
	raw, _ := json.MarshalIndent(s, "", "  ")
	_ = os.WriteFile(filepath.Join(buildsDir(), s.ID, "state.json"), raw, 0o600)
}

func loadBuildState(id string) (*buildState, error) {
	raw, err := os.ReadFile(filepath.Join(buildsDir(), id, "state.json"))
	if err != nil {
		return nil, apperr.Usage("no build run %q under %s", id, buildsDir())
	}
	var s buildState
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	if s.Done == nil {
		s.Done = map[string]bool{}
	}
	return &s, nil
}

// cleanClone makes a clone of the committed HEAD (git clone, never a worktree).
func cleanClone(ctx context.Context, repo, dest, log string) (commit string, err error) {
	if _, err = runProc(ctx, procSpec{Name: "git", Args: []string{"clone", "--quiet", "--no-hardlinks", repo, dest}, Log: log, Label: "git clone", Quiet: true}); err != nil {
		return "", err
	}
	commit, _ = git(ctx, dest, "rev-parse", "--short", "HEAD")
	return commit, nil
}

// sdkDir finds an Android SDK: ANDROID_HOME, ANDROID_SDK_ROOT, then the default install path.
func sdkDir() string {
	for _, e := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(e); v != "" {
			return v
		}
	}
	for _, c := range []string{filepath.Join(userHome(), "Library", "Android", "sdk"), filepath.Join(userHome(), "Android", "Sdk")} {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return ""
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	_, _ = io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil))
}

type junitSuite struct {
	Tests    int `xml:"tests,attr"`
	Failures int `xml:"failures,attr"`
	Errors   int `xml:"errors,attr"`
	Skipped  int `xml:"skipped,attr"`
}

// parseTestResults sums every JUnit XML report under a build tree.
func parseTestResults(root string) testSummary {
	var sum testSummary
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".xml") || !strings.Contains(filepath.ToSlash(p), "/build/test-results/") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		var s junitSuite
		if xml.Unmarshal(raw, &s) == nil {
			sum.Suites++
			mod := filepath.ToSlash(p)
			if i := strings.Index(mod, "/build/test-results/"); i >= 0 {
				mod = strings.TrimPrefix(strings.TrimPrefix(mod[:i], filepath.ToSlash(root)), "/")
			}
			if mod == "" {
				mod = "."
			}
			found := false
			for i := range sum.Modules {
				if sum.Modules[i].Module == mod {
					sum.Modules[i].Tests += s.Tests
					sum.Modules[i].Failures += s.Failures
					sum.Modules[i].Errors += s.Errors
					sum.Modules[i].Skipped += s.Skipped
					found = true
				}
			}
			if !found {
				sum.Modules = append(sum.Modules, moduleTests{mod, s.Tests, s.Failures, s.Errors, s.Skipped})
			}
			sum.Tests += s.Tests
			sum.Failures += s.Failures
			sum.Errors += s.Errors
			sum.Skipped += s.Skipped
		}
		return nil
	})
	return sum
}

// touchedModules maps files changed since base to gradle test tasks (nearest dir with a build file).
func touchedModules(ctx context.Context, repo, base, taskName string) ([]string, error) {
	out, err := git(ctx, repo, "diff", "--name-only", base+"...HEAD")
	if err != nil {
		return nil, apperr.Usage("--test-touched: cannot diff against %s: %v", base, err)
	}
	seen := map[string]bool{}
	var tasks []string
	for _, f := range strings.Split(out, "\n") {
		dir := filepath.Dir(strings.TrimSpace(f))
		for dir != "." && dir != "/" && dir != "" {
			if fileExists(filepath.Join(repo, dir, "build.gradle.kts")) || fileExists(filepath.Join(repo, dir, "build.gradle")) {
				if !seen[dir] {
					seen[dir] = true
					tasks = append(tasks, ":"+strings.ReplaceAll(filepath.ToSlash(dir), "/", ":")+":"+taskName)
				}
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	return tasks, nil
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func newBuildCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "build", Short: "Build, test and verify release artifacts (AAB, unsigned iOS archive) from a project profile",
		Long: `Reproducible release builds driven by the project profile. Android: optional unit tests, bundleRelease signed with the upload key found by
appctl keystore, then verification of the AAB (package, versionCode, versionName, signer SHA1). iOS: an unsigned xcodebuild archive and
verification of the bundle id, version and build inside it (signing happens on the signing host: appctl sign ios). Long steps report to
stderr and the journal, write resumable logs under $APPCTL_HOME/builds/<run-id>/, and are safe to run in the background.`}
	cmd.AddCommand(newBuildAndroid(), newBuildIOS(), newBuildLog())
	return cmd
}

func newBuildAndroid() *cobra.Command {
	var cleanOpt, test, noCopyLocal, keepClone, testTouched bool
	var artifactDir, expectVersion, resume, base, testTaskName string
	var expectCode int64
	var testTasks, keystoreFiles []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "android <app>", Short: "Run tests, bundleRelease, verify the AAB (versionCode/versionName/signer) and copy it to a stable path", Args: cobra.ExactArgs(1),
		Long: `Builds the release AAB of an app from its project profile:

  1. warns loudly (GIT_DIRTY_TREE) when the working tree has uncommitted changes
  2. --clean-clone: git clone of the COMMITTED HEAD into $APPCTL_HOME/builds/<run-id>/src (no worktrees), so uncommitted work can never
     leak into a release; local.properties (machine config) is copied in unless --no-copy-local-properties
  3. local.properties / ANDROID_HOME: sdk.dir is written when missing and ANDROID_HOME is passed to gradle
  4. --test / --test-task / --test-touched: runs gradle unit tests, then parses build/test-results/**/*.xml into a test count (a failing
     test fails the build before anything is signed)
  5. signing: appctl keystore resolve finds the keystore and passwords; they reach gradle only as ORG_GRADLE_PROJECT_* environment
     variables or a temporary keystore.properties (0600) that is deleted afterwards (also on Ctrl-C); nothing is printed or logged
  6. <profile build task> (default :androidApp:bundleRelease)
  7. verification: package equals the Play package, versionCode/versionName equal the repo (or --expect-*), signer SHA1 equals the
     expected upload key; mismatch fails BUILD_ARTIFACT_MISMATCH
  8. the AAB is copied to <artifact-dir>/<app>-<version>-<code>.aab with its SHA256

Progress goes to stderr every 20 s and to the journal per phase; the full gradle log is $APPCTL_HOME/builds/<run-id>/gradle.log
(appctl build log <run-id>). Re-run with --resume <run-id> to skip phases that already finished.`,
		Example: `  appctl build android cabinet-doors --clean-clone --test
  appctl build android weekend-playbook --clean-clone --test-task :core:playbook-engine:testDebugUnitTest --expect-version 1.1.0 --expect-code 3
  appctl build android weekend-playbook --clean-clone   # fails: KEYSTORE_WRONG_KEY when the profile points at the wrong keystore`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("build android"); err != nil {
				return die(err)
			}
			alias, app, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, a, err := androidProfileOf(alias)
			if err != nil {
				return die(err)
			}
			repo := p.RepoPath()
			if repo == "" || !fileExists(repo) {
				return die(apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for app %q on host %s (repo path missing)", alias, config.HostAlias()))
			}
			res, err := runBuildAndroid(alias, app, p, a, repo, buildAndroidOpts{Clean: cleanOpt, Test: test, NoCopyLocal: noCopyLocal, KeepClone: keepClone, TestTouched: testTouched,
				ArtifactDir: artifactDir, ExpectVersion: expectVersion, Resume: resume, Base: base, TestTaskName: testTaskName, ExpectCode: expectCode,
				TestTasks: testTasks, KeystoreFiles: keystoreFiles, Timeout: timeout})
			if err != nil {
				return err
			}
			return render(res, func() {
				fmt.Printf("built %s signed by %s\n  artifact %s\n  sha256   %s\n", alias, res.Signing.SHA1, res.Artifact, res.SHA256)
				if res.Tests != nil {
					for _, m := range res.Tests.Modules {
						fmt.Printf("  module %-40s %d tests %d failures %d errors\n", m.Module, m.Tests, m.Failures, m.Errors)
					}
					fmt.Printf("  tests    %d run, %d failures, %d errors, %d skipped\n", res.Tests.Tests, res.Tests.Failures, res.Tests.Errors, res.Tests.Skipped)
				}
			})
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&cleanOpt, "clean-clone", false, "Build a clean clone of committed HEAD (never a worktree); uncommitted work is excluded")
	fl.BoolVar(&test, "test", false, "Run the profile's unit-test tasks first")
	fl.StringSliceVar(&testTasks, "test-task", nil, "Gradle test task(s) to run first (repeatable)")
	fl.BoolVar(&testTouched, "test-touched", false, "Also run unit tests of modules changed since --base")
	fl.StringVar(&base, "base", "HEAD~1", "Git ref to diff against for --test-touched")
	fl.StringVar(&testTaskName, "test-task-name", "testDebugUnitTest", "Gradle task name run in each touched module")
	fl.BoolVar(&noCopyLocal, "no-copy-local-properties", false, "Do not copy local.properties into the clean clone")
	fl.BoolVar(&keepClone, "keep-clone", false, "Keep the clean clone after the build")
	fl.StringVar(&artifactDir, "artifact-dir", "", "Where the verified AAB is copied (default $APPCTL_HOME/artifacts/<app>/<version>-<code>)")
	fl.StringVar(&expectVersion, "expect-version", "", "Assert the AAB versionName (default: the repo's)")
	fl.Int64Var(&expectCode, "expect-code", 0, "Assert the AAB versionCode (default: the repo's)")
	fl.StringVar(&resume, "resume", "", "Resume build run <id>: phases already finished are skipped")
	fl.StringSliceVar(&keystoreFiles, "credentials-file", nil, "Extra zshrc-style file to scan for the keystore password")
	fl.DurationVar(&timeout, "timeout", 90*time.Minute, "Overall time limit")
	return cmd
}

type buildAndroidOpts struct {
	Clean, Test, NoCopyLocal, KeepClone, TestTouched       bool
	ArtifactDir, ExpectVersion, Resume, Base, TestTaskName string
	ExpectCode                                             int64
	TestTasks, KeystoreFiles                               []string
	Timeout                                                time.Duration
}

// runBuildAndroid is the Android build pipeline (shared by `build android` and `release run`).
func runBuildAndroid(alias string, app config.App, p config.Profile, a *config.AndroidProfile, repo string, o buildAndroidOpts) (res buildResult, err error) {
	jobDone := startJob("build android", alias)
	defer func() { jobDone(err) }()
	cleanOpt, test, noCopyLocal, keepClone, testTouched := o.Clean, o.Test, o.NoCopyLocal, o.KeepClone, o.TestTouched
	artifactDir, expectVersion, resume, base, testTaskName := o.ArtifactDir, o.ExpectVersion, o.Resume, o.Base, o.TestTaskName
	expectCode, testTasks, keystoreFiles, timeout := o.ExpectCode, o.TestTasks, o.KeystoreFiles, o.Timeout
	setMode(envelope.ModeApplied)
	setStore("google")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res = buildResult{App: alias, Platform: "android", RunID: cur.id, CleanClone: cleanOpt, Verify: []verifyRow{}, Phases: []buildPhase{}}
	st := &buildState{ID: cur.id, App: alias, Platform: "android", Done: map[string]bool{}}
	if resume != "" {
		if st, err = loadBuildState(resume); err != nil {
			return res, die(err)
		}
		res.RunID = st.ID
	}
	dir := filepath.Join(buildsDir(), st.ID)
	_ = os.MkdirAll(dir, 0o700)
	log := filepath.Join(dir, "gradle.log")
	res.Log = log
	phase := func(name string, fn func() error) error {
		if st.Done[name] {
			res.Phases = append(res.Phases, buildPhase{Name: name, Status: "skipped"})
			return nil
		}
		t0 := time.Now()
		progress("build android %s: %s ...", alias, name)
		err := fn()
		bp := buildPhase{Name: name, Status: "done", Seconds: int64(time.Since(t0).Seconds())}
		if err != nil {
			bp.Status = "failed"
		} else {
			st.Done[name] = true
			st.save()
		}
		res.Phases = append(res.Phases, bp)
		journalPhase("build android:"+name, alias, "google", envelope.ModeApplied, err, "run "+st.ID, "log "+filepath.Base(log))
		return err
	}
	fail := func(err error) error {
		cur.result, cur.hasResult = res, true
		note("build run " + st.ID)
		return die(err)
	}
	// Dirty tree: loud warning.
	if lines, gerr := gitStatus(repo); gerr == nil {
		res.DirtyPaths = len(lines)
		if len(lines) > 0 {
			msg := fmt.Sprintf("working tree is dirty: %d changed paths in %s", len(lines), repo)
			if cleanOpt {
				msg += "; --clean-clone builds committed HEAD only, so they are EXCLUDED from this release"
			} else {
				msg += "; they WILL be part of this build. Use --clean-clone to build committed HEAD only"
			}
			warn(apperr.CodeGitDirtyTree, msg)
			progress("WARNING: %s", msg)
		}
	}
	work := repo
	if cleanOpt {
		work = filepath.Join(dir, "src")
		if st.Work != "" {
			work = st.Work
		}
		if err := phase("clone", func() error {
			if st.Work != "" && fileExists(work) {
				return nil
			}
			c, err := cleanClone(ctx, repo, work, log)
			res.Commit = c
			return err
		}); err != nil {
			return res, fail(apperr.Wrap(apperr.CodeBuildFailed, fmt.Errorf("build failed: git clone of %s: %w", filepath.Base(repo), err)))
		}
		st.Work = work
		st.save()
		if res.Commit == "" {
			res.Commit, _ = git(ctx, work, "rev-parse", "--short", "HEAD")
		}
		if !noCopyLocal {
			if fileExists(filepath.Join(repo, "local.properties")) && !fileExists(filepath.Join(work, "local.properties")) {
				_ = copyFile(filepath.Join(repo, "local.properties"), filepath.Join(work, "local.properties"), 0o600)
			}
		}
		if !keepClone {
			defer os.RemoveAll(work)
		}
	}
	res.Source = work
	sdk := sdkDir()
	lp := filepath.Join(work, "local.properties")
	if sdk != "" && !strings.Contains(readOrEmpty(lp), "sdk.dir") && (cleanOpt || !fileExists(lp)) {
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "\nsdk.dir=%s\n", sdk)
			f.Close()
		}
	}
	env := []string{}
	if sdk != "" {
		env = append(env, "ANDROID_HOME="+sdk, "ANDROID_SDK_ROOT="+sdk)
	}
	// expected versions come from the tree being built (committed values for a clean clone)
	rv, problems := project.Read(work, a.GradleFile, xcconfigOf(p), pbxprojOf(p))
	if rv.AndroidCode == 0 {
		return res, fail(apperr.Newf(apperr.CodeVersionSourceBad, "cannot read version source %s: %s", a.GradleFile, strings.Join(problems, "; ")))
	}
	wantVersion, wantCode := orDefault(expectVersion, rv.AndroidName), rv.AndroidCode
	if expectCode > 0 {
		wantCode = expectCode
	}
	gradle := filepath.Join(work, "gradlew")
	// Tests.
	tasks := testTasks
	if len(tasks) == 0 && test {
		tasks = a.TestTasks
	}
	if testTouched {
		t, terr := touchedModules(ctx, work, base, testTaskName)
		if terr != nil {
			return res, fail(terr)
		}
		tasks = append(tasks, t...)
	}
	if len(tasks) > 0 {
		if err := phase("tests", func() error {
			_, err := runProc(ctx, procSpec{Dir: work, Env: env, Name: gradle, Args: append(append([]string{"--console=plain"}, tasks...), "--continue"), Log: log, Label: "gradle tests"})
			sum := parseTestResults(work)
			sum.Tasks = tasks
			res.Tests = &sum
			if err == nil && (sum.Failures > 0 || sum.Errors > 0) {
				err = fmt.Errorf("%d test failures, %d errors", sum.Failures, sum.Errors)
			}
			return err
		}); err != nil {
			return res, fail(apperr.Wrap(apperr.CodeBuildFailed, fmt.Errorf("build failed: unit tests: %w (log %s; appctl build log %s)", err, log, st.ID)))
		}
	}
	// Signing: resolve before any long gradle run.
	ks, kerr := resolveKeystoreFor(alias, p, a, keystoreFiles)
	if kerr != nil {
		return res, fail(kerr)
	}
	res.Signing = &buildSigning{Keystore: filepath.Base(ks.Path), Alias: ks.Alias, SHA1: ks.SHA1, StoreSource: srcName(ks.StoreSource), KeySource: srcName(ks.KeySource)}
	storePW, keyPW := ks.Secrets()
	cleanupSigning := func() {}
	switch a.SigningMode {
	case "keystore.properties":
		propsPath := filepath.Join(work, orDefault(a.SigningPropsFile, filepath.Join(a.Module, "keystore.properties")))
		bak := ""
		if fileExists(propsPath) {
			bak = propsPath + ".appctl-bak"
			_ = os.Rename(propsPath, bak)
		}
		content := fmt.Sprintf("storeFile=%s\nstorePassword=%s\nkeyAlias=%s\nkeyPassword=%s\n", ks.Path, storePW, ks.Alias, keyPW)
		if err := os.WriteFile(propsPath, []byte(content), 0o600); err != nil {
			return res, fail(err)
		}
		cleanupSigning = func() {
			_ = os.Remove(propsPath)
			if bak != "" {
				_ = os.Rename(bak, propsPath)
			}
		}
	default:
		pfx := a.PropPrefix
		if pfx == "" {
			return res, fail(apperr.Newf(apperr.CodeProjectCheckFailed, "project check failed for %s: no gradle property prefix (appctl project set %s --prop-prefix X_RELEASE --yes)", alias, alias))
		}
		env = append(env, "ORG_GRADLE_PROJECT_"+pfx+"_KEYSTORE="+ks.Path, "ORG_GRADLE_PROJECT_"+pfx+"_STORE_PASSWORD="+storePW,
			"ORG_GRADLE_PROJECT_"+pfx+"_KEY_ALIAS="+ks.Alias, "ORG_GRADLE_PROJECT_"+pfx+"_KEY_PASSWORD="+keyPW)
	}
	defer cleanupSigning()
	task := orDefault(a.BuildTask, ":"+a.Module+":bundleRelease")
	if err := phase("bundle", func() error {
		_, err := runProc(ctx, procSpec{Dir: work, Env: env, Name: gradle, Args: []string{"--console=plain", task}, Log: log, Label: "gradle " + task})
		return err
	}); err != nil {
		return res, fail(apperr.Wrap(apperr.CodeBuildFailed, fmt.Errorf("build failed: gradle %s: %w (log %s; appctl build log %s)", task, err, log, st.ID)))
	}
	cleanupSigning()
	aab := filepath.Join(work, a.AABPath)
	if !fileExists(aab) {
		if m, _ := filepath.Glob(filepath.Join(work, a.Module, "build", "outputs", "bundle", "release", "*.aab")); len(m) > 0 {
			aab = m[0]
		}
	}
	info, err := play.ReadBundleInfo(aab)
	if err != nil {
		return res, fail(apperr.Newf(apperr.CodeBuildArtifactMismatch, "built artifact does not match: cannot read %s: %v", filepath.Base(aab), err))
	}
	signers, _ := play.ReadBundleSigners(aab)
	var gotSHA []string
	sigOK := false
	for _, s := range signers {
		gotSHA = append(gotSHA, s.SHA1)
		if ks.SHA1 != "" && s.SHA1 == ks.SHA1 {
			sigOK = true
		}
	}
	add := func(field, exp, act string, ok bool) { res.Verify = append(res.Verify, verifyRow{field, exp, act, ok}) }
	add("package", app.PlayPackage, info.Package, app.PlayPackage == "" || info.Package == app.PlayPackage)
	add("versionCode", fmt.Sprint(wantCode), fmt.Sprint(info.VersionCode), info.VersionCode == wantCode)
	add("versionName", wantVersion, info.VersionName, info.VersionName == wantVersion)
	add("signer_sha1", ks.SHA1, strings.Join(gotSHA, ","), sigOK)
	bad := []string{}
	for _, v := range res.Verify {
		if !v.OK {
			bad = append(bad, fmt.Sprintf("%s expected %s, found %s", v.Field, v.Expected, v.Actual))
		}
	}
	dest := artifactDir
	if dest == "" {
		dest = filepath.Join(journal.Dir(), "artifacts", alias, fmt.Sprintf("%s-%d", info.VersionName, info.VersionCode))
	}
	stable := filepath.Join(dest, fmt.Sprintf("%s-%s-%d.aab", alias, info.VersionName, info.VersionCode))
	if err := copyFile(aab, stable, 0o644); err != nil {
		return res, fail(err)
	}
	res.Artifact, res.SHA256 = stable, fileSHA256(stable)
	res.Artifacts = append(res.Artifacts, newArtifactRef(stable, "aab"))
	st.Artifact = stable
	st.save()
	recordAAB(stable, info)
	res.Next = []string{fmt.Sprintf("appctl upload --store google --app %s --file %s --track internal --notes-file <notes.txt> -o json", alias, stable)}
	if len(bad) > 0 {
		return res, fail(apperr.Newf(apperr.CodeBuildArtifactMismatch, "built artifact does not match: %s", strings.Join(bad, "; ")))
	}
	return res, nil
}

func readOrEmpty(p string) string { b, _ := os.ReadFile(p); return string(b) }

func newBuildIOS() *cobra.Command {
	var cleanOpt, keepClone bool
	var expectVersion, expectBuild, resume string
	var extra []string
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "ios <app>", Short: "Create an unsigned xcodebuild archive and verify bundle id, version and build inside it", Args: cobra.ExactArgs(1),
		Long: `Runs xcodebuild archive with CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO for the profile's project/workspace, scheme, configuration and
destination (generic/platform=iOS), then reads the archived app's Info.plist and checks CFBundleIdentifier, CFBundleShortVersionString and
CFBundleVersion against the profile and the repo (or --expect-*). Signing is NOT done here: appctl sign ios ships the archive to the
signing host. --clean-clone builds the committed HEAD from a clean clone (no worktrees). macOS with Xcode only. Logs:
$APPCTL_HOME/builds/<run-id>/xcodebuild.log; progress on stderr and in the journal.`,
		Example: `  appctl build ios cabinet-doors --clean-clone
  appctl build ios weekend-playbook --expect-version 1.1.0 --expect-build 3
  appctl build ios cabinet-doors --clean-clone --expect-build 99   # fails: BUILD_ARTIFACT_MISMATCH (build 99 not in the repo)`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("build ios"); err != nil {
				return die(err)
			}
			alias, _, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, err := loadProfile(alias)
			if err != nil {
				return die(err)
			}
			if p.IOS == nil {
				return die(apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for app %q on host %s: it has no iOS section", alias, config.HostAlias()))
			}
			repo := p.RepoPath()
			if repo == "" || !fileExists(repo) {
				return die(apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for app %q on host %s (repo path missing)", alias, config.HostAlias()))
			}
			res, err := runBuildIOS(alias, p, repo, buildIOSOpts{Clean: cleanOpt, KeepClone: keepClone, ExpectVersion: expectVersion, ExpectBuild: expectBuild, Resume: resume, Extra: extra, Timeout: timeout})
			if err != nil {
				return err
			}
			return render(res, func() {
				fmt.Printf("archived %s\n  archive %s\n", alias, res.Artifact)
			})
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&cleanOpt, "clean-clone", false, "Build a clean clone of committed HEAD (never a worktree)")
	fl.BoolVar(&keepClone, "keep-clone", false, "Keep the clean clone")
	fl.StringVar(&expectVersion, "expect-version", "", "Assert CFBundleShortVersionString (default: the repo's)")
	fl.StringVar(&expectBuild, "expect-build", "", "Assert CFBundleVersion (default: the repo's)")
	fl.StringVar(&resume, "resume", "", "Resume build run <id>")
	fl.StringSliceVar(&extra, "xcodebuild-arg", nil, "Extra xcodebuild argument (repeatable)")
	fl.DurationVar(&timeout, "timeout", 90*time.Minute, "Overall time limit")
	return cmd
}

type buildIOSOpts struct {
	Clean, KeepClone                   bool
	ExpectVersion, ExpectBuild, Resume string
	Extra                              []string
	Timeout                            time.Duration
}

// runBuildIOS is the unsigned-archive pipeline (shared by `build ios` and `release run`).
func runBuildIOS(alias string, p config.Profile, repo string, o buildIOSOpts) (res buildResult, err error) {
	jobDone := startJob("build ios", alias)
	defer func() { jobDone(err) }()
	cleanOpt, keepClone, expectVersion, expectBuild, resume, extra, timeout := o.Clean, o.KeepClone, o.ExpectVersion, o.ExpectBuild, o.Resume, o.Extra, o.Timeout
	setMode(envelope.ModeApplied)
	setStore("apple")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res = buildResult{App: alias, Platform: "ios", RunID: cur.id, CleanClone: cleanOpt, Verify: []verifyRow{}, Phases: []buildPhase{}}
	st := &buildState{ID: cur.id, App: alias, Platform: "ios", Done: map[string]bool{}}
	if resume != "" {
		if st, err = loadBuildState(resume); err != nil {
			return res, die(err)
		}
		res.RunID = st.ID
	}
	dir := filepath.Join(buildsDir(), st.ID)
	_ = os.MkdirAll(dir, 0o700)
	log := filepath.Join(dir, "xcodebuild.log")
	res.Log = log
	fail := func(err error) error {
		cur.result, cur.hasResult = res, true
		note("build run " + st.ID)
		return die(err)
	}
	if lines, gerr := gitStatus(repo); gerr == nil && len(lines) > 0 {
		res.DirtyPaths = len(lines)
		msg := fmt.Sprintf("working tree is dirty: %d changed paths in %s", len(lines), repo)
		if cleanOpt {
			msg += "; --clean-clone builds committed HEAD only, so they are EXCLUDED"
		} else {
			msg += "; they WILL be part of this archive. Use --clean-clone"
		}
		warn(apperr.CodeGitDirtyTree, msg)
		progress("WARNING: %s", msg)
	}
	work := repo
	if cleanOpt {
		work = filepath.Join(dir, "src")
		if st.Work != "" && fileExists(st.Work) {
			work = st.Work
		} else {
			c, err := cleanClone(ctx, repo, work, log)
			if err != nil {
				return res, fail(apperr.Wrap(apperr.CodeBuildFailed, fmt.Errorf("build failed: git clone: %w", err)))
			}
			res.Commit = c
		}
		st.Work = work
		st.save()
		if fileExists(filepath.Join(repo, "local.properties")) && !fileExists(filepath.Join(work, "local.properties")) {
			_ = copyFile(filepath.Join(repo, "local.properties"), filepath.Join(work, "local.properties"), 0o600)
		}
		if !keepClone {
			defer os.RemoveAll(work)
		}
	}
	res.Source = work
	i := p.IOS
	rv, _ := project.Read(work, "", i.XcconfigFile, i.PbxprojFile)
	wantVer, wantBuild := orDefault(expectVersion, rv.IOSVersion), orDefault(expectBuild, rv.IOSBuild)
	archive := filepath.Join(dir, orDefault(i.Scheme, "app")+".xcarchive")
	xargs := []string{}
	if i.Workspace != "" {
		xargs = append(xargs, "-workspace", filepath.Join(work, i.Workspace))
	} else {
		xargs = append(xargs, "-project", filepath.Join(work, i.Project))
	}
	xargs = append(xargs, "-scheme", i.Scheme, "-configuration", orDefault(i.Configuration, "Release"), "-destination", orDefault(i.Destination, "generic/platform=iOS"),
		"-archivePath", archive, "archive", "CODE_SIGNING_ALLOWED=NO", "CODE_SIGNING_REQUIRED=NO", "CODE_SIGN_IDENTITY=")
	xargs = append(xargs, extra...)
	if !st.Done["archive"] || !fileExists(archive) {
		t0 := time.Now()
		progress("build ios %s: xcodebuild archive ...", alias)
		_, err := runProc(ctx, procSpec{Dir: work, Name: "xcodebuild", Args: xargs, Log: log, Label: "xcodebuild archive"})
		res.Phases = append(res.Phases, buildPhase{Name: "archive", Status: map[bool]string{true: "done", false: "failed"}[err == nil], Seconds: int64(time.Since(t0).Seconds())})
		journalPhase("build ios:archive", alias, "apple", envelope.ModeApplied, err, "run "+st.ID)
		if err != nil {
			return res, fail(apperr.Wrap(apperr.CodeBuildFailed, fmt.Errorf("build failed: xcodebuild archive: %w (log %s; appctl build log %s)", err, log, st.ID)))
		}
		st.Done["archive"] = true
	} else {
		res.Phases = append(res.Phases, buildPhase{Name: "archive", Status: "skipped"})
	}
	infoPath := ""
	if m, _ := filepath.Glob(filepath.Join(archive, "Products", "Applications", "*.app", "Info.plist")); len(m) > 0 {
		infoPath = m[0]
	}
	raw, rerr := os.ReadFile(infoPath)
	if infoPath == "" || rerr != nil {
		return res, fail(apperr.Newf(apperr.CodeBuildArtifactMismatch, "built artifact does not match: no app Info.plist inside %s", archive))
	}
	info := altool.ParseInfoPlist(raw)
	add := func(f, e, a string) { res.Verify = append(res.Verify, verifyRow{f, e, a, e == "" || e == a}) }
	add("bundle_id", i.BundleID, info.BundleID)
	add("version", wantVer, info.Version)
	add("build", wantBuild, info.Build)
	res.Artifact, st.Artifact = archive, archive
	res.Artifacts = append(res.Artifacts, newArtifactRef(archive, "xcarchive"))
	st.save()
	var bad []string
	for _, v := range res.Verify {
		if !v.OK {
			bad = append(bad, fmt.Sprintf("%s expected %s, found %s", v.Field, v.Expected, v.Actual))
		}
	}
	res.Next = []string{fmt.Sprintf("appctl sign ios %s --archive %s --host %s -o json", alias, archive, orDefault(i.SigningHost, "mac-studio"))}
	if len(bad) > 0 {
		return res, fail(apperr.Newf(apperr.CodeBuildArtifactMismatch, "built artifact does not match: %s", strings.Join(bad, "; ")))
	}
	return res, nil
}

type buildLogResult struct {
	RunID string   `json:"run_id"`
	Files []string `json:"files"`
	Tail  string   `json:"tail"`
}

func newBuildLog() *cobra.Command {
	var tail int
	cmd := &cobra.Command{
		Use: "log <run-id>", Short: "Show the tail of a build run's log", Args: cobra.ExactArgs(1),
		Long: "Prints the last lines of the gradle or xcodebuild log of a build run (the run id is in the build result, the error note and the journal). Logs are redacted and kept under $APPCTL_HOME/builds/<run-id>/. Read-only; works while the build is still running.",
		Example: `  appctl build log bld-20261213-101500-ab12
  appctl build log bld-20261213-101500-ab12 --tail 200
  appctl build log nosuchrun   # fails: USAGE_ERROR (no such run)`,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := filepath.Join(buildsDir(), args[0])
			logs, _ := filepath.Glob(filepath.Join(dir, "*.log"))
			if len(logs) == 0 {
				return die(apperr.Usage("no build run %q under %s", args[0], buildsDir()))
			}
			var sb strings.Builder
			for _, l := range logs {
				lines := strings.Split(strings.TrimRight(readOrEmpty(l), "\n"), "\n")
				if len(lines) > tail {
					lines = lines[len(lines)-tail:]
				}
				sb.WriteString("== " + filepath.Base(l) + "\n" + strings.Join(lines, "\n") + "\n")
			}
			res := buildLogResult{RunID: args[0], Files: logs, Tail: sb.String()}
			return render(res, func() { fmt.Print(res.Tail) })
		},
	}
	cmd.Flags().IntVar(&tail, "tail", 80, "Number of lines")
	return cmd
}
