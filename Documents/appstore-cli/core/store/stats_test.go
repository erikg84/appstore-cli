package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func tsv(lines ...string) [][]string {
	out := [][]string{}
	for _, l := range lines {
		out = append(out, strings.Split(l, "\t"))
	}
	return out
}

const dlHeader = "Date\tApp Name\tApp Apple Identifier\tDownload Type\tApp Version\tDevice\tPlatform Version\tSource Type\tPage Type\tPre-Order\tTerritory\tCounts"
const delHeader = "Date\tApp Name\tApp Apple Identifier\tEvent\tDownload Type\tApp Version\tDevice\tPlatform Version\tSource Type\tPage Type\tApp Download Date\tTerritory\tCounts\tUnique Devices"

func n(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// MO-41: a tab-separated Apple report read as one column produced a row with an empty date and zeros. A row without a
// date is not a stat, and a metric column that is absent is nil, never 0.
func TestParseInstallStatsNeverFabricatesZeros(t *testing.T) {
	oneColumn := [][]string{{dlHeader}, {"2026-11-08\tCabinet Doors\t1\tFirst-time download\t3.5.0\tiPhone\tiOS 26.6\tsearch\tNo page\t\tUS\t1"}}
	if got := ParseInstallStats(oneColumn, "ios", "cabinet-doors"); len(got) != 0 {
		t.Fatalf("an undated row must be dropped, got %+v", got)
	}

	play := [][]string{
		{"Date", "Package Name", "Daily Device Installs", "Daily Device Uninstalls", "Daily Device Upgrades", "Total User Installs", "Daily User Installs", "Daily User Uninstalls", "Active Device Installs"},
		{"2026-12-01", "com.x", "2", "0", "1", "50", "2", "0", "21"},
		{"2026-12-02", "com.x", "", "0", "0", "50", "", "0", "21"},
		{"", "com.x", "9", "9", "9", "9", "9", "9", "9"},
	}
	got := ParseInstallStats(play, "android", "cabinet-doors")
	if len(got) != 2 {
		t.Fatalf("rows: %+v", got)
	}
	if n(got[0].Installs) != int64(2) || n(got[0].Uninstalls) != int64(0) || n(got[0].ActiveDevices) != int64(21) {
		t.Fatalf("real values (a real 0 stays 0): %+v", got[0])
	}
	if got[1].Installs != nil {
		t.Fatalf("an empty cell is unknown, not 0: %+v", got[1])
	}

	// a report without an active-devices column: null in JSON
	noActive := [][]string{{"Date", "Daily Device Installs", "Daily Device Uninstalls"}, {"2026-12-01", "3", "1"}}
	b, _ := json.Marshal(ParseInstallStats(noActive, "android", "a"))
	if !strings.Contains(string(b), `"activeDevices":null`) || !strings.Contains(string(b), `"installs":3`) {
		t.Fatalf("json: %s", b)
	}
	// the uninstall column is never read as installs
	onlyUninstalls := [][]string{{"Date", "Daily Device Uninstalls"}, {"2026-12-01", "4"}}
	if s := ParseInstallStats(onlyUninstalls, "android", "a"); s[0].Installs != nil || n(s[0].Uninstalls) != int64(4) {
		t.Fatalf("uninstalls taken as installs: %+v", s[0])
	}
}

func TestParseCrashStatsRateIsNullWhenAbsent(t *testing.T) {
	rows := [][]string{{"Date", "Package Name", "Daily Crashes", "Daily ANRs"}, {"2026-01-20", "com.x", "1", "0"}, {"", "com.x", "5", "5"}}
	got := ParseCrashStats(rows, "android", "a")
	if len(got) != 1 || got[0].CrashRate != nil || n(got[0].Crashes) != int64(1) {
		t.Fatalf("crash: %+v", got)
	}
}

func TestMergeInstallStatsKeepsRealZero(t *testing.T) {
	zero, five := int64(0), int64(5)
	a := []InstallStat{{Source: "ios", Date: "d", Installs: &zero}}
	b := []InstallStat{{Source: "ios", Date: "d", Installs: &five, Uninstalls: &five}}
	m := MergeInstallStats(a, b)
	if len(m) != 1 || n(m[0].Installs) != int64(0) || n(m[0].Uninstalls) != int64(5) || m[0].ActiveDevices != nil {
		t.Fatalf("merge: %+v", m)
	}
}

func TestParseAppleInstallStats(t *testing.T) {
	downloads := []ReportInstance{
		{ProcessingDate: "2026-12-13", Rows: tsv(dlHeader,
			"2026-12-11\tCD\t1\tFirst-time download\t5.0.0\tiPhone\tiOS 27.2\tsearch\tNo page\t\tUS\t2",
			"2026-12-11\tCD\t1\tRedownload\t5.0.0\tiPad\tiOS 27.2\tsearch\tNo page\t\tNZ\t1",
			"2026-12-11\tCD\t1\tAuto-update\t5.0.0\tiPad\tiOS 27.2\tsearch\tNo page\t\tNZ\t7",
			"2026-12-12\tCD\t1\tFirst-time download\t5.0.0\tiPhone\tiOS 27.2\tsearch\tNo page\t\tUS\t1",
		)},
		// older instance restating 2026-12-11 with a smaller count: the newest instance wins, never summed twice
		{ProcessingDate: "2026-12-12", Rows: tsv(dlHeader,
			"2026-12-11\tCD\t1\tFirst-time download\t5.0.0\tiPhone\tiOS 27.2\tsearch\tNo page\t\tUS\t1",
			"2026-12-10\tCD\t1\tAuto-update\t5.0.0\tiPhone\tiOS 27.2\tsearch\tNo page\t\tUS\t3",
		)},
	}
	deletions := []ReportInstance{{ProcessingDate: "2026-12-13", Rows: tsv(delHeader,
		"2026-12-12\tCD\t1\tDelete\t\t5.0.0\tiPhone\tiOS 27.2\t\t\t2026-11-26\tUS\t1\t1",
		"2026-12-12\tCD\t1\tInstall\tManual update\t5.0.0\tiPhone\tiOS 27.2\t\t\t\tUS\t4\t4",
	)}}

	got := ParseAppleInstallStats(downloads, deletions, "cabinet-doors", "overview")
	want := map[string][2]any{
		"2026-12-10": {int64(0), nil},      // covered by the downloads report (updates only): a real 0; deletions unknown
		"2026-12-11": {int64(3), nil},      // 2 first-time + 1 redownload from the newest instance
		"2026-12-12": {int64(1), int64(1)}, // both reports cover it
	}
	if len(got) != len(want) {
		t.Fatalf("rows: %+v", got)
	}
	for _, s := range got {
		w, ok := want[s.Date]
		if !ok || n(s.Installs) != w[0] || n(s.Uninstalls) != w[1] || s.ActiveDevices != nil || s.Source != "ios" || s.Dimension != "" {
			t.Fatalf("%s: installs=%v uninstalls=%v active=%v want %v", s.Date, n(s.Installs), n(s.Uninstalls), n(s.ActiveDevices), w)
		}
	}

	byCountry := ParseAppleInstallStats(downloads, deletions, "cabinet-doors", "country")
	if len(byCountry) != 3 || byCountry[0].Dimension != "country" || byCountry[0].DimValue != "NZ" || n(byCountry[0].Installs) != int64(1) {
		t.Fatalf("country: %+v", byCountry)
	}

	if s := ParseAppleInstallStats(nil, nil, "a", "overview"); len(s) != 0 {
		t.Fatalf("no data is no rows: %+v", s)
	}
	if s := ParseAppleInstallStats(downloads, deletions, "a", "carrier"); s != nil || AppleInstallBreakdownSupported("carrier") {
		t.Fatalf("carrier has no Apple column")
	}
}

func TestAppleInstallWindow(t *testing.T) {
	from, to := AppleInstallWindow("202612", time.Time{})
	if from != "2026-12-01" || to != "2027-01-06" {
		t.Fatalf("month: %s %s", from, to)
	}
	from, to = AppleInstallWindow("", time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	if from != "2026-11-13" || to != "" {
		t.Fatalf("default: %s %s", from, to)
	}
}
