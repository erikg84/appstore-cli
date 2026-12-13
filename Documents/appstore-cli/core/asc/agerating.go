package asc

import (
	"fmt"
	"net/url"
	"sort"
)

// AppInfoRef is one appInfo record of an app with its state.
type AppInfoRef struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// ListAppInfos lists the app's appInfo records (one per editable/live state).
func (c *Client) ListAppInfos(appID string) ([]AppInfoRef, error) {
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/appInfos", url.PathEscape(appID)), nil, &payload); err != nil {
		return nil, err
	}
	out := []AppInfoRef{}
	for _, item := range dataItems(payload) {
		a := attrs(item)
		out = append(out, AppInfoRef{ID: str(item, "id"), State: firstNonEmpty(str(a, "appStoreState"), str(a, "state"))})
	}
	return out, nil
}

// AgeRating is an age rating declaration; unset attributes are nil values.
type AgeRating struct {
	ID         string         `json:"id"`
	Attributes map[string]any `json:"attributes"`
}

// optionalAgeRating are attributes that are legitimately null (regional or
// informational); Apple does not require them for review submission.
var optionalAgeRating = map[string]bool{
	"developerAgeRatingInfoUrl": true, "gracRatingClassificationNumber": true, "kidsAgeBand": true,
	"ageRatingOverride": true, "ageRatingOverrideV2": true, "koreaAgeRatingOverride": true,
}

// IsOptionalAgeRating reports whether an unset attribute is normally optional.
func IsOptionalAgeRating(name string) bool { return optionalAgeRating[name] }

// Unset returns the attribute names whose value is null, sorted.
func (a AgeRating) Unset() []string {
	out := []string{}
	for k, v := range a.Attributes {
		if v == nil {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// UnsetRequired is Unset without the normally optional attributes.
func (a AgeRating) UnsetRequired() []string {
	out := []string{}
	for _, k := range a.Unset() {
		if !optionalAgeRating[k] {
			out = append(out, k)
		}
	}
	return out
}

// AgeRatingDeclaration reads the declaration of an appInfo.
func (c *Client) AgeRatingDeclaration(appInfoID string) (*AgeRating, error) {
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/appInfos/%s/ageRatingDeclaration", url.PathEscape(appInfoID)), nil, &payload); err != nil {
		return nil, err
	}
	items := dataItems(payload)
	if len(items) == 0 {
		return nil, fmt.Errorf("appInfo %s has no ageRatingDeclaration", appInfoID)
	}
	a := attrs(items[0])
	if a == nil {
		a = map[string]any{}
	}
	return &AgeRating{ID: str(items[0], "id"), Attributes: a}, nil
}

// SetAgeRatingAttribute PATCHes one attribute of an age rating declaration.
func (c *Client) SetAgeRatingAttribute(declarationID, field string, value any) error {
	body := resource("ageRatingDeclarations", declarationID, map[string]any{field: value}, nil)
	return c.do("PATCH", "/v1/ageRatingDeclarations/"+url.PathEscape(declarationID), nil, body, nil)
}
