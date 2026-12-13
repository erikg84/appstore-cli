package cmd

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/dallaslabs/appctl/core/publicdates"
	"github.com/spf13/cobra"
)

// Seams for tests: public pages and the clock.
var (
	historyAppleDate = publicdates.AppleRelease
	historyPlayDate  = publicdates.PlayUpdatedOn
	nowFn            = time.Now
)

// historyEvent is one thing that happened to the app, from any source.
type historyEvent struct {
	TS        string            `json:"ts,omitempty"`
	TSApprox  bool              `json:"ts_approximate,omitempty"`
	Source    string            `json:"source"` // apple | google | journal
	Store     string            `json:"store,omitempty"`
	Kind      string            `json:"kind"`
	Summary   string            `json:"summary"`
	Version   string            `json:"version,omitempty"`
	Build     string            `json:"build,omitempty"`
	IDs       map[string]string `json:"ids,omitempty"`
	Outcome   string            `json:"outcome,omitempty"`
	ErrorCode string            `json:"error_code,omitempty"`
}

type historySource struct {
	Name      string `json:"name"`   // apple | google | journal
	Status    string `json:"status"` // ok | failed | skipped
	Events    int    `json:"events"`
	ErrorCode string `json:"error_code,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

type historyRelease struct {
	Version    string `json:"version,omitempty"`
	Build      string `json:"build,omitempty"`
	Track      string `json:"track,omitempty"`
	Date       string `json:"date,omitempty"`
	DateSource string `json:"date_source,omitempty"`
	State      string `json:"state,omitempty"`
	Note       string `json:"note,omitempty"`
}

type historyInFlight struct {
	Version string `json:"version,omitempty"`
	Build   string `json:"build,omitempty"`
	Track   string `json:"track,omitempty"`
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
}

type historyFailure struct {
	TS          string              `json:"ts,omitempty"`
	Source      string              `json:"source"`
	Store       string              `json:"store,omitempty"`
	Kind        string              `json:"kind"`
	Summary     string              `json:"summary"`
	ErrorCode   string              `json:"error_code,omitempty"`
	NextActions []apperr.NextAction `json:"next_actions"`
}

type historyStoreSummary struct {
	LastRelease *historyRelease   `json:"last_release"`
	InFlight    []historyInFlight `json:"in_flight"`
	LastFailure *historyFailure   `json:"last_failure"`
}

type historySummary struct {
	Apple       *historyStoreSummary `json:"apple,omitempty"`
	Google      *historyStoreSummary `json:"google,omitempty"`
	LastFailure *historyFailure      `json:"last_failure"`
}

type historyResult struct {
	App      string          `json:"app"`
	Stores   []string        `json:"stores"`
	Include  []string        `json:"include"`
	Since    string          `json:"since,omitempty"`
	Order    string          `json:"order"`
	Total    int             `json:"total_events"`
	Shown    int             `json:"shown_events"`
	Sources  []historySource `json:"sources"`
	Summary  historySummary  `json:"summary"`
	Timeline []historyEvent  `json:"timeline"`
}

// appleInFlight are version states that are neither live nor retired.
var appleInFlight = map[string]bool{
	"PREPARE_FOR_SUBMISSION": true, "WAITING_FOR_REVIEW": true, "IN_REVIEW": true, "PENDING_DEVELOPER_RELEASE": true,
	"PENDING_APPLE_RELEASE": true, "PROCESSING_FOR_DISTRIBUTION": true, "PROCESSING_FOR_APP_STORE": true, "READY_FOR_REVIEW": true,
	"REJECTED": true, "METADATA_REJECTED": true, "DEVELOPER_REJECTED": true, "INVALID_BINARY": true, "ACCEPTED": true,
	"PENDING_CONTRACT": true, "WAITING_FOR_EXPORT_COMPLIANCE": true, "PREORDER_READY_FOR_SALE": true,
}

var appleRejected = map[string]bool{"REJECTED": true, "METADATA_REJECTED": true, "DEVELOPER_REJECTED": true, "INVALID_BINARY": true}

func newHistoryCmd() *cobra.Command {
	var since, storeFlag, include string
	var limit int
	cmd := &cobra.Command{
		Use:   "history <app>",
		Short: "Publishing history of an app: one merged timeline of store state and local journal",
		Long: `Researches what happened to an app's releases. ONE merged timeline, newest first,
from three sources (each independently optional, none ever aborts the others):

  apple    App Store Connect (read-only): every appStoreVersion (state, platform, release
           type, created date), builds (uploaded date, processing state, expired), review
           submissions and their items (submitted date; UNRESOLVED_ISSUES / REJECTED items),
           the phased release state, and the public live date.
  google   Google Play (read-only): current track releases (status, versionCodes, name,
           rollout fraction, whether release notes exist) and, via a short-lived edit that is
           always deleted, every uploaded bundle/versionCode; plus the public "Updated on" date.
  journal  appctl's own publish journal for this app (uploads, validations, submits,
           rollouts, failures with their error codes).

Event kinds: version_created, build_uploaded, build_processed, build_expired, submitted,
in_review, rejected, approved, canceled, released, rollout_changed, release_draft,
bundle_uploaded, upload_attempt, validation, version_deleted, error.
Stores do not timestamp every transition: events whose date had to be inferred carry
ts_approximate=true; Play releases and bundles have no timestamp and sort last.

result.summary answers the usual questions directly: the last successful release per
store (version, build/versionCode, date), what is currently in flight, and the most
recent failure with its error code and next_actions. A source that cannot be read
becomes a warning and the rest is still returned (exit 7 partial). Read-only.`,
		Example: `  appctl history venus
  appctl history venus --since 30d --store google -o json
  appctl history weekend-playbook --include local --limit 20`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("history"); err != nil {
				return die(err)
			}
			alias, app, err := resolveAppRef(args[0])
			if err != nil {
				return die(err)
			}
			stores, err := historyStores(storeFlag, app)
			if err != nil {
				return die(err)
			}
			inc, err := historyInclude(include)
			if err != nil {
				return die(err)
			}
			var sinceT time.Time
			if since != "" {
				if sinceT, err = journal.ParseSince(since, nowFn()); err != nil {
					return apperr.Usage("%s", err.Error())
				}
			}
			h := &historyBuilder{alias: alias, app: app, since: sinceT, now: nowFn()}
			res := historyResult{App: alias, Stores: stores, Include: inc, Since: since, Order: "newest_first", Sources: []historySource{}}
			wantApple, wantGoogle := contains(stores, "apple"), contains(stores, "google")
			if contains(inc, "remote") {
				if wantApple {
					res.Sources = append(res.Sources, h.apple())
				}
				if wantGoogle {
					res.Sources = append(res.Sources, h.google())
				}
			}
			if contains(inc, "local") {
				res.Sources = append(res.Sources, h.journal(stores))
			}
			h.finish(&res, limit)
			return render(res, func() { printHistory(res) })
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "Only events newer than this: 24h, 7d, 2w, 2026-12-01 or RFC3339 (undated Play events are kept)")
	cmd.Flags().StringVar(&storeFlag, "store", "all", "apple|ios, google|android|play or all")
	cmd.Flags().StringVar(&include, "include", "remote,local", "Sources: remote (the stores), local (the publish journal) or both")
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum timeline events returned (0 = all); the summary always covers everything")
	return cmd
}

func historyStores(flag string, app config.App) ([]string, error) {
	var want []string
	switch strings.ToLower(strings.TrimSpace(flag)) {
	case "", "all", "both":
		if app.ASCAppID != "" {
			want = append(want, "apple")
		}
		if app.PlayPackage != "" {
			want = append(want, "google")
		}
	default:
		s, err := normalizeReleaseStore(flag)
		if err != nil {
			return nil, err
		}
		want = []string{s}
	}
	if len(want) == 0 {
		return nil, apperr.Usage("the app has neither an App Store Connect id nor a Play package")
	}
	return want, nil
}

func historyInclude(v string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(v, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		switch p {
		case "":
		case "remote", "local":
			if !contains(out, p) {
				out = append(out, p)
			}
		default:
			return nil, apperr.Usage("invalid --include %q (expected remote, local or remote,local)", p)
		}
	}
	if len(out) == 0 {
		return nil, apperr.Usage("--include needs remote and/or local")
	}
	return out, nil
}

type historyBuilder struct {
	alias  string
	app    config.App
	since  time.Time
	now    time.Time
	events []historyEvent

	appleSum, googleSum historyStoreSummary
	appleOn, googleOn   bool
	failures            []historyFailure
}

func (h *historyBuilder) add(e historyEvent) { h.events = append(h.events, e) }

func (h *historyBuilder) failSource(name, store string, err error, what string) historySource {
	e := apperr.Classify(err, store, map[string]string{"app": h.alias})
	rowFailed(err, store, h.alias)
	return historySource{Name: name, Status: "failed", ErrorCode: e.Code, Detail: what + ": " + oneLine(e.Message, 160)}
}

// ── App Store Connect ───────────────────────────────────────────────────

func (h *historyBuilder) apple() historySource {
	src := historySource{Name: "apple", Status: "ok"}
	if h.app.ASCAppID == "" {
		src.Status, src.Detail = "skipped", "the app has no App Store Connect id"
		return src
	}
	h.appleOn = true
	h.appleSum = historyStoreSummary{InFlight: []historyInFlight{}}
	setStore("apple")
	client := newASCClient()
	before := len(h.events)

	versions, err := client.ListVersionDetails(h.app.ASCAppID)
	if err != nil {
		// Without versions nothing else on the Apple side is meaningful.
		return h.failSource("apple", "apple", err, "appStoreVersions")
	}
	rowOK()
	subs, subErr := client.ListReviewSubmissions(h.app.ASCAppID)
	builds, buildErr := client.ListBuildDetails(h.app.ASCAppID, 200)
	var problems []string
	if subErr != nil {
		problems = append(problems, h.failSource("apple", "apple", subErr, "reviewSubmissions").Detail)
	}
	if buildErr != nil {
		problems = append(problems, h.failSource("apple", "apple", buildErr, "builds").Detail)
	}

	versionByID := map[string]asc.VersionDetail{}
	for _, v := range versions {
		versionByID[v.ID] = v
	}
	rejectedVersions := map[string]bool{}

	for _, v := range versions {
		ids := map[string]string{"version_id": v.ID, "platform": v.Platform}
		extra := ""
		if v.ReleaseType != "" {
			extra = ", release type " + v.ReleaseType
		}
		h.add(historyEvent{TS: v.CreatedDate, Source: "apple", Store: "apple", Kind: "version_created", Version: v.VersionString, Outcome: v.State, IDs: ids,
			Summary: fmt.Sprintf("App Store version %s (%s) created%s; state now %s", v.VersionString, v.Platform, extra, v.State)})
	}
	for _, s := range subs {
		versionIDs := []string{}
		var rejected, approved bool
		var vs []string
		for _, it := range s.Items {
			if it.VersionID != "" {
				versionIDs = append(versionIDs, it.VersionID)
				if v, ok := versionByID[it.VersionID]; ok {
					vs = append(vs, v.VersionString)
				}
			}
			switch it.State {
			case "REJECTED":
				rejected = true
				rejectedVersions[it.VersionID] = true
			case "APPROVED":
				approved = true
			}
		}
		ids := map[string]string{"review_submission_id": s.ID, "platform": s.Platform}
		if len(versionIDs) > 0 {
			ids["version_ids"] = strings.Join(versionIDs, ",")
		}
		ver := strings.Join(vs, ",")
		h.add(historyEvent{TS: s.SubmittedDate, Source: "apple", Store: "apple", Kind: "submitted", Version: ver, Outcome: s.State, IDs: ids,
			Summary: fmt.Sprintf("review submission %s for %s submitted; state %s", s.ID, orDash(ver), s.State)})
		switch {
		case rejected || s.State == "UNRESOLVED_ISSUES":
			for _, id := range versionIDs {
				rejectedVersions[id] = true
			}
			h.add(historyEvent{TS: s.SubmittedDate, TSApprox: true, Source: "apple", Store: "apple", Kind: "rejected", Version: ver, Outcome: "rejected", IDs: ids,
				Summary: fmt.Sprintf("review of %s has unresolved issues (submission %s %s); reasons are in App Store Connect Resolution Center (the API does not expose them)", orDash(ver), s.ID, s.State)})
		case s.State == "IN_REVIEW":
			h.add(historyEvent{TS: s.SubmittedDate, TSApprox: true, Source: "apple", Store: "apple", Kind: "in_review", Version: ver, Outcome: "in_review", IDs: ids,
				Summary: fmt.Sprintf("%s is in review (submission %s)", orDash(ver), s.ID)})
		case approved || s.State == "COMPLETE":
			h.add(historyEvent{TS: s.SubmittedDate, TSApprox: true, Source: "apple", Store: "apple", Kind: "approved", Version: ver, Outcome: "approved", IDs: ids,
				Summary: fmt.Sprintf("%s passed review (submission %s %s)", orDash(ver), s.ID, s.State)})
		case s.State == "CANCELING" || s.State == "CANCELED":
			h.add(historyEvent{TS: s.SubmittedDate, TSApprox: true, Source: "apple", Store: "apple", Kind: "canceled", Version: ver, Outcome: strings.ToLower(s.State), IDs: ids,
				Summary: fmt.Sprintf("review submission %s for %s was canceled", s.ID, orDash(ver))})
		}
	}
	for _, v := range versions {
		if appleRejected[v.State] && !rejectedVersions[v.ID] {
			h.add(historyEvent{TS: v.CreatedDate, TSApprox: true, Source: "apple", Store: "apple", Kind: "rejected", Version: v.VersionString, Outcome: strings.ToLower(v.State),
				IDs:     map[string]string{"version_id": v.ID},
				Summary: fmt.Sprintf("version %s is %s", v.VersionString, v.State)})
		}
	}
	for _, b := range builds {
		ids := map[string]string{"build_id": b.ID}
		h.add(historyEvent{TS: b.UploadedDate, Source: "apple", Store: "apple", Kind: "build_uploaded", Version: b.Version, Build: b.Number, Outcome: b.ProcessingState, IDs: ids,
			Summary: fmt.Sprintf("build %s (%s) uploaded; processing %s", b.Number, orDash(b.Version), orDash(b.ProcessingState))})
		if b.ProcessingState != "" && b.ProcessingState != "PROCESSING" {
			h.add(historyEvent{TS: b.UploadedDate, TSApprox: true, Source: "apple", Store: "apple", Kind: "build_processed", Version: b.Version, Build: b.Number, Outcome: b.ProcessingState, IDs: ids,
				Summary: fmt.Sprintf("build %s (%s) finished processing: %s", b.Number, orDash(b.Version), b.ProcessingState)})
		}
		if b.Expired {
			h.add(historyEvent{Source: "apple", Store: "apple", Kind: "build_expired", Version: b.Version, Build: b.Number, Outcome: "expired", IDs: ids,
				Summary: fmt.Sprintf("build %s (%s) has expired and can no longer be submitted", b.Number, orDash(b.Version))})
		}
	}

	// Live version, in-flight versions, phased release.
	var live *asc.VersionDetail
	phasedCalls := 0
	for i := range versions {
		v := versions[i]
		switch {
		case v.State == "READY_FOR_SALE" && live == nil:
			live = &versions[i]
		case appleInFlight[v.State]:
			inf := historyInFlight{Version: v.VersionString, State: v.State}
			if b, err := client.VersionBuild(v.ID); err == nil && b != nil {
				inf.Build = b.Number
			}
			if appleRejected[v.State] {
				inf.Detail = "rejected: see App Store Connect Resolution Center; run `appctl diagnose " + h.alias + " --store apple`"
				h.noteFailure(historyFailure{TS: v.CreatedDate, Source: "apple", Store: "apple", Kind: "rejected",
					Summary:     fmt.Sprintf("version %s is %s", v.VersionString, v.State),
					NextActions: []apperr.NextAction{{Command: "appctl capabilities --playbook rejected-app", Why: "ordered steps for a rejected App Store version"}, {Command: "appctl diagnose " + h.alias + " --store apple", Why: "version/build/submission blockers"}}})
			}
			h.appleSum.InFlight = append(h.appleSum.InFlight, inf)
			if phasedCalls < 2 && v.State != "PREPARE_FOR_SUBMISSION" {
				h.phased(client, v)
				phasedCalls++
			}
		}
	}
	for _, s := range subs {
		if s.State == "UNRESOLVED_ISSUES" {
			ver := ""
			for _, it := range s.Items {
				if v, ok := versionByID[it.VersionID]; ok {
					ver = v.VersionString
				}
			}
			h.noteFailure(historyFailure{TS: s.SubmittedDate, Source: "apple", Store: "apple", Kind: "rejected",
				Summary:     fmt.Sprintf("review submission %s for %s has unresolved issues", s.ID, orDash(ver)),
				NextActions: []apperr.NextAction{{Command: "appctl capabilities --playbook rejected-app", Why: "ordered steps for a rejected App Store version"}}})
		}
	}
	if live != nil {
		rel := &historyRelease{Version: live.VersionString, State: live.State}
		if b, err := client.VersionBuild(live.ID); err == nil && b != nil {
			rel.Build = b.Number
		}
		if liveVersion, released, err := historyAppleDate(h.app.ASCAppID, "us"); err != nil {
			rel.Note = "release date unavailable: " + oneLine(err.Error(), 100)
			warn("HISTORY_APPLE_DATE_UNAVAILABLE", "public App Store release date unavailable: "+oneLine(err.Error(), 100))
		} else if liveVersion != live.VersionString {
			rel.Note = fmt.Sprintf("public lookup serves %s, not %s; date withheld", liveVersion, live.VersionString)
		} else {
			rel.Date, rel.DateSource = datePart(released), "apple-public-lookup"
			h.add(historyEvent{TS: released, Source: "apple", Store: "apple", Kind: "released", Version: live.VersionString, Build: rel.Build, Outcome: "live",
				IDs:     map[string]string{"version_id": live.ID},
				Summary: fmt.Sprintf("version %s is live on the App Store (public release date)", live.VersionString)})
		}
		if live != nil && phasedCalls < 3 {
			h.phased(client, *live)
		}
		h.appleSum.LastRelease = rel
	}

	src.Events = len(h.events) - before
	if len(problems) > 0 {
		src.Status, src.Detail = "partial", strings.Join(problems, "; ")
	}
	return src
}

func (h *historyBuilder) phased(client *asc.Client, v asc.VersionDetail) {
	p, err := client.PhasedRelease(v.ID)
	if err != nil {
		// A version that never used phased release answers 404 on some days; warn only.
		warn("HISTORY_PHASED_RELEASE_UNAVAILABLE", fmt.Sprintf("phased release of %s: %s", v.VersionString, oneLine(err.Error(), 120)))
		return
	}
	if p == nil {
		return
	}
	h.add(historyEvent{TS: p.StartDate, TSApprox: p.StartDate == "", Source: "apple", Store: "apple", Kind: "rollout_changed", Version: v.VersionString, Outcome: strings.ToLower(p.State),
		IDs:     map[string]string{"version_id": v.ID},
		Summary: fmt.Sprintf("phased release of %s is %s (day %d)", v.VersionString, p.State, p.CurrentDay)})
}

// ── Google Play ─────────────────────────────────────────────────────────

func (h *historyBuilder) google() historySource {
	src := historySource{Name: "google", Status: "ok"}
	if h.app.PlayPackage == "" {
		src.Status, src.Detail = "skipped", "the app has no Google Play package"
		return src
	}
	h.googleOn = true
	h.googleSum = historyStoreSummary{InFlight: []historyInFlight{}}
	setStore("google")
	client, err := newPlayClient()
	if err != nil {
		return h.failSource("google", "google", err, "Play client")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	ph, err := client.ReadHistory(ctx, h.app.PlayPackage)
	if err != nil {
		return h.failSource("google", "google", err, "Play edit")
	}
	rowOK()
	before := len(h.events)

	liveDate := ""
	if d, err := historyPlayDate(h.app.PlayPackage); err != nil {
		warn("HISTORY_PLAY_DATE_UNAVAILABLE", "public Play 'Updated on' date unavailable: "+oneLine(err.Error(), 100))
	} else {
		liveDate = d
	}
	// The newest completed production release is the live one.
	var live *play.ReleaseInfo
	for i := range ph.Releases {
		r := ph.Releases[i]
		if r.Track == "production" && r.Status == "completed" && (live == nil || maxCode(r.VersionCodes) > maxCode(live.VersionCodes)) {
			live = &ph.Releases[i]
		}
	}
	for i := range ph.Releases {
		r := ph.Releases[i]
		codes := codesString(r.VersionCodes)
		ids := map[string]string{"track": r.Track, "version_codes": codes}
		notes := "no release notes"
		if r.HasNotes {
			notes = "release notes in " + strings.Join(r.NotesLangs, ",")
		}
		switch r.Status {
		case "inProgress", "halted":
			pct := ""
			if r.UserFraction != nil {
				pct = fmt.Sprintf(" at %.1f%%", *r.UserFraction*100)
			}
			h.add(historyEvent{Source: "google", Store: "google", Kind: "rollout_changed", Version: r.Name, Build: codes, Outcome: r.Status, IDs: ids,
				Summary: fmt.Sprintf("%s release %s (versionCode %s) is %s%s; %s", r.Track, orDash(r.Name), codes, r.Status, pct, notes)})
			h.googleSum.InFlight = append(h.googleSum.InFlight, historyInFlight{Version: r.Name, Build: codes, Track: r.Track, State: r.Status, Detail: strings.TrimSpace(pct)})
		case "draft":
			h.add(historyEvent{Source: "google", Store: "google", Kind: "release_draft", Version: r.Name, Build: codes, Outcome: "draft", IDs: ids,
				Summary: fmt.Sprintf("%s has a draft release %s (versionCode %s); %s", r.Track, orDash(r.Name), codes, notes)})
			h.googleSum.InFlight = append(h.googleSum.InFlight, historyInFlight{Version: r.Name, Build: codes, Track: r.Track, State: "draft"})
		default:
			ev := historyEvent{Source: "google", Store: "google", Kind: "released", Version: r.Name, Build: codes, Outcome: r.Status, IDs: ids,
				Summary: fmt.Sprintf("%s release %s (versionCode %s) is %s; %s", r.Track, orDash(r.Name), codes, r.Status, notes)}
			if live != nil && live == &ph.Releases[i] && liveDate != "" {
				ev.TS, ev.TSApprox = liveDate+"T00:00:00Z", true
				ev.Summary += "; date is the public 'Updated on' date"
			}
			h.add(ev)
		}
	}
	if live != nil {
		rel := &historyRelease{Version: live.Name, Build: codesString(live.VersionCodes), Track: "production", State: live.Status}
		if liveDate != "" {
			rel.Date, rel.DateSource = liveDate, "play-public-page"
		}
		h.googleSum.LastRelease = rel
	}
	for _, b := range ph.Bundles {
		h.add(historyEvent{Source: "google", Store: "google", Kind: "bundle_uploaded", Build: fmt.Sprint(b.VersionCode), Outcome: "uploaded",
			IDs:     map[string]string{"version_code": fmt.Sprint(b.VersionCode), "bundle_sha1": b.SHA1},
			Summary: fmt.Sprintf("bundle with versionCode %d is stored in Play (upload time is not exposed by the API)", b.VersionCode)})
	}
	src.Events = len(h.events) - before
	if ph.BundlesErr != nil {
		s := h.failSource("google", "google", ph.BundlesErr, "bundles.list")
		src.Status, src.Detail, src.ErrorCode = "partial", s.Detail, s.ErrorCode
	}
	return src
}

func maxCode(codes []int64) int64 {
	var m int64
	for _, c := range codes {
		if c > m {
			m = c
		}
	}
	return m
}

func codesString(codes []int64) string {
	parts := make([]string, len(codes))
	for i, c := range codes {
		parts[i] = fmt.Sprint(c)
	}
	return strings.Join(parts, ",")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ── journal ─────────────────────────────────────────────────────────────

func (h *historyBuilder) journal(stores []string) historySource {
	src := historySource{Name: "journal", Status: "ok"}
	res, err := journal.Query(journal.Filter{App: h.alias, Since: h.since})
	if err != nil {
		e := apperr.Wrap(apperr.CodeJournalUnavailable, err)
		rowFailed(e, "", h.alias)
		return historySource{Name: "journal", Status: "failed", ErrorCode: e.Code, Detail: oneLine(e.Message, 160)}
	}
	rowOK()
	if res.Skipped > 0 {
		warn("JOURNAL_LINES_SKIPPED", fmt.Sprintf("%d unparseable journal line(s) were skipped", res.Skipped))
	}
	for _, r := range res.Records {
		store := journal.CanonStore(r.Store)
		if store != "" && !contains(stores, store) {
			continue
		}
		ev := journalEvent(r)
		h.add(ev)
		src.Events++
		if (r.Outcome == journal.OutcomeFailed || r.Outcome == journal.OutcomeRefused) && r.Mode != "dry-run" {
			na := []apperr.NextAction{}
			if e := apperr.Lookup(r.ErrorCode); e != nil {
				for _, a := range e.NextActions {
					na = append(na, apperr.NextAction{Command: strings.ReplaceAll(a.Command, "<app>", h.alias), Why: a.Why})
				}
				na = append([]apperr.NextAction{{Command: "appctl errors " + e.Code, Why: "cause, confirmation and fix for this code"}}, na...)
			}
			h.noteFailure(historyFailure{TS: r.TS, Source: "journal", Store: store, Kind: "error", ErrorCode: r.ErrorCode, NextActions: na,
				Summary: fmt.Sprintf("%s %s failed: %s", r.Command, r.Mode, oneLine(r.ErrorMessage, 200))})
		}
	}
	return src
}

func journalEvent(r journal.Record) historyEvent {
	ids := map[string]string{"run_id": r.RunID}
	if u := r.Upstream; u != nil {
		if u.PlayEditID != "" {
			ids["play_edit_id"] = u.PlayEditID
		}
		if len(u.VersionCodes) > 0 {
			ids["version_codes"] = codesString(u.VersionCodes)
		}
		if u.Track != "" {
			ids["track"] = u.Track
		}
		if u.ASCVersionID != "" {
			ids["asc_version_id"] = u.ASCVersionID
		}
		if u.ASCBuildID != "" {
			ids["asc_build_id"] = u.ASCBuildID
		}
		if u.ReviewSubmissionID != "" {
			ids["review_submission_id"] = u.ReviewSubmissionID
		}
	}
	ev := historyEvent{TS: r.TS, Source: "journal", Store: journal.CanonStore(r.Store), Outcome: r.Outcome, ErrorCode: r.ErrorCode, IDs: ids}
	if a := r.Artifact; a != nil {
		ev.Version = a.VersionName
		if a.VersionCode != 0 {
			ev.Build = fmt.Sprint(a.VersionCode)
		} else {
			ev.Build = a.BuildVersion
		}
		if a.SignerSHA1 != "" {
			ids["signer_sha1"] = a.SignerSHA1
		}
	}
	label := fmt.Sprintf("%s [%s]", r.Command, r.Mode)
	switch {
	case r.Outcome == journal.OutcomeFailed || r.Outcome == journal.OutcomeRefused:
		ev.Kind = "error"
		ev.Summary = fmt.Sprintf("%s %s: %s", label, r.Outcome, oneLine(r.ErrorMessage, 160))
		return ev
	case r.Command == "upload" && r.Mode == "applied":
		ev.Kind = "upload_attempt"
	case r.Command == "upload", r.Mode == "dry-run", r.Mode == "validate" && r.Command != "builds wait":
		ev.Kind = "validation"
	case r.Command == "submit":
		ev.Kind = "submitted"
	case r.Command == "promote", strings.HasPrefix(r.Command, "rollout"):
		ev.Kind = "rollout_changed"
	case r.Command == "builds wait":
		ev.Kind = "build_processed"
	case r.Command == "versions delete":
		ev.Kind = "version_deleted"
	default:
		ev.Kind = "validation"
	}
	ev.Summary = fmt.Sprintf("%s %s", label, r.Outcome)
	if len(ids) > 1 {
		ev.Summary += " (see ids)"
	}
	return ev
}

// ── merge ───────────────────────────────────────────────────────────────

func (h *historyBuilder) noteFailure(f historyFailure) {
	if f.NextActions == nil {
		f.NextActions = []apperr.NextAction{}
	}
	h.failures = append(h.failures, f)
}

func (h *historyBuilder) finish(res *historyResult, limit int) {
	var kept []historyEvent
	for _, e := range h.events {
		if !h.since.IsZero() && e.TS != "" {
			if t, err := time.Parse(time.RFC3339Nano, e.TS); err == nil && t.Before(h.since) {
				continue
			}
		}
		kept = append(kept, e)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		if (a.TS == "") != (b.TS == "") {
			return a.TS != "" // undated last
		}
		ta, tb := parseTS(a.TS), parseTS(b.TS)
		return ta.After(tb)
	})
	res.Total = len(kept)
	if limit > 0 && len(kept) > limit {
		kept = kept[:limit]
	}
	if kept == nil {
		kept = []historyEvent{}
	}
	res.Timeline, res.Shown = kept, len(kept)

	// Most recent failure overall, then per store.
	sort.SliceStable(h.failures, func(i, j int) bool { return parseTS(h.failures[i].TS).After(parseTS(h.failures[j].TS)) })
	pick := func(store string) *historyFailure {
		for i := range h.failures {
			if store == "" || h.failures[i].Store == store {
				f := h.failures[i]
				return &f
			}
		}
		return nil
	}
	res.Summary.LastFailure = pick("")
	if h.appleOn {
		s := h.appleSum
		s.LastFailure = pick("apple")
		res.Summary.Apple = &s
	}
	if h.googleOn {
		s := h.googleSum
		s.LastFailure = pick("google")
		res.Summary.Google = &s
	}
}

func parseTS(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func printHistory(res historyResult) {
	fmt.Printf("History of %s (%s), newest first; %d of %d events\n", res.App, strings.Join(res.Stores, "+"), res.Shown, res.Total)
	for _, s := range res.Sources {
		fmt.Printf("  source %-8s %-8s %3d events %s\n", s.Name, s.Status, s.Events, s.Detail)
	}
	fmt.Println()
	if !noHeader {
		fmt.Printf("%-21s %-8s %-16s %-10s %-8s %s\n", "TIME (UTC)", "SOURCE", "KIND", "VERSION", "BUILD", "SUMMARY")
	}
	for _, e := range res.Timeline {
		ts := trim(e.TS, 20)
		if e.TSApprox {
			ts = "~" + ts
		}
		fmt.Printf("%-21s %-8s %-16s %-10s %-8s %s\n", ts, e.Source, e.Kind, trim(e.Version, 10), trim(e.Build, 8), e.Summary)
	}
	for _, p := range []struct {
		n string
		s *historyStoreSummary
	}{{"apple", res.Summary.Apple}, {"google", res.Summary.Google}} {
		if p.s == nil {
			continue
		}
		fmt.Printf("\n%s: ", p.n)
		if r := p.s.LastRelease; r != nil {
			fmt.Printf("last release %s build %s on %s; ", orDash(r.Version), orDash(r.Build), orDash(r.Date))
		} else {
			fmt.Print("no live release found; ")
		}
		fmt.Printf("%d in flight", len(p.s.InFlight))
	}
	if f := res.Summary.LastFailure; f != nil {
		fmt.Printf("\n\nlast failure: %s %s %s\n  next: ", orDash(f.TS), f.ErrorCode, f.Summary)
		if len(f.NextActions) > 0 {
			fmt.Print(f.NextActions[0].Command)
		}
	}
	fmt.Println()
}
