package cmd

import (
	"fmt"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
)

// runState is everything one appctl invocation learns that the central
// handler (execute.go) needs for the envelope and the journal. Commands feed
// it through the small helpers below; they never print envelopes themselves.
type runState struct {
	id    string
	start time.Time

	mode      string
	result    any
	hasResult bool
	warnings  []envelope.Warning

	app, store string
	upstream   journal.Upstream
	artifact   *journal.Artifact
	notes      []string

	// needsYes is set when a mutating command stopped at its dry run because
	// --yes was not given (and --dry-run was not asked for explicitly).
	needsYes bool

	rowsOK, rowsFailed int
	rowErrs            []*apperr.Error

	helped bool
}

// cur is the run in progress. appctl executes one command per process; tests
// replace it through execute().
var cur = &runState{mode: envelope.ModeRead}

func newRun() *runState {
	now := time.Now()
	return &runState{id: envelope.NewRunID(now), start: now, mode: envelope.ModeRead}
}

// setMode records how far the command went (read|dry-run|validate|applied).
func setMode(mode string) { cur.mode = mode }

// setApp records the app alias the command acted on (for journal and hints).
func setApp(alias string) {
	if alias != "" {
		cur.app = alias
	}
}

// setStore records the store: "apple" or "google" (helps classify generic errors).
func setStore(store string) {
	switch store {
	case "ios", "app-store":
		store = "apple"
	case "android", "play", "google-play":
		store = "google"
	}
	cur.store = store
}

// warn adds a non-fatal observation to the envelope.
func warn(code, message string) {
	cur.warnings = append(cur.warnings, envelope.Warning{Code: code, Message: message})
}

// warnNext adds a warning that carries next actions (real appctl commands with the reason).
func warnNext(code, message string, next ...apperr.NextAction) {
	cur.warnings = append(cur.warnings, envelope.Warning{Code: code, Message: message, NextActions: next})
}

// note adds a free-text note to the journal record.
func note(text string) { cur.notes = append(cur.notes, text) }

// markNeedsYes flags that nothing was applied because --yes was missing.
func markNeedsYes(yes, dryRun bool) {
	if !yes && !dryRun {
		cur.needsYes = true
	}
}

// rowOK / rowFailed track parts of a multi-part read (several apps/stores).
// A mix of both makes the run a partial success (exit 7).
func rowOK() { cur.rowsOK++ }

func rowFailed(err error, store, app string) {
	cur.rowsFailed++
	e := apperr.Classify(err, store, map[string]string{"app": app})
	cur.rowErrs = append(cur.rowErrs, e)
	warn(e.Code, fmt.Sprintf("%s (%s): %s", app, store, e.Message))
}

// recordUpstream lets a command fill journal upstream ids.
func recordUpstream(fn func(u *journal.Upstream)) { fn(&cur.upstream) }
