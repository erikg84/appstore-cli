package asc

import (
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/dallaslabs/appctl/core/store"
)

// Apple analytics report names used by the install statistics.
const (
	ReportAppDownloads         = "App Downloads Standard"
	ReportInstallationDeletion = "App Store Installation and Deletion Standard"
)

// AnalyticsDailyInstances downloads the DAILY instances of the app's named analytics report whose processing date is
// in [from, to] (YYYY-MM-DD, inclusive; "" leaves that end open), newest first, at most limit (0 = no cap). A report
// with no instance in the window returns no instances and no error: that is no data, the caller says so. The read path
// never creates a report request (that is the --yes-gated appctl reports apple analytics-setup).
func (c *Client) AnalyticsDailyInstances(appID, reportName, from, to string, limit int) ([]store.ReportInstance, error) {
	requestID, err := c.findAppScopedAnalyticsRequest(appID)
	if err != nil {
		return nil, fmt.Errorf("find analytics request: %w", err)
	}
	if requestID == "" {
		return nil, ErrNoAnalyticsRequest
	}
	reportID, err := c.findAnalyticsReportID(requestID, reportName)
	if err != nil {
		return nil, fmt.Errorf("find analytics report %q: %w", reportName, err)
	}
	all, err := c.ListAnalyticsInstances(reportID, "DAILY")
	if err != nil {
		return nil, fmt.Errorf("list analytics instances of %q: %w", reportName, err)
	}
	picked := make([]AnalyticsInstance, 0, len(all))
	for _, in := range all {
		if (from != "" && in.ProcessingDate < from) || (to != "" && in.ProcessingDate > to) {
			continue
		}
		picked = append(picked, in)
	}
	sort.SliceStable(picked, func(i, j int) bool { return picked[i].ProcessingDate > picked[j].ProcessingDate })
	if limit > 0 && len(picked) > limit {
		picked = picked[:limit]
	}

	out := make([]store.ReportInstance, len(picked))
	errs := make([]error, len(picked))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, in := range picked {
		wg.Add(1)
		go func(i int, in AnalyticsInstance) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rows, err := c.DownloadAnalyticsInstance(in.ID)
			if err != nil {
				errs[i] = fmt.Errorf("download %q instance of %s: %w", reportName, in.ProcessingDate, err)
				return
			}
			out[i] = store.ReportInstance{ProcessingDate: in.ProcessingDate, Rows: rows}
		}(i, in)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ErrNoAnalyticsRequest means the app has no ONGOING analytics report request yet; the owner approves creating it.
var ErrNoAnalyticsRequest = errors.New("no ONGOING analytics report request exists for this app (run appctl reports apple analytics-setup <app> --yes once)")

// CreateOngoingAnalyticsRequest is the one-time setup write. It is idempotent: the app's existing requests are listed
// first and an existing ONGOING request is returned (created=false) instead of creating a duplicate.
func (c *Client) CreateOngoingAnalyticsRequest(appID string) (id string, created bool, err error) {
	reqs, err := c.ListAnalyticsRequests(appID)
	if err != nil {
		return "", false, err
	}
	for _, r := range reqs {
		if r.AccessType == "ONGOING" && !r.Stopped {
			return r.ID, false, nil
		}
	}
	id, err = c.ensureOngoingAnalyticsRequest(appID)
	return id, err == nil, err
}

func (c *Client) ensureOngoingAnalyticsRequest(appID string) (string, error) {
	// Apple only allows CREATE / DELETE / GET_INSTANCE on analyticsReportRequests —
	// GET on the global /v1/analyticsReportRequests collection returns 403
	// ("does not allow GET_COLLECTION"). So find an existing request via the
	// app-scoped relationship listing (which IS allowed), and CREATE one if none exists.
	requestID, err := c.findAppScopedAnalyticsRequest(appID)
	if err != nil {
		return "", err
	}
	if requestID != "" {
		return requestID, nil
	}

	request := map[string]any{
		"data": map[string]any{
			"type": "analyticsReportRequests",
			"attributes": map[string]any{
				"accessType": "ONGOING",
			},
			"relationships": map[string]any{
				"app": map[string]any{
					"data": map[string]any{
						"type": "apps",
						"id":   appID,
					},
				},
			},
		},
	}
	var payload map[string]any
	if err := c.postJSON("/v1/analyticsReportRequests", request, &payload); err != nil {
		return "", err
	}
	// The create response returns a single resource object under "data".
	if data, ok := payload["data"].(map[string]any); ok {
		if id := str(data, "id"); id != "" {
			return id, nil
		}
	}
	if items := dataItems(payload); len(items) > 0 {
		if id := str(items[0], "id"); id != "" {
			return id, nil
		}
	}
	return "", fmt.Errorf("analytics request creation returned no id")
}

func (c *Client) findAppScopedAnalyticsRequest(appID string) (string, error) {
	query := url.Values{}
	query.Set("filter[accessType]", "ONGOING")
	query.Set("limit", "1")

	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/analyticsReportRequests", url.PathEscape(appID)), query, &payload); err != nil {
		return "", err
	}
	if items := dataItems(payload); len(items) > 0 {
		return str(items[0], "id"), nil
	}
	return "", nil
}

func (c *Client) findAnalyticsReportID(requestID, reportName string) (string, error) {
	query := url.Values{}
	query.Set("filter[name]", reportName)

	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/analyticsReportRequests/%s/reports", url.PathEscape(requestID)), query, &payload); err != nil {
		return "", err
	}
	for _, item := range dataItems(payload) {
		if strings.EqualFold(strings.TrimSpace(firstNonEmpty(str(attrs(item), "name"), str(item, "name"))), reportName) {
			return str(item, "id"), nil
		}
	}
	return "", fmt.Errorf("report not found")
}

func (c *Client) analyticsSegmentURLs(instanceID string) ([]string, error) {
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/analyticsReportInstances/%s/segments", url.PathEscape(instanceID)), nil, &payload); err != nil {
		return nil, err
	}

	urls := make([]string, 0, len(dataItems(payload)))
	for _, item := range dataItems(payload) {
		segmentURL := firstNonEmpty(str(item, "url"), str(attrs(item), "url"))
		if strings.TrimSpace(segmentURL) != "" {
			urls = append(urls, segmentURL)
		}
	}
	return urls, nil
}

func (c *Client) downloadAnalyticsSegment(segmentURL string) ([][]string, error) {
	body, headers, err := c.externalGet(segmentURL, true)
	if err != nil {
		body, headers, err = c.externalGet(segmentURL, false)
		if err != nil {
			return nil, err
		}
	}

	reader := io.Reader(bytes.NewReader(body))
	if strings.EqualFold(headers.Get("Content-Encoding"), "gzip") || (len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b) {
		gz, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("decompress analytics segment: %w", err)
		}
		defer gz.Close()
		reader = gz
	}

	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read analytics segment: %w", err)
	}
	return parseAnalyticsSegment(data)
}

// parseAnalyticsSegment reads a segment. Apple delivers analytics reports tab-separated; a comma-separated segment is
// still read as CSV. Without this the whole tab-separated line was one column, so no date or count was ever found.
func parseAnalyticsSegment(data []byte) ([][]string, error) {
	firstLine := data
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		firstLine = data[:i]
	}
	csvReader := csv.NewReader(bytes.NewReader(data))
	if bytes.IndexByte(firstLine, '\t') >= 0 {
		csvReader.Comma = '\t'
		csvReader.LazyQuotes = true
	}
	csvReader.FieldsPerRecord = -1
	records, err := csvReader.ReadAll()
	if err != nil {
		return nil, err
	}
	return records, nil
}

func (c *Client) externalGet(rawURL string, withAuth bool) ([]byte, http.Header, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	if withAuth {
		token, err := c.bearerToken()
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.Header, err
	}
	if resp.StatusCode >= 300 {
		return nil, resp.Header, fmt.Errorf("analytics segment GET %s: %s", rawURL, truncate(body))
	}
	return body, resp.Header, nil
}

func (c *Client) postJSON(path string, payload any, target any) error {
	token, err := c.bearerToken()
	if err != nil {
		return err
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return newAPIError(req.Method, path, resp.StatusCode, responseBody)
	}
	if target == nil || len(responseBody) == 0 {
		return nil
	}
	return jsonUnmarshal(responseBody, target)
}

func csvRowsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i]) != strings.TrimSpace(b[i]) {
			return false
		}
	}
	return true
}
