package asc

import "testing"

// MO-41: Apple analytics segments are tab-separated; read as CSV every line was a single column.
func TestParseAnalyticsSegmentTabSeparated(t *testing.T) {
	rows, err := parseAnalyticsSegment([]byte("Date\tTerritory\tCounts\n2026-12-12\tUS\t1\n2026-12-12\t\"NZ\t2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || len(rows[0]) != 3 || rows[1][0] != "2026-12-12" || rows[1][2] != "1" {
		t.Fatalf("tsv: %q", rows)
	}
	rows, err = parseAnalyticsSegment([]byte("Date,Counts\n2026-12-01,5\n"))
	if err != nil || len(rows) != 2 || len(rows[1]) != 2 || rows[1][1] != "5" {
		t.Fatalf("csv: %q %v", rows, err)
	}
}
