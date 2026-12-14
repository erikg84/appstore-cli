package cmd

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/store"
	"github.com/spf13/cobra"
	"google.golang.org/api/googleapi"
)

// Reply length limits. Google documents 350 characters. Apple does not state
// the limit in the API reference; appctl enforces a conservative local limit
// and Apple's server remains authoritative (its error maps to the same code).
const (
	playReplyLimit  = 350
	appleReplyLimit = 5970
)

const playReviewsWindowNote = "Google Play's reviews API returns only reviews from roughly the last 7 days, so this list is incomplete for older Play reviews; read or reply to older ones in the Play Console web UI (your app > Quality > Ratings and reviews > Reviews). appctl does not automate the browser."

const resolutionCenterNote = "App Review (Resolution Center) messages and rejection replies are NOT available in the public App Store Connect API: appctl cannot read or answer them (see `appctl errors ASC_RESOLUTION_CENTER_NOT_AVAILABLE`). Customer reviews on the store page are supported."

type reviewListOpts struct {
	target     reviewTarget
	store      string
	limit      int
	unanswered bool
	rating     int
	since      string
	territory  string
}

func addReviewListFlags(cmd *cobra.Command, o *reviewListOpts) {
	addReviewTargetFlags(cmd, &o.target)
	cmd.Flags().StringVar(&o.store, "store", "both", storeUsage("both"))
	cmd.Flags().IntVar(&o.limit, "limit", 0, "Maximum number of reviews to show (0 = all)")
	cmd.Flags().BoolVar(&o.unanswered, "unanswered", false, "Only reviews without a developer response")
	cmd.Flags().IntVar(&o.rating, "rating", 0, "Only reviews with exactly this star rating (1-5)")
	cmd.Flags().StringVar(&o.since, "since", "", "Only reviews newer than this (e.g. 7d, 2026-11-01)")
	cmd.Flags().StringVar(&o.territory, "territory", "", "App Store only: storefront, ISO alpha-3 (USA, GBR, ...)")
}

// reviewTarget selects an app by store id instead of a registry alias, so reviews of legacy apps that
// appctl's registry does not know (an old Play package, an ASC app id) can be read. Read-only commands only.
type reviewTarget struct {
	pkg      string
	appID    string
	bundleID string
}

const reviewTargetNote = "Instead of <app>, a legacy app that is not in appctl's registry can be named by store id: --package (Google Play) and/or --app-id or --bundle-id (App Store). <app> and these flags are mutually exclusive."

func addReviewTargetFlags(cmd *cobra.Command, t *reviewTarget) {
	cmd.Flags().StringVar(&t.pkg, "package", "", "Google Play package of an app not in the registry (instead of <app>)")
	cmd.Flags().StringVar(&t.appID, "app-id", "", "App Store Connect numeric app id of an app not in the registry (instead of <app>)")
	cmd.Flags().StringVar(&t.bundleID, "bundle-id", "", "App Store bundle id of an app not in the registry, resolved to its ASC app id (instead of <app>)")
}

var (
	playPackageRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
	ascAppIDRe    = regexp.MustCompile(`^[0-9]+$`)
	bundleIDRe    = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
)

func (t reviewTarget) set() bool { return t.pkg != "" || t.appID != "" || t.bundleID != "" }

// label names the target in the envelope and in messages: the ids given, joined.
func (t reviewTarget) label() string {
	var parts []string
	for _, s := range []string{t.pkg, t.appID, t.bundleID} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ",")
}

// validate checks the alias/flag exclusivity and the id formats. Nothing is sent to a store.
func (t reviewTarget) validate(args []string) error {
	switch {
	case len(args) > 0 && t.set():
		return apperr.Usage("pass either an app alias or --package/--app-id/--bundle-id, not both")
	case len(args) == 0 && !t.set():
		return apperr.Usage("pass an app alias (see `appctl apps`) or, for an app not in the registry, --package and/or --app-id/--bundle-id")
	case len(args) > 1:
		return apperr.Usage("pass one app alias")
	case t.appID != "" && t.bundleID != "":
		return apperr.Usage("--app-id and --bundle-id both name the App Store app; pass one")
	case t.pkg != "" && !playPackageRe.MatchString(t.pkg):
		return apperr.Usage("--package %q is not a Play package name (e.g. com.example.app)", t.pkg)
	case t.appID != "" && !ascAppIDRe.MatchString(t.appID):
		return apperr.Usage("--app-id %q is not a numeric App Store Connect app id", t.appID)
	case t.bundleID != "" && !bundleIDRe.MatchString(t.bundleID):
		return apperr.Usage("--bundle-id %q is not a bundle id (e.g. com.example.app)", t.bundleID)
	}
	return nil
}

// app builds the unregistered app the flags describe and notes when an id belongs to a registered alias.
func (t reviewTarget) app() config.App {
	app := config.App{Name: t.label(), PlayPackage: t.pkg, ASCAppID: t.appID}
	for alias, a := range config.Apps {
		if (t.pkg != "" && a.PlayPackage == t.pkg) || (t.appID != "" && a.ASCAppID == t.appID) {
			note(fmt.Sprintf("%s is registered as alias %q; `appctl reviews list %s` is equivalent", t.label(), alias, alias))
			break
		}
	}
	setApp(t.label())
	return app
}

// resolveBundleID fills ASCAppID from --bundle-id (one read-only ASC call).
func (t reviewTarget) resolveBundleID(app *config.App) error {
	if t.bundleID == "" || app.ASCAppID != "" {
		return nil
	}
	info, err := newASCClient().FindAppByBundleID(t.bundleID)
	if err != nil {
		return err
	}
	if info == nil {
		return apperr.Newf(apperr.CodeUnknownApp, "no App Store Connect app has bundle id %q in this account", t.bundleID)
	}
	app.ASCAppID = info.ID
	return nil
}

// storeForTarget narrows --store to the stores the flags name: the default "both" with only --package
// lists Google Play, with only --app-id/--bundle-id the App Store; asking for a store with no id is an error.
func (t reviewTarget) storeForTarget(storeName string) (string, error) {
	hasIOS, hasPlay := t.appID != "" || t.bundleID != "", t.pkg != ""
	switch {
	case wantsIOS(storeName) && !hasIOS && storeName != "both":
		return "", apperr.Newf(apperr.CodeNoASCID, "--store %s needs --app-id or --bundle-id for an app not in the registry", storeName)
	case wantsAndroid(storeName) && !hasPlay && storeName != "both":
		return "", apperr.Newf(apperr.CodeNoPlayPackage, "--store %s needs --package for an app not in the registry", storeName)
	case storeName == "both" && !hasIOS:
		return "android", nil
	case storeName == "both" && !hasPlay:
		return "ios", nil
	}
	return storeName, nil
}

func newReviewsCmd() *cobra.Command {
	o := &reviewListOpts{}
	cmd := &cobra.Command{
		Use:   "reviews <app>",
		Short: "List and answer customer reviews (App Store and Google Play)",
		Long: `List customer reviews, and reply to them.

  appctl reviews <app>                    same as: appctl reviews list <app>
  appctl reviews list <app> [--unanswered --rating 1 --since 7d --territory USA]
  appctl reviews list --package com.example.legacy        app not in the registry (also --app-id / --bundle-id)
  appctl reviews reply <app> --review ID --text "..." [--store apple|google] [--replace] [--yes]
  appctl reviews reply-status <app> --review ID   (also --package / --app-id / --bundle-id)

` + reviewTargetNote + ` Reply stays alias-only.

Each review shows its id, rating, title, body, reviewer, date and whether the developer
already responded. ` + resolutionCenterNote + `

GOOGLE PLAY WINDOW: ` + playReviewsWindowNote + ` The warning PLAY_REVIEWS_7_DAY_WINDOW is added to every listing that includes Google Play.

RESULT SHAPE: with -o json, result is a bare JSON array of reviews (kept for compatibility), unlike the object-shaped results of other
commands; count it with length, unanswered ones have hasResponse=false.`,
		Example: `  appctl reviews venus --unanswered --rating 1
  appctl reviews list venus --since 7d -o json
  appctl reviews list --package com.example.legacy -o json
  appctl reviews reply venus --review 00000000-0000 --text "Thanks, fixed in 2.1" --yes`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runReviewsList(args, o) },
	}
	addReviewListFlags(cmd, o)
	lo := &reviewListOpts{}
	list := &cobra.Command{
		Use:   "list [<app> | --package PKG | --app-id ID | --bundle-id BUNDLE]",
		Short: "List reviews with ids and response state, filtered",
		Long:  "List reviews of a registered app, or of a legacy app by store id. " + reviewTargetNote,
		Args:  cobra.ArbitraryArgs,
		RunE:  func(cmd *cobra.Command, args []string) error { return runReviewsList(args, lo) },
	}
	addReviewListFlags(list, lo)
	cmd.AddCommand(list, newReviewsReply(), newReviewsReplyStatus())
	return cmd
}

func runReviewsList(args []string, o *reviewListOpts) error {
	if err := o.target.validate(args); err != nil {
		return die(err)
	}
	storeName, err := normalizeStore(o.store)
	if err != nil {
		return die(err)
	}
	byID := o.target.set()
	appRef := ""
	if !byID {
		appRef = args[0]
	} else {
		if err := noServer("reviews list --package/--app-id/--bundle-id"); err != nil {
			return die(err)
		}
		if storeName, err = o.target.storeForTarget(storeName); err != nil {
			return die(err)
		}
	}
	if o.rating < 0 || o.rating > 5 {
		return die(apperr.Usage("--rating must be 1-5"))
	}
	var since time.Time
	if o.since != "" {
		since, err = journal.ParseSince(o.since, nowFn())
		if err != nil {
			return die(apperr.Usage("%v", err))
		}
	}
	var reviews []store.Review
	askedPlay := false
	if serverAddr != "" {
		askedPlay = wantsAndroid(storeName)
		query := url.Values{}
		query.Set("store", storeName)
		if err := fetchServerJSON("/api/v1/apps/"+appRef+"/reviews", query, &reviews); err != nil {
			return die(err)
		}
	} else {
		var app config.App
		if byID {
			app = o.target.app()
			if wantsIOS(storeName) {
				if err := o.target.resolveBundleID(&app); err != nil {
					return die(err)
				}
			}
		} else if app, err = appByAlias(appRef); err != nil {
			return die(err)
		}
		if wantsIOS(storeName) {
			ios, err := newASCClient().ListReviewDetails(app.ASCAppID, asc.ReviewQuery{Rating: o.rating, Territory: strings.ToUpper(o.territory)})
			if err != nil {
				return die(err)
			}
			reviews = append(reviews, ios...)
		}
		if wantsAndroid(storeName) {
			switch {
			case app.PlayPackage == "":
				if storeName == "android" {
					return die(apperr.Newf(apperr.CodeNoPlayPackage, "app %q has no Google Play package", orDefault(appRef, o.target.label())))
				}
			case o.territory != "" && storeName == "both":
				warn("REVIEWS_TERRITORY_APPLE_ONLY", "--territory applies to the App Store only; Google Play reviews were skipped")
			default:
				askedPlay = true
				client, err := newPlayClient()
				if err != nil {
					return die(err)
				}
				pr, err := client.ListReviews(app.PlayPackage)
				if err != nil {
					return die(err)
				}
				reviews = append(reviews, pr...)
			}
		}
	}
	if askedPlay {
		warnNext("PLAY_REVIEWS_7_DAY_WINDOW", playReviewsWindowNote,
			apperr.NextAction{Command: "appctl help reviews", Why: "the Play Console web UI (Quality > Ratings and reviews) is the only way to see or reply to Play reviews older than ~7 days"})
	}
	var out []store.Review
	for _, r := range reviews {
		if o.unanswered && r.HasResponse {
			continue
		}
		if o.rating > 0 && r.Rating != o.rating {
			continue
		}
		if o.territory != "" && r.Store == "ios" && !strings.EqualFold(r.Territory, o.territory) {
			continue
		}
		if !since.IsZero() {
			if t := parseTS(r.Date); !t.IsZero() && t.Before(since) {
				continue
			}
		}
		out = append(out, r)
	}
	if out == nil {
		out = []store.Review{}
	}
	if o.limit > 0 && o.limit < len(out) {
		out = out[:o.limit]
	}
	return render(out, func() {
		if !noHeader {
			fmt.Printf("%-8s %-6s %-6s %-11s %-16s %-18s %-24s %s\n", "STORE", "RATING", "REPLY", "DATE", "REVIEWER", "ID", "TITLE", "BODY")
		}
		for _, r := range out {
			reply := "-"
			if r.HasResponse {
				reply = "yes"
			}
			fmt.Printf("%-8s %-6d %-6s %-11s %-16s %-18s %-24s %s\n", r.Store, r.Rating, reply, datePart(r.Date), trim(r.ReviewerName, 16), trim(r.ID, 18), trim(r.Title, 24), trim(r.Body, 50))
		}
	})
}

// ── reply ───────────────────────────────────────────────────────────────

type reviewResponseInfo struct {
	ID    string `json:"id,omitempty"`
	Body  string `json:"body,omitempty"`
	State string `json:"state,omitempty"`
}

type reviewReplyResult struct {
	App      string              `json:"app"`
	Store    string              `json:"store"`
	ReviewID string              `json:"review_id"`
	Mode     string              `json:"mode"`   // dry-run | applied | refused
	Action   string              `json:"action"` // create | replace | none
	Text     string              `json:"text"`
	Length   int                 `json:"length"`
	Limit    int                 `json:"limit"`
	Limits   map[string]int      `json:"limits"`
	Existing *reviewResponseInfo `json:"existing_response,omitempty"`
	Response *reviewResponseInfo `json:"response,omitempty"`
	Applied  bool                `json:"applied"`
	Summary  string              `json:"summary"`
	Note     string              `json:"note,omitempty"`
}

func storeAlias(s string) (string, error) {
	c, err := parseOneStore(s)
	if err != nil {
		return "", err
	}
	if c == "" {
		return "apple", nil
	}
	return c, nil
}

func isStatus(err error, codes ...int) bool {
	var api *asc.APIError
	if errors.As(err, &api) {
		for _, c := range codes {
			if api.Status == c {
				return true
			}
		}
	}
	var g *googleapi.Error
	if errors.As(err, &g) {
		for _, c := range codes {
			if g.Code == c {
				return true
			}
		}
	}
	return false
}

// playBadReviewID matches the 400 Google Play returns for a review id it cannot parse
// ("Review id X has wrong format."): no review can have that id, so it is not-found (MO-17).
var playBadReviewID = regexp.MustCompile(`(?i)\breview id\b.*\bwrong format\b`)

// isReviewMissing reports whether a review lookup failed because no such review exists:
// a 404 from either store, or Play's 400 for a malformed review id. Other 400s stay upstream errors.
func isReviewMissing(err error) bool {
	if isStatus(err, 404) {
		return true
	}
	var g *googleapi.Error
	return errors.As(err, &g) && g.Code == 400 && playBadReviewID.MatchString(g.Message)
}

func reviewNotFound(id, app string, err error) error {
	return apperr.Wrap(apperr.CodeReviewNotFound, fmt.Errorf("no review matches id %s for %s (%v)", id, app, oneLine(err.Error(), 120)))
}

func newReviewsReply() *cobra.Command {
	var review, text, textFile, storeFlag string
	var yes, dryRun, replace bool
	cmd := &cobra.Command{
		Use:   "reply <app> --review ID (--text T | --text-file F)",
		Short: "Reply to a customer review (dry run unless --yes)",
		Long: `Posts the developer response to ONE review (a public reply shown under the review).

  Apple   POST /v1/customerReviewResponses (relationship review -> customerReviews).
          A review holds at most one response and the API cannot edit it: if one exists,
          the command refuses (REVIEW_RESPONSE_EXISTS) unless --replace, which DELETEs the
          old response and POSTs the new one. New responses start PENDING_PUBLISH and
          become PUBLISHED after Apple processes them (see reviews reply-status).
  Google  reviews.reply; Play keeps one reply per review (a new reply overwrites), so
          --replace is required when one exists, for symmetry. Limit: 350 characters.

Length limits (characters) are validated BEFORE anything is sent and printed in the dry
run: google 350; apple ` + fmt.Sprint(appleReplyLimit) + ` (conservative local limit, Apple's server is authoritative).
Dry run unless --yes. Journaled. ` + resolutionCenterNote,
		Example: `  appctl reviews reply venus --review 8f1c... --text "Thanks for the feedback!"
  appctl reviews reply venus --review 8f1c... --text-file reply.txt --yes
  appctl reviews reply venus --store google --review gp:AOq... --text "Fixed in 2.1" --replace --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("reviews reply"); err != nil {
				return die(err)
			}
			st, err := storeAlias(storeFlag)
			if err != nil {
				return die(err)
			}
			if review == "" {
				return die(apperr.Usage("--review ID is required (see `appctl reviews list <app>`)"))
			}
			body, err := loadText(text, textFile, "text", "text-file")
			if err != nil {
				return die(err)
			}
			if strings.TrimSpace(body) == "" {
				return die(apperr.Usage("pass --text or --text-file with the reply"))
			}
			alias, app, err := resolveAppRef(args[0])
			if err != nil {
				return die(err)
			}
			setStore(st)
			setMode(attemptMode(yes, dryRun))
			limit := appleReplyLimit
			if st == "google" {
				limit = playReplyLimit
			}
			n := utf8.RuneCountInString(body)
			if n > limit {
				return die(apperr.Newf(apperr.CodeReviewResponseTooLong, "reply text is %d characters; the %s limit is %d", n, st, limit))
			}
			res := reviewReplyResult{App: alias, Store: st, ReviewID: review, Mode: "dry-run", Text: body, Length: n, Limit: limit,
				Limits: map[string]int{"apple": appleReplyLimit, "google": playReplyLimit}}
			var existing *reviewResponseInfo
			var doReply func() (*reviewResponseInfo, error)
			var doDelete func() error
			if st == "apple" {
				if err := requireASCID(app, alias); err != nil {
					return die(err)
				}
				client := newASCClient()
				if _, err := client.GetReview(review); err != nil {
					if isReviewMissing(err) {
						return die(reviewNotFound(review, alias, err))
					}
					return die(err)
				}
				cur, err := client.GetReviewResponse(review)
				if err != nil {
					return die(err)
				}
				if cur != nil {
					existing = &reviewResponseInfo{ID: cur.ID, Body: cur.Body, State: cur.State}
				}
				doDelete = func() error { return client.DeleteReviewResponse(existing.ID) }
				doReply = func() (*reviewResponseInfo, error) {
					r, err := client.CreateReviewResponse(review, body)
					if err != nil {
						return nil, err
					}
					return &reviewResponseInfo{ID: r.ID, Body: r.Body, State: r.State}, nil
				}
			} else {
				if app.PlayPackage == "" {
					return die(apperr.Newf(apperr.CodeNoPlayPackage, "app %q has no Google Play package", alias))
				}
				client, err := newPlayClient()
				if err != nil {
					return die(err)
				}
				cur, err := client.GetReview(app.PlayPackage, review)
				if err != nil {
					if isReviewMissing(err) {
						return die(reviewNotFound(review, alias, err))
					}
					return die(err)
				}
				if cur.HasResponse {
					existing = &reviewResponseInfo{Body: cur.ResponseText, State: "PUBLISHED"}
				}
				doDelete = func() error { return nil } // Play overwrites in place
				doReply = func() (*reviewResponseInfo, error) {
					t, err := client.ReplyToReview(app.PlayPackage, review, body)
					if err != nil {
						return nil, err
					}
					return &reviewResponseInfo{Body: t, State: "PUBLISHED"}, nil
				}
			}
			res.Existing = existing
			switch {
			case existing == nil:
				res.Action = "create"
			case replace:
				res.Action = "replace"
			default:
				res.Action, res.Mode = "none", "refused"
				res.Summary = fmt.Sprintf("refused: review %s already has a %s response; pass --replace to delete it and post the new text", review, orDefault(existing.State, "PUBLISHED"))
				setMode(envelope.ModeDryRun)
				e := apperr.Newf(apperr.CodeReviewResponseExists, "%s", res.Summary)
				_ = render(res, func() { fmt.Println("REFUSED: " + res.Summary) })
				return e
			}
			if !yes || dryRun {
				markNeedsYes(yes, dryRun)
				res.Summary = fmt.Sprintf("would %s the %s response to review %s (%d of %d characters); add --yes to apply", res.Action, st, review, n, limit)
				setMode(envelope.ModeDryRun)
				return render(res, func() { fmt.Println("DRY-RUN: " + res.Summary) })
			}
			if res.Action == "replace" {
				if err := doDelete(); err != nil {
					return die(err)
				}
			}
			resp, err := doReply()
			if err != nil {
				if res.Action == "replace" && st == "apple" {
					note("the old response was deleted but the new one failed; re-run without --replace to post it")
				}
				if isStatus(err, 403, 409) {
					return die(apperr.Wrap(apperr.CodeReviewResponseNotAllowed, fmt.Errorf("review response not allowed: %s", oneLine(err.Error(), 200))))
				}
				return die(err)
			}
			res.Response, res.Applied, res.Mode = resp, true, "applied"
			res.Summary = fmt.Sprintf("%s response to review %s (%s)", map[string]string{"create": "posted", "replace": "replaced"}[res.Action], review, orDefault(resp.State, "submitted"))
			if st == "apple" {
				res.Note = "Apple publishes the response asynchronously (PENDING_PUBLISH -> PUBLISHED): check `appctl reviews reply-status`."
			}
			setMode(envelope.ModeApplied)
			note("replied to review " + review)
			return render(res, func() { fmt.Println(strings.ToUpper(res.Mode) + ": " + res.Summary) })
		},
	}
	cmd.Flags().StringVar(&review, "review", "", "Review id (from `appctl reviews list`)")
	cmd.Flags().StringVar(&text, "text", "", "Reply text")
	cmd.Flags().StringVar(&textFile, "text-file", "", "Read the reply text from this file")
	cmd.Flags().StringVar(&storeFlag, "store", "apple", storeUsageOne("apple"))
	cmd.Flags().BoolVar(&replace, "replace", false, "Replace an existing response (Apple: delete then re-create)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Really send the reply (default: dry run)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only report what would be sent")
	return cmd
}

type reviewStatusResult struct {
	App         string              `json:"app"`
	Store       string              `json:"store"`
	ReviewID    string              `json:"review_id"`
	HasResponse bool                `json:"has_response"`
	State       string              `json:"state"` // NONE | PENDING_PUBLISH | PUBLISHED
	Response    *reviewResponseInfo `json:"response,omitempty"`
	LastEdited  string              `json:"last_modified,omitempty"`
	Summary     string              `json:"summary"`
}

func newReviewsReplyStatus() *cobra.Command {
	var review, storeFlag string
	var target reviewTarget
	cmd := &cobra.Command{
		Use:   "reply-status [<app> | --package PKG | --app-id ID | --bundle-id BUNDLE] --review ID",
		Short: "Response state of one review: NONE, PENDING_PUBLISH or PUBLISHED",
		Long:  "Read-only. " + reviewTargetNote + " With only --package the store defaults to google.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := target.validate(args); err != nil {
				return die(err)
			}
			if err := noServer("reviews reply-status"); err != nil {
				return die(err)
			}
			if target.set() && !cmd.Flags().Changed("store") && target.pkg != "" && target.appID == "" && target.bundleID == "" {
				storeFlag = "google"
			}
			st, err := storeAlias(storeFlag)
			if err != nil {
				return die(err)
			}
			if review == "" {
				return die(apperr.Usage("--review ID is required"))
			}
			var alias string
			var app config.App
			if target.set() {
				alias, app = target.label(), target.app()
				switch {
				case st == "google" && app.PlayPackage == "":
					return die(apperr.Newf(apperr.CodeNoPlayPackage, "--store google needs --package for an app not in the registry"))
				case st == "apple" && target.appID == "" && target.bundleID == "":
					return die(apperr.Newf(apperr.CodeNoASCID, "--store apple needs --app-id or --bundle-id for an app not in the registry"))
				case st == "apple":
					if err := target.resolveBundleID(&app); err != nil {
						return die(err)
					}
				}
			} else if alias, app, err = resolveAppRef(args[0]); err != nil {
				return die(err)
			}
			setStore(st)
			res := reviewStatusResult{App: alias, Store: st, ReviewID: review, State: "NONE"}
			if st == "apple" {
				if err := requireASCID(app, alias); err != nil {
					return die(err)
				}
				client := newASCClient()
				if _, err := client.GetReview(review); err != nil {
					if isReviewMissing(err) {
						return die(reviewNotFound(review, alias, err))
					}
					return die(err)
				}
				r, err := client.GetReviewResponse(review)
				if err != nil {
					return die(err)
				}
				if r != nil {
					res.HasResponse, res.State, res.LastEdited = true, orDefault(r.State, "PUBLISHED"), r.Date
					res.Response = &reviewResponseInfo{ID: r.ID, Body: r.Body, State: res.State}
				}
			} else {
				client, err := newPlayClient()
				if err != nil {
					return die(err)
				}
				cur, err := client.GetReview(app.PlayPackage, review)
				if err != nil {
					if isReviewMissing(err) {
						return die(reviewNotFound(review, alias, err))
					}
					return die(err)
				}
				if cur.HasResponse {
					res.HasResponse, res.State = true, "PUBLISHED"
					res.Response = &reviewResponseInfo{Body: cur.ResponseText, State: "PUBLISHED"}
				}
			}
			res.Summary = fmt.Sprintf("review %s: response %s", review, res.State)
			return render(res, func() { fmt.Println(res.Summary) })
		},
	}
	cmd.Flags().StringVar(&review, "review", "", "Review id")
	cmd.Flags().StringVar(&storeFlag, "store", "apple", storeUsageOne("apple"))
	addReviewTargetFlags(cmd, &target)
	return cmd
}
