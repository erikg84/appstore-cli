package cmd

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/store"
	"github.com/spf13/cobra"
)

func newInstallsCmd() *cobra.Command {
	var storeFlag string
	var breakdown string

	cmd := &cobra.Command{
		Use:   "installs <app> [YYYYMM]",
		Short: "Show install and download stats for an app",
		Long: `Fetch install/download statistics from App Store Connect analytics and
Google Play install reports, one row per store and day.

iOS reads the DAILY instances of Apple's "App Downloads Standard" and "App Store
Installation and Deletion Standard" analytics reports (tab-separated): installs
are first-time downloads plus redownloads, uninstalls are Delete events, and a
day Apple restates is taken from the newest instance only. Apple has no active
device figure, so activeDevices is null for iOS. Android reads the Play install
report CSV from the bulk-reports bucket.

A metric a store does not report for a day is null ("-" in the table), never 0;
a store that answers with no rows adds IOS_INSTALLS_NO_DATA or
ANDROID_INSTALLS_NO_DATA instead of a row of zeros. With --store both a store
that fails while the other answers makes the run partial (exit 7).

Breakdowns: Android has country, device, os_version, app_version, language and
carrier; iOS has country, device, os_version and app_version.`,
		Example: `  appctl installs venus
  appctl installs venus 202512 --store android
  appctl installs venus 202512 --store android --breakdown country
  appctl installs venus --output json`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := appByAlias(args[0])
			if err != nil {
				return die(err)
			}
			yearMonth := ""
			if len(args) > 1 {
				yearMonth = args[1]
			}
			storeName, err := normalizeStore(storeFlag)
			if err != nil {
				return die(err)
			}
			if strings.TrimSpace(breakdown) == "" {
				breakdown = "overview"
			}

			var stats []store.InstallStat
			if serverAddr != "" {
				query := url.Values{}
				query.Set("store", storeName)
				query.Set("month", yearMonth)
				query.Set("breakdown", breakdown)
				if err := fetchServerJSON("/api/v1/apps/"+args[0]+"/installs", query, &stats); err != nil {
					return die(err)
				}
			} else {
				stats, err = loadInstallStats(app, args[0], storeName, yearMonth, breakdown)
				if err != nil {
					return die(err)
				}
			}

			sort.Slice(stats, func(i, j int) bool {
				if stats[i].Date == stats[j].Date {
					if stats[i].Source == stats[j].Source {
						if stats[i].Dimension == stats[j].Dimension {
							return stats[i].DimValue < stats[j].DimValue
						}
						return stats[i].Dimension < stats[j].Dimension
					}
					return stats[i].Source < stats[j].Source
				}
				return stats[i].Date < stats[j].Date
			})

			return render(stats, func() {
				if !noHeader {
					fmt.Printf("%-8s %-12s %-16s %-10s %-12s %-14s %-12s %s\n", "STORE", "DATE", "APP", "INSTALLS", "UNINSTALLS", "ACTIVE", "DIMENSION", "VALUE")
				}
				for _, stat := range stats {
					fmt.Printf("%-8s %-12s %-16s %-10s %-12s %-14s %-12s %s\n",
						stat.Source,
						trim(stat.Date, 12),
						trim(stat.App, 16),
						fmtCount(stat.Installs),
						fmtCount(stat.Uninstalls),
						fmtCount(stat.ActiveDevices),
						trim(stat.Dimension, 12),
						trim(stat.DimValue, 24),
					)
				}
			})
		},
	}

	cmd.Flags().StringVar(&storeFlag, "store", "both", storeUsage("both"))
	cmd.Flags().StringVar(&breakdown, "breakdown", "overview", "Android breakdown: overview, country, device, os_version, app_version, language, or carrier")
	return cmd
}

// loadInstallStats reads the requested stores. With --store both a store that fails while the other answers is a
// partial result (exit 7, the failure in warnings[]); a store that answers with no rows is IOS_INSTALLS_NO_DATA /
// ANDROID_INSTALLS_NO_DATA, never a row of zeros.
func loadInstallStats(app config.App, alias, storeName, yearMonth, breakdown string) ([]store.InstallStat, error) {
	stats := []store.InstallStat{}
	both := storeName == "both"

	if wantsIOS(storeName) {
		if strings.TrimSpace(app.ASCAppID) == "" {
			if !both {
				return nil, apperr.Newf(apperr.CodeNoASCID, "app %q has no App Store Connect id", alias)
			}
		} else if !store.AppleInstallBreakdownSupported(breakdown) {
			if !both {
				return nil, apperr.Usage("Apple analytics has no %q breakdown for installs (it has overview, country, device, os_version, app_version)", breakdown)
			}
			warn("IOS_INSTALLS_NO_DATA", fmt.Sprintf("Apple analytics has no %q breakdown for installs: no iOS rows (overview, country, device, os_version and app_version exist)", breakdown))
		} else {
			iosStats, err := loadIOSInstallStats(app.ASCAppID, alias, yearMonth, breakdown)
			switch {
			case err != nil && !both:
				return nil, analyticsErr(err)
			case err != nil:
				rowFailed(analyticsErr(err), "apple", alias)
			default:
				rowOK()
				if len(iosStats) == 0 {
					warn("IOS_INSTALLS_NO_DATA", "Apple analytics has no download or deletion rows for "+alias+" in "+installWindowText(yearMonth)+": no iOS rows are returned (unknown, not 0); new reports need up to 48 hours after the analytics request was created")
				}
				stats = append(stats, iosStats...)
			}
		}
	}
	if wantsAndroid(storeName) {
		if app.PlayPackage == "" {
			if !both {
				return nil, apperr.Newf(apperr.CodeNoPlayPackage, "app %q has no Google Play package", alias)
			}
		} else {
			rows, err := loadAndroidInstallRows(app.PlayPackage, yearMonth, breakdown)
			switch {
			case err != nil && !both:
				return nil, playReportsErr(err)
			case err != nil:
				rowFailed(playReportsErr(err), "google", alias)
			default:
				rowOK()
				androidStats := store.ParseInstallStats(rows, "android", alias)
				if len(androidStats) == 0 {
					warn("ANDROID_INSTALLS_NO_DATA", "the Play install report for "+alias+" has no dated rows in "+installWindowText(yearMonth)+": no Android rows are returned (unknown, not 0)")
				}
				stats = append(stats, androidStats...)
			}
		}
	}
	return stats, nil
}

func loadAndroidInstallRows(pkg, yearMonth, breakdown string) ([][]string, error) {
	client, err := playClient()
	if err != nil {
		return nil, err
	}
	return client.DownloadInstallStats(pkg, yearMonth, breakdown)
}

func installWindowText(yearMonth string) string {
	if strings.TrimSpace(yearMonth) == "" {
		return "the latest period"
	}
	return yearMonth
}

// loadIOSInstallStats reads the DAILY instances of Apple's download and installation/deletion analytics reports in
// the month's window (store.AppleInstallWindow) and aggregates them per day (store.ParseAppleInstallStats). The
// deletion report is optional: when it cannot be read, uninstalls are null.
func loadIOSInstallStats(appID, appName, yearMonth, breakdown string) ([]store.InstallStat, error) {
	from, to := store.AppleInstallWindow(yearMonth, time.Now())
	c := newAnalyticsClient()
	downloads, err := c.AnalyticsDailyInstances(appID, asc.ReportAppDownloads, from, to, appleInstallInstanceCap)
	if err != nil {
		return nil, fmt.Errorf("ios download stats unavailable: %w", err)
	}
	deletions, err := c.AnalyticsDailyInstances(appID, asc.ReportInstallationDeletion, from, to, appleInstallInstanceCap)
	if err != nil {
		warn("IOS_UNINSTALLS_UNAVAILABLE", "the Apple installation and deletion report could not be read ("+oneLine(err.Error(), 160)+"): iOS uninstalls are null")
		deletions = nil
	}
	stats := store.ParseAppleInstallStats(downloads, deletions, appName, breakdown)
	return store.FilterInstallStatsMonth(stats, yearMonth), nil
}

// appleInstallInstanceCap bounds the DAILY instances read per report (a month plus its restatement days).
const appleInstallInstanceCap = 40

// fmtCount prints a nullable count; "-" is unknown (null), 0 is a real zero.
func fmtCount(n *int64) string {
	if n == nil {
		return "-"
	}
	return fmt.Sprint(*n)
}

func fmtRate(f *float64) string {
	if f == nil {
		return "-"
	}
	return fmt.Sprintf("%.4f", *f)
}
