package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/spf13/cobra"
)

type onboardItem struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Verdict string `json:"verdict"` // pass | fail | warn | skip | human
	Detail  string `json:"detail,omitempty"`
	Fix     string `json:"fix,omitempty"`
}

type onboardResult struct {
	App     string        `json:"app"`
	Verdict string        `json:"verdict"`
	Items   []onboardItem `json:"items"`
	Human   []string      `json:"human_steps"`
}

// consoleChecklist is what no API can verify or do; printed so a human knows exactly what is left.
var consoleChecklist = []string{
	"App Store Connect: create the app record (My Apps > +) with the bundle id, then put the numeric app id in the registry (core/config/config.go) and rebuild/roll out appctl",
	"App Store Connect: first version needs screenshots for every required device size, description, keywords, support URL, privacy policy URL (appctl can edit text, not upload the first screenshot set)",
	"App Store Connect: App Privacy (data collection) questionnaire and the age-rating questionnaire (appctl age-rating set - the owner decides each answer)",
	"Google Play Console: create the app (Play cannot create apps over the API), complete the store listing, content rating, data safety and target audience forms",
	"Google Play Console: enrol in Play App Signing and upload the FIRST bundle by hand in the console; afterwards appctl handles every release",
	"Google Play Console: invite the appctl service account (PLAY_KEY_FILE) with release permissions on the app",
	"Apple Developer: ensure an active Distribution certificate exists on the signing host and an App Store provisioning profile for the bundle id (appctl never creates them; the account caps Distribution certs at 3)",
}

func newOnboardCmd() *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use: "onboard <app>", Short: "First-release checklist for an app: what is ready, what a human must still do in the consoles", Args: cobra.ExactArgs(1),
		Long: `Read-only. Verifies, in order: the app is in the registry, store credentials are configured, the App Store Connect record and the Google Play app
exist and are readable with those credentials, the iOS signing assets (an active Distribution certificate and an ACTIVE App Store profile for the
bundle id), and the project profile (appctl project check). Anything that fails carries the exact fix. The result always ends with human_steps: the
console-only tasks no API can do or verify (creating the app records, first screenshots, privacy and rating forms, the first Play upload).
Read guide: appctl help new-app-onboarding. --offline skips every network check.`,
		Example: `  appctl onboard weekend-playbook
  appctl onboard some-new-app -o json   # fails the registry item and lists the console steps
  appctl onboard cabinet-doors --offline`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("onboard"); err != nil {
				return die(err)
			}
			res := onboardResult{App: args[0], Verdict: "pass", Human: append([]string(nil), consoleChecklist...)}
			add := func(id, title, verdict, detail, fix string) {
				res.Items = append(res.Items, onboardItem{ID: id, Title: title, Verdict: verdict, Detail: detail, Fix: fix})
				switch verdict {
				case "fail":
					res.Verdict = "fail"
				case "warn":
					if res.Verdict == "pass" {
						res.Verdict = "warn"
					}
				}
			}
			alias, app, err := registryApp(args[0])
			if err != nil {
				add("registry", "App is in the registry", "fail", "no registry entry for "+args[0], "add it to core/config/config.go (Name, ASCAppID, PlayPackage), rebuild, then appctl self rollout --hosts all --yes")
				return finishOnboard(res)
			}
			res.App = alias
			add("registry", "App is in the registry", "pass", fmt.Sprintf("apple id %s, play package %s", orDash(app.ASCAppID), orDash(app.PlayPackage)), "")
			creds := config.Load()
			if creds.ASCKeyID == "" || !fileExists(creds.ASCKeyFile) {
				add("credentials.apple", "App Store Connect API key configured", "fail", "ASC_KEY_FILE/ASC_KEY_ID/ASC_ISSUER_ID incomplete", "export ASC_KEY_FILE ASC_KEY_ID ASC_ISSUER_ID (App Store Connect > Users and Access > Integrations)")
			} else {
				add("credentials.apple", "App Store Connect API key configured", "pass", "key present (values not shown)", "")
			}
			if !fileExists(creds.PlayKeyFile) {
				add("credentials.google", "Play service account key configured", "fail", "PLAY_KEY_FILE not found", "export PLAY_KEY_FILE=<service account json>")
			} else {
				add("credentials.google", "Play service account key configured", "pass", "key present (values not shown)", "")
			}
			p, perr := loadProfile(alias)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if offline {
				add("network", "Store checks", "skip", "--offline", "")
			} else {
				if app.ASCAppID == "" {
					add("apple.record", "App Store Connect app record", "fail", "no ASCAppID in the registry", "create the app in App Store Connect, then set ASCAppID")
				} else if vs, err := newASCClient().FindVersions(app.ASCAppID); err != nil {
					add("apple.record", "App Store Connect app record", "fail", oneLine(err.Error(), 140), "appctl diagnose "+alias+" --store apple")
				} else {
					add("apple.record", "App Store Connect app record", "pass", fmt.Sprintf("%d version(s) on record", len(vs)), "")
				}
				if app.PlayPackage == "" {
					add("google.record", "Google Play app", "fail", "no PlayPackage in the registry", "create the app in Play Console, then set PlayPackage")
				} else if c, err := newPlayClient(); err != nil {
					add("google.record", "Google Play app", "fail", oneLine(err.Error(), 140), "appctl diagnose "+alias+" --store google")
				} else if h, err := c.ReadHistory(ctx, app.PlayPackage); err != nil {
					add("google.record", "Google Play app", "fail", oneLine(err.Error(), 140), "appctl diagnose "+alias+" --store google")
				} else {
					add("google.record", "Google Play app", "pass", fmt.Sprintf("%d bundle(s) uploaded", len(h.Bundles)), "")
				}
				if perr == nil && p.IOS != nil && p.IOS.BundleID != "" && creds.ASCKeyID != "" && fileExists(creds.ASCKeyFile) {
					for _, c := range signPreflight(alias, p, "", "", false) {
						if strings.HasPrefix(c.Name, "signing.") {
							v := c.Verdict
							add(c.Name, "iOS signing assets: "+c.Name, v, c.Summary, c.Fix)
						}
					}
				} else {
					add("signing", "iOS signing assets", "skip", "needs the profile's bundle id and ASC credentials", "appctl project set "+alias+" --bundle-id <id> --yes")
				}
			}
			if perr != nil {
				add("project", "Project profile", "fail", oneLine(perr.Error(), 140), "appctl project init "+alias+" --yes")
			} else {
				pc := runProjectChecks(alias, app, false)
				fails := 0
				var first string
				for _, c := range pc.Checks {
					if c.Verdict == "fail" {
						fails++
						if first == "" {
							first = c.Name + ": " + c.Summary
						}
					}
				}
				if fails > 0 {
					add("project", "Project profile", "fail", fmt.Sprintf("%d failing check(s); first: %s", fails, first), "appctl project check "+alias)
				} else {
					add("project", "Project profile", pc.Verdict, "project check "+pc.Verdict, "")
				}
			}
			return finishOnboard(res)
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "Skip every network check")
	return cmd
}

func finishOnboard(res onboardResult) error {
	setMode("read")
	if err := render(res, func() {
		for _, i := range res.Items {
			fmt.Printf("%-6s %-22s %s %s\n", strings.ToUpper(i.Verdict), i.ID, i.Detail, orDefault(i.Fix, ""))
		}
		fmt.Println("\nHUMAN STEPS (console only):")
		for n, h := range res.Human {
			fmt.Printf(" %d. %s\n", n+1, h)
		}
	}); err != nil {
		return err
	}
	if res.Verdict == "fail" {
		var bad []string
		for _, i := range res.Items {
			if i.Verdict == "fail" {
				bad = append(bad, i.ID)
			}
		}
		e := apperr.Newf(apperr.CodeProjectCheckFailed, "onboarding checks failed for %s: %s", res.App, strings.Join(bad, ", "))
		return die(e)
	}
	return nil
}
