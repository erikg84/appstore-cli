package apperr

import (
	"context"
	"errors"
	"net"
	"strings"

	"google.golang.org/api/googleapi"
)

// UpstreamError is implemented by store errors that carry structured
// details (asc.APIError). The classifier uses it without importing the store
// packages.
type UpstreamError interface {
	error
	UpstreamStore() string
	UpstreamStatus() int
	UpstreamCodes() []string
	UpstreamDetail() string
}

// SignalFromError turns any error into the facts the catalog matches on.
// storeHint (apple|google|"") says which store the failing command talks to.
func SignalFromError(err error, storeHint string) (Signal, string) {
	sig := Signal{Text: err.Error(), Store: storeHint}
	detail := ""
	var up UpstreamError
	var gerr *googleapi.Error
	switch {
	case errors.As(err, &up):
		sig.Store = up.UpstreamStore()
		sig.HTTPStatus = up.UpstreamStatus()
		sig.APICodes = up.UpstreamCodes()
		detail = up.UpstreamDetail()
		sig.Text += "\n" + detail + "\n" + strings.Join(sig.APICodes, " ")
		if ff, ok := err.(interface{ UpstreamFields() map[string]string }); ok {
			sig.Fields = ff.UpstreamFields()
		} else {
			var inner interface{ UpstreamFields() map[string]string }
			if errors.As(err, &inner) {
				sig.Fields = inner.UpstreamFields()
			}
		}
	case errors.As(err, &gerr):
		sig.Store = "google"
		sig.HTTPStatus = gerr.Code
		sig.Text += "\n" + gerr.Message
		detail = gerr.Message
		for _, e := range gerr.Errors {
			sig.APICodes = append(sig.APICodes, e.Reason)
			sig.Text += "\n" + e.Reason + ": " + e.Message
		}
	}
	if sig.HTTPStatus == 0 {
		sig.HTTPStatus = StatusFromText(err.Error())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		sig.Text += " context deadline exceeded"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		sig.Text += " i/o timeout"
	}
	return sig, detail
}

const maxMessage = 2000

// Classify maps err to a typed error. An error that already is (or wraps) a
// typed *Error is returned as is. vars fills <placeholders> in hints and next
// actions (for example "app"); storeHint disambiguates generic failures such
// as timeouts.
func Classify(err error, storeHint string, vars map[string]string) *Error {
	if err == nil {
		return nil
	}
	var typed *Error
	if errors.As(err, &typed) {
		out := *typed
		out.Message = clip(safeText(out.Message))
		out.NextActions = expandActions(out.NextActions, vars)
		out.Hint = expand(out.Hint, vars)
		return &out
	}
	sig, upDetail := SignalFromError(err, storeHint)
	loadCatalog()
	for _, entry := range catalogList {
		if !entry.matches(sig) {
			continue
		}
		return build(entry, err, sig, upDetail, vars)
	}
	return build(Lookup(CodeUnknownError), err, sig, upDetail, vars)
}

func build(entry *Entry, err error, sig Signal, upDetail string, vars map[string]string) *Error {
	e := &Error{Code: entry.Code, Message: clip(safeText(err.Error())), cause: err, NextActions: []NextAction{}}
	merged := map[string]string{}
	for k, v := range vars {
		merged[k] = v
	}
	var fields map[string]string
	detail := upDetail
	if entry.extract != nil {
		d, f := entry.extract(sig.Text)
		if d != "" {
			detail = d
		}
		fields = f
		for k, v := range f {
			merged[k] = v
		}
	}
	for k, v := range sig.Fields {
		if fields == nil {
			fields = map[string]string{}
		}
		fields[k] = v
		merged[k] = v
	}
	e.applyEntry(entry, merged)
	if sig.Store != "" || sig.HTTPStatus != 0 || len(fields) > 0 {
		store := sig.Store
		if store == "local" {
			store = ""
		}
		e.Upstream = &Upstream{Store: store, HTTPStatus: sig.HTTPStatus, APICodes: sig.APICodes, Detail: clip(safeText(detail)), Fields: fields}
		if e.Upstream.Store == "" && e.Upstream.HTTPStatus == 0 && len(fields) == 0 {
			e.Upstream = nil
		}
	}
	return e
}

func expandActions(in []NextAction, vars map[string]string) []NextAction {
	out := make([]NextAction, 0, len(in))
	for _, a := range in {
		out = append(out, NextAction{Command: expand(a.Command, vars), Why: expand(a.Why, vars)})
	}
	return out
}

func clip(s string) string {
	if len(s) > maxMessage {
		return s[:maxMessage] + "..."
	}
	return s
}
