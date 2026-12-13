package asc

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// VersionRef identifies one App Store version together with its API id.
type VersionRef struct {
	ID            string
	Platform      string
	VersionString string
	State         string
}

// FindVersions lists App Store versions for an app, keeping the resource ids.
func (c *Client) FindVersions(appID string) ([]VersionRef, error) {
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/appStoreVersions", url.PathEscape(appID)), nil, &payload); err != nil {
		return nil, err
	}
	items := dataItems(payload)
	refs := make([]VersionRef, 0, len(items))
	for _, item := range items {
		attributes := attrs(item)
		refs = append(refs, VersionRef{
			ID:            str(item, "id"),
			Platform:      str(attributes, "platform"),
			VersionString: str(attributes, "versionString"),
			State:         firstNonEmpty(str(attributes, "appStoreState"), str(attributes, "appVersionState"), str(attributes, "state")),
		})
	}
	return refs, nil
}

// DeleteVersion removes an App Store version record. App Store Connect only
// allows this for versions that were never submitted (e.g. PREPARE_FOR_SUBMISSION).
// Callers must check the state first; this is irreversible.
func (c *Client) DeleteVersion(versionID string) error {
	if versionID == "" {
		return fmt.Errorf("empty version id")
	}
	token, err := c.bearerToken()
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/v1/appStoreVersions/%s", url.PathEscape(versionID))
	req, err := http.NewRequest(http.MethodDelete, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var parsed struct {
			Errors []struct {
				Detail string `json:"detail"`
			} `json:"errors"`
		}
		if json.Unmarshal(body, &parsed) == nil && len(parsed.Errors) > 0 {
			details := make([]string, 0, len(parsed.Errors))
			for _, e := range parsed.Errors {
				if e.Detail != "" {
					details = append(details, e.Detail)
				}
			}
			if len(details) > 0 {
				return fmt.Errorf("app store connect refused DELETE (%d): %s", resp.StatusCode, strings.Join(details, " | "))
			}
		}
		return fmt.Errorf("app store connect %s %s: %s", req.Method, path, truncate(body))
	}
	return nil
}
