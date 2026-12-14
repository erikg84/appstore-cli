// Package firebase provides clients for Firebase Analytics, Crashlytics,
// and Performance Monitoring via Google service account credentials.
package firebase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/dallaslabs/appctl/core/store"
)

const (
	analyticsScope = "https://www.googleapis.com/auth/analytics.readonly"
	cloudScope     = "https://www.googleapis.com/auth/cloud-platform"
)

// Client wraps Firebase API access using a Google service account.
type Client struct {
	projectID string
	http      *http.Client
	baseURL   string // test seam: replaces every Google API host
}

// NewClientWithHTTP builds a client over an existing HTTP client; base (optional) replaces the API hosts.
func NewClientWithHTTP(projectID string, hc *http.Client, base string) *Client {
	return &Client{projectID: projectID, http: hc, baseURL: base}
}

// api joins a Google API host and a path, honoring the test base URL.
func (c *Client) api(host, path string) string {
	if c.baseURL != "" {
		return c.baseURL + path
	}
	return "https://" + host + path
}

// NewClient creates a Firebase client for the given project.
func NewClient(serviceAccountFile, projectID string) (*Client, error) {
	if projectID == "" {
		return nil, fmt.Errorf("FIREBASE_PROJECT_ID not set — required for Firebase commands")
	}
	keyData, err := os.ReadFile(serviceAccountFile)
	if err != nil {
		return nil, fmt.Errorf("read service account key: %w", err)
	}
	ctx := context.Background()
	creds, err := google.CredentialsFromJSON(ctx, keyData, analyticsScope, cloudScope)
	if err != nil {
		return nil, fmt.Errorf("parse credentials: %w", err)
	}
	return &Client{projectID: projectID, http: oauth2.NewClient(ctx, creds.TokenSource)}, nil
}

// mauWindowDays is the window MAU is defined over: unique active users across the last 28 days.
const mauWindowDays = 28

// GetMetrics fetches app metrics from the GA4 Data API with three reports, each with the
// definition GA4 documents for the metric:
//   - totals over the whole range, no dimensions: sessions, userEngagementDuration (seconds),
//     averageSessionDuration (seconds per session), totalRevenue, crashFreeUsersRate;
//   - activeUsers by date over the range: DAU is the mean of the daily values;
//   - activeUsers over the last 28 days, no dimensions: MAU (unique users, not a sum of days).
//
// ga4PropertyID must be the numeric property ID (e.g. "123456789").
func (c *Client) GetMetrics(ga4PropertyID string, days int) (store.AppMetrics, error) {
	if ga4PropertyID == "" {
		return store.AppMetrics{}, fmt.Errorf("GA4_PROPERTY_ID not set for this app — add to app registry")
	}
	if days < 1 {
		days = 1
	}
	now := time.Now().UTC()
	end := now.Format("2006-01-02")
	rng := func(n int) []map[string]string {
		return []map[string]string{{"startDate": now.AddDate(0, 0, -(n - 1)).Format("2006-01-02"), "endDate": end}}
	}
	url := c.api("analyticsdata.googleapis.com", fmt.Sprintf("/v1beta/properties/%s:runReport", ga4PropertyID))
	names := func(ns ...string) []map[string]string {
		out := make([]map[string]string, 0, len(ns))
		for _, n := range ns {
			out = append(out, map[string]string{"name": n})
		}
		return out
	}
	totals, err := c.postJSON(url, map[string]any{
		"dateRanges": rng(days),
		"metrics":    names("sessions", "userEngagementDuration", "averageSessionDuration", "totalRevenue", "crashFreeUsersRate"),
	})
	if err != nil {
		return store.AppMetrics{}, fmt.Errorf("GA4 metrics: %w", err)
	}
	daily, err := c.postJSON(url, map[string]any{
		"dateRanges": rng(days),
		"dimensions": names("date"),
		"metrics":    names("activeUsers"),
	})
	if err != nil {
		return store.AppMetrics{}, fmt.Errorf("GA4 daily active users: %w", err)
	}
	mau, err := c.postJSON(url, map[string]any{
		"dateRanges": rng(mauWindowDays),
		"metrics":    names("activeUsers"),
	})
	if err != nil {
		return store.AppMetrics{}, fmt.Errorf("GA4 28-day active users: %w", err)
	}
	return buildMetrics(totals, daily, mau, days), nil
}

// reportRows flattens a runReport response into one map per row (dimension and metric values by name).
func reportRows(data map[string]any) []map[string]string {
	var cols []string
	for _, key := range []string{"dimensionHeaders", "metricHeaders"} {
		hs, _ := data[key].([]any)
		for _, h := range hs {
			hm, _ := h.(map[string]any)
			n, _ := hm["name"].(string)
			cols = append(cols, n)
		}
	}
	rows, _ := data["rows"].([]any)
	out := make([]map[string]string, 0, len(rows))
	for _, r := range rows {
		rm, _ := r.(map[string]any)
		var vals []string
		for _, key := range []string{"dimensionValues", "metricValues"} {
			vs, _ := rm[key].([]any)
			for _, v := range vs {
				vm, _ := v.(map[string]any)
				s, _ := vm["value"].(string)
				vals = append(vals, s)
			}
		}
		row := map[string]string{}
		for i, c := range cols {
			if i < len(vals) {
				row[c] = vals[i]
			}
		}
		out = append(out, row)
	}
	return out
}

func num(row map[string]string, name string) (float64, bool) {
	v, ok := row[name]
	if !ok {
		return 0, false
	}
	var f float64
	if _, err := fmt.Sscanf(v, "%f", &f); err != nil {
		return 0, false
	}
	return f, true
}

func buildMetrics(totals, daily, mau map[string]any, days int) store.AppMetrics {
	// GA4 runReport does not return cohort retention: it is not computed here, so it is null, never 0.
	m := store.AppMetrics{PeriodDays: days, NotComputed: []string{"retention_d1", "retention_d7", "retention_d30"}}
	trows, drows, mrows := reportRows(totals), reportRows(daily), reportRows(mau)
	var sessions0, mau0 float64
	if len(trows) > 0 {
		sessions0, _ = num(trows[0], "sessions")
	}
	if len(mrows) > 0 {
		mau0, _ = num(mrows[0], "activeUsers")
	}
	// GA4 answers a dimension-less report with one all-zero row even for a property that never
	// received an event, so "no data" is: no daily rows, no 28-day users and no sessions.
	if len(drows) == 0 && mau0 == 0 && sessions0 == 0 {
		m.NoData = true // no rows means no data, not zero users: counts stay null
		return m
	}
	// DAU: mean of the daily activeUsers over every calendar day of the window; GA4 omits days
	// without activity, and those days had zero active users.
	sum := 0.0
	for _, r := range drows {
		v, _ := num(r, "activeUsers")
		sum += v
	}
	dau := int(math.Round(sum / float64(days)))
	m.DAU = &dau
	// MAU: unique active users over the last 28 days, never a sum of daily values.
	if len(mrows) > 0 {
		v, _ := num(mrows[0], "activeUsers")
		mv := int(v)
		m.MAU = &mv
	} else {
		zero := 0
		m.MAU = &zero
	}
	var t map[string]string
	if len(trows) > 0 {
		t = trows[0]
	} else {
		t = map[string]string{}
	}
	// Average session length in seconds: userEngagementDuration (total seconds) / sessions, which is
	// how GA4 defines averageSessionDuration; null when there were no sessions.
	sessions, _ := num(t, "sessions")
	if eng, ok := num(t, "userEngagementDuration"); ok && sessions > 0 {
		avg := eng / sessions
		m.AvgSessionDuration = &avg
	} else if v, ok := num(t, "averageSessionDuration"); ok && sessions > 0 {
		m.AvgSessionDuration = &v
	}
	rev, _ := num(t, "totalRevenue")
	m.RevenueUSD = &rev
	if m.MAU != nil && *m.MAU > 0 {
		arpu := rev / float64(*m.MAU)
		m.ARPUUSD = &arpu
	}
	if v, ok := num(t, "crashFreeUsersRate"); ok {
		if v > 1 { // a percentage (for example 99.2); the field is always a fraction
			v /= 100
		}
		m.CrashFreeRate = &v
	} else {
		m.NotComputed = append(m.NotComputed, "crash_free_rate")
	}
	return m
}

// ── HTTP helper ───────────────────────────────────────────────────────────────

func (c *Client) postJSON(url string, body map[string]any) (map[string]any, error) {
	payload, _ := json.Marshal(body)
	resp, err := c.http.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, newHTTPError(resp.StatusCode, raw)
	}
	var result map[string]any
	return result, json.Unmarshal(raw, &result)
}

func (c *Client) getJSON(url string, out any) error {
	resp, err := c.http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 300 {
		return newHTTPError(resp.StatusCode, raw)
	}
	return json.Unmarshal(raw, out)
}

// GetRevenue reads revenue from the GA4 Data API: total, in-app purchase and ad revenue. GA4 books
// subscription revenue inside purchase revenue, so SubscriptionsUSD stays 0 (it is not a separate GA4 metric).
func (c *Client) GetRevenue(ga4PropertyID string, days int) (store.RevenueData, error) {
	if ga4PropertyID == "" {
		return store.RevenueData{}, fmt.Errorf("GA4 property not set for this app")
	}
	end := time.Now().UTC().Format("2006-01-02")
	start := time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
	body := map[string]any{
		"dateRanges": []map[string]string{{"startDate": start, "endDate": end}},
		"metrics":    []map[string]string{{"name": "totalRevenue"}, {"name": "purchaseRevenue"}, {"name": "totalAdRevenue"}},
	}
	data, err := c.postJSON(c.api("analyticsdata.googleapis.com", fmt.Sprintf("/v1beta/properties/%s:runReport", ga4PropertyID)), body)
	if err != nil {
		return store.RevenueData{}, fmt.Errorf("GA4 revenue: %w", err)
	}
	r := store.RevenueData{Period: fmt.Sprintf("%dd", days)}
	rows, _ := data["rows"].([]any)
	if len(rows) == 0 {
		r.NoData = true
		return r, nil
	}
	rm, _ := rows[0].(map[string]any)
	vals, _ := rm["metricValues"].([]any)
	get := func(i int) float64 {
		if i >= len(vals) {
			return 0
		}
		vm, _ := vals[i].(map[string]any)
		var f float64
		fmt.Sscanf(fmt.Sprint(vm["value"]), "%f", &f)
		return f
	}
	r.TotalUSD, r.IAPUSD, r.AdsUSD = get(0), get(1), get(2)
	return r, nil
}

// GA4Property is one property the service account can see (Analytics Admin API account summaries).
type GA4Property struct {
	Property    string `json:"property"` // numeric id
	DisplayName string `json:"display_name"`
	Account     string `json:"account"`
}

// ListGA4Properties lists the GA4 properties visible to the service account (read-only).
func (c *Client) ListGA4Properties() ([]GA4Property, error) {
	resp, err := c.http.Get(c.api("analyticsadmin.googleapis.com", "/v1beta/accountSummaries?pageSize=200"))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
	}
	var parsed struct {
		AccountSummaries []struct {
			Account           string `json:"account"`
			DisplayName       string `json:"displayName"`
			PropertySummaries []struct {
				Property    string `json:"property"`
				DisplayName string `json:"displayName"`
			} `json:"propertySummaries"`
		} `json:"accountSummaries"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	var out []GA4Property
	for _, a := range parsed.AccountSummaries {
		for _, p := range a.PropertySummaries {
			out = append(out, GA4Property{Property: strings.TrimPrefix(p.Property, "properties/"), DisplayName: p.DisplayName, Account: a.DisplayName})
		}
	}
	return out, nil
}
