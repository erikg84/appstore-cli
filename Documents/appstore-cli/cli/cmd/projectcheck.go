package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/keystore"
	"github.com/dallaslabs/appctl/core/project"
)

func sortStrings(s []string) { sort.Strings(s) }

func cloneProfileJSON(p config.Profile) config.Profile {
	raw, _ := json.Marshal(p)
	var c config.Profile
	_ = json.Unmarshal(raw, &c)
	c.Source = p.Source
	return c
}

func userHome() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return os.TempDir()
	}
	return h
}

// gitStatus returns porcelain status lines of the repo (nil when clean or not a repo).
var gitStatus = func(repo string) ([]string, error) {
	res, err := runProc(context.Background(), procSpec{Dir: repo, Name: "git", Args: []string{"status", "--porcelain"}, Quiet: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(res.Tail, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out, nil
}

var gitRemoteURL = project.GitRemote

// locateKeystore finds the keystore file for a profile: the recorded path, else a file with a listed name, else any local keystore carrying the expected SHA1.
func locateKeystore(k config.Keystore) (path string, candidates []keystore.Candidate) {
	if p := config.ExpandHome(k.Path); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	home := userHome()
	dirs := keystore.DefaultSearchDirs(home)
	candidates = keystore.FindLocal(dirs, nil, k.ExpectedSHA1, otherHook(k))
	for _, c := range candidates {
		if c.Matches {
			return c.Path, candidates
		}
	}
	for _, c := range candidates {
		for _, n := range k.FileNames {
			if filepath.Base(c.Path) == n {
				return c.Path, candidates
			}
		}
	}
	return "", candidates
}

func runProjectChecks(alias string, app config.App, probe bool) projectCheckResult {
	res := projectCheckResult{App: alias, Verdict: "pass"}
	add := func(c projectCheck) {
		res.Checks = append(res.Checks, c)
		if c.Verdict == "fail" {
			res.Verdict = "fail"
		} else if c.Verdict == "warn" && res.Verdict == "pass" {
			res.Verdict = "warn"
		}
	}
	pass := func(n, s string, ev map[string]any) {
		add(projectCheck{Name: n, Verdict: "pass", Summary: s, Evidence: ev})
	}
	fail := func(n, s, fix, code string, ev map[string]any) {
		add(projectCheck{Name: n, Verdict: "fail", Summary: s, Fix: fix, Code: code, Evidence: ev})
	}
	warnc := func(n, s, fix string) { add(projectCheck{Name: n, Verdict: "warn", Summary: s, Fix: fix}) }
	skip := func(n, s string) { add(projectCheck{Name: n, Verdict: "skip", Summary: s}) }

	p, ok := config.LoadProfile(journalDirFn(), alias)
	if !ok {
		fail("profile.present", "no project profile for "+alias, "appctl project init "+alias+" --repo <path> --yes", apperr.CodeProjectProfileMissing, nil)
		return res
	}
	pass("profile.present", "profile source: "+p.Source, nil)
	repo := p.RepoPath()
	res.RepoPath = repo
	if repo == "" {
		fail("repo.path", "no repo recorded for host "+config.HostAlias(), "appctl project set "+alias+" --repo <path-on-this-host> --yes", apperr.CodeProjectProfileMissing, map[string]any{"hosts": repoHosts(p)})
		return res
	}
	if st, err := os.Stat(repo); err != nil || !st.IsDir() {
		fail("repo.path", "repo path does not exist: "+repo, "appctl project set "+alias+" --repo <path> --yes", apperr.CodeProjectProfileMissing, nil)
		return res
	}
	pass("repo.path", repo, map[string]any{"host": config.HostAlias()})
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		fail("repo.git", "not a git repository", "git -C "+repo+" init  (or point the profile at the real checkout)", "", nil)
	} else {
		url := gitRemoteURL(repo)
		owner := project.IsOwnerRemote(url)
		switch {
		case url == "":
			warnc("repo.git", "no origin remote; push is impossible", "git -C "+repo+" remote add origin <url>")
		case owner != p.OwnerRepo:
			warnc("repo.git", fmt.Sprintf("origin %s but profile owner_repo=%v", redactURL(url), p.OwnerRepo), fmt.Sprintf("appctl project set %s --owner-repo %v --yes", alias, owner))
		default:
			pass("repo.git", "origin "+redactURL(url), map[string]any{"owner_repo": owner})
		}
		if lines, err := gitStatus(repo); err == nil && len(lines) > 0 {
			warnc("repo.clean", fmt.Sprintf("working tree is dirty: %d changed paths (a --clean-clone build excludes them)", len(lines)), "appctl build android "+alias+" --clean-clone")
		} else if err == nil {
			pass("repo.clean", "working tree is clean", nil)
		}
	}
	versions, problems := project.Read(repo, gradleFileOf(p), xcconfigOf(p), pbxprojOf(p))
	if a := p.Android; a != nil {
		gf := filepath.Join(repo, a.GradleFile)
		raw, err := os.ReadFile(gf)
		switch {
		case a.GradleFile == "" || err != nil:
			fail("android.gradle", "gradle file not readable: "+a.GradleFile, "appctl project set "+alias+" --gradle-file <androidApp/build.gradle.kts> --yes", apperr.CodeVersionSourceBad, nil)
		default:
			if versions.AndroidCode == 0 {
				fail("android.gradle", strings.Join(problems, "; "), "make versionCode/versionName literals in "+a.GradleFile, apperr.CodeVersionSourceBad, nil)
			} else {
				pass("android.gradle", fmt.Sprintf("versionCode %d versionName %s", versions.AndroidCode, versions.AndroidName), map[string]any{"file": a.GradleFile})
			}
			if id := project.GradleAppID(string(raw)); id != "" && app.PlayPackage != "" {
				if id == app.PlayPackage {
					pass("registry.play_package", "applicationId matches the registry Play package", map[string]any{"package": id})
				} else {
					fail("registry.play_package", fmt.Sprintf("applicationId %s != registry Play package %s", id, app.PlayPackage), "fix core/config Apps entry or the gradle applicationId", "", nil)
				}
			}
		}
		if st, err := os.Stat(filepath.Join(repo, "gradlew")); err != nil || st.Mode()&0o111 == 0 {
			fail("android.gradlew", "gradlew missing or not executable", "chmod +x "+filepath.Join(repo, "gradlew"), apperr.CodeBuildFailed, nil)
		} else {
			pass("android.gradlew", "gradlew present", nil)
		}
		if _, err := lookPath("bundletool"); err != nil {
			warnc("android.bundletool", "bundletool is not installed (AAB inspection and APK size estimates are unavailable)", "brew install bundletool")
		} else {
			pass("android.bundletool", "bundletool found on PATH", map[string]any{"bundletool": true})
		}
		if sdk := androidSDK(repo); sdk == "" {
			warnc("android.sdk", "no Android SDK found (ANDROID_HOME, ANDROID_SDK_ROOT or sdk.dir in local.properties)", "export ANDROID_HOME=~/Library/Android/sdk  (appctl build writes local.properties for you)")
		} else {
			pass("android.sdk", "Android SDK located", nil)
		}
		checkKeystore(alias, a, add, pass, fail, warnc)
		for _, st := range staleDocKeystorePaths(repo, p) {
			warnc("android.keystore_doc", fmt.Sprintf("%s documents a keystore path that does not exist here: %s", st.File, st.Path), "update the doc to the real location: "+firstOr([]string{a.Keystore.Path}, "see appctl keystore find "+alias))
		}
	} else {
		skip("android.*", "app has no Android profile")
	}
	if i := p.IOS; i != nil {
		if i.Project == "" && i.Workspace == "" {
			fail("ios.project", "no Xcode project in the profile", "appctl project init "+alias+" --yes", "", nil)
		} else if _, err := os.Stat(filepath.Join(repo, orDefault(i.Project, i.Workspace))); err != nil {
			fail("ios.project", "Xcode project not found: "+i.Project, "appctl project set "+alias+" --xcode-project <path> --yes", "", nil)
		} else {
			pass("ios.project", i.Project+" scheme "+i.Scheme+" "+orDefault(i.Configuration, "Release"), nil)
		}
		if i.BundleID == "" {
			fail("ios.bundle_id", "no bundle id in the profile", "appctl project set "+alias+" --bundle-id <id> --yes", "", nil)
		} else {
			pass("ios.bundle_id", i.BundleID, nil)
		}
		if versions.IOSBuild == "" {
			fail("ios.versions", "no MARKETING_VERSION/CURRENT_PROJECT_VERSION in the xcconfig or pbxproj", "appctl project set "+alias+" --xcconfig <path> --yes", apperr.CodeVersionSourceBad, nil)
		} else {
			pass("ios.versions", fmt.Sprintf("version %s build %s (%s)", versions.IOSVersion, versions.IOSBuild, versions.Sources["ios"]), nil)
		}
		if i.TeamID == "" {
			warnc("ios.team_id", "no team id: exportArchive needs it", "appctl project set "+alias+" --team-id <TEAMID> --yes")
		} else {
			pass("ios.team_id", i.TeamID, nil)
		}
		if i.SigningHost == "" {
			fail("ios.signing_host", "no signing host recorded", "appctl project set "+alias+" --signing-host mac-studio --yes", "", nil)
		} else if probe {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			_, err := runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=8", i.SigningHost, "true"}, Quiet: true})
			cancel()
			if err != nil {
				fail("ios.signing_host", "ssh to "+i.SigningHost+" failed", "ssh -o BatchMode=yes "+i.SigningHost+" true", apperr.CodeSignHostUnreachable, nil)
			} else {
				pass("ios.signing_host", i.SigningHost+" reachable", nil)
			}
		} else {
			pass("ios.signing_host", i.SigningHost+" (not probed; add --probe-hosts)", nil)
		}
	} else {
		skip("ios.*", "app has no iOS profile")
	}
	checkTools(p, pass, warnc, fail)
	if p.Changelog != "" {
		if _, err := os.Stat(filepath.Join(repo, p.Changelog)); err != nil {
			warnc("notes.changelog", "CHANGELOG not found: "+p.Changelog, "appctl project set "+alias+" --changelog <path> --yes")
		} else {
			pass("notes.changelog", p.Changelog, nil)
		}
	}
	if p.Android != nil && p.Android.ChangelogDir != "" && versions.AndroidName != "" && p.IOS != nil && versions.IOSVersion != "" && versions.AndroidName != versions.IOSVersion {
		warnc("versions.consistent", fmt.Sprintf("Android versionName %s != iOS marketing version %s", versions.AndroidName, versions.IOSVersion), "appctl version bump "+alias+" --to <X.Y.Z> --yes")
	}
	return res
}

var journalDirFn = journal.Dir

func expandHome(p string) string { return config.ExpandHome(p) }

type staleDoc struct{ File, Path string }

var docKeystoreRe = regexp.MustCompile(`(?:~|/)[^\s"'` + "`" + `)(<>|]*\.(?:jks|keystore|p12)`)

// staleDocKeystorePaths finds keystore paths written in the repo's markdown docs that do not exist on this host.
func staleDocKeystorePaths(repo string, p config.Profile) []staleDoc {
	var out []staleDoc
	seen := map[string]bool{}
	files, _ := filepath.Glob(filepath.Join(repo, "*.md"))
	more, _ := filepath.Glob(filepath.Join(repo, "docs", "*.md"))
	for _, f := range append(files, more...) {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, m := range docKeystoreRe.FindAllString(string(raw), -1) {
			full := expandHome(m)
			if _, err := os.Stat(full); err != nil && !seen[m] {
				seen[m] = true
				rel, _ := filepath.Rel(repo, f)
				out = append(out, staleDoc{File: rel, Path: m})
			}
		}
	}
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

type toolReq struct {
	name, install string
	needs         func(config.Profile) bool
}

// checkTools reports missing helper tools with the install command. appctl depends on none of gh/git hosting CLIs.
func checkTools(p config.Profile, pass func(string, string, map[string]any), warnc func(string, string, string), fail func(string, string, string, string, map[string]any)) {
	reqs := []toolReq{
		{"git", "xcode-select --install", func(config.Profile) bool { return true }},
		{"java", "brew install --cask temurin", func(p config.Profile) bool { return p.Android != nil }},
		{"keytool", "brew install --cask temurin   (keytool ships with the JDK)", func(p config.Profile) bool { return p.Android != nil }},
		{"xcodebuild", "install Xcode from the App Store, then: sudo xcode-select -s /Applications/Xcode.app", func(p config.Profile) bool { return p.IOS != nil && runtime.GOOS == "darwin" }},
		{"ssh", "install OpenSSH client", func(p config.Profile) bool { return p.IOS != nil }},
	}
	var missing []string
	var fixes []string
	for _, r := range reqs {
		if !r.needs(p) {
			continue
		}
		if _, err := exec.LookPath(r.name); err != nil {
			missing = append(missing, r.name)
			fixes = append(fixes, r.name+": "+r.install)
		}
	}
	if len(missing) > 0 {
		warnc("tools.missing", "missing helper tools: "+strings.Join(missing, ", "), strings.Join(fixes, "; "))
	} else {
		pass("tools.present", "git/java/keytool/xcodebuild present as needed (gh is never required: appctl talks to git remotes directly)", nil)
	}
}

func androidSDK(repo string) string {
	if h, err := os.UserHomeDir(); err == nil {
		defer func() {}()
		if st, err := os.Stat(filepath.Join(h, "Library", "Android", "sdk")); err == nil && st.IsDir() {
			if os.Getenv("ANDROID_HOME") == "" && os.Getenv("ANDROID_SDK_ROOT") == "" {
				if raw, err := os.ReadFile(filepath.Join(repo, "local.properties")); err != nil || !strings.Contains(string(raw), "sdk.dir") {
					return filepath.Join(h, "Library", "Android", "sdk")
				}
			}
		}
	}
	for _, e := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(e); v != "" {
			return v
		}
	}
	if raw, err := os.ReadFile(filepath.Join(repo, "local.properties")); err == nil {
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "sdk.dir") {
				return strings.TrimSpace(strings.SplitN(l, "=", 2)[1])
			}
		}
	}
	return ""
}

func redactURL(u string) string {
	if i := strings.Index(u, "@"); i > 0 && strings.Contains(u[:i], "://") {
		return u[:strings.Index(u, "://")+3] + u[i+1:]
	}
	return u
}

func checkKeystore(alias string, a *config.AndroidProfile, add func(projectCheck), pass func(string, string, map[string]any), fail func(string, string, string, string, map[string]any), warnc func(string, string, string)) {
	k := a.Keystore
	path, cands := locateKeystore(k)
	exp := keystore.NormalizeSHA1(k.ExpectedSHA1)
	if exp == "" {
		if v, from := expectedUploadSHA1(alias, k); v != "" {
			exp = v
			add(projectCheck{Name: "android.expected_sha1", Verdict: "pass", Summary: "expected upload key SHA1 seeded from " + from, Fix: fmt.Sprintf("appctl project set %s --expected-sha1 %s --yes   (to pin it in the profile)", alias, v)})
		}
	}
	if path == "" {
		fail("android.keystore", "no keystore file found for "+alias, "appctl keystore find "+alias+" --hosts mac-studio", apperr.CodeKeystoreNotFound, map[string]any{"expected_sha1": exp, "searched": keystore.DefaultSearchDirs(userHome())})
		return
	}
	res, err := keystore.Resolve(keystore.Options{Path: path, Alias: orDefault(k.Alias, "upload"), Expected: exp, PreferStore: k.PasswordEnv, PreferKey: k.KeyPasswordEnv,
		Files: keystore.CredentialFiles(userHome()), Env: os.Getenv, Exec: keytoolExec})
	if err != nil && res == nil {
		fail("android.keystore", "cannot read "+path+": "+err.Error(), "appctl keystore find "+alias, apperr.CodeKeystoreNotFound, nil)
		return
	}
	ev := map[string]any{"path": path, "alias": res.Alias, "sha1": res.SHA1, "expected_sha1": exp}
	if exp != "" && k.Path != "" && path != "" && expandHome(k.Path) != path {
		warnc("android.keystore_path", fmt.Sprintf("profile path %s is stale: the keystore was found at %s", k.Path, path), fmt.Sprintf("appctl project check %s --record   (writes the found path into the profile)", alias))
	}
	switch {
	case err != nil:
		warnc("android.keystore", "keystore is not JKS ("+err.Error()+"); fingerprint check skipped", "appctl keystore verify "+alias)
		return
	case res.SHA1 == "" && res.StoreSource == nil:
		warnc("android.keystore", filepath.Base(path)+" is a PKCS12 store: its fingerprint can only be read with the password, and no credential source opened it", "export "+firstOr(k.PasswordEnv, "<PREFIX>_STORE_PASSWORD")+" then re-run; see appctl keystore resolve "+alias)
		return
	case exp == "":
		warnc("android.keystore", "no expected upload SHA1 in the profile; fingerprint not checked ("+res.SHA1+")", "appctl project set "+alias+" --expected-sha1 <SHA1> --yes")
	case !res.SHA1Match:
		fix := "appctl keystore find " + alias + " --hosts mac-studio"
		for _, c := range cands {
			if c.Matches {
				fix = fmt.Sprintf("appctl project set %s --keystore %s --alias %s --yes", alias, c.Path, c.Alias)
			}
		}
		fail("android.keystore", fmt.Sprintf("%s holds SHA1 %s, Play expects %s", filepath.Base(path), res.SHA1, exp), fix, apperr.CodeKeystoreWrongKey, ev)
		if k.Note != "" {
			warnc("android.keystore_manifest", k.Note, "")
		}
		return
	default:
		pass("android.keystore", filepath.Base(path)+" matches the expected upload key", ev)
	}
	switch {
	case res.StoreSource == nil:
		warnc("android.keystore_password", fmt.Sprintf("no credential source opened the keystore (%d candidates tried)", res.Tried), "export "+firstOr(k.PasswordEnv, "<PREFIX>_STORE_PASSWORD")+" in the shell (never paste the value); see appctl keystore resolve "+alias)
	case res.KeySource == nil:
		warnc("android.keystore_password", "store password found via "+res.StoreSource.String()+" but no key password", "export "+firstOr(k.KeyPasswordEnv, "<PREFIX>_KEY_PASSWORD"))
	default:
		pass("android.keystore_password", "store password via "+res.StoreSource.String()+", key password via "+res.KeySource.String(), nil)
	}
}

func firstOr(l []string, d string) string {
	if len(l) > 0 {
		return l[0]
	}
	return d
}

// keytoolExec is the seam for the real keytool (PKCS12 keystores).
var keytoolExec keystore.ExecFunc = keystore.DefaultExec

func otherHook(k config.Keystore) keystore.OtherHook {
	return func(path string) ([]string, []string) {
		return keystore.OpenOther(context.Background(), keytoolExec, path, keystore.Options{PreferStore: k.PasswordEnv, PreferKey: k.KeyPasswordEnv, Files: keystore.CredentialFiles(userHome())})
	}
}
