package cmd

import "github.com/dallaslabs/appctl/core/apperr"

// Additional long help for the original commands so every command meets the
// help standard (purpose, when, three or more worked examples incl. a failure).
func init() {
	regHelp("age-rating get", helpSpec{When: "Before a submission: which age-rating answers are still unset.",
		Examples: []helpEx{{Cmd: "appctl age-rating get weekend-playbook -o json"}, {Cmd: "appctl age-rating get nosuchapp", Note: "fails UNKNOWN_APP", Fail: true}},
		Errors:   map[string]string{apperr.CodeVersionNotEditable: "create the next version first; the age rating can only change while a version is in PREPARE_FOR_SUBMISSION"}, See: []string{"age-rating set", "guide age-rating"}})
	regHelp("age-rating set", helpSpec{When: "Apple refuses submission with an unset age-rating question; the OWNER decides the answer.",
		Examples: []helpEx{{Cmd: "appctl age-rating set weekend-playbook --field socialMedia --value false", Note: "dry run"}, {Cmd: "appctl age-rating set weekend-playbook --field socialMedia --value false --yes", Note: "apply"}, {Cmd: "appctl age-rating set weekend-playbook --field notAField --value false --yes", Note: "fails: unknown attribute", Fail: true}},
		See:      []string{"age-rating get", "guide age-rating", "guide human-steps"}})
	regHelp("builds wait", helpSpec{When: "After upload: block until App Store Connect finishes processing the build (VALID).",
		Examples: []helpEx{{Cmd: "appctl builds wait cabinet-doors --version 5.0.2 --build 24 --timeout 60m"}, {Cmd: "appctl builds wait cabinet-doors --version 5.0.2 --build 24 -o json"}, {Cmd: "appctl builds wait cabinet-doors --version 5.0.2 --build 99 --timeout 1m", Note: "fails ASC_TIMEOUT: the build never appeared; check the upload", Fail: true}},
		See:      []string{"upload", "submit", "guide release-ios"}})
	regHelp("cheatsheet", helpSpec{Long: "Prints a one-page quick reference of every appctl command with its most common flags. For depth use appctl help <command> or appctl help <topic>; for agents use appctl capabilities -o json.",
		When:     "You need a reminder of the command names.",
		Examples: []helpEx{{Cmd: "appctl cheatsheet"}, {Cmd: "appctl cheatsheet -o json"}, {Cmd: "appctl help cheatsheet"}}, See: []string{"help", "docs"}})
	fb := func(path, what string) {
		regHelp(path, helpSpec{Long: what + " Data comes from Firebase/GA4 for the app's own project and property (appctl firebase map shows what resolves: env, profile, registry). Read-only.",
			When:     "Checking app health after a release.",
			Examples: []helpEx{{Cmd: "appctl " + path + " --app cabinet-doors"}, {Cmd: "appctl " + path + " --app cabinet-doors -o json"}, {Cmd: "appctl " + path + " --app polity-now", Note: "fails FIREBASE_PROJECT_UNMAPPED: no Firebase project is mapped for the app (appctl firebase map)", Fail: true}}, See: []string{"firebase map", "diagnose", "release verify"}})
	}
	fb("firebase crashes", "Crash report: top issues, affected users and the crash-free rate.")
	fb("firebase metrics", "App health metrics: DAU (mean of daily active users), MAU (unique users over 28 days), avg session in seconds, crash-free rate as a fraction 0-1, ARPU.")
	fb("firebase revenue", "Revenue breakdown: in-app purchases, ads and subscriptions.")
	regHelp("journal export", helpSpec{When: "Ship the journal to another system.",
		Examples: []helpEx{{Cmd: "appctl journal export > journal.jsonl"}, {Cmd: "appctl journal export -o json"}, {Cmd: "appctl journal --limit 5"}}, See: []string{"journal", "guide journal"}})
	regHelp("promote", helpSpec{When: "Copy the latest release of one Play track to another (internal to production).",
		Examples: []helpEx{{Cmd: "appctl promote --app cabinet-doors --from internal --to production --yes"}, {Cmd: "appctl promote --app cabinet-doors --from internal --to production --status draft", Note: "dry run, validated and discarded"}, {Cmd: "appctl promote --app cabinet-doors --from internal --to production --store apple", Note: "fails: only Google has tracks", Fail: true}},
		See:      []string{"rollout set", "release run", "guide release-android"}})
	regHelp("release status", helpSpec{When: "What is live and in review right now, per store.",
		Examples: []helpEx{{Cmd: "appctl release status cabinet-doors"}, {Cmd: "appctl release status -o json"}, {Cmd: "appctl release status nosuchapp", Note: "fails UNKNOWN_APP", Fail: true}}, See: []string{"release verify", "history"}})
	rp := func(path, what string) {
		regHelp(path, helpSpec{Long: what + " The CSV is read from the Play Console reporting bucket (pubsite); requires the service account to have report access. Optional month as YYYYMM (default: latest).",
			When:     "Looking at Play statistics for an app.",
			Examples: []helpEx{{Cmd: "appctl " + path + " cabinet-doors"}, {Cmd: "appctl " + path + " cabinet-doors 202611 -o json"}, {Cmd: "appctl " + path + " cabinet-doors 2026", Note: "fails USAGE_ERROR: month must be YYYYMM", Fail: true}}, See: []string{"history"}})
	}
	rp("reports play acquisition", "Download Play acquisition statistics.")
	rp("reports play crashes", "Download Play crash statistics.")
	rp("reports play installs", "Download Play install statistics.")
	regHelp("reviews list", helpSpec{Long: "Lists customer reviews of both stores (or --store) with id, rating, title, body, date and whether the developer already responded. App Review (Resolution Center) messages are not available through any public API.\n\nGOOGLE PLAY 7-DAY WINDOW: Google's reviews.list returns only reviews from roughly the last 7 days. Every listing that includes Google Play carries the warning PLAY_REVIEWS_7_DAY_WINDOW (with a next action); older Play reviews can only be read or answered in the Play Console web UI (Quality > Ratings and reviews). appctl does no browser automation.\n\nRESULT SHAPE (result_shape): result is a bare JSON array of review objects, kept for compatibility with existing consumers; there is no count/unanswered wrapper. Use the array length and hasResponse.",
		When:     "Triage reviews after a release.",
		Examples: []helpEx{{Cmd: "appctl reviews list cabinet-doors --unanswered --rating 1"}, {Cmd: "appctl reviews list cabinet-doors --since 7d -o json"}, {Cmd: "appctl reviews list --package com.example.legacy -o json", Note: "a legacy app not in the registry (also --app-id / --bundle-id for the App Store)"}, {Cmd: "appctl reviews list nosuchapp", Note: "fails UNKNOWN_APP", Fail: true}, {Cmd: "appctl reviews list venus --package com.example.legacy", Note: "fails USAGE: alias and --package are exclusive", Fail: true}}, See: []string{"reviews reply", "guide reviews"}})
	regHelp("reviews reply-status", helpSpec{Long: "Shows the response state of one review: NONE, PENDING_PUBLISH or PUBLISHED. Read-only.",
		When:     "Check that a reply was published.",
		Examples: []helpEx{{Cmd: "appctl reviews reply-status cabinet-doors --review 00000000-0000"}, {Cmd: "appctl reviews reply-status cabinet-doors --review 00000000-0000 -o json"}, {Cmd: "appctl reviews reply-status --package com.example.legacy --review gp:AOq -o json", Note: "legacy Play app, store defaults to google"}, {Cmd: "appctl reviews reply-status cabinet-doors --review nope", Note: "fails REVIEW_NOT_FOUND", Fail: true}}, See: []string{"reviews list"}})
	ro := func(path, what, ex string) {
		regHelp(path, helpSpec{Long: what + " Operates on a Google Play track release (default track production). Dry run unless --yes.",
			When:     "Managing a staged rollout after a promotion.",
			Examples: []helpEx{{Cmd: "appctl " + ex}, {Cmd: "appctl " + ex + " --yes", Note: "apply"}, {Cmd: "appctl " + ex + " --store apple", Note: "fails: only Google Play has rollouts", Fail: true}}, See: []string{"promote", "release status", "guide release-android"}})
	}
	ro("rollout complete", "Roll the in-progress or halted release out to everyone.", "rollout complete --app cabinet-doors --track production")
	ro("rollout halt", "Halt the in-progress rollout.", "rollout halt --app cabinet-doors --track production")
	ro("rollout set", "Set the rollout percentage (100 completes the release).", "rollout set --app cabinet-doors --track production --percentage 10")
	regHelp("signing certs list", helpSpec{Examples: []helpEx{{Cmd: "appctl signing certs list -o json", Note: "machine readable"}}, When: "Before any iOS signing: are there active Distribution certs, and how close to the cap of 3?", See: []string{"sign ios", "guide signing-ios"}})
	regHelp("signing certs revoke", helpSpec{Examples: []helpEx{{Cmd: "appctl signing certs revoke <id-or-name> --yes", Note: "refuses while profiles use it"}}, See: []string{"signing certs list"}})
	regHelp("signing profiles delete", helpSpec{Examples: []helpEx{{Cmd: "appctl signing profiles delete <id-or-name> --yes", Note: "removes duplicate clutter that blocks sign ios"}}, See: []string{"signing profiles list", "sign ios"}})
	regHelp("signing profiles list", helpSpec{Examples: []helpEx{{Cmd: "appctl signing profiles list -o json"}}, When: "Check there is exactly one ACTIVE App Store profile per bundle id.", See: []string{"signing profiles delete", "sign ios"}})
	regHelp("submit", helpSpec{Examples: []helpEx{{Cmd: "appctl submit cabinet-doors --version 5.0.2 --build 24 --whats-new-file notes.txt --phased-release --yes", Note: "with phased release"}}, See: []string{"release run", "guide release-ios", "age-rating get"}})
	regHelp("versions delete", helpSpec{Examples: []helpEx{{Cmd: "appctl versions delete cabinet-doors 5.0.9 --yes", Note: "only a never-released first version can be deleted; others fail", Fail: true}}, See: []string{"guide limitations"}})
}
