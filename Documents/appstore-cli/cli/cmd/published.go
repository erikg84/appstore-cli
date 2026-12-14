package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/publicdates"
	"github.com/spf13/cobra"
)

// appleRelease / playUpdatedOn are the public-web date lookups; tests replace them.
var (
	appleRelease  = publicdates.AppleRelease
	playUpdatedOn = publicdates.PlayUpdatedOn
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
	liveVersion, released, err := appleRelease(app.ASCAppID, "us")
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
	client, err := newPlayClient()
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
	updated, err := playUpdatedOn(app.PlayPackage)
	if err != nil {
		info.Note = "date unavailable: " + oneLine(err.Error(), 80)
		return info
	}
	info.Date, info.DateSource = updated, "play-store-page"
	return info
}

func newPublishedCmd() *cobra.Command {
	var pkg, bundleID string
	cmd := &cobra.Command{
		Use:   "published [app]",
		Short: "Show the live version and release date per store (all apps by default)",
		Long: `Show the currently published version and its date on each store.

  App Store   version from App Store Connect (READY_FOR_SALE); date from Apple's
              public lookup (currentVersionReleaseDate, US storefront).
  Google Play production-track version from the Play API; date is the public
              Play page's "Updated on" (best effort, parsed from a web page).

Dates the store APIs do not expose are marked with their source. Failures are
reported per row and never abort the rest.

Apps that are not in the registry can be checked by store id: --package <google package> and/or --bundle-id <ios bundle id>
(no alias needed; the bundle id is resolved to its App Store Connect record). appctl apps discover lists every app the accounts hold.`,
		Example: `  appctl published
  appctl published iss-spotter
  appctl published --package com.example.pillbox --bundle-id com.example.pillbox -o json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("published"); err != nil {
				return die(err)
			}
			if pkg != "" || bundleID != "" {
				if len(args) > 0 {
					return die(apperr.Usage("pass either an <app> alias or --package/--bundle-id, not both"))
				}
				return publishedByID(pkg, bundleID)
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
			return render(rows, func() { printPublished(rows) })
		},
	}
	cmd.Flags().StringVar(&pkg, "package", "", "Google Play package, for an app that is not in the registry")
	cmd.Flags().StringVar(&bundleID, "bundle-id", "", "iOS bundle id, for an app that is not in the registry")
	return cmd
}

func printPublished(rows []PublishedInfo) {
	if !noHeader {
		fmt.Printf("%-17s %-11s %-18s %-15s %-11s %-20s %s\n", "APP", "STORE", "VERSION", "STATE", "DATE", "DATE SOURCE", "NOTE")
	}
	for _, r := range rows {
		fmt.Printf("%-17s %-11s %-18s %-15s %-11s %-20s %s\n", r.App, r.Store, trim(r.Version, 18), trim(r.State, 15), trim(r.Date, 11), r.DateSource, r.Note)
	}
}

// publishedByID is `published --package/--bundle-id`: no registry alias is needed.
func publishedByID(pkg, bundleID string) error {
	var rows []PublishedInfo
	label := func(registry func(config.App) bool, fallback string) string {
		for alias, a := range config.Apps {
			if registry(a) {
				return alias
			}
		}
		return fallback
	}
	if bundleID != "" {
		name := label(func(config.App) bool { return false }, bundleID)
		app, err := newASCClient().FindAppByBundleID(bundleID)
		switch {
		case err != nil:
			rowFailed(err, "apple", name)
			rows = append(rows, PublishedInfo{App: name, Store: "app-store", Note: "App Store Connect: " + oneLine(err.Error(), 80)})
		case app == nil:
			rowOK()
			rows = append(rows, PublishedInfo{App: name, Store: "app-store", Note: "no app with this bundle id on the App Store Connect account"})
		default:
			name = label(func(a config.App) bool { return a.ASCAppID == app.ID }, bundleID)
			rows = append(rows, publishedApple(name, config.App{ASCAppID: app.ID}))
		}
	}
	if pkg != "" {
		name := label(func(a config.App) bool { return a.PlayPackage == pkg }, pkg)
		rows = append(rows, publishedPlay(name, config.App{PlayPackage: pkg}))
	}
	return render(rows, func() { printPublished(rows) })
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
