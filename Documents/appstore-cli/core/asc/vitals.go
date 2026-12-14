package asc

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// PerfMetric is the latest point of one perfPowerMetrics series.
type PerfMetric struct {
	Category   string  `json:"category"` // LAUNCH, HANG, MEMORY, DISK, BATTERY, TERMINATION, ANIMATION
	Metric     string  `json:"metric"`   // e.g. timeToFirstDrawKey
	Unit       string  `json:"unit,omitempty"`
	Percentile string  `json:"percentile,omitempty"`
	Device     string  `json:"device,omitempty"`
	Version    string  `json:"version,omitempty"`
	Value      float64 `json:"value"`
	Goal       string  `json:"goal,omitempty"`
}

// DiagnosticSignature is one diagnostic signature of a build.
type DiagnosticSignature struct {
	Type      string  `json:"type"`      // HANGS, LAUNCHES, DISK_WRITES
	Signature string  `json:"signature"` // symbol-level signature
	Weight    float64 `json:"weight"`    // share of the diagnostic samples
}

const xcodeMetricsAccept = "application/vnd.apple.xcode-metrics+json"

// GetPerfMetrics reads the latest point of every power and performance metric of the app (read-only).
func (c *Client) GetPerfMetrics(appID string) ([]PerfMetric, error) {
	body, _, err := c.getWithAccept("/v1/apps/"+appID+"/perfPowerMetrics", url.Values{"filter[platform]": {"IOS"}}, xcodeMetricsAccept)
	if err != nil {
		return nil, err
	}
	var doc struct {
		ProductData []struct {
			MetricCategories []struct {
				Identifier string `json:"identifier"`
				Metrics    []struct {
					Identifier string `json:"identifier"`
					Unit       struct {
						Identifier string `json:"identifier"`
					} `json:"unit"`
					Datasets []struct {
						FilterCriteria struct {
							Percentile string `json:"percentile"`
							Device     string `json:"device"`
						} `json:"filterCriteria"`
						Points []struct {
							Version string  `json:"version"`
							Value   float64 `json:"value"`
							Goal    string  `json:"goal"`
						} `json:"points"`
					} `json:"datasets"`
				} `json:"metrics"`
			} `json:"metricCategories"`
		} `json:"productData"`
	}
	if err := jsonUnmarshal(body, &doc); err != nil {
		return nil, err
	}
	var out []PerfMetric
	for _, pd := range doc.ProductData {
		for _, cat := range pd.MetricCategories {
			for _, m := range cat.Metrics {
				for _, ds := range m.Datasets {
					if len(ds.Points) == 0 {
						continue
					}
					p := ds.Points[len(ds.Points)-1]
					out = append(out, PerfMetric{Category: cat.Identifier, Metric: m.Identifier, Unit: m.Unit.Identifier,
						Percentile: ds.FilterCriteria.Percentile, Device: ds.FilterCriteria.Device, Version: p.Version, Value: p.Value, Goal: p.Goal})
				}
			}
		}
	}
	return out, nil
}

// LatestBuildID returns the newest uploaded build of the app ("" when there is none).
func (c *Client) LatestBuildID(appID string) (string, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.getJSON("/v1/builds", url.Values{"filter[app]": {appID}, "sort": {"-uploadedDate"}, "limit": {"1"}}, &out); err != nil {
		return "", err
	}
	if len(out.Data) == 0 {
		return "", nil
	}
	return out.Data[0].ID, nil
}

// GetDiagnosticSignatures lists the top diagnostic signatures of a build, optionally of one type.
func (c *Client) GetDiagnosticSignatures(buildID, diagType string, limit int) ([]DiagnosticSignature, error) {
	q := url.Values{"limit": {fmt.Sprint(limit)}}
	if diagType != "" {
		q.Set("filter[diagnosticType]", diagType)
	}
	var out struct {
		Data []struct {
			Attributes struct {
				DiagnosticType string  `json:"diagnosticType"`
				Signature      string  `json:"signature"`
				Weight         float64 `json:"weight"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := c.getJSON("/v1/builds/"+buildID+"/diagnosticSignatures", q, &out); err != nil {
		return nil, err
	}
	var sigs []DiagnosticSignature
	for _, d := range out.Data {
		sigs = append(sigs, DiagnosticSignature{Type: d.Attributes.DiagnosticType, Signature: strings.TrimSpace(d.Attributes.Signature), Weight: d.Attributes.Weight})
	}
	sort.SliceStable(sigs, func(i, j int) bool { return sigs[i].Weight > sigs[j].Weight })
	return sigs, nil
}
