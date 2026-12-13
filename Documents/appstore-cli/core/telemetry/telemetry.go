// Package telemetry counts outbound store API requests so every appctl run
// can report meta.store_calls. It is process-global because appctl runs one
// command per process.
package telemetry

import (
	"net/http"
	"sync/atomic"
)

var calls atomic.Int64

// Count returns the number of store requests made so far.
func Count() int64 { return calls.Load() }

// Reset zeroes the counter (tests, and the start of each run).
func Reset() { calls.Store(0) }

type transport struct{ base http.RoundTripper }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	calls.Add(1)
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(r)
}

// Wrap returns a RoundTripper that counts requests and then delegates to base
// (http.DefaultTransport when base is nil).
func Wrap(base http.RoundTripper) http.RoundTripper { return transport{base: base} }
