package asc

import (
	"fmt"
	"net/url"
	"strings"
)

// EditableVersionState is the only App Store version state submit will touch.
const EditableVersionState = "PREPARE_FOR_SUBMISSION"

// SubmitOptions describes one App Store submission.
type SubmitOptions struct {
	AppID       string
	Platform    string // default IOS
	Version     string // marketing version, e.g. 2.4.0
	BuildNumber string // CFBundleVersion of the processed build
	// WhatsNew is applied to every locale in Locales; empty skips the step.
	WhatsNew string
	Locales  []string // default en-US
	// PhasedRelease enables the 7-day phased release for the version.
	PhasedRelease bool
	// ReleaseType is MANUAL or AFTER_APPROVAL; empty leaves it unchanged.
	ReleaseType string
	// UsesNonExemptEncryption is only sent when the build has no answer yet.
	UsesNonExemptEncryption bool
}

// SubmitStep is one planned (and later executed) change.
type SubmitStep struct {
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
	Done   bool   `json:"done,omitempty"`
}

// SubmitPlan is the outcome of the read-only checks: what submit would do.
type SubmitPlan struct {
	AppID        string       `json:"appId"`
	Platform     string       `json:"platform"`
	Version      string       `json:"version"`
	BuildNumber  string       `json:"build"`
	VersionID    string       `json:"versionId,omitempty"`
	VersionState string       `json:"versionState,omitempty"`
	BuildID      string       `json:"buildId"`
	Steps        []SubmitStep `json:"steps"`
	Notes        []string     `json:"notes,omitempty"`

	runs  []func(*submitState) error
	state submitState
}

type submitState struct {
	versionID    string
	submissionID string
}

func (p *SubmitPlan) add(action, detail string, run func(*submitState) error) {
	p.Steps = append(p.Steps, SubmitStep{Action: action, Detail: detail})
	p.runs = append(p.runs, run)
}

var validReleaseTypes = map[string]bool{"MANUAL": true, "AFTER_APPROVAL": true}

// PlanSubmit performs only GET requests and returns the steps a real submit
// would execute. It refuses unless the version is (or can become) editable
// in PREPARE_FOR_SUBMISSION and the build is VALID.
func (c *Client) PlanSubmit(o SubmitOptions) (*SubmitPlan, error) {
	if o.AppID == "" || o.Version == "" || o.BuildNumber == "" {
		return nil, fmt.Errorf("app id, version and build number are required")
	}
	if o.Platform == "" {
		o.Platform = "IOS"
	}
	o.Platform = strings.ToUpper(o.Platform)
	if o.ReleaseType != "" {
		o.ReleaseType = strings.ToUpper(o.ReleaseType)
		if !validReleaseTypes[o.ReleaseType] {
			return nil, fmt.Errorf("invalid release type %q (expected MANUAL or AFTER_APPROVAL)", o.ReleaseType)
		}
	}
	if len(o.Locales) == 0 {
		o.Locales = []string{"en-US"}
	}
	plan := &SubmitPlan{AppID: o.AppID, Platform: o.Platform, Version: o.Version, BuildNumber: o.BuildNumber}

	// 1. Build must exist and be VALID.
	build, err := c.FindBuild(o.AppID, o.Version, o.BuildNumber)
	if err != nil {
		return nil, err
	}
	switch {
	case build == nil:
		return nil, fmt.Errorf("build %s for version %s is not listed by App Store Connect (run: appctl builds wait)", o.BuildNumber, o.Version)
	case build.ProcessingState != "VALID":
		return nil, fmt.Errorf("build %s for version %s is %s, not VALID (run: appctl builds wait)", o.BuildNumber, o.Version, build.ProcessingState)
	case build.Expired:
		return nil, fmt.Errorf("build %s for version %s is expired", o.BuildNumber, o.Version)
	}
	plan.BuildID = build.ID

	// 2. Find the editable version.
	refs, err := c.FindVersions(o.AppID)
	if err != nil {
		return nil, err
	}
	var exact, editable *VersionRef
	for i := range refs {
		ref := refs[i]
		if !strings.EqualFold(ref.Platform, o.Platform) {
			continue
		}
		if ref.VersionString == o.Version {
			exact = &refs[i]
		} else if ref.State == EditableVersionState && editable == nil {
			editable = &refs[i]
		}
	}
	var versionID string
	updateAttrs := map[string]any{}
	switch {
	case exact != nil:
		if exact.State != EditableVersionState {
			return nil, fmt.Errorf("version %s is in state %s; submit only works on %s", o.Version, exact.State, EditableVersionState)
		}
		versionID = exact.ID
		plan.VersionState = exact.State
	case editable != nil:
		versionID = editable.ID
		plan.VersionState = editable.State
		updateAttrs["versionString"] = o.Version
		plan.Notes = append(plan.Notes, fmt.Sprintf("reusing editable version %s and renaming it to %s", editable.VersionString, o.Version))
	}
	plan.VersionID = versionID
	plan.state.versionID = versionID

	if versionID == "" {
		attributes := map[string]any{"platform": o.Platform, "versionString": o.Version}
		if o.ReleaseType != "" {
			attributes["releaseType"] = o.ReleaseType
		}
		plan.VersionState = EditableVersionState
		plan.add("create-version", fmt.Sprintf("create %s version %s", o.Platform, o.Version), func(st *submitState) error {
			var out map[string]any
			body := resource("appStoreVersions", "", attributes, map[string]any{"app": relation("apps", o.AppID)})
			if err := c.do("POST", "/v1/appStoreVersions", nil, body, &out); err != nil {
				return err
			}
			items := dataItems(out)
			if len(items) == 0 {
				return fmt.Errorf("create version returned no data")
			}
			st.versionID = str(items[0], "id")
			return nil
		})
	} else {
		if o.ReleaseType != "" {
			current, err := c.versionReleaseType(versionID)
			if err != nil {
				return nil, err
			}
			if current != o.ReleaseType {
				updateAttrs["releaseType"] = o.ReleaseType
			}
		}
		if len(updateAttrs) > 0 {
			attributes := updateAttrs
			plan.add("update-version", describeAttrs(attributes), func(st *submitState) error {
				body := resource("appStoreVersions", versionID, attributes, nil)
				return c.do("PATCH", "/v1/appStoreVersions/"+url.PathEscape(versionID), nil, body, nil)
			})
		}
	}

	// 3. What's New per locale.
	if o.WhatsNew != "" {
		existing := map[string]localization{}
		if versionID != "" {
			existing, err = c.versionLocalizations(versionID)
			if err != nil {
				return nil, err
			}
		}
		for _, locale := range o.Locales {
			locale := locale
			whatsNew := o.WhatsNew
			current, found := existing[locale]
			switch {
			case found && current.WhatsNew == whatsNew:
				plan.Notes = append(plan.Notes, fmt.Sprintf("whatsNew (%s) already up to date", locale))
			case found:
				plan.add("set-whats-new", fmt.Sprintf("update %s whatsNew (%d chars)", locale, len(whatsNew)), func(st *submitState) error {
					body := resource("appStoreVersionLocalizations", current.ID, map[string]any{"whatsNew": whatsNew}, nil)
					return c.do("PATCH", "/v1/appStoreVersionLocalizations/"+url.PathEscape(current.ID), nil, body, nil)
				})
			default:
				plan.add("set-whats-new", fmt.Sprintf("set %s whatsNew (%d chars)", locale, len(whatsNew)), func(st *submitState) error {
					// Apple copies the previous version's localizations onto a newly
					// created version, so re-read at execution time: update the copy
					// when it exists, create it only when it does not.
					fresh, err := c.versionLocalizations(st.versionID)
					if err != nil {
						return err
					}
					if cur, ok := fresh[locale]; ok {
						body := resource("appStoreVersionLocalizations", cur.ID, map[string]any{"whatsNew": whatsNew}, nil)
						return c.do("PATCH", "/v1/appStoreVersionLocalizations/"+url.PathEscape(cur.ID), nil, body, nil)
					}
					body := resource("appStoreVersionLocalizations", "",
						map[string]any{"locale": locale, "whatsNew": whatsNew},
						map[string]any{"appStoreVersion": relation("appStoreVersions", st.versionID)})
					return c.do("POST", "/v1/appStoreVersionLocalizations", nil, body, nil)
				})
			}
		}
	}

	// 4. Attach the build.
	attached := false
	if versionID != "" {
		current, err := c.VersionBuild(versionID)
		if err != nil {
			return nil, err
		}
		attached = current != nil && current.ID == build.ID
	}
	if attached {
		plan.Notes = append(plan.Notes, "build already attached to the version")
	} else {
		buildID := build.ID
		plan.add("attach-build", fmt.Sprintf("attach build %s (%s)", o.BuildNumber, buildID), func(st *submitState) error {
			body := relation("builds", buildID)
			return c.do("PATCH", "/v1/appStoreVersions/"+url.PathEscape(st.versionID)+"/relationships/build", nil, body, nil)
		})
	}

	// 5. Export compliance.
	if build.UsesNonExemptEncryption == nil {
		buildID, value := build.ID, o.UsesNonExemptEncryption
		plan.add("export-compliance", fmt.Sprintf("set usesNonExemptEncryption=%t on the build", value), func(st *submitState) error {
			body := resource("builds", buildID, map[string]any{"usesNonExemptEncryption": value}, nil)
			return c.do("PATCH", "/v1/builds/"+url.PathEscape(buildID), nil, body, nil)
		})
	} else {
		plan.Notes = append(plan.Notes, fmt.Sprintf("build already declares usesNonExemptEncryption=%t", *build.UsesNonExemptEncryption))
	}

	// 6. Phased release.
	if o.PhasedRelease {
		has := false
		if versionID != "" {
			has, err = c.hasPhasedRelease(versionID)
			if err != nil {
				return nil, err
			}
		}
		if has {
			plan.Notes = append(plan.Notes, "phased release already configured")
		} else {
			plan.add("phased-release", "enable phased release", func(st *submitState) error {
				body := resource("appStoreVersionPhasedReleases", "",
					map[string]any{"phasedReleaseState": "INACTIVE"},
					map[string]any{"appStoreVersion": relation("appStoreVersions", st.versionID)})
				return c.do("POST", "/v1/appStoreVersionPhasedReleases", nil, body, nil)
			})
		}
	}

	// 7. Review submission.
	submissionID, itemPresent, err := c.openSubmission(o.AppID, o.Platform, versionID)
	if err != nil {
		return nil, err
	}
	if submissionID == "" {
		plan.add("create-review-submission", fmt.Sprintf("create %s review submission", o.Platform), func(st *submitState) error {
			var out map[string]any
			body := resource("reviewSubmissions", "", map[string]any{"platform": o.Platform},
				map[string]any{"app": relation("apps", o.AppID)})
			if err := c.do("POST", "/v1/reviewSubmissions", nil, body, &out); err != nil {
				return err
			}
			items := dataItems(out)
			if len(items) == 0 {
				return fmt.Errorf("create review submission returned no data")
			}
			st.submissionID = str(items[0], "id")
			return nil
		})
	} else {
		plan.Notes = append(plan.Notes, "reusing existing READY_FOR_REVIEW submission "+submissionID)
		plan.state.submissionID = submissionID
	}
	if itemPresent {
		plan.Notes = append(plan.Notes, "version already an item of the submission")
	} else {
		plan.add("add-submission-item", "add the version to the review submission", func(st *submitState) error {
			body := resource("reviewSubmissionItems", "", nil, map[string]any{
				"reviewSubmission": relation("reviewSubmissions", st.submissionID),
				"appStoreVersion":  relation("appStoreVersions", st.versionID),
			})
			return c.do("POST", "/v1/reviewSubmissionItems", nil, body, nil)
		})
	}
	plan.add("submit-for-review", "submit the review submission to Apple", func(st *submitState) error {
		body := resource("reviewSubmissions", st.submissionID, map[string]any{"submitted": true}, nil)
		return c.do("PATCH", "/v1/reviewSubmissions/"+url.PathEscape(st.submissionID), nil, body, nil)
	})
	return plan, nil
}

// ExecuteSubmit runs every planned step in order and stops at the first
// failure. It performs real App Store Connect mutations.
func (c *Client) ExecuteSubmit(plan *SubmitPlan) error {
	st := plan.state
	defer func() { // keep ids learned so far, also when a later step fails
		plan.state = st
		if st.versionID != "" {
			plan.VersionID = st.versionID
		}
	}()
	for i, run := range plan.runs {
		if err := run(&st); err != nil {
			return fmt.Errorf("step %d (%s) failed: %w", i+1, plan.Steps[i].Action, err)
		}
		plan.Steps[i].Done = true
	}
	plan.VersionID = st.versionID
	return nil
}

func describeAttrs(attributes map[string]any) string {
	parts := make([]string, 0, len(attributes))
	for _, key := range []string{"versionString", "releaseType"} {
		if v, ok := attributes[key]; ok {
			parts = append(parts, fmt.Sprintf("%s=%v", key, v))
		}
	}
	return strings.Join(parts, ", ")
}

type localization struct {
	ID       string
	Locale   string
	WhatsNew string
}

func (c *Client) versionLocalizations(versionID string) (map[string]localization, error) {
	query := url.Values{}
	query.Set("limit", "200")
	var payload map[string]any
	path := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", url.PathEscape(versionID))
	if err := c.getJSON(path, query, &payload); err != nil {
		return nil, err
	}
	result := map[string]localization{}
	for _, item := range dataItems(payload) {
		a := attrs(item)
		loc := localization{ID: str(item, "id"), Locale: str(a, "locale"), WhatsNew: str(a, "whatsNew")}
		result[loc.Locale] = loc
	}
	return result, nil
}

func (c *Client) versionReleaseType(versionID string) (string, error) {
	var payload map[string]any
	if err := c.getJSON("/v1/appStoreVersions/"+url.PathEscape(versionID), nil, &payload); err != nil {
		return "", err
	}
	items := dataItems(payload)
	if len(items) == 0 {
		return "", nil
	}
	return str(attrs(items[0]), "releaseType"), nil
}

func (c *Client) hasPhasedRelease(versionID string) (bool, error) {
	var payload map[string]any
	path := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionPhasedRelease", url.PathEscape(versionID))
	if err := c.getJSON(path, nil, &payload); err != nil {
		return false, err
	}
	return len(dataItems(payload)) > 0, nil
}

// openSubmission looks for an existing review submission for the app. It
// refuses when one is already waiting for or in review, reuses a
// READY_FOR_REVIEW one, and reports whether versionID is already an item.
func (c *Client) openSubmission(appID, platform, versionID string) (id string, itemPresent bool, err error) {
	query := url.Values{}
	query.Set("filter[app]", appID)
	query.Set("filter[platform]", platform)
	query.Set("filter[state]", "READY_FOR_REVIEW,WAITING_FOR_REVIEW,IN_REVIEW")
	query.Set("limit", "50")
	var payload map[string]any
	if err := c.getJSON("/v1/reviewSubmissions", query, &payload); err != nil {
		return "", false, err
	}
	for _, item := range dataItems(payload) {
		state := str(attrs(item), "state")
		if state == "WAITING_FOR_REVIEW" || state == "IN_REVIEW" {
			return "", false, fmt.Errorf("review submission %s is already %s for this app; wait for it or cancel it first", str(item, "id"), state)
		}
		if state == "READY_FOR_REVIEW" && id == "" {
			id = str(item, "id")
		}
	}
	if id == "" || versionID == "" {
		return id, false, nil
	}
	var items map[string]any
	q := url.Values{}
	q.Set("include", "appStoreVersion")
	q.Set("limit", "200")
	if err := c.getJSON(fmt.Sprintf("/v1/reviewSubmissions/%s/items", url.PathEscape(id)), q, &items); err != nil {
		return "", false, err
	}
	for _, item := range dataItems(items) {
		rel, _ := item["relationships"].(map[string]any)
		av, _ := rel["appStoreVersion"].(map[string]any)
		data, _ := av["data"].(map[string]any)
		if str(data, "id") == versionID {
			return id, true, nil
		}
	}
	return id, false, nil
}

// SubmissionID returns the review submission id once ExecuteSubmit created or
// reused one ("" before that).
func (p *SubmitPlan) SubmissionID() string { return p.state.submissionID }

// ReviewSubmissionState reads the current state of a review submission
// (read-only), e.g. WAITING_FOR_REVIEW.
func (c *Client) ReviewSubmissionState(id string) (string, error) {
	var payload map[string]any
	if err := c.getJSON("/v1/reviewSubmissions/"+url.PathEscape(id), nil, &payload); err != nil {
		return "", err
	}
	if data, ok := payload["data"].(map[string]any); ok {
		return str(attrs(data), "state"), nil
	}
	return "", nil
}
