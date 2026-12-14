package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/play"
)

// listingLimitations are what no store API exposes; they are in every result so a consumer never guesses.
var listingLimitations = []string{
	"Google Play data safety, the privacy policy URL and the store category cannot be read through the Publishing API: use Play Console > App content / Store settings.",
	"Apple age rating is available through appctl age-rating get; App Privacy (nutrition labels) is not exposed by the App Store Connect API.",
}

type listingResult struct {
	App         string            `json:"app"`
	Locale      string            `json:"locale,omitempty"`
	Google      *play.ListingInfo `json:"google,omitempty"`
	Apple       *asc.ListingInfo  `json:"apple,omitempty"`
	Stores      []storeStatus     `json:"stores"`
	Limitations []string          `json:"limitations"`
}

func newListingCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "listing", Short: "Read store listings (read-only)",
		Long: "Read-only views of what the stores show for an app: titles, descriptions, screenshots, categories and privacy URLs. appctl never changes a listing."}
	cmd.AddCommand(newListingShowCmd())
	return cmd
}

func newListingShowCmd() *cobra.Command {
	var storeFlag, locale string
	cmd := &cobra.Command{
		Use:   "show <app>",
		Short: "Show the store listing: titles, descriptions, screenshots, categories, privacy URLs",
		Long: `Reads the listing of one app from each store, read-only.

GOOGLE (Publishing API, inside a short-lived edit that is deleted again): per language title, short and full description, video,
image counts and URLs by type (icon, featureGraphic, phoneScreenshots, ...), default language and contact details.
APPLE (App Store Connect): appInfo (state, primary and secondary category, and per locale name, subtitle, privacy policy and choices
URLs) and the localizations of the editable version, or the live one when nothing is editable (description, keywords, promotional
text, what's new, support and marketing URLs, screenshot sets with their counts).
--locale limits both stores to one locale (Google: en-US, Apple: en-US). Not exposed by any API (result.limitations says so): Play data
safety, privacy policy URL and store category, Apple App Privacy labels. Without --store both stores are read; one failing store is partial (exit 7).`,
		Example: `  appctl listing show cabinet-doors
  appctl listing show cabinet-doors --store ios --locale en-US -o json
  appctl listing show cabinet-doors --store android --locale xx-XX`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("listing show"); err != nil {
				return die(err)
			}
			app, err := appByAlias(args[0])
			if err != nil {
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
			res := listingResult{App: args[0], Locale: locale, Stores: []storeStatus{}, Limitations: listingLimitations}
			if st == "google" || st == "all" {
				if app.PlayPackage == "" {
					if st == "google" {
						return die(apperr.Newf(apperr.CodeNoPlayPackage, "app %q has no Google Play package", args[0]))
					}
				} else {
					g, err := loadPlayListing(app.PlayPackage, locale)
					if err != nil {
						res.Stores = append(res.Stores, storeFailure("google", err))
						rowFailed(err, "google", args[0])
					} else {
						res.Google = g
						res.Stores = append(res.Stores, storeStatus{Store: "google", Status: "ok"})
						rowOK()
					}
				}
			}
			if st == "apple" || st == "all" {
				if app.ASCAppID == "" {
					if st == "apple" {
						return die(apperr.Newf(apperr.CodeNoASCID, "app %q has no App Store Connect id", args[0]))
					}
				} else {
					a, err := newASCClient().ReadListing(app.ASCAppID, locale)
					if err != nil {
						res.Stores = append(res.Stores, storeFailure("apple", err))
						rowFailed(err, "apple", args[0])
					} else {
						res.Apple = a
						res.Stores = append(res.Stores, storeStatus{Store: "apple", Status: "ok"})
						rowOK()
					}
				}
			}
			if len(res.Stores) == 0 {
				return die(apperr.Usage("app %q has no store id for the requested store", args[0]))
			}
			if locale != "" && (res.Google != nil && len(res.Google.Listings) == 0 || res.Apple != nil && len(res.Apple.Localizations) == 0 && len(res.Apple.InfoLocalizations) == 0) {
				warn("LOCALE_NOT_FOUND", fmt.Sprintf("a store has no listing for locale %q; run without --locale to see the locales it has", locale))
			}
			return render(res, func() { printListing(res) })
		},
	}
	cmd.Flags().StringVar(&storeFlag, "store", "", "Store: "+storeUsage("both"))
	cmd.Flags().StringVar(&locale, "locale", "", "Only this locale, e.g. en-US")
	return cmd
}

func loadPlayListing(pkg, locale string) (*play.ListingInfo, error) {
	c, err := newPlayClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return c.ReadListing(ctx, pkg, locale)
}

func printListing(r listingResult) {
	if g := r.Google; g != nil {
		fmt.Printf("GOOGLE %s (default %s)\n", g.Package, g.DefaultLanguage)
		for _, l := range g.Listings {
			fmt.Printf("  %-8s %s\n", l.Language, l.Title)
		}
		for _, im := range g.Images {
			fmt.Printf("  %-8s %-22s %d\n", im.Language, im.Type, im.Count)
		}
	}
	if a := r.Apple; a != nil {
		fmt.Printf("APPLE version %s (%s) categories %s / %s\n", a.Version, a.VersionState, a.PrimaryCategory, a.SecondaryCategory)
		for _, l := range a.InfoLocalizations {
			fmt.Printf("  %-8s %s | %s | privacy %s\n", l.Locale, l.Name, l.Subtitle, l.PrivacyPolicyURL)
		}
		for _, l := range a.Localizations {
			n := 0
			for _, s := range l.Screenshots {
				n += s.Count
			}
			fmt.Printf("  %-8s %d screenshot sets, %d screenshots\n", l.Locale, len(l.Screenshots), n)
		}
	}
	for _, s := range r.Stores {
		if s.Status != "ok" {
			fmt.Printf("%s: %s %s\n", s.Store, s.ErrorCode, s.Message)
		}
	}
}
