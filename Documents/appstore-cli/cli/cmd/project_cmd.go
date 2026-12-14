package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/keystore"
	"github.com/dallaslabs/appctl/core/project"
	"github.com/spf13/cobra"
)

// loadProfile returns the effective project profile of a registry app.
func loadProfile(alias string) (config.Profile, error) {
	p, ok := config.LoadProfile(journal.Dir(), alias)
	if !ok {
		return p, apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for app %q on host %s", alias, config.HostAlias())
	}
	return p, nil
}

// profileAndRepo returns the profile and the repo path for this host.
func profileAndRepo(alias string) (config.Profile, string, error) {
	p, err := loadProfile(alias)
	if err != nil {
		return p, "", err
	}
	repo := p.RepoPath()
	if repo == "" {
		return p, "", apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for app %q on host %s (the profile records repos for: %s)", alias, config.HostAlias(), strings.Join(repoHosts(p), ", "))
	}
	return p, repo, nil
}

func repoHosts(p config.Profile) []string {
	var out []string
	for k := range p.Repos {
		out = append(out, k)
	}
	return out
}

// projectCheck is one validated fact of a project profile.
type projectCheck struct {
	Name     string         `json:"name"`
	Verdict  string         `json:"verdict"` // pass | warn | fail | skip
	Summary  string         `json:"summary"`
	Fix      string         `json:"fix,omitempty"`
	Code     string         `json:"error_code,omitempty"`
	Evidence map[string]any `json:"evidence,omitempty"`
}

type projectShowResult struct {
	App      string            `json:"app"`
	Host     string            `json:"host"`
	RepoPath string            `json:"repo_path"`
	Source   string            `json:"source"` // seed | file
	Profile  config.Profile    `json:"profile"`
	Versions project.Versions  `json:"repo_versions"`
	Problems []string          `json:"problems,omitempty"`
	StoreIDs map[string]string `json:"registry"`
}

type projectWriteResult struct {
	App     string         `json:"app"`
	Path    string         `json:"path"`
	Written bool           `json:"written"`
	Changes []string       `json:"changes"`
	Profile config.Profile `json:"profile"`
}

type projectCheckResult struct {
	App      string         `json:"app"`
	Verdict  string         `json:"verdict"`
	RepoPath string         `json:"repo_path"`
	Checks   []projectCheck `json:"checks"`
}

func registryApp(arg string) (string, config.App, error) {
	alias, app, err := resolveAppRef(arg)
	if err != nil {
		return "", app, err
	}
	return alias, app, nil
}

func newProjectCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "project", Short: "Per-app project profile: repo, build and signing facts (show, init, set, check)",
		Long: `The project profile is everything appctl needs to release an app without guessing: the repo path per host,
the Android module/build task/version file/keystore reference, the iOS project/scheme/configuration/bundle id/team id,
the version files and the fastlane changelog and release-notes paths. Profiles are pre-seeded for the registry apps
that have a repo on this fleet and are refined by scanning the repo. Saved profiles live in $APPCTL_HOME/projects/<app>.json
and never contain a password: only the NAMES of variables that may hold one.`}
	cmd.AddCommand(newProjectShow(), newProjectInit(), newProjectSet(), newProjectCheck())
	return cmd
}

func newProjectShow() *cobra.Command {
	return &cobra.Command{
		Use: "show <app>", Short: "Show the effective project profile and what the repo declares", Args: cobra.ExactArgs(1),
		Long: "Prints the effective profile (saved file, else the seed), the repo path resolved for this host, the registry ids and the versions currently declared in the repo's version files. Read-only; no network.",
		Example: `  appctl project show cabinet-doors
  appctl project show weekend-playbook -o json
  appctl project show venus`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, app, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, err := loadProfile(alias)
			if err != nil {
				return die(err)
			}
			res := projectShowResult{App: alias, Host: config.HostAlias(), RepoPath: p.RepoPath(), Source: p.Source, Profile: p,
				StoreIDs: map[string]string{"asc_app_id": app.ASCAppID, "play_package": app.PlayPackage}}
			if res.RepoPath != "" {
				res.Versions, res.Problems = project.Read(res.RepoPath, gradleFileOf(p), xcconfigOf(p), pbxprojOf(p))
			}
			return render(res, func() {
				fmt.Printf("%s  (%s profile)  host %s  repo %s\n", alias, p.Source, res.Host, orDefault(res.RepoPath, "(none for this host)"))
				if p.Android != nil {
					fmt.Printf("  android: module %s task %s keystore %s alias %s expected %s\n", p.Android.Module, p.Android.BuildTask, p.Android.Keystore.Path, p.Android.Keystore.Alias, p.Android.Keystore.ExpectedSHA1)
				}
				if p.IOS != nil {
					fmt.Printf("  ios: project %s scheme %s bundle %s team %s signing host %s\n", p.IOS.Project, p.IOS.Scheme, p.IOS.BundleID, p.IOS.TeamID, p.IOS.SigningHost)
				}
				fmt.Printf("  repo versions: android %s (%d) ios %s (%s)\n", res.Versions.AndroidName, res.Versions.AndroidCode, res.Versions.IOSVersion, res.Versions.IOSBuild)
				for _, n := range p.Notes {
					fmt.Println("  note:", n)
				}
			})
		},
	}
}

func gradleFileOf(p config.Profile) string {
	if p.Android != nil {
		return p.Android.GradleFile
	}
	return ""
}
func xcconfigOf(p config.Profile) string {
	if p.IOS != nil {
		return p.IOS.XcconfigFile
	}
	return ""
}
func pbxprojOf(p config.Profile) string {
	if p.IOS != nil {
		return p.IOS.PbxprojFile
	}
	return ""
}

func writeProfileResult(alias string, p config.Profile, before config.Profile, hadBefore bool, yes bool) (projectWriteResult, error) {
	p.App = alias
	res := projectWriteResult{App: alias, Profile: p, Changes: diffProfiles(before, p)}
	res.Path = filepath.Join(config.ProfilesDir(journal.Dir()), alias+".json")
	if yes {
		path, err := config.SaveProfile(journal.Dir(), p)
		if err != nil {
			return res, err
		}
		res.Path, res.Written = path, true
		setMode(envelope.ModeApplied)
	} else {
		setMode(envelope.ModeDryRun)
		markNeedsYes(false, false)
	}
	return res, nil
}

func diffProfiles(a, b config.Profile) []string {
	fa, fb := flattenProfile(a), flattenProfile(b)
	var out []string
	for k, v := range fb {
		if old, ok := fa[k]; !ok || old != v {
			out = append(out, fmt.Sprintf("%s: %q -> %q", k, fa[k], v))
		}
	}
	for k, v := range fa {
		if _, ok := fb[k]; !ok {
			out = append(out, fmt.Sprintf("%s: %q -> (removed)", k, v))
		}
	}
	sortStrings(out)
	return out
}

func flattenProfile(p config.Profile) map[string]string {
	m := map[string]string{"owner_repo": fmt.Sprint(p.OwnerRepo), "changelog": p.Changelog, "firebase_project": p.FirebaseProject, "ga4_property": p.GA4Property}
	for h, r := range p.Repos {
		m["repos."+h] = r
	}
	if a := p.Android; a != nil {
		for k, v := range map[string]string{"module": a.Module, "build_task": a.BuildTask, "gradle_file": a.GradleFile, "aab_path": a.AABPath, "signing_mode": a.SigningMode,
			"signing_props_file": a.SigningPropsFile, "prop_prefix": a.PropPrefix, "changelog_dir": a.ChangelogDir, "keystore.path": a.Keystore.Path, "keystore.alias": a.Keystore.Alias,
			"keystore.expected_sha1": a.Keystore.ExpectedSHA1, "keystore.password_env": strings.Join(a.Keystore.PasswordEnv, ","), "test_tasks": strings.Join(a.TestTasks, ",")} {
			m["android."+k] = v
		}
	}
	if i := p.IOS; i != nil {
		for k, v := range map[string]string{"project": i.Project, "workspace": i.Workspace, "scheme": i.Scheme, "configuration": i.Configuration, "destination": i.Destination,
			"bundle_id": i.BundleID, "team_id": i.TeamID, "signing_host": i.SigningHost, "xcconfig_file": i.XcconfigFile, "pbxproj_file": i.PbxprojFile, "release_notes_file": i.ReleaseNotesFile} {
			m["ios."+k] = v
		}
	}
	return m
}

func newProjectInit() *cobra.Command {
	var repo string
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use: "init <app>", Short: "Scan the repo and write the project profile", Args: cobra.ExactArgs(1),
		Long: `Discovers as much as possible by reading the repo (no build, no network): the Android application module (gradle file with
applicationId/versionCode), its signing style (keystore.properties or gradle properties and the property prefix), the Xcode project,
shared scheme, Config.xcconfig, bundle id and team id, the fastlane metadata paths and the CHANGELOG. Discovered values only fill
EMPTY fields of the existing (seeded or saved) profile; values you already set win. Without --yes it prints what would be written.`,
		Example: `  appctl project init weekend-playbook
  appctl project init venus --repo /Volumes/Repository/project/venus-flutter --yes
  appctl project init nosuchapp --repo /tmp/none   # fails: UNKNOWN_APP`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, _, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			before, had := config.LoadProfile(journal.Dir(), alias)
			if repo == "" {
				repo = before.RepoPath()
			}
			if repo == "" {
				return die(apperr.Usage("--repo is required: no repo is recorded for app %s on host %s", alias, config.HostAlias()))
			}
			if st, err := os.Stat(repo); err != nil || !st.IsDir() {
				return die(apperr.Usage("--repo %s is not a directory", repo))
			}
			scanned := project.Scan(repo)
			merged := project.Merge(before, scanned)
			if merged.Repos == nil {
				merged.Repos = map[string]string{}
			}
			if before.RepoPath() != repo {
				merged.Repos[config.HostAlias()] = repo
			}
			merged.OwnerRepo = merged.OwnerRepo || scanned.OwnerRepo
			res, err := writeProfileResult(alias, merged, before, had, yes && !dryRun)
			if err != nil {
				return die(err)
			}
			return render(res, func() {
				verb := "would write"
				if res.Written {
					verb = "wrote"
				}
				fmt.Printf("%s %s (%d changes)\n", verb, res.Path, len(res.Changes))
				for _, c := range res.Changes {
					fmt.Println("  ", c)
				}
				if !res.Written {
					fmt.Println("Re-run with --yes to save.")
				}
			})
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "Repo path on THIS host (default: the profile's path for this host)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Save the profile (default: print what would change)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print only (same as omitting --yes)")
	return cmd
}

func newProjectSet() *cobra.Command {
	var yes, dryRun bool
	var s struct {
		repo, module, gradleFile, keystore, alias, sha1, bundleID, teamID, signingHost, scheme, xcconfig, pbxproj, notesFile, changelog, prefix, project, configuration, aab, buildTask, changelogDir string
		testTasks, passwordEnv                                                                                                                                                                        []string
		ownerRepo                                                                                                                                                                                     string
		firebaseProject, ga4Property                                                                                                                                                                  string
	}
	cmd := &cobra.Command{
		Use: "set <app>", Short: "Change single fields of the project profile", Args: cobra.ExactArgs(1),
		Long: `Sets only the flags you pass, leaving every other field alone, and saves the profile with --yes (dry run otherwise).
Passwords are never accepted here: --password-env takes the NAME of an environment variable.`,
		Example: `  appctl project set weekend-playbook --keystore ~/android-keystore-keys/weekend-playbook-keystore.jks --alias upload --yes
  appctl project set cabinet-doors --signing-host mac-studio --team-id 347T4ZL3BX --yes
  appctl project set cabinet-doors --expected-sha1 not-a-sha1   # fails: USAGE_ERROR`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, _, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			before, had := config.LoadProfile(journal.Dir(), alias)
			p := cloneProfileJSON(before)
			f := cmd.Flags()
			if f.Changed("repo") {
				if p.Repos == nil {
					p.Repos = map[string]string{}
				}
				p.Repos[config.HostAlias()] = s.repo
			}
			android := func() *config.AndroidProfile {
				if p.Android == nil {
					p.Android = &config.AndroidProfile{}
				}
				return p.Android
			}
			ios := func() *config.IOSProfile {
				if p.IOS == nil {
					p.IOS = &config.IOSProfile{}
				}
				return p.IOS
			}
			set := func(name string, dst *string, v string) {
				if f.Changed(name) {
					*dst = v
				}
			}
			if f.Changed("expected-sha1") {
				n := keystore.NormalizeSHA1(s.sha1)
				if n == "" {
					return die(apperr.Usage("--expected-sha1 %q is not a 20-byte SHA1 fingerprint", s.sha1))
				}
				android().Keystore.ExpectedSHA1 = n
			}
			if f.Changed("owner-repo") {
				p.OwnerRepo = s.ownerRepo == "true"
			}
			set("changelog", &p.Changelog, s.changelog)
			if f.Changed("firebase-project") {
				if s.firebaseProject != "" && !config.ValidFirebaseProject(s.firebaseProject) {
					return die(apperr.Usage("--firebase-project %q is not a Firebase project id (lowercase letters, digits and dashes, 6-30 characters); pass the project_id of google-services.json, never an API key", s.firebaseProject))
				}
				p.FirebaseProject = s.firebaseProject
			}
			if f.Changed("ga4-property") {
				if s.ga4Property != "" && !config.ValidGA4Property(s.ga4Property) {
					return die(apperr.Usage("--ga4-property %q is not a numeric GA4 property id (appctl firebase map --discover lists them)", s.ga4Property))
				}
				p.GA4Property = s.ga4Property
			}
			if f.Changed("module") || f.Changed("gradle-file") || f.Changed("keystore") || f.Changed("alias") || f.Changed("prop-prefix") || f.Changed("aab") || f.Changed("build-task") || f.Changed("changelog-dir") || f.Changed("test-task") || f.Changed("password-env") {
				a := android()
				set("module", &a.Module, s.module)
				set("gradle-file", &a.GradleFile, s.gradleFile)
				set("keystore", &a.Keystore.Path, s.keystore)
				set("alias", &a.Keystore.Alias, s.alias)
				set("prop-prefix", &a.PropPrefix, s.prefix)
				set("aab", &a.AABPath, s.aab)
				set("build-task", &a.BuildTask, s.buildTask)
				set("changelog-dir", &a.ChangelogDir, s.changelogDir)
				if f.Changed("test-task") {
					a.TestTasks = s.testTasks
				}
				if f.Changed("password-env") {
					a.Keystore.PasswordEnv = s.passwordEnv
				}
			}
			if f.Changed("bundle-id") || f.Changed("team-id") || f.Changed("signing-host") || f.Changed("scheme") || f.Changed("xcconfig") || f.Changed("pbxproj") || f.Changed("release-notes-file") || f.Changed("xcode-project") || f.Changed("configuration") {
				i := ios()
				set("bundle-id", &i.BundleID, s.bundleID)
				set("team-id", &i.TeamID, s.teamID)
				set("signing-host", &i.SigningHost, s.signingHost)
				set("scheme", &i.Scheme, s.scheme)
				set("xcconfig", &i.XcconfigFile, s.xcconfig)
				set("pbxproj", &i.PbxprojFile, s.pbxproj)
				set("release-notes-file", &i.ReleaseNotesFile, s.notesFile)
				set("xcode-project", &i.Project, s.project)
				set("configuration", &i.Configuration, s.configuration)
			}
			res, err := writeProfileResult(alias, p, before, had, yes && !dryRun)
			if err != nil {
				return die(err)
			}
			if len(res.Changes) == 0 {
				warn("NO_CHANGE", "no flag changed any field; nothing to write")
			}
			return render(res, func() {
				for _, c := range res.Changes {
					fmt.Println("  ", c)
				}
				if !res.Written {
					fmt.Println("dry run: re-run with --yes to save")
				}
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&s.repo, "repo", "", "Repo path on this host")
	fl.StringVar(&s.module, "module", "", "Android gradle module")
	fl.StringVar(&s.gradleFile, "gradle-file", "", "Gradle file with versionCode/versionName (repo relative)")
	fl.StringVar(&s.keystore, "keystore", "", "Upload keystore path")
	fl.StringVar(&s.alias, "alias", "", "Upload key alias")
	fl.StringVar(&s.sha1, "expected-sha1", "", "Upload key SHA1 Play expects")
	fl.StringSliceVar(&s.passwordEnv, "password-env", nil, "NAMES of variables that may hold the store password")
	fl.StringVar(&s.prefix, "prop-prefix", "", "Gradle property prefix, e.g. WEEKEND_RELEASE")
	fl.StringVar(&s.aab, "aab", "", "AAB output path (repo relative)")
	fl.StringVar(&s.buildTask, "build-task", "", "Gradle bundle task, e.g. :androidApp:bundleRelease")
	fl.StringVar(&s.changelogDir, "changelog-dir", "", "Play changelogs directory (repo relative)")
	fl.StringSliceVar(&s.testTasks, "test-task", nil, "Gradle unit-test task(s) to run before the build")
	fl.StringVar(&s.bundleID, "bundle-id", "", "iOS bundle id")
	fl.StringVar(&s.teamID, "team-id", "", "Apple team id")
	fl.StringVar(&s.signingHost, "signing-host", "", "ssh alias of the iOS signing host")
	fl.StringVar(&s.scheme, "scheme", "", "Xcode scheme")
	fl.StringVar(&s.configuration, "configuration", "", "Xcode configuration")
	fl.StringVar(&s.xcconfig, "xcconfig", "", "Config.xcconfig path (repo relative)")
	fl.StringVar(&s.pbxproj, "pbxproj", "", "project.pbxproj path (repo relative)")
	fl.StringVar(&s.project, "xcode-project", "", ".xcodeproj path (repo relative)")
	fl.StringVar(&s.notesFile, "release-notes-file", "", "iOS release_notes.txt path (repo relative)")
	fl.StringVar(&s.changelog, "changelog", "", "CHANGELOG path (repo relative)")
	fl.StringVar(&s.ownerRepo, "owner-repo", "", "true|false: pushing to origin main is allowed")
	fl.StringVar(&s.firebaseProject, "firebase-project", "", "Firebase/GCP project id for appctl firebase ... (id only, never a key)")
	fl.StringVar(&s.ga4Property, "ga4-property", "", "Numeric GA4 property id for appctl firebase metrics|revenue")
	fl.BoolVar(&yes, "yes", false, "Save the change (default: dry run)")
	fl.BoolVar(&dryRun, "dry-run", false, "Print only")
	return cmd
}

func newProjectCheck() *cobra.Command {
	var probe, record bool
	cmd := &cobra.Command{
		Use: "check <app>", Short: "Validate the profile against the repo, keystore and registry; explain each gap with a fix", Args: cobra.ExactArgs(1),
		Long: `Runs every offline check a release depends on and prints evidence plus a copy-pasteable fix for each failure: profile present,
repo path/git/clean tree/owner remote, registry Play package vs gradle applicationId, version files parse, gradlew, Android SDK,
keystore file and its certificate SHA1 against the expected upload key (finding the right file when the named one is wrong),
a password source (names only), Xcode project/scheme/bundle id/team id, signing host, changelog and notes paths.
--probe-hosts also tests ssh to the signing host. No store calls. A failing check exits 5 PROJECT_CHECK_FAILED with the full list in result.`,
		Example: `  appctl project check cabinet-doors
  appctl project check weekend-playbook -o json
  appctl project check weekend-playbook --probe-hosts   # also: ssh mac-studio true`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, app, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			res := runProjectChecks(alias, app, probe)
			recordSourceDir(selfSrcDefault()) // remembered for appctl self install (best effort)
			if record {
				recordKeystorePath(alias, res)
			}
			var failing []string
			for _, c := range res.Checks {
				switch c.Verdict {
				case "fail":
					failing = append(failing, c.Name)
				case "warn":
					warn("PROJECT_"+strings.ToUpper(strings.NewReplacer(".", "_").Replace(c.Name)), c.Summary)
				}
			}
			if err := render(res, func() { printProjectChecks(res) }); err != nil {
				return err
			}
			if len(failing) > 0 {
				e := apperr.Newf(apperr.CodeProjectCheckFailed, "project check failed for %s: %d failing checks (%s)", alias, len(failing), strings.Join(failing, ", "))
				for _, c := range res.Checks {
					if c.Verdict == "fail" && c.Fix != "" {
						e.NextActions = append(e.NextActions, apperr.NextAction{Command: c.Fix, Why: c.Name + ": " + c.Summary})
					}
				}
				return die(e)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&record, "record", false, "Write the keystore path found by the check into the profile (fixes a stale path)")
	cmd.Flags().BoolVar(&probe, "probe-hosts", false, "Also test ssh to the signing host")
	return cmd
}

func printProjectChecks(res projectCheckResult) {
	fmt.Printf("project check %s: %s (repo %s)\n", res.App, strings.ToUpper(res.Verdict), res.RepoPath)
	for _, c := range res.Checks {
		fmt.Printf("  %-5s %-24s %s\n", strings.ToUpper(c.Verdict), c.Name, c.Summary)
		if c.Fix != "" && c.Verdict != "pass" {
			fmt.Printf("        fix: %s\n", c.Fix)
		}
	}
}

// recordKeystorePath stores the verified keystore location in the profile.
func recordKeystorePath(alias string, res projectCheckResult) {
	for _, c := range res.Checks {
		if c.Name == "android.keystore" && c.Verdict == "pass" {
			if p, ok := c.Evidence["path"].(string); ok && p != "" {
				if prof, err := loadProfile(alias); err == nil && prof.Android != nil && prof.Android.Keystore.Path != p {
					prof.Android.Keystore.Path = p
					if _, err := config.SaveProfile(journalDirFn(), prof); err == nil {
						note("profile keystore path updated to " + p)
					}
				}
			}
		}
	}
}
