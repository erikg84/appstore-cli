package cmd

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/api/googleapi"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/play"
)

const playQualityGrantStep = `in Play Console open Users and permissions, open the service account (the client_email of PLAY_KEY_FILE), and under Account permissions tick "View app quality information (read-only)"; save, wait a few minutes, then retry`

// appleVitalsMetrics maps the --metric names of the App Store to ASC perfPowerMetrics categories and diagnostic types.
var appleVitalsMetrics = map[string]struct{ category, diag string }{
	"launch": {"LAUNCH", "LAUNCHES"}, "hangs": {"HANG", "HANGS"}, "disk": {"DISK", "DISK_WRITES"},
	"memory": {"MEMORY", ""}, "battery": {"BATTERY", ""}, "termination": {"TERMINATION", ""}, "animation": {"ANIMATION", ""},
}

type vitalsPlay struct {
	Package   string             `json:"package"`
	Metric    string             `json:"metric"`
	MetricSet string             `json:"metric_set"`
	Days      int                `json:"days"`
	Start     string             `json:"start,omitempty"`
	End       string             `json:"end,omitempty"`
	Freshness string             `json:"freshness,omitempty"`
	Latest    map[string]float64 `json:"latest,omitempty"` // newest day: rates are fractions (0.0123 = 1.23%)
	Points    []play.VitalsPoint `json:"points"`
}

type vitalsApple struct {
	AppID      string                    `json:"asc_app_id"`
	Metric     string                    `json:"metric,omitempty"`
	BuildID    string                    `json:"build_id,omitempty"`
	Metrics    []asc.PerfMetric          `json:"metrics"`
	Signatures []asc.DiagnosticSignature `json:"diagnostic_signatures"`
}

type storeStatus struct {
	Store     string `json:"store"` // apple | google
	Status    string `json:"status"`
	ErrorCode string `json:"error_code,omitempty"`
	Message   string `json:"message,omitempty"`
}

type vitalsResult struct {
	App    string        `json:"app"`
	Google *vitalsPlay   `json:"google,omitempty"`
	Apple  *vitalsApple  `json:"apple,omitempty"`
	Stores []storeStatus `json:"stores"`
}

func playVitalsErr(pkg, metric string, err error) error {
	var g *googleapi.Error
	if errors.As(err, &g) {
		switch g.Code {
		case 403:
			return humanErr(playQualityGrantStep, act("appctl help vitals", "what vitals need"), act(asciiHelpHumanSteps, "every console step appctl cannot do"))
		case 404:
			return apperr.Newf(apperr.CodeVitalsUnavailable, "vitals unavailable for %s (android %s): the Reporting API has no metric set for this package (%s)", pkg, metric, oneLine(g.Message, 120))
		}
	}
	return err
}

func appleVitalsErr(appID, metric string, err error) error {
	var ae *asc.APIError
	if errors.As(err, &ae) && ae.Status == 404 {
		return apperr.Newf(apperr.CodeVitalsUnavailable, "vitals unavailable for ASC app %s (ios %s): App Store Connect has no performance data for it (%s)", appID, metric, oneLine(ae.Raw, 120))
	}
	return err
}

func newVitalsCmd() *cobra.Command {
	var storeFlag, metric string
	var days int
	cmd := &cobra.Command{
		Use:   "vitals <app>",
		Short: "Play vitals (crash, ANR, startup, rendering, wakeups) and iOS performance/diagnostics, read-only",
		Long: `Reads store-side quality data for one app, read-only.

GOOGLE (Play Developer Reporting API, needs the Play Console grant "View app quality information"):
  --metric crash | anr | startup | rendering | wakeups | wakelocks   (default crash)
  result.google.latest is the newest day with data; points[] is the daily series over --days (default 28). Rates are fractions
  (0.0123 = 1.23%). Play marks an app as bad behavior above 1.09% user-perceived crash rate and 0.47% user-perceived ANR rate.
APPLE (App Store Connect perfPowerMetrics and diagnosticSignatures of the newest build):
  --metric launch | hangs | disk | memory | battery | termination | animation   (default: all)
  result.apple.metrics holds the newest point per metric (value, unit, percentile, goal); diagnostic_signatures lists the top signatures.
Without --store the store follows --metric; with neither, both stores are read and one failing store makes the run partial (exit 7).
No data (too few users, no build) is not a failure: the store row has status insufficient_data with error_code VITALS_UNAVAILABLE and the run still succeeds; a missing Play grant is HUMAN_ACTION_REQUIRED with the console step.`,
		Example: `  appctl vitals cabinet-doors --metric crash --days 28
  appctl vitals cabinet-doors --store ios
  appctl vitals weekend-playbook --metric anr -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("vitals"); err != nil {
				return die(err)
			}
			app, err := appByAlias(args[0])
			if err != nil {
				return die(err)
			}
			st, err := parseStore(storeFlag)
			if err != nil {
				return die(err)
			}
			if days < 1 || days > 365 {
				return die(apperr.Usage("--days must be between 1 and 365"))
			}
			metric = strings.ToLower(strings.TrimSpace(metric))
			_, isPlayMetric := play.VitalsKindByName(metric)
			_, isAppleMetric := appleVitalsMetrics[metric]
			if metric != "" && !isPlayMetric && !isAppleMetric {
				return die(apperr.Usage("invalid --metric %q: Google accepts crash, anr, startup, rendering, wakeups, wakelocks; Apple accepts launch, hangs, disk, memory, battery, termination, animation", metric))
			}
			if st == "" || st == "all" {
				switch {
				case isPlayMetric:
					st = "google"
				case isAppleMetric:
					st = "apple"
				default:
					st = "all"
				}
			}
			if st == "google" && isAppleMetric || st == "apple" && isPlayMetric {
				return die(apperr.Usage("--metric %s belongs to the other store; use --store %s", metric, map[bool]string{true: "ios", false: "android"}[isAppleMetric]))
			}
			setMode(envelope.ModeRead)
			res := vitalsResult{App: args[0], Stores: []storeStatus{}}
			wantG, wantA := st == "google" || st == "all", st == "apple" || st == "all"
			if wantG {
				if app.PlayPackage == "" {
					if st == "google" {
						return die(apperr.Newf(apperr.CodeNoPlayPackage, "app %q has no Google Play package", args[0]))
					}
				} else {
					m := orDefault(metric, "crash")
					if isAppleMetric {
						m = "crash"
					}
					p, err := loadPlayVitals(app.PlayPackage, m, days)
					if isInsufficient(err) {
						res.Google = &p
						res.Stores = append(res.Stores, insufficientStatus("google", err))
						rowOK()
					} else if err != nil {
						res.Stores = append(res.Stores, storeFailure("google", err))
						rowFailed(err, "google", args[0])
					} else {
						res.Google = &p
						res.Stores = append(res.Stores, storeStatus{Store: "google", Status: "ok"})
						rowOK()
					}
				}
			}
			if wantA {
				if app.ASCAppID == "" {
					if st == "apple" {
						return die(apperr.Newf(apperr.CodeNoASCID, "app %q has no App Store Connect id", args[0]))
					}
				} else {
					m := metric
					if isPlayMetric {
						m = ""
					}
					a, err := loadAppleVitals(app.ASCAppID, m)
					if isInsufficient(err) {
						res.Apple = &a
						res.Stores = append(res.Stores, insufficientStatus("apple", err))
						rowOK()
					} else if err != nil {
						res.Stores = append(res.Stores, storeFailure("apple", err))
						rowFailed(err, "apple", args[0])
					} else {
						res.Apple = &a
						res.Stores = append(res.Stores, storeStatus{Store: "apple", Status: "ok"})
						rowOK()
					}
				}
			}
			if len(res.Stores) == 0 {
				return die(apperr.Usage("app %q has no store id for the requested store", args[0]))
			}
			return render(res, func() { printVitals(res) })
		},
	}
	cmd.Flags().StringVar(&storeFlag, "store", "", "Store: "+storeUsage("both; follows --metric"))
	cmd.Flags().StringVar(&metric, "metric", "", "Google: crash|anr|startup|rendering|wakeups|wakelocks; Apple: launch|hangs|disk|memory|battery|termination|animation")
	cmd.Flags().IntVar(&days, "days", 28, "Window in days (Google series)")
	return cmd
}

// isInsufficient: the store has no vitals for the app (too few users, no data window). That is an answer, not a failure.
func isInsufficient(err error) bool {
	var e *apperr.Error
	return errors.As(err, &e) && e.Code == apperr.CodeVitalsUnavailable
}

func insufficientStatus(store string, err error) storeStatus {
	st := storeFailure(store, err)
	st.Status = "insufficient_data"
	return st
}

func storeFailure(store string, err error) storeStatus {
	e := apperr.Classify(err, store, nil)
	return storeStatus{Store: store, Status: "error", ErrorCode: e.Code, Message: oneLine(e.Message, 300)}
}

func loadPlayVitals(pkg, metric string, days int) (vitalsPlay, error) {
	kind, _ := play.VitalsKindByName(metric)
	c, err := newPlayClient()
	if err != nil {
		return vitalsPlay{}, err
	}
	s, err := c.QueryVitals(pkg, kind, days)
	if err != nil {
		return vitalsPlay{}, playVitalsErr(pkg, metric, err)
	}
	out := vitalsPlay{Package: pkg, Metric: metric, MetricSet: s.MetricSet, Days: days, Start: s.Start, End: s.End, Freshness: s.Freshness, Points: s.Points}
	if len(s.Points) == 0 {
		return out, apperr.Newf(apperr.CodeVitalsUnavailable, "vitals unavailable for %s (android %s): the app has no vitals data in this window", pkg, metric)
	}
	out.Latest = s.Points[len(s.Points)-1].Values
	return out, nil
}

func loadAppleVitals(appID, metric string) (vitalsApple, error) {
	c := newASCClient()
	out := vitalsApple{AppID: appID, Metric: metric, Metrics: []asc.PerfMetric{}, Signatures: []asc.DiagnosticSignature{}}
	all, err := c.GetPerfMetrics(appID)
	if err != nil {
		return out, appleVitalsErr(appID, orDefault(metric, "all"), err)
	}
	sel, hasSel := appleVitalsMetrics[metric]
	for _, m := range all {
		if !hasSel || strings.EqualFold(m.Category, sel.category) {
			out.Metrics = append(out.Metrics, m)
		}
	}
	if id, err := c.LatestBuildID(appID); err == nil && id != "" {
		out.BuildID = id
		if sigs, err := c.GetDiagnosticSignatures(id, sel.diag, 10); err == nil {
			out.Signatures = sigs
		}
	}
	if len(out.Metrics) == 0 && len(out.Signatures) == 0 {
		return out, apperr.Newf(apperr.CodeVitalsUnavailable, "vitals unavailable for ASC app %s (ios %s): no performance metrics or diagnostic signatures yet", appID, orDefault(metric, "all"))
	}
	return out, nil
}

func printVitals(r vitalsResult) {
	if g := r.Google; g != nil {
		fmt.Printf("GOOGLE %s %s (%s .. %s, data through %s)\n", g.Package, g.Metric, g.Start, g.End, g.Freshness)
		keys := make([]string, 0, len(g.Latest))
		for k := range g.Latest {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("  %-44s %v\n", k, g.Latest[k])
		}
	}
	if a := r.Apple; a != nil {
		fmt.Printf("APPLE app %s build %s\n", a.AppID, a.BuildID)
		for _, m := range a.Metrics {
			fmt.Printf("  %-12s %-28s %-12s %v %s %s\n", m.Category, m.Metric, m.Percentile, m.Value, m.Unit, m.Goal)
		}
		for _, s := range a.Signatures {
			fmt.Printf("  signature %-12s %.3f %s\n", s.Type, s.Weight, trim(s.Signature, 80))
		}
	}
	for _, s := range r.Stores {
		if s.Status != "ok" {
			fmt.Printf("%s: %s %s\n", s.Store, s.ErrorCode, s.Message)
		}
	}
}
