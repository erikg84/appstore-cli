package cmd

import (
	"fmt"
	"strings"
)

// covRow maps one manual step of the Weekend Playbook 1.1.0 / Cabinet Doors
// 5.0.1 releases to the appctl command that now does it and the test that
// proves it. A test fails if Command is not a real command/flag or Test does
// not exist. Status "partial" rows state why in Note.
type covRow struct {
	Platform string // ANDROID | IOS | BOTH
	Step     string
	Command  string
	Test     string
	Status   string // codified | partial
	Note     string
}

func c(p, step, command, test string) covRow { return covRow{p, step, command, test, "codified", ""} }

var coverageMatrix = []covRow{
	// ANDROID
	c("ANDROID", "Locate repo and module", "appctl project show", "TestProjectCommands"),
	c("ANDROID", "Seed/scan the per-app profile", "appctl project init", "TestProjectCommands"),
	c("ANDROID", "Correct single profile fields", "appctl project set", "TestProjectCommands"),
	c("ANDROID", "Scan keystore on disk by filename and SHA1", "appctl keystore find", "TestKeystoreCommands"),
	c("ANDROID", "Scan other hosts (mac-studio backups, ~/android-keystore-keys, ~/Documents)", "appctl keystore find --hosts", "TestFindLocalAndRemoteRankMatchFirst"),
	c("ANDROID", "Copy the right keystore from another host", "appctl keystore fetch --host", "TestKeystoreCommands"),
	c("ANDROID", "Verify keystore against the expected SHA1", "appctl keystore verify", "TestKeystoreCommands"),
	c("ANDROID", "Detect a wrong credentials-manifest entry", "appctl project check", "TestProjectCommands"),
	c("ANDROID", "Find the working store/key password without printing it", "appctl keystore resolve", "TestResolveFindsSourcesWithoutValues"),
	c("ANDROID", "Temporary keystore.properties or env overrides, deleted afterwards", "appctl build android", "TestBuildAndroid"),
	c("ANDROID", "local.properties / ANDROID_HOME for a fresh clone", "appctl build android --no-copy-local-properties", "TestBuildAndroid"),
	c("ANDROID", "Build from a clean clone of committed HEAD (no worktrees)", "appctl build android --clean-clone", "TestBuildAndroid"),
	c("ANDROID", "Run unit tests of touched modules, parse XML into per-module and total counts", "appctl build android --test-touched", "TestBuildAndroid"),
	c("ANDROID", "bundleRelease", "appctl build android", "TestBuildAndroid"),
	c("ANDROID", "Verify AAB versionCode, versionName, signer SHA1", "appctl build android --expect-code", "TestBuildAndroid"),
	c("ANDROID", "Copy the artifact to a stable path (artifacts[] with path/size/sha256/kind)", "appctl build android --artifact-dir", "TestBuildAndroid"),
	c("ANDROID", "Write changelogs/<versionCode>.txt (<=500 chars)", "appctl version bump --notes-file", "TestVersionCommands"),
	c("ANDROID", "Upload with track/status/rollout", "appctl release run --android-track", "TestReleaseRunFlow"),
	c("ANDROID", "Play validate then commit the edit", "appctl release run --yes", "TestReleaseRunFlow"),
	c("ANDROID", "Promote and staged rollout", "appctl release run --promote-to", "TestReleaseRunFlow"),
	c("ANDROID", "Confirm via release status / verify", "appctl release verify", "TestReleaseVerifyAndOnboard"),
	c("ANDROID", "Handle edits left open by a crashed run", "appctl release abort", "TestReleaseRunFlow"),
	c("ANDROID", "403 wrong-key recovery path", "appctl keystore find", "TestReleaseRunFlow"),
	c("ANDROID", "versionCode already used", "appctl version show", "TestVersionCommands"),
	c("ANDROID", "Keystore documented at a stale path: warn with the real one, record it", "appctl project check --record", "TestProjectCheckFrictions"),
	c("ANDROID", "Seed the expected upload SHA1 from the journal / last successful upload", "appctl keystore verify", "TestProjectCheckFrictions"),
	// IOS
	c("IOS", "Bump version/build in xcconfig or pbxproj", "appctl version bump --ios-build", "TestVersionCommands"),
	c("IOS", "Unsigned archive with CODE_SIGNING_ALLOWED=NO, right scheme/config/destination", "appctl build ios", "TestBuildIOS"),
	c("IOS", "Verify bundle id/version/build inside the archive by content", "appctl build ios --expect-build", "TestBuildIOS"),
	c("IOS", "Check Distribution certs/profiles (3-cert cap) first, never create", "appctl signing certs list", "TestSignIOS"),
	c("IOS", "Flag duplicate/clutter profiles as a blocker", "appctl signing profiles delete", "TestSignIOS"),
	c("IOS", "Test the signing host (ssh, keychain unlocked, identity) before archiving", "appctl sign ios --check-host", "TestSignIOS"),
	c("IOS", "Ship archive to the signing host (tar+scp)", "appctl sign ios --host", "TestSignIOS"),
	c("IOS", "exportArchive with generated ExportOptions and ASC API key flags", "appctl sign ios --yes", "TestSignIOS"),
	c("IOS", "Locked keychain: stop with the exact human command and resume", "appctl sign ios --resume", "TestSignIOS"),
	c("IOS", "Copy the IPA back (found by content, not name), verify signer/profile/build", "appctl sign ios --out", "TestSignIOS"),
	c("IOS", "altool validate and upload", "appctl upload --store apple", "TestUploadAppleOnlyDeliversWithYes"),
	c("IOS", "Wait for processing", "appctl builds wait", "TestBuildsWaitReturnsWhenValid"),
	c("IOS", "Export-compliance declaration", "appctl submit --uses-non-exempt-encryption", "TestSubmitDryRunIsReadOnlyAndYesExecutes"),
	c("IOS", "Create/rename version, whatsNew create-vs-PATCH, attach build, review submission", "appctl submit --whats-new-file", "TestSubmitDryRunIsReadOnlyAndYesExecutes"),
	c("IOS", "Age-rating gaps via associatedErrors -> age-rating set (owner decides)", "appctl age-rating set", "TestReleaseRunFlow"),
	c("IOS", "Phased release", "appctl release run --phased-release", "TestReleaseRunFlow"),
	c("IOS", "Verify live state", "appctl release verify", "TestReleaseVerifyAndOnboard"),
	c("IOS", "Handle ASC rejections and existing drafts", "appctl release resume", "TestReleaseRunFlow"),
	// BOTH
	c("BOTH", "Dirty-tree warning and the two ways forward (commit-dirty / clean clone)", "appctl release run --commit-dirty", "TestReleaseRunFlow"),
	c("BOTH", "Commit and push main for owner repos only (never worktrees/PRs)", "appctl version bump --push", "TestVersionCommands"),
	c("BOTH", "Release notes authoring and char limits (Play 500, Apple 4000)", "appctl version bump --notes", "TestVersionCommands"),
	c("BOTH", "Append the CHANGELOG", "appctl version bump", "TestVersionCommands"),
	c("BOTH", "Evidence/journal per step", "appctl journal", "TestReleaseRunFlow"),
	c("BOTH", "Resumable state and idempotent steps", "appctl release resume", "TestReleaseRunFlow"),
	c("BOTH", "One-command orchestration with a dry-run plan", "appctl release run", "TestReleaseRunFlow"),
	c("BOTH", "First-release readiness and console-only human steps", "appctl onboard", "TestReleaseVerifyAndOnboard"),
	c("BOTH", "Fleet install with rollback", "appctl self install", "TestSelfAndRemote"),
	c("BOTH", "Fleet rollback", "appctl self rollback", "TestSelfAndRemote"),
	c("BOTH", "Fleet rollout over the ssh aliases", "appctl self rollout --hosts", "TestSelfAndRemote"),
	c("BOTH", "Find Go and the source checkout on a minimal-PATH ssh host; show go build stderr", "appctl self install --src", "TestSelfPrerequisites"),
	c("BOTH", "Verify plain appctl resolves to the new build on the login-shell PATH; report shadowing", "appctl self install", "TestSelfPathVerification"),
	c("BOTH", "Put ~/.local/bin first in ~/.zshenv, ~/.profile, ~/.bash_profile (backups, idempotent)", "appctl self install --fix-path", "TestSelfPathVerification"),
	c("BOTH", "Windows host install replacing the copy PATH finds (or .local\\bin), previous-copy rollback, via a shipped .cmd script", "appctl self rollback", "TestSelfWindows"),
	c("BOTH", "Windows code-integrity (Smart App Control) block detected, diagnosed and rolled back with a step trace", "appctl self install", "TestSelfWindowsPolicyBlockAndDiagnostics"),
	c("BOTH", "ssh banner noise (post-quantum warning, stream fd) never fails or pollutes a result", "appctl self status --hosts", "TestCleanSSHNoiseAndExitStatus"),
	c("BOTH", "Give other fleet hosts the publishing credentials (keys copied 600/700, env wired, sha256-checked, live-verified)", "appctl self creds push", "TestSelfCredsPushRemove"),
	c("BOTH", "See which credential variables/files/live auth work on each host without printing values", "appctl self creds status", "TestSelfCredsStatus"),
	c("BOTH", "Take the credentials off a host again", "appctl self creds remove", "TestSelfCredsPushRemove"),
	c("BOTH", "Same store spellings everywhere (apple=ios, google=android=play, all=both)", "appctl reviews --store", "TestStoreFlagsAcceptBothSpellings"),
	c("ANDROID", "Play reviews only cover ~7 days; warn and point to the Play Console web UI", "appctl reviews list --store android", "TestReviewsPlayWindowWarning"),
	c("ANDROID", "Per-app Firebase project and GA4 property (registry, profile or env), used by firebase metrics|crashes|revenue", "appctl firebase map", "TestFirebasePerAppResolution"),
	c("ANDROID", "Revenue and engagement from GA4 for one app", "appctl firebase revenue", "TestFirebasePerAppResolution"),
	c("ANDROID", "Play vitals: crash, ANR, slow start, slow rendering, wakeups (Play Developer Reporting API)", "appctl vitals --metric crash", "TestVitalsPlayAndApple"),
	c("IOS", "iOS performance metrics and diagnostic signatures (ASC perfPowerMetrics, diagnosticSignatures)", "appctl vitals --store ios", "TestVitalsPlayAndApple"),
	c("BOTH", "Read the store listing (text, screenshots, categories, privacy URLs) without opening a console", "appctl listing show", "TestListingShowBothStores"),
	c("BOTH", "Check the live version of an app that is not in the registry by package or bundle id", "appctl published --package", "TestPublishedByPackageAndBundleID"),
	c("BOTH", "List every app on both store accounts and which are missing from the registry", "appctl apps discover", "TestAppsDiscover"),
	c("BOTH", "Know whether a store asks the owner to fix a policy issue or App Review rejection", "appctl policy status", "TestPolicyStatus"),
	c("ANDROID", "Tell a not-yet-propagated Play reports grant from a wrong bucket id, and name the financial-reports permission", "appctl diagnose", "TestPlayReportsBucketCausesAndFinancialPermission"),
	c("IOS", "Read Apple analytics reports (instances, segments) without creating a report request", "appctl reports apple analytics", "TestAnalyticsReadNeverCreates"),
	c("IOS", "One-time creation of the ONGOING analytics report request, owner-approved, idempotent", "appctl reports apple analytics-setup", "TestAnalyticsSetupIsIdempotentAndGated"),
	c("BOTH", "Read AdMob revenue, apps and mediation per registry alias (OAuth user grant, read-only)", "appctl admob report", "TestAdMobAppsAndReports"),
	c("BOTH", "Owner authorizes AdMob read access without appctl automating the consent", "appctl admob login", "TestAdMobLoginPrintsURLAndStoresOnlyARefreshToken"),
	c("IOS", "Backfill Apple analytics history: older instances and all segments by date or count", "appctl reports apple analytics --since", "TestAnalyticsHistoryBackfill"),
	c("BOTH", "All-apps commands skip retired registry apps (dead store ids) with a note; an explicit alias still works", "appctl apps", "TestRetiredAppsAreSkippedInAllCommands"),
	c("BOTH", "Find GA4 properties and be told plainly when the service account sees none", "appctl firebase map --discover", "TestFirebaseDiscoverNoPropertiesWarns"),
	c("BOTH", "Carry the AdMob client file and refresh token to another host, verified, with a live AdMob check", "appctl self creds push --only admob", "TestSelfCredsAdMob"),
	c("BOTH", "Retention and crash-free that GA4 does not compute are null with a warning, never 0", "appctl firebase metrics", "TestFirebaseMetricsRetentionIsNullNotZero"),
	c("BOTH", "GA4 report without rows is no data (null, GA4_NO_DATA), a real zero stays 0", "appctl firebase metrics", "TestFirebaseMetricsNoRowsIsNullNotZero"),
	c("BOTH", "Install stats without data are no rows (IOS_INSTALLS_NO_DATA), missing metrics null, never a zero row", "appctl installs", "TestInstallsIOSNoDataIsNoRowNotZeros"),
	c("BOTH", "Which hosts run which build, and which are behind main", "appctl self status --hosts", "TestSelfStatus"),
	c("BOTH", "Long builds exceed tool timeouts: tracked background jobs, never pkill", "appctl jobs cancel", "TestJobs"),
	c("BOTH", "Run a build/sign/release detached and collect it later", "appctl release run --detach", "TestJobs"),
	c("BOTH", "Remote steps through a shipped script, never inline quoting", "appctl remote run --script-file", "TestSelfAndRemote"),
	c("BOTH", "Missing helper tools reported with install commands; no gh dependency", "appctl project check", "TestProjectCheckFrictions"),
	c("BOTH", "Self-documenting CLI: long help, topics, manual", "appctl docs --all", "TestHelpSystem"),
	{"BOTH", "Edit the Windows user PATH so appctl.exe wins over old cargo builds", "appctl self status --hosts", "TestSelfWindows", "partial", "appctl prints the exact PowerShell human_action but never edits the Windows PATH itself"},
	{"IOS", "Reply to App Review in the Resolution Center", "appctl help limitations", "TestResolutionCenterIsDocumentedAsUnavailable", "partial", "not in the public App Store Connect API; documented, not codifiable"},
	{"IOS", "Unlock the signing keychain", "appctl sign ios --check-host", "TestSignIOS", "partial", "only the owner can type the password; appctl detects, stops with the exact command and resumes"},
}

func renderCoverageText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d rows: manual step -> appctl command -> test. A test fails when a row names a command or test that does not exist.\n\n", len(coverageMatrix))
	for _, r := range coverageMatrix {
		mark := ""
		if r.Status != "codified" {
			mark = "  [PARTIAL: " + r.Note + "]"
		}
		fmt.Fprintf(&b, "%-8s %-78s\n         -> %s   (%s)%s\n", r.Platform, r.Step, r.Command, r.Test, mark)
	}
	return b.String()
}

func coverageMarkdown() string {
	var b strings.Builder
	b.WriteString("# Release coverage matrix\n\nGenerated by `appctl docs --coverage` (also `appctl help coverage`). Every manual step of the Weekend Playbook 1.1.0 and Cabinet Doors 5.0.1 releases maps to an appctl command and a test; `TestCoverageAndFrictions` fails if a row points to a command, flag or test that does not exist.\n\n")
	fmt.Fprintf(&b, "Rows: %d\n\n| Platform | Manual step | appctl | Test | Status |\n|---|---|---|---|---|\n", len(coverageMatrix))
	for _, r := range coverageMatrix {
		st := r.Status
		if r.Note != "" {
			st += ": " + r.Note
		}
		fmt.Fprintf(&b, "| %s | %s | `%s` | `%s` | %s |\n", r.Platform, r.Step, r.Command, r.Test, st)
	}
	return b.String()
}

// frictions are the things that did not work smoothly in the first two releases and the CLI behavior that now handles each.
type friction struct {
	N        int
	Problem  string
	Handling string
	Command  string
	Test     string
}

var frictions = []friction{
	{1, "Keystore documented at a stale path; keystore.properties missing in a fresh clone", "project check searches known locations and hosts by filename and SHA1, warns about stale doc paths with the real value, --record writes it into the profile; build generates a temporary keystore.properties itself", "appctl project check --record", "TestProjectCheckFrictions"},
	{2, "Clean clone had no local.properties (SDK location not found after 18s)", "build detects ANDROID_HOME / ~/Library/Android/sdk / the source checkout's local.properties in preflight and creates local.properties in the clone", "appctl build android", "TestBuildAndroid"},
	{3, "Long builds hit tool timeouts; pkill killed the ssh session", "build/sign/release run are tracked jobs (pid, process groups, log, envelope); --detach returns at once; jobs list/status/logs/wait/cancel signal only the job's own processes", "appctl jobs cancel", "TestJobs"},
	{4, "zsh 'no matches found' on remote globs; wildcard plutil silently failed", "No shell globs anywhere: paths are resolved in Go or with quoted find over bash -s, and printed in the envelope as artifacts[] (path, size, sha256, kind)", "appctl build android", "TestBuildAndroid"},
	{5, "IPA and .app names come from the scheme/target, not the alias", "Artifacts are discovered by content (bundle id inside Info.plist), not by assumed name", "appctl sign ios", "TestSignIOS"},
	{6, "Archive version/build had to be verified by hand", "build ios reads bundle id/version/build from the archive and fails loudly with BUILD_ARTIFACT_MISMATCH", "appctl build ios --expect-build", "TestBuildIOS"},
	{7, "Uncommitted work was part of the release", "release run preflight lists the dirty files and offers exactly two next_actions: --commit-dirty (generated message, build outputs excluded, profile commit_ignore) or --from-clean-clone --commit", "appctl release run --commit-dirty", "TestReleaseRunFlow"},
	{8, "gh not installed; helper tools missing", "project check reports missing git/java/keytool/xcodebuild/ssh with install commands; nothing in appctl depends on gh", "appctl project check", "TestProjectCheckFrictions"},
	{9, "Previous accepted signer SHA1 had to be derived from an old AAB", "The expected upload SHA1 is seeded from the profile, the registry, the last PLAY_WRONG_SIGNING_KEY or the signer recorded by the last successful upload", "appctl keystore verify", "TestProjectCheckFrictions"},
	{10, "Tests took ~8 minutes with an unhelpful log; counts parsed by hand", "build android --test prints module-by-module results and a total in result.tests", "appctl build android --test-touched", "TestBuildAndroid"},
	{11, "BSD/zsh quoting, hung heredocs, quoting over ssh", "Remote steps are shipped as scripts on stdin (bash -s); appctl remote run does it for one-off steps", "appctl remote run --script-file", "TestSelfAndRemote"},
	{12, "CI keychains/certs/profiles created by past automation polluted the account", "sign ios never creates certs or profiles; preflight refuses without an active Distribution cert and ACTIVE profile, and treats duplicate ACTIVE profiles as a blocker with signing profiles delete as next action", "appctl signing profiles delete", "TestSignIOS"},
	{13, "Export worked only after the owner unlocked the keychain; export script hand-written", "sign ios generates the export; --check-host tests (without prompting) reachability, keychain and identity before a long archive; a locked keychain stops with the exact unlock command and resumes", "appctl sign ios --check-host", "TestSignIOS"},
	{14, "self rollout failed on every host over ssh: no Go on the minimal PATH, no APPCTL_SRC, only 'exit status 1'", "self install locates Go itself (PATH, $GOROOT, /opt/homebrew/bin, /usr/local/go/bin, ~/go/bin), resolves the source from --src, $APPCTL_SRC, source_dir in $APPCTL_HOME/config.json, build metadata, the cwd and known paths, names the missing prerequisite and puts go build stderr in result.hosts[].detail", "appctl self install --src", "TestSelfPrerequisites"},
	{15, "After install plain appctl still ran an old /usr/local/bin copy; bash login shells skipped ~/.profile", "self install checks bash -lc and zsh -c command -v appctl, reports shadowing with the exact fix (sudo steps as human_action), --fix-path edits ~/.zshenv, ~/.profile and ~/.bash_profile idempotently with backups", "appctl self install --fix-path", "TestSelfPathVerification"},
	{16, "Windows hosts were reported 'unreachable: ssh exited with status 1'", "detectPlatform falls back to cmd /c ver; Windows gets appctl.exe in %USERPROFILE%\\.local\\bin with appctl.exe.previous; other OSes are unsupported_os with manual steps; real unreachability is still HOST_UNREACHABLE", "appctl self install", "TestSelfWindows"},
	{17, "A rollout could not be verified in one call", "self status --hosts all prints installed build id (version + commit), path, login-shell resolution and which hosts are behind the current commit, with the rollout command", "appctl self status --hosts all", "TestSelfStatus"},
	{18, "Windows hosts reported unreachable: 'cmd /c ver' left a stray quote ('ver\"' is not recognized); ssh printed a post-quantum banner with exit 0", "Windows is detected with the plain default-shell commands (ver, echo %OS%), never a cmd /c wrapper; quoting-heavy steps are generated .cmd scripts that are scp'd and run; exit status decides failure and known ssh banner lines are stripped from details; install replaces the copy `where appctl` finds under the profile, else %USERPROFILE%\\.local\\bin with a human_action for the shadowing copy", "appctl self status --hosts", "TestSelfWindows"},
	{19, "Windows install on blackpicollo failed with only 'verify-help ... status 4': the new exe was blocked by Smart App Control and the verify output was thrown away", "the install script logs STEP=<name> RC=<errorlevel> for every step, keeps the verify output, retries transient locks, restores the previous copy and reports a policy block as such; plan and status read the Smart App Control state (reg query, no admin needed), warn before any install and list the human options (sign with a trusted CA, or the owner turns Smart App Control off); blocked hosts are listed in result.blocked_hosts, not offered as rollout targets", "appctl self install", "TestSelfWindowsPolicyBlockAndDiagnostics"},
	{20, "creds push to mac-studio failed its sha256 check although the copy was fine: sha256sum there is /sbin/sha256sum, not GNU coreutils, and its output was not a bare digest", "hashing on the host tries shasum -a 256, sha256sum, openssl dgst -sha256 and sha256 in order and accepts the first output that contains a 64-hex digest in any format (hash  file, SHA256 (file) = hash, spaced certutil); if none does the push fails naming the tools tried and removes the copy", "appctl self creds push", "TestCredsHashToolFormats"},
	{21, "creds push still failed its sha256 check on mac-studio after the tool fix: the runner redacts every captured line and blanked the 64-hex digest the script echoed, so the comparison never saw a digest (same class as the 40-hex commit ids); tests passed because the fakes skipped redaction", "digests are compared ON the host (the expected value goes into the script, it is not a secret) and only SHA_OK/SHA_BAD/NOHASH come back, on POSIX and Windows (certutil compare inside the .cmd); no long token is parsed from captured output anywhere (commit ids are 12 chars); the fleet and creds fakes now apply redact.Text to captured output so this class fails in tests", "appctl self creds push", "TestCapturedOutputTokensSurviveRedaction"},
	{22, "Play installs, acquisition, crash, earnings and sales reports failed with an opaque GCS 403 (UPSTREAM_REJECTED): the service account lacks the Play Console grant 'View app information and download bulk reports'", "every Play report command maps the bucket 403/401 to HUMAN_ACTION_REQUIRED with the exact console step and next actions; appctl diagnose --store google has a play.reports_bucket check that names the missing grant (storage.objects.list); the step is in help human-steps", "appctl reports play files", "TestPlayReportsForbiddenIsHumanAction"},
	{23, "Play vitals returned 403 from the Reporting API and nobody knew which Play Console permission was missing", "appctl vitals maps the 403 to HUMAN_ACTION_REQUIRED naming 'View app quality information (read-only)' with the console path; no-data and unknown-package answers are VITALS_UNAVAILABLE, and in a two-store read one failing store is a partial result (exit 7) instead of hiding the other store", "appctl vitals", "TestVitalsFailuresAreClear"},
	{24, "Apps outside the registry (Pillbox, AbracaFlash, ...) could not be checked against the stores, and nothing listed what the accounts hold", "published --package/--bundle-id checks any app by store id without an alias; apps discover lists every app of the App Store Connect account and every app the Play service account sees, marks registry membership, and states the Play limitation (no API enumerates a whole developer account)", "appctl apps discover", "TestAppsDiscover"},
	{25, "Reading install stats silently created an Apple analytics report request, a store write hidden in a read command", "the read path never creates a request; the one-time creation is reports apple analytics-setup (dry run unless --yes, idempotent: lists existing requests first, never a duplicate, prints request ids); a missing request or an Admin-role 403 ends HUMAN_ACTION_REQUIRED with the step", "appctl reports apple analytics-setup", "TestAnalyticsSetupIsIdempotentAndGated"},
	{26, "AdMob revenue could not be read: the API accepts no service account and the OAuth grant needs the owner's browser consent", "admob login prints the authorization URL and waits for the loopback redirect or accepts the pasted redirect address (--code); only a refresh token is stored (mode 600, ADMOB_TOKEN_FILE); every admob command ends HUMAN_ACTION_REQUIRED with the exact step until then", "appctl admob login", "TestAdMobWithoutCredentialsIsHumanAction"},
	{27, "Dead store ids (snake, kmp-demo; since removed from the registry) failed every all-apps run, and a project guessed from a console list (polity-now) looked like a real mapping", "the registry has a retired flag: all-apps commands (published, release status, firebase map, analytics-setup --all) skip retired apps with APPS_RETIRED_SKIPPED, an explicit alias still works; registry Firebase projects must come from the app's own config or firebase-apps.json, never a guess", "appctl apps", "TestRetiredAppsAreSkippedInAllCommands"},
	{28, "appctl installs returned one iOS row of zeros with an empty date (Mobile Operations cached and showed it): Apple's analytics segments are tab-separated but were read as CSV, so each line was one column, no date or count was found and the parser zero-filled the row", "analytics segments are read tab-separated; iOS installs aggregate the DAILY download and installation/deletion instances of the month per day (newest instance per restated day); a row without a date is dropped; a metric a store does not report is null, never 0 (iOS activeDevices, Play crash rate); a store with no rows is IOS_INSTALLS_NO_DATA / ANDROID_INSTALLS_NO_DATA; with --store both one failing store is partial (exit 7)", "appctl installs", "TestInstallsIOSNoDataIsNoRowNotZeros"},
}

func frictionsMarkdown() string {
	var b strings.Builder
	b.WriteString("# Known frictions and the appctl behavior that handles each\n\nGenerated by `appctl docs --frictions` (also `appctl help frictions`). A test checks every command and test named here exists.\n\n| # | What went wrong | What appctl does now | Command | Test |\n|---|---|---|---|---|\n")
	for _, f := range frictions {
		fmt.Fprintf(&b, "| %d | %s | %s | `%s` | `%s` |\n", f.N, f.Problem, f.Handling, f.Command, f.Test)
	}
	return b.String()
}

func renderFrictionsText() string {
	var b strings.Builder
	for _, f := range frictions {
		fmt.Fprintf(&b, "%2d. %s\n    NOW: %s\n    USE: %s\n", f.N, f.Problem, f.Handling, f.Command)
	}
	return b.String()
}
