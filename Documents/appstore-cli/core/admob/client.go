package admob

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Client reads the AdMob API v1 with the stored refresh token. Everything is read-only (admob.readonly).
type Client struct {
	http *http.Client
	base string
}

// APIError is a non-2xx answer from the AdMob API.
type APIError struct {
	Status  int
	Reason  string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("admob API %d %s: %s", e.Status, e.Reason, e.Message)
}

// NewClient builds a client from the stored refresh token and the OAuth client config.
func NewClient(ctx context.Context, cfg ClientConfig) (*Client, error) {
	data, err := os.ReadFile(TokenFile())
	if err != nil {
		return nil, ErrNoToken
	}
	var d tokenDoc
	if json.Unmarshal(data, &d) != nil || d.RefreshToken == "" {
		return nil, ErrNoToken
	}
	oc := &oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Scopes: []string{Scope}, Endpoint: oauth2.Endpoint{AuthURL: cfg.AuthURL, TokenURL: cfg.TokenURL}}
	hc := oc.Client(context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: 30 * time.Second}), &oauth2.Token{RefreshToken: d.RefreshToken})
	hc.Timeout = 60 * time.Second
	return &Client{http: hc, base: "https://admob.googleapis.com/v1"}, nil
}

// NewClientWithHTTP is for tests.
func NewClientWithHTTP(hc *http.Client, base string) *Client { return &Client{http: hc, base: base} }

func (c *Client) do(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Message string `json:"message"`
				Status  string `json:"status"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
			if len(msg) > 200 {
				msg = msg[:200]
			}
		}
		return &APIError{Status: resp.StatusCode, Reason: e.Error.Status, Message: msg}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Account is an AdMob publisher account.
type Account struct {
	Name        string `json:"name"`
	PublisherID string `json:"publisher_id"`
	Currency    string `json:"currency_code"`
	TimeZone    string `json:"reporting_time_zone"`
}

// App is an AdMob app. StoreID is the Play package or the numeric App Store id of a linked app.
type App struct {
	AppID    string `json:"app_id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	StoreID  string `json:"store_id,omitempty"`
	Linked   bool   `json:"linked"`
}

// Accounts lists the publisher accounts the grant can read.
func (c *Client) Accounts() ([]Account, error) {
	var doc struct {
		Account []struct {
			Name, PublisherID, CurrencyCode, ReportingTimeZone string
		} `json:"account"`
	}
	if err := c.do("GET", "/accounts", nil, &doc); err != nil {
		return nil, err
	}
	out := []Account{}
	for _, a := range doc.Account {
		out = append(out, Account{Name: a.Name, PublisherID: a.PublisherID, Currency: a.CurrencyCode, TimeZone: a.ReportingTimeZone})
	}
	return out, nil
}

// Apps lists the apps of an account (all pages).
func (c *Client) Apps(account string) ([]App, error) {
	out := []App{}
	token := ""
	for page := 0; page < 50; page++ {
		path := "/" + account + "/apps?pageSize=1000"
		if token != "" {
			path += "&pageToken=" + token
		}
		var doc struct {
			Apps []struct {
				AppID         string                                   `json:"appId"`
				Platform      string                                   `json:"platform"`
				ManualAppInfo struct{ DisplayName string }             `json:"manualAppInfo"`
				LinkedAppInfo struct{ AppStoreID, DisplayName string } `json:"linkedAppInfo"`
			} `json:"apps"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := c.do("GET", path, nil, &doc); err != nil {
			return nil, err
		}
		for _, a := range doc.Apps {
			out = append(out, App{AppID: a.AppID, Platform: a.Platform, Name: firstNonEmpty(a.LinkedAppInfo.DisplayName, a.ManualAppInfo.DisplayName), StoreID: a.LinkedAppInfo.AppStoreID, Linked: a.LinkedAppInfo.AppStoreID != ""})
		}
		if doc.NextPageToken == "" {
			break
		}
		token = doc.NextPageToken
	}
	return out, nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// ReportRow is one row of a network or mediation report; money is in the account currency.
type ReportRow struct {
	Dimensions map[string]string  `json:"dimensions"`
	Metrics    map[string]float64 `json:"metrics"`
}

// Report is a generated report.
type Report struct {
	Currency  string      `json:"currency_code,omitempty"`
	StartDate string      `json:"start_date"`
	EndDate   string      `json:"end_date"`
	Rows      []ReportRow `json:"rows"`
}

func dateObj(t time.Time) map[string]int {
	return map[string]int{"year": t.Year(), "month": int(t.Month()), "day": t.Day()}
}

// Generate runs networkReport or mediationReport ("network"/"mediation") for the last `days` days ending yesterday.
func (c *Client) Generate(account, kind string, days int, dims, metrics []string) (*Report, error) {
	end := time.Now().UTC().AddDate(0, 0, -1)
	start := end.AddDate(0, 0, -(days - 1))
	spec := map[string]any{
		"reportSpec": map[string]any{
			"dateRange":  map[string]any{"startDate": dateObj(start), "endDate": dateObj(end)},
			"dimensions": dims, "metrics": metrics,
			"sortConditions": []map[string]any{{"metric": metrics[0], "order": "DESCENDING"}},
		},
	}
	var chunks []struct {
		Header struct {
			LocalizationSettings struct{ CurrencyCode string } `json:"localizationSettings"`
		} `json:"header"`
		Row *struct {
			DimensionValues map[string]struct {
				Value        string `json:"value"`
				DisplayLabel string `json:"displayLabel"`
			} `json:"dimensionValues"`
			MetricValues map[string]struct {
				MicrosValue  string  `json:"microsValue"`
				IntegerValue string  `json:"integerValue"`
				DoubleValue  float64 `json:"doubleValue"`
			} `json:"metricValues"`
		} `json:"row"`
	}
	if err := c.do("POST", "/"+account+"/"+kind+"Report:generate", spec, &chunks); err != nil {
		return nil, err
	}
	r := &Report{StartDate: start.Format("2006-01-02"), EndDate: end.Format("2006-01-02"), Rows: []ReportRow{}}
	for _, ch := range chunks {
		if cc := ch.Header.LocalizationSettings.CurrencyCode; cc != "" {
			r.Currency = cc
		}
		if ch.Row == nil {
			continue
		}
		row := ReportRow{Dimensions: map[string]string{}, Metrics: map[string]float64{}}
		for k, v := range ch.Row.DimensionValues {
			row.Dimensions[k] = v.Value
			if v.DisplayLabel != "" {
				row.Dimensions[k+"_label"] = v.DisplayLabel
			}
		}
		for k, v := range ch.Row.MetricValues {
			switch {
			case v.MicrosValue != "":
				n, _ := strconv.ParseFloat(v.MicrosValue, 64)
				row.Metrics[k] = n / 1e6
			case v.IntegerValue != "":
				n, _ := strconv.ParseFloat(v.IntegerValue, 64)
				row.Metrics[k] = n
			default:
				row.Metrics[k] = v.DoubleValue
			}
		}
		r.Rows = append(r.Rows, row)
	}
	return r, nil
}
