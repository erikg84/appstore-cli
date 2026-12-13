package asc

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// BuildRef is one processed (or processing) build with its resource id.
type BuildRef struct {
	ID                      string `json:"id"`
	Number                  string `json:"build"`
	Version                 string `json:"version,omitempty"`
	ProcessingState         string `json:"processingState"`
	UsesNonExemptEncryption *bool  `json:"usesNonExemptEncryption,omitempty"`
	Expired                 bool   `json:"expired,omitempty"`
	UploadedDate            string `json:"uploadedDate,omitempty"`
}

func buildFrom(item map[string]any, preRelease map[string]string) BuildRef {
	attributes := attrs(item)
	ref := BuildRef{
		ID:              str(item, "id"),
		Number:          str(attributes, "version"),
		ProcessingState: str(attributes, "processingState"),
		Expired:         boolVal(attributes, "expired"),
		UploadedDate:    str(attributes, "uploadedDate"),
	}
	if v, ok := attributes["usesNonExemptEncryption"].(bool); ok {
		ref.UsesNonExemptEncryption = &v
	}
	if rel, ok := item["relationships"].(map[string]any); ok {
		if pre, ok := rel["preReleaseVersion"].(map[string]any); ok {
			if data, ok := pre["data"].(map[string]any); ok {
				ref.Version = preRelease[str(data, "id")]
			}
		}
	}
	return ref
}

// FindBuild returns the build with the given marketing version and build
// number, or nil when App Store Connect has not listed it (yet).
func (c *Client) FindBuild(appID, version, buildNumber string) (*BuildRef, error) {
	query := url.Values{}
	query.Set("filter[app]", appID)
	query.Set("filter[version]", buildNumber)
	query.Set("filter[preReleaseVersion.version]", version)
	query.Set("include", "preReleaseVersion")
	query.Set("limit", "50")
	var payload map[string]any
	if err := c.getJSON("/v1/builds", query, &payload); err != nil {
		return nil, err
	}
	preRelease := map[string]string{}
	if included, ok := payload["included"].([]any); ok {
		for _, raw := range included {
			if m, ok := raw.(map[string]any); ok && str(m, "type") == "preReleaseVersions" {
				preRelease[str(m, "id")] = str(attrs(m), "version")
			}
		}
	}
	for _, item := range dataItems(payload) {
		ref := buildFrom(item, preRelease)
		if ref.Number != buildNumber {
			continue
		}
		if ref.Version != "" && ref.Version != version {
			continue
		}
		return &ref, nil
	}
	return nil, nil
}

// VersionBuild returns the build attached to an App Store version, or nil.
func (c *Client) VersionBuild(versionID string) (*BuildRef, error) {
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/appStoreVersions/%s/build", url.PathEscape(versionID)), nil, &payload); err != nil {
		return nil, err
	}
	items := dataItems(payload)
	if len(items) == 0 {
		return nil, nil
	}
	ref := buildFrom(items[0], nil)
	return &ref, nil
}

// terminalBuildStates never leave their state; waiting on them is pointless.
var terminalBuildFailures = map[string]bool{"FAILED": true, "INVALID": true}

// WaitForBuild polls until the build reaches processingState VALID. It stops
// early with an error when processing FAILED/INVALID, and when ctx expires.
// onPoll (optional) is called after every poll with a human-readable state.
func (c *Client) WaitForBuild(ctx context.Context, appID, version, buildNumber string, interval time.Duration, onPoll func(state string)) (*BuildRef, error) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	sleep := pollSleep
	for {
		ref, err := c.FindBuild(appID, version, buildNumber)
		if err != nil {
			return nil, err
		}
		state := "NOT_LISTED_YET"
		if ref != nil {
			state = ref.ProcessingState
		}
		if onPoll != nil {
			onPoll(state)
		}
		if ref != nil {
			switch {
			case ref.ProcessingState == "VALID":
				return ref, nil
			case terminalBuildFailures[strings.ToUpper(ref.ProcessingState)]:
				return ref, fmt.Errorf("build %s (%s) processing ended in state %s", buildNumber, version, ref.ProcessingState)
			}
		}
		if err := sleep(ctx, interval); err != nil {
			return ref, fmt.Errorf("timed out waiting for build %s (%s); last state %s", buildNumber, version, state)
		}
	}
}

// pollSleep is replaced in tests so polling loops run instantly.
var pollSleep = sleepContext

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
