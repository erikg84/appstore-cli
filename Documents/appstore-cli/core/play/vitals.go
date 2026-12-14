package play

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"time"

	"google.golang.org/api/googleapi"
)

// NewClientForReporting wraps an HTTP client and API base for the Reporting API (tests).
func NewClientForReporting(hc *http.Client, base string) *Client {
	return &Client{reportHTTP: hc, reportBase: base}
}

// VitalsKind describes one Play Developer Reporting metric set.
type VitalsKind struct {
	Name    string   // crash | anr | startup | rendering | wakeups | wakelocks
	Set     string   // metric set resource, e.g. crashRateMetricSet
	Metrics []string // metrics requested
}

// VitalsKinds are the metric sets `appctl vitals` can read (all read-only queries).
var VitalsKinds = []VitalsKind{
	{"crash", "crashRateMetricSet", []string{"crashRate", "crashRate7dUserWeighted", "crashRate28dUserWeighted", "userPerceivedCrashRate", "userPerceivedCrashRate7dUserWeighted", "distinctUsers"}},
	{"anr", "anrRateMetricSet", []string{"anrRate", "anrRate7dUserWeighted", "anrRate28dUserWeighted", "userPerceivedAnrRate", "userPerceivedAnrRate7dUserWeighted", "distinctUsers"}},
	{"startup", "slowStartRateMetricSet", []string{"slowStartRate", "slowStartRate7dUserWeighted", "slowStartRate28dUserWeighted", "distinctUsers"}},
	{"rendering", "slowRenderingRateMetricSet", []string{"slowRenderingRate20Fps", "slowRenderingRate20Fps7dUserWeighted", "slowRenderingRate30Fps", "slowRenderingRate30Fps7dUserWeighted", "distinctUsers"}},
	{"wakeups", "excessiveWakeupRateMetricSet", []string{"excessiveWakeupRate", "excessiveWakeupRate7dUserWeighted", "excessiveWakeupRate28dUserWeighted", "distinctUsers"}},
	{"wakelocks", "stuckBackgroundWakelockRateMetricSet", []string{"stuckBackgroundWakelockRate", "stuckBackgroundWakelockRate7dUserWeighted", "stuckBackgroundWakelockRate28dUserWeighted", "distinctUsers"}},
}

// VitalsKindByName finds a kind by its CLI name.
func VitalsKindByName(n string) (VitalsKind, bool) {
	for _, k := range VitalsKinds {
		if k.Name == n {
			return k, true
		}
	}
	return VitalsKind{}, false
}

// VitalsPoint is one day of values (rates are fractions: 0.0123 = 1.23%).
type VitalsPoint struct {
	Date   string             `json:"date"`
	Values map[string]float64 `json:"values"`
}

// VitalsSeries is the daily series of one metric set.
type VitalsSeries struct {
	Package   string        `json:"package"`
	MetricSet string        `json:"metric_set"`
	Start     string        `json:"start"`
	End       string        `json:"end"`
	Freshness string        `json:"freshness,omitempty"` // latest day the store has data for
	Points    []VitalsPoint `json:"points"`
}

type apiDate struct {
	Year  int `json:"year"`
	Month int `json:"month"`
	Day   int `json:"day"`
}

func (d apiDate) String() string { return fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day) }

func (c *Client) reportingBase() string {
	if c.reportBase != "" {
		return c.reportBase
	}
	return "https://playdeveloperreporting.googleapis.com"
}

func (c *Client) reportingDo(method, path string, body any, out any) error {
	if c.reportHTTP == nil {
		return fmt.Errorf("no Play reporting client")
	}
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.reportingBase()+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.reportHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var env struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &env)
		msg := env.Error.Message
		if msg == "" {
			msg = string(raw)
		}
		return &googleapi.Error{Code: resp.StatusCode, Message: msg}
	}
	return json.Unmarshal(raw, out)
}

// QueryVitals reads the daily series of one metric set for the last days days that the store has data for
// (it asks the metric set's freshness first, because vitals lag by one to three days).
func (c *Client) QueryVitals(pkg string, kind VitalsKind, days int) (VitalsSeries, error) {
	res := VitalsSeries{Package: pkg, MetricSet: kind.Set, Points: []VitalsPoint{}}
	base := "/v1beta1/apps/" + pkg + "/" + kind.Set
	var fresh struct {
		FreshnessInfo struct {
			Freshnesses []struct {
				AggregationPeriod string  `json:"aggregationPeriod"`
				LatestEndTime     apiDate `json:"latestEndTime"`
			} `json:"freshnesses"`
		} `json:"freshnessInfo"`
	}
	if err := c.reportingDo(http.MethodGet, base, nil, &fresh); err != nil {
		return res, err
	}
	var end apiDate
	for _, f := range fresh.FreshnessInfo.Freshnesses {
		if f.AggregationPeriod == "DAILY" {
			end = f.LatestEndTime
		}
	}
	if end.Year == 0 {
		return res, nil // metric set exists but holds no daily data yet
	}
	endT := time.Date(end.Year, time.Month(end.Month), end.Day, 0, 0, 0, 0, time.UTC)
	startT := endT.AddDate(0, 0, -days)
	mk := func(t time.Time) map[string]any {
		return map[string]any{"year": t.Year(), "month": int(t.Month()), "day": t.Day(), "timeZone": map[string]string{"id": "America/Los_Angeles"}}
	}
	res.Start, res.End, res.Freshness = startT.Format("2006-01-02"), endT.Format("2006-01-02"), endT.AddDate(0, 0, -1).Format("2006-01-02")
	req := map[string]any{
		"timelineSpec": map[string]any{"aggregationPeriod": "DAILY", "startTime": mk(startT), "endTime": mk(endT)},
		"metrics":      kind.Metrics,
		"pageSize":     1000,
	}
	byDate := map[string]map[string]float64{}
	for page := 0; page < 20; page++ {
		var out struct {
			Rows []struct {
				StartTime apiDate `json:"startTime"`
				Metrics   []struct {
					Metric       string `json:"metric"`
					DecimalValue struct {
						Value string `json:"value"`
					} `json:"decimalValue"`
				} `json:"metrics"`
			} `json:"rows"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := c.reportingDo(http.MethodPost, base+":query", req, &out); err != nil {
			return res, err
		}
		for _, r := range out.Rows {
			d := r.StartTime.String()
			if byDate[d] == nil {
				byDate[d] = map[string]float64{}
			}
			for _, m := range r.Metrics {
				if v, err := strconv.ParseFloat(m.DecimalValue.Value, 64); err == nil {
					byDate[d][m.Metric] = v
				}
			}
		}
		if out.NextPageToken == "" {
			break
		}
		req["pageToken"] = out.NextPageToken
	}
	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	for _, d := range dates {
		res.Points = append(res.Points, VitalsPoint{Date: d, Values: byDate[d]})
	}
	return res, nil
}

// DiscoveredApp is an app the service account can see in the Play Developer Reporting API.
type DiscoveredApp struct {
	Package     string `json:"package"`
	DisplayName string `json:"display_name"`
}

// DiscoverApps lists the apps the service account can see (apps.search, read-only). The Play APIs have no call that
// enumerates every app of a developer account, so apps without reporting access or never published can be missing.
func (c *Client) DiscoverApps() ([]DiscoveredApp, error) {
	var out []DiscoveredApp
	token := ""
	for page := 0; page < 50; page++ {
		path := "/v1beta1/apps:search?pageSize=1000"
		if token != "" {
			path += "&pageToken=" + token
		}
		var doc struct {
			Apps []struct {
				PackageName string `json:"packageName"`
				DisplayName string `json:"displayName"`
			} `json:"apps"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := c.reportingDo(http.MethodGet, path, nil, &doc); err != nil {
			return nil, err
		}
		for _, a := range doc.Apps {
			out = append(out, DiscoveredApp{Package: a.PackageName, DisplayName: a.DisplayName})
		}
		if doc.NextPageToken == "" {
			break
		}
		token = doc.NextPageToken
	}
	return out, nil
}
