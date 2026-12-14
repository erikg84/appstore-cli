package store

import (
	"sort"
	"strings"
	"time"
)

// ReportInstance is one downloaded instance of a periodic store report: its processing date (YYYY-MM-DD) and its rows,
// header first.
type ReportInstance struct {
	ProcessingDate string
	Rows           [][]string
}

// appleBreakdownColumn maps an install breakdown to the Apple analytics column that carries it.
var appleBreakdownColumn = map[string]string{
	"country":     "territory",
	"device":      "device",
	"os_version":  "platformversion",
	"app_version": "appversion",
}

// AppleInstallBreakdownSupported reports whether Apple analytics can break installs down by this dimension.
func AppleInstallBreakdownSupported(breakdown string) bool {
	breakdown = strings.TrimSpace(breakdown)
	if breakdown == "" || breakdown == "overview" {
		return true
	}
	_, ok := appleBreakdownColumn[breakdown]
	return ok
}

// AppleInstallWindow is the processing-date window of the DAILY Apple analytics instances to read for a month
// (YYYYMM): the month plus the first days of the next one, because Apple restates a day in the instances processed in
// the following days. Without a month it is the last 31 days.
func AppleInstallWindow(yearMonth string, now time.Time) (from, to string) {
	yearMonth = strings.TrimSpace(yearMonth)
	if t, err := time.Parse("200601", yearMonth); err == nil {
		return t.Format("2006-01-02"), t.AddDate(0, 1, 5).Format("2006-01-02")
	}
	return now.UTC().AddDate(0, 0, -31).Format("2006-01-02"), ""
}

// ParseAppleInstallStats aggregates Apple's "App Downloads Standard" and "App Store Installation and Deletion
// Standard" DAILY instances into one row per day (and dimension value for a breakdown):
//
//   - installs: the Counts of first-time downloads and redownloads (updates and restores are not installs);
//   - uninstalls: the Counts of Delete events;
//   - activeDevices: nil, Apple's analytics reports have no active-device figure.
//
// A day Apple restates appears in several instances; only the newest instance that contains the day is used, so a day
// is never counted twice. A metric whose report has no rows for that day is nil (unknown), never 0; a 0 means the
// report covers the day and counted none. A day neither report covers produces no row at all.
func ParseAppleInstallStats(downloads, deletions []ReportInstance, app, breakdown string) []InstallStat {
	breakdown = strings.TrimSpace(breakdown)
	dimCol, dimension := "", ""
	if breakdown != "" && breakdown != "overview" {
		col, ok := appleBreakdownColumn[breakdown]
		if !ok {
			return nil
		}
		dimCol, dimension = col, breakdown
	}

	installs := sumAppleCounts(downloads, dimCol, func(get func(string) string) bool {
		switch normalizeKey(get("downloadtype")) {
		case "firsttimedownload", "redownload":
			return true
		}
		return false
	})
	deletes := sumAppleCounts(deletions, dimCol, func(get func(string) string) bool {
		return normalizeKey(get("event")) == "delete"
	})

	type key struct{ date, dim string }
	keys := map[key]bool{}
	if dimCol == "" {
		for date := range installs.covered {
			keys[key{date, ""}] = true
		}
		for date := range deletes.covered {
			keys[key{date, ""}] = true
		}
	} else {
		for k := range installs.counts {
			keys[key{k.date, k.dim}] = true
		}
		for k := range deletes.counts {
			keys[key{k.date, k.dim}] = true
		}
	}

	value := func(s appleSums, date, dim string) *int64 {
		if !s.covered[date] {
			return nil
		}
		n := s.counts[appleKey{date, dim}]
		return &n
	}

	stats := make([]InstallStat, 0, len(keys))
	for k := range keys {
		stat := InstallStat{
			Source:     "ios",
			Date:       k.date,
			App:        app,
			Installs:   value(installs, k.date, k.dim),
			Uninstalls: value(deletes, k.date, k.dim),
		}
		if k.dim != "" {
			stat.Dimension, stat.DimValue = dimension, k.dim
		}
		stats = append(stats, stat)
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].Date == stats[j].Date {
			return stats[i].DimValue < stats[j].DimValue
		}
		return stats[i].Date < stats[j].Date
	})
	return stats
}

type appleKey struct{ date, dim string }

type appleSums struct {
	covered map[string]bool    // event dates the report has rows for
	counts  map[appleKey]int64 // summed Counts of the matching rows
}

func sumAppleCounts(instances []ReportInstance, dimCol string, match func(get func(string) string) bool) appleSums {
	sums := appleSums{covered: map[string]bool{}, counts: map[appleKey]int64{}}
	ordered := append([]ReportInstance(nil), instances...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].ProcessingDate > ordered[j].ProcessingDate })

	for _, inst := range ordered {
		if len(inst.Rows) < 2 {
			continue
		}
		normalized := normalizeHeaders(inst.Rows[0])
		dateCol, ok := normalized["date"]
		if !ok {
			continue
		}
		countCol := metricColumn(normalized, []string{"counts", "count"}, nil)
		if countCol < 0 {
			continue
		}
		claimed := map[string]bool{}
		for _, row := range inst.Rows[1:] {
			if rowEmpty(row) || dateCol >= len(row) {
				continue
			}
			date := strings.TrimSpace(row[dateCol])
			if date == "" {
				continue
			}
			if sums.covered[date] && !claimed[date] {
				continue // a newer instance already restated this day
			}
			sums.covered[date], claimed[date] = true, true
			get := func(name string) string { return csvValue(row, normalized, name) }
			if !match(get) {
				continue
			}
			dim := ""
			if dimCol != "" {
				dim = get(dimCol)
			}
			if n := int64At(row, countCol); n != nil {
				sums.counts[appleKey{date, dim}] += *n
			}
		}
	}
	return sums
}
