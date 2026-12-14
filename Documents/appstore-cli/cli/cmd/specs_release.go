package cmd

import "github.com/dallaslabs/appctl/core/apperr"

// Capability and long-help registrations for the release-automation commands.
// Each command's flags, exit codes and JSON shape are generated from the live
// command tree and these specs; only the human guidance lives here.

var (
	mDry     = []string{"dry-run", "applied"}
	mReadDry = []string{"read", "dry-run"}
)

func init() {
	// ── project ──
	regSpec("project show", capSpec{AppArg: true, Modes: mRead, Result: projectShowResult{}, Errors: []string{apperr.CodeUnknownApp, apperr.CodeProjectProfileMissing},
		Note: "Reads the profile (file under $APPCTL_HOME/projects or the pre-seeded one) and what the repo declares. No network."})
	regSpec("project init", capSpec{NeedsYes: true, Journal: true, AppArg: true, Modes: mDry, Result: projectWriteResult{}, Errors: []string{apperr.CodeUnknownApp, apperr.CodeProjectProfileMissing},
		Note: "Writes $APPCTL_HOME/projects/<app>.json (0600); dry run lists the discovered fields."})
	regSpec("project set", capSpec{NeedsYes: true, Journal: true, AppArg: true, Modes: mDry, Result: projectWriteResult{}, Errors: []string{apperr.CodeUnknownApp, apperr.CodeProjectProfileMissing, apperr.CodeUsageError}})
	regSpec("project check", capSpec{AppArg: true, Modes: mRead, Result: projectCheckResult{}, Errors: []string{apperr.CodeProjectCheckFailed, apperr.CodeKeystoreWrongKey, apperr.CodeKeystoreNotFound, apperr.CodeProjectProfileMissing},
		Note: "Local checks (repo, version files, keystore fingerprint, Android SDK, git state); --probe-hosts also checks ssh to the signing host."})
	regHelp("project show", helpSpec{
		When:     "Before any release, to see exactly which repo, module, version files, keystore reference and signing host appctl will use.",
		Prereqs:  []string{"The app is in the registry (appctl apps)."},
		Examples: []helpEx{{Cmd: "appctl project show weekend-playbook", Note: "human summary"}, {Cmd: "appctl project show cabinet-doors -o json", Note: "machine-readable profile plus repo-declared versions"}, {Cmd: "appctl project show nosuchapp", Note: "fails UNKNOWN_APP: run appctl apps for aliases", Fail: true}},
		Errors:   map[string]string{apperr.CodeProjectProfileMissing: "no profile on this host: appctl project init <app> --yes"},
		See:      []string{"project check", "project init", "guide new-app-onboarding"}})
	regHelp("project init", helpSpec{
		When:        "Onboarding an app, or on a new machine whose checkout path differs.",
		Prereqs:     []string{"A local checkout of the app repo (pass --repo if it is not at the seeded path)."},
		SideEffects: []string{"Writes $APPCTL_HOME/projects/<app>.json."}, Undo: "Delete that file; the pre-seeded profile (if any) applies again.",
		Examples: []helpEx{{Cmd: "appctl project init iss-spotter", Note: "dry run: lists what the repo scan discovered"}, {Cmd: "appctl project init iss-spotter --repo ~/code/ISSSpotterAppCMP --yes", Note: "write it"}, {Cmd: "appctl project init iss-spotter --repo /does/not/exist --yes", Note: "fails PROJECT_CHECK_FAILED: the repo path is wrong", Fail: true}},
		See:      []string{"project set", "project check"}})
	regHelp("project set", helpSpec{
		When:        "Correcting one field of the profile (for example a wrong keystore path or the expected SHA1) without re-scanning.",
		SideEffects: []string{"Rewrites the profile file."}, Undo: "Run project set again with the old value.",
		Examples: []helpEx{{Cmd: "appctl project set weekend-playbook --keystore ~/Documents/weekend-playbook-keystore.jks --yes", Note: "point at the right keystore"}, {Cmd: "appctl project set cabinet-doors --signing-host mac-studio --yes", Note: "iOS signing host"}, {Cmd: "appctl project set cabinet-doors", Note: "dry run: shows the diff", Fail: false}, {Cmd: "appctl project set cabinet-doors --yes", Note: "fails USAGE_ERROR: pass at least one field flag", Fail: true}},
		See:      []string{"project show", "project check"}})
	regHelp("project check", helpSpec{
		When:     "Before a release and whenever something fails mysteriously: it names every gap and its fix.",
		Examples: []helpEx{{Cmd: "appctl project check cabinet-doors", Note: "WARN: dirty working tree is reported, not fatal"}, {Cmd: "appctl project check weekend-playbook -o json", Note: "fails PROJECT_CHECK_FAILED while the right keystore is only on mac-studio: next_actions has keystore find/fetch", Fail: true}, {Cmd: "appctl project check weekend-playbook --probe-hosts", Note: "also ssh-probes the signing host"}},
		Errors:   map[string]string{apperr.CodeKeystoreWrongKey: "the configured keystore is not the Play upload key: appctl keystore find <app> --hosts mac-studio"},
		See:      []string{"keystore verify", "guide keystores", "guide troubleshooting-index"}})

	// ── version ──
	regSpec("version show", capSpec{AppArg: true, Net: true, Modes: mRead, Result: versionShowResult{}, Errors: []string{apperr.CodeVersionCollision, apperr.CodeProjectProfileMissing, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed},
		Note: "--offline skips the store reads and shows repo versions only."})
	regSpec("version bump", capSpec{NeedsYes: true, Journal: true, AppArg: true, Net: true, Modes: mDry, Result: bumpResult{},
		Errors: []string{apperr.CodeVersionCollision, apperr.CodeVersionSourceBad, apperr.CodeGitDirtyTree, apperr.CodeGitPushRefused, apperr.CodeUsageError}})
	regHelp("version show", helpSpec{
		When:     "First step of every release: shows what the repo says, what each store has, the next free versionCode / build number, and any collision.",
		Examples: []helpEx{{Cmd: "appctl version show cabinet-doors", Note: "repo 5.0.1/32 vs Play 32 vs App Store 5.0.0 build 22; next free 33 / 24"}, {Cmd: "appctl version show weekend-playbook --offline -o json", Note: "repo files only, no network"}, {Cmd: "appctl version show weekend-playbook -o json", Note: "warns VERSION_COLLISION when the repo versionCode is already on Play", Fail: true}},
		See:      []string{"version bump", "guide versioning"}})
	regHelp("version bump", helpSpec{
		When:        "Moving the repo to a new release: edits every version source file (Gradle versionCode/versionName, xcconfig or pbxproj), writes the Play changelog file (<=500 chars), the iOS release notes (<=4000) and appends the CHANGELOG.",
		SideEffects: []string{"Edits files in the app repo; with --commit a local git commit; with --push also pushes main (owner repos only)."}, Undo: "git checkout -- <files> (or git revert the commit).",
		Examples: []helpEx{{Cmd: "appctl version bump cabinet-doors --to 5.0.2 --notes-file notes.txt", Note: "dry run: the exact file edits"}, {Cmd: "appctl version bump cabinet-doors --to 5.0.2 --notes-file notes.txt --commit --yes", Note: "apply and commit"}, {Cmd: "appctl version bump cabinet-doors --to 5.0.1 --notes hello --yes", Note: "fails VERSION_COLLISION: 5.0.1 is already released", Fail: true}},
		See:      []string{"version show", "release run", "guide versioning"}})

	// ── keystore ──
	regSpec("keystore find", capSpec{AppArg: true, Modes: mRead, Result: keystoreFindResult{}, Errors: []string{apperr.CodeKeystoreNotFound, apperr.CodeHostUnreachable}, Note: "Fingerprints candidates; opens password-protected ones using env/credential files without printing anything secret."})
	regSpec("keystore verify", capSpec{AppArg: true, Modes: mRead, Result: keystoreVerifyResult{}, Errors: []string{apperr.CodeKeystoreWrongKey, apperr.CodeKeystoreNotFound, apperr.CodeKeystorePasswordNone}})
	regSpec("keystore resolve", capSpec{AppArg: true, Modes: mRead, Result: keystoreResolveResult{}, Errors: []string{apperr.CodeKeystorePasswordNone, apperr.CodeKeystoreNotFound}, Note: "Result contains only environment variable NAMES and file labels, never values."})
	regSpec("keystore fetch", capSpec{NeedsYes: true, Journal: true, AppArg: true, Modes: mDry, Result: keystoreFetchResult{}, Errors: []string{apperr.CodeKeystoreNotFound, apperr.CodeHostUnreachable}})
	regHelp("keystore find", helpSpec{
		When:     "Play rejected an upload (PLAY_WRONG_SIGNING_KEY) or project check says the keystore is wrong: find the file whose fingerprint equals the one Play expects.",
		Prereqs:  []string{"The expected upload-key SHA1 is in the profile or in an earlier PLAY_WRONG_SIGNING_KEY journal entry.", "For --hosts: ssh aliases that work non-interactively."},
		Examples: []helpEx{{Cmd: "appctl keystore find weekend-playbook --hosts mac-studio", Note: "searches ~/android-keystore-keys, ~/Documents and signing backups on mac-studio"}, {Cmd: "appctl keystore find cabinet-doors --dir ~/keys -o json", Note: "extra directory"}, {Cmd: "appctl keystore find weekend-playbook", Note: "fails KEYSTORE_NOT_FOUND locally: add --hosts mac-studio", Fail: true}},
		See:      []string{"keystore fetch", "guide keystores", "guide signing-android"}})
	regHelp("keystore verify", helpSpec{
		When:     "Prove that the keystore the profile points at is the one Play expects, before spending a build on it.",
		Examples: []helpEx{{Cmd: "appctl keystore verify cabinet-doors", Note: "matches the expected upload key"}, {Cmd: "appctl keystore verify cabinet-doors -o json", Note: "machine-readable fingerprints"}, {Cmd: "appctl keystore verify weekend-playbook", Note: "fails KEYSTORE_WRONG_KEY and shows both SHA1 values", Fail: true}},
		See:      []string{"keystore find", "guide keystores"}})
	regHelp("keystore resolve", helpSpec{
		When:     "Building needs the store/key password: this finds which environment variable (or credential file entry) opens the keystore, and tells you only its NAME.",
		Examples: []helpEx{{Cmd: "appctl keystore resolve cabinet-doors", Note: "reports env:CABINETDOORS_RELEASE_STORE_PASSWORD style names"}, {Cmd: "appctl keystore resolve cabinet-doors -o json", Note: "same, machine readable; contains no secret"}, {Cmd: "appctl keystore resolve weekend-playbook", Note: "fails KEYSTORE_PASSWORD_NOT_FOUND: export the variable named in the profile", Fail: true}},
		See:      []string{"keystore verify", "build android"}})
	regHelp("keystore fetch", helpSpec{
		When:        "keystore find located the right file on another host: copy it here and record it in the profile.",
		SideEffects: []string{"Copies the keystore (0600) into ~/android-keystore-keys and updates the profile."}, Undo: "Delete the copy and run project set --keystore <old path> --yes.",
		Examples: []helpEx{{Cmd: "appctl keystore fetch weekend-playbook --host mac-studio", Note: "dry run"}, {Cmd: "appctl keystore fetch weekend-playbook --host mac-studio --yes", Note: "copy and update the profile"}, {Cmd: "appctl keystore fetch weekend-playbook --host nowhere --yes", Note: "fails HOST_UNREACHABLE", Fail: true}},
		See:      []string{"keystore find", "guide keystores"}})

	// ── build ──
	regSpec("build android", capSpec{Journal: true, AppArg: true, Modes: []string{"dry-run", "applied"}, Result: buildResult{},
		Errors: []string{apperr.CodeBuildFailed, apperr.CodeBuildArtifactMismatch, apperr.CodeKeystoreWrongKey, apperr.CodeKeystorePasswordNone, apperr.CodeProjectProfileMissing, apperr.CodeGitDirtyTree},
		Note:   "Local build only (no store call). Secrets reach Gradle through environment or a 0600 temp file that is deleted afterwards."})
	regSpec("build ios", capSpec{Journal: true, AppArg: true, Modes: []string{"dry-run", "applied"}, Result: buildResult{},
		Errors: []string{apperr.CodeBuildFailed, apperr.CodeBuildArtifactMismatch, apperr.CodeProjectProfileMissing}})
	regSpec("build log", capSpec{Modes: mRead, Result: buildLogResult{}, Errors: []string{apperr.CodeReleaseRunNotFound}})
	regHelp("build android", helpSpec{
		When:        "Producing the signed AAB for a release, reproducibly: optional unit tests, bundleRelease, then verification of versionCode, versionName and the signer SHA1, and a copy at a stable path.",
		Prereqs:     []string{"project check passes (appctl project check <app>)", "The keystore password variable is exported (appctl keystore resolve <app>)", "Android SDK (ANDROID_HOME or local.properties)"},
		SideEffects: []string{"Runs Gradle in the repo (or a clean clone), writes $APPCTL_HOME/builds/<id>/ logs and state, copies the AAB to $APPCTL_HOME/artifacts/<app>/<version>-<code>/."},
		Undo:        "Delete the artifact and build directories; nothing else changes. A temporary keystore.properties is restored/deleted even on failure.",
		Examples:    []helpEx{{Cmd: "appctl build android cabinet-doors --clean-clone --test", Note: "committed HEAD only, unit tests first"}, {Cmd: "appctl build android weekend-playbook --expect-version 1.1.0 --expect-code 3", Note: "fails BUILD_ARTIFACT_MISMATCH if the AAB differs", Fail: true}, {Cmd: "appctl build android cabinet-doors --resume <run-id>", Note: "continue a build that died after the tests"}},
		See:         []string{"build log", "release run", "guide release-android"}})
	regHelp("build ios", helpSpec{
		When:        "Creating the unsigned archive that sign ios exports with the real identity.",
		Prereqs:     []string{"Xcode on this Mac", "project check passes"},
		SideEffects: []string{"xcodebuild archive with CODE_SIGNING_ALLOWED=NO into $APPCTL_HOME/builds/<id>/."}, Undo: "Delete the build directory.",
		Examples: []helpEx{{Cmd: "appctl build ios cabinet-doors --clean-clone", Note: "archive from committed HEAD"}, {Cmd: "appctl build ios cabinet-doors --expect-version 5.0.2 --expect-build 24", Note: "verifies bundle id/version/build inside the archive"}, {Cmd: "appctl build ios weekend-playbook --expect-build 99", Note: "fails BUILD_ARTIFACT_MISMATCH", Fail: true}},
		See:      []string{"sign ios", "guide release-ios"}})
	regHelp("build log", helpSpec{
		When:     "Reading why a build failed without opening the log file by hand.",
		Examples: []helpEx{{Cmd: "appctl build log bld-20261213T101500Z-ab12 --tail 80"}, {Cmd: "appctl build log bld-20261213T101500Z-ab12 -o json"}, {Cmd: "appctl build log nosuch", Note: "fails RELEASE_RUN_NOT_FOUND-style not found", Fail: true}},
		See:      []string{"build android"}})

	// ── sign ──
	regSpec("sign ios", capSpec{NeedsYes: true, Journal: true, AppArg: true, Net: true, Modes: mDry, Result: signResult{},
		Errors: []string{apperr.CodeSignPreconditionFailed, apperr.CodeSignHostUnreachable, apperr.CodeSignExportFailed, apperr.CodeHumanActionRequired, apperr.CodeBuildArtifactMismatch, apperr.CodeIOSKeychainLocked},
		Note:   "Never creates certificates or profiles. Without --yes: read-only preflight and plan. A locked keychain exits 5 HUMAN_ACTION_REQUIRED with result.blocked."})
	regHelp("sign ios", helpSpec{
		When:        "Turning an unsigned archive into a validated App Store IPA when the Distribution identity lives on another Mac.",
		Prereqs:     []string{"An unsigned .xcarchive (appctl build ios)", "ssh alias of the signing host, with the ASC API key file at ~/private_keys/AuthKey_<id>.p8 there", "An active Distribution certificate and ACTIVE App Store profile (checked, never created)"},
		SideEffects: []string{"Temporary files in /tmp/appctl-<run> on the host (removed on success); IPA under $APPCTL_HOME/sign/<run>."}, Undo: "Nothing is delivered to Apple (validate only). Remove the remote directory by hand if a run was abandoned.",
		Examples: []helpEx{{Cmd: "appctl sign ios cabinet-doors --archive <archive.xcarchive>", Note: "preflight and plan only"}, {Cmd: "appctl sign ios cabinet-doors --archive <archive.xcarchive> --yes", Note: "full pipeline"}, {Cmd: "appctl sign ios --resume <run-id> --yes", Note: "after the human ran: ssh -t mac-studio 'security unlock-keychain ~/Library/Keychains/login.keychain-db' (the earlier run stopped with HUMAN_ACTION_REQUIRED)", Fail: true}},
		See:      []string{"build ios", "guide signing-ios", "guide human-steps", "signing certs list"}})

	// ── release orchestrator ──
	runErrs := []string{apperr.CodeHumanActionRequired, apperr.CodeProjectCheckFailed, apperr.CodeVersionCollision, apperr.CodeBuildFailed, apperr.CodeKeystoreWrongKey, apperr.CodePlayWrongSigningKey,
		apperr.CodeSignPreconditionFailed, apperr.CodeASCAgeRatingIncomplete, apperr.CodeASCTimeout, apperr.CodeReleaseVerifyMismatch, apperr.CodeGitPushRefused}
	regSpec("release run", capSpec{Mutating: true, NeedsYes: true, Journal: true, AppArg: true, Net: true, Partial: false, Modes: mDry, Result: releaseRunResult{}, Errors: runErrs,
		Note: "Dry run by default: prints the plan and which steps are already satisfied. State: $APPCTL_HOME/runs/<run-id>.json."})
	regSpec("release resume", capSpec{Mutating: true, NeedsYes: true, Journal: true, Net: true, Modes: mDry, Result: releaseRunResult{}, Errors: append([]string{apperr.CodeReleaseRunNotFound}, runErrs...)})
	regSpec("release runs", capSpec{Modes: mRead, Result: []runSummary{}})
	regSpec("release abort", capSpec{Mutating: true, NeedsYes: true, Journal: true, Net: true, Modes: mDry, Result: abortResult{}, Errors: []string{apperr.CodeReleaseRunNotFound}})
	regSpec("release verify", capSpec{AppArg: true, Net: true, Modes: mRead, Result: releaseVerifyResult{}, Errors: []string{apperr.CodeReleaseVerifyMismatch, apperr.CodeProjectProfileMissing}})
	regHelp("release run", helpSpec{
		When:        "Releasing a version end to end. Start with the dry run: it shows every step, what is already done and what would run.",
		Prereqs:     []string{"appctl onboard <app> has no failures", "appctl version show <app> shows no unexpected collision", "Release notes file (Play <=500 chars, App Store <=4000)", "For iOS: ssh to the signing host and an unlocked login keychain there"},
		SideEffects: []string{"Edits the repo version files; optional git commit/push; Play upload/promotion; App Store delivery and review submission; journal entry per step."},
		Undo:        "Per store: rollout halt (Play), versions delete / cancel the review submission (App Store). appctl release abort deletes leftover Play edits. See guide limitations for what cannot be undone.",
		Examples: []helpEx{{Cmd: "appctl release run weekend-playbook --version 1.1.1 --notes-file notes.txt", Note: "dry-run plan for both stores"},
			{Cmd: "appctl release run cabinet-doors --version 5.0.2 --stores google --notes-file notes.txt --from-clean-clone --commit --yes --promote-to production --rollout-percent 10", Note: "Android only, staged rollout"},
			{Cmd: "appctl release run cabinet-doors --version 5.0.2 --notes-file notes.txt --yes", Note: "stops with HUMAN_ACTION_REQUIRED when the signing keychain is locked: do result.blocked.human_actions, then appctl release resume <run-id> --yes", Fail: true},
			{Cmd: "appctl release run cabinet-doors --version 5.0.1 --notes-file notes.txt", Note: "plan shows version/upload steps already satisfied (idempotent) or VERSION_COLLISION", Fail: true}},
		Errors: map[string]string{apperr.CodeHumanActionRequired: "Do exactly the commands in error.next_actions (a human types passwords and chooses age-rating values), then appctl release resume <run-id> --yes."},
		See:    []string{"release resume", "release verify", "guide release-both", "guide human-steps", "guide resume"}})
	regHelp("release resume", helpSpec{
		When:     "Any run that stopped (failure, human step, timeout). Finished steps are skipped; every other step re-checks the real store state first, so it never double-uploads or double-submits.",
		Examples: []helpEx{{Cmd: "appctl release runs", Note: "find the run id"}, {Cmd: "appctl release resume <run-id>", Note: "dry run: what remains"}, {Cmd: "appctl release resume <run-id> --yes", Note: "continue"}, {Cmd: "appctl release resume nosuch --yes", Note: "fails RELEASE_RUN_NOT_FOUND", Fail: true}},
		See:      []string{"release runs", "guide resume"}})
	regHelp("release runs", helpSpec{
		When:     "Finding persisted runs and what each is waiting for.",
		Examples: []helpEx{{Cmd: "appctl release runs"}, {Cmd: "appctl release runs -o json", Note: "result[].next is the command that continues a blocked run"}, {Cmd: "appctl release resume $(appctl release runs -o json | jq -r '.result[0].run_id') --yes"}},
		See:      []string{"release resume"}})
	regHelp("release abort", helpSpec{
		When:        "A run will not be continued; clean up Play edits it left open.",
		SideEffects: []string{"Deletes recorded open Play edits; marks the run aborted."}, Undo: "None needed; start a new run.",
		Examples: []helpEx{{Cmd: "appctl release abort <run-id>", Note: "dry run"}, {Cmd: "appctl release abort <run-id> --yes"}, {Cmd: "appctl release abort nosuch --yes", Note: "fails RELEASE_RUN_NOT_FOUND", Fail: true}},
		See:      []string{"release runs"}})
	regHelp("release verify", helpSpec{
		When:     "After a release (or any time): compare expected version/versionCode with what each store actually shows and flag any mismatch.",
		Examples: []helpEx{{Cmd: "appctl release verify cabinet-doors"}, {Cmd: "appctl release verify weekend-playbook --stores google --track production -o json"}, {Cmd: "appctl release verify cabinet-doors --version 9.9.9", Note: "fails RELEASE_VERIFY_MISMATCH with rows[] expected vs actual", Fail: true}},
		See:      []string{"release status", "guide release-both"}})

	// ── onboard / self ──
	regSpec("onboard", capSpec{AppArg: true, Net: true, Modes: mRead, Result: onboardResult{}, Errors: []string{apperr.CodeProjectCheckFailed, apperr.CodeUnknownApp},
		Note: "Always ends with human_steps: the console-only tasks no API can do."})
	regHelp("onboard", helpSpec{
		When:     "Adding a new app or checking a first release is possible.",
		Examples: []helpEx{{Cmd: "appctl onboard weekend-playbook"}, {Cmd: "appctl onboard cabinet-doors --offline -o json"}, {Cmd: "appctl onboard brand-new-app", Note: "fails the registry item; human_steps lists what to do in the consoles", Fail: true}},
		See:      []string{"guide new-app-onboarding", "project init", "diagnose"}})
	selfErrs := []string{apperr.CodeSelfInstallFailed, apperr.CodeHostUnreachable}
	for _, p := range []string{"self install", "self rollback", "self rollout"} {
		regSpec(p, capSpec{Mutating: false, NeedsYes: true, Journal: true, Modes: mDry, Result: selfResult{}, Errors: selfErrs, Note: "Touches only $HOME/.local/bin/appctl and $HOME/.local/share/appctl on the target hosts."})
	}
	regSpec("self status", capSpec{Modes: mRead, Result: selfResult{}, Errors: selfErrs, Net: false, Note: "Read-only: runs appctl --version and PATH probes on the hosts."})
	for _, p := range []string{"self creds push", "self creds remove"} {
		regSpec(p, capSpec{Mutating: false, NeedsYes: true, Journal: true, Modes: mDry, Result: credsResult{}, Errors: []string{apperr.CodeCredsPushFailed, apperr.CodeHostUnreachable}, Note: "Touches only ~/.config/appctl, the three shell startup files and (Windows) HKCU\\Environment on the target hosts; never prints key text or values; keystores are never copied."})
	}
	regSpec("self creds status", capSpec{Modes: mRead, Result: credsResult{}, Errors: []string{apperr.CodeCredsPushFailed}, Note: "Read-only; prints variable names, modes and booleans only."})
	regHelp("self creds status", helpSpec{When: "Before pushing credentials, or when an agent on another host cannot authenticate.", Prereqs: []string{"ssh aliases that work non-interactively"},
		Examples: []helpEx{{Cmd: "appctl self creds status --hosts all"}, {Cmd: "appctl self creds status --host mac-studio --only apple -o json"}, {Cmd: "appctl self creds status --hosts deadhost", Note: "reported unreachable per host", Fail: true}}, See: []string{"help credentials", "self creds push", "diagnose"}})
	regHelp("self creds push", helpSpec{When: "An agent on another fleet host must run real store commands.", Prereqs: []string{"ASC_KEY_FILE/ASC_KEY_ID/ASC_ISSUER_ID and/or PLAY_KEY_FILE resolve on this host", "ssh aliases that work non-interactively"},
		SideEffects: []string{"Copies private keys to each host's ~/.config/appctl/keys and edits ~/.zshenv, ~/.profile, ~/.bash_profile (with backups)."}, Undo: "appctl self creds remove --hosts <host> --yes; rotate the keys at the provider to revoke",
		Examples: []helpEx{{Cmd: "appctl self creds push --hosts mac-studio"}, {Cmd: "appctl self creds push --hosts mac-studio,dualrig --only apple --yes"}, {Cmd: "appctl self creds push --hosts deadhost --yes", Note: "refused: the host is unreachable and nothing is changed", Fail: true}}, See: []string{"help credentials", "self creds status", "self creds remove"}})
	regHelp("self creds remove", helpSpec{When: "A host no longer needs to publish, or before rotating keys.", SideEffects: []string{"Deletes the key files and env sections push created; removes the marker lines from the shell startup files."}, Undo: "appctl self creds push --hosts <host> --yes",
		Examples: []helpEx{{Cmd: "appctl self creds remove --hosts mac-studio"}, {Cmd: "appctl self creds remove --hosts mac-studio --only google --yes"}, {Cmd: "appctl self creds remove --hosts deadhost --yes", Note: "refused: unreachable", Fail: true}}, See: []string{"help credentials", "self creds push"}})
	regHelp("self status", helpSpec{When: "After a rollout, or whenever an agent must know which hosts run which build.", Prereqs: []string{"ssh aliases that work non-interactively (BatchMode)"},
		Examples: []helpEx{{Cmd: "appctl self status --hosts all"}, {Cmd: "appctl self status --hosts mac-studio -o json"}, {Cmd: "appctl self status --hosts deadhost", Note: "reported unreachable per host", Fail: true}}, See: []string{"self rollout", "guide fleet-rollout"}})
	regHelp("self install", helpSpec{When: "A new appctl build must reach the fleet.", SideEffects: []string{"Installs a release directory and switches the symlink on each host."}, Undo: "appctl self rollback --host <host> --yes",
		Examples: []helpEx{{Cmd: "appctl self install --hosts mac-studio"}, {Cmd: "appctl self install --hosts mac-studio --yes"}, {Cmd: "appctl self install --hosts nowhere --yes", Note: "fails HOST_UNREACHABLE", Fail: true}}, See: []string{"self rollout", "self rollback", "guide fleet-rollout"}})
	regHelp("self rollback", helpSpec{When: "The new build misbehaves on a host.", SideEffects: []string{"Repoints the symlink."}, Undo: "Run it again to flip back.",
		Examples: []helpEx{{Cmd: "appctl self rollback --host mac-studio"}, {Cmd: "appctl self rollback --host mac-studio --yes"}, {Cmd: "appctl self rollback --host fresh-host --yes", Note: "fails SELF_INSTALL_FAILED: nothing to roll back to", Fail: true}}, See: []string{"self install", "guide fleet-rollout"}})
	regHelp("self rollout", helpSpec{When: "Updating several hosts in order.", SideEffects: []string{"As self install, per host."}, Undo: "appctl self rollback --hosts ... --yes",
		Examples: []helpEx{{Cmd: "appctl self rollout --hosts all --dry-run"}, {Cmd: "appctl self rollout --hosts macbook-pro,mac-studio --yes"}, {Cmd: "appctl self rollout --hosts blackprime --yes", Note: "Windows: appctl.exe goes to %USERPROFILE%\\.local\\bin; a missing Go toolchain or source checkout is named as the failing prerequisite", Fail: true}}, See: []string{"guide fleet-rollout"}})
}

func init() {
	regSpec("jobs list", capSpec{Modes: mRead, Result: jobsListResult{}})
	regSpec("jobs status", capSpec{Modes: mRead, Result: jobRec{}, Errors: []string{apperr.CodeReleaseRunNotFound}})
	regSpec("jobs logs", capSpec{Modes: mRead, Result: map[string]any{}, Errors: []string{apperr.CodeReleaseRunNotFound}})
	regSpec("jobs wait", capSpec{Modes: mRead, Result: map[string]any{}, Errors: []string{apperr.CodeReleaseRunNotFound, apperr.CodeASCTimeout}})
	regSpec("jobs cancel", capSpec{NeedsYes: true, Journal: true, Modes: mDry, Result: map[string]any{}, Errors: []string{apperr.CodeReleaseRunNotFound}, Note: "Signals only the job's own pid and process groups; never matches by name."})
	regSpec("remote run", capSpec{Mutating: true, NeedsYes: true, Journal: true, Modes: mDry, Result: remoteRunResult{}, Errors: []string{apperr.CodeHostUnreachable}})
	regHelp("jobs list", helpSpec{When: "Find the long-running builds, signings and release runs, finished or not.", See: []string{"jobs status", "jobs wait", "guide resume"}})
	regHelp("jobs status", helpSpec{When: "Is the job still running, and where is its log?", See: []string{"jobs logs"}})
	regHelp("jobs logs", helpSpec{When: "Read progress of a running job or why it failed, without tailing raw files.", See: []string{"jobs status"}})
	regHelp("jobs wait", helpSpec{When: "After --detach: block until the job finishes and get exactly the envelope a foreground run would have printed.", See: []string{"release run", "build android"}})
	regHelp("jobs cancel", helpSpec{When: "Stop a runaway build without pkill (which can kill your ssh session).", SideEffects: []string{"SIGTERM to the job's own processes only."}, Undo: "Resume the work with the command's --resume / appctl release resume.", See: []string{"release resume"}})
	regHelp("remote run", helpSpec{When: "An ad-hoc remote step that would otherwise need inline ssh quoting.", SideEffects: []string{"Runs the script on the host with your ssh identity."}, Undo: "Whatever the script did; review it with --script-file first.", See: []string{"guide fleet-rollout", "sign ios"}})
}
