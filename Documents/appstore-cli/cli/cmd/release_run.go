package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/dallaslabs/appctl/core/project"
	"github.com/spf13/cobra"
)

type relFlags struct {
	Stores         []string `json:"stores"`
	Notes          string   `json:"notes,omitempty"`
	NotesFile      string   `json:"notes_file,omitempty"`
	FromCleanClone bool     `json:"from_clean_clone"`
	Commit         bool     `json:"commit"`
	Push           bool     `json:"push"`
	CommitDirty    bool     `json:"commit_dirty"`
	AllowDirty     bool     `json:"allow_dirty"`
	Test           bool     `json:"test"`
	AndroidTrack   string   `json:"android_track"`
	PromoteTo      string   `json:"promote_to,omitempty"`
	RolloutPct     float64  `json:"rollout_percent,omitempty"`
	Phased         bool     `json:"phased_release"`
	ReleaseType    string   `json:"release_type,omitempty"`
	Encryption     bool     `json:"uses_non_exempt_encryption"`
	Locales        []string `json:"locales,omitempty"`
	SkipDiagnose   bool     `json:"skip_diagnose"`
	SkipVerify     bool     `json:"skip_verify"`
	SigningHost    string   `json:"signing_host,omitempty"`
	AndroidCode    int64    `json:"android_code,omitempty"`
	IOSBuild       int      `json:"ios_build,omitempty"`
	WaitTimeout    string   `json:"wait_timeout,omitempty"`
}

type relStep struct {
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Store    string            `json:"store,omitempty"`
	Status   string            `json:"status"` // pending | would-run | done | skipped | blocked | failed
	Detail   string            `json:"detail,omitempty"`
	Plan     string            `json:"plan,omitempty"`
	Error    string            `json:"error_code,omitempty"`
	Next     []string          `json:"next_actions,omitempty"`
	Evidence map[string]string `json:"evidence,omitempty"`
	Updated  string            `json:"updated,omitempty"`
}

type relRun struct {
	ID          string            `json:"run_id"`
	App         string            `json:"app"`
	Version     string            `json:"version"`
	AndroidCode int64             `json:"android_version_code,omitempty"`
	IOSBuild    string            `json:"ios_build,omitempty"`
	Status      string            `json:"status"` // planned | running | blocked | failed | done | aborted
	Flags       relFlags          `json:"flags"`
	Steps       []*relStep        `json:"steps"`
	Artifacts   map[string]string `json:"artifacts,omitempty"`
	BumpFiles   []string          `json:"bump_files,omitempty"`
	OpenEdits   []string          `json:"open_play_edits,omitempty"`
	Blocked     *humanBlock       `json:"blocked,omitempty"`
	Created     string            `json:"created"`
	UpdatedAt   string            `json:"updated"`
	Resume      string            `json:"resume_command,omitempty"`
}

func runsDir() string { return filepath.Join(journal.Dir(), "runs") }

func (r *relRun) save() {
	r.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = os.MkdirAll(runsDir(), 0o700)
	raw, _ := json.MarshalIndent(r, "", "  ")
	tmp := filepath.Join(runsDir(), r.ID+".json.tmp")
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(runsDir(), r.ID+".json"))
	}
}

func loadRun(id string) (*relRun, error) {
	raw, err := os.ReadFile(filepath.Join(runsDir(), id+".json"))
	if err != nil {
		return nil, apperr.Newf(apperr.CodeReleaseRunNotFound, "no release run %q (see appctl release runs)", id)
	}
	var r relRun
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if r.Artifacts == nil {
		r.Artifacts = map[string]string{}
	}
	return &r, nil
}

func listRuns() []*relRun {
	files, _ := filepath.Glob(filepath.Join(runsDir(), "*.json"))
	var out []*relRun
	for _, f := range files {
		if r, err := loadRun(strings.TrimSuffix(filepath.Base(f), ".json")); err == nil {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

type relCtx struct {
	run    *relRun
	alias  string
	app    config.App
	prof   config.Profile
	repo   string
	ctx    context.Context
	dry    bool
	ascCl  *asc.Client
	playCl *play.Client
}

func (rc *relCtx) has(store string) bool {
	for _, s := range rc.run.Flags.Stores {
		if s == store {
			return true
		}
	}
	return false
}

func (rc *relCtx) asc() *asc.Client {
	if rc.ascCl == nil {
		rc.ascCl = newASCClient()
	}
	return rc.ascCl
}

func (rc *relCtx) play() (*play.Client, error) {
	if rc.playCl == nil {
		c, err := newPlayClient()
		if err != nil {
			return nil, err
		}
		rc.playCl = c
	}
	return rc.playCl, nil
}

func (rc *relCtx) notes() string {
	t, _ := loadText(rc.run.Flags.Notes, rc.run.Flags.NotesFile, "notes", "notes-file")
	return t
}

type stepDef struct {
	id, title, store string
	check            func(rc *relCtx) (done bool, detail string, err error)
	plan             func(rc *relCtx) string
	run              func(rc *relCtx) (detail string, err error)
}

func humanErr(msg string, actions ...apperr.NextAction) *apperr.Error {
	e := apperr.Newf(apperr.CodeHumanActionRequired, "human action required: %s", msg)
	e.NextActions = actions
	return e
}

func releaseSteps() []stepDef {
	return []stepDef{
		{id: "preflight", title: "Preflight: project check, diagnose, version collisions",
			plan: func(rc *relCtx) string {
				return "run project check, appctl diagnose (credentials, registry, store access) and read Play/App Store versions; changes nothing"
			},
			run: stepPreflight},
		{id: "version", title: "Bump version sources, release notes and CHANGELOG",
			check: checkVersion,
			plan: func(rc *relCtx) string {
				return fmt.Sprintf("appctl version bump %s --to %s (next free codes from the stores AND the repo; writes gradle/xcconfig, Play changelog, iOS release notes, CHANGELOG)", rc.alias, rc.run.Version)
			},
			run: stepVersion},
		{id: "commit", title: "Commit (and push main) the version bump",
			check: checkCommit,
			plan: func(rc *relCtx) string {
				if rc.run.Flags.Push {
					return "git commit exactly the bumped files, then git push origin main (owner repos only; no PR, no force, no worktree)"
				}
				return "git commit exactly the bumped files (local only)"
			},
			run: stepCommit},
		{id: "build_android", title: "Build and verify the signed AAB", store: "google",
			check: checkArtifactAAB,
			plan: func(rc *relCtx) string {
				return "appctl build android " + rc.alias + cleanFlag(rc) + " (keystore resolved by fingerprint; AAB verified for versionCode/versionName/signer)"
			},
			run: stepBuildAndroid},
		{id: "upload_android", title: "Upload the AAB to Google Play and commit the release", store: "google",
			check: checkUploadAndroid,
			plan: func(rc *relCtx) string {
				return fmt.Sprintf("upload to Play track %s (validate, then commit the edit)", rc.run.Flags.AndroidTrack)
			},
			run: stepUploadAndroid},
		{id: "promote_android", title: "Promote / roll out on Google Play", store: "google",
			check: checkPromoteAndroid,
			plan: func(rc *relCtx) string {
				return fmt.Sprintf("promote %s -> %s%s", rc.run.Flags.AndroidTrack, rc.run.Flags.PromoteTo, rolloutText(rc.run.Flags))
			},
			run: stepPromoteAndroid},
		{id: "build_ios", title: "Create and verify the unsigned iOS archive", store: "apple",
			check: checkArchive,
			plan: func(rc *relCtx) string {
				return "appctl build ios " + rc.alias + cleanFlag(rc) + " (unsigned archive; bundle id/version/build verified inside it)"
			},
			run: stepBuildIOS},
		{id: "sign_ios", title: "Export a signed IPA on the signing host and validate it", store: "apple",
			check: checkIPA,
			plan: func(rc *relCtx) string {
				return "appctl sign ios --host " + orDefault(rc.run.Flags.SigningHost, orDefault(rc.prof.IOS.SigningHost, "mac-studio")) + " (certs/profiles checked first, never created; a locked keychain pauses for the human)"
			},
			run: stepSignIOS},
		{id: "upload_ios", title: "Validate and deliver the IPA to App Store Connect", store: "apple",
			check: checkUploadIOS,
			plan:  func(rc *relCtx) string { return "altool --validate-app, then altool --upload-app" },
			run:   stepUploadIOS},
		{id: "wait_ios", title: "Wait for App Store Connect to process the build", store: "apple",
			check: checkBuildProcessed,
			plan:  func(rc *relCtx) string { return "poll the build until processingState is VALID" },
			run:   stepWaitIOS},
		{id: "submit_ios", title: "Attach the build and submit the version for review", store: "apple",
			check: checkSubmitted,
			plan: func(rc *relCtx) string {
				return "age-rating gap check, then appctl submit (create/rename version, localization PATCH, attach build, export compliance, review submission)" + map[bool]string{true: ", phased release", false: ""}[rc.run.Flags.Phased]
			},
			run: stepSubmitIOS},
		{id: "verify", title: "Verify expected vs live versions on both stores",
			plan: func(rc *relCtx) string { return "appctl release verify (read-only)" },
			run: func(rc *relCtx) (string, error) {
				rows := verifyRelease(rc.ctx, rc.alias, rc.app, rc.run)
				var bad []string
				for _, r := range rows {
					if !r.OK && !r.Pending {
						bad = append(bad, fmt.Sprintf("%s expected %s, found %s", r.Store, r.Expected, r.Actual))
					}
				}
				if len(bad) > 0 {
					return "", apperr.Newf(apperr.CodeReleaseVerifyMismatch, "release verify: live version does not match: %s", strings.Join(bad, "; "))
				}
				var parts []string
				for _, r := range rows {
					parts = append(parts, fmt.Sprintf("%s: %s", r.Store, r.Actual))
				}
				return strings.Join(parts, "; "), nil
			}},
	}
}

func cleanFlag(rc *relCtx) string {
	if rc.run.Flags.FromCleanClone {
		return " --clean-clone"
	}
	return ""
}

func rolloutText(f relFlags) string {
	if f.RolloutPct > 0 {
		return fmt.Sprintf(" at %.0f%% staged rollout", f.RolloutPct)
	}
	return ""
}

func stepApplies(rc *relCtx, d stepDef) bool {
	switch d.store {
	case "google":
		if !rc.has("google") {
			return false
		}
		if d.id == "promote_android" && rc.run.Flags.PromoteTo == "" {
			return false
		}
		return true
	case "apple":
		return rc.has("apple")
	}
	if d.id == "verify" {
		return !rc.run.Flags.SkipVerify
	}
	if d.id == "commit" {
		return rc.run.Flags.Commit || rc.run.Flags.Push || rc.run.Flags.CommitDirty
	}
	return true
}

// ── step implementations ────────────────────────────────────────────────

func stepPreflight(rc *relCtx) (string, error) {
	pc := runProjectChecks(rc.alias, rc.app, false)
	var fatal []string
	for _, c := range pc.Checks {
		if c.Verdict != "fail" {
			continue
		}
		if strings.HasPrefix(c.Name, "android.") && !rc.has("google") || strings.HasPrefix(c.Name, "ios.") && !rc.has("apple") {
			continue
		}
		fatal = append(fatal, c.Name+" ("+c.Summary+")")
	}
	if len(fatal) > 0 {
		e := apperr.Newf(apperr.CodeProjectCheckFailed, "project check failed for %s: %d failing checks (%s)", rc.alias, len(fatal), strings.Join(fatal, "; "))
		for _, c := range pc.Checks {
			if c.Verdict == "fail" && c.Fix != "" && strings.HasPrefix(c.Fix, "appctl ") {
				e.NextActions = append(e.NextActions, apperr.NextAction{Command: c.Fix, Why: c.Name + ": " + c.Summary})
			}
		}
		e.NextActions = append(e.NextActions, apperr.NextAction{Command: "appctl project check " + rc.alias, Why: "per-check evidence and fixes"})
		return "", e
	}
	if derr := dirtyTreeError(rc); derr != nil {
		return "", derr
	}
	detail := "project check ok"
	if !rc.run.Flags.SkipDiagnose {
		d := &diagnoser{creds: config.Load(), now: nowFn(), byName: map[string]diagnoseCheck{}, ctx: rc.ctx, alias: rc.alias, app: rc.app, haveApp: true,
			apple: rc.has("apple") && rc.app.ASCAppID != "", google: rc.has("google") && rc.app.PlayPackage != ""}
		d.run(nil)
		var stores []string
		if d.apple {
			stores = append(stores, "apple")
		}
		if d.google {
			stores = append(stores, "google")
		}
		res := d.result(stores)
		var dfatal []string
		for _, c := range res.Checks {
			if c.Verdict != "fail" {
				continue
			}
			for _, pfx := range []string{"credentials.", "registry.", "apple.app_record", "play.access", "asc.agreements"} {
				if strings.HasPrefix(c.Name, pfx) {
					dfatal = append(dfatal, c.Name+": "+c.Summary)
				}
			}
		}
		if len(dfatal) > 0 {
			e := apperr.Newf(apperr.CodeDiagChecksFailed, "diagnose: %d blocking checks failed (%s)", len(dfatal), strings.Join(dfatal, "; "))
			e.NextActions = []apperr.NextAction{{Command: "appctl diagnose " + rc.alias, Why: "full ranked causes and fixes"}}
			return "", e
		}
		detail += fmt.Sprintf("; diagnose %s", res.Verdict)
	}
	g, a := gatherStoreVersions(rc.ctx, rc.alias, rc.app)
	rv, _ := project.Read(rc.repo, gradleFileOf(rc.prof), xcconfigOf(rc.prof), pbxprojOf(rc.prof))
	show := computeVersionShow(rc.alias, rv, g, a)
	if rc.run.AndroidCode == 0 && rc.has("google") {
		rc.run.AndroidCode = show.NextFree.AndroidCode
	}
	if rc.run.IOSBuild == "" && rc.has("apple") && show.NextFree.IOSBuild > 0 {
		rc.run.IOSBuild = strconv.Itoa(show.NextFree.IOSBuild)
	}
	return detail + fmt.Sprintf("; next free android %d ios %d", show.NextFree.AndroidCode, show.NextFree.IOSBuild), nil
}

func versionTargets(rc *relCtx) (project.Versions, bool) {
	rv, _ := project.Read(rc.repo, gradleFileOf(rc.prof), xcconfigOf(rc.prof), pbxprojOf(rc.prof))
	ok := true
	if rc.has("google") && rc.prof.Android != nil && rv.AndroidName != rc.run.Version {
		ok = false
	}
	if rc.has("apple") && rc.prof.IOS != nil && rv.IOSVersion != rc.run.Version {
		ok = false
	}
	return rv, ok
}

func checkVersion(rc *relCtx) (bool, string, error) {
	rv, ok := versionTargets(rc)
	if !ok {
		return false, "", nil
	}
	if rc.run.Flags.AndroidCode > 0 && rv.AndroidCode != rc.run.Flags.AndroidCode {
		return false, "", nil
	}
	rc.run.AndroidCode, rc.run.IOSBuild = rv.AndroidCode, rv.IOSBuild
	return true, fmt.Sprintf("repo already at %s (versionCode %d, build %s)", rc.run.Version, rv.AndroidCode, rv.IOSBuild), nil
}

func bumpOptsFor(rc *relCtx, write bool) bumpOpts {
	f := rc.run.Flags
	return bumpOpts{To: rc.run.Version, Notes: f.Notes, NotesFile: f.NotesFile, AndroidCode: f.AndroidCode, IOSBuild: f.IOSBuild, Yes: write, DryRun: !write, Quiet: true}
}

func stepVersion(rc *relCtx) (string, error) {
	if rc.notes() == "" {
		return "", apperr.Usage("--notes-file (or --notes) is required to bump the version: release notes feed the Play changelog, App Store What's New and CHANGELOG")
	}
	res, err := runBump(rc.alias, rc.app, rc.prof, rc.repo, bumpOptsFor(rc, true))
	if err != nil {
		return "", err
	}
	rc.run.AndroidCode, rc.run.IOSBuild = res.AndroidCode, res.IOSBuild
	for _, c := range res.Changes {
		rc.run.BumpFiles = append(rc.run.BumpFiles, c.File)
	}
	return fmt.Sprintf("bumped %d files to %s (android %d, ios %s)", len(res.Changes), rc.run.Version, res.AndroidCode, res.IOSBuild), nil
}

// defaultCommitIgnore are build outputs that are never committed by --commit-dirty.
var defaultCommitIgnore = []string{"*.aab", "*.apk", "*.ipa", "*.xcarchive", "mapping.txt", "build/", ".gradle/", ".DS_Store", "local.properties", "keystore.properties", "*.jks", "*.keystore", "*.p12", "*.p8"}

func ignoredPath(p string, patterns []string) bool {
	for _, pat := range patterns {
		if strings.HasSuffix(pat, "/") {
			d := strings.TrimSuffix(pat, "/")
			if strings.HasPrefix(p, d+"/") || strings.Contains(p, "/"+d+"/") {
				return true
			}
			continue
		}
		if ok, _ := filepath.Match(pat, filepath.Base(p)); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, p); ok {
			return true
		}
	}
	return false
}

// dirtyPaths lists changed paths of the repo, minus build outputs and the files this run bumped.
func dirtyPaths(rc *relCtx) []string {
	lines, err := gitStatus(rc.repo)
	if err != nil {
		return nil
	}
	ign := append(append([]string{}, defaultCommitIgnore...), rc.prof.CommitIgnore...)
	bumped := map[string]bool{}
	for _, b := range rc.run.BumpFiles {
		bumped[b] = true
	}
	var out []string
	for _, l := range lines {
		if len(l) < 4 {
			continue
		}
		p := strings.Trim(strings.TrimSpace(l[3:]), `"`)
		if i := strings.Index(p, " -> "); i >= 0 {
			p = p[i+4:]
		}
		if bumped[p] || ignoredPath(p, ign) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// dirtyTreeError offers exactly two ways forward when uncommitted work exists.
func dirtyTreeError(rc *relCtx) error {
	f := rc.run.Flags
	if f.CommitDirty || f.AllowDirty || f.FromCleanClone {
		return nil
	}
	d := dirtyPaths(rc)
	if len(d) == 0 {
		return nil
	}
	shown := d
	if len(shown) > 8 {
		shown = append(append([]string{}, d[:8]...), fmt.Sprintf("... and %d more", len(d)-8))
	}
	base := fmt.Sprintf("appctl release run %s --version %s", rc.alias, rc.run.Version)
	if f.NotesFile != "" {
		base += " --notes-file " + f.NotesFile
	}
	if len(f.Stores) == 1 {
		base += " --stores " + f.Stores[0]
	}
	e := apperr.Newf(apperr.CodeGitDirtyTree, "working tree is dirty: %d uncommitted path(s) in %s: %s", len(d), rc.repo, strings.Join(shown, ", "))
	e.NextActions = []apperr.NextAction{
		{Command: base + " --commit-dirty --yes", Why: "the uncommitted work IS part of this release: commit it (generated message, build outputs excluded) and build it"},
		{Command: base + " --from-clean-clone --commit --yes", Why: "build WITHOUT the uncommitted work: only the committed HEAD plus the version bump"},
	}
	return e
}

func commitFiles(rc *relCtx) []string {
	files := append([]string{}, rc.run.BumpFiles...)
	if rc.run.Flags.CommitDirty {
		files = append(files, dirtyPaths(rc)...)
	}
	return files
}

func checkCommit(rc *relCtx) (bool, string, error) {
	if len(rc.run.BumpFiles) == 0 && !rc.run.Flags.CommitDirty {
		// Nothing was bumped by this run: the files are whatever the profile names.
		return true, "no version files changed by this run", nil
	}
	out, err := git(rc.ctx, rc.repo, append([]string{"status", "--porcelain", "--"}, commitFiles(rc)...)...)
	if err != nil {
		return false, "", err
	}
	if strings.TrimSpace(out) == "" {
		if rc.run.Flags.Push {
			if ahead, _ := git(rc.ctx, rc.repo, "rev-list", "--count", "origin/main..HEAD"); strings.TrimSpace(ahead) != "" && strings.TrimSpace(ahead) != "0" {
				return false, "", nil
			}
		}
		return true, "version files already committed", nil
	}
	return false, "", nil
}

func stepCommit(rc *relCtx) (string, error) {
	msg := fmt.Sprintf("release: %s (android code %d, ios build %s)", rc.run.Version, rc.run.AndroidCode, orDefault(rc.run.IOSBuild, "-"))
	if rc.run.Flags.CommitDirty {
		msg += "\n\nIncludes uncommitted work present at release time (appctl release run --commit-dirty)."
	}
	gr, err := commitAndPush(rc.ctx, rc.repo, rc.prof, commitFiles(rc), msg, rc.run.Flags.Push)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("commit %s pushed=%v", orDefault(gr.Commit, "-"), gr.Pushed), nil
}

func aabMatches(path string, code int64, name string) bool {
	info, err := play.ReadBundleInfo(path)
	return err == nil && info.VersionCode == code && info.VersionName == name
}

func checkArtifactAAB(rc *relCtx) (bool, string, error) {
	if p := rc.run.Artifacts["aab"]; p != "" && aabMatches(p, rc.run.AndroidCode, rc.run.Version) {
		return true, "verified AAB present: " + filepath.Base(p), nil
	}
	return false, "", nil
}

func stepBuildAndroid(rc *relCtx) (string, error) {
	res, err := runBuildAndroid(rc.alias, rc.app, rc.prof, rc.prof.Android, rc.repo, buildAndroidOpts{Clean: rc.run.Flags.FromCleanClone, Test: rc.run.Flags.Test,
		ExpectVersion: rc.run.Version, ExpectCode: rc.run.AndroidCode, Timeout: 90 * time.Minute, Base: "HEAD~1", TestTaskName: "testDebugUnitTest"})
	if err != nil {
		return "", err
	}
	rc.run.Artifacts["aab"] = res.Artifact
	return fmt.Sprintf("built %s (sha256 %s)", filepath.Base(res.Artifact), trim(res.SHA256, 12)), nil
}

func playHistory(rc *relCtx) (*play.PlayHistory, error) {
	c, err := rc.play()
	if err != nil {
		return nil, err
	}
	return c.ReadHistory(rc.ctx, rc.app.PlayPackage)
}

func checkUploadAndroid(rc *relCtx) (bool, string, error) {
	h, err := playHistory(rc)
	if err != nil {
		return false, "", err
	}
	for _, b := range h.Bundles {
		if b.VersionCode == rc.run.AndroidCode {
			return true, fmt.Sprintf("versionCode %d is already uploaded to Play", rc.run.AndroidCode), nil
		}
	}
	for _, r := range h.Releases {
		for _, c := range r.VersionCodes {
			if c == rc.run.AndroidCode {
				return true, fmt.Sprintf("versionCode %d already on track %s", c, r.Track), nil
			}
		}
	}
	return false, "", nil
}

func stepUploadAndroid(rc *relCtx) (string, error) {
	aab := rc.run.Artifacts["aab"]
	if aab == "" {
		return "", apperr.Usage("no verified AAB recorded for this run: re-run the build_android step")
	}
	c, err := rc.play()
	if err != nil {
		return "", err
	}
	notes := rc.notes()
	if len([]rune(notes)) > maxPlayNotesChars {
		notes = string([]rune(notes)[:maxPlayNotesChars])
	}
	opts := play.UploadOptions{Package: rc.app.PlayPackage, File: aab, Track: rc.run.Flags.AndroidTrack, Notes: notes, NotesLang: "en-US", Commit: false}
	if _, err := c.UploadBundle(rc.ctx, opts); err != nil { // validate first; the edit is deleted
		return "", androidUploadError(rc, err)
	}
	opts.Commit = true
	rep, err := c.UploadBundle(rc.ctx, opts)
	if rep != nil && rep.EditID != "" && !rep.Committed {
		rc.run.OpenEdits = append(rc.run.OpenEdits, rep.EditID)
		rc.run.save()
	}
	if err != nil {
		return "", androidUploadError(rc, err)
	}
	recordUpstream(func(u *journal.Upstream) {
		u.PlayEditID, u.VersionCodes, u.Track = rep.EditID, []int64{rep.VersionCode}, rep.Track
	})
	return fmt.Sprintf("committed versionCode %d to %s (edit %s)", rep.VersionCode, rep.Track, rep.EditID), nil
}

// androidUploadError turns Play's wrong-key / used-versionCode failures into recoveries.
func androidUploadError(rc *relCtx, err error) error {
	e := apperr.Classify(err, "google", map[string]string{"app": rc.alias})
	switch e.Code {
	case apperr.CodePlayWrongSigningKey:
		e.NextActions = append([]apperr.NextAction{
			{Command: "appctl keystore find " + rc.alias + " --hosts mac-studio", Why: "find the keystore holding the SHA1 Play expects (error.upstream.fields.expected_sha1)"},
			{Command: "appctl keystore verify " + rc.alias, Why: "compare the profile keystore with the expected upload key"},
			{Command: "appctl release resume " + rc.run.ID + " --yes", Why: "after fixing the keystore: rebuild and upload again"},
		}, e.NextActions...)
	case apperr.CodePlayVersionCodeUsed:
		e.NextActions = append([]apperr.NextAction{{Command: "appctl version show " + rc.alias, Why: "next free versionCode across Play and the repo"}}, e.NextActions...)
	}
	return e
}

func checkPromoteAndroid(rc *relCtx) (bool, string, error) {
	h, err := playHistory(rc)
	if err != nil {
		return false, "", err
	}
	for _, r := range h.Releases {
		if r.Track == rc.run.Flags.PromoteTo {
			for _, c := range r.VersionCodes {
				if c == rc.run.AndroidCode {
					return true, fmt.Sprintf("versionCode %d already on %s (%s)", c, r.Track, r.Status), nil
				}
			}
		}
	}
	return false, "", nil
}

func stepPromoteAndroid(rc *relCtx) (string, error) {
	c, err := rc.play()
	if err != nil {
		return "", err
	}
	f := rc.run.Flags
	status := ""
	if f.RolloutPct > 0 && f.RolloutPct < 100 {
		status = "inProgress"
	}
	rep, err := c.PromoteRelease(rc.ctx, play.PromoteOptions{Package: rc.app.PlayPackage, From: f.AndroidTrack, To: f.PromoteTo, Status: status, Commit: true})
	if err != nil {
		return "", apperr.Classify(err, "google", map[string]string{"app": rc.alias})
	}
	detail := fmt.Sprintf("promoted %v to %s", rep.VersionCodes, rep.To)
	if f.RolloutPct > 0 && f.RolloutPct < 100 {
		if _, err := c.ChangeRollout(rc.ctx, play.RolloutOptions{Package: rc.app.PlayPackage, Track: f.PromoteTo, Action: "set", Fraction: f.RolloutPct / 100, Commit: true}); err != nil {
			return detail, apperr.Classify(err, "google", map[string]string{"app": rc.alias})
		}
		detail += fmt.Sprintf(" at %.0f%%", f.RolloutPct)
	}
	return detail, nil
}

func checkArchive(rc *relCtx) (bool, string, error) {
	p := rc.run.Artifacts["archive"]
	if p == "" {
		return false, "", nil
	}
	if m, _ := filepath.Glob(filepath.Join(p, "Products", "Applications", "*.app", "Info.plist")); len(m) > 0 {
		info := altool.ParseInfoPlist([]byte(readOrEmpty(m[0])))
		if info.Version == rc.run.Version && info.Build == rc.run.IOSBuild {
			return true, "archive present: " + filepath.Base(p), nil
		}
	}
	return false, "", nil
}

func stepBuildIOS(rc *relCtx) (string, error) {
	res, err := runBuildIOS(rc.alias, rc.prof, rc.repo, buildIOSOpts{Clean: rc.run.Flags.FromCleanClone, ExpectVersion: rc.run.Version, ExpectBuild: rc.run.IOSBuild, Timeout: 90 * time.Minute})
	if err != nil {
		return "", err
	}
	rc.run.Artifacts["archive"] = res.Artifact
	return "archived " + filepath.Base(res.Artifact), nil
}

func checkIPA(rc *relCtx) (bool, string, error) {
	p := rc.run.Artifacts["ipa"]
	if p == "" {
		return false, "", nil
	}
	if info, err := altool.ReadIPAInfo(p); err == nil && info.Version == rc.run.Version && info.Build == rc.run.IOSBuild {
		return true, "validated IPA present: " + filepath.Base(p), nil
	}
	return false, "", nil
}

func stepSignIOS(rc *relCtx) (string, error) {
	o := signOpts{App: rc.alias, Archive: rc.run.Artifacts["archive"], Host: rc.run.Flags.SigningHost, Yes: true, Timeout: 60 * time.Minute}
	if id := rc.run.Artifacts["sign_run"]; id != "" {
		o.Resume = id
	}
	res, err := runSignIOS(o)
	if res.RunID != "" {
		rc.run.Artifacts["sign_run"] = res.RunID
	}
	if err != nil {
		if res.Blocked != nil {
			rc.run.Blocked = res.Blocked
		}
		return "", err
	}
	rc.run.Artifacts["ipa"] = res.IPA
	return "signed and validated " + filepath.Base(res.IPA), nil
}

func (rc *relCtx) findBuild() (*asc.BuildRef, error) {
	return rc.asc().FindBuild(rc.app.ASCAppID, rc.run.Version, rc.run.IOSBuild)
}

func checkUploadIOS(rc *relCtx) (bool, string, error) {
	b, err := rc.findBuild()
	if err != nil {
		return false, "", err
	}
	if b != nil {
		return true, fmt.Sprintf("build %s of %s is already in App Store Connect (%s)", b.Number, rc.run.Version, b.ProcessingState), nil
	}
	return false, "", nil
}

func stepUploadIOS(rc *relCtx) (string, error) {
	ipa := rc.run.Artifacts["ipa"]
	if ipa == "" {
		return "", apperr.Usage("no validated IPA recorded for this run: re-run the sign_ios step")
	}
	creds := config.Load()
	opts := altool.Options{File: ipa, KeyID: creds.ASCKeyID, IssuerID: creds.ASCIssuerID, KeyFile: creds.ASCKeyFile, Validate: true}
	tuneAltool(&opts)
	if _, err := altool.Run(rc.ctx, opts); err != nil {
		return "", err
	}
	opts.Validate = false
	if _, err := altool.Run(rc.ctx, opts); err != nil {
		return "", err
	}
	return "delivered " + filepath.Base(ipa), nil
}

func checkBuildProcessed(rc *relCtx) (bool, string, error) {
	b, err := rc.findBuild()
	if err != nil {
		return false, "", err
	}
	if b != nil && b.ProcessingState == "VALID" {
		return true, "build is VALID", nil
	}
	return false, "", nil
}

var waitInterval = 30 * time.Second

func stepWaitIOS(rc *relCtx) (string, error) {
	timeout := 60 * time.Minute
	if d, err := time.ParseDuration(rc.run.Flags.WaitTimeout); err == nil && d > 0 {
		timeout = d
	}
	ctx, cancel := context.WithTimeout(rc.ctx, timeout)
	defer cancel()
	b, err := rc.asc().WaitForBuild(ctx, rc.app.ASCAppID, rc.run.Version, rc.run.IOSBuild, waitInterval, func(state string) { progress("waiting for build %s: %s", rc.run.IOSBuild, state) })
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", apperr.Newf(apperr.CodeASCTimeout, "timed out waiting for build %s (%s) to finish processing; resume with appctl release resume %s --yes", rc.run.IOSBuild, rc.run.Version, rc.run.ID)
		}
		return "", err
	}
	return "build " + b.Number + " " + b.ProcessingState, nil
}

var submittedStates = map[string]bool{"WAITING_FOR_REVIEW": true, "IN_REVIEW": true, "PENDING_DEVELOPER_RELEASE": true, "PENDING_APPLE_RELEASE": true,
	"PROCESSING_FOR_APP_STORE": true, "READY_FOR_SALE": true, "ACCEPTED": true, "READY_FOR_DISTRIBUTION": true}

func checkSubmitted(rc *relCtx) (bool, string, error) {
	vs, err := rc.asc().FindVersions(rc.app.ASCAppID)
	if err != nil {
		return false, "", err
	}
	for _, v := range vs {
		if v.VersionString == rc.run.Version && submittedStates[v.State] {
			return true, fmt.Sprintf("version %s is already %s: not submitting twice", v.VersionString, v.State), nil
		}
	}
	return false, "", nil
}

// ageRatingBlock builds the human pause for unset age-rating answers; it never chooses a value.
func ageRatingBlock(alias string, fields []string, resume string) *apperr.Error {
	var acts []apperr.NextAction
	for _, f := range fields {
		acts = append(acts, apperr.NextAction{Command: fmt.Sprintf("appctl age-rating set %s --field %s --value <true|false: the owner decides> --yes", alias, f),
			Why: "HUMAN DECISION: Apple requires an answer for " + f + "; appctl never picks it"})
	}
	acts = append(acts, apperr.NextAction{Command: resume, Why: "resume the release after the answers are set"})
	return humanErr(fmt.Sprintf("answer the age-rating question(s) %s for %s, then run %s", strings.Join(fields, ", "), alias, resume), acts...)
}

func stepSubmitIOS(rc *relCtx) (string, error) {
	resume := "appctl release resume " + rc.run.ID + " --yes"
	client := rc.asc()
	if info, ar, err := editableAgeRating(client, rc.alias, rc.app.ASCAppID); err == nil {
		if un := ar.UnsetRequired(); len(un) > 0 {
			_ = info
			return "", ageRatingBlock(rc.alias, un, resume)
		}
	}
	text := rc.notes()
	if text == "" {
		return "", apperr.Usage("release notes are required for the App Store What's New (--notes-file)")
	}
	locales := rc.run.Flags.Locales
	if len(locales) == 0 {
		locales = []string{"en-US"}
	}
	plan, err := client.PlanSubmit(asc.SubmitOptions{AppID: rc.app.ASCAppID, Platform: "IOS", Version: rc.run.Version, BuildNumber: rc.run.IOSBuild, WhatsNew: text, Locales: locales,
		PhasedRelease: rc.run.Flags.Phased, ReleaseType: rc.run.Flags.ReleaseType, UsesNonExemptEncryption: rc.run.Flags.Encryption})
	if err != nil {
		return "", err
	}
	recordUpstream(func(u *journal.Upstream) {
		u.ASCVersionID, u.ASCBuildID, u.SubmissionState = plan.VersionID, plan.BuildID, plan.VersionState
	})
	if err := client.ExecuteSubmit(plan); err != nil {
		e := apperr.Classify(err, "apple", map[string]string{"app": rc.alias})
		switch e.Code {
		case apperr.CodeASCAgeRatingIncomplete:
			field := "<missing_attribute>"
			if e.Upstream != nil && e.Upstream.Fields["missing_attribute"] != "" {
				field = e.Upstream.Fields["missing_attribute"]
			}
			return "", ageRatingBlock(rc.alias, []string{field}, resume)
		case apperr.CodeASCMissingScreenshots, apperr.CodeASCMissingMetadata:
			return "", humanErr("complete the missing App Store metadata/screenshots in App Store Connect, then run "+resume,
				apperr.NextAction{Command: "open https://appstoreconnect.apple.com/apps/" + rc.app.ASCAppID, Why: "HUMAN: add the missing metadata/screenshots (the API cannot)"},
				apperr.NextAction{Command: resume, Why: "resume the release"})
		}
		return "", e
	}
	if id := plan.SubmissionID(); id != "" {
		recordUpstream(func(u *journal.Upstream) { u.ReviewSubmissionID = id })
	}
	return fmt.Sprintf("submitted %s build %s for review", rc.run.Version, rc.run.IOSBuild), nil
}

// ── verification (shared with `release verify`) ─────────────────────────

type verifyStoreRow struct {
	Store    string `json:"store"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	State    string `json:"state,omitempty"`
	OK       bool   `json:"ok"`
	Pending  bool   `json:"pending,omitempty"`
	Note     string `json:"note,omitempty"`
}

func verifyRelease(ctx context.Context, alias string, app config.App, run *relRun) []verifyStoreRow {
	var rows []verifyStoreRow
	want := func(s string) bool {
		for _, x := range run.Flags.Stores {
			if x == s {
				return true
			}
		}
		return false
	}
	if want("google") && app.PlayPackage != "" {
		row := verifyStoreRow{Store: "google-play", Expected: fmt.Sprintf("%s (%d) on %s", run.Version, run.AndroidCode, orDefault(run.Flags.PromoteTo, run.Flags.AndroidTrack))}
		client, err := newPlayClient()
		if err == nil {
			var tracks []trackCodes
			h, herr := client.ReadHistory(ctx, app.PlayPackage)
			if herr != nil {
				err = herr
			} else {
				for _, r := range h.Releases {
					tracks = append(tracks, trackCodes{Track: r.Track, Status: r.Status, Name: r.Name, Codes: r.VersionCodes})
				}
				want := orDefault(run.Flags.PromoteTo, run.Flags.AndroidTrack)
				for _, t := range tracks {
					for _, c := range t.Codes {
						if c == run.AndroidCode && (t.Track == want || (want == "" && t.Track == "production")) {
							row.OK, row.Actual, row.State = true, fmt.Sprintf("%s (%d) on %s", orDefault(t.Name, run.Version), c, t.Track), t.Status
						}
					}
				}
				if !row.OK {
					var seen []string
					for _, t := range tracks {
						seen = append(seen, fmt.Sprintf("%s:%v", t.Track, t.Codes))
					}
					row.Actual = "not on the expected track; tracks: " + strings.Join(seen, " ")
				}
			}
		}
		if err != nil {
			row.Actual, row.Note = "unreadable", oneLine(err.Error(), 120)
			rowFailed(err, "google", alias)
		}
		rows = append(rows, row)
	}
	if want("apple") && app.ASCAppID != "" {
		row := verifyStoreRow{Store: "app-store", Expected: fmt.Sprintf("%s (build %s)", run.Version, run.IOSBuild)}
		vs, err := newASCClient().FindVersions(app.ASCAppID)
		if err != nil {
			row.Actual, row.Note = "unreadable", oneLine(err.Error(), 120)
			rowFailed(err, "apple", alias)
		} else {
			for _, v := range vs {
				if v.VersionString == run.Version {
					row.Actual, row.State = v.VersionString, v.State
					switch {
					case v.State == "READY_FOR_SALE":
						row.OK = true
					case submittedStates[v.State]:
						row.OK, row.Pending, row.Note = true, true, "in the review/release pipeline; not live yet"
					default:
						row.Note = "version exists but is not submitted (" + v.State + ")"
					}
					break
				}
			}
			if row.Actual == "" {
				row.Actual = "version not found"
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// ── the loop ────────────────────────────────────────────────────────────

func newRunID() string { return "rel-" + cur.id }

func (rc *relCtx) execute(defs []stepDef) (rerr error) {
	run := rc.run
	if !rc.dry {
		jobDone := startJob("release run", rc.alias)
		defer func() { jobDone(rerr) }()
	}
	for _, d := range defs {
		if !stepApplies(rc, d) {
			continue
		}
		var st *relStep
		for _, s := range run.Steps {
			if s.ID == d.id {
				st = s
			}
		}
		if st == nil {
			st = &relStep{ID: d.id, Title: d.title, Store: d.store, Status: "pending"}
			run.Steps = append(run.Steps, st)
		}
		if st.Status == "done" || st.Status == "skipped" {
			continue
		}
		st.Plan = d.plan(rc)
		done, detail := false, ""
		if d.check != nil {
			var cerr error
			done, detail, cerr = d.check(rc)
			if cerr != nil && d.id != "preflight" {
				// An unreadable store must not look like "not done": stop with the real reason.
				st.Status, st.Detail, st.Error = "failed", oneLine(cerr.Error(), 200), apperr.Classify(cerr, d.store, nil).Code
				run.Status = "failed"
				run.save()
				return cerr
			}
		}
		if done {
			st.Status, st.Detail = "skipped", "already satisfied: "+detail
			st.Updated = time.Now().UTC().Format(time.RFC3339)
			if !rc.dry {
				journalPhase("release run:"+d.id, rc.alias, storeOf(d.store), envelope.ModeApplied, nil, "run "+run.ID, "skipped: "+detail)
			}
			run.save()
			continue
		}
		if rc.dry {
			st.Status = "would-run"
			if d.id == "preflight" || d.id == "verify" {
				if _, err := d.run(rc); err != nil && d.id == "preflight" {
					ce := apperr.Classify(err, "", nil)
					st.Status, st.Detail, st.Error = "would-fail", oneLine(err.Error(), 200), ce.Code
					for _, a := range ce.NextActions {
						st.Next = append(st.Next, a.Command)
					}
				}
			}
			continue
		}
		st.Status = "running"
		run.Status = "running"
		run.save()
		progress("release run %s: %s", run.ID, d.title)
		detail, err := d.run(rc)
		st.Updated = time.Now().UTC().Format(time.RFC3339)
		if err != nil {
			e := apperr.Classify(err, d.store, map[string]string{"app": rc.alias})
			st.Detail, st.Error = oneLine(e.Message, 240), e.Code
			st.Next = nil
			for _, a := range e.NextActions {
				st.Next = append(st.Next, a.Command)
			}
			journalPhase("release run:"+d.id, rc.alias, storeOf(d.store), envelope.ModeApplied, err, "run "+run.ID)
			if e.Code == apperr.CodeHumanActionRequired {
				st.Status, run.Status = "blocked", "blocked"
				if run.Blocked == nil || run.Blocked.Step != d.id {
					var acts []string
					for _, a := range e.NextActions {
						acts = append(acts, a.Command)
					}
					run.Blocked = &humanBlock{Step: d.id, Reason: e.Message, HumanActions: acts}
				}
				run.Blocked.Step = d.id
				run.Blocked.ResumeCommand = "appctl release resume " + run.ID + " --yes"
				run.Resume = run.Blocked.ResumeCommand
			} else {
				st.Status, run.Status = "failed", "failed"
				run.Resume = "appctl release resume " + run.ID + " --yes"
			}
			run.save()
			return e
		}
		st.Status, st.Detail = "done", detail
		run.Blocked = nil
		journalPhase("release run:"+d.id, rc.alias, storeOf(d.store), envelope.ModeApplied, nil, "run "+run.ID, detail)
		run.save()
	}
	if !rc.dry {
		run.Status = "done"
		run.Resume = ""
		run.save()
	}
	return nil
}

func storeOf(s string) string {
	if s == "google" || s == "apple" {
		return s
	}
	return ""
}

type releaseRunResult struct {
	*relRun
	Plan  bool     `json:"dry_run"`
	Notes []string `json:"notes,omitempty"`
}

func normalizeStores(in []string, app config.App, p config.Profile) ([]string, error) {
	var out []string
	if len(in) == 0 {
		in = []string{"apple", "google"}
	}
	var expanded []string
	for _, s := range in {
		c, err := parseStore(s)
		if err != nil || c == "" {
			return nil, apperr.Usage("invalid --stores entry %q: accepted values are %s", s, storeAcceptedText)
		}
		if c == "all" {
			expanded = append(expanded, "apple", "google")
		} else {
			expanded = append(expanded, c)
		}
	}
	for _, n := range expanded {
		switch {
		case n == "apple" && app.ASCAppID != "" && p.IOS != nil:
			out = append(out, n)
		case n == "google" && app.PlayPackage != "" && p.Android != nil:
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for the requested stores of this app on host %s (run appctl project check)", config.HostAlias())
	}
	return out, nil
}

func newReleaseRun() *cobra.Command {
	var version, stores string
	var f relFlags
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use: "run <app>", Short: "One command from version bump to verified release: plan (dry run) or execute with --yes", Args: cobra.ExactArgs(1),
		Long: `Plans, then executes, a whole release in a fixed order. Every step first runs an idempotent CHECK against the real world (the repo, the Play
bundle list, App Store Connect builds and versions), so re-running or resuming never uploads or submits twice.

  preflight -> version bump -> commit/push (optional) -> build android -> upload android -> promote -> build ios (unsigned archive)
  -> sign ios (signing host) -> upload ios (validate, deliver) -> wait for processing -> submit for review -> verify

Without --yes it prints the plan: each step, whether it is already satisfied and what it would change (nothing is changed, no store is
written). With --yes it executes, persisting state to $APPCTL_HOME/runs/<run-id>.json after every step. A failure stops the run; fix the
cause and run appctl release resume <run-id> --yes. Steps only a human can do PAUSE the run with error HUMAN_ACTION_REQUIRED (exit 5),
result.blocked and error.next_actions holding the exact commands: an unlocked login keychain on the signing host, age-rating answers
(appctl never picks the value), missing App Store metadata/screenshots. Apple edge cases handled: localization copied from the previous
version is PATCHed, existing draft versions are reused/renamed, an already-submitted version is skipped, export compliance is declared,
phased release is optional, a build that stays in processing times out as ASC_TIMEOUT and resumes.
Git: --commit commits the bumped files; --push pushes main for owner repos only (never a PR, never forced, never a worktree; other remotes refuse).`,
		Example: `  appctl release run weekend-playbook --version 1.1.1 --notes-file notes.txt
  appctl release run cabinet-doors --version 5.0.2 --stores google --notes-file notes.txt --from-clean-clone --commit --push --yes
  appctl release run cabinet-doors --version 5.0.2 --notes-file n.txt --yes   # pauses with HUMAN_ACTION_REQUIRED if the keychain is locked`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("release run"); err != nil {
				return die(err)
			}
			if !semverRe.MatchString(version) {
				return die(apperr.Usage("--version %q must look like 1.2.3", version))
			}
			alias, app, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, repo, err := profileAndRepo(alias)
			if err != nil {
				return die(err)
			}
			f.Stores = splitHosts(stores)
			if f.Stores, err = normalizeStores(f.Stores, app, p); err != nil {
				return die(err)
			}
			if f.Push || f.CommitDirty {
				f.Commit = true
			}
			if f.FromCleanClone && !f.Commit {
				return die(apperr.Usage("--from-clean-clone builds committed HEAD, so the version bump must be committed: add --commit"))
			}
			if _, e := loadText(f.Notes, f.NotesFile, "notes", "notes-file"); e != nil {
				return die(e)
			}
			if f.NotesFile != "" {
				abs, _ := filepath.Abs(f.NotesFile)
				f.NotesFile = abs
			}
			run := &relRun{ID: newRunID(), App: alias, Version: version, Flags: f, Status: "planned", Artifacts: map[string]string{}, Created: time.Now().UTC().Format(time.RFC3339)}
			run.AndroidCode, run.IOSBuild = f.AndroidCode, ""
			if f.IOSBuild > 0 {
				run.IOSBuild = strconv.Itoa(f.IOSBuild)
			}
			for _, r := range listRuns() {
				if r.App == alias && r.Version == version && r.Status != "done" && r.Status != "aborted" {
					warn("UNFINISHED_RUN", fmt.Sprintf("an unfinished run %s exists for %s %s (status %s); consider appctl release resume %s --yes", r.ID, alias, version, r.Status, r.ID))
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
			defer cancel()
			rc := &relCtx{run: run, alias: alias, app: app, prof: p, repo: repo, ctx: ctx, dry: !yes || dryRun}
			if rc.dry {
				setMode(envelope.ModeDryRun)
				markNeedsYes(yes, dryRun)
				// the plan needs the target codes: seed them from the repo state
				// Only a repo that already carries the target version has codes to reuse;
				// otherwise preflight fills in the next free ones from the stores.
				if rv, atTarget := versionTargets(rc); atTarget {
					if run.AndroidCode == 0 {
						run.AndroidCode = rv.AndroidCode
					}
					if run.IOSBuild == "" {
						run.IOSBuild = rv.IOSBuild
					}
				}
			} else {
				setMode(envelope.ModeApplied)
				setApp(alias)
			}
			err = rc.execute(releaseSteps())
			res := releaseRunResult{relRun: run, Plan: rc.dry}
			if err != nil {
				cur.result, cur.hasResult = res, true
				note("release run " + run.ID + " " + run.Status)
				return die(err)
			}
			return render(res, func() { printRun(run, rc.dry) })
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&version, "version", "", "Marketing version to release, e.g. 1.1.1 (required)")
	fl.StringVar(&stores, "stores", "apple,google", "Stores to release to, comma-separated: apple|ios, google|android|play, all|both")
	fl.StringVar(&f.NotesFile, "notes-file", "", "Release notes file (Play changelog max 500, App Store What's New max 4000 characters)")
	fl.StringVar(&f.Notes, "notes", "", "Release notes text")
	fl.BoolVar(&f.FromCleanClone, "from-clean-clone", false, "Build from a clean clone of committed HEAD (requires the version bump to be committed: use --commit)")
	fl.BoolVar(&f.Commit, "commit", false, "Commit the version bump")
	fl.BoolVar(&f.CommitDirty, "commit-dirty", false, "Also commit the uncommitted work in the repo (build outputs excluded; profile commit_ignore adds patterns) as part of the release")
	fl.BoolVar(&f.AllowDirty, "allow-dirty", false, "Build a dirty tree as it is, without committing the extra files (the release is then not reproducible)")
	fl.BoolVar(&f.Push, "push", false, "Commit and push main (owner repos only)")
	fl.BoolVar(&f.Test, "test", false, "Run the profile's unit tests before the Android build")
	fl.StringVar(&f.AndroidTrack, "android-track", "internal", "Play track to upload to")
	fl.StringVar(&f.PromoteTo, "promote-to", "", "Then promote the release to this track (e.g. production)")
	fl.Float64Var(&f.RolloutPct, "rollout-percent", 0, "Staged rollout percentage after promotion (0 = full)")
	fl.BoolVar(&f.Phased, "phased-release", false, "Enable the 7-day phased release on the App Store")
	fl.StringVar(&f.ReleaseType, "release-type", "", "App Store release type: MANUAL or AFTER_APPROVAL")
	fl.BoolVar(&f.Encryption, "uses-non-exempt-encryption", false, "Export-compliance answer when the build has none yet")
	fl.StringSliceVar(&f.Locales, "locale", nil, "What's New locale(s) (default en-US)")
	fl.BoolVar(&f.SkipDiagnose, "skip-diagnose", false, "Skip the diagnose part of preflight")
	fl.BoolVar(&f.SkipVerify, "skip-verify", false, "Skip the final live-state verification (run appctl release verify later; useful while a store is still propagating)")
	fl.StringVar(&f.SigningHost, "signing-host", "", "iOS signing host (default: the profile's)")
	fl.Int64Var(&f.AndroidCode, "android-code", 0, "Explicit Android versionCode (default: next free)")
	fl.IntVar(&f.IOSBuild, "ios-build", 0, "Explicit iOS build number (default: next free)")
	fl.StringVar(&f.WaitTimeout, "wait-timeout", "60m", "How long to wait for App Store processing")
	fl.BoolVar(&yes, "yes", false, "Execute the release (default: print the plan)")
	fl.BoolVar(&dryRun, "dry-run", false, "Print the plan only")
	_ = cmd.MarkFlagRequired("version")
	return cmd
}

func printRun(r *relRun, dry bool) {
	head := "RELEASE RUN"
	if dry {
		head = "RELEASE PLAN (nothing changed; add --yes to execute)"
	}
	fmt.Printf("%s %s %s %s\n", head, r.ID, r.App, r.Version)
	for i, s := range r.Steps {
		fmt.Printf(" %2d. %-9s %-14s %s\n", i+1, s.Status, s.ID, trim(orDefault(s.Detail, s.Plan), 110))
	}
	if r.Blocked != nil {
		fmt.Printf("BLOCKED at %s: %s\n", r.Blocked.Step, r.Blocked.Reason)
		for _, a := range r.Blocked.HumanActions {
			fmt.Println("   human:", a)
		}
		fmt.Println("   then:", r.Blocked.ResumeCommand)
	}
}

func newReleaseResume() *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use: "resume <run-id>", Short: "Continue a persisted release run from the first unfinished step", Args: cobra.ExactArgs(1),
		Long: `Loads $APPCTL_HOME/runs/<run-id>.json and runs the remaining steps. Finished steps are not repeated, and every remaining step re-checks the real
world first (the bundle may have been uploaded by the step that crashed), so resuming is always safe. Use it after fixing a failure, after the human
did the step in result.blocked (keychain unlock, age-rating answers, metadata), or after an ASC_TIMEOUT. Without --yes it prints what remains.`,
		Example: `  appctl release resume 20261213T101500Z-ab12cd34 --yes
  appctl release resume rel-20261213T101500Z-ab12cd34
  appctl release resume nosuchrun --yes   # fails: RELEASE_RUN_NOT_FOUND`,
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimPrefix(args[0], "")
			run, err := loadRun(id)
			if err != nil {
				run, err = loadRun("rel-" + id)
			}
			if err != nil {
				return die(err)
			}
			alias, app, err := registryApp(run.App)
			if err != nil {
				return die(err)
			}
			p, repo, err := profileAndRepo(alias)
			if err != nil {
				return die(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
			defer cancel()
			dry := !yes || dryRun
			markNeedsYes(yes, dryRun)
			if dry {
				setMode(envelope.ModeDryRun)
			} else {
				setMode(envelope.ModeApplied)
			}
			rc := &relCtx{run: run, alias: alias, app: app, prof: p, repo: repo, ctx: ctx, dry: dry}
			if !dry {
				for _, s := range run.Steps {
					if s.Status == "blocked" || s.Status == "failed" || s.Status == "running" || s.Status == "would-run" || s.Status == "would-fail" {
						s.Status = "pending"
					}
				}
				if len(run.OpenEdits) > 0 {
					if c, err := rc.play(); err == nil {
						for _, e := range run.OpenEdits {
							_ = c.DeleteEdit(ctx, app.PlayPackage, e)
						}
						run.OpenEdits = nil
					}
				}
			}
			err = rc.execute(releaseSteps())
			res := releaseRunResult{relRun: run, Plan: dry}
			if err != nil {
				cur.result, cur.hasResult = res, true
				return die(err)
			}
			return render(res, func() { printRun(run, dry) })
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Execute the remaining steps (default: print what remains)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print only")
	return cmd
}

type runSummary struct {
	ID      string `json:"run_id"`
	App     string `json:"app"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Next    string `json:"next,omitempty"`
	Updated string `json:"updated"`
}

func newReleaseRuns() *cobra.Command {
	return &cobra.Command{
		Use: "runs", Short: "List persisted release runs and what each is waiting for", Args: cobra.NoArgs,
		Long: "Lists $APPCTL_HOME/runs/*.json newest first with status (planned, running, blocked, failed, done, aborted), the step it stopped at and the command that continues it. Read-only, no network.",
		Example: `  appctl release runs
  appctl release runs -o json
  appctl release resume $(appctl release runs -o json | jq -r '.result[0].run_id') --yes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := []runSummary{}
			for _, r := range listRuns() {
				s := runSummary{ID: r.ID, App: r.App, Version: r.Version, Status: r.Status, Next: r.Resume, Updated: r.UpdatedAt}
				for _, st := range r.Steps {
					if st.Status == "blocked" || st.Status == "failed" {
						s.Next = st.ID + ": " + orDefault(r.Resume, "appctl release resume "+r.ID+" --yes")
					}
				}
				out = append(out, s)
			}
			return render(out, func() {
				for _, s := range out {
					fmt.Printf("%-34s %-18s %-8s %-8s %s\n", s.ID, s.App, s.Version, s.Status, s.Next)
				}
			})
		},
	}
}

type abortResult struct {
	RunID       string   `json:"run_id"`
	DeletedEdit []string `json:"deleted_play_edits"`
	Applied     bool     `json:"applied"`
}

func newReleaseAbort() *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use: "abort <run-id>", Short: "Mark a run aborted and delete any Play edit it left open", Args: cobra.ExactArgs(1),
		Long: "Stops tracking a release run: deletes the Play edits recorded as open (a crashed upload can leave one; appctl always deletes its own uncommitted edits, this cleans up after a hard kill) and marks the run aborted. It never reverses anything already committed to a store: use rollout halt / versions delete for that.",
		Example: `  appctl release abort 20261213T101500Z-ab12cd34
  appctl release abort 20261213T101500Z-ab12cd34 --yes
  appctl release abort nosuchrun --yes   # fails: RELEASE_RUN_NOT_FOUND`,
		RunE: func(cmd *cobra.Command, args []string) error {
			run, err := loadRun(args[0])
			if err != nil {
				run, err = loadRun("rel-" + args[0])
			}
			if err != nil {
				return die(err)
			}
			res := abortResult{RunID: run.ID, DeletedEdit: []string{}}
			markNeedsYes(yes, dryRun)
			if !yes || dryRun {
				setMode(envelope.ModeDryRun)
				res.DeletedEdit = append(res.DeletedEdit, run.OpenEdits...)
				return render(res, func() { fmt.Printf("would abort %s and delete %d open Play edit(s)\n", run.ID, len(run.OpenEdits)) })
			}
			setMode(envelope.ModeApplied)
			if len(run.OpenEdits) > 0 {
				_, app, err := registryApp(run.App)
				if err != nil {
					return die(err)
				}
				c, err := newPlayClient()
				if err != nil {
					return die(err)
				}
				for _, e := range run.OpenEdits {
					if err := c.DeleteEdit(context.Background(), app.PlayPackage, e); err != nil {
						return die(apperr.Classify(err, "google", nil))
					}
					res.DeletedEdit = append(res.DeletedEdit, e)
				}
				run.OpenEdits = nil
			}
			run.Status, run.Resume = "aborted", ""
			run.save()
			res.Applied = true
			return render(res, func() { fmt.Printf("aborted %s\n", run.ID) })
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Abort (default: dry run)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print only")
	return cmd
}

type releaseVerifyResult struct {
	App     string           `json:"app"`
	Version string           `json:"version"`
	Rows    []verifyStoreRow `json:"rows"`
	Verdict string           `json:"verdict"`
}

func newReleaseVerify() *cobra.Command {
	var version, stores, track string
	var code int64
	var build string
	var allowPending bool
	cmd := &cobra.Command{
		Use: "verify <app>", Short: "Compare the expected release with what each store shows (live vs pending) and flag any mismatch", Args: cobra.ExactArgs(1),
		Long: `Post-release check. Expected values default to the repo's version files (--version/--android-code/--ios-build override). For Google Play it
requires the versionCode on the expected track (--track, default production); for the App Store it finds the version and reports READY_FOR_SALE
as live, a review/release state as pending (accepted with --allow-pending, which is the default), and anything else as a mismatch.
Read-only. A mismatch exits 5 RELEASE_VERIFY_MISMATCH with rows[] saying expected vs actual per store.`,
		Example: `  appctl release verify cabinet-doors
  appctl release verify weekend-playbook --version 1.1.0 --android-code 3 --stores google
  appctl release verify cabinet-doors --version 9.9.9   # fails: RELEASE_VERIFY_MISMATCH`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, app, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, repo, err := profileAndRepo(alias)
			if err != nil {
				return die(err)
			}
			rv, _ := project.Read(repo, gradleFileOf(p), xcconfigOf(p), pbxprojOf(p))
			run := &relRun{App: alias, Version: orDefault(version, orDefault(rv.AndroidName, rv.IOSVersion)), AndroidCode: orInt64(code, rv.AndroidCode), IOSBuild: orDefault(build, rv.IOSBuild)}
			run.Flags.AndroidTrack = track
			if run.Flags.Stores, err = normalizeStores(splitHosts(stores), app, p); err != nil {
				return die(err)
			}
			rows := verifyRelease(context.Background(), alias, app, run)
			res := releaseVerifyResult{App: alias, Version: run.Version, Rows: rows, Verdict: "pass"}
			var bad []string
			for _, r := range rows {
				if !r.OK || (r.Pending && !allowPending) {
					bad = append(bad, fmt.Sprintf("%s shows %s (expected %s)", r.Store, r.Actual, r.Expected))
					res.Verdict = "fail"
				} else if r.Pending {
					warn("VERIFY_PENDING", r.Store+": "+r.Note)
				}
			}
			if err := render(res, func() {
				for _, r := range rows {
					fmt.Printf("%-12s expected %-34s actual %-40s %s %s\n", r.Store, r.Expected, r.Actual, r.State, r.Note)
				}
			}); err != nil {
				return err
			}
			if len(bad) > 0 {
				return die(apperr.Newf(apperr.CodeReleaseVerifyMismatch, "release verify: live version does not match: %s", strings.Join(bad, "; ")))
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&version, "version", "", "Expected marketing version (default: the repo's)")
	fl.Int64Var(&code, "android-code", 0, "Expected versionCode (default: the repo's)")
	fl.StringVar(&build, "ios-build", "", "Expected iOS build (default: the repo's)")
	fl.StringVar(&stores, "stores", "apple,google", "Stores to verify, comma-separated: apple|ios, google|android|play, all|both")
	fl.StringVar(&track, "track", "production", "Play track expected to hold the release")
	fl.BoolVar(&allowPending, "allow-pending", true, "Treat an App Store version in review/release pipeline as OK")
	return cmd
}

func orInt64(v, d int64) int64 {
	if v != 0 {
		return v
	}
	return d
}
