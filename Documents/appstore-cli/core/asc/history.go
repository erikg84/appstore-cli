package asc

import (
	"fmt"
	"net/url"
	"sort"
)

// VersionDetail is one App Store version with its API id and dates.
type VersionDetail struct {
	ID            string `json:"id"`
	Platform      string `json:"platform"`
	VersionString string `json:"version_string"`
	State         string `json:"state"`
	ReleaseType   string `json:"release_type,omitempty"`
	CreatedDate   string `json:"created_date,omitempty"`
}

// ListVersionDetails lists every App Store version of the app, newest first.
func (c *Client) ListVersionDetails(appID string) ([]VersionDetail, error) {
	q := url.Values{}
	q.Set("limit", "200")
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/appStoreVersions", url.PathEscape(appID)), q, &payload); err != nil {
		return nil, err
	}
	out := []VersionDetail{}
	for _, item := range dataItems(payload) {
		a := attrs(item)
		out = append(out, VersionDetail{
			ID: str(item, "id"), Platform: str(a, "platform"), VersionString: str(a, "versionString"),
			State:       firstNonEmpty(str(a, "appStoreState"), str(a, "appVersionState"), str(a, "state")),
			ReleaseType: str(a, "releaseType"), CreatedDate: str(a, "createdDate"),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedDate > out[j].CreatedDate })
	return out, nil
}

// ListBuildDetails lists builds of the app (newest upload first), with the
// marketing version each belongs to.
func (c *Client) ListBuildDetails(appID string, limit int) ([]BuildRef, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	q := url.Values{}
	q.Set("filter[app]", appID)
	q.Set("include", "preReleaseVersion")
	q.Set("sort", "-uploadedDate")
	q.Set("limit", fmt.Sprint(limit))
	var payload map[string]any
	if err := c.getJSON("/v1/builds", q, &payload); err != nil {
		return nil, err
	}
	pre := map[string]string{}
	if included, ok := payload["included"].([]any); ok {
		for _, raw := range included {
			if m, ok := raw.(map[string]any); ok && str(m, "type") == "preReleaseVersions" {
				pre[str(m, "id")] = str(attrs(m), "version")
			}
		}
	}
	out := []BuildRef{}
	for _, item := range dataItems(payload) {
		out = append(out, buildFrom(item, pre))
	}
	return out, nil
}

// SubmissionItem is one thing (usually a version) inside a review submission.
type SubmissionItem struct {
	ID        string `json:"id"`
	State     string `json:"state,omitempty"`
	VersionID string `json:"version_id,omitempty"`
}

// SubmissionDetail is a review submission with its items.
type SubmissionDetail struct {
	ID            string           `json:"id"`
	State         string           `json:"state"`
	Platform      string           `json:"platform,omitempty"`
	SubmittedDate string           `json:"submitted_date,omitempty"`
	Items         []SubmissionItem `json:"items"`
}

// ListReviewSubmissions lists review submissions of the app with their items,
// newest first (read-only).
func (c *Client) ListReviewSubmissions(appID string) ([]SubmissionDetail, error) {
	q := url.Values{}
	q.Set("include", "items")
	q.Set("limit", "50")
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/reviewSubmissions", url.PathEscape(appID)), q, &payload); err != nil {
		return nil, err
	}
	items := map[string]SubmissionItem{}
	if included, ok := payload["included"].([]any); ok {
		for _, raw := range included {
			m, ok := raw.(map[string]any)
			if !ok || str(m, "type") != "reviewSubmissionItems" {
				continue
			}
			it := SubmissionItem{ID: str(m, "id"), State: str(attrs(m), "state")}
			if rel, ok := m["relationships"].(map[string]any); ok {
				if av, ok := rel["appStoreVersion"].(map[string]any); ok {
					if d, ok := av["data"].(map[string]any); ok {
						it.VersionID = str(d, "id")
					}
				}
			}
			items[it.ID] = it
		}
	}
	out := []SubmissionDetail{}
	for _, item := range dataItems(payload) {
		a := attrs(item)
		d := SubmissionDetail{ID: str(item, "id"), State: str(a, "state"), Platform: str(a, "platform"), SubmittedDate: str(a, "submittedDate"), Items: []SubmissionItem{}}
		if rel, ok := item["relationships"].(map[string]any); ok {
			if r, ok := rel["items"].(map[string]any); ok {
				if list, ok := r["data"].([]any); ok {
					for _, e := range list {
						if m, ok := e.(map[string]any); ok {
							if it, ok := items[str(m, "id")]; ok {
								d.Items = append(d.Items, it)
							}
						}
					}
				}
			}
		}
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SubmittedDate > out[j].SubmittedDate })
	return out, nil
}

// PhasedReleaseInfo is the phased-release state of one version.
type PhasedReleaseInfo struct {
	State      string `json:"state"`
	CurrentDay int    `json:"current_day_number,omitempty"`
	StartDate  string `json:"start_date,omitempty"`
}

// PhasedRelease reads the phased release of a version; nil when it has none.
func (c *Client) PhasedRelease(versionID string) (*PhasedReleaseInfo, error) {
	var payload map[string]any
	path := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionPhasedRelease", url.PathEscape(versionID))
	if err := c.getJSON(path, nil, &payload); err != nil {
		return nil, err
	}
	items := dataItems(payload)
	if len(items) == 0 {
		return nil, nil
	}
	a := attrs(items[0])
	return &PhasedReleaseInfo{State: str(a, "phasedReleaseState"), CurrentDay: intVal(a, "currentDayNumber"), StartDate: str(a, "startDate")}, nil
}

// AppInfo is the identity of an App Store Connect app record.
type AppInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	BundleID string `json:"bundle_id"`
	SKU      string `json:"sku,omitempty"`
}

// GetApp reads one app record (read-only).
func (c *Client) GetApp(appID string) (*AppInfo, error) {
	var payload map[string]any
	if err := c.getJSON("/v1/apps/"+url.PathEscape(appID), nil, &payload); err != nil {
		return nil, err
	}
	items := dataItems(payload)
	if len(items) == 0 {
		return nil, fmt.Errorf("app %s: empty answer", appID)
	}
	a := attrs(items[0])
	return &AppInfo{ID: str(items[0], "id"), Name: str(a, "name"), BundleID: str(a, "bundleId"), SKU: str(a, "sku")}, nil
}

// VersionWhatsNew returns the "What's New" text per locale of a version.
func (c *Client) VersionWhatsNew(versionID string) (map[string]string, error) {
	locs, err := c.versionLocalizations(versionID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for locale, l := range locs {
		out[locale] = l.WhatsNew
	}
	return out, nil
}
