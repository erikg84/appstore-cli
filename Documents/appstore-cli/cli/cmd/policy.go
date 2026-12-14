package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
)

type policyStore struct {
	Store      string   `json:"store"`  // apple | google
	Status     string   `json:"status"` // clear | attention | human_action_required
	Signals    []string `json:"signals"`
	APIExposed bool     `json:"api_exposed"` // false: no API reports policy status, a human reads the console
	ConsoleURL string   `json:"console_url,omitempty"`
	HumanStep  string   `json:"human_step,omitempty"`
}

type policyResult struct {
	App    string        `json:"app"`
	Stores []policyStore `json:"stores"`
}

// appleRejectStates are App Store version states that mean App Review sent the app back.
var appleRejectStates = map[string]bool{"REJECTED": true, "METADATA_REJECTED": true, "INVALID_BINARY": true, "DEVELOPER_REJECTED": true}

func playConsoleURL() string {
	if id := strings.TrimSpace(os.Getenv("PLAY_DEVELOPER_ACCOUNT")); id != "" {
		return "https://play.google.com/console/developers/" + id
	}
	return "https://play.google.com/console"
}

func newPolicyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "policy", Short: "Store policy and App Review status (read-only)",
		Long: "Read-only policy views. appctl never answers App Review or Play policy messages."}
	cmd.AddCommand(newPolicyStatusCmd())
	return cmd
}

func newPolicyStatusCmd() *cobra.Command {
	var storeFlag string
	cmd := &cobra.Command{
		Use:   "status <app>",
		Short: "Policy and App Review status per store; says plainly where only a console shows it",
		Long: `Reports what can be known about policy and review problems of one app, read-only.

APPLE: the Resolution Center (App Review messages) is not in the App Store Connect API. appctl derives what the API does show:
versions in REJECTED, METADATA_REJECTED, INVALID_BINARY or DEVELOPER_REJECTED, and review submissions in UNRESOLVED_ISSUES. Any of them is
status "attention" (the message itself is only in the console). No such signal is "clear": nothing known to the API.
GOOGLE: no Google API exposes Policy status or the Policy issues inbox. The store always reports human_action_required with the console
path (Play Console > Policy and programs > Policy status) and a link built from PLAY_DEVELOPER_ACCOUNT when it is set.

When any store needs a human the command ends HUMAN_ACTION_REQUIRED (exit 5) with the full result attached, so a dashboard can show the
signals and the console step together. --store ios alone with no rejection signal passes (exit 0).`,
		Example: `  appctl policy status cabinet-doors
  appctl policy status cabinet-doors --store ios -o json
  appctl policy status nosuchapp`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("policy status"); err != nil {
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
			res := policyResult{App: args[0], Stores: []policyStore{}}
			if (st == "google" || st == "all") && app.PlayPackage != "" {
				res.Stores = append(res.Stores, policyStore{Store: "google", Status: "human_action_required", Signals: []string{}, APIExposed: false, ConsoleURL: playConsoleURL(),
					HumanStep: "open Play Console > " + app.Name + " (" + app.PlayPackage + ") > Policy and programs > Policy status, and read the Policy issues inbox: no Google API exposes either"})
			}
			if (st == "apple" || st == "all") && app.ASCAppID != "" {
				ps := policyStore{Store: "apple", Status: "clear", Signals: []string{}, APIExposed: false, ConsoleURL: "https://appstoreconnect.apple.com/apps/" + app.ASCAppID + "/appstore"}
				c := newASCClient()
				versions, verr := c.ListVersionDetails(app.ASCAppID)
				if verr != nil {
					rowFailed(verr, "apple", args[0])
					return die(verr)
				}
				for _, v := range versions {
					if appleRejectStates[v.State] {
						ps.Signals = append(ps.Signals, fmt.Sprintf("version %s is %s", v.VersionString, v.State))
					}
				}
				if subs, serr := c.ListReviewSubmissions(app.ASCAppID); serr == nil {
					for _, s := range subs {
						if s.State == "UNRESOLVED_ISSUES" {
							ps.Signals = append(ps.Signals, "review submission "+s.ID+" is UNRESOLVED_ISSUES")
						}
					}
				}
				if len(ps.Signals) > 0 {
					ps.Status = "attention"
					ps.HumanStep = "open App Store Connect > the app > the version > App Review > Resolution Center (not in the public API), fix the issue, then resubmit: appctl help rejected-app"
				}
				res.Stores = append(res.Stores, ps)
			}
			if len(res.Stores) == 0 {
				return die(apperr.Usage("app %q has no store id for the requested store", args[0]))
			}
			needs := []policyStore{}
			for _, s := range res.Stores {
				if s.Status != "clear" {
					needs = append(needs, s)
				}
			}
			if len(needs) > 0 {
				cur.result, cur.hasResult = res, true
				var parts, urls []string
				for _, s := range needs {
					parts = append(parts, s.Store+": "+s.HumanStep)
					urls = append(urls, s.ConsoleURL)
				}
				return die(humanErr(strings.Join(parts, "; ")+" (console: "+strings.Join(urls, ", ")+")",
					act(asciiHelpHumanSteps, "every console step appctl cannot do"), act("appctl history "+args[0]+" --store apple", "the rejection and submission timeline appctl can read")))
			}
			return render(res, func() { printPolicy(res) })
		},
	}
	cmd.Flags().StringVar(&storeFlag, "store", "", "Store: "+storeUsage("both"))
	return cmd
}

func printPolicy(r policyResult) {
	for _, s := range r.Stores {
		fmt.Printf("%-7s %-22s %s\n", s.Store, s.Status, strings.Join(s.Signals, "; "))
		if s.ConsoleURL != "" {
			fmt.Printf("        console: %s\n", s.ConsoleURL)
		}
	}
}
