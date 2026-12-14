package cmd

import (
	"sort"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/dallaslabs/appctl/core/store"
)

// capSpec is the hand-written knowledge about a command that cannot be read
// from the cobra tree: whether it mutates, which guards it enforces, what it
// returns. Everything else (flags, usage, purpose) is generated from the tree,
// and a test fails when a command exists without a spec (or a spec without a
// command), so the catalog cannot drift.
type capSpec struct {
	Mutating bool     // changes store state when --yes is given
	NeedsYes bool     // dry run / validate-only unless --yes
	Journal  bool     // writes a publish-journal record
	Server   bool     // works with --server
	Net      bool     // calls a store API
	AppArg   bool     // takes an app alias/reference
	Partial  bool     // can end with exit 7 (some parts failed)
	Modes    []string // envelope modes this command can report

	Required      []string // flags that are required but enforced by the command itself
	Preconditions []string
	Guards        []string
	Errors        []string
	Result        any            // zero value whose type describes result
	Details       map[string]any // for release commands: result.details type by situation
	Example       any
	Note          string
}

var (
	mRead = []string{"read"}
)

func rd(result any, appArg, net, server bool, errs ...string) capSpec {
	return capSpec{Server: server, Net: net, AppArg: appArg, Modes: mRead, Result: result, Errors: errs}
}

var capSpecs = map[string]capSpec{
	"apps": {Server: true, Modes: mRead, Result: []store.AppSummary{}, Note: "Lists the local app registry; no store call."},
	"versions": rd([]store.Version{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeNoASCID, apperr.CodeASCAuth401, apperr.CodeASCAuth403,
		apperr.CodeASCAgreementRequired),
	"builds": rd([]store.Build{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeNoASCID, apperr.CodeASCAuth401, apperr.CodeASCAgreementRequired),
	"tracks": rd([]store.Track{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeNoPlayPackage, apperr.CodePlayPackageNoAccess, apperr.CodePlayAuthFailed),
	"published": {Net: true, Partial: true, Modes: mRead, Result: []PublishedInfo{}, AppArg: true,
		Errors: []string{apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed, apperr.CodePartialFailure},
		Note:   "Rows that failed are reported in warnings[] (exit 7 when others succeeded)."},
	"release status": {Net: true, Partial: true, Modes: mRead, Result: []ReleaseRow{}, AppArg: true,
		Errors: []string{apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed, apperr.CodePartialFailure},
		Note:   "kind=live|pending|track. A failed store is a warning, not an abort (exit 7 when others succeeded)."},
	"reviews list": {Net: true, AppArg: true, Modes: mRead, Result: []store.Review{}, Errors: []string{apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed},
		Note: "Filters: --unanswered, --rating, --since, --territory (App Store only). " + reviewTargetNote + " Each review has id and hasResponse. result_shape: a bare JSON array (compat), not an object. Play lists carry warning PLAY_REVIEWS_7_DAY_WINDOW (Google returns ~7 days only). " + resolutionCenterNote},
	"reviews reply": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true, Modes: []string{"dry-run", "applied"}, Result: reviewReplyResult{},
		Required:      []string{"review"},
		Preconditions: []string{"the review id exists (appctl reviews list)", "text within the limit: google 350, apple 5970 characters (apple limit is a conservative local value)"},
		Guards:        []string{"length validated before sending", "refuses when a response already exists unless --replace (Apple: DELETE then POST, the API cannot edit)", "dry run unless --yes"},
		Errors:        []string{apperr.CodeReviewNotFound, apperr.CodeReviewResponseExists, apperr.CodeReviewResponseTooLong, apperr.CodeReviewResponseNotAllowed, apperr.CodeASCResolutionCenterUnavailable},
		Note:          resolutionCenterNote},
	"reviews reply-status": {Net: true, AppArg: true, Modes: mRead, Result: reviewStatusResult{}, Required: []string{"review"}, Errors: []string{apperr.CodeReviewNotFound},
		Note: "state is NONE, PENDING_PUBLISH or PUBLISHED. " + reviewTargetNote + " " + resolutionCenterNote},
	"reviews":                       rd([]store.Review{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed),
	"installs":                      rd([]store.InstallStat{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth403, apperr.CodePlayAuthFailed),
	"iap list":                      rd([]store.IAP{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed),
	"subscriptions list":            rd([]store.Subscription{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed),
	"testflight groups":             rd([]store.BetaGroup{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeNoASCID, apperr.CodeASCAuth401),
	"testflight testers":            rd([]store.BetaTester{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeNoASCID, apperr.CodeASCAuth401),
	"reports sales":                 rd([]store.SalesReport{}, false, true, true, apperr.CodeASCAuth403, apperr.CodeMissingCredentials),
	"reports play files":            rd([]play.ReportFile{}, false, true, false, apperr.CodePlayAuthFailed),
	"reports play earnings":         rd([][]string{}, false, true, false, apperr.CodePlayAuthFailed),
	"reports play sales":            rd([][]string{}, false, true, false, apperr.CodePlayAuthFailed),
	"reports play installs":         rd([]store.InstallStat{}, true, true, true, apperr.CodeUnknownApp, apperr.CodePlayAuthFailed),
	"reports play crashes":          rd([]store.CrashStat{}, true, true, true, apperr.CodeUnknownApp, apperr.CodePlayAuthFailed),
	"reports play acquisition":      rd([][]string{}, true, true, true, apperr.CodeUnknownApp, apperr.CodePlayAuthFailed),
	"users list":                    rd([]store.AppUser{}, false, true, true, apperr.CodeASCAuth403, apperr.CodePlayAuthFailed),
	"firebase metrics":              rd(store.AppMetrics{}, true, true, true, apperr.CodeFirebaseAuth, apperr.CodeFirebaseAPI, apperr.CodeFirebaseProjectUnmapped),
	"firebase crashes":              rd(store.CrashReport{}, true, true, true, apperr.CodeFirebaseAuth, apperr.CodeCrashlytics, apperr.CodeFirebaseProjectUnmapped),
	"firebase revenue":              rd(store.RevenueData{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeFirebaseProjectUnmapped, apperr.CodeFirebaseAPI),
	"vitals":                        {Net: true, AppArg: true, Partial: true, Modes: mRead, Result: vitalsResult{}, Errors: []string{apperr.CodeVitalsUnavailable, apperr.CodeHumanActionRequired, apperr.CodeUnknownApp, apperr.CodePlayAuthFailed, apperr.CodeASCAuth403}, Note: "Read-only: Play Developer Reporting API queries and App Store Connect perfPowerMetrics/diagnosticSignatures."},
	"listing show":                  {Net: true, AppArg: true, Partial: true, Modes: mRead, Result: listingResult{}, Errors: []string{apperr.CodeUnknownApp, apperr.CodePlayAuthFailed, apperr.CodeASCAuth403, apperr.CodeNoPlayPackage, apperr.CodeNoASCID}, Note: "Read-only; the Play read happens inside an edit that is deleted again. result.limitations lists what no API exposes."},
	"apps discover":                 {Net: true, Partial: true, Modes: mRead, Result: discoverResult{}, Errors: []string{apperr.CodeASCAuth403, apperr.CodePlayAuthFailed}, Note: "Read-only; Play can only list the apps the service account sees (no enumerating API exists)."},
	"policy status":                 {Net: true, AppArg: true, Modes: mRead, Result: policyResult{}, Errors: []string{apperr.CodeHumanActionRequired, apperr.CodeUnknownApp, apperr.CodeASCAuth403}, Note: "Read-only. No Google API exposes policy status, so the Google store is always human_action_required; Apple status is derived from version and review-submission states."},
	"reports apple analytics":       {Net: true, AppArg: true, Modes: mRead, Result: analyticsListing{}, Errors: []string{apperr.CodeHumanActionRequired, apperr.CodeNoASCID, apperr.CodeUnknownApp}, Note: "Read-only; never creates a report request. Needs the Admin-role key."},
	"reports apple analytics-setup": {Mutating: true, NeedsYes: true, Net: true, Journal: true, Modes: []string{"dry-run", "applied"}, Result: analyticsSetupResult{}, Errors: []string{apperr.CodeHumanActionRequired, apperr.CodeNoASCID, apperr.CodeUnknownApp}, Note: "Store write, idempotent: lists existing requests first and never creates a duplicate."},
	"admob login":                   {Net: true, Modes: mRead, Result: admobLoginResult{}, Errors: []string{apperr.CodeHumanActionRequired}, Note: "Local credential write only (the refresh token file); no store data changes. appctl never automates the consent: the owner opens the printed URL."},
	"admob apps":                    {Net: true, Modes: mRead, Result: admobAppsResult{}, Errors: []string{apperr.CodeHumanActionRequired}, Note: "Read-only; needs appctl admob login."},
	"admob report":                  {Net: true, AppArg: false, Modes: mRead, Result: admobReportResult{}, Errors: []string{apperr.CodeHumanActionRequired, apperr.CodeUnknownApp}, Note: "Read-only network report; needs appctl admob login."},
	"admob mediation":               {Net: true, Modes: mRead, Result: admobReportResult{}, Errors: []string{apperr.CodeHumanActionRequired, apperr.CodeUnknownApp}, Note: "Read-only mediation report; needs appctl admob login."},
	"firebase map":                  rd(firebaseMapResult{}, false, false, false, apperr.CodeFirebaseProjectUnmapped, apperr.CodeFirebaseAuth),

	"builds wait": {Net: true, AppArg: true, Journal: true, Modes: mRead, Result: buildWaitResult{},
		Required:      []string{"version", "build"},
		Preconditions: []string{"the app has an App Store Connect id", "the IPA was already delivered (appctl upload --store apple --yes); processing starts a few minutes later"},
		Guards:        []string{"read-only: polls until processingState is VALID; ends non-zero on INVALID/FAILED or --timeout"},
		Errors:        []string{apperr.CodeASCBuildInvalid, apperr.CodeASCTimeout, apperr.CodeASCAuth401, apperr.CodeUnknownApp, apperr.CodeNoASCID},
		Note:          "Journaled although read-only because it records the build's processing result."},

	"upload": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true,
		Modes:         []string{"dry-run", "validate", "applied"},
		Required:      []string{"file", "app (google only)"},
		Preconditions: []string{"google: --app resolves to a Play package equal to the bundle's package", "google: versionCode higher than every existing one", "apple: macOS with xcrun altool; ASC key readable", "the .aab must be signed with the Play upload key"},
		Guards: []string{"without --yes: google edit is validated then DELETED (mode validate); apple only prints the redacted altool command (mode dry-run)",
			"--dry-run: google makes no network call at all; apple runs local checks only", "--validate-only (apple): Apple validates the IPA, nothing is delivered, no --yes needed",
			"a track with an inProgress/halted rollout refuses a new release"},
		Errors: []string{apperr.CodePlayWrongSigningKey, apperr.CodePlayVersionCodeUsed, apperr.CodePlayRolloutInProgress, apperr.CodePlayPackageMismatch, apperr.CodePlayPackageNoAccess,
			apperr.CodePlayDraftAppStatus, apperr.CodeASCBuildNumberNotHigher, apperr.CodeAltoolAuthFailed, apperr.CodeAltoolNotFound, apperr.CodeArtifactInvalid, apperr.CodeNotesTooLong, apperr.CodeAppleNeedsMacOS},
		Result:  releaseOutput{},
		Details: map[string]any{"google dry-run": uploadSummary{}, "google validate|applied": play.UploadReport{}, "apple": altool.Result{}}},
	"promote": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true,
		Modes:         []string{"dry-run", "validate", "applied"},
		Required:      []string{"app", "from", "to"},
		Preconditions: []string{"Google Play only", "the --from track has a release", "the --to track has no inProgress/halted rollout"},
		Guards:        []string{"without --yes (or with --dry-run) the edit is validated and deleted"},
		Errors:        []string{apperr.CodePlayNothingToPromote, apperr.CodePlayRolloutInProgress, apperr.CodePlayPackageNoAccess, apperr.CodePlayAuthFailed},
		Result:        releaseOutput{}, Details: map[string]any{"google": play.PromoteReport{}}},
	"rollout set": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true, Modes: []string{"dry-run", "validate", "applied"},
		Required:      []string{"app", "percentage"},
		Preconditions: []string{"Google Play only", "the track has an inProgress release", "0 < percentage <= 100 (100 completes the release)"},
		Guards:        []string{"without --yes (or with --dry-run) the edit is validated and deleted"},
		Errors:        []string{apperr.CodePlayNoRolloutToChange, apperr.CodePlayPackageNoAccess, apperr.CodePlayAuthFailed},
		Result:        releaseOutput{}, Details: map[string]any{"google": play.RolloutReport{}}},
	"rollout halt": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true, Modes: []string{"dry-run", "validate", "applied"},
		Required:      []string{"app"},
		Preconditions: []string{"Google Play only", "the track has an inProgress release"},
		Guards:        []string{"without --yes (or with --dry-run) the edit is validated and deleted"},
		Errors:        []string{apperr.CodePlayNoRolloutToChange, apperr.CodePlayPackageNoAccess},
		Result:        releaseOutput{}, Details: map[string]any{"google": play.RolloutReport{}}},
	"rollout complete": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true, Modes: []string{"dry-run", "validate", "applied"},
		Required:      []string{"app"},
		Preconditions: []string{"Google Play only", "the track has an inProgress or halted release"},
		Guards:        []string{"without --yes (or with --dry-run) the edit is validated and deleted"},
		Errors:        []string{apperr.CodePlayNoRolloutToChange, apperr.CodePlayPackageNoAccess},
		Result:        releaseOutput{}, Details: map[string]any{"google": play.RolloutReport{}}},
	"submit": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true, Modes: []string{"dry-run", "applied"},
		Required: []string{"version", "build", "whats-new-file|whats-new|skip-whats-new"},
		Preconditions: []string{"the app has an App Store Connect id", "the build is VALID (appctl builds wait)", "the version is PREPARE_FOR_SUBMISSION (or can be created)", "no other review submission is WAITING_FOR_REVIEW/IN_REVIEW",
			"all App Store metadata and screenshots are complete (Apple validates this at submit time)"},
		Guards: []string{"without --yes (or with --dry-run) only GET requests run and the plan is returned", "on failure part-way, result.details.steps[].done shows which steps were applied"},
		Errors: []string{apperr.CodeASCBuildNotValid, apperr.CodeASCBuildProcessing, apperr.CodeVersionNotEditable, apperr.CodeASCReviewInProgress, apperr.CodeASCMissingWhatsNew, apperr.CodeASCMissingScreenshots, apperr.CodeASCMissingMetadata, apperr.CodeASCExportCompliance, apperr.CodeASCStateError, apperr.CodeNotesTooLong},
		Result: releaseOutput{}, Details: map[string]any{"apple": asc.SubmitPlan{}}},
	"versions delete": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true, Modes: []string{"dry-run", "applied"},
		Preconditions: []string{"the version exists and is PREPARE_FOR_SUBMISSION", "Apple only allows deleting the FIRST version of a platform before any build upload"},
		Guards:        []string{"refuses every state except PREPARE_FOR_SUBMISSION", "without --yes only prints what would be deleted", "irreversible"},
		Errors:        []string{apperr.CodeVersionNotFound, apperr.CodeVersionAmbiguous, apperr.CodeVersionDeleteState, apperr.CodeASCStateVersionNotDeletable},
		Result:        versionDeleteResult{}},

	"history": {Net: true, Journal: false, Partial: true, AppArg: true, Modes: mRead, Result: historyResult{},
		Errors: []string{apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed, apperr.CodePartialFailure, apperr.CodeJournalUnavailable},
		Note:   "One merged timeline (newest first). Event kinds: version_created, build_uploaded, build_processed, build_expired, submitted, in_review, rejected, approved, canceled, released, rollout_changed, release_draft, bundle_uploaded, upload_attempt, validation, version_deleted, error. A source that fails becomes a warning (exit 7) and result.sources[].status failed|partial. Play uses a short-lived edit that is always deleted."},
	"diagnose": {Net: true, Partial: false, AppArg: true, Modes: mRead, Result: diagnoseResult{},
		Errors: []string{apperr.CodeDiagChecksFailed, apperr.CodeUnknownApp, apperr.CodeMissingCredentials, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed, apperr.CodePlayWrongSigningKey, apperr.CodeASCAgeRatingIncomplete},
		Guards: []string{"read-only: no store state is changed (a Play edit is opened and deleted)", "secrets are never printed: key files are reported by permission mode only"},
		Note:   "Alias: doctor. Check names: credentials.env|asc_key_file|play_key_file|asc_auth|play_auth, registry.static|consistency|live_all(--deep), apple.app_record|versions|builds|review_submissions|whats_new|age_rating|certificates|profiles, asc.agreements, play.access|tracks|rollouts|version_codes, signing.known_keys, aab.bundle|signing, ipa.metadata|build_number|profile|signer(--deep), local.tools|identities|keychain (macOS), journal.recent_failures. Verdict fail exits 5 (4 for auth) with DIAG_CHECKS_FAILED; the full report stays in result."},
	"signing certs list": {Net: true, AppArg: false, Modes: mRead, Result: signingCertsResult{}, Errors: []string{apperr.CodeASCAuth403, apperr.CodeASCAuth401},
		Note: "Needs an Admin API key. summary.distribution_* is the count against Apple's limit of 3."},
	"signing profiles list": {Net: true, AppArg: true, Modes: mRead, Result: signingProfilesResult{}, Errors: []string{apperr.CodeASCAuth403, apperr.CodeUnknownApp},
		Note: "clutter.reasons: state INVALID, expired, references no active certificate, duplicate by name stem (clutter.keep_id)."},
	"signing profiles delete": {Mutating: true, NeedsYes: true, Net: true, Journal: true, Modes: []string{"dry-run", "applied"}, Result: signingActionResult{},
		Preconditions: []string{"the id/name matches exactly one profile"},
		Guards:        []string{"re-reads the profile right before deciding", "--state/--type must equal the fresh values", "refuses the only ACTIVE profile of a type for a bundle id unless --allow-active", "dry run unless --yes", "irreversible"},
		Errors:        []string{apperr.CodeSigningTargetNotFound, apperr.CodeSigningTargetAmbiguous, apperr.CodeSigningProfileMismatch, apperr.CodeSigningProfileInUse}},
	"signing certs revoke": {Mutating: true, NeedsYes: true, Net: true, Journal: true, Modes: []string{"dry-run", "applied"}, Result: signingActionResult{},
		Preconditions: []string{"the id/name matches exactly one certificate"},
		Guards:        []string{"refuses while any provisioning profile references the certificate (lists them)", "refuses the only active Distribution certificate", "dry run unless --yes", "irreversible"},
		Errors:        []string{apperr.CodeSigningTargetNotFound, apperr.CodeSigningTargetAmbiguous, apperr.CodeSigningCertInUse, apperr.CodeSigningLastDistCert}},
	"age-rating get": {Net: true, AppArg: true, Modes: mRead, Result: ageRatingResult{}, Errors: []string{apperr.CodeUnknownApp, apperr.CodeNoASCID, apperr.CodeVersionNotEditable, apperr.CodeASCAgeRatingIncomplete},
		Note: "Reads only the appInfo in PREPARE_FOR_SUBMISSION; result.unset lists attributes without a value."},
	"age-rating set": {Mutating: true, NeedsYes: true, Net: true, Journal: true, AppArg: true, Modes: []string{"dry-run", "applied"}, Result: ageRatingResult{},
		Required:      []string{"field", "value"},
		Preconditions: []string{"an appInfo in PREPARE_FOR_SUBMISSION exists", "the field exists in the declaration"},
		Guards:        []string{"never touches the live (READY_FOR_SALE) appInfo", "refuses to overwrite an already set value without --force", "dry run unless --yes"},
		Errors:        []string{apperr.CodeVersionNotEditable, apperr.CodeASCStateError, apperr.CodeASCAgeRatingIncomplete}},

	"diag": {Net: true, Modes: mRead, Result: diagResult{}, Journal: false,
		Errors: []string{apperr.CodeDiagChecksFailed, apperr.CodeMissingCredentials, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed},
		Note:   "Makes real read-only calls (ASC /v1/apps?limit=1, Google OAuth token, a Play edit opened and discarded); --offline skips them."},
	"cheatsheet":   {Modes: mRead, Result: cheatsheetResult{}},
	"errors":       {Modes: mRead, Result: errorsListResult{}, Details: map[string]any{"CODE": apperr.Entry{}, "--match": errorsMatchResult{}}, Errors: []string{apperr.CodeErrorCodeNotFound}},
	"capabilities": {Modes: mRead, Result: capabilitiesResult{}, Errors: []string{apperr.CodePlaybookNotFound}},
	"journal":      {Modes: mRead, Result: journal.QueryResult{}, Errors: []string{apperr.CodeJournalUnavailable}},
	"journal export": {Modes: mRead, Result: journalExportResult{}, Errors: []string{apperr.CodeJournalUnavailable},
		Note: "Without -o json writes raw JSON Lines to stdout (or --out); with -o json the envelope result carries path/count (+records)."},
}

// capabilitySpec returns the spec for a command path ("upload", "rollout halt").
func capabilitySpec(path string) (capSpec, bool) {
	s, ok := capSpecs[path]
	return s, ok
}

// exitCodesFor computes the exit codes a command can produce.
func (s capSpec) exitCodes() []int {
	set := map[int]bool{0: true, 1: true, 2: true}
	if s.AppArg || len(s.Errors) > 0 {
		set[3] = true
	}
	if s.Net {
		set[4], set[6] = true, true
	}
	if s.Mutating || s.Net {
		set[5] = true
	}
	if s.Partial {
		set[7] = true
	}
	out := make([]int, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Ints(out)
	return out
}
