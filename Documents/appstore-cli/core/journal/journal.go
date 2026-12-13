// Package journal is appctl's append-only publish journal: one JSON line per
// mutating or validating command invocation, successful or not. It never
// stores secrets (see core/redact) and write failures are the caller's to
// downgrade to warnings.
package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SchemaVersion of journal records.
const SchemaVersion = 1

// MaxBytes is the size at which journal.jsonl rotates to journal.jsonl.1.
var MaxBytes int64 = 10 << 20

// Keep is how many rotated files are retained (journal.jsonl.1 .. .N).
const Keep = 5

// Outcomes.
const (
	OutcomeOK      = "ok"
	OutcomeRefused = "refused"
	OutcomeFailed  = "failed"
)

// Artifact describes the build file a command acted on.
type Artifact struct {
	Name         string `json:"name"` // base name only
	SHA256       string `json:"sha256,omitempty"`
	Size         int64  `json:"size,omitempty"`
	Package      string `json:"package,omitempty"`      // Android applicationId / iOS bundle id
	VersionName  string `json:"version_name,omitempty"` // marketing version
	VersionCode  int64  `json:"version_code,omitempty"` // Android
	BuildVersion string `json:"build_version,omitempty"`
	// SignerSHA1 / SignerSHA256 are the fingerprints (colon-separated, upper
	// case) of the certificate the bundle is signed with (Play uploads).
	SignerSHA1   string `json:"signer_sha1,omitempty"`
	SignerSHA256 string `json:"signer_sha256,omitempty"`
}

// Upstream holds the store-side identifiers a run produced or touched.
type Upstream struct {
	PlayEditID         string   `json:"play_edit_id,omitempty"`
	VersionCodes       []int64  `json:"version_codes,omitempty"`
	Track              string   `json:"track,omitempty"`
	ReleaseStatus      string   `json:"release_status,omitempty"`
	RolloutFraction    *float64 `json:"rollout_fraction,omitempty"`
	ASCVersionID       string   `json:"asc_version_id,omitempty"`
	ASCBuildID         string   `json:"asc_build_id,omitempty"`
	BuildProcessing    string   `json:"build_processing_state,omitempty"`
	ReviewSubmissionID string   `json:"review_submission_id,omitempty"`
	SubmissionState    string   `json:"submission_state,omitempty"`
}

// Record is one journal line.
type Record struct {
	SchemaVersion int       `json:"schema_version"`
	RunID         string    `json:"run_id"`
	TS            string    `json:"ts"`
	Host          string    `json:"host"`
	OSUser        string    `json:"os_user"`
	AppctlVersion string    `json:"appctl_version"`
	Command       string    `json:"command"`
	Args          []string  `json:"args"`
	App           string    `json:"app,omitempty"`
	Store         string    `json:"store,omitempty"`
	Mode          string    `json:"mode"`
	Outcome       string    `json:"outcome"`
	ErrorCode     string    `json:"error_code,omitempty"`
	ErrorMessage  string    `json:"error_message,omitempty"`
	Upstream      *Upstream `json:"upstream,omitempty"`
	Artifact      *Artifact `json:"artifact,omitempty"`
	DurationMS    int64     `json:"duration_ms"`
	StoreCalls    int64     `json:"store_calls"`
	Notes         []string  `json:"notes,omitempty"`
	// Fields are structured facts extracted from the failure (for example
	// expected_sha1/found_sha1 of PLAY_WRONG_SIGNING_KEY); never secrets.
	Fields map[string]string `json:"fields,omitempty"`
}

// Dir returns the state directory: $APPCTL_HOME or ~/.local/state/appctl.
func Dir() string {
	if d := os.Getenv("APPCTL_HOME"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".local", "state", "appctl")
}

// Path returns the journal file path.
func Path() string { return filepath.Join(Dir(), "journal.jsonl") }

// Append writes one record. The directory is created 0700 and the file 0600;
// a lock file serialises concurrent appctl processes so lines never interleave.
func Append(rec Record) error {
	if rec.SchemaVersion == 0 {
		rec.SchemaVersion = SchemaVersion
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(dir, "journal.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	path := Path()
	if st, err := os.Stat(path); err == nil && st.Size()+int64(len(line)) > MaxBytes {
		rotate(path)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func rotate(path string) {
	_ = os.Remove(fmt.Sprintf("%s.%d", path, Keep))
	for i := Keep - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", path, i), fmt.Sprintf("%s.%d", path, i+1))
	}
	_ = os.Rename(path, path+".1")
}

// files returns journal files oldest first (rotated ones, then the current).
func files() []string {
	base := Path()
	var out []string
	for i := Keep; i >= 1; i-- {
		p := fmt.Sprintf("%s.%d", base, i)
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	if _, err := os.Stat(base); err == nil {
		out = append(out, base)
	}
	return out
}

// Filter selects records. Zero fields match everything.
type Filter struct {
	App, Store, Command, Outcome, ErrorCode string
	Since, Until                            time.Time
	Limit                                   int // 0 = no limit
}

func (f Filter) match(r Record) bool {
	if f.App != "" && !strings.EqualFold(r.App, f.App) {
		return false
	}
	if f.Store != "" && !storeEq(r.Store, f.Store) {
		return false
	}
	if f.Command != "" && !(r.Command == f.Command || strings.HasPrefix(r.Command, f.Command+" ")) {
		return false
	}
	if f.Outcome != "" && !strings.EqualFold(r.Outcome, f.Outcome) {
		return false
	}
	if f.ErrorCode != "" && !strings.EqualFold(r.ErrorCode, f.ErrorCode) {
		return false
	}
	if !f.Since.IsZero() {
		ts, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil || ts.Before(f.Since) {
			return false
		}
	}
	if !f.Until.IsZero() {
		ts, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil || ts.After(f.Until) {
			return false
		}
	}
	return true
}

// storeEq treats google/android/play and apple/ios/app-store as aliases.
func storeEq(a, b string) bool { return canonStore(a) == canonStore(b) }

func canonStore(s string) string {
	switch strings.ToLower(s) {
	case "google", "android", "play", "google-play":
		return "google"
	case "apple", "ios", "app-store":
		return "apple"
	}
	return strings.ToLower(s)
}

// QueryResult is the outcome of reading the journal.
type QueryResult struct {
	Path    string   `json:"path"`
	Total   int      `json:"total_matching"`
	Skipped int      `json:"skipped_unparseable_lines"`
	Records []Record `json:"records"` // newest first
}

// Query reads the journal (including rotated files) and returns matching
// records, newest first. A missing journal is an empty result, not an error.
func Query(f Filter) (QueryResult, error) {
	res := QueryResult{Path: Path(), Records: []Record{}}
	var all []Record
	for _, p := range files() {
		fh, err := os.Open(p)
		if err != nil {
			return res, err
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var r Record
			if json.Unmarshal([]byte(line), &r) != nil {
				res.Skipped++
				continue
			}
			if f.match(r) {
				all = append(all, r)
			}
		}
		err = sc.Err()
		fh.Close()
		if err != nil {
			return res, err
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].TS > all[j].TS })
	res.Total = len(all)
	if f.Limit > 0 && len(all) > f.Limit {
		all = all[:f.Limit]
	}
	if len(all) > 0 {
		res.Records = all
	}
	return res, nil
}

// Export copies every journal line, oldest first, to w (JSON Lines).
func Export(w io.Writer) (int, error) {
	n := 0
	for _, p := range files() {
		fh, err := os.Open(p)
		if err != nil {
			return n, err
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if _, err := io.WriteString(w, line+"\n"); err != nil {
				fh.Close()
				return n, err
			}
			n++
		}
		fh.Close()
	}
	return n, nil
}

// ParseSince accepts a duration ("24h", "7d", "2w"), a date (2026-12-01) or
// an RFC3339 timestamp.
func ParseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if n := len(s); n > 1 {
		unit := s[n-1]
		if unit == 'd' || unit == 'w' {
			var v int
			if _, err := fmt.Sscanf(s[:n-1], "%d", &v); err == nil {
				days := v
				if unit == 'w' {
					days = v * 7
				}
				return now.AddDate(0, 0, -days), nil
			}
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse --since %q (use 24h, 7d, 2026-12-01 or RFC3339)", s)
}

// Writable reports whether the journal directory can be created and locked
// (used by `appctl diag`). It writes nothing to journal.jsonl.
func Writable() error {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(dir, "journal.lock"))
	if err != nil {
		return err
	}
	unlock()
	return nil
}

// CanonStore maps google/android/play to "google" and apple/ios/app-store to "apple".
func CanonStore(s string) string { return canonStore(s) }
