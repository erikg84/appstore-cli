package asc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// APIError is a non-2xx answer from App Store Connect with Apple's own reasons.
type APIError struct {
	Method  string
	Path    string
	Status  int
	Details []string
	Codes   []string // Apple error codes, e.g. STATE_ERROR.ENTITY_STATE_INVALID
	Raw     string
	// Associated are Apple's errors[].meta.associatedErrors: the real causes
	// behind a generic parent error (e.g. a 409 ENTITY_STATE_INVALID).
	Associated []AssociatedError
}

// AssociatedError is one nested error: the resource path it concerns, its code and detail.
type AssociatedError struct {
	Path   string `json:"path"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// UpstreamFields exposes the nested errors to the classifier.
func (e *APIError) UpstreamFields() map[string]string {
	if len(e.Associated) == 0 {
		return nil
	}
	f := map[string]string{}
	var paths []string
	for i, a := range e.Associated {
		n := fmt.Sprint(i + 1)
		f["associated_"+n+"_path"], f["associated_"+n+"_code"], f["associated_"+n+"_detail"] = a.Path, a.Code, a.Detail
		paths = append(paths, a.Path)
		if attr := attributeIn(a.Detail); attr != "" && f["missing_attribute"] == "" {
			f["missing_attribute"] = attr
		}
		if f["associated_resource"] == "" {
			f["associated_resource"] = a.Path
		}
	}
	f["associated_count"] = fmt.Sprint(len(e.Associated))
	return f
}

func attributeIn(detail string) string {
	const marker = "attribute '"
	if i := strings.Index(detail, marker); i >= 0 {
		rest := detail[i+len(marker):]
		if j := strings.Index(rest, "'"); j > 0 {
			return rest[:j]
		}
	}
	return ""
}

// UpstreamStore, UpstreamStatus, UpstreamCodes and UpstreamDetail let the
// error classifier read the structured answer without importing this package.
func (e *APIError) UpstreamStore() string   { return "apple" }
func (e *APIError) UpstreamStatus() int     { return e.Status }
func (e *APIError) UpstreamCodes() []string { return e.Codes }
func (e *APIError) UpstreamDetail() string {
	if len(e.Details) > 0 {
		return strings.Join(e.Details, " | ")
	}
	return e.Raw
}

func (e *APIError) Error() string {
	if len(e.Details) > 0 {
		return fmt.Sprintf("app store connect %s %s (%d): %s", e.Method, e.Path, e.Status, strings.Join(e.Details, " | "))
	}
	return fmt.Sprintf("app store connect %s %s (%d): %s", e.Method, e.Path, e.Status, e.Raw)
}

// NewClientWithBaseURL is NewClient against another API host (tests, proxies).
func NewClientWithBaseURL(keyID, issuerID, keyFile, baseURL string) *Client {
	c := NewClient(keyID, issuerID, keyFile)
	c.baseURL = strings.TrimRight(baseURL, "/")
	return c
}

// do sends a JSON:API request. body (if non-nil) is marshalled as the request
// document; a non-nil out receives the decoded response when one is returned.
// Only POST/PATCH/DELETE callers should reach this with side effects: plan
// code must stay on GET.
func (c *Client) do(method, path string, query url.Values, body any, out any) error {
	token, err := c.bearerToken()
	if err != nil {
		return err
	}
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return err
	}
	if query != nil {
		u.RawQuery = query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, u.String(), reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return newAPIError(method, u.Path, resp.StatusCode, data)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		return jsonUnmarshal(data, out)
	}
	return nil
}

func newAPIError(method, path string, status int, body []byte) *APIError {
	apiErr := &APIError{Method: method, Path: path, Status: status, Raw: truncate(body)}
	var parsed struct {
		Errors []struct {
			Code   string `json:"code"`
			Title  string `json:"title"`
			Detail string `json:"detail"`
			Meta   struct {
				Associated map[string][]struct {
					Code   string `json:"code"`
					Detail string `json:"detail"`
				} `json:"associatedErrors"`
			} `json:"meta"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		for _, e := range parsed.Errors {
			if e.Code != "" {
				apiErr.Codes = append(apiErr.Codes, e.Code)
			}
			var paths []string
			for p := range e.Meta.Associated {
				paths = append(paths, p)
			}
			sort.Strings(paths)
			for _, p := range paths {
				for _, a := range e.Meta.Associated[p] {
					apiErr.Associated = append(apiErr.Associated, AssociatedError{Path: p, Code: a.Code, Detail: a.Detail})
					apiErr.Details = append(apiErr.Details, fmt.Sprintf("%s: %s %s", p, a.Code, a.Detail))
				}
			}
			switch {
			case e.Detail != "":
				apiErr.Details = append(apiErr.Details, e.Detail)
			case e.Title != "":
				apiErr.Details = append(apiErr.Details, e.Title)
			}
		}
	}
	return apiErr
}

// resource builds a JSON:API resource object.
func resource(kind, id string, attributes map[string]any, relationships map[string]any) map[string]any {
	res := map[string]any{"type": kind}
	if id != "" {
		res["id"] = id
	}
	if len(attributes) > 0 {
		res["attributes"] = attributes
	}
	if len(relationships) > 0 {
		res["relationships"] = relationships
	}
	return map[string]any{"data": res}
}

// relation builds a to-one relationship entry.
func relation(kind, id string) map[string]any {
	return map[string]any{"data": map[string]any{"type": kind, "id": id}}
}
