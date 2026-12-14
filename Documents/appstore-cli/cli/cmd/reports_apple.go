package cmd

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
)

// newAnalyticsClient prefers the dedicated analytics key and falls back to the main ASC key.
var newAnalyticsClient = func() *asc.Client {
	if c := config.Load(); fileExists(c.ASCAnalyticsKeyFile) {
		return ascAnalyticsClient()
	}
	return ascClient()
}

const analyticsRoleStep = `the App Store Connect API key needs the Admin role for the Analytics Reports API: in App Store Connect > Users and Access > Integrations > App Store Connect API, create (or edit) a key with access Admin, download the .p8 once, and point ASC_ANALYTICS_KEY_FILE, ASC_ANALYTICS_KEY_ID and ASC_ANALYTICS_ISSUER_ID at it (appctl self creds push distributes it to the other hosts)`

// analyticsErr turns Apple's 401/403 on the analytics endpoints into HUMAN_ACTION_REQUIRED naming the role.
func analyticsErr(err error) error {
	if err == nil {
		return nil
	}
	var typed *apperr.Error
	if errors.As(err, &typed) {
		return err
	}
	var api *asc.APIError
	if errors.As(err, &api) && (api.Status == 401 || api.Status == 403) {
		return humanErr(analyticsRoleStep, act("appctl help human-steps", "every console step appctl cannot do"), act("appctl diagnose --store apple", "check which ASC credentials resolve"))
	}
	if errors.Is(err, asc.ErrNoAnalyticsRequest) {
		return humanErr("this app has no ONGOING analytics report request yet; an owner-approved one-time write creates it: appctl reports apple analytics-setup <app> --yes (Apple then needs up to 48 hours to produce the first reports)",
			act("appctl reports apple analytics-setup <app>", "dry run: shows what would be created"))
	}
	if strings.Contains(err.Error(), "ASC key file is not readable") {
		return humanErr("the analytics key file is missing on this host: appctl self creds push <host> copies ASC_ANALYTICS_KEY_FILE from the host that has it, or set ASC_ANALYTICS_KEY_FILE", act("appctl self creds status", "which credentials resolve here"))
	}
	return err
}

type analyticsListing struct {
	App       string                   `json:"app"`
	Requests  []asc.AnalyticsRequest   `json:"requests"`
	Reports   []asc.AnalyticsReportRef `json:"reports,omitempty"`
	Report    *asc.AnalyticsReportRef  `json:"report,omitempty"`
	Instances []asc.AnalyticsInstance  `json:"instances,omitempty"`
	Instance  *asc.AnalyticsInstance   `json:"instance,omitempty"`
	Header    []string                 `json:"header,omitempty"`
	Rows      [][]string               `json:"rows,omitempty"`
	RowCount  int                      `json:"row_count,omitempty"`
	Truncated bool                     `json:"truncated,omitempty"`
	History   []analyticsInstanceData  `json:"history,omitempty"`
	Since     string                   `json:"since,omitempty"`
}

// analyticsInstanceData is one downloaded instance of a history backfill.
type analyticsInstanceData struct {
	Instance  asc.AnalyticsInstance `json:"instance"`
	Segments  int                   `json:"segments"`
	Header    []string              `json:"header,omitempty"`
	Rows      [][]string            `json:"rows,omitempty"`
	RowCount  int                   `json:"row_count"`
	Truncated bool                  `json:"truncated,omitempty"`
	Error     string                `json:"error,omitempty"`
}

func newReportsAppleCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "apple", Short: "Apple App Store Connect analytics reports",
		Long: "Apple Analytics Reports API: read the reports Apple produces for an app, and the one-time setup that makes Apple start producing them."}
	cmd.AddCommand(newAnalyticsReadCmd(), newAnalyticsSetupCmd())
	return cmd
}

func newAnalyticsReadCmd() *cobra.Command {
	var report, granularity, since string
	var limit, instances int
	cmd := &cobra.Command{
		Use:   "analytics <app>",
		Short: "List or download Apple analytics reports (read-only; never creates a request)",
		Long: `Reads the Analytics Reports API for an iOS app. Read-only: it NEVER creates a report request.

Without --report it lists the app's report requests and every report of the ONGOING request (name and category), so you can see what
Apple produces. With --report <name> (case-insensitive, a part of the name is enough, it must match exactly one report) it lists the
report's instances (DAILY, WEEKLY, MONTHLY) and downloads the newest instance of --granularity (default DAILY): header and rows (--limit
rows, default 50; row_count is the full count).

HISTORY BACKFILL: --since YYYY-MM-DD and/or --instances N switch to history mode: every instance of --granularity (all pages, de-duplicated
by instance id) with a processing date on or after --since is listed, newest first, the newest N are downloaded (all of them when only --since
is given, at most 400) with all their segments, and returned under "history" with one entry per instance (instance, segments, header, rows,
row_count; --limit applies per instance, 0 = all rows). One instance that fails to download is reported in its entry and makes the run partial (exit 7).

Needs a key with the Admin role (ASC_ANALYTICS_KEY_FILE, else the main ASC key). A 401/403 ends HUMAN_ACTION_REQUIRED naming that role.
An app without an ONGOING request ends HUMAN_ACTION_REQUIRED pointing at appctl reports apple analytics-setup (an owner-approved one-time write).`,
		Example: `  appctl reports apple analytics cabinet-doors
  appctl reports apple analytics cabinet-doors --report "App Downloads Standard" --granularity DAILY -o json
  appctl reports apple analytics cabinet-doors --report "App Downloads Standard" --since 2026-11-01 --granularity DAILY --limit 0 -o json
  appctl reports apple analytics cabinet-doors --report "App Sessions Standard" --instances 7`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("reports apple analytics"); err != nil {
				return die(err)
			}
			alias, app, err := resolveAppRef(args[0])
			if err != nil {
				return die(err)
			}
			if err := requireASCID(app, alias); err != nil {
				return die(err)
			}
			setStore("apple")
			setMode(envelope.ModeRead)
			c := newAnalyticsClient()
			res := analyticsListing{App: alias}
			if res.Requests, err = c.ListAnalyticsRequests(app.ASCAppID); err != nil {
				return die(analyticsErr(err))
			}
			ongoing := ""
			for _, r := range res.Requests {
				if r.AccessType == "ONGOING" {
					ongoing = r.ID
					break
				}
			}
			if ongoing == "" {
				return die(analyticsErr(asc.ErrNoAnalyticsRequest))
			}
			reports, err := c.ListAnalyticsReports(ongoing, report)
			if err != nil {
				return die(analyticsErr(err))
			}
			if report == "" {
				res.Reports = reports
				return render(res, func() { printAnalytics(res) })
			}
			var pick *asc.AnalyticsReportRef
			for i := range reports {
				if strings.EqualFold(reports[i].Name, report) {
					pick = &reports[i]
					break
				}
			}
			if pick == nil && len(reports) == 1 {
				pick = &reports[0]
			}
			if pick == nil {
				names := []string{}
				for _, r := range reports {
					names = append(names, r.Name)
				}
				sort.Strings(names)
				return die(apperr.Usage("--report %q matches %d reports (%s); list them with: appctl reports apple analytics %s", report, len(reports), strings.Join(names, "; "), alias))
			}
			res.Report = pick
			if granularity == "" {
				granularity = "DAILY"
			}
			granularity = strings.ToUpper(granularity)
			if granularity != "DAILY" && granularity != "WEEKLY" && granularity != "MONTHLY" {
				return die(apperr.Usage("--granularity must be DAILY, WEEKLY or MONTHLY, got %q", granularity))
			}
			if since != "" {
				if _, perr := time.Parse("2006-01-02", since); perr != nil {
					return die(apperr.Usage("--since must be YYYY-MM-DD, got %q", since))
				}
			}
			if instances < 0 {
				return die(apperr.Usage("--instances must be 1 or more"))
			}
			if res.Instances, err = c.ListAnalyticsInstances(pick.ID, granularity); err != nil {
				return die(analyticsErr(err))
			}
			if since != "" || instances > 0 {
				return analyticsHistory(c, &res, since, instances, limit)
			}
			if len(res.Instances) == 0 {
				warn("NO_INSTANCES", fmt.Sprintf("report %q has no %s instances yet; Apple produces the first one up to 48 hours after the request was created", pick.Name, strings.ToUpper(granularity)))
				return render(res, func() { printAnalytics(res) })
			}
			sort.SliceStable(res.Instances, func(i, j int) bool { return res.Instances[i].ProcessingDate > res.Instances[j].ProcessingDate })
			res.Instance = &res.Instances[0]
			rows, err := c.DownloadAnalyticsInstance(res.Instance.ID)
			if err != nil {
				return die(analyticsErr(err))
			}
			if len(rows) > 0 {
				res.Header, rows = rows[0], rows[1:]
			}
			res.RowCount = len(rows)
			if limit > 0 && len(rows) > limit {
				rows, res.Truncated = rows[:limit], true
			}
			res.Rows = rows
			return render(res, func() { printAnalytics(res) })
		},
	}
	cmd.Flags().StringVar(&report, "report", "", "Report name (e.g. \"App Downloads Standard\"); without it the reports are listed")
	cmd.Flags().StringVar(&granularity, "granularity", "", "DAILY (default), WEEKLY or MONTHLY")
	cmd.Flags().StringVar(&since, "since", "", "History: only instances processed on or after this date (YYYY-MM-DD)")
	cmd.Flags().IntVar(&instances, "instances", 0, "History: download the newest N instances (with --since: at most N)")
	cmd.Flags().IntVar(&limit, "limit", 50, "Rows to return (0 = all); row_count is always the full count")
	return cmd
}

type analyticsSetupItem struct {
	App       string `json:"app"`
	RequestID string `json:"request_id,omitempty"`
	Existing  bool   `json:"existing"`
	Created   bool   `json:"created"`
	Status    string `json:"status"` // exists | created | would_create | failed
	Error     string `json:"error,omitempty"`
}

type analyticsSetupResult struct {
	Mode  string               `json:"mode"`
	Items []analyticsSetupItem `json:"items"`
}

func newAnalyticsSetupCmd() *cobra.Command {
	var yes, dryRun, all bool
	cmd := &cobra.Command{
		Use:   "analytics-setup [app]",
		Short: "One-time setup: create the ONGOING analytics report request (idempotent, --yes)",
		Long: `Creates the ONGOING analytics report request that makes Apple start producing analytics reports for an app. This is a store WRITE, so
it is a dry run unless --yes is given, and the owner approves it once per app.

Idempotent: the app's existing requests are listed first; an existing ONGOING request is reported (status "exists") and nothing is
created, so running it twice never makes a duplicate. The result lists the request ids. Apple produces the first report instances up to
48 hours after creation. Pass an <app>, or --all for every registry app that has an App Store Connect id.
Needs a key with the Admin role: a 401/403 ends HUMAN_ACTION_REQUIRED naming the role.`,
		Example: `  appctl reports apple analytics-setup cabinet-doors
  appctl reports apple analytics-setup cabinet-doors --yes
  appctl reports apple analytics-setup --all --yes -o json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("reports apple analytics-setup"); err != nil {
				return die(err)
			}
			if (len(args) == 0 && !all) || (len(args) == 1 && all) {
				return die(apperr.Usage("give one <app> or --all"))
			}
			type target struct {
				alias string
				id    string
			}
			var targets []target
			if all {
				for _, alias := range activeAliases() {
					if a := config.Apps[alias]; a.ASCAppID != "" {
						targets = append(targets, target{alias, a.ASCAppID})
					}
				}
			} else {
				alias, app, err := resolveAppRef(args[0])
				if err != nil {
					return die(err)
				}
				if err := requireASCID(app, alias); err != nil {
					return die(err)
				}
				targets = append(targets, target{alias, app.ASCAppID})
			}
			setStore("apple")
			setMode(attemptMode(yes, dryRun))
			c := newAnalyticsClient()
			res := analyticsSetupResult{Mode: "dry-run", Items: []analyticsSetupItem{}}
			apply := yes && !dryRun
			var firstErr error
			for _, t := range targets {
				it := analyticsSetupItem{App: t.alias}
				reqs, err := c.ListAnalyticsRequests(t.id)
				if err != nil {
					it.Status, it.Error = "failed", oneLine(err.Error(), 160)
					firstErr = orErr(firstErr, analyticsErr(err))
					res.Items = append(res.Items, it)
					rowFailed(analyticsErr(err), "apple", t.alias)
					continue
				}
				for _, r := range reqs {
					if r.AccessType == "ONGOING" && !r.Stopped {
						it.RequestID, it.Existing, it.Status = r.ID, true, "exists"
						break
					}
				}
				switch {
				case it.Existing:
					rowOK()
				case !apply:
					it.Status = "would_create"
					rowOK()
				default:
					id, created, err := c.CreateOngoingAnalyticsRequest(t.id)
					if err != nil {
						it.Status, it.Error = "failed", oneLine(err.Error(), 160)
						firstErr = orErr(firstErr, analyticsErr(err))
						rowFailed(analyticsErr(err), "apple", t.alias)
					} else {
						it.RequestID, it.Created, it.Existing = id, created, !created
						it.Status = map[bool]string{true: "created", false: "exists"}[created]
						rowOK()
					}
				}
				res.Items = append(res.Items, it)
			}
			if apply {
				res.Mode = "applied"
				setMode(envelope.ModeApplied)
			} else {
				markNeedsYes(yes, dryRun)
				setMode(envelope.ModeDryRun)
			}
			if len(res.Items) == 1 && res.Items[0].Status == "failed" {
				return die(firstErr)
			}
			return render(res, func() {
				for _, it := range res.Items {
					fmt.Printf("%-18s %-13s %s %s\n", it.App, it.Status, it.RequestID, it.Error)
				}
				if !apply {
					fmt.Fprintln(os.Stderr, "dry run: add --yes to create the missing requests")
				}
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Really create the request (default: dry run)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only report what would be created")
	cmd.Flags().BoolVar(&all, "all", false, "Every registry app that has an App Store Connect id")
	return cmd
}

func orErr(first, next error) error {
	if first != nil {
		return first
	}
	return next
}

func printAnalytics(r analyticsListing) {
	for _, q := range r.Requests {
		fmt.Printf("request %s %s\n", q.ID, q.AccessType)
	}
	for _, rp := range r.Reports {
		fmt.Printf("  %-52s %s\n", rp.Name, rp.Category)
	}
	if r.Report != nil {
		fmt.Printf("report %s: %d instances", r.Report.Name, len(r.Instances))
		if r.Instance != nil {
			fmt.Printf(", newest %s (%s), %d rows", r.Instance.ProcessingDate, r.Instance.Granularity, r.RowCount)
		}
		fmt.Println()
		if len(r.Header) > 0 {
			fmt.Println(strings.Join(r.Header, "\t"))
		}
		for _, row := range r.Rows {
			fmt.Println(strings.Join(row, "\t"))
		}
	}
}

// analyticsHistory downloads the selected instances (read-only) and returns them under result.history.
func analyticsHistory(c *asc.Client, res *analyticsListing, since string, n int, limit int) error {
	all := append([]asc.AnalyticsInstance{}, res.Instances...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].ProcessingDate > all[j].ProcessingDate })
	picked := []asc.AnalyticsInstance{}
	for _, in := range all {
		if since != "" && datePart(in.ProcessingDate) < since {
			continue
		}
		picked = append(picked, in)
	}
	cap := n
	if cap == 0 {
		cap = 400
	}
	if len(picked) > cap {
		picked = picked[:cap]
	}
	res.Since = since
	res.Instances = picked
	res.History = []analyticsInstanceData{}
	if len(picked) == 0 {
		warn("NO_INSTANCES", "no instance matches; Apple produces instances up to 48 hours after the request was created, and only from then on")
	}
	for _, in := range picked {
		d := analyticsInstanceData{Instance: in}
		rows, segs, err := c.DownloadAnalyticsInstanceSegments(in.ID)
		d.Segments = segs
		if err != nil {
			d.Error = oneLine(analyticsErr(err).Error(), 200)
			rowFailed(analyticsErr(err), "apple", res.App)
			res.History = append(res.History, d)
			continue
		}
		if len(rows) > 0 {
			d.Header, rows = rows[0], rows[1:]
		}
		d.RowCount = len(rows)
		if limit > 0 && len(rows) > limit {
			rows, d.Truncated = rows[:limit], true
		}
		d.Rows = rows
		rowOK()
		res.History = append(res.History, d)
	}
	return render(*res, func() {
		fmt.Printf("report %s: %d instances downloaded\n", res.Report.Name, len(res.History))
		for _, h := range res.History {
			fmt.Printf("  %s %-8s %d segments %d rows %s\n", h.Instance.ProcessingDate, h.Instance.Granularity, h.Segments, h.RowCount, h.Error)
		}
	})
}
