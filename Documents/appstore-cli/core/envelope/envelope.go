// Package envelope defines the machine-readable response every appctl
// command emits with `-o json` (schema_version "2").
package envelope

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
)

// SchemaVersion is the envelope contract version.
const SchemaVersion = "2"

// Verdicts.
const (
	Pass = "pass"
	Warn = "warn"
	Fail = "fail"
)

// Modes say how far a command went.
const (
	ModeRead     = "read"     // only read from the stores
	ModeDryRun   = "dry-run"  // planned only, nothing sent that changes state
	ModeValidate = "validate" // validated with the store and discarded (or store-side validation)
	ModeApplied  = "applied"  // changed state at a store
)

// Warning is a non-fatal observation.
type Warning struct {
	Code        string              `json:"code"`
	Message     string              `json:"message"`
	NextActions []apperr.NextAction `json:"next_actions,omitempty"`
}

// Meta describes the run itself.
type Meta struct {
	AppctlVersion string `json:"appctl_version"`
	RunID         string `json:"run_id"`
	StartedAt     string `json:"started_at"`
	DurationMS    int64  `json:"duration_ms"`
	Host          string `json:"host"`
	StoreCalls    int64  `json:"store_calls"`
}

// Envelope is the single JSON object written to stdout.
type Envelope struct {
	SchemaVersion string        `json:"schema_version"`
	Verdict       string        `json:"verdict"`
	Command       string        `json:"command"`
	Mode          string        `json:"mode"`
	Result        any           `json:"result"`
	Warnings      []Warning     `json:"warnings"`
	Error         *apperr.Error `json:"error,omitempty"`
	Meta          Meta          `json:"meta"`
}

// Marshal renders the envelope as indented JSON.
func (e Envelope) Marshal() []byte {
	if e.Warnings == nil {
		e.Warnings = []Warning{}
	}
	data, err := encode(e)
	if err != nil {
		// A result that cannot be encoded must not hide the run: degrade to a
		// failure envelope that says why.
		e.Result = nil
		e.Verdict = Fail
		e.Error = apperr.New(apperr.CodeUnknownError, "result could not be encoded as JSON: "+err.Error())
		data, _ = encode(e)
	}
	return data
}

// encode renders indented JSON without HTML escaping (commands like
// `keytool ... <path>` stay readable) and with a trailing newline.
func encode(e Envelope) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(e); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// NewRunID returns a sortable unique id: UTC timestamp plus 4 random bytes.
func NewRunID(now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b[:])
}

// Host returns the machine's hostname ("unknown" when unavailable).
func Host() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}
