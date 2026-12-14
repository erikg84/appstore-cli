package firebase

import (
	"encoding/json"
	"fmt"
	"strings"
)

// HTTPError is a non-2xx answer from a Google API, with the fields the commands need to name the exact fix.
type HTTPError struct {
	Status   int
	Reason   string // e.g. SERVICE_DISABLED
	Service  string // e.g. firebasecrashlytics.googleapis.com
	Consumer string // project that has to enable it, e.g. projects/983210283205
	Message  string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d %s: %s", e.Status, e.Reason, e.Message)
}

// ServiceDisabled reports whether the API is not enabled in the calling project.
func (e *HTTPError) ServiceDisabled() bool {
	l := strings.ToLower(e.Message)
	return e.Reason == "SERVICE_DISABLED" || strings.Contains(l, "has not been used in project") || strings.Contains(l, "api is disabled") || strings.Contains(l, "it is disabled")
}

func newHTTPError(status int, body []byte) *HTTPError {
	var doc struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Details []struct {
				Reason   string            `json:"reason"`
				Metadata map[string]string `json:"metadata"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &doc)
	e := &HTTPError{Status: status, Message: doc.Error.Message, Reason: doc.Error.Status}
	if e.Message == "" {
		e.Message = strings.Join(strings.Fields(string(body)), " ")
		if len(e.Message) > 200 {
			e.Message = e.Message[:200]
		}
	}
	for _, d := range doc.Error.Details {
		if d.Reason != "" {
			e.Reason = d.Reason
			e.Service, e.Consumer = d.Metadata["service"], d.Metadata["consumer"]
		}
	}
	return e
}
