// Package publicdates reads release dates the store APIs we authenticate against
// do not expose: Apple's public lookup endpoint and the public Google Play page.
package publicdates

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var httpClient = &http.Client{Timeout: 25 * time.Second}

func fetch(rawURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (appctl)")
	req.Header.Set("Accept-Language", "en-US,en")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s: HTTP %d", rawURL, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// AppleRelease returns the version Apple currently serves for the app and the
// date that version was released (UTC, RFC3339), using the public lookup API.
func AppleRelease(ascAppID, country string) (version, releaseDate string, err error) {
	if country == "" {
		country = "us"
	}
	body, err := fetch(fmt.Sprintf("https://itunes.apple.com/lookup?id=%s&country=%s", url.QueryEscape(ascAppID), url.QueryEscape(country)))
	if err != nil {
		return "", "", err
	}
	var payload struct {
		Results []struct {
			Version                   string `json:"version"`
			CurrentVersionReleaseDate string `json:"currentVersionReleaseDate"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", "", err
	}
	if len(payload.Results) == 0 {
		return "", "", fmt.Errorf("app %s not listed in the %s storefront", ascAppID, country)
	}
	return payload.Results[0].Version, payload.Results[0].CurrentVersionReleaseDate, nil
}

var playUpdatedPatterns = []*regexp.Regexp{
	regexp.MustCompile(`Updated on</div><div[^>]*>([^<]+)<`),
	regexp.MustCompile(`Updated on[^A-Za-z0-9]{0,200}?([A-Z][a-z]{2} \d{1,2}, \d{4})`),
}

// PlayUpdatedOn returns the "Updated on" date (YYYY-MM-DD) from the public
// Google Play page for a package. Best effort: it parses a web page, so it can
// break if Google changes the page.
func PlayUpdatedOn(pkg string) (string, error) {
	body, err := fetch(fmt.Sprintf("https://play.google.com/store/apps/details?id=%s&hl=en_US&gl=US", url.QueryEscape(pkg)))
	if err != nil {
		return "", err
	}
	page := string(body)
	for _, pattern := range playUpdatedPatterns {
		if m := pattern.FindStringSubmatch(page); m != nil {
			raw := strings.TrimSpace(m[1])
			parsed, err := time.Parse("Jan 2, 2006", raw)
			if err != nil {
				return raw, nil
			}
			return parsed.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("'Updated on' not found on the Play page for %s", pkg)
}
