package cmd

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/spf13/cobra"
)

// diagnoseCheck is one ordered check.
type diagnoseCheck struct {
	Name        string              `json:"name"`
	Group       string              `json:"group"`
	Verdict     string              `json:"verdict"` // pass | warn | fail | skip
	Summary     string              `json:"summary"`
	Evidence    map[string]any      `json:"evidence,omitempty"`
	Fix         string              `json:"fix,omitempty"`
	ErrorCode   string              `json:"error_code,omitempty"`
	NextActions []apperr.NextAction `json:"next_actions"`
	NetworkCall bool                `json:"network_call,omitempty"`
	DurationMS  int64               `json:"duration_ms,omitempty"`

	cause string // likely-cause text when not passing
}

type likelyCause struct {
	Rank         int                 `json:"rank"`
	Cause        string              `json:"cause"`
	ErrorCode    string              `json:"error_code,omitempty"`
	Confidence   string              `json:"confidence"` // high | medium | low
	Score        int                 `json:"score"`
	Checks       []string            `json:"checks"`
	Fix          string              `json:"fix,omitempty"`
	NextActions  []apperr.NextAction `json:"next_actions"`
	Corroborated []string            `json:"corroborated_by,omitempty"`
}

type diagnoseMatched struct {
	Query       string              `json:"query"`
	Code        string              `json:"code,omitempty"`
	Category    string              `json:"category,omitempty"`
	Summary     string              `json:"summary,omitempty"`
	Cause       string              `json:"cause,omitempty"`
	FixSteps    []string            `json:"fix_steps,omitempty"`
	NextActions []apperr.NextAction `json:"next_actions"`
	Fields      map[string]string   `json:"fields,omitempty"`
	OtherCodes  []string            `json:"other_matches,omitempty"`
	FocusChecks []string            `json:"focus_checks"`
}

type diagnoseResult struct {
	Command      string           `json:"command"`
	App          string           `json:"app,omitempty"`
	Stores       []string         `json:"stores"`
	Deep         bool             `json:"deep"`
	Verdict      string           `json:"verdict"`
	Summary      map[string]int   `json:"summary"`
	Checks       []diagnoseCheck  `json:"checks"`
	LikelyCauses []likelyCause    `json:"likely_causes"`
	MatchedError *diagnoseMatched `json:"matched_error,omitempty"`
}

// runLocal runs a local tool with a timeout and returns its combined output.
// It is a seam: tests never execute real tools.
var runLocal = func(ctx context.Context, name string, args ...string) (string, error) {
	return execCombined(ctx, 20*time.Second, name, args...)
}

// hostOS is a seam so the macOS-only checks can be tested anywhere.
var hostOS = runtime.GOOS

type checkSpec struct {
	name, group string
	scope       string   // "" any | apple | google
	needsApp    bool     // needs an <app> argument
	deep        bool     // only with --deep
	needs       []string // checks that must not have failed
	fn          func(d *diagnoser) diagnoseCheck
}

type diagnoser struct {
	alias   string
	app     config.App
	haveApp bool
	apple   bool
	google  bool
	aab     string
	ipa     string
	deep    bool
	creds   config.Credentials
	now     time.Time
	ctx     context.Context

	byName map[string]diagnoseCheck
	checks []diagnoseCheck

	// caches filled by the checks that call the stores
	ascApp     *asc.AppInfo
	versions   []asc.VersionDetail
	builds     []asc.BuildRef
	subs       []asc.SubmissionDetail
	playHist   *play.PlayHistory
	playOK     bool
	ascCalls   int
	ascErrors  []*apperr.Error
	journalAll []journal.Record
	journalErr error
	matched    *diagnoseMatched
}

func newDiagnoseCmd() *cobra.Command {
	var storeFlag, aab, ipa, fromErr string
	var deep bool
	cmd := &cobra.Command{
		Use:     "diagnose [app]",
		Aliases: []string{"doctor"},
		Short:   "Ordered, read-only checks that find why publishing fails, with ranked likely causes",
		Long: `Troubleshooting for an agent. Runs ordered checks, each
{name, verdict pass|warn|fail|skip, summary, evidence, fix, next_actions}, then an overall
verdict and a ranked likely_causes list when something is not healthy. Everything is
read-only; secrets are never printed (key files are reported by permission mode only).

Checks, in order:
  credentials.*   env presence, key-file permissions (world-readable keys fail), live ASC JWT
                  and Google OAuth token
  apple.app_record, play.access, registry.*   the alias's ASC id and Play package really exist
                  and agree (ids that answer 404/403 are flagged), the service account can
                  open an edit for the package
  apple.versions/builds/review_submissions/whats_new   stuck PREPARE_FOR_SUBMISSION,
                  WAITING_FOR_REVIEW, IN_REVIEW, REJECTED; builds processing/invalid/expired;
                  build numbers monotonic; missing What's New; review blockers
  play.tracks, play.rollouts, play.version_codes   inProgress/halted rollouts, versionCode order
  aab.bundle, aab.signing   --aab FILE: package/versionCode vs Play and the bundle's signing
                  certificate SHA1 compared with the registry upload_key_sha1, the SHA1 Play
                  expected in the last PLAY_WRONG_SIGNING_KEY failure, and the signer of the
                  last successful upload (both from the journal)
  ipa.*           --ipa FILE: bundle id, version, build > latest ASC build, embedded profile
                  (name, type, expiry, certificates, team)
  apple.certificates, apple.profiles   expiring within 60 days, Distribution count vs the limit of 3
  asc.agreements  agreement/PLA problems surfaced by API errors
  local.*         (macOS) xcrun/altool, codesigning identities by NAME only, keychain lock
  journal.recent_failures   unresolved failures recorded by appctl
--deep adds the slower checks (live registry check of every alias, codesign authority).
--from-error TEXT matches the text against the error catalog, returns the entry and
runs only the checks that matter for that code. overall verdict fail exits 5 (4 when a
failing check is an auth problem) with error DIAG_CHECKS_FAILED; the full report is in result.`,
		Example: `  appctl diagnose venus
  appctl diagnose venus --aab app-release.aab -o json
  appctl diagnose weekend-playbook --ipa App.ipa --store apple
  appctl diagnose venus --from-error "signed with the wrong key. Found: SHA1: .. expected: SHA1: .."
  appctl doctor --deep`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("diagnose"); err != nil {
				return die(err)
			}
			d := &diagnoser{creds: config.Load(), now: nowFn(), byName: map[string]diagnoseCheck{}, aab: aab, ipa: ipa, deep: deep}
			var ctxCancel context.CancelFunc
			d.ctx, ctxCancel = context.WithTimeout(context.Background(), 5*time.Minute)
			defer ctxCancel()
			if len(args) == 1 {
				alias, app, err := resolveAppRef(args[0])
				if err != nil {
					return die(err)
				}
				d.alias, d.app, d.haveApp = alias, app, true
			}
			stores, err := diagnoseStores(storeFlag, d)
			if err != nil {
				return die(err)
			}
			d.apple, d.google = contains(stores, "apple"), contains(stores, "google")
			if aab != "" && !d.google && storeFlag != "" && storeFlag != "all" {
				return apperr.Usage("--aab needs --store google (or all)")
			}
			if ipa != "" && !d.apple && storeFlag != "" && storeFlag != "all" {
				return apperr.Usage("--ipa needs --store apple (or all)")
			}
			var focus map[string]bool
			if fromErr != "" {
				focus = d.matchError(fromErr)
			}
			d.run(focus)
			res := d.result(stores)
			return finishDiagnose(res)
		},
	}
	cmd.Flags().StringVar(&storeFlag, "store", "all", "apple|ios, google|android|play or all")
	cmd.Flags().StringVar(&aab, "aab", "", "Check this .aab (package, versionCode, signing certificate SHA1)")
	cmd.Flags().StringVar(&ipa, "ipa", "", "Check this .ipa (bundle id, build number, embedded provisioning profile)")
	cmd.Flags().BoolVar(&deep, "deep", false, "Also run the slower checks (every alias live, codesign authority)")
	cmd.Flags().StringVar(&fromErr, "from-error", "", "Pasted error text: match the catalog and run only the follow-up checks for it (- reads stdin)")
	return cmd
}

func diagnoseStores(flag string, d *diagnoser) ([]string, error) {
	var out []string
	switch strings.ToLower(strings.TrimSpace(flag)) {
	case "", "all", "both":
		if !d.haveApp {
			return []string{"apple", "google"}, nil
		}
		if d.app.ASCAppID != "" {
			out = append(out, "apple")
		}
		if d.app.PlayPackage != "" {
			out = append(out, "google")
		}
	default:
		s, err := normalizeReleaseStore(flag)
		if err != nil {
			return nil, err
		}
		out = []string{s}
	}
	if len(out) == 0 {
		return nil, apperr.Usage("the app has neither an App Store Connect id nor a Play package")
	}
	return out, nil
}

func finishDiagnose(res diagnoseResult) error {
	var failing []string
	authFail := false
	for _, c := range res.Checks {
		switch c.Verdict {
		case "warn":
			warn("DIAGNOSE_"+strings.ToUpper(strings.NewReplacer(".", "_").Replace(c.Name)), c.Name+": "+c.Summary)
		case "fail":
			failing = append(failing, c.Name)
			if e := apperr.Lookup(c.ErrorCode); e != nil && (e.Category == apperr.CatAuth || e.Category == apperr.CatPermission) {
				authFail = true
			}
		}
	}
	err := render(res, func() { printDiagnose(res) })
	if err != nil {
		return err
	}
	if len(failing) > 0 {
		e := apperr.Newf(apperr.CodeDiagChecksFailed, "diagnose: %d of %d checks failed (%s)", len(failing), len(res.Checks), strings.Join(failing, ", "))
		if len(res.LikelyCauses) > 0 {
			top := res.LikelyCauses[0]
			e.Hint = fmt.Sprintf("Most likely: %s Fix: %s (full ranking in result.likely_causes).", top.Cause, top.Fix)
			e.NextActions = append([]apperr.NextAction{}, top.NextActions...)
			if len(e.NextActions) == 0 {
				e.NextActions = []apperr.NextAction{{Command: "appctl history " + orDefault(res.App, "<app>"), Why: "what happened to this app's releases"}}
			}
		}
		if authFail {
			e.Category, e.ExitCode = apperr.CatAuth, apperr.ExitAuth
		}
		return e
	}
	return nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// run executes the check table in order.
func (d *diagnoser) run(focus map[string]bool) {
	for _, spec := range diagnoseChecks {
		if focus != nil && !focus[spec.name] {
			continue
		}
		if spec.scope == "apple" && !d.apple || spec.scope == "google" && !d.google {
			continue
		}
		c := diagnoseCheck{Name: spec.name, Group: spec.group, NextActions: []apperr.NextAction{}}
		switch {
		case spec.needsApp && !d.haveApp:
			c.Verdict, c.Summary, c.Fix = "skip", "needs an app argument", "Re-run as `appctl diagnose <app>`."
			c.NextActions = []apperr.NextAction{{Command: "appctl apps", Why: "list the app aliases"}}
		case spec.deep && !d.deep:
			c.Verdict, c.Summary, c.Fix = "skip", "slower check, only with --deep", "Re-run with --deep."
		default:
			if blocker := d.blockedBy(spec.needs); blocker != "" {
				c.Verdict, c.Summary = "skip", "not run because "+blocker+" failed"
				c.Fix = "Fix " + blocker + " first (see its fix), then re-run."
				break
			}
			start := time.Now()
			c = spec.fn(d)
			c.Name, c.Group = spec.name, spec.group
			c.DurationMS = time.Since(start).Milliseconds()
			if c.NextActions == nil {
				c.NextActions = []apperr.NextAction{}
			}
		}
		d.byName[c.Name] = c
		d.checks = append(d.checks, c)
	}
}

func (d *diagnoser) blockedBy(needs []string) string {
	for _, n := range needs {
		if c, ok := d.byName[n]; ok && c.Verdict == "fail" {
			return n
		}
		if c, ok := d.byName[n]; ok && c.Verdict == "skip" && strings.HasPrefix(c.Summary, "not run because") {
			return n
		}
	}
	return ""
}

func (d *diagnoser) result(stores []string) diagnoseResult {
	res := diagnoseResult{Command: "diagnose", App: d.alias, Stores: stores, Deep: d.deep, Checks: d.checks, Summary: map[string]int{"pass": 0, "warn": 0, "fail": 0, "skip": 0}, MatchedError: d.matched}
	res.Verdict = "pass"
	for _, c := range d.checks {
		res.Summary[c.Verdict]++
		switch {
		case c.Verdict == "fail":
			res.Verdict = "fail"
		case c.Verdict == "warn" && res.Verdict == "pass":
			res.Verdict = "warn"
		}
	}
	res.LikelyCauses = d.rank()
	if res.Checks == nil {
		res.Checks = []diagnoseCheck{}
	}
	return res
}

// rank turns failing/warning checks into an ordered list of likely causes:
// fails outrank warnings; a cause that the journal also shows as an unresolved
// failure, or that the pasted --from-error text names, is boosted.
func (d *diagnoser) rank() []likelyCause {
	byKey := map[string]*likelyCause{}
	var order []string
	for _, c := range d.checks {
		if c.Verdict != "fail" && c.Verdict != "warn" {
			continue
		}
		text := c.cause
		if text == "" {
			text = c.Summary
		}
		key := c.ErrorCode + "|" + text
		lc := byKey[key]
		if lc == nil {
			lc = &likelyCause{Cause: text, ErrorCode: c.ErrorCode, Fix: c.Fix, NextActions: c.NextActions, Checks: []string{}, Corroborated: []string{}}
			byKey[key] = lc
			order = append(order, key)
		}
		lc.Checks = append(lc.Checks, c.Name)
		score := 40
		if c.Verdict == "fail" {
			score = 100
		}
		if score > lc.Score {
			lc.Score = score
		}
	}
	unresolved := d.unresolvedFailures()
	var out []likelyCause
	for _, k := range order {
		lc := byKey[k]
		if lc.ErrorCode != "" {
			if n := unresolved[lc.ErrorCode]; n > 0 {
				lc.Score += 30
				lc.Corroborated = append(lc.Corroborated, fmt.Sprintf("journal: %d unresolved %s failure(s)", n, lc.ErrorCode))
			}
			if d.matched != nil && d.matched.Code == lc.ErrorCode {
				lc.Score += 25
				lc.Corroborated = append(lc.Corroborated, "--from-error text matched this code")
			}
		}
		switch {
		case lc.Score >= 130:
			lc.Confidence = "high"
		case lc.Score >= 100:
			lc.Confidence = "medium"
		default:
			lc.Confidence = "low"
		}
		out = append(out, *lc)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	for i := range out {
		out[i].Rank = i + 1
	}
	if out == nil {
		out = []likelyCause{}
	}
	return out
}

func printDiagnose(res diagnoseResult) {
	fmt.Printf("appctl diagnose %s (%s)  verdict: %s\n", orDash(res.App), strings.Join(res.Stores, "+"), res.Verdict)
	fmt.Println(strings.Repeat("-", 60))
	for _, c := range res.Checks {
		code := ""
		if c.ErrorCode != "" {
			code = " [" + c.ErrorCode + "]"
		}
		fmt.Printf("  %-28s %-5s %s%s\n", c.Name, c.Verdict, c.Summary, code)
		if c.Fix != "" && c.Verdict != "pass" {
			fmt.Printf("  %-28s       fix: %s\n", "", c.Fix)
		}
	}
	fmt.Printf("\n%d pass, %d warn, %d fail, %d skip\n", res.Summary["pass"], res.Summary["warn"], res.Summary["fail"], res.Summary["skip"])
	if len(res.LikelyCauses) > 0 {
		fmt.Println("\nLikely causes (most likely first):")
		for _, lc := range res.LikelyCauses {
			fmt.Printf("  %d. [%s] %s\n     fix: %s\n", lc.Rank, lc.Confidence, lc.Cause, lc.Fix)
		}
	}
}

// ── helpers shared by the checks ────────────────────────────────────────

func okCheck(summary string, ev map[string]any) diagnoseCheck {
	return diagnoseCheck{Verdict: "pass", Summary: summary, Evidence: ev, NextActions: []apperr.NextAction{}}
}

func warnCheck(summary, cause, fix string, ev map[string]any, na ...apperr.NextAction) diagnoseCheck {
	return diagnoseCheck{Verdict: "warn", Summary: summary, cause: cause, Fix: fix, Evidence: ev, NextActions: orEmpty(na)}
}

func failCheck(summary, code, cause, fix string, ev map[string]any, na ...apperr.NextAction) diagnoseCheck {
	return diagnoseCheck{Verdict: "fail", Summary: summary, ErrorCode: code, cause: cause, Fix: fix, Evidence: ev, NextActions: orEmpty(na)}
}

func skipCheck(summary string) diagnoseCheck {
	return diagnoseCheck{Verdict: "skip", Summary: summary, NextActions: []apperr.NextAction{}}
}

func orEmpty(na []apperr.NextAction) []apperr.NextAction {
	if na == nil {
		return []apperr.NextAction{}
	}
	return na
}

func act(cmd, why string) apperr.NextAction { return apperr.NextAction{Command: cmd, Why: why} }

// fromErr classifies a store/tool error into a failing check that carries the
// catalog's code, hint and next actions.
func (d *diagnoser) fromErr(err error, store, what string) diagnoseCheck {
	e := apperr.Classify(err, store, map[string]string{"app": orDefault(d.alias, "<app>")})
	if store == "apple" {
		d.ascErrors = append(d.ascErrors, e)
	}
	ev := map[string]any{"error_code": e.Code, "category": string(e.Category), "message": oneLine(e.Message, 240)}
	if e.Upstream != nil {
		ev["http_status"] = e.Upstream.HTTPStatus
		if len(e.Upstream.APICodes) > 0 {
			ev["api_codes"] = e.Upstream.APICodes
		}
		if len(e.Upstream.Fields) > 0 {
			ev["fields"] = e.Upstream.Fields
		}
	}
	fix := e.Hint
	if fix == "" {
		fix = "Run `appctl errors " + e.Code + "`."
	}
	na := append([]apperr.NextAction{}, e.NextActions...)
	return diagnoseCheck{Verdict: "fail", Summary: what + ": " + oneLine(e.Message, 160), ErrorCode: e.Code, cause: apperr.Lookup(e.Code).Summary, Fix: fix, Evidence: ev, NextActions: na, NetworkCall: true}
}

func (d *diagnoser) ascClient() *asc.Client {
	d.ascCalls++
	return newASCClient()
}

func envState(name string) string {
	if os.Getenv(name) != "" {
		return "set"
	}
	return "default"
}

// loadJournal reads the journal once.
func (d *diagnoser) loadJournal() []journal.Record {
	if d.journalAll != nil || d.journalErr != nil {
		return d.journalAll
	}
	f := journal.Filter{}
	if d.haveApp {
		f.App = d.alias
	}
	res, err := journal.Query(f)
	if err != nil {
		d.journalErr = err
		return nil
	}
	d.journalAll = res.Records
	if d.journalAll == nil {
		d.journalAll = []journal.Record{}
	}
	return d.journalAll
}

// unresolvedFailures counts failed/refused (non dry-run) journal records per
// error code that no later successful record of the same command followed.
func (d *diagnoser) unresolvedFailures() map[string]int {
	out := map[string]int{}
	recs := d.loadJournal()
	for _, r := range recs { // newest first
		if r.ErrorCode == "" || r.Mode == "dry-run" || (r.Outcome != journal.OutcomeFailed && r.Outcome != journal.OutcomeRefused) {
			continue
		}
		if t := parseTS(r.TS); !t.IsZero() && d.now.Sub(t) > 30*24*time.Hour {
			continue
		}
		resolved := false
		for _, o := range recs {
			if o.Outcome == journal.OutcomeOK && o.Command == r.Command && o.Mode != "dry-run" && o.TS > r.TS {
				resolved = true
				break
			}
		}
		if !resolved {
			out[r.ErrorCode]++
		}
	}
	return out
}

// matchError runs the catalog match for --from-error and returns the set of
// checks worth running for the matched code (nil = run everything).
func (d *diagnoser) matchError(text string) map[string]bool {
	if text == "-" {
		raw, _ := readAllStdin()
		text = string(raw)
	}
	m := &diagnoseMatched{Query: trim(strings.TrimSpace(text), 500), NextActions: []apperr.NextAction{}, FocusChecks: []string{}}
	matches := apperr.Match(text)
	d.matched = m
	if len(matches) == 0 {
		warn("NO_CATALOG_MATCH", "the --from-error text matches no catalog entry; running every check")
		return nil
	}
	best := matches[0]
	m.Code, m.Category, m.Summary, m.Cause = best.Entry.Code, string(best.Entry.Category), best.Entry.Summary, best.Entry.Cause
	m.FixSteps, m.Fields = best.Entry.Fix, best.Fields
	for _, a := range best.Entry.NextActions {
		m.NextActions = append(m.NextActions, act(strings.ReplaceAll(a.Command, "<app>", orDefault(d.alias, "<app>")), a.Why))
	}
	for _, o := range matches[1:] {
		m.OtherCodes = append(m.OtherCodes, o.Entry.Code)
	}
	names, ok := focusChecks[best.Entry.Code]
	if !ok {
		switch best.Entry.Store {
		case "apple":
			names = []string{"credentials.asc_key_file", "credentials.asc_auth", "apple.app_record", "apple.versions", "apple.builds", "asc.agreements"}
		case "google":
			names = []string{"credentials.play_key_file", "credentials.play_auth", "play.access", "play.tracks"}
		default:
			return nil
		}
	}
	focus := map[string]bool{}
	for _, n := range names {
		focus[n] = true
		m.FocusChecks = append(m.FocusChecks, n)
	}
	// The checks depend on each other's data; include their prerequisites.
	for _, spec := range diagnoseChecks {
		if focus[spec.name] {
			for _, n := range spec.needs {
				if !focus[n] {
					focus[n] = true
					m.FocusChecks = append(m.FocusChecks, n)
				}
			}
		}
	}
	sort.Strings(m.FocusChecks)
	return focus
}

var focusChecks = map[string][]string{
	apperr.CodePlayWrongSigningKey:     {"signing.known_keys", "aab.bundle", "aab.signing", "journal.recent_failures"},
	apperr.CodePlayVersionCodeUsed:     {"play.access", "play.version_codes", "aab.bundle"},
	apperr.CodePlayRolloutInProgress:   {"play.access", "play.rollouts"},
	apperr.CodePlayNoRolloutToChange:   {"play.access", "play.rollouts"},
	apperr.CodePlayNothingToPromote:    {"play.access", "play.tracks"},
	apperr.CodePlayPackageNoAccess:     {"credentials.play_key_file", "credentials.play_auth", "play.access", "registry.consistency"},
	apperr.CodePlayPackageMismatch:     {"play.access", "registry.consistency", "aab.bundle"},
	apperr.CodePlayAuthFailed:          {"credentials.env", "credentials.play_key_file", "credentials.play_auth"},
	apperr.CodePlayDraftAppStatus:      {"play.access", "play.tracks"},
	apperr.CodeASCAuth401:              {"credentials.env", "credentials.asc_key_file", "credentials.asc_auth", "asc.agreements"},
	apperr.CodeASCAuth403:              {"credentials.asc_key_file", "credentials.asc_auth", "apple.app_record", "asc.agreements"},
	apperr.CodeASCAgreementRequired:    {"credentials.asc_auth", "apple.app_record", "asc.agreements"},
	apperr.CodeASCBuildNumberNotHigher: {"apple.app_record", "apple.builds", "ipa.metadata", "ipa.build_number"},
	apperr.CodeASCBuildInvalid:         {"apple.app_record", "apple.builds", "ipa.profile"},
	apperr.CodeASCBuildNotValid:        {"apple.app_record", "apple.builds"},
	apperr.CodeASCBuildProcessing:      {"apple.app_record", "apple.builds"},
	apperr.CodeASCMissingWhatsNew:      {"apple.app_record", "apple.versions", "apple.whats_new"},
	apperr.CodeASCReviewInProgress:     {"apple.app_record", "apple.versions", "apple.review_submissions"},
	apperr.CodeVersionNotEditable:      {"apple.app_record", "apple.versions", "apple.review_submissions"},
	apperr.CodeASCStateError:           {"apple.app_record", "apple.versions", "apple.review_submissions"},
	apperr.CodeASCCertLimit:            {"apple.certificates", "local.identities"},
	apperr.CodeIOSKeychainLocked:       {"local.keychain", "local.identities"},
	apperr.CodeIOSNoDistIdentity:       {"local.identities", "local.keychain", "apple.certificates"},
	apperr.CodeIOSProfileMismatch:      {"ipa.profile", "apple.profiles", "apple.certificates", "local.identities"},
	apperr.CodeAltoolAuthFailed:        {"credentials.asc_key_file", "credentials.asc_auth", "local.tools"},
	apperr.CodeAltoolNotFound:          {"local.tools"},
	apperr.CodeAppleNeedsMacOS:         {"local.tools"},
}
