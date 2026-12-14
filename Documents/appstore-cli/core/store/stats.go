package store

import (
	"strconv"
	"strings"
)

var (
	installExact     = []string{"dailydeviceinstalls", "dailyuserinstalls", "installs", "appdownloads", "downloads", "totaldownloads", "firsttimedownloads"}
	installContains  = []string{"downloads", "install"}
	uninstallExact   = []string{"dailydeviceuninstalls", "dailyuseruninstalls", "uninstalls", "deletions", "deletion"}
	uninstallContain = []string{"uninstall", "deletion", "delete"}
	activeExact      = []string{"activedeviceinstalls", "activedevices", "activeinstalls", "devicesactive"}
	activeContains   = []string{"activedevice", "activedevices", "active devices"}
)

// ParseInstallStats parses a Play-style install report (one row per day, metric columns by name). A row without a
// date is not a daily stat and is dropped; a metric column the report does not have, or an empty cell, is nil,
// never a fabricated 0.
func ParseInstallStats(rows [][]string, source, app string) []InstallStat {
	if len(rows) == 0 {
		return nil
	}

	headers := rows[0]
	normalized := normalizeHeaders(headers)
	dimIndex, dimension := detectDimension(headers, normalized)
	installCol := metricColumn(normalized, installExact, installContains, "uninstall", "active", "upgrade", "update", "total")
	uninstallCol := metricColumn(normalized, uninstallExact, uninstallContain, "active", "total")
	activeCol := metricColumn(normalized, activeExact, activeContains)

	stats := make([]InstallStat, 0, max(0, len(rows)-1))
	for _, row := range rows[1:] {
		if rowEmpty(row) {
			continue
		}
		date := csvValue(row, normalized, "date", "processingdate")
		if date == "" {
			continue
		}
		stat := InstallStat{
			Source:        source,
			Date:          date,
			App:           firstValue(app, csvValue(row, normalized, "app", "appname", "packagename", "package", "bundleid")),
			Installs:      int64At(row, installCol),
			Uninstalls:    int64At(row, uninstallCol),
			ActiveDevices: int64At(row, activeCol),
			Dimension:     dimension,
		}
		if dimIndex >= 0 && dimIndex < len(row) {
			stat.DimValue = strings.TrimSpace(row[dimIndex])
		}
		if stat.DimValue == "" {
			stat.Dimension = ""
		}
		stats = append(stats, stat)
	}
	return stats
}

// ParseCrashStats parses a Play crash report; the Play overview CSV has daily crashes and ANRs but no crash rate, so a
// missing rate is nil, not 0.
func ParseCrashStats(rows [][]string, source, app string) []CrashStat {
	if len(rows) == 0 {
		return nil
	}

	headers := rows[0]
	normalized := normalizeHeaders(headers)
	dimIndex, dimension := detectDimension(headers, normalized)
	rateCol := metricColumn(normalized, []string{"crashrate", "dailycrashrate"}, []string{"crashrate"})
	crashCol := metricColumn(normalized, []string{"dailycrashes", "crashes"}, []string{"crashes", "crash"}, "rate", "free")

	stats := make([]CrashStat, 0, max(0, len(rows)-1))
	for _, row := range rows[1:] {
		if rowEmpty(row) {
			continue
		}
		date := csvValue(row, normalized, "date", "processingdate")
		if date == "" {
			continue
		}
		stat := CrashStat{
			Source:    source,
			Date:      date,
			App:       firstValue(app, csvValue(row, normalized, "app", "appname", "packagename", "package", "bundleid")),
			CrashRate: floatAt(row, rateCol),
			Crashes:   int64At(row, crashCol),
			Dimension: dimension,
		}
		if dimIndex >= 0 && dimIndex < len(row) {
			stat.DimValue = strings.TrimSpace(row[dimIndex])
		}
		if stat.DimValue == "" {
			stat.Dimension = ""
		}
		stats = append(stats, stat)
	}
	return stats
}

// MergeInstallStats joins stats with the same source, date, app and dimension value; a metric one group reports
// fills a nil in another (a reported value, 0 included, is never overwritten by a missing one).
func MergeInstallStats(groups ...[]InstallStat) []InstallStat {
	merged := make([]InstallStat, 0)
	index := map[string]int{}

	for _, group := range groups {
		for _, stat := range group {
			key := strings.Join([]string{stat.Source, stat.Date, stat.App, stat.Dimension, stat.DimValue}, "\x1f")
			if i, ok := index[key]; ok {
				current := merged[i]
				if current.Installs == nil {
					current.Installs = stat.Installs
				}
				if current.Uninstalls == nil {
					current.Uninstalls = stat.Uninstalls
				}
				if current.ActiveDevices == nil {
					current.ActiveDevices = stat.ActiveDevices
				}
				merged[i] = current
				continue
			}
			index[key] = len(merged)
			merged = append(merged, stat)
		}
	}
	return merged
}

func FilterInstallStatsMonth(stats []InstallStat, yearMonth string) []InstallStat {
	if strings.TrimSpace(yearMonth) == "" {
		return stats
	}
	filtered := make([]InstallStat, 0, len(stats))
	for _, stat := range stats {
		if matchesYearMonth(stat.Date, yearMonth) {
			filtered = append(filtered, stat)
		}
	}
	return filtered
}

func normalizeHeaders(headers []string) map[string]int {
	index := make(map[string]int, len(headers))
	for i, header := range headers {
		index[normalizeKey(header)] = i
	}
	return index
}

func detectDimension(headers []string, normalized map[string]int) (int, string) {
	for i, header := range headers {
		key := normalizeKey(header)
		if key == "" || isMetricHeader(key) {
			continue
		}
		if dimension := mapDimension(header, key); dimension != "" {
			return i, dimension
		}
	}
	return -1, ""
}

func isMetricHeader(key string) bool {
	switch key {
	case "date", "processingdate", "app", "appname", "packagename", "package", "bundleid",
		"dailydeviceinstalls", "dailydeviceuninstalls", "dailydeviceupgrades", "totaluserinstalls",
		"dailyuserinstalls", "dailyuseruninstalls", "activedeviceinstalls", "installevents",
		"updateevents", "uninstallevents", "dailycrashes", "dailyanrs", "crashes", "anrs",
		"crashrate", "dailycrashrate", "downloads", "appdownloads", "firsttimedownloads",
		"deletions", "deletion", "activeinstalls", "activedevices", "devicesactive":
		return true
	}
	return strings.Contains(key, "install") || strings.Contains(key, "uninstall") || strings.Contains(key, "crash") || strings.Contains(key, "download") || strings.Contains(key, "active") || strings.Contains(key, "delete") || strings.Contains(key, "anr")
}

func mapDimension(header, key string) string {
	switch {
	case strings.Contains(key, "country") || strings.Contains(key, "territory"):
		return "country"
	case strings.Contains(key, "device"):
		return "device"
	case strings.Contains(key, "osversion") || strings.Contains(key, "platformversion"):
		return "os_version"
	case strings.Contains(key, "appversion") || key == "version":
		return "app_version"
	case strings.Contains(key, "language") || strings.Contains(key, "locale"):
		return "language"
	case strings.Contains(key, "carrier"):
		return "carrier"
	case strings.Contains(key, "channel"):
		return "channel"
	}
	normalized := strings.Trim(strings.Join(strings.FieldsFunc(strings.ToLower(header), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}), "_"), "_")
	if normalized == "" {
		return ""
	}
	return normalized
}

func csvValue(row []string, normalized map[string]int, names ...string) string {
	for _, name := range names {
		if i, ok := normalized[normalizeKey(name)]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
	}
	return ""
}

// metricColumn finds a metric column: an exact header first, then the first header (in column order) that contains
// one of the parts and none of the excluded words. -1 means the report does not carry the metric.
func metricColumn(normalized map[string]int, exact []string, contains []string, exclude ...string) int {
	for _, name := range exact {
		if i, ok := normalized[normalizeKey(name)]; ok {
			return i
		}
	}
	best := -1
	for key, i := range normalized {
		if excluded(key, exclude) {
			continue
		}
		for _, part := range contains {
			if strings.Contains(key, normalizeKey(part)) && (best < 0 || i < best) {
				best = i
			}
		}
	}
	return best
}

func excluded(key string, words []string) bool {
	for _, w := range words {
		if strings.Contains(key, w) {
			return true
		}
	}
	return false
}

// int64At is the integer in column i, or nil when the column is absent, the cell is empty or not a number.
func int64At(row []string, i int) *int64 {
	if i < 0 || i >= len(row) {
		return nil
	}
	value := strings.TrimSpace(strings.ReplaceAll(row[i], ",", ""))
	if value == "" {
		return nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(value, 64)
		if ferr != nil {
			return nil
		}
		n = int64(f)
	}
	return &n
}

func floatAt(row []string, i int) *float64 {
	if i < 0 || i >= len(row) {
		return nil
	}
	value := strings.TrimSpace(strings.TrimSuffix(strings.ReplaceAll(row[i], ",", ""), "%"))
	if value == "" {
		return nil
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return nil
	}
	return &n
}

func normalizeKey(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func rowEmpty(row []string) bool {
	for _, value := range row {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}

func matchesYearMonth(date, yearMonth string) bool {
	return strings.HasPrefix(strings.ReplaceAll(strings.TrimSpace(date), "-", ""), strings.TrimSpace(yearMonth))
}

func firstValue(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
