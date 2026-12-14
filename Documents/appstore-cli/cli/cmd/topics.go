package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
)

// helpTopic is one guide page (`appctl help <id>` / `appctl guide <id>`).
// Lines that start with two spaces and "appctl " are commands and are
// validated by a test against the real command tree.
type helpTopic struct {
	ID    string
	Title string
	Body  func() string
}

func static(s string) func() string { return func() string { return strings.TrimLeft(s, "\n") } }

var topicOrder = []string{"release-android", "release-ios", "release-both", "signing-ios", "signing-android", "keystores", "versioning", "age-rating",
	"reviews", "history", "diagnose", "errors", "journal", "resume", "human-steps", "new-app-onboarding", "fleet-rollout", "credentials", "troubleshooting-index", "limitations", "coverage", "frictions"}

var helpTopics = map[string]helpTopic{
	"release-android": {"release-android", "Release an Android app, step by step", static(`
GOAL  A signed AAB for the right versionCode on Google Play, verified live.

ONE COMMAND (dry run first; it prints the plan and which steps are already done):
  appctl release run <app> --version 1.2.3 --stores google --notes-file notes.txt --from-clean-clone --commit
  appctl release run <app> --version 1.2.3 --stores google --notes-file notes.txt --from-clean-clone --commit --push --promote-to production --rollout-percent 10 --yes

THE SAME BY HAND (each command is also what release run calls):
  1. appctl project check <app>                       profile, keystore fingerprint, SDK, git state
  2. appctl version show <app>                        repo vs Play, next free versionCode, collisions
  3. appctl version bump <app> --to 1.2.3 --notes-file notes.txt --commit --yes
  4. appctl keystore resolve <app>                    which env var opens the keystore (name only)
  5. appctl build android <app> --clean-clone --test  tests, bundleRelease, AAB verified (versionCode/name/signer)
  6. appctl upload --store google --app <app> --file <aab> --track internal --notes-file <notes.txt> --yes
  7. appctl promote --app <app> --from internal --to production --yes
  8. appctl rollout set --app <app> --track production --percentage 10 --yes
  9. appctl release verify <app>                      expected vs live

LIMITS  Play changelog 500 characters, versionCode strictly higher than any uploaded bundle (even from other tracks).
IF PLAY ANSWERS 403 / WRONG KEY  The AAB was signed with a key other than the registered upload key. Run
  appctl keystore verify <app>
  appctl keystore find <app> --hosts mac-studio
then rebuild with the right keystore. See guide keystores.
`)},
	"release-ios": {"release-ios", "Release an iOS app, step by step", static(`
GOAL  A build uploaded to App Store Connect, processed, attached to a version and submitted for review.

ONE COMMAND:
  appctl release run <app> --version 1.2.3 --stores apple --notes-file notes.txt
  appctl release run <app> --version 1.2.3 --stores apple --notes-file notes.txt --yes

THE SAME BY HAND:
  1. appctl project check <app> --probe-hosts
  2. appctl version bump <app> --to 1.2.3 --notes-file notes.txt --commit --yes     (xcconfig/pbxproj version and build)
  3. appctl build ios <app> --clean-clone                                           unsigned archive, verified
  4. appctl sign ios <app> --archive <archive> --yes                                export on the signing host, validate
  5. appctl upload --store apple --file <ipa> --yes
  6. appctl builds wait <app> --version 1.2.3 --build <n>                           until VALID
  7. appctl age-rating get <app>                                                    unset answers block submission
  8. appctl submit <app> --version 1.2.3 --build <n> --whats-new-file notes.txt --yes
  9. appctl release verify <app>

APPLE EDGE CASES HANDLED  An existing draft version is reused and renamed; What's New copied from the previous version is PATCHed, not
re-created; export compliance is declared; phased release optional (--phased-release); a version already waiting for review is not
submitted twice; a build still processing after --wait-timeout stops with ASC_TIMEOUT and resumes later.
HUMAN STEPS  A locked keychain on the signing host and unanswered age-rating questions pause the run: see guide human-steps.
`)},
	"release-both": {"release-both", "Release the same version to both stores", static(`
  appctl release run <app> --version 1.2.3 --notes-file notes.txt                       dry-run plan, both stores
  appctl release run <app> --version 1.2.3 --notes-file notes.txt --commit --push --from-clean-clone --yes

ORDER  preflight -> version bump -> commit/push -> build android -> upload android -> promote -> build ios -> sign ios -> upload ios
-> wait for processing -> submit -> verify. Every step records itself in the journal and in $APPCTL_HOME/runs/<run-id>.json.
RESULT  result.steps[] with status done | skipped (already satisfied) | blocked | failed. A blocked run exits 5 with HUMAN_ACTION_REQUIRED
and result.blocked.{step,reason,human_actions,resume_command}.
GIT  --commit commits only the files the bump touched. --push pushes main of owner repos only (never a PR, never forced, never a worktree).
Repos that are not the owner's refuse the push (GIT_PUSH_REFUSED).
AFTER  appctl release verify <app>, appctl release status <app>, appctl journal --app <app>.
`)},
	"signing-ios": {"signing-ios", "iOS signing: how appctl exports an IPA", static(`
Apple signing needs a Distribution identity in the login keychain of a Mac plus an App Store provisioning profile. appctl never creates
certificates or profiles (the account allows at most 3 Distribution certificates); it checks first and refuses otherwise:
  appctl signing certs list
  appctl signing profiles list
PIPELINE  appctl sign ios <app> --archive <xcarchive> --host mac-studio --yes
  tar+scp the archive -> generated ExportOptions.plist (app-store-connect, automatic signing, team id) -> ssh xcodebuild -exportArchive
  with -allowProvisioningUpdates and the App Store Connect API key (ASC_KEY_ID/ASC_ISSUER_ID from the environment, key file on the host)
  -> scp the IPA back -> verify bundle id/version/build/profile -> Apple validate-only.
LOCKED KEYCHAIN  If the export fails with errSecInternalComponent or "User interaction is not allowed" the run stops with
HUMAN_ACTION_REQUIRED. The human runs, on their own terminal:
  ssh -t <host> 'security unlock-keychain ~/Library/Keychains/login.keychain-db'
then:
  appctl sign ios --resume <run-id> --yes
Only the owner types that password; appctl never sees it.
`)},
	"signing-android": {"signing-android", "Android signing: upload key vs app signing key", static(`
Play App Signing: you sign bundles with the UPLOAD key; Google re-signs for users. Play rejects a bundle signed by any other key
(PLAY_WRONG_SIGNING_KEY) and reports the SHA1 it expects. appctl stores that SHA1 in the project profile (android.keystore.expected_sha1)
and verifies the AAB signer after every build.
  appctl keystore verify <app>             does the profile's keystore match?
  appctl keystore find <app> --hosts mac-studio
  appctl keystore fetch <app> --host mac-studio --yes
  appctl keystore resolve <app>            which env var holds the password (name only)
Passwords are never printed, logged or put on a command line: Gradle gets them through ORG_GRADLE_PROJECT_* environment variables or a
temporary 0600 keystore.properties that is deleted afterwards.
`)},
	"keystores": {"keystores", "Finding the right keystore", static(`
A manifest entry can point at the wrong keystore (the weekend-playbook case: the file named in the credentials manifest is NOT the Play
upload key; the right one is ~/Documents/weekend-playbook-keystore.jks and the mac-studio signing backups).
  appctl keystore verify <app>                         compares fingerprints
  appctl keystore find <app> --hosts mac-studio        scans ~/android-keystore-keys, ~/Documents and signing-backup-* on the hosts
  appctl keystore fetch <app> --host mac-studio --yes  copy it here and record it in the profile
  appctl project set <app> --expected-sha1 <SHA1> --yes  when Play reports a different expected key
Some .jks files are really PKCS12; appctl handles both. Searching never prints a password; only the NAME of the variable that opened a file.
`)},
	"versioning": {"versioning", "Versions, codes and build numbers", static(`
  appctl version show <app>                                  repo vs stores, next free codes, collisions
  appctl version bump <app> --to 1.2.3 --notes-file notes.txt          dry run
  appctl version bump <app> --to 1.2.3 --android-code 40 --ios-build 30 --notes-file notes.txt --commit --yes
Rules: the Android versionCode must exceed every code ever uploaded to Play (all tracks); the iOS build number must exceed every build of the
marketing version in App Store Connect; marketing versions must not repeat a released one (VERSION_COLLISION). Notes limits: Play 500, App
Store 4000 characters. The bump edits gradle/xcconfig/pbxproj, writes changelogs/<code>.txt and the iOS release notes and appends CHANGELOG.
`)},
	"age-rating": {"age-rating", "Age-rating answers", static(`
Apple refuses review submission while an age-rating question is unanswered; the error hides in associatedErrors and appctl lifts it as
ASC_AGE_RATING_INCOMPLETE with the missing attribute. appctl NEVER picks the answer: the owner decides what the app contains.
  appctl age-rating get <app>
  appctl age-rating set <app> --field <name> --value <true|false> --yes
A release run pauses with HUMAN_ACTION_REQUIRED and the exact commands; after you run them: appctl release resume <run-id> --yes.
`)},
	"reviews": {"reviews", "Customer reviews", static(`
  appctl reviews list <app> --unanswered --rating 1
  appctl reviews reply <app> --review <id> --text "Thanks" --yes
Both stores are supported for customer reviews. App Review (Resolution Center) messages are NOT in the public API: see guide limitations.

GOOGLE PLAY WINDOW  The Play Developer API only returns reviews from roughly the last 7 days, and only reviews that have a comment. Older
Play reviews cannot be listed or replied to through any API: use the Play Console web UI (Quality > Ratings and reviews). appctl cannot
automate the browser. "reviews list --store android" adds the warning PLAY_REVIEWS_7_DAY_WINDOW (see: appctl errors PLAY_REVIEWS_7_DAY_WINDOW).

RESULT SHAPE (result_shape)  "reviews list" returns a bare JSON array in result (kept for compatibility with existing scripts), not an
object with a "reviews" key. Warnings and totals live in the envelope (warnings[]), never inside result.
`)},
	"history": {"history", "What happened to a release", static(`
  appctl history <app>               store-side history (Play releases and bundles, App Store versions and builds)
  appctl journal --app <app> --limit 20     what appctl itself did
  appctl release status <app>        what is live now
  appctl release runs                persisted orchestrator runs
`)},
	"diagnose": {"diagnose", "Diagnosing problems", static(`
  appctl diagnose <app>              ranked causes with fixes: credentials, registry, store access, agreements, signing key
  appctl diagnose <app> --aab <file> compares the bundle's signer with the expected upload key
  appctl errors <CODE>               what a code means and how to confirm it
  appctl errors --match "<message>"  find the code for upstream text
`)},
	"errors": {"errors", "Error codes", func() string {
		var b strings.Builder
		b.WriteString("Every failure carries error.code, error.category, exit_code, hint and next_actions. Details: appctl errors <CODE>.\nExit codes: 0 ok, 1 failure, 2 usage, 3 not found, 4 auth, 5 precondition/human, 6 upstream (retry), 7 partial.\n\n")
		for _, e := range apperr.Catalog() {
			fmt.Fprintf(&b, "%-44s exit %d  %s\n", e.Code, e.ExitCode, e.Summary)
		}
		return b.String()
	}},
	"journal": {"journal", "The journal", static(`
Every mutating or long-running command appends one JSON line to $APPCTL_HOME/journal.jsonl (default ~/.local/state/appctl/journal.jsonl):
command, app, store, mode, outcome (ok|refused|failed), error code, upstream ids (Play edit, versionCodes, ASC version/build/submission).
  appctl journal --app <app> --since 7d
  appctl journal --outcome failed --limit 5 -o json
Release steps write one record each (command "release run:<step>", "build android:<phase>", "sign ios:<step>"). Secrets are redacted before writing.
`)},
	"resume": {"resume", "Resuming interrupted work", static(`
State files: $APPCTL_HOME/runs/<run-id>.json (orchestrator), $APPCTL_HOME/builds/<id>/state.json, $APPCTL_HOME/sign/<id>/state.json.
  appctl release runs
  appctl release resume <run-id> --yes
  appctl build android <app> --resume <build-id>
  appctl sign ios --resume <sign-id> --yes
Resuming skips finished steps and re-checks the real world first (Play bundle list, App Store build/version state), so it cannot upload or
submit twice. A run that stopped on a human step continues from that step once the human did it.
`)},
	"human-steps": {"human-steps", "Steps only a human can do", static(`
appctl stops (exit 5, error HUMAN_ACTION_REQUIRED, result.blocked and error.next_actions) rather than guess. The cases:
  LOCKED SIGNING KEYCHAIN   ssh -t <host> 'security unlock-keychain ~/Library/Keychains/login.keychain-db'   then resume
  AGE-RATING ANSWERS        appctl age-rating set <app> --field <name> --value <true|false> --yes   (the owner chooses the value)
  MISSING STORE METADATA    complete screenshots / descriptions / privacy in the console (guide new-app-onboarding)
  NO DISTRIBUTION CERT/PROFILE   a human installs or creates it (the account caps Distribution certs at 3)
  ASC_AGREEMENT_REQUIRED    the Account Holder accepts the new agreement in App Store Connect
  RESOLUTION CENTER         replies to App Review are web-only (guide limitations)
  PLAY BULK REPORTS (GCS 403)   Play Console > Users and permissions > the service account > Account permissions > "View app information and
                            download bulk reports (read-only)"; save and wait (propagation can take up to 24 hours). Until then installs,
                            acquisition and crash reports fail with HUMAN_ACTION_REQUIRED. A 403 that persists after the grant has two causes:
                            not propagated yet (retry later), or a wrong bucket id: Play Console > Download reports > "Copy Cloud Storage URI",
                            read gs://pubsite_prod_<id>/..., then export PLAY_REPORTS_BUCKET=pubsite_prod_<id> (appctl never guesses it).
                            appctl diagnose --store google (check play.reports_bucket) shows the bucket id in use and where it came from.
  PLAY FINANCIAL REPORTS    same screen, tick "View financial data, orders, and cancellation survey responses" (read-only); until then
                            reports play earnings and sales fail with HUMAN_ACTION_REQUIRED naming that permission.
  POLICY STATUS             Play Policy status and Apple Resolution Center have no API: appctl policy status <app> returns
                            HUMAN_ACTION_REQUIRED with the console link.
  APPLE ANALYTICS KEY       the Analytics Reports API needs an App Store Connect API key with the Admin role (Users and Access > Integrations);
                            set ASC_ANALYTICS_KEY_FILE/_KEY_ID/_ISSUER_ID. Without it reports apple analytics ends HUMAN_ACTION_REQUIRED.
  APPLE ANALYTICS REQUEST   once per app, after the owner approves: appctl reports apple analytics-setup <app> --yes (idempotent, never a duplicate);
                            Apple produces the first reports up to 48 hours later. Reading never creates a request.
  ADMOB LOGIN               AdMob accepts no service account. Once: create a Desktop-app OAuth client (Google Cloud console > enable AdMob API >
                            Credentials), set ADMOB_CLIENT_FILE; then appctl admob login prints a URL the AdMob account owner opens and approves
                            (read-only). appctl never automates the consent. Until then appctl admob * ends HUMAN_ACTION_REQUIRED.
  FIREBASE CRASHLYTICS      the service account of PLAY_KEY_FILE needs roles/firebasecrashlytics.viewer on the app's Firebase project, and the
                            Crashlytics API enabled (gcloud services enable firebasecrashlytics.googleapis.com --project <project>). appctl firebase
                            crashes names the exact command; the app id comes from ~/.config/dallaslabs/firebase-apps.json or the Management API.
  PLAY VITALS (403)         same screen, tick "View app quality information (read-only)"; until then appctl vitals --store android fails
                            with HUMAN_ACTION_REQUIRED.
Then continue: appctl release resume <run-id> --yes (or the command named in result.blocked.resume_command).
`)},
	"new-app-onboarding": {"new-app-onboarding", "Onboarding a new app", static(`
  appctl onboard <app>                 checklist: registry, credentials, ASC and Play records, signing assets, project profile + human steps
  appctl project init <app> --repo <path> --yes
  appctl project check <app> --probe-hosts
Console-only work (no API exists): create the App Store Connect record and the Play app, store listings and screenshots, privacy/data safety,
content rating, Play App Signing and the first manual bundle upload, invite the Play service account. After that appctl handles every release.
Add the app to the registry (core/config/config.go) and roll the new build out: appctl self rollout --hosts all --yes.
`)},
	"fleet-rollout": {"fleet-rollout", "Installing appctl on every host", static(`
Hosts (ssh aliases): macbook-pro, mac-studio, mac-mini, dualrig, singlerig, dell-xps, blackprime, blackpicollo.
  appctl self rollout --hosts all --dry-run
  appctl self install --hosts mac-studio --yes
  appctl self rollback --host mac-studio --yes
Each install builds for the host's OS/arch (detected over ssh), copies to ~/.local/share/appctl/releases/<id>, repoints ~/.local/bin/appctl
by symlink, verifies "appctl --version" and keeps the previous target for rollback. It then checks that plain "appctl" resolves to the new
build in the host's login shells (bash -lc, zsh -c) and reports shadowing with the exact fix; --fix-path puts ~/.local/bin first in
~/.zshenv, ~/.profile and ~/.bash_profile (backups, idempotent, never sudo). Go and the source checkout are located automatically (see
"appctl help self install"). Windows hosts get appctl.exe in %USERPROFILE%\.local\bin with appctl.exe.previous as the rollback copy.
Verify the whole fleet in one call: appctl self status --hosts all (build id, path, hosts behind the current commit).
`)},
	"credentials": {"credentials", "Publishing credentials on fleet hosts: what is copied, where, and the trade-off", static(`
WHAT MOVES  Only publishing credentials, from the host you run the command on: the App Store Connect API key (.p8) with ASC_KEY_ID and
ASC_ISSUER_ID, optionally the analytics key (ASC_ANALYTICS_KEY_FILE/_KEY_ID/_ISSUER_ID), the Play service-account JSON (PLAY_KEY_FILE), and, when this host is authorized for AdMob, the OAuth client file and the
refresh-token file (ADMOB_CLIENT_FILE, ADMOB_TOKEN_FILE; --only admob, the live check is appctl admob apps).
Signing keystores and their passwords are never copied (appctl keystore fetch handles keystores, one at a time).

COMMANDS
  appctl self creds status --hosts all            read-only: names, modes and booleans, never values; live auth check on each host
  appctl self creds push --hosts mac-studio       plan; add --yes to copy, wire and verify (idempotent; --only apple|google|admob)
  appctl self creds remove --hosts mac-studio     plan; add --yes to delete what push created and unwire the shell startup files

SECURITY TRADE-OFF  A private key that can publish apps now lives on every host you push to, readable by that host's user and by anyone who
can become that user. There is no way to take a key back by deleting it: revoke by rotating the key at the provider (App Store Connect >
Users and Access > Integrations; Google Cloud > the service account's keys) and push the new one. Push only to hosts you trust and remove
the credentials where they are no longer needed. appctl never prints key text, hashes files with sha256 to prove the copy, and journals
only host names.

FILES CREATED (exactly these; "appctl self creds push" prints them in result.hosts[].files)
  macOS / Linux (all in the user's home):
    ~/.config/appctl/                        directory, mode 700
    ~/.config/appctl/keys/                   directory, mode 700
    ~/.config/appctl/keys/asc-key.p8         mode 600            (apple)
    ~/.config/appctl/keys/asc-analytics-key.p8   mode 600        (apple, only when an analytics key exists on the source host)
    ~/.config/appctl/keys/play-service-account.json   mode 600   (google)
    ~/.config/appctl/keys/admob-client.json, admob-token.json   mode 600   (admob, only when this host has them)
    ~/.config/appctl/env                     mode 600: "export NAME=value" lines inside "# appctl-creds:<store>:begin/end" sections
    ~/.zshenv, ~/.profile, ~/.bash_profile   one added line each: [ -f ~/.config/appctl/env ] && . ~/.config/appctl/env  # appctl-creds
    ~/.zshenv.bak-pre-appctl-creds (and .profile, .bash_profile)   one backup per file that existed before the first push
  Windows (user profile):
    %USERPROFILE%\.config\appctl\keys\...    same key file names; the directory is restricted with icacls to the current user
    %USERPROFILE%\.config\appctl\env-apple.cmd, env-google.cmd, env.cmd   set "NAME=value" lines
    HKCU\Environment values (setx) for the pushed names: ASC_KEY_FILE, ASC_KEY_ID, ASC_ISSUER_ID, PLAY_KEY_FILE (+ the 3 analytics names)
  Temporary files appctl-creds-*.cmd in the profile directory exist only while a script runs.

VERIFY  push compares sha256 of every copied key with the source, then runs the credential checks of "appctl diagnose" in a login shell on
the host (ASC JWT accepted, Google OAuth token obtained). A host without appctl installed is reported as unverified (appctl self install).
UNDO  appctl self creds remove --hosts <host> --yes (backups are kept; delete them by hand if you want no trace).
`)},
	"troubleshooting-index": {"troubleshooting-index", "Symptom to command", func() string {
		rows := [][2]string{
			{"Play: upload rejected, wrong key", "appctl keystore verify <app>; appctl keystore find <app> --hosts mac-studio"},
			{"Play: versionCode already used", "appctl version show <app>"},
			{"Apple: cannot submit, 'resource cannot be reviewed'", "appctl age-rating get <app>"},
			{"Apple: build not appearing", "appctl builds wait <app> --version <v> --build <n>"},
			{"Signing fails with errSecInternalComponent", "guide human-steps (unlock the keychain), then appctl sign ios --resume <id> --yes"},
			{"A release run stopped", "appctl release runs; appctl release resume <run-id> --yes"},
			{"Credentials / access errors", "appctl diagnose <app>"},
			{"Unknown error text", "appctl errors --match \"<text>\""},
			{"What did appctl do?", "appctl journal --app <app>"},
			{"Is it live?", "appctl release verify <app>"},
		}
		var b strings.Builder
		for _, r := range rows {
			fmt.Fprintf(&b, "%-52s %s\n", r[0], r[1])
		}
		b.WriteString("\nBy error code:\n")
		codes := apperr.Codes()
		sort.Strings(codes)
		for _, c := range codes {
			if e := apperr.Lookup(c); e != nil && len(e.Fix) > 0 {
				fmt.Fprintf(&b, "  %-42s %s\n", c, e.Fix[0])
			}
		}
		return b.String()
	}},
	"limitations": {"limitations", "Permanent limitations (do not retry around them)", func() string {
		return strings.Join([]string{
			"- " + resolutionCenterNote,
			"- Deleting an App Store version is only possible for the first, never-released version; others cannot be deleted through the API.",
			"- Apple allows at most 3 Distribution certificates per team; appctl never creates certificates or provisioning profiles.",
			"- Google Play apps cannot be created, and the first bundle of a new app cannot be uploaded, through the API.",
			"- First-time screenshots, privacy forms, Play data-safety and content-rating forms are console-only.",
			"- A locked login keychain can only be unlocked by a person typing the password.",
			"- Age-rating answers are decisions about the app; appctl will not choose them.",
			"- Windows fleet hosts: appctl self install works, but the Windows user PATH is never edited by appctl (a human_action is printed); this path is verified with fakes only.",
		}, "\n") + "\n"
	}},
	"frictions": {"frictions", "Known frictions and what handles each", func() string { return renderFrictionsText() }},
	"coverage":  {"coverage", "Manual step to appctl command matrix", func() string { return renderCoverageText() }},
}

func topicList() []helpTopic {
	out := make([]helpTopic, 0, len(topicOrder))
	for _, id := range topicOrder {
		out = append(out, helpTopics[id])
	}
	return out
}
