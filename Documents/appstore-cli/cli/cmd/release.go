package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/config"
	"github.com/spf13/cobra"
)

// ReleaseRow is one release state of one app on one store.
type ReleaseRow struct {
	App     string `json:"app"`
	Store   string `json:"store"`
	Kind    string `json:"kind"` // live | pending | track
	Track   string `json:"track,omitempty"`
	Version string `json:"version,omitempty"`
	Build   string `json:"build,omitempty"`
	State   string `json:"state,omitempty"`
	Rollout string `json:"rollout,omitempty"`
	Note    string `json:"note,omitempty"`
}

// appleDoneStates are versions that are no longer in flight.
var appleDoneStates = map[string]bool{
	"REPLACED_WITH_NEW_VERSION": true, "REMOVED_FROM_SALE": true, "DEVELOPER_REMOVED_FROM_SALE": true,
}

func releaseApple(alias string, app config.App) []ReleaseRow {
	client := newASCClient()
	refs, err := client.FindVersions(app.ASCAppID)
	if err != nil {
		rowFailed(err, "apple", alias)
		return []ReleaseRow{{App: alias, Store: "app-store", Kind: "live", Note: "App Store Connect: " + oneLine(err.Error(), 90)}}
	}
	rowOK()
	var rows []ReleaseRow
	liveSeen := false
	for _, ref := range refs {
		if appleDoneStates[ref.State] {
			continue
		}
		row := ReleaseRow{App: alias, Store: "app-store", Version: ref.VersionString, State: ref.State, Track: ref.Platform}
		if ref.State == "READY_FOR_SALE" {
			if liveSeen {
				continue // older releases keep READY_FOR_SALE; only the newest is live
			}
			row.Kind = "live"
			liveSeen = true
		} else {
			row.Kind = "pending"
			if build, err := client.VersionBuild(ref.ID); err != nil {
				row.Note = "build lookup: " + oneLine(err.Error(), 70)
			} else if build != nil {
				row.Build = build.Number
			} else {
				row.Note = "no build attached"
			}
		}
		rows = append(rows, row)
	}
	if !liveSeen {
		rows = append(rows, ReleaseRow{App: alias, Store: "app-store", Kind: "live", Note: "no READY_FOR_SALE version"})
	}
	return rows
}

func releasePlay(alias string, app config.App) []ReleaseRow {
	client, err := newPlayClient()
	if err != nil {
		rowFailed(err, "google", alias)
		return []ReleaseRow{{App: alias, Store: "google-play", Kind: "live", Note: "Play client: " + oneLine(err.Error(), 90)}}
	}
	tracks, err := client.ListTracks(app.PlayPackage)
	if err != nil {
		rowFailed(err, "google", alias)
		return []ReleaseRow{{App: alias, Store: "google-play", Kind: "live", Note: "Play API: " + oneLine(err.Error(), 90)}}
	}
	rowOK()
	var rows []ReleaseRow
	liveSeen := false
	for _, t := range tracks {
		if len(t.VersionCodes) == 0 && t.Status == "" {
			continue
		}
		version := strings.TrimSpace(t.VersionName)
		if version == "" {
			version = "-"
		}
		row := ReleaseRow{App: alias, Store: "google-play", Track: t.Name, Version: version, Build: fmt.Sprint(t.VersionCodes), State: t.Status, Kind: "track"}
		if t.UserFraction != nil {
			row.Rollout = fmt.Sprintf("%.1f%%", *t.UserFraction*100)
		}
		if t.Name == "production" {
			switch t.Status {
			case "completed", "inProgress", "halted":
				row.Kind = "live"
				liveSeen = true
			default:
				row.Kind = "pending"
			}
		}
		rows = append(rows, row)
	}
	if !liveSeen {
		rows = append(rows, ReleaseRow{App: alias, Store: "google-play", Kind: "live", Track: "production", Note: "no live production release"})
	}
	return rows
}

func newReleaseCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "release", Short: "Track a release across the stores"}
	cmd.AddCommand(&cobra.Command{
		Use:   "status [app]",
		Short: "Live and in-flight versions per store (all apps by default)",
		Long: `For each store show the LIVE version and anything pending behind it.

  App Store   READY_FOR_SALE is live; every other non-retired version is pending
              with its state (PREPARE_FOR_SUBMISSION, WAITING_FOR_REVIEW, IN_REVIEW,
              PENDING_DEVELOPER_RELEASE, REJECTED...) and the attached build number.
  Google Play production-track releases (completed/inProgress/halted = live, with
              the rollout fraction; draft = pending) plus the other tracks. The Play
              API does not expose a review state for committed changes.

BUILD shows the build number (App Store) or the version codes (Play). Read-only.`,
		Example: `  appctl release status venus
  appctl release status venus -o json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("release status"); err != nil {
				return die(err)
			}
			var aliases []string
			if len(args) == 1 {
				alias, _, err := resolveAppRef(args[0])
				if err != nil {
					return die(err)
				}
				aliases = []string{alias}
			} else {
				for alias := range config.Apps {
					aliases = append(aliases, alias)
				}
				sort.Strings(aliases)
			}
			var rows []ReleaseRow
			for _, alias := range aliases {
				app, ok := config.Apps[alias]
				if !ok {
					_, app, _ = resolveAppRef(alias)
				}
				if app.ASCAppID != "" {
					rows = append(rows, releaseApple(alias, app)...)
				}
				if app.PlayPackage != "" {
					rows = append(rows, releasePlay(alias, app)...)
				}
			}
			return render(rows, func() {
				if !noHeader {
					fmt.Printf("%-17s %-12s %-8s %-11s %-14s %-12s %-27s %-8s %s\n", "APP", "STORE", "KIND", "TRACK", "VERSION", "BUILD", "STATE", "ROLLOUT", "NOTE")
				}
				for _, r := range rows {
					fmt.Printf("%-17s %-12s %-8s %-11s %-14s %-12s %-27s %-8s %s\n", r.App, r.Store, r.Kind, r.Track, trim(r.Version, 14), trim(r.Build, 12), trim(r.State, 27), r.Rollout, r.Note)
				}
			})
		},
	})
	cmd.AddCommand(newReleaseRun(), newReleaseResume(), newReleaseRuns(), newReleaseAbort(), newReleaseVerify())
	return cmd
}
