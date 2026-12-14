package cmd

import "github.com/dallaslabs/appctl/core/apperr"

// Help and capability registrations of the data-gap commands (firebase map, vitals, listing, admob, ...).
func init() {
	regHelp("firebase map", helpSpec{When: "Before firebase metrics|crashes|revenue, or to see which apps still have no Firebase project or GA4 property.",
		Examples: []helpEx{{Cmd: "appctl firebase map"}, {Cmd: "appctl firebase map --app venus -o json"}, {Cmd: "appctl firebase map --discover", Note: "also lists the GA4 properties the service account can see"},
			{Cmd: "appctl firebase map --app nosuchapp", Note: "fails UNKNOWN_APP", Fail: true}},
		Errors: map[string]string{apperr.CodeFirebaseProjectUnmapped: "map the app with appctl project set <app> --firebase-project <id> --ga4-property <id> --yes"},
		See:    []string{"firebase metrics", "project set", "apps"}})
}
