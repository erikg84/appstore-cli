package asc

import (
	"fmt"
	"net/url"
	"strings"
)

// AnalyticsRequest is one analytics report request of an app.
type AnalyticsRequest struct {
	ID         string `json:"id"`
	AccessType string `json:"access_type"` // ONGOING | ONE_TIME_SNAPSHOT
	Stopped    bool   `json:"stopped_due_to_inactivity,omitempty"`
}

// AnalyticsReportRef is a report (a named dataset) of a request.
type AnalyticsReportRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

// AnalyticsInstance is one produced instance (a day, week or month) of a report.
type AnalyticsInstance struct {
	ID             string `json:"id"`
	Granularity    string `json:"granularity"`
	ProcessingDate string `json:"processing_date"`
}

// ListAnalyticsRequests lists the app's analytics report requests (read-only; app-scoped listing is the only one Apple allows).
func (c *Client) ListAnalyticsRequests(appID string) ([]AnalyticsRequest, error) {
	var doc struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				AccessType string `json:"accessType"`
				Stopped    bool   `json:"stoppedDueToInactivity"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/analyticsReportRequests", url.PathEscape(appID)), url.Values{"limit": {"200"}}, &doc); err != nil {
		return nil, err
	}
	out := []AnalyticsRequest{}
	for _, d := range doc.Data {
		out = append(out, AnalyticsRequest{ID: d.ID, AccessType: d.Attributes.AccessType, Stopped: d.Attributes.Stopped})
	}
	return out, nil
}

// ListAnalyticsReports lists the reports of a request, optionally only those whose name contains nameFilter.
func (c *Client) ListAnalyticsReports(requestID, nameFilter string) ([]AnalyticsReportRef, error) {
	var doc struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Name     string `json:"name"`
				Category string `json:"category"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := c.getJSON(fmt.Sprintf("/v1/analyticsReportRequests/%s/reports", url.PathEscape(requestID)), url.Values{"limit": {"200"}}, &doc); err != nil {
		return nil, err
	}
	out := []AnalyticsReportRef{}
	for _, d := range doc.Data {
		if nameFilter != "" && !strings.Contains(strings.ToLower(d.Attributes.Name), strings.ToLower(nameFilter)) {
			continue
		}
		out = append(out, AnalyticsReportRef{ID: d.ID, Name: d.Attributes.Name, Category: d.Attributes.Category})
	}
	return out, nil
}

// ListAnalyticsInstances lists every instance of a report (all pages, de-duplicated by instance id); granularity "" = all.
func (c *Client) ListAnalyticsInstances(reportID, granularity string) ([]AnalyticsInstance, error) {
	out := []AnalyticsInstance{}
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 100; page++ {
		q := url.Values{"limit": {"200"}}
		if granularity != "" {
			q.Set("filter[granularity]", strings.ToUpper(granularity))
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var doc struct {
			Data []struct {
				ID         string `json:"id"`
				Attributes struct {
					Granularity    string `json:"granularity"`
					ProcessingDate string `json:"processingDate"`
				} `json:"attributes"`
			} `json:"data"`
			Links struct {
				Next string `json:"next"`
			} `json:"links"`
		}
		if err := c.getJSON(fmt.Sprintf("/v1/analyticsReports/%s/instances", url.PathEscape(reportID)), q, &doc); err != nil {
			return nil, err
		}
		for _, d := range doc.Data {
			if seen[d.ID] {
				continue
			}
			seen[d.ID] = true
			out = append(out, AnalyticsInstance{ID: d.ID, Granularity: d.Attributes.Granularity, ProcessingDate: d.Attributes.ProcessingDate})
		}
		next := ""
		if doc.Links.Next != "" {
			if u, err := url.Parse(doc.Links.Next); err == nil {
				next = u.Query().Get("cursor")
			}
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return out, nil
}

// DownloadAnalyticsInstance downloads every segment of an instance and returns the CSV rows (header first).
func (c *Client) DownloadAnalyticsInstance(instanceID string) ([][]string, error) {
	rows, _, err := c.DownloadAnalyticsInstanceSegments(instanceID)
	return rows, err
}

// DownloadAnalyticsInstanceSegments is DownloadAnalyticsInstance that also reports how many segments the instance has.
func (c *Client) DownloadAnalyticsInstanceSegments(instanceID string) ([][]string, int, error) {
	urls, err := c.analyticsSegmentURLs(instanceID)
	if err != nil {
		return nil, 0, err
	}
	var rows [][]string
	var header []string
	for _, u := range urls {
		seg, err := c.downloadAnalyticsSegment(u)
		if err != nil {
			return nil, len(urls), err
		}
		for _, row := range seg {
			if len(row) == 0 {
				continue
			}
			if header == nil {
				header = row
				rows = append(rows, row)
				continue
			}
			if csvRowsEqual(row, header) {
				continue
			}
			rows = append(rows, row)
		}
	}
	return rows, len(urls), nil
}
