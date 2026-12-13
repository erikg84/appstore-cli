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
	"reviews":                  rd([]store.Review{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed),
	"installs":                 rd([]store.InstallStat{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth403, apperr.CodePlayAuthFailed),
	"iap list":                 rd([]store.IAP{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed),
	"subscriptions list":       rd([]store.Subscription{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeASCAuth401, apperr.CodePlayAuthFailed),
	"testflight groups":        rd([]store.BetaGroup{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeNoASCID, apperr.CodeASCAuth401),
	"testflight testers":       rd([]store.BetaTester{}, true, true, true, apperr.CodeUnknownApp, apperr.CodeNoASCID, apperr.CodeASCAuth401),
	"reports sales":            rd([]store.SalesReport{}, false, true, true, apperr.CodeASCAuth403, apperr.CodeMissingCredentials),
	"reports play files":       rd([]play.ReportFile{}, false, true, false, apperr.CodePlayAuthFailed),
	"reports play earnings":    rd([][]string{}, false, true, false, apperr.CodePlayAuthFailed),
	"reports play sales":       rd([][]string{}, false, true, false, apperr.CodePlayAuthFailed),
	"reports play installs":    rd([]store.InstallStat{}, true, true, true, apperr.CodeUnknownApp, apperr.CodePlayAuthFailed),
	"reports play crashes":     rd([]store.CrashStat{}, true, true, true, apperr.CodeUnknownApp, apperr.CodePlayAuthFailed),
	"reports play acquisition": rd([][]string{}, true, true, true, apperr.CodeUnknownApp, apperr.CodePlayAuthFailed),
	"users list":               rd([]store.AppUser{}, false, true, true, apperr.CodeASCAuth403, apperr.CodePlayAuthFailed),
	"firebase metrics":         rd(store.AppMetrics{}, true, true, true, apperr.CodeFirebaseAuth, apperr.CodeFirebaseAPI),
	"firebase crashes":         rd(store.CrashReport{}, true, true, true, apperr.CodeFirebaseAuth, apperr.CodeCrashlytics),
	"firebase revenue":         rd(store.RevenueData{}, true, true, true, apperr.CodeUnknownApp),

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
