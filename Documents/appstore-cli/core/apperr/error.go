// Package apperr is appctl's typed error model: a stable error code, a
// category (which fixes the process exit code), a retryable flag, a hint and
// concrete next actions. It also holds the error catalog and the classifier
// that maps store/tool/local errors onto catalog codes.
package apperr

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dallaslabs/appctl/core/redact"
)

// Process exit codes (the contract agents rely on).
const (
	ExitOK           = 0
	ExitFailure      = 1
	ExitUsage        = 2
	ExitNotFound     = 3
	ExitAuth         = 4
	ExitPrecondition = 5
	ExitUpstream     = 6
	ExitPartial      = 7
)

// ExitInfo documents one exit code.
type ExitInfo struct {
	Code       int      `json:"code"`
	Name       string   `json:"name"`
	Meaning    string   `json:"meaning"`
	Categories []string `json:"categories,omitempty"`
	Retry      string   `json:"retry"`
}

// ExitCodes is the documented exit-code contract.
func ExitCodes() []ExitInfo {
	return []ExitInfo{
		{ExitOK, "ok", "The command succeeded (verdict pass, or warn with only informational warnings).", nil, "n/a"},
		{ExitFailure, "failure", "Generic or unclassified failure; read error.code and error.message.", []string{"internal"}, "do not blindly retry; run `appctl errors --match \"<message>\"`"},
		{ExitUsage, "usage", "Bad flags, arguments or unsupported flag combination. Nothing was sent to a store.", []string{"usage"}, "fix the command line, then retry"},
		{ExitNotFound, "not_found", "Unknown app alias, missing App Store Connect id / Play package, or the target version/track does not exist.", []string{"not_found"}, "run `appctl apps`; fix the reference"},
		{ExitAuth, "auth", "Credentials are missing, invalid, expired, or lack the role/permission.", []string{"auth", "permission"}, "fix credentials/permissions (often a human action), then retry"},
		{ExitPrecondition, "precondition", "A state guard refused the action: version/build/track in the wrong state, missing metadata, signing problem, or --strict without --yes. Nothing was changed.", []string{"precondition", "conflict", "validation", "environment"}, "satisfy the precondition (see error.hint / next_actions), then retry"},
		{ExitUpstream, "upstream", "Transient store/network problem (5xx, rate limit, timeout). Safe to retry with backoff.", []string{"upstream", "rate_limit", "timeout", "network"}, "retry with exponential backoff (error.retryable is true)"},
		{ExitPartial, "partial", "Some parts succeeded and some failed (e.g. one store of a multi-store read). verdict is warn; see warnings[].", []string{"partial"}, "inspect warnings[], retry only the failed part"},
	}
}

// Category groups codes by what the caller should do.
type Category string

const (
	CatUsage        Category = "usage"
	CatNotFound     Category = "not_found"
	CatAuth         Category = "auth"
	CatPermission   Category = "permission"
	CatPrecondition Category = "precondition"
	CatConflict     Category = "conflict"
	CatValidation   Category = "validation"
	CatEnvironment  Category = "environment"
	CatRateLimit    Category = "rate_limit"
	CatTimeout      Category = "timeout"
	CatNetwork      Category = "network"
	CatUpstream     Category = "upstream"
	CatPartial      Category = "partial"
	CatInternal     Category = "internal"
)

// ExitCode maps a category to the process exit code.
func (c Category) ExitCode() int {
	switch c {
	case CatUsage:
		return ExitUsage
	case CatNotFound:
		return ExitNotFound
	case CatAuth, CatPermission:
		return ExitAuth
	case CatPrecondition, CatConflict, CatValidation, CatEnvironment:
		return ExitPrecondition
	case CatRateLimit, CatTimeout, CatNetwork, CatUpstream:
		return ExitUpstream
	case CatPartial:
		return ExitPartial
	}
	return ExitFailure
}

// NextAction is a concrete command (or manual step) the agent can take next.
type NextAction struct {
	Command string `json:"command"`
	Why     string `json:"why"`
}

// Upstream carries what the remote side said.
type Upstream struct {
	Store      string            `json:"store,omitempty"`
	HTTPStatus int               `json:"http_status,omitempty"`
	APICodes   []string          `json:"api_codes,omitempty"`
	Detail     string            `json:"detail,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"`
}

// Error is the typed appctl error. Error() returns the message, which keeps
// the original wording so existing text matching keeps working.
type Error struct {
	Code        string       `json:"code"`
	Category    Category     `json:"category"`
	Message     string       `json:"message"`
	Hint        string       `json:"hint"`
	Retryable   bool         `json:"retryable"`
	NextActions []NextAction `json:"next_actions"`
	Upstream    *Upstream    `json:"upstream,omitempty"`
	ExitCode    int          `json:"exit_code"`

	cause error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.cause }

// New builds a typed error for a catalog code with the given message.
func New(code, message string) *Error {
	e := &Error{Code: code, Category: CatInternal, Message: message, NextActions: []NextAction{}}
	if entry := Lookup(code); entry != nil {
		e.applyEntry(entry, nil)
	}
	e.ExitCode = e.Category.ExitCode()
	return e
}

// Newf is New with a formatted message.
func Newf(code, format string, args ...any) *Error { return New(code, fmt.Sprintf(format, args...)) }

// Wrap builds a typed error for code around err, keeping err as the cause.
func Wrap(code string, err error) *Error {
	e := New(code, err.Error())
	e.cause = err
	return e
}

// Usage is shorthand for a USAGE_ERROR.
func Usage(format string, args ...any) *Error { return Newf(CodeUsageError, format, args...) }

// WithUpstream attaches upstream details.
func (e *Error) WithUpstream(u *Upstream) *Error { e.Upstream = u; return e }

// CodeOf returns the appctl error code of err ("" when err is not typed).
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func (e *Error) applyEntry(entry *Entry, vars map[string]string) {
	e.Category = entry.Category
	e.Hint = expand(entry.Hint, vars)
	e.Retryable = entry.Retryable
	e.NextActions = make([]NextAction, 0, len(entry.NextActions))
	for _, a := range entry.NextActions {
		e.NextActions = append(e.NextActions, NextAction{Command: expand(a.Command, vars), Why: expand(a.Why, vars)})
	}
	e.ExitCode = e.Category.ExitCode()
}

// expand replaces <name> placeholders that have a value in vars.
func expand(s string, vars map[string]string) string {
	for k, v := range vars {
		if v != "" {
			s = strings.ReplaceAll(s, "<"+k+">", v)
		}
	}
	return s
}

// safeText redacts secret-looking material from a message.
func safeText(s string) string { return redact.Text(s) }
