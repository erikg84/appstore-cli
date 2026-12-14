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
	regHelp("reports apple analytics", helpSpec{When: "Apple analytics datasets (downloads, sessions, crashes) that the Sales reports do not cover.",
		Examples: []helpEx{{Cmd: "appctl reports apple analytics cabinet-doors"}, {Cmd: "appctl reports apple analytics cabinet-doors --report \"App Downloads Standard\" --granularity DAILY -o json"}, {Cmd: "appctl reports apple analytics cabinet-doors", Note: "ends HUMAN_ACTION_REQUIRED when the app has no ONGOING request yet or the key lacks the Admin role", Fail: true}},
		See:      []string{"reports apple analytics-setup", "installs", "help human-steps"}})
	regHelp("reports apple analytics-setup", helpSpec{When: "Once per app, after the owner approves: make Apple start producing analytics reports.",
		Examples: []helpEx{{Cmd: "appctl reports apple analytics-setup cabinet-doors"}, {Cmd: "appctl reports apple analytics-setup cabinet-doors --yes"}, {Cmd: "appctl reports apple analytics-setup --all --yes -o json"}, {Cmd: "appctl reports apple analytics-setup", Note: "fails USAGE_ERROR: give an app or --all", Fail: true}},
		See:      []string{"reports apple analytics", "help human-steps"}})
	regHelp("reports apple", helpSpec{Long: "Apple Analytics Reports API: read the reports Apple produces for an app, and the one-time setup that makes Apple start producing them.",
		Examples: []helpEx{{Cmd: "appctl reports apple analytics cabinet-doors"}, {Cmd: "appctl reports apple analytics-setup cabinet-doors"}, {Cmd: "appctl reports apple analytics nosuchapp", Fail: true, Note: "fails UNKNOWN_APP"}}})
	regHelp("admob login", helpSpec{When: "Once, to let appctl read AdMob (the API accepts no service account).",
		Examples: []helpEx{{Cmd: "appctl admob login"}, {Cmd: "appctl admob login --no-wait"}, {Cmd: "appctl admob login --code 'http://127.0.0.1:41233/?code=...'"}, {Cmd: "appctl admob login", Note: "without ADMOB_CLIENT_FILE ends HUMAN_ACTION_REQUIRED with the Cloud console steps", Fail: true}},
		See:      []string{"admob apps", "help human-steps"}})
	regHelp("admob apps", helpSpec{When: "Which AdMob apps exist and which registry alias each belongs to.",
		Examples: []helpEx{{Cmd: "appctl admob apps"}, {Cmd: "appctl admob apps -o json"}, {Cmd: "appctl admob apps", Note: "before login: HUMAN_ACTION_REQUIRED with the login step", Fail: true}},
		See:      []string{"admob login", "admob report"}})
	regHelp("admob report", helpSpec{When: "Ad revenue of an app over a period.",
		Examples: []helpEx{{Cmd: "appctl admob report --period 30d"}, {Cmd: "appctl admob report --app cabinet-doors --period 7d --daily -o json"}, {Cmd: "appctl admob report --app nosuchapp", Note: "fails UNKNOWN_APP", Fail: true}},
		See:      []string{"admob mediation", "admob apps", "firebase revenue"}})
	regHelp("admob mediation", helpSpec{When: "Which ad sources earn what (eCPM per source).",
		Examples: []helpEx{{Cmd: "appctl admob mediation --period 30d"}, {Cmd: "appctl admob mediation --app cabinet-doors -o json"}, {Cmd: "appctl admob mediation --period 0d", Note: "fails USAGE_ERROR: a period is a number of days", Fail: true}},
		See:      []string{"admob report", "admob apps"}})
	regHelp("admob", helpSpec{Long: "Read-only AdMob data via an OAuth user grant (the AdMob API accepts no service account). Run appctl admob login once.",
		Examples: []helpEx{{Cmd: "appctl admob login"}, {Cmd: "appctl admob report --period 30d"}, {Cmd: "appctl admob apps", Fail: true, Note: "before login: HUMAN_ACTION_REQUIRED"}}})
}
