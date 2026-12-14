package asc

import (
	"fmt"
	"net/url"
	"strings"
)

// ScreenshotSet is one screenshot set (display type) of a version localization.
type ScreenshotSet struct {
	DisplayType string `json:"display_type"`
	Count       int    `json:"count"`
}

// VersionLocalizationInfo is the store text of one locale of an App Store version.
type VersionLocalizationInfo struct {
	Locale          string          `json:"locale"`
	Description     string          `json:"description"`
	Keywords        string          `json:"keywords,omitempty"`
	PromotionalText string          `json:"promotional_text,omitempty"`
	WhatsNew        string          `json:"whats_new,omitempty"`
	SupportURL      string          `json:"support_url,omitempty"`
	MarketingURL    string          `json:"marketing_url,omitempty"`
	Screenshots     []ScreenshotSet `json:"screenshot_sets"`
}

// InfoLocalizationInfo is the app-level text of one locale (name, subtitle, privacy URLs).
type InfoLocalizationInfo struct {
	Locale            string `json:"locale"`
	Name              string `json:"name"`
	Subtitle          string `json:"subtitle,omitempty"`
	PrivacyPolicyURL  string `json:"privacy_policy_url,omitempty"`
	PrivacyChoicesURL string `json:"privacy_choices_url,omitempty"`
}

// ListingInfo is the App Store listing: appInfo (categories, app-level localizations) and one version's localizations.
type ListingInfo struct {
	AppInfoID         string                    `json:"app_info_id,omitempty"`
	AppInfoState      string                    `json:"app_info_state,omitempty"`
	PrimaryCategory   string                    `json:"primary_category,omitempty"`
	SecondaryCategory string                    `json:"secondary_category,omitempty"`
	InfoLocalizations []InfoLocalizationInfo    `json:"info_localizations"`
	VersionID         string                    `json:"version_id,omitempty"`
	Version           string                    `json:"version,omitempty"`
	VersionState      string                    `json:"version_state,omitempty"`
	Localizations     []VersionLocalizationInfo `json:"localizations"`
}

// editableVersionState ranks the states a human edits listing text in; a live version is the fallback.
func versionRank(state string) int {
	switch state {
	case "PREPARE_FOR_SUBMISSION", "DEVELOPER_REJECTED", "REJECTED", "METADATA_REJECTED", "WAITING_FOR_REVIEW", "IN_REVIEW", "READY_FOR_REVIEW":
		return 0
	case "READY_FOR_SALE", "PENDING_DEVELOPER_RELEASE", "PENDING_APPLE_RELEASE", "PROCESSING_FOR_DISTRIBUTION", "PENDING_CONTRACT":
		return 1
	}
	return 2
}

// ReadListing reads the iOS listing of an app (read-only). locale ("" = all) limits the localizations.
func (c *Client) ReadListing(appID, locale string) (*ListingInfo, error) {
	info := &ListingInfo{InfoLocalizations: []InfoLocalizationInfo{}, Localizations: []VersionLocalizationInfo{}}
	var infos struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				AppStoreState string `json:"appStoreState"`
				State         string `json:"state"`
			} `json:"attributes"`
			Relationships struct {
				PrimaryCategory struct {
					Data *struct {
						ID string `json:"id"`
					} `json:"data"`
				} `json:"primaryCategory"`
				SecondaryCategory struct {
					Data *struct {
						ID string `json:"id"`
					} `json:"data"`
				} `json:"secondaryCategory"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/appInfos", url.PathEscape(appID)), url.Values{"include": {"primaryCategory,secondaryCategory"}}, &infos); err != nil {
		return nil, err
	}
	if len(infos.Data) > 0 {
		pick := infos.Data[0]
		for _, d := range infos.Data { // prefer the editable appInfo over the live one
			if st := firstNonEmpty(d.Attributes.AppStoreState, d.Attributes.State); st != "READY_FOR_SALE" && st != "" {
				pick = d
				break
			}
		}
		info.AppInfoID = pick.ID
		info.AppInfoState = firstNonEmpty(pick.Attributes.AppStoreState, pick.Attributes.State)
		if pick.Relationships.PrimaryCategory.Data != nil {
			info.PrimaryCategory = pick.Relationships.PrimaryCategory.Data.ID
		}
		if pick.Relationships.SecondaryCategory.Data != nil {
			info.SecondaryCategory = pick.Relationships.SecondaryCategory.Data.ID
		}
		var locs struct {
			Data []struct {
				Attributes struct {
					Locale            string `json:"locale"`
					Name              string `json:"name"`
					Subtitle          string `json:"subtitle"`
					PrivacyPolicyURL  string `json:"privacyPolicyUrl"`
					PrivacyChoicesURL string `json:"privacyChoicesUrl"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := c.getJSON("/v1/appInfos/"+url.PathEscape(pick.ID)+"/appInfoLocalizations", url.Values{"limit": {"200"}}, &locs); err != nil {
			return nil, err
		}
		for _, l := range locs.Data {
			a := l.Attributes
			if locale != "" && !strings.EqualFold(a.Locale, locale) {
				continue
			}
			info.InfoLocalizations = append(info.InfoLocalizations, InfoLocalizationInfo{Locale: a.Locale, Name: a.Name, Subtitle: a.Subtitle, PrivacyPolicyURL: a.PrivacyPolicyURL, PrivacyChoicesURL: a.PrivacyChoicesURL})
		}
	}
	versions, err := c.ListVersionDetails(appID)
	if err != nil {
		return nil, err
	}
	var best *VersionDetail
	for i := range versions {
		v := versions[i]
		if v.Platform != "" && v.Platform != "IOS" {
			continue
		}
		if best == nil || versionRank(v.State) < versionRank(best.State) {
			best = &versions[i]
		}
	}
	if best == nil {
		return info, nil
	}
	info.VersionID, info.Version, info.VersionState = best.ID, best.VersionString, best.State
	var vl struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Locale          string `json:"locale"`
				Description     string `json:"description"`
				Keywords        string `json:"keywords"`
				PromotionalText string `json:"promotionalText"`
				WhatsNew        string `json:"whatsNew"`
				SupportURL      string `json:"supportUrl"`
				MarketingURL    string `json:"marketingUrl"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := c.getJSON("/v1/appStoreVersions/"+url.PathEscape(best.ID)+"/appStoreVersionLocalizations", url.Values{"limit": {"200"}}, &vl); err != nil {
		return nil, err
	}
	for _, l := range vl.Data {
		a := l.Attributes
		if locale != "" && !strings.EqualFold(a.Locale, locale) {
			continue
		}
		loc := VersionLocalizationInfo{Locale: a.Locale, Description: a.Description, Keywords: a.Keywords, PromotionalText: a.PromotionalText, WhatsNew: a.WhatsNew,
			SupportURL: a.SupportURL, MarketingURL: a.MarketingURL, Screenshots: []ScreenshotSet{}}
		var sets struct {
			Data []struct {
				Attributes struct {
					ScreenshotDisplayType string `json:"screenshotDisplayType"`
				} `json:"attributes"`
				Relationships struct {
					AppScreenshots struct {
						Data []struct {
							ID string `json:"id"`
						} `json:"data"`
					} `json:"appScreenshots"`
				} `json:"relationships"`
			} `json:"data"`
		}
		if err := c.getJSON("/v1/appStoreVersionLocalizations/"+url.PathEscape(l.ID)+"/appScreenshotSets", url.Values{"include": {"appScreenshots"}, "limit": {"50"}}, &sets); err != nil {
			return nil, err
		}
		for _, s := range sets.Data {
			loc.Screenshots = append(loc.Screenshots, ScreenshotSet{DisplayType: s.Attributes.ScreenshotDisplayType, Count: len(s.Relationships.AppScreenshots.Data)})
		}
		info.Localizations = append(info.Localizations, loc)
	}
	return info, nil
}

// DiscoverApps lists every app of the account (all pages, read-only).
func (c *Client) DiscoverApps() ([]AppInfo, error) {
	var out []AppInfo
	cursor := ""
	for page := 0; page < 50; page++ {
		q := url.Values{"limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var doc struct {
			Data []struct {
				ID         string `json:"id"`
				Attributes struct {
					Name     string `json:"name"`
					BundleID string `json:"bundleId"`
					SKU      string `json:"sku"`
				} `json:"attributes"`
			} `json:"data"`
			Links struct {
				Next string `json:"next"`
			} `json:"links"`
		}
		if err := c.getJSON("/v1/apps", q, &doc); err != nil {
			return nil, err
		}
		for _, d := range doc.Data {
			out = append(out, AppInfo{ID: d.ID, Name: d.Attributes.Name, BundleID: d.Attributes.BundleID, SKU: d.Attributes.SKU})
		}
		if doc.Links.Next == "" {
			break
		}
		u, err := url.Parse(doc.Links.Next)
		if err != nil || u.Query().Get("cursor") == "" {
			break
		}
		cursor = u.Query().Get("cursor")
	}
	return out, nil
}

// FindAppByBundleID returns the app with this bundle id, or nil when the account has none.
func (c *Client) FindAppByBundleID(bundleID string) (*AppInfo, error) {
	var doc struct {
		Data []struct {
			ID         string `json:"id"`
			Attributes struct {
				Name     string `json:"name"`
				BundleID string `json:"bundleId"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := c.getJSON("/v1/apps", url.Values{"filter[bundleId]": {bundleID}, "limit": {"5"}}, &doc); err != nil {
		return nil, err
	}
	for _, d := range doc.Data {
		if d.Attributes.BundleID == bundleID {
			return &AppInfo{ID: d.ID, Name: d.Attributes.Name, BundleID: d.Attributes.BundleID}, nil
		}
	}
	return nil, nil
}
