package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/publicdates"
	"github.com/spf13/cobra"
)

// PublishedInfo is the live (published) release of one app on one store.
type PublishedInfo struct {
	App        string `json:"app"`
	Store      string `json:"store"`
	Version    string `json:"version,omitempty"`
	State      string `json:"state,omitempty"`
	Date       string `json:"date,omitempty"`
	DateSource string `json:"dateSource,omitempty"`
	Note       string `json:"note,omitempty"`
}

func publishedApple(alias string, app config.App) PublishedInfo {
	info := PublishedInfo{App: alias, Store: "app-store"}
	versions, err := newASCClient().ListVersions(app.ASCAppID)
	if err != nil {
		rowFailed(err, "apple", alias)
		info.Note = "App Store Connect: " + oneLine(err.Error(), 80)
		return info
	}
	rowOK()
	for _, v := range versions {
		if v.State == "READY_FOR_SALE" {
			info.Version, info.State = v.VersionString, v.State
			break
		}
	}
	if info.Version == "" {
		info.Note = "no READY_FOR_SALE version"
		return info
	}
	liveVersion, released, err := publicdates.AppleRelease(app.ASCAppID, "us")
	switch {
	case err != nil:
		info.Note = "release date unavailable: " + oneLine(err.Error(), 80)
	case liveVersion != info.Version:
		info.Note = fmt.Sprintf("public lookup serves %s, not %s; date withheld", liveVersion, info.Version)
	default:
		info.Date, info.DateSource = datePart(released), "apple-public-lookup"
	}
	return info
}

func publishedPlay(alias string, app config.App) PublishedInfo {
	info := PublishedInfo{App: alias, Store: "google-play"}
	client, err := playClient()
	if err != nil {
		rowFailed(err, "google", alias)
		info.Note = "Play client: " + oneLine(err.Error(), 80)
		return info
	}
	tracks, err := client.ListTracks(app.PlayPackage)
	if err != nil {
		rowFailed(err, "google", alias)
		info.Note = "Play API: " + oneLine(err.Error(), 80)
		return info
	}
	rowOK()
	for _, t := range tracks {
		if t.Name != "production" {
			continue
		}
		info.Version = strings.TrimSpace(t.VersionName)
		if info.Version == "" {
			info.Version = fmt.Sprintf("code %v", t.VersionCodes)
		}
		info.State = t.Status
	}
	if info.Version == "" {
		info.Note = "no production release"
		return info
	}
	updated, err := publicdates.PlayUpdatedOn(app.PlayPackage)
	if err != nil {
		info.Note = "date unavailable: " + oneLine(err.Error(), 80)
		return info
	}
	info.Date, info.DateSource = updated, "play-store-page"
	return info
}

func newPublishedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "published [app]",
		Short: "Show the live version and release date per store (all apps by default)",
		Long: `Show the currently published version and its date on each store.

  App Store   version from App Store Connect (READY_FOR_SALE); date from Apple's
              public lookup (currentVersionReleaseDate, US storefront).
  Google Play production-track version from the Play API; date is the public
              Play page's "Updated on" (best effort, parsed from a web page).

Dates the store APIs do not expose are marked with their source. Failures are
reported per row and never abort the rest.`,
		Example: `  appctl published
  appctl published iss-spotter
  appctl published -o json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("published"); err != nil {
				return die(err)
			}
			aliases := make([]string, 0, len(config.Apps))
			if len(args) == 1 {
				if _, err := appByAlias(args[0]); err != nil {
					return die(err)
				}
				aliases = append(aliases, args[0])
			} else {
				for alias := range config.Apps {
					aliases = append(aliases, alias)
				}
				sort.Strings(aliases)
			}
			var rows []PublishedInfo
			for _, alias := range aliases {
				app := config.Apps[alias]
				if app.ASCAppID != "" {
					rows = append(rows, publishedApple(alias, app))
				}
				if app.PlayPackage != "" {
					rows = append(rows, publishedPlay(alias, app))
				}
			}
			return render(rows, func() {
				if !noHeader {
					fmt.Printf("%-17s %-11s %-18s %-15s %-11s %-20s %s\n", "APP", "STORE", "VERSION", "STATE", "DATE", "DATE SOURCE", "NOTE")
				}
				for _, r := range rows {
					fmt.Printf("%-17s %-11s %-18s %-15s %-11s %-20s %s\n", r.App, r.Store, trim(r.Version, 18), trim(r.State, 15), trim(r.Date, 11), r.DateSource, r.Note)
				}
			})
		},
	}
}

// oneLine collapses whitespace so error text fits in one table row.
func oneLine(value string, n int) string {
	return trim(strings.Join(strings.Fields(value), " "), n)
}

// datePart returns the YYYY-MM-DD prefix of an RFC3339 timestamp (UTC date).
func datePart(timestamp string) string {
	if len(timestamp) >= 10 {
		return timestamp[:10]
	}
	return timestamp
}
