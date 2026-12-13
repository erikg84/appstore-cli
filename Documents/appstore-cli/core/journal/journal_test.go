package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func useHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir() + "/state"
	t.Setenv("APPCTL_HOME", dir)
	return dir
}

func rec(i int, cmd, outcome string) Record {
	return Record{RunID: fmt.Sprintf("run-%04d", i), TS: time.Now().UTC().Add(time.Duration(i) * time.Millisecond).Format(time.RFC3339Nano),
		Host: "h", OSUser: "u", AppctlVersion: "t", Command: cmd, Args: []string{"--app", "venus"}, App: "venus", Store: "google", Mode: "applied", Outcome: outcome}
}

func TestAppendCreatesPrivateFilesAndQueryFilters(t *testing.T) {
	dir := useHome(t)
	for i, r := range []Record{rec(1, "upload", OutcomeOK), rec(2, "rollout halt", OutcomeFailed), rec(3, "submit", OutcomeRefused)} {
		r.ErrorCode = map[string]string{OutcomeFailed: "PLAY_ROLLOUT_IN_PROGRESS"}[r.Outcome]
		if i == 2 {
			r.App, r.Store = "iss-spotter", "apple"
		}
		if err := Append(r); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := os.Stat(dir)
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", st.Mode().Perm())
	}
	st, _ = os.Stat(Path())
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode().Perm())
	}
	all, err := Query(Filter{})
	if err != nil || all.Total != 3 || all.Records[0].Command != "submit" {
		t.Fatalf("%+v %v", all, err)
	}
	for name, f := range map[string]Filter{"app": {App: "iss-spotter"}, "store": {Store: "ios"}, "outcome": {Outcome: "failed"}, "command": {Command: "rollout"}, "code": {ErrorCode: "play_rollout_in_progress"}} {
		got, _ := Query(f)
		if got.Total != 1 {
			t.Errorf("%s filter: %d records", name, got.Total)
		}
	}
	if lim, _ := Query(Filter{Limit: 2}); len(lim.Records) != 2 || lim.Total != 3 {
		t.Fatalf("limit: %+v", lim)
	}
	if since, _ := Query(Filter{Since: time.Now().Add(time.Hour)}); since.Total != 0 {
		t.Fatal("since")
	}
}

func TestMissingJournalIsEmptyNotAnError(t *testing.T) {
	useHome(t)
	res, err := Query(Filter{})
	if err != nil || res.Total != 0 || res.Records == nil {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestConcurrentAppendsNeverInterleave(t *testing.T) {
	useHome(t)
	const writers, each = 24, 25
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				r := rec(w*1000+i, "upload", OutcomeOK)
				r.Notes = []string{strings.Repeat("x", 3000)} // larger than PIPE_BUF
				if err := Append(r); err != nil {
					t.Error(err)
				}
			}
		}(w)
	}
	wg.Wait()
	var buf bytes.Buffer
	n, err := Export(&buf)
	if err != nil || n != writers*each {
		t.Fatalf("exported %d lines, err %v", n, err)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("corrupt (interleaved) line: %v", err)
		}
		seen[r.RunID] = true
	}
	if len(seen) != writers*each {
		t.Fatalf("lost or duplicated records: %d", len(seen))
	}
}

func TestRotationKeepsHistoryQueryable(t *testing.T) {
	useHome(t)
	old := MaxBytes
	MaxBytes = 2000
	t.Cleanup(func() { MaxBytes = old })
	for i := 0; i < 40; i++ {
		if err := Append(rec(i, "upload", OutcomeOK)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(Path() + ".1"); err != nil {
		t.Fatalf("no rotated file: %v", err)
	}
	res, _ := Query(Filter{})
	if res.Total < 20 {
		t.Fatalf("rotation lost history: %d", res.Total)
	}
	st, _ := os.Stat(Path())
	if st.Size() > MaxBytes+1000 {
		t.Fatalf("current file not bounded: %d", st.Size())
	}
}

func TestQuerySkipsCorruptLines(t *testing.T) {
	useHome(t)
	_ = Append(rec(1, "upload", OutcomeOK))
	f, _ := os.OpenFile(Path(), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("not json\n")
	f.Close()
	res, err := Query(Filter{})
	if err != nil || res.Total != 1 || res.Skipped != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{"7d": now.AddDate(0, 0, -7), "24h": now.Add(-24 * time.Hour), "2w": now.AddDate(0, 0, -14), "2026-12-01": time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)} {
		got, err := ParseSince(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	if _, err := ParseSince("nonsense", now); err == nil {
		t.Fatal("want error")
	}
}

func TestUntilFilterAndFieldsRoundTrip(t *testing.T) {
	t.Setenv("APPCTL_HOME", t.TempDir())
	old := Record{RunID: "a", TS: "2026-01-01T00:00:00Z", Command: "upload", Outcome: OutcomeFailed, Fields: map[string]string{"expected_sha1": "AA:BB"},
		Artifact: &Artifact{Name: "x.aab", SignerSHA1: "CC:DD"}}
	newer := Record{RunID: "b", TS: "2026-06-01T00:00:00Z", Command: "upload", Outcome: OutcomeOK}
	for _, r := range []Record{old, newer} {
		if err := Append(r); err != nil {
			t.Fatal(err)
		}
	}
	until, _ := time.Parse(time.RFC3339, "2026-03-01T00:00:00Z")
	res, err := Query(Filter{Until: until})
	if err != nil || res.Total != 1 || res.Records[0].RunID != "a" {
		t.Fatalf("%+v %v", res, err)
	}
	if res.Records[0].Fields["expected_sha1"] != "AA:BB" || res.Records[0].Artifact.SignerSHA1 != "CC:DD" {
		t.Fatalf("%+v", res.Records[0])
	}
	if CanonStore("android") != "google" || CanonStore("ios") != "apple" {
		t.Fatal("CanonStore")
	}
}
