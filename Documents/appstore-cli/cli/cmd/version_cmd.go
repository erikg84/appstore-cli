package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/project"
	"github.com/spf13/cobra"
)

const maxPlayNotesChars = 500

type googleVersions struct {
	Tracks   []trackCodes `json:"tracks"`
	AllCodes []int64      `json:"all_uploaded_codes,omitempty"`
	MaxCode  int64        `json:"max_version_code"`
	Error    string       `json:"error,omitempty"`
}
type trackCodes struct {
	Track  string  `json:"track"`
	Status string  `json:"status"`
	Name   string  `json:"version_name,omitempty"`
	Codes  []int64 `json:"version_codes"`
}
type appleVersions struct {
	Live     string       `json:"live_version,omitempty"`
	Versions []versionRow `json:"versions"`
	Builds   []buildRow   `json:"builds"`
	MaxBuild int          `json:"max_build_number"`
	Error    string       `json:"error,omitempty"`
}
type versionRow struct {
	Version string `json:"version"`
	State   string `json:"state"`
}
type buildRow struct {
	Version string `json:"version"`
	Build   string `json:"build"`
	State   string `json:"processing_state"`
}

type nextFree struct {
	AndroidCode int64 `json:"android_version_code,omitempty"`
	IOSBuild    int   `json:"ios_build,omitempty"`
}

type versionShowResult struct {
	App        string           `json:"app"`
	Repo       project.Versions `json:"repo"`
	Google     *googleVersions  `json:"google,omitempty"`
	Apple      *appleVersions   `json:"apple,omitempty"`
	NextFree   nextFree         `json:"next_free"`
	Collisions []string         `json:"collisions"`
	Problems   []string         `json:"problems,omitempty"`
}

// gatherStoreVersions reads (never writes) what each store knows. A store that
// fails becomes a warning and an Error field, not an abort.
func gatherStoreVersions(ctx context.Context, alias string, app config.App) (*googleVersions, *appleVersions) {
	var g *googleVersions
	var a *appleVersions
	if app.PlayPackage != "" {
		g = &googleVersions{Tracks: []trackCodes{}}
		client, err := newPlayClient()
		if err == nil {
			hist, herr := client.ReadHistory(ctx, app.PlayPackage)
			if herr != nil {
				err = herr
			} else {
				for _, r := range hist.Releases {
					g.Tracks = append(g.Tracks, trackCodes{Track: r.Track, Status: r.Status, Name: r.Name, Codes: r.VersionCodes})
					for _, c := range r.VersionCodes {
						g.AllCodes = appendUnique64(g.AllCodes, c)
					}
				}
				for _, b := range hist.Bundles {
					g.AllCodes = appendUnique64(g.AllCodes, b.VersionCode)
				}
				sort.Slice(g.AllCodes, func(i, j int) bool { return g.AllCodes[i] < g.AllCodes[j] })
				if n := len(g.AllCodes); n > 0 {
					g.MaxCode = g.AllCodes[n-1]
				}
				rowOK()
			}
		}
		if err != nil {
			g.Error = oneLine(err.Error(), 160)
			rowFailed(err, "google", alias)
		}
	}
	if app.ASCAppID != "" {
		a = &appleVersions{Versions: []versionRow{}, Builds: []buildRow{}}
		client := newASCClient()
		vers, err := client.ListVersionDetails(app.ASCAppID)
		var builds []asc.BuildRef
		if err == nil {
			builds, err = client.ListBuildDetails(app.ASCAppID, 200)
		}
		if err != nil {
			a.Error = oneLine(err.Error(), 160)
			rowFailed(err, "apple", alias)
		} else {
			rowOK()
			for _, v := range vers {
				a.Versions = append(a.Versions, versionRow{Version: v.VersionString, State: v.State})
				if v.State == "READY_FOR_SALE" && a.Live == "" {
					a.Live = v.VersionString
				}
			}
			for _, b := range builds {
				a.Builds = append(a.Builds, buildRow{Version: b.Version, Build: b.Number, State: b.ProcessingState})
				if n, err := strconv.Atoi(b.Number); err == nil && n > a.MaxBuild {
					a.MaxBuild = n
				}
			}
		}
	}
	return g, a
}

func appendUnique64(l []int64, v int64) []int64 {
	for _, x := range l {
		if x == v {
			return l
		}
	}
	return append(l, v)
}

// computeVersionShow merges repo and store data into next-free values and collisions.
func computeVersionShow(alias string, repo project.Versions, g *googleVersions, a *appleVersions) versionShowResult {
	res := versionShowResult{App: alias, Repo: repo, Google: g, Apple: a, Collisions: []string{}}
	if repo.AndroidCode > 0 || (g != nil && g.MaxCode > 0) {
		max := repo.AndroidCode
		if g != nil && g.MaxCode > max {
			max = g.MaxCode
		}
		res.NextFree.AndroidCode = max + 1
	}
	if repo.IOSBuild != "" || (a != nil && a.MaxBuild > 0) {
		max, _ := strconv.Atoi(repo.IOSBuild)
		if a != nil && a.MaxBuild > max {
			max = a.MaxBuild
		}
		res.NextFree.IOSBuild = max + 1
	}
	if g != nil && repo.AndroidCode > 0 {
		for _, c := range g.AllCodes {
			if c == repo.AndroidCode {
				track := ""
				for _, t := range g.Tracks {
					for _, tc := range t.Codes {
						if tc == c {
							track = " (track " + t.Track + ")"
						}
					}
				}
				res.Collisions = append(res.Collisions, fmt.Sprintf("repo versionCode %d is already uploaded to Play%s", c, track))
			}
		}
	}
	if a != nil && repo.IOSBuild != "" {
		for _, b := range a.Builds {
			if b.Build == repo.IOSBuild && (repo.IOSVersion == "" || b.Version == "" || b.Version == repo.IOSVersion) {
				res.Collisions = append(res.Collisions, fmt.Sprintf("repo build %s of %s already exists in App Store Connect (%s)", b.Build, orDefault(b.Version, repo.IOSVersion), b.State))
			}
		}
		for _, v := range a.Versions {
			if v.Version == repo.IOSVersion && (v.State == "READY_FOR_SALE" || strings.Contains(v.State, "REVIEW")) {
				res.Collisions = append(res.Collisions, fmt.Sprintf("marketing version %s is already %s on the App Store", v.Version, v.State))
				break
			}
		}
	}
	return res
}

func newVersionCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "version", Short: "Repo versions vs store versions: show, and bump the version source files",
		Long: "Versioning for a release: what the repo declares, what each store already has, the next free versionCode and build number, and an idempotent bump of every version file, Play changelog, iOS release notes and CHANGELOG."}
	cmd.AddCommand(newVersionShow(), newVersionBump())
	return cmd
}

func newVersionShow() *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use: "show <app>", Short: "Repo versions vs each store's latest, next free versionCode/build, and collisions", Args: cobra.ExactArgs(1),
		Long: `Reads the version source files from the repo (gradle versionCode/versionName; xcconfig or pbxproj MARKETING_VERSION and
CURRENT_PROJECT_VERSION) and from each store: every Play release plus every uploaded bundle (all versionCodes ever used) and every
App Store version and build. Computes next_free (one above the highest of repo and stores) and lists collisions: a repo value a
store already has. --offline skips the stores. A failing store degrades to exit 7 with a warning. Read-only.`,
		Example: `  appctl version show cabinet-doors
  appctl version show weekend-playbook -o json
  appctl version show weekend-playbook --offline`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, app, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, repo, err := profileAndRepo(alias)
			if err != nil {
				return die(err)
			}
			rv, problems := project.Read(repo, gradleFileOf(p), xcconfigOf(p), pbxprojOf(p))
			var g *googleVersions
			var a *appleVersions
			if !offline {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				g, a = gatherStoreVersions(ctx, alias, app)
			}
			res := computeVersionShow(alias, rv, g, a)
			res.Problems = problems
			for _, c := range res.Collisions {
				warn(apperr.CodeVersionCollision, c)
			}
			return render(res, func() {
				fmt.Printf("%s repo: android %s (%d)  ios %s (%s)\n", alias, rv.AndroidName, rv.AndroidCode, rv.IOSVersion, rv.IOSBuild)
				if g != nil {
					fmt.Printf("  play: max versionCode %d across %d codes; tracks %d\n", g.MaxCode, len(g.AllCodes), len(g.Tracks))
				}
				if a != nil {
					fmt.Printf("  app store: live %s; max build %d\n", orDefault(a.Live, "-"), a.MaxBuild)
				}
				fmt.Printf("  next free: android versionCode %d, ios build %d\n", res.NextFree.AndroidCode, res.NextFree.IOSBuild)
				for _, c := range res.Collisions {
					fmt.Println("  COLLISION:", c)
				}
			})
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "Read only the repo; skip the store calls")
	return cmd
}

type bumpChange struct {
	File   string `json:"file"`
	Kind   string `json:"kind"` // version | play_changelog | ios_release_notes | changelog
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Note   string `json:"note,omitempty"`

	content string
}

type bumpResult struct {
	App         string       `json:"app"`
	To          string       `json:"to"`
	AndroidCode int64        `json:"android_version_code,omitempty"`
	IOSBuild    string       `json:"ios_build,omitempty"`
	Changes     []bumpChange `json:"changes"`
	Written     bool         `json:"written"`
	Git         *gitResult   `json:"git,omitempty"`
}

var semverRe = regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`)

func newVersionBump() *cobra.Command {
	var to, notes, notesFile string
	var androidCode int64
	var iosBuild int
	var yes, dryRun, offline, commit, push, noChangelog bool
	cmd := &cobra.Command{
		Use: "bump <app>", Short: "Edit every version source file, write release notes and the CHANGELOG entry (dry run unless --yes)", Args: cobra.ExactArgs(1),
		Long: `Sets versionName/versionCode (gradle) and MARKETING_VERSION/CURRENT_PROJECT_VERSION (xcconfig and pbxproj) to --to, using the next free
codes from the stores AND the repo unless --android-code / --ios-build are given. From --notes/--notes-file it writes the Play changelog
(<changelog_dir>/<versionCode>.txt, max 500 characters) and the iOS release notes file (max 4000), and appends a CHANGELOG.md section.
Re-running with the same arguments changes nothing. An explicit code that a store already has is refused (VERSION_COLLISION).
--commit commits exactly those files; --push also pushes main (owner repos only; never a PR, never forced).`,
		Example: `  appctl version bump weekend-playbook --to 1.1.1 --notes-file notes.txt
  appctl version bump cabinet-doors --to 5.0.2 --android-code 33 --ios-build 24 --notes "Fixes the cut list" --yes
  appctl version bump cabinet-doors --to 5.0.2 --android-code 1 --yes   # fails: VERSION_COLLISION`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !semverRe.MatchString(to) {
				return die(apperr.Usage("--to %q must look like 1.2.3", to))
			}
			alias, app, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, repo, err := profileAndRepo(alias)
			if err != nil {
				return die(err)
			}
			res, err := runBump(alias, app, p, repo, bumpOpts{To: to, Notes: notes, NotesFile: notesFile, AndroidCode: androidCode, IOSBuild: iosBuild,
				Yes: yes, DryRun: dryRun, Offline: offline, Commit: commit, Push: push, NoChangelog: noChangelog})
			if err != nil {
				if res.To != "" {
					cur.result, cur.hasResult = res, true
				}
				return err
			}
			return render(res, func() {
				for _, c := range res.Changes {
					fmt.Printf("  %-18s %-60s %s -> %s\n", c.Kind, c.File, c.Before, c.After)
				}
				if !res.Written {
					fmt.Println("dry run: re-run with --yes to write these files")
				}
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&to, "to", "", "New marketing version, e.g. 1.2.0 (required)")
	fl.Int64Var(&androidCode, "android-code", 0, "Android versionCode (default: next free from Play and the repo)")
	fl.IntVar(&iosBuild, "ios-build", 0, "iOS build number (default: next free from App Store Connect and the repo)")
	fl.StringVar(&notes, "notes", "", "Release notes text (Play max 500, App Store max 4000 characters)")
	fl.StringVar(&notesFile, "notes-file", "", "Release notes from a file")
	fl.BoolVar(&offline, "offline", false, "Do not ask the stores for next-free values (repo only)")
	fl.BoolVar(&noChangelog, "no-changelog", false, "Do not append to CHANGELOG.md")
	fl.BoolVar(&commit, "commit", false, "Commit exactly the changed files")
	fl.BoolVar(&push, "push", false, "Commit and push main (owner repos only; never a PR, never forced)")
	fl.BoolVar(&yes, "yes", false, "Write the files (default: dry run)")
	fl.BoolVar(&dryRun, "dry-run", false, "Print only")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

type bumpOpts struct {
	To, Notes, NotesFile               string
	AndroidCode                        int64
	IOSBuild                           int
	Yes, DryRun, Offline, Commit, Push bool
	NoChangelog, Quiet                 bool
}

// runBump computes (and with Yes writes) a version bump; shared by `version bump` and `release run`.
func runBump(alias string, app config.App, p config.Profile, repo string, o bumpOpts) (res bumpResult, err error) {
	to, notes, notesFile, androidCode, iosBuild := o.To, o.Notes, o.NotesFile, o.AndroidCode, o.IOSBuild
	yes, dryRun, offline, commit, push, noChangelog := o.Yes, o.DryRun, o.Offline, o.Commit, o.Push, o.NoChangelog
	text, err := loadText(notes, notesFile, "notes", "notes-file")
	if err != nil {
		return res, die(err)
	}
	if p.Android != nil && len([]rune(text)) > maxPlayNotesChars && text != "" {
		return res, die(apperr.Newf(apperr.CodeNotesTooLong, "release notes are %d characters; Google Play allows %d", len([]rune(text)), maxPlayNotesChars))
	}
	if len([]rune(text)) > maxWhatsNewChars {
		return res, die(apperr.Newf(apperr.CodeNotesTooLong, "release notes are %d characters; App Store Connect allows %d", len([]rune(text)), maxWhatsNewChars))
	}
	rv, problems := project.Read(repo, gradleFileOf(p), xcconfigOf(p), pbxprojOf(p))
	var g *googleVersions
	var a *appleVersions
	if !offline {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		g, a = gatherStoreVersions(ctx, alias, app)
	}
	show := computeVersionShow(alias, rv, g, a)
	res = bumpResult{App: alias, To: to, Changes: []bumpChange{}}
	if p.Android != nil {
		res.AndroidCode = androidCode
		if res.AndroidCode == 0 {
			res.AndroidCode = rv.AndroidCode
			if rv.AndroidName != to { // a new version: next free code
				res.AndroidCode = show.NextFree.AndroidCode
			}
			if res.AndroidCode == 0 {
				return res, die(apperr.Newf(apperr.CodeVersionSourceBad, "cannot read version source %s: %s", gradleFileOf(p), strings.Join(problems, "; ")))
			}
		} else if g != nil {
			for _, c := range g.AllCodes {
				if c == androidCode && !(rv.AndroidCode == androidCode && rv.AndroidName == to) {
					return res, die(apperr.Newf(apperr.CodeVersionCollision, "version collision: versionCode %d is already uploaded to Play (next free: %d)", c, show.NextFree.AndroidCode))
				}
			}
		}
	}
	if p.IOS != nil {
		res.IOSBuild = ""
		if iosBuild > 0 {
			res.IOSBuild = strconv.Itoa(iosBuild)
			if a != nil {
				for _, b := range a.Builds {
					if b.Build == res.IOSBuild && b.Version == to && rv.IOSBuild != res.IOSBuild {
						return res, die(apperr.Newf(apperr.CodeVersionCollision, "version collision: build %s of %s already exists in App Store Connect (next free: %d)", b.Build, to, show.NextFree.IOSBuild))
					}
				}
			}
		} else if rv.IOSVersion == to && rv.IOSBuild != "" {
			res.IOSBuild = rv.IOSBuild
		} else if show.NextFree.IOSBuild > 0 {
			res.IOSBuild = strconv.Itoa(show.NextFree.IOSBuild)
		} else {
			return res, die(apperr.Newf(apperr.CodeVersionSourceBad, "cannot read version source %s", orDefault(xcconfigOf(p), pbxprojOf(p))))
		}
	}
	add := func(c bumpChange) { res.Changes = append(res.Changes, c) }
	readRel := func(rel string) (string, error) {
		b, err := os.ReadFile(filepath.Join(repo, rel))
		return string(b), err
	}
	if p.Android != nil {
		txt, err := readRel(p.Android.GradleFile)
		if err != nil {
			return res, die(apperr.Newf(apperr.CodeVersionSourceBad, "cannot read version source %s: %v", p.Android.GradleFile, err))
		}
		out, err := project.EditGradleVersions(txt, res.AndroidCode, to)
		if err != nil {
			return res, die(apperr.Newf(apperr.CodeVersionSourceBad, "cannot edit version source %s: %v", p.Android.GradleFile, err))
		}
		if out != txt {
			add(bumpChange{File: p.Android.GradleFile, Kind: "version", Before: fmt.Sprintf("%s (%d)", rv.AndroidName, rv.AndroidCode), After: fmt.Sprintf("%s (%d)", to, res.AndroidCode), content: out})
		}
		if text != "" && p.Android.ChangelogDir != "" {
			rel := filepath.Join(p.Android.ChangelogDir, fmt.Sprintf("%d.txt", res.AndroidCode))
			if old, _ := readRel(rel); strings.TrimSpace(old) != text {
				add(bumpChange{File: rel, Kind: "play_changelog", After: trim(text, 60), content: text + "\n"})
			}
		}
	}
	if p.IOS != nil {
		for _, rel := range []string{p.IOS.XcconfigFile, p.IOS.PbxprojFile} {
			if rel == "" {
				continue
			}
			txt, err := readRel(rel)
			if err != nil {
				continue
			}
			var out string
			var ok bool
			if strings.HasSuffix(rel, ".xcconfig") {
				o, e := project.EditXcconfig(txt, to, res.IOSBuild)
				out, ok = o, e == nil
			} else {
				out, ok = project.EditPbxproj(txt, to, res.IOSBuild)
			}
			if ok && out != txt {
				add(bumpChange{File: rel, Kind: "version", Before: fmt.Sprintf("%s (%s)", rv.IOSVersion, rv.IOSBuild), After: fmt.Sprintf("%s (%s)", to, res.IOSBuild), content: out})
			}
		}
		if text != "" && p.IOS.ReleaseNotesFile != "" {
			if old, _ := readRel(p.IOS.ReleaseNotesFile); strings.TrimSpace(old) != text {
				add(bumpChange{File: p.IOS.ReleaseNotesFile, Kind: "ios_release_notes", After: trim(text, 60), content: text + "\n"})
			}
		}
	}
	if p.Changelog != "" && !noChangelog && text != "" {
		if txt, err := readRel(p.Changelog); err == nil {
			if out, changed := appendChangelog(txt, to, res.AndroidCode, res.IOSBuild, text, time.Now()); changed {
				add(bumpChange{File: p.Changelog, Kind: "changelog", After: "## [" + to + "]", content: out})
			}
		}
	}
	yesNow := yes && !dryRun
	if !o.Quiet {
		markNeedsYes(yes, dryRun)
	}
	if yesNow {
		setMode(envelope.ModeApplied)
		for _, c := range res.Changes {
			full := filepath.Join(repo, c.File)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return res, die(err)
			}
			if err := os.WriteFile(full, []byte(c.content), 0o644); err != nil {
				return res, die(err)
			}
		}
		res.Written = true
		if commit || push {
			var files []string
			for _, c := range res.Changes {
				files = append(files, c.File)
			}
			msg := fmt.Sprintf("release: %s (android code %d, ios build %s)", to, res.AndroidCode, orDefault(res.IOSBuild, "-"))
			gr, err := commitAndPush(context.Background(), repo, p, files, msg, push)
			res.Git = &gr
			if err != nil {
				return res, die(err)
			}
		}
	} else {
		setMode(envelope.ModeDryRun)
	}
	if len(res.Changes) == 0 {
		warn("NO_CHANGE", "every version file already holds these values; nothing to change")
	}
	return res, nil
}

// appendChangelog inserts a release section before the first released section
// (after any Unreleased block); it is idempotent per version.
func appendChangelog(text, version string, code int64, build, notes string, now time.Time) (string, bool) {
	if strings.Contains(text, "## ["+version+"]") {
		return text, false
	}
	head := fmt.Sprintf("## [%s] - %s", version, now.Format("2006-01-02"))
	if code > 0 || build != "" {
		parts := []string{}
		if code > 0 {
			parts = append(parts, fmt.Sprintf("Android %s / %d", version, code))
		}
		if build != "" {
			parts = append(parts, fmt.Sprintf("iOS %s / %s", version, build))
		}
		head += " (" + strings.Join(parts, ", ") + ")"
	}
	section := head + "\n\n" + strings.TrimSpace(notes) + "\n\n"
	lines := strings.SplitAfter(text, "\n")
	idx := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "## [") && !strings.HasPrefix(l, "## [Unreleased]") {
			idx = i
			break
		}
	}
	if idx < 0 {
		return strings.TrimRight(text, "\n") + "\n\n" + section, true
	}
	return strings.Join(lines[:idx], "") + section + strings.Join(lines[idx:], ""), true
}
