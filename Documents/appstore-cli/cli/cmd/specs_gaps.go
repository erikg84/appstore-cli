package cmd

import "github.com/dallaslabs/appctl/core/apperr"

// Help and capability registrations of the data-gap commands (firebase map, vitals, listing, admob, ...).
func init() {
	regHelp("firebase map", helpSpec{When: "Before firebase metrics|crashes|revenue, or to see which apps still have no Firebase project or GA4 property.",
		Examples: []helpEx{{Cmd: "appctl firebase map"}, {Cmd: "appctl firebase map --app venus -o json"}, {Cmd: "appctl firebase map --discover", Note: "also lists the GA4 properties the service account can see"},
			{Cmd: "appctl firebase map --app nosuchapp", Note: "fails UNKNOWN_APP", Fail: true}},
		Errors: map[string]string{apperr.CodeFirebaseProjectUnmapped: "map the app with appctl project set <app> --firebase-project <id> --ga4-property <id> --yes"},
		See:    []string{"firebase metrics", "project set", "apps"}})
	regHelp("vitals", helpSpec{When: "Is the app healthy on the stores: crash and ANR rates on Play, launch/hang/disk metrics on iOS.",
		Prereqs: []string{"Play: the service account has Play Console permission \"View app quality information (read-only)\"", "Apple: the ASC key can read the app (perfPowerMetrics needs enough users)"},
		Examples: []helpEx{{Cmd: "appctl vitals cabinet-doors --metric crash --days 28"}, {Cmd: "appctl vitals cabinet-doors --store ios"}, {Cmd: "appctl vitals weekend-playbook --metric anr -o json"},
			{Cmd: "appctl vitals cabinet-doors --store ios --metric crash", Note: "fails USAGE_ERROR: crash is a Google metric", Fail: true}},
		Errors: map[string]string{apperr.CodeVitalsUnavailable: "too few users or no data in the window: try more --days, or wait", apperr.CodeHumanActionRequired: "grant 'View app quality information (read-only)' in Play Console (help human-steps)"},
		See:    []string{"firebase metrics", "history", "help vitals"}})
	regHelp("listing show", helpSpec{When: "What do the stores show for the app: text, categories, screenshots, privacy URLs.",
		Examples: []helpEx{{Cmd: "appctl listing show cabinet-doors"}, {Cmd: "appctl listing show cabinet-doors --store ios --locale en-US -o json"}, {Cmd: "appctl listing show cabinet-doors --store android --locale xx-XX", Note: "warns LOCALE_NOT_FOUND: the store has no such locale", Fail: true}},
		See:      []string{"age-rating get", "onboard", "help new-app-onboarding"}})
	regHelp("listing", helpSpec{Long: "Read-only views of what the stores show for an app: titles, descriptions, screenshots, categories and privacy URLs. appctl never changes a listing.",
		Examples: []helpEx{{Cmd: "appctl listing show cabinet-doors"}, {Cmd: "appctl listing show cabinet-doors --store ios"}, {Cmd: "appctl listing show nosuchapp", Fail: true, Note: "fails UNKNOWN_APP"}}})
	regHelp("apps discover", helpSpec{When: "Which apps exist on the accounts that appctl does not know yet (Pillbox, AbracaFlash, ...).",
		Examples: []helpEx{{Cmd: "appctl apps discover"}, {Cmd: "appctl apps discover --store ios -o json"}, {Cmd: "appctl apps discover --store android", Note: "Play lists only what the service account can see"},
			{Cmd: "appctl apps discover --store windows", Note: "fails USAGE_ERROR with the accepted store values", Fail: true}},
		See: []string{"apps", "published", "onboard"}})
	regHelp("policy status", helpSpec{When: "Is a store asking the owner to fix something: Play policy issues, App Review rejections.",
		Examples: []helpEx{{Cmd: "appctl policy status cabinet-doors"}, {Cmd: "appctl policy status cabinet-doors --store ios -o json"}, {Cmd: "appctl policy status nosuchapp", Note: "fails UNKNOWN_APP", Fail: true}},
		See:      []string{"help human-steps", "history", "reviews list"}})
	regHelp("policy", helpSpec{Long: "Read-only policy views. appctl never answers App Review or Play policy messages.",
		Examples: []helpEx{{Cmd: "appctl policy status cabinet-doors"}, {Cmd: "appctl policy status cabinet-doors --store ios"}, {Cmd: "appctl policy status nosuchapp", Fail: true, Note: "fails UNKNOWN_APP"}}})
}
