package cmd

// playbookStep is one ordered step of a scenario playbook. Command is exact
// (placeholders in <angle brackets>); Human marks a step only a person can do.
type playbookStep struct {
	N         int    `json:"n"`
	Command   string `json:"command,omitempty"`
	Human     bool   `json:"human_required,omitempty"`
	Purpose   string `json:"purpose"`
	Expect    string `json:"expect,omitempty"`
	OnFailure string `json:"on_failure,omitempty"`
}

type playbook struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	When    string         `json:"when"`
	Related []string       `json:"related_error_codes,omitempty"`
	Steps   []playbookStep `json:"steps"`
}

func steps(s ...playbookStep) []playbookStep {
	for i := range s {
		s[i].N = i + 1
	}
	return s
}

// playbooks are scenario recipes as data. Commands are validated by a test
// against the real command tree so they cannot rot.
var playbooks = []playbook{
	{
		ID: "release-android", Title: "Release an Android app bundle to Google Play", When: "You have a signed .aab and want it on a track, then in production.",
		Related: []string{"PLAY_WRONG_SIGNING_KEY", "PLAY_VERSIONCODE_ALREADY_USED", "PLAY_ROLLOUT_IN_PROGRESS", "PLAY_PACKAGE_NOT_FOUND_OR_NO_ACCESS"},
		Steps: steps(
			playbookStep{Command: "appctl diag --app <app> -o json", Purpose: "prove Play credentials and per-app access before doing anything", Expect: "verdict pass; checks play_auth and play_api pass", OnFailure: "appctl errors <error.code>"},
			playbookStep{Command: "appctl tracks <app> -o json", Purpose: "see current releases; the new versionCode must exceed every versionCode listed", OnFailure: "PLAY_PACKAGE_NOT_FOUND_OR_NO_ACCESS: service account needs per-app permission"},
			playbookStep{Command: "appctl upload --store google --app <app> --file <path.aab> --track internal --notes-file <notes.txt> --dry-run -o json", Purpose: "local checks only (no network): package, versionName/Code, notes length", Expect: "mode dry-run", OnFailure: "PLAY_PACKAGE_MISMATCH or NOTES_TOO_LONG"},
			playbookStep{Command: "appctl upload --store google --app <app> --file <path.aab> --track internal --notes-file <notes.txt> -o json", Purpose: "uploads to Play, validates the edit, then discards it (nothing live)", Expect: "mode validate; result.details.validated true", OnFailure: "PLAY_WRONG_SIGNING_KEY -> playbook wrong-signing-key; PLAY_VERSIONCODE_ALREADY_USED -> bump versionCode"},
			playbookStep{Command: "appctl upload --store google --app <app> --file <path.aab> --track internal --notes-file <notes.txt> --yes -o json", Purpose: "commit the release to the internal track", Expect: "mode applied; result.details.committed true; note editId", OnFailure: "appctl journal --app <app> --outcome failed --limit 3"},
			playbookStep{Command: "appctl promote --app <app> --from internal --to production -o json", Purpose: "dry run of promoting the same release to production (production releases default to draft)", Expect: "mode validate"},
			playbookStep{Command: "appctl promote --app <app> --from internal --to production --yes -o json", Purpose: "commit the promotion", Expect: "mode applied", OnFailure: "PLAY_ROLLOUT_IN_PROGRESS -> appctl rollout complete --app <app> --track production --yes"},
			playbookStep{Command: "appctl rollout set --app <app> --track production --percentage 10 --yes -o json", Purpose: "start a 10% staged rollout (a draft production release must be finished in Play Console first)", OnFailure: "PLAY_NO_ROLLOUT_TO_CHANGE"},
			playbookStep{Command: "appctl release status <app> -o json", Purpose: "verify what is live and the rollout fraction"},
			playbookStep{Command: "appctl journal --app <app> --limit 5 -o json", Purpose: "confirm the history recorded these steps"},
		),
	},
	{
		ID: "release-ios", Title: "Release an iOS build: upload, wait for processing, submit for review", When: "You have an exported .ipa and want it reviewed by Apple.",
		Related: []string{"ASC_BUILD_NUMBER_NOT_HIGHER", "ASC_BUILD_INVALID", "ASC_MISSING_METADATA_SCREENSHOTS", "ASC_EXPORT_COMPLIANCE_MISSING", "ASC_AGREEMENT_REQUIRED", "ALTOOL_AUTH_FAILED"},
		Steps: steps(
			playbookStep{Command: "appctl diag -o json", Purpose: "prove ASC credentials with a real API call", Expect: "check asc_api passes", OnFailure: "ASC_AUTH_401 / ASC_AGREEMENT_REQUIRED"},
			playbookStep{Command: "appctl builds <app> -o json", Purpose: "see existing build numbers; the new CFBundleVersion must be higher", OnFailure: "ASC_BUILD_NUMBER_NOT_HIGHER"},
			playbookStep{Command: "appctl upload --store apple --file <path.ipa> --validate-only -o json", Purpose: "Apple validates the IPA, nothing is delivered", Expect: "mode validate", OnFailure: "ALTOOL_AUTH_FAILED or ARTIFACT_INVALID"},
			playbookStep{Command: "appctl upload --store apple --file <path.ipa> --yes -o json", Purpose: "deliver the IPA to App Store Connect", Expect: "mode applied"},
			playbookStep{Command: "appctl builds wait <app> --version <version> --build <build> --timeout 60m -o json", Purpose: "wait until processing reaches VALID", Expect: "result.build.processingState VALID", OnFailure: "ASC_BUILD_INVALID (Apple emailed the reasons) or ASC_TIMEOUT (re-run with a longer --timeout)"},
			playbookStep{Command: "appctl submit <app> --version <version> --build <build> --whats-new-file <notes.txt> -o json", Purpose: "dry run: read-only checks and the list of steps", Expect: "mode dry-run; result.details.steps", OnFailure: "VERSION_NOT_EDITABLE / ASC_REVIEW_ALREADY_IN_PROGRESS / ASC_BUILD_NOT_VALID"},
			playbookStep{Command: "appctl submit <app> --version <version> --build <build> --whats-new-file <notes.txt> --yes -o json", Purpose: "attach the build, set notes and compliance, submit for review", Expect: "mode applied; journal records the review submission id", OnFailure: "ASC_MISSING_METADATA_SCREENSHOTS / ASC_MISSING_METADATA: a human completes the metadata in App Store Connect, then re-run"},
			playbookStep{Command: "appctl release status <app> -o json", Purpose: "confirm the version is WAITING_FOR_REVIEW"},
		),
	},
	{
		ID: "check-live", Title: "Check what is live and what is in flight", When: "You need to know which version users get on each store, and what is pending.",
		Steps: steps(
			playbookStep{Command: "appctl published <app> -o json", Purpose: "live version and date per store"},
			playbookStep{Command: "appctl release status <app> -o json", Purpose: "live + pending versions, build numbers, review state, Play rollout fraction"},
			playbookStep{Command: "appctl tracks <app> -o json", Purpose: "every Play track with status and versionCodes"},
			playbookStep{Command: "appctl versions <app> -o json", Purpose: "every App Store version with state"},
			playbookStep{Command: "appctl journal --app <app> --limit 10 -o json", Purpose: "what appctl itself published or attempted recently"},
		),
	},
	{
		ID: "troubleshoot-upload", Title: "Troubleshoot a failed upload", When: "An upload/promote/submit returned verdict fail.",
		Steps: steps(
			playbookStep{Purpose: "Read error.code, error.hint and error.next_actions from the envelope; exit code tells the category (4 auth, 5 precondition, 6 retry)."},
			playbookStep{Command: "appctl errors <error.code> -o json", Purpose: "cause, how to confirm, ordered fix steps, example upstream text"},
			playbookStep{Command: "appctl errors --match \"<paste error.message>\" -o json", Purpose: "if the code is UNKNOWN_ERROR or looks wrong, match the raw text"},
			playbookStep{Command: "appctl journal --app <app> --outcome failed --limit 5 -o json", Purpose: "has this failed before? what changed since the last ok run?"},
			playbookStep{Command: "appctl diag --app <app> -o json", Purpose: "rule out credentials and connectivity (real read-only calls)"},
			playbookStep{Command: "appctl release status <app> -o json", Purpose: "confirm nothing was half-applied (a failed Play edit is deleted; a failed submit lists done steps in result.details.steps)"},
			playbookStep{Purpose: "If error.retryable is true (exit 6): retry the same command with exponential backoff (30s, 60s, 120s). Otherwise fix the cause first; retrying will fail the same way."},
		),
	},
	{
		ID: "rejected-app", Title: "An app was rejected in review", When: "release status shows REJECTED (or Apple emailed a rejection).",
		Related: []string{"ASC_REVIEW_ALREADY_IN_PROGRESS", "ASC_BUILD_NUMBER_NOT_HIGHER"},
		Steps: steps(
			playbookStep{Command: "appctl release status <app> -o json", Purpose: "confirm the state (REJECTED / METADATA_REJECTED / INVALID_BINARY) and which version"},
			playbookStep{Human: true, Purpose: "Read the rejection reasons in App Store Connect > the app > App Review (Resolution Center); the API does not expose the message. Apple also emails the Account Holder."},
			playbookStep{Human: true, Purpose: "Metadata-only rejection: fix metadata/screenshots in App Store Connect and resubmit the SAME build in the web UI. Binary rejection: fix the code, bump the build number."},
			playbookStep{Command: "appctl upload --store apple --file <path.ipa> --validate-only -o json", Purpose: "binary fix: pre-validate the new build"},
			playbookStep{Command: "appctl upload --store apple --file <path.ipa> --yes -o json", Purpose: "binary fix: deliver the new build"},
			playbookStep{Command: "appctl builds wait <app> --version <version> --build <new-build> -o json", Purpose: "wait for processing"},
			playbookStep{Command: "appctl submit <app> --version <version> --build <new-build> --whats-new-file <notes.txt> --yes -o json", Purpose: "resubmit", OnFailure: "ASC_REVIEW_ALREADY_IN_PROGRESS: cancel the rejected submission in App Store Connect first"},
		),
	},
	{
		ID: "wrong-signing-key", Title: "Play rejects the bundle: signed with the wrong key", When: "error.code is PLAY_WRONG_SIGNING_KEY (Found: SHA1 X, expected: SHA1 Y).",
		Related: []string{"PLAY_WRONG_SIGNING_KEY"},
		Steps: steps(
			playbookStep{Purpose: "Take error.upstream.fields.expected_sha1 (Play wants this upload key) and found_sha1 (what you signed with)."},
			playbookStep{Command: "keytool -list -v -keystore <keystore-path> | grep SHA1", Purpose: "for EACH candidate upload keystore in the project, print its SHA1 (alias/passwords come from the human's secret store; never put them in chat or files)", Expect: "exactly one keystore prints a SHA1 equal to expected_sha1", OnFailure: "no keystore matches: the upload key is lost; a human requests an upload-key reset in Play Console > Setup > App signing"},
			playbookStep{Purpose: "Do not trust the credentials manifest: it can point at the wrong keystore. Trust only the SHA1 comparison."},
			playbookStep{Purpose: "Rebuild the bundle signed with the matching keystore (Gradle signingConfig storeFile/keyAlias/passwords supplied via the environment)."},
			playbookStep{Command: "jarsigner -verify -verbose -certs <path.aab>", Purpose: "check the new bundle is signed with the certificate whose SHA1 equals expected_sha1"},
			playbookStep{Command: "appctl upload --store google --app <app> --file <path.aab> --track internal -o json", Purpose: "validate against Play (edit is discarded)", Expect: "mode validate"},
			playbookStep{Command: "appctl upload --store google --app <app> --file <path.aab> --track internal --yes -o json", Purpose: "commit once validation passes"},
		),
	},
	{
		ID: "locked-keychain", Title: "iOS archive/export fails: codesign cannot use the key (locked keychain)", When: "build log shows errSecInternalComponent / User interaction is not allowed, typically over SSH.",
		Related: []string{"IOS_SIGNING_KEYCHAIN_LOCKED", "IOS_NO_DISTRIBUTION_IDENTITY", "IOS_PROFILE_NOT_INSTALLED_OR_MISMATCH"},
		Steps: steps(
			playbookStep{Command: "security find-identity -v -p codesigning", Purpose: "confirm a valid Apple Distribution identity exists", OnFailure: "IOS_NO_DISTRIBUTION_IDENTITY: import the .p12 (human)"},
			playbookStep{Command: "security show-keychain-info ~/Library/Keychains/login.keychain-db", Purpose: "see lock settings of the login keychain"},
			playbookStep{Human: true, Command: "security unlock-keychain ~/Library/Keychains/login.keychain-db", Purpose: "a HUMAN unlocks the keychain in the session that runs the build; the agent must never receive or store the password"},
			playbookStep{Human: true, Command: "security set-key-partition-list -S apple-tool:,apple: -s -k <keychain-password> ~/Library/Keychains/login.keychain-db", Purpose: "once, human: lets codesign use the key without a GUI prompt"},
			playbookStep{Purpose: "Re-run the archive/export (xcodebuild archive / -exportArchive). Do not pass PROVISIONING_PROFILE_SPECIFIER globally (IOS_SPM_TARGET_DOES_NOT_SUPPORT_PROFILES); map profiles in ExportOptions.plist."},
			playbookStep{Command: "appctl upload --store apple --file <path.ipa> --validate-only -o json", Purpose: "validate the freshly exported IPA with Apple"},
		),
	},
	{
		ID: "rollback-halt-rollout", Title: "Halt or roll back a bad release", When: "A just-released version misbehaves.",
		Related: []string{"PLAY_NO_ROLLOUT_TO_CHANGE", "PLAY_ROLLOUT_IN_PROGRESS"},
		Steps: steps(
			playbookStep{Command: "appctl release status <app> -o json", Purpose: "see the live release, its status and rollout fraction"},
			playbookStep{Command: "appctl rollout halt --app <app> --track production -o json", Purpose: "dry run: halt the staged rollout (users who already have it keep it)", Expect: "mode validate", OnFailure: "PLAY_NO_ROLLOUT_TO_CHANGE: already 100% (completed) - halting is impossible; ship a fix instead"},
			playbookStep{Command: "appctl rollout halt --app <app> --track production --yes -o json", Purpose: "halt the rollout", Expect: "mode applied; toStatus halted"},
			playbookStep{Purpose: "Play has no rollback: to revert, rebuild the last good code with a NEW, higher versionCode and release it (appctl upload --track production, then rollout)."},
			playbookStep{Command: "appctl rollout complete --app <app> --track production --yes -o json", Purpose: "only if you decide the halted release is fine after all: resume to 100%"},
			playbookStep{Human: true, Purpose: "iOS: App Store Connect cannot be rolled back by API. Pause a phased release or remove from sale in the web UI, then submit a fixed build (playbook release-ios)."},
		),
	},
}
