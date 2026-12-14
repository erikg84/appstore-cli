package cmd

import (
	"fmt"
	"sort"

	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/play"

	"github.com/dallaslabs/appctl/core/store"
	"github.com/spf13/cobra"
)

func newAppsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apps",
		Short: "List all configured apps",
		Long: `List every app registered in appctl's config, showing the app alias,
display name, App Store Connect app ID, and Google Play package name.

The alias is used as the <app> argument in all other commands.`,
		Example: `  appctl apps
  appctl apps --output json
  appctl apps --no-header`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var apps []store.AppSummary
			if serverAddr != "" {
				if err := fetchServerJSON("/api/v1/apps", nil, &apps); err != nil {
					return die(err)
				}
			} else {
				apps = appSummaries()
			}
			return render(apps, func() {
				if !noHeader {
					fmt.Printf("%-16s %-28s %-12s %-48s\n", "ALIAS", "NAME", "ASC ID", "PLAY PACKAGE")
				}
				for _, app := range apps {
					note := ""
					if app.Retired {
						note = "  (retired: " + app.RetiredNote + ")"
					}
					fmt.Printf("%-16s %-28s %-12s %-48s%s\n", app.Alias, trim(app.Name, 28), app.ASCID, trim(app.PlayPackage, 48), note)
				}
			})
		},
	}
	cmd.AddCommand(newAppsDiscoverCmd())
	return cmd
}

type discoveredApp struct {
	Store      string `json:"store"` // apple | google
	ID         string `json:"id"`    // ASC app id | Play package
	Bundle     string `json:"bundle_or_package"`
	Name       string `json:"name"`
	Alias      string `json:"alias,omitempty"`
	Registered bool   `json:"registered"`
}

type discoverResult struct {
	Apps         []discoveredApp `json:"apps"`
	Registered   int             `json:"registered"`
	Unregistered int             `json:"unregistered"`
	Stores       []storeStatus   `json:"stores"`
	Notes        []string        `json:"notes"`
}

func newAppsDiscoverCmd() *cobra.Command {
	var storeFlag string
	cmd := &cobra.Command{
		Use:   "discover",
		Short: "List every app on both store accounts and whether it is in the registry",
		Long: `Reads every app of the App Store Connect account (/v1/apps, all pages) and every app the Play service account can see (Play
Developer Reporting apps.search), and marks which ones the appctl registry knows (alias) and which not. Read-only.

LIMITATION (Play): no Google API enumerates all apps of a developer account. apps.search returns the apps the service account has
access to that have reporting data; apps that were never published, or that the account cannot see, may be missing. Add such an app by
hand (core/config/config.go) after granting the service account access in Play Console. Check an unregistered app with
appctl published --package <pkg> / --bundle-id <id>.`,
		Example: `  appctl apps discover
  appctl apps discover --store ios -o json
  appctl apps discover --store android`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("apps discover"); err != nil {
				return die(err)
			}
			st, err := parseStore(storeFlag)
			if err != nil {
				return die(err)
			}
			if st == "" {
				st = "all"
			}
			setMode(envelope.ModeRead)
			res := discoverResult{Apps: []discoveredApp{}, Stores: []storeStatus{}, Notes: []string{"Play: no API lists every app of a developer account; apps.search returns what the service account can see (apps never published or without access can be missing)."}}
			byASC, byPkg := map[string]string{}, map[string]string{}
			for alias, a := range config.Apps {
				if a.ASCAppID != "" {
					byASC[a.ASCAppID] = alias
				}
				if a.PlayPackage != "" {
					byPkg[a.PlayPackage] = alias
				}
			}
			if st == "apple" || st == "all" {
				apps, err := newASCClient().DiscoverApps()
				if err != nil {
					res.Stores = append(res.Stores, storeFailure("apple", err))
					rowFailed(err, "apple", "all apps")
				} else {
					for _, a := range apps {
						alias := byASC[a.ID]
						res.Apps = append(res.Apps, discoveredApp{Store: "apple", ID: a.ID, Bundle: a.BundleID, Name: a.Name, Alias: alias, Registered: alias != ""})
					}
					res.Stores = append(res.Stores, storeStatus{Store: "apple", Status: "ok"})
					rowOK()
				}
			}
			if st == "google" || st == "all" {
				c, err := newPlayClient()
				var apps []play.DiscoveredApp
				if err == nil {
					apps, err = c.DiscoverApps()
				}
				if err != nil {
					res.Stores = append(res.Stores, storeFailure("google", err))
					rowFailed(err, "google", "all apps")
				} else {
					for _, a := range apps {
						alias := byPkg[a.Package]
						res.Apps = append(res.Apps, discoveredApp{Store: "google", ID: a.Package, Bundle: a.Package, Name: a.DisplayName, Alias: alias, Registered: alias != ""})
					}
					res.Stores = append(res.Stores, storeStatus{Store: "google", Status: "ok"})
					rowOK()
				}
			}
			sort.SliceStable(res.Apps, func(i, j int) bool {
				if res.Apps[i].Registered != res.Apps[j].Registered {
					return !res.Apps[i].Registered
				}
				if res.Apps[i].Store != res.Apps[j].Store {
					return res.Apps[i].Store < res.Apps[j].Store
				}
				return res.Apps[i].Name < res.Apps[j].Name
			})
			for _, a := range res.Apps {
				if a.Registered {
					res.Registered++
				} else {
					res.Unregistered++
				}
			}
			return render(res, func() {
				fmt.Printf("%-8s %-14s %-44s %-28s %s\n", "STORE", "ID", "BUNDLE/PACKAGE", "NAME", "ALIAS")
				for _, a := range res.Apps {
					alias := a.Alias
					if alias == "" {
						alias = "(not in the registry)"
					}
					fmt.Printf("%-8s %-14s %-44s %-28s %s\n", a.Store, a.ID, trim(a.Bundle, 44), trim(a.Name, 28), alias)
				}
			})
		},
	}
	cmd.Flags().StringVar(&storeFlag, "store", "", "Store: "+storeUsage("both"))
	return cmd
}
