package cmd

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/firebase"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/store"
)

func newFirebaseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "firebase",
		Short: "Firebase Analytics, Crashlytics, and revenue data",
		Long: `Access Firebase app health data.

Each app resolves its own Firebase project and GA4 property (appctl firebase map): APPCTL_FIREBASE_PROJECT_<ALIAS> /
APPCTL_GA4_PROPERTY_<ALIAS>, then the project profile (appctl project set <app> --firebase-project --ga4-property), then the
registry, then FIREBASE_PROJECT_ID. Needs a service account (PLAY_KEY_FILE)
with the following roles:
  - Firebase Analytics Viewer
  - Firebase Crashlytics Viewer
  - roles/firebase.viewer`,
	}
	cmd.AddCommand(
		newFirebaseMetricsCmd(),
		newFirebaseCrashesCmd(),
		newFirebaseRevenueCmd(),
		newFirebaseMapCmd(),
	)
	return cmd
}

// ── firebase metrics ──────────────────────────────────────────────────────────

func newFirebaseMetricsCmd() *cobra.Command {
	var app string
	var days int

	cmd := &cobra.Command{
		Use:   "metrics",
		Short: "App health metrics: DAU, MAU, crash-free rate, ARPU",
		Example: `  appctl firebase metrics --app iss-spotter
  appctl firebase metrics --app iss-spotter --days 14 --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if serverAddr != "" {
				var result store.AppMetrics
				if err := fetchServerJSON("/api/v1/firebase/metrics",
					urlQuery("app", app, "days", fmt.Sprint(days)), &result); err != nil {
					return err
				}
				return render(result, func() { printMetricsTable(result) })
			}

			appCfg, tgt, err := firebaseTarget(app, true)
			if err != nil {
				return die(err)
			}
			client, err := newFirebaseClient(config.Load().PlayKeyFile, tgt.Project)
			if err != nil {
				return die(apperr.Wrap(apperr.CodeFirebaseAuth, err))
			}

			metrics, err := client.GetMetrics(tgt.Property, days)
			if err != nil {
				return die(firebaseErr(apperr.CodeFirebaseAPI, tgt.Project, err))
			}
			metrics.AppID = appCfg.PlayPackage
			if metrics.NoData {
				warn("GA4_NO_DATA", "the GA4 property "+tgt.Property+" received no events in the last "+fmt.Sprint(days)+" days (the report has no rows): counts are null, not 0; a property linked recently needs up to 24-48 hours before data shows")
			} else if len(metrics.NotComputed) > 0 {
				warn("METRICS_NOT_COMPUTED", "these fields are null, not zero, because GA4 does not compute them here: "+strings.Join(metrics.NotComputed, ", ")+" (retention needs a GA4 cohort exploration, not runReport)")
			}

			if metrics.AvgSessionDuration != nil && *metrics.AvgSessionDuration > 3600 {
				warn("GA4_SESSION_DURATION_IMPLAUSIBLE", fmt.Sprintf("average session length is %.0f seconds (over an hour): check the property's session and engagement settings before trusting it", *metrics.AvgSessionDuration))
			}
			return render(metrics, func() { printMetricsTable(metrics) })
		},
	}

	cmd.Flags().StringVarP(&app, "app", "a", "", "App alias (required)")
	cmd.Flags().IntVar(&days, "days", 30, "Lookback window in days")
	cmd.MarkFlagRequired("app") //nolint
	return cmd
}

func printMetricsTable(m store.AppMetrics) {
	fmt.Printf("App:            %s (%d day window)\n", m.AppID, m.PeriodDays)
	numOrNA := func(v *int) string {
		if v == nil {
			return "n/a (no data)"
		}
		return fmt.Sprint(*v)
	}
	fmt.Printf("DAU (daily mean): %s\n", numOrNA(m.DAU))
	fmt.Printf("MAU (28 days):  %s\n", numOrNA(m.MAU))
	if m.CrashFreeRate != nil {
		fmt.Printf("Crash-free:     %.2f%% (GA4 fraction x 100)\n", *m.CrashFreeRate*100)
	} else {
		fmt.Println("Crash-free:     n/a (not computed)")
	}
	if m.AvgSessionDuration != nil {
		fmt.Printf("Avg session:    %.1fs\n", *m.AvgSessionDuration)
	}
	if m.RevenueUSD != nil {
		fmt.Printf("Revenue:        $%.2f\n", *m.RevenueUSD)
	}
	if m.ARPUUSD != nil {
		fmt.Printf("ARPU:           $%.4f\n", *m.ARPUUSD)
	}
}

// ── firebase crashes ──────────────────────────────────────────────────────────

func newFirebaseCrashesCmd() *cobra.Command {
	var app string
	var days int

	cmd := &cobra.Command{
		Use:   "crashes",
		Short: "Crash report: top issues, affected users, crash-free rate",
		Example: `  appctl firebase crashes --app iss-spotter
  appctl firebase crashes --app iss-spotter --days 7 --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if serverAddr != "" {
				var result store.CrashReport
				if err := fetchServerJSON("/api/v1/firebase/crashes",
					urlQuery("app", app, "days", fmt.Sprint(days)), &result); err != nil {
					return err
				}
				return render(result, func() { printCrashTable(result) })
			}

			appCfg, tgt, err := firebaseTarget(app, false)
			if err != nil {
				return die(err)
			}
			client, err := newFirebaseClient(config.Load().PlayKeyFile, tgt.Project)
			if err != nil {
				return die(apperr.Wrap(apperr.CodeFirebaseAuth, err))
			}

			appID := os.Getenv("APPCTL_FIREBASE_APP_ID_" + strings.ToUpper(strings.NewReplacer("-", "_").Replace(app)))
			if e, ok := config.FirebaseApp(app); ok && appID == "" {
				appID = e.FirebaseAppIDAndroid
			}
			report, err := client.GetCrashReport(appID, appCfg.PlayPackage, days)
			var he *firebase.HTTPError
			if errors.As(err, &he) && he.Status == 403 && !he.ServiceDisabled() {
				// the service account lacks the Viewer role: fall back to the gcloud application-default credentials, like crashctl
				if adc, aerr := newFirebaseADCClient(tgt.Project); aerr == nil {
					if r2, e2 := adc.GetCrashReport(appID, appCfg.PlayPackage, days); e2 == nil {
						report, err = r2, nil
						warn("FIREBASE_CREDENTIAL_FALLBACK", "the PLAY_KEY_FILE service account lacks roles/firebasecrashlytics.viewer; used the gcloud application-default credentials instead")
					}
				}
			}
			if err != nil {
				return die(firebaseErr(apperr.CodeCrashlytics, tgt.Project, err))
			}
			report.AppID = appCfg.PlayPackage

			return render(report, func() { printCrashTable(report) })
		},
	}

	cmd.Flags().StringVarP(&app, "app", "a", "", "App alias (required)")
	cmd.Flags().IntVar(&days, "days", 7, "Lookback window in days")
	cmd.MarkFlagRequired("app") //nolint
	return cmd
}

func printCrashTable(r store.CrashReport) {
	fmt.Printf("App:            %s  (%s)\n", r.AppID, r.Period)
	fmt.Printf("Total crashes:  %d\n", r.TotalCrashes)
	fmt.Printf("Affected users: %d\n", r.AffectedUsers)
	fmt.Printf("Crash-free:     %.2f%%\n", r.CrashFreeRate*100)
	if len(r.TopIssues) > 0 {
		fmt.Println("\nTop issues:")
		limit := 5
		if len(r.TopIssues) < limit {
			limit = len(r.TopIssues)
		}
		for i, issue := range r.TopIssues[:limit] {
			fmt.Printf("  %d. %v — %v crashes, %v users\n",
				i+1, issue["title"], issue["count"], issue["affected_users"])
		}
	}
}

// ── firebase revenue ──────────────────────────────────────────────────────────

func newFirebaseRevenueCmd() *cobra.Command {
	var app string
	var period string

	cmd := &cobra.Command{
		Use:   "revenue",
		Short: "Revenue breakdown: IAP, ads, subscriptions",
		Example: `  appctl firebase revenue --app iss-spotter
  appctl firebase revenue --app iss-spotter --period 30d --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if serverAddr != "" {
				var result store.RevenueData
				if err := fetchServerJSON("/api/v1/firebase/revenue",
					urlQuery("app", app, "period", period), &result); err != nil {
					return err
				}
				return render(result, func() { printRevenueTable(result) })
			}

			appCfg, tgt, err := firebaseTarget(app, true)
			if err != nil {
				return die(err)
			}
			client, err := newFirebaseClient(config.Load().PlayKeyFile, tgt.Project)
			if err != nil {
				return die(apperr.Wrap(apperr.CodeFirebaseAuth, err))
			}
			days, err := periodDays(period)
			if err != nil {
				return die(err)
			}
			result, err := client.GetRevenue(tgt.Property, days)
			if err != nil {
				return die(firebaseErr(apperr.CodeFirebaseAPI, tgt.Project, err))
			}
			result.AppID = appCfg.PlayPackage
			result.Period = period
			if result.NoData {
				warn("GA4_NO_DATA", "the GA4 property "+tgt.Property+" received no events in the period (the report has no rows): the totals are absent, not 0")
			}
			return render(result, func() { printRevenueTable(result) })
		},
	}

	cmd.Flags().StringVarP(&app, "app", "a", "", "App alias (required)")
	cmd.Flags().StringVar(&period, "period", "30d", "Period: 7d, 14d, 30d, 90d")
	cmd.MarkFlagRequired("app") //nolint
	return cmd
}

func printRevenueTable(r store.RevenueData) {
	fmt.Printf("App:            %s  (%s)\n", r.AppID, r.Period)
	fmt.Printf("Total:          $%.2f\n", r.TotalUSD)
	fmt.Printf("IAP:            $%.2f\n", r.IAPUSD)
	fmt.Printf("Subscriptions:  $%.2f\n", r.SubscriptionsUSD)
	fmt.Printf("Ads:            $%.2f\n", r.AdsUSD)
	fmt.Printf("Trend 7d:       %+.1f%%\n", r.Trend7d*100)
	fmt.Printf("Trend 30d:      %+.1f%%\n", r.Trend30d*100)
}

// ── helper ────────────────────────────────────────────────────────────────────

func urlQuery(pairs ...string) url.Values {
	q := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		q.Set(pairs[i], pairs[i+1])
	}
	return q
}

// newFirebaseClient is the seam tests replace.
var newFirebaseClient = func(keyFile, project string) (*firebase.Client, error) {
	return firebase.NewClient(keyFile, project)
}

// firebaseTarget resolves the app and its Firebase project / GA4 property (G2). needProperty makes a missing
// numeric GA4 property an error too (metrics, revenue); crashes only need the project.
func firebaseTarget(alias string, needProperty bool) (config.App, config.FirebaseTarget, error) {
	app, err := appByAlias(alias)
	if err != nil {
		return app, config.FirebaseTarget{}, err
	}
	tgt := resolveFirebaseFor(alias, app)
	if tgt.Project == "" {
		return app, tgt, apperr.Newf(apperr.CodeFirebaseProjectUnmapped, "firebase project is not mapped for app %q (set it with: appctl project set %s --firebase-project <id> --yes)", alias, alias)
	}
	if needProperty && tgt.Property == "" {
		return app, tgt, apperr.Newf(apperr.CodeFirebaseProjectUnmapped, "ga4 property is not mapped for app %q (project %s; set it with: appctl project set %s --ga4-property <numeric id> --yes; list candidates with appctl firebase map --discover)", alias, tgt.Project, alias)
	}
	return app, tgt, nil
}

func resolveFirebaseFor(alias string, app config.App) config.FirebaseTarget {
	var prof *config.Profile
	if p, ok := config.LoadProfile(journal.Dir(), alias); ok {
		prof = &p
	}
	return config.ResolveFirebase(alias, app, prof)
}

// periodDays parses 7d / 30d / 90 into days.
func periodDays(p string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(p), "d"))
	if err != nil || n < 1 || n > 365 {
		return 0, apperr.Usage("invalid period %q: use a number of days such as 7d, 30d or 90d", p)
	}
	return n, nil
}

type firebaseMapRow struct {
	Alias       string `json:"alias"`
	PlayPackage string `json:"play_package,omitempty"`
	config.FirebaseTarget
	Status  string   `json:"status"` // mapped | project-only | unmapped
	Missing []string `json:"missing,omitempty"`
}

type firebaseMapResult struct {
	Apps          []firebaseMapRow       `json:"apps"`
	GA4Properties []firebase.GA4Property `json:"ga4_properties,omitempty"`
	Discovered    bool                   `json:"discovered"`
}

func newFirebaseMapCmd() *cobra.Command {
	var app string
	var discover bool
	cmd := &cobra.Command{
		Use:   "map",
		Short: "Which Firebase project and GA4 property each app resolves to (--discover lists visible GA4 properties)",
		Long: `Shows, for every app (or --app), the Firebase project id and the GA4 property that firebase metrics|crashes|revenue will use, and
where each came from (env, profile, registry). Ids only, never keys. --discover additionally asks the Analytics Admin API which GA4
properties the service account (PLAY_KEY_FILE) can see, read-only, so the numeric id can be copied into
appctl project set <app> --ga4-property <id> --yes.`,
		Example: `  appctl firebase map
  appctl firebase map --app venus -o json
  appctl firebase map --discover`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("firebase map"); err != nil {
				return die(err)
			}
			aliases := []string{}
			if app != "" {
				if _, err := appByAlias(app); err != nil {
					return die(err)
				}
				aliases = append(aliases, app)
			} else {
				aliases = activeAliases()
			}
			res := firebaseMapResult{Apps: []firebaseMapRow{}}
			var anyProject string
			for _, a := range aliases {
				cfg := config.Apps[a]
				t := resolveFirebaseFor(a, cfg)
				row := firebaseMapRow{Alias: a, PlayPackage: cfg.PlayPackage, FirebaseTarget: t}
				if t.Project == "" {
					row.Missing = append(row.Missing, "firebase_project")
				} else if anyProject == "" {
					anyProject = t.Project
				}
				if t.Property == "" {
					row.Missing = append(row.Missing, "ga4_property")
				}
				switch {
				case len(row.Missing) == 0:
					row.Status = "mapped"
				case t.Project != "":
					row.Status = "project-only"
				default:
					row.Status = "unmapped"
				}
				res.Apps = append(res.Apps, row)
			}
			if discover {
				if anyProject == "" {
					return die(apperr.Newf(apperr.CodeFirebaseProjectUnmapped, "firebase project is not mapped for any app: nothing to discover with"))
				}
				c, err := newFirebaseClient(config.Load().PlayKeyFile, anyProject)
				if err != nil {
					return die(apperr.Wrap(apperr.CodeFirebaseAuth, err))
				}
				props, err := c.ListGA4Properties()
				if err != nil {
					return die(firebaseErr(apperr.CodeFirebaseAPI, anyProject, err))
				}
				res.GA4Properties, res.Discovered = props, true
				if len(props) == 0 {
					warn("GA4_NO_PROPERTIES", "the service account has access to 0 GA4 properties: add it as Viewer in Google Analytics > Admin > Property access management (the client_email of PLAY_KEY_FILE), once per property, then run appctl firebase map --discover again")
				}
			}
			return render(res, func() {
				fmt.Printf("%-18s %-30s %-14s %s\n", "ALIAS", "FIREBASE PROJECT", "GA4 PROPERTY", "STATUS")
				for _, r := range res.Apps {
					fmt.Printf("%-18s %-30s %-14s %s\n", r.Alias, r.Project, r.Property, r.Status)
				}
				for _, p := range res.GA4Properties {
					fmt.Printf("ga4 property %-14s %s (%s)\n", p.Property, p.DisplayName, p.Account)
				}
			})
		},
	}
	cmd.Flags().StringVarP(&app, "app", "a", "", "Only this app alias")
	cmd.Flags().BoolVar(&discover, "discover", false, "Also list the GA4 properties the service account can see (read-only network call)")
	return cmd
}

// firebaseErr maps Google API failures to the exact human step: a disabled API names the gcloud command, a 403 names
// the role. Anything else keeps its original code.
var newFirebaseADCClient = firebase.NewClientADC

func firebaseErr(code string, project string, err error) error {
	var he *firebase.HTTPError
	if !errors.As(err, &he) {
		return apperr.Wrap(code, err)
	}
	if project == "" {
		project = "<project>"
	}
	switch {
	case he.ServiceDisabled():
		svc := orDefault(he.Service, "firebasecrashlytics.googleapis.com")
		if code != apperr.CodeCrashlytics && he.Service == "" {
			svc = "analyticsdata.googleapis.com"
		}
		proj := strings.TrimPrefix(he.Consumer, "projects/")
		if proj == "" {
			proj = project
		}
		return humanErr(fmt.Sprintf("the API %s is not enabled in the Google Cloud project that owns the service account credentials: run `gcloud services enable %s --project %s`, wait a few minutes, retry (%s)", svc, svc, proj, oneLine(he.Message, 120)),
			act("appctl help human-steps", "every console step appctl cannot do"))
	case he.Status == 403 && code == apperr.CodeCrashlytics:
		return humanErr(fmt.Sprintf("the service account of PLAY_KEY_FILE needs the Crashlytics Viewer role on Firebase project %s: `gcloud projects add-iam-policy-binding %s --member=serviceAccount:<client_email of PLAY_KEY_FILE> --role=roles/firebasecrashlytics.viewer` (or Firebase console > Project settings > Users and permissions)", project, project),
			act("appctl help human-steps", "every console step appctl cannot do"))
	case he.Status == 403:
		return humanErr(fmt.Sprintf("the service account of PLAY_KEY_FILE has no access to this Google Analytics / Firebase resource (project %s): add it as a Viewer on the GA4 property (Analytics > Admin > Property access management) or grant roles/viewer on the project (%s)", project, oneLine(he.Message, 100)),
			act("appctl help human-steps", "every console step appctl cannot do"))
	}
	return apperr.Wrap(code, err)
}
