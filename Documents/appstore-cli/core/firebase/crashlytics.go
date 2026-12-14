package firebase

import (
	"context"
	"fmt"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/store"
)

// crashlyticsBase is the Crashlytics REST surface firebase-tools itself uses (v1alpha reports). The old v1beta
// :queryCrashlytics endpoint answers 404 and is gone.
const crashlyticsBase = "/v1alpha"

// ResolveAndroidAppID finds the Firebase App ID (1:<number>:android:<hex>) of a package in the project through the
// Firebase Management API (read-only).
func (c *Client) ResolveAndroidAppID(androidPackage string) (string, error) {
	var doc struct {
		Apps []struct {
			AppID       string `json:"appId"`
			PackageName string `json:"packageName"`
		} `json:"apps"`
	}
	if err := c.getJSON(c.api("firebase.googleapis.com", fmt.Sprintf("/v1beta1/projects/%s/androidApps?pageSize=100", c.projectID)), &doc); err != nil {
		return "", err
	}
	for _, a := range doc.Apps {
		if a.PackageName == androidPackage {
			return a.AppID, nil
		}
	}
	return "", fmt.Errorf("the Firebase project %s has no Android app for package %s", c.projectID, androidPackage)
}

func i64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// GetCrashReport reads the top issues report (v1alpha reports/topIssues) of an Android app. appID may be empty:
// it is then resolved from the package through the Management API. topIssues takes no issue filter (HTTP 400),
// counts per issue come from the report rows themselves.
func (c *Client) GetCrashReport(appID, androidPackage string, days int) (store.CrashReport, error) {
	if appID == "" {
		id, err := c.ResolveAndroidAppID(androidPackage)
		if err != nil {
			return store.CrashReport{}, err
		}
		appID = id
	}
	parts := strings.Split(appID, ":")
	if len(parts) < 4 || parts[1] == "" {
		return store.CrashReport{}, fmt.Errorf("%q is not a Firebase App ID (1:<project number>:android:<id>)", appID)
	}
	end := time.Now().UTC()
	start := end.AddDate(0, 0, -days)
	q := url.Values{}
	q.Set("filter.interval.start_time", start.Format(time.RFC3339))
	q.Set("filter.interval.end_time", end.Format(time.RFC3339))
	q.Set("page_size", "25")
	var doc struct {
		Groups []struct {
			Issue struct {
				ID       string `json:"id"`
				Title    string `json:"title"`
				Subtitle string `json:"subtitle"`
				Type     string `json:"errorType"`
			} `json:"issue"`
			Metrics []struct {
				EventsCount        any     `json:"eventsCount"`
				ImpactedUsersCount any     `json:"impactedUsersCount"`
				ImpactedUsers      any     `json:"impactedUsers"`
				TotalUsersCount    any     `json:"totalUsersCount"`
				CrashFree          float64 `json:"crashFreeUsersPercentage"`
			} `json:"metrics"`
		} `json:"groups"`
	}
	u := c.api("firebasecrashlytics.googleapis.com", fmt.Sprintf("%s/projects/%s/apps/%s/reports/topIssues?%s", crashlyticsBase, parts[1], appID, q.Encode()))
	if err := c.getJSON(u, &doc); err != nil {
		return store.CrashReport{}, err
	}
	r := store.CrashReport{Period: fmt.Sprintf("%dd", days), TopIssues: []map[string]any{}}
	var totalUsers int64
	for _, g := range doc.Groups {
		var events, users int64
		for _, m := range g.Metrics {
			events += i64(m.EventsCount)
			u := i64(m.ImpactedUsersCount)
			if u == 0 {
				u = i64(m.ImpactedUsers)
			}
			users += u
			if t := i64(m.TotalUsersCount); t > totalUsers {
				totalUsers = t
			}
			if m.CrashFree > 0 {
				r.CrashFreeRate = m.CrashFree / 100
			}
		}
		r.TotalCrashes += int(events)
		r.AffectedUsers += int(users)
		r.TopIssues = append(r.TopIssues, map[string]any{"id": g.Issue.ID, "title": g.Issue.Title, "subtitle": g.Issue.Subtitle, "type": g.Issue.Type, "count": events, "affected_users": users})
	}
	if r.CrashFreeRate == 0 && totalUsers > 0 {
		r.CrashFreeRate = 1 - float64(r.AffectedUsers)/float64(totalUsers)
	}
	return r, nil
}

type quotaTransport struct {
	base    http.RoundTripper
	project string
}

func (q quotaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("x-goog-user-project", q.project)
	return q.base.RoundTrip(r)
}

// ADCFile is the gcloud application-default credentials file (read-only use).
func ADCFile() string {
	if d := os.Getenv("CLOUDSDK_CONFIG"); d != "" {
		return filepath.Join(d, "application_default_credentials.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
}

// NewClientADC builds a client from the gcloud application-default credentials (a user login, or a service account),
// charging quota to the project. It is the fallback when the service account lacks the Crashlytics Viewer role.
func NewClientADC(projectID string) (*Client, error) {
	data, err := os.ReadFile(ADCFile())
	if err != nil {
		return nil, fmt.Errorf("no gcloud application-default credentials (run gcloud auth application-default login): %w", err)
	}
	ctx := context.Background()
	creds, err := google.CredentialsFromJSON(ctx, data, analyticsScope, cloudScope)
	if err != nil {
		return nil, fmt.Errorf("parse application-default credentials: %w", err)
	}
	hc := oauth2.NewClient(ctx, creds.TokenSource)
	hc.Transport = quotaTransport{base: hc.Transport, project: projectID}
	return &Client{projectID: projectID, http: hc}, nil
}
