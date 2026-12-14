package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

type cheatsheetResult struct {
	Text string `json:"text"`
}

func newCheatsheetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cheatsheet",
		Short: "Quick reference for all appctl commands",
		Long:  "Prints a short human-oriented reference. Agents should prefer `appctl capabilities` (machine-readable).",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return render(cheatsheetResult{Text: appctlCheatsheet}, func() { fmt.Print(appctlCheatsheet) })
		},
	}
}

const appctlCheatsheet = `# appctl cheatsheet

## Apps
appctl apps                        List all configured apps
appctl apps --output json          Machine-readable app list

## Store data
appctl versions <app>              App Store versions
appctl builds   <app>              TestFlight builds
appctl tracks   <app>              Play release tracks
appctl reviews  <app>              Recent reviews (iOS + Android)
appctl installs <app>              Install and download stats
appctl published [app]             Live version + date per store
appctl release status [app]        Live + pending version per store

## Release (mutating commands are dry runs unless --yes; add --strict to make that exit 5)
appctl upload --store google --app venus --file app.aab --track internal [--yes]
appctl upload --store apple --file App.ipa [--validate-only] [--yes]
appctl builds wait venus --version 2.4.0 --build 17
appctl submit venus --version 2.4.0 --build 17 --whats-new-file notes.txt [--yes]
appctl promote --app venus --from internal --to alpha [--yes]
appctl rollout set|halt|complete --app venus --track production [--percentage 10] [--yes]
appctl versions delete venus 7.0.0 [--yes]

## IAP / Subscriptions / TestFlight
appctl iap list <app>            One-time products
appctl subscriptions list <app>  Subscription groups
appctl testflight groups|testers <app>

## Reports
appctl reports sales --date 2025-12 --frequency DAILY
appctl reports play earnings 202406

## Firebase (requires FIREBASE_PROJECT_ID + service account)
appctl firebase metrics|crashes|revenue --app iss-spotter

## For AI agents
appctl capabilities [--command "upload"] [--playbook wrong-signing-key]
                                 Every command, flags, guards, exit codes, result schema, playbooks
appctl errors [CODE]             Error catalog (cause, how to confirm, fix, next actions)
appctl errors --match "<text>"   Best catalog entry for pasted error text
appctl journal [--app A --since 7d --outcome failed]   Publishing history (append-only)
appctl journal export            Whole journal as JSON Lines
appctl diag [--app venus]        Real, read-only credential and API checks
appctl history venus [--since 30d --store google --include remote,local]
                                 One merged timeline: store state + local journal; summary of last release/in flight/last failure
appctl diagnose venus [--aab F.aab --ipa F.ipa --deep --from-error "<text>"]   (alias: doctor)
                                 Ordered read-only checks with ranked likely_causes (credentials, registry, store state, signing)
appctl signing certs list | profiles list [--app A]         Certificates/profiles with expiry, links and clutter hints
appctl signing profiles delete <id|name> [--state INVALID] [--yes]   Guarded delete (dry run unless --yes)
appctl signing certs revoke <id> [--yes]    Refuses while profiles use it or if it is the last Distribution cert
appctl reviews list venus [--unanswered --rating 1 --since 7d --territory USA]   Reviews with ids and response state
appctl reviews reply venus --review ID --text "..." [--store google] [--replace] [--yes]   Reply (dry run unless --yes)
appctl reviews reply-status venus --review ID   NONE | PENDING_PUBLISH | PUBLISHED
appctl reviews list --package com.example.legacy   Reviews of an app not in the registry (--app-id / --bundle-id for iOS)
(App Review Resolution Center messages are NOT in the public API: a human answers them)
appctl age-rating get <app> | set <app> --field socialMedia --value false [--yes]   Age rating of the editable appInfo

## Output
-o json          One envelope on stdout: {schema_version:"2", verdict, command, mode, result,
                 warnings[], error{code,category,message,hint,retryable,next_actions[],upstream}, meta}
-o table         Human-readable table (default); errors go once to stderr
--no-header      Suppress table header row
--server URL     Route read requests through appctl-server

## Exit codes
0 ok | 1 failure | 2 usage | 3 not found / unknown app | 4 auth, credentials, permission
5 precondition refused (state guard, --strict without --yes) | 6 upstream/transient (retry)
7 partial success (some parts failed; see warnings)
`
