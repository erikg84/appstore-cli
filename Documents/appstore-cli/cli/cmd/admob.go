package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/oauth2"

	"github.com/dallaslabs/appctl/core/admob"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
)

const (
	admobClientStep = `create an OAuth client for AdMob once: Google Cloud console > APIs and Services > enable "AdMob API"; Credentials > Create credentials > OAuth client ID > application type "Desktop app"; download the JSON and set ADMOB_CLIENT_FILE to it (or ADMOB_CLIENT_ID and ADMOB_CLIENT_SECRET); then run appctl admob login`
	admobLoginStep  = `the owner authorizes read-only AdMob access once: run appctl admob login, open the printed URL in a browser signed in as the AdMob account owner and approve the admob.readonly scope (appctl never automates the consent); the refresh token is stored in the file named by ADMOB_TOKEN_FILE`
)

// newAdMobClient builds the AdMob client; tests replace it. The AdMob API does not accept service accounts.
var loadAdMobConfig = admob.LoadClientConfig

var newAdMobClient = func(ctx context.Context) (*admob.Client, error) {
	cfg, err := loadAdMobConfig()
	if err != nil {
		return nil, err
	}
	return admob.NewClient(ctx, cfg)
}

// admobErr maps missing credentials and rejected grants to HUMAN_ACTION_REQUIRED with the exact step.
func admobErr(err error) error {
	if err == nil {
		return nil
	}
	var typed *apperr.Error
	if errors.As(err, &typed) {
		return err
	}
	loginActs := []apperr.NextAction{act("appctl admob login", "start the one-time owner authorization"), act(asciiHelpHumanSteps, "every console step appctl cannot do")}
	if errors.Is(err, admob.ErrNoClient) {
		return humanErr(admobClientStep, act(asciiHelpHumanSteps, "every console step appctl cannot do"))
	}
	if errors.Is(err, admob.ErrNoToken) {
		return humanErr(admobLoginStep, loginActs...)
	}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) && strings.Contains(string(re.Body), "invalid_grant") {
		return humanErr("the stored AdMob authorization was revoked or expired; "+admobLoginStep, loginActs...)
	}
	var ae *admob.APIError
	if errors.As(err, &ae) {
		switch {
		case ae.Status == 401:
			return humanErr("AdMob rejected the stored authorization; "+admobLoginStep, loginActs...)
		case ae.Status == 403 && (strings.Contains(strings.ToLower(ae.Message), "not been used") || strings.Contains(strings.ToLower(ae.Message), "disabled")):
			return humanErr(`enable the "AdMob API" in the Google Cloud project that owns the OAuth client (APIs and Services > Library > AdMob API > Enable), then retry`, act(asciiHelpHumanSteps, "every console step appctl cannot do"))
		case ae.Status == 403:
			return humanErr("the authorized Google account has no access to an AdMob account (or the admob.readonly scope was not granted); "+admobLoginStep, loginActs...)
		}
	}
	return err
}

func newAdMobCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "admob", Short: "AdMob revenue and apps (read-only, OAuth user grant)",
		Long: `Read-only AdMob data. The AdMob API v1 does not accept service accounts, so it needs an OAuth user grant with the admob.readonly scope:
appctl admob login runs the installed-app flow (the owner approves in a browser; appctl never automates consent) and stores only a refresh token in the file named by ADMOB_TOKEN_FILE.`}
	cmd.AddCommand(newAdMobLoginCmd(), newAdMobAppsCmd(), newAdMobReportCmd("report", "network"), newAdMobReportCmd("mediation", "mediation"))
	return cmd
}

type admobLoginResult struct {
	State            string `json:"state"` // authorized | waiting | pending
	AuthorizationURL string `json:"authorization_url,omitempty"`
	RedirectURI      string `json:"redirect_uri,omitempty"`
	TokenFile        string `json:"token_file"`
	Scope            string `json:"scope"`
	Next             string `json:"next,omitempty"`
}

func newAdMobLoginCmd() *cobra.Command {
	var code string
	var port int
	var timeout time.Duration
	var noWait bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Owner authorization for read-only AdMob access (prints a URL, waits for the redirect)",
		Long: `Runs the OAuth installed-app flow (loopback redirect, PKCE) for the admob.readonly scope. appctl NEVER automates the consent: it prints the
authorization URL on stderr and the owner opens it in a browser signed in as the AdMob account owner.

Two ways to finish:
  1. The browser runs on the same machine: appctl waits (--timeout, default 10m) for the redirect to 127.0.0.1 and stores the token.
  2. The browser is elsewhere: after approving, the browser ends on a 127.0.0.1 address that does not load. Copy that whole address (or just its
     code= value) and run  appctl admob login --code '<address or code>'  on the host that started the login.

Needs the OAuth client first (ADMOB_CLIENT_FILE = the Desktop-app client JSON, or ADMOB_CLIENT_ID and ADMOB_CLIENT_SECRET); without it the command
ends HUMAN_ACTION_REQUIRED with the Cloud console steps. Only a refresh token is stored (mode 600, ADMOB_TOKEN_FILE, default
~/.config/appctl/keys/admob-token.json); it is never printed. --no-wait prints the URL and returns.`,
		Example: `  appctl admob login
  appctl admob login --no-wait
  appctl admob login --code 'http://127.0.0.1:41233/?state=...&code=...'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("admob login"); err != nil {
				return die(err)
			}
			setStore("admob")
			setMode(envelope.ModeRead)
			cfg, err := loadAdMobConfig()
			if err != nil {
				return die(admobErr(err))
			}
			res := admobLoginResult{TokenFile: admob.TokenFile(), Scope: admob.Scope}
			if code != "" {
				if err := admob.Exchange(cmd.Context(), cfg, code, "", ""); err != nil {
					return die(apperr.Newf(apperr.CodeHumanActionRequired, "human action required: AdMob login did not complete: %s (run appctl admob login again for a fresh URL)", oneLine(err.Error(), 200)))
				}
				res.State = "authorized"
				return render(res, func() { fmt.Println("AdMob read-only access authorized; token stored in " + res.TokenFile) })
			}
			sess, err := admob.StartLogin(cfg, port)
			if err != nil {
				return die(err)
			}
			defer sess.Close()
			res.AuthorizationURL, res.RedirectURI = sess.URL, sess.Redirect
			fmt.Fprintln(os.Stderr, "Open this URL in a browser signed in as the AdMob account owner and approve read-only access:")
			fmt.Fprintln(os.Stderr, sess.URL)
			if noWait {
				res.State = "pending"
				res.Next = "after approving, run: appctl admob login --code '<the 127.0.0.1 address the browser ends on>'"
				return render(res, func() { fmt.Println(res.Next) })
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			got, err := sess.Wait(ctx)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					res.State = "pending"
					res.Next = "no redirect arrived; if the browser ended on a 127.0.0.1 address, run: appctl admob login --code '<that address>'"
					warn("ADMOB_LOGIN_PENDING", res.Next)
					return render(res, func() { fmt.Println(res.Next) })
				}
				return die(apperr.Newf(apperr.CodeHumanActionRequired, "human action required: AdMob authorization failed: %s (run appctl admob login again)", oneLine(err.Error(), 160)))
			}
			if err := admob.Exchange(ctx, cfg, got, sess.Redirect, ""); err != nil {
				return die(apperr.Newf(apperr.CodeHumanActionRequired, "human action required: AdMob login did not complete: %s", oneLine(err.Error(), 200)))
			}
			res.State = "authorized"
			return render(res, func() { fmt.Println("AdMob read-only access authorized; token stored in " + res.TokenFile) })
		},
	}
	cmd.Flags().StringVar(&code, "code", "", "Finish a login started earlier: the code or the whole 127.0.0.1 address the browser ended on")
	cmd.Flags().IntVar(&port, "port", 0, "Loopback port to listen on (default: any free port)")
	cmd.Flags().DurationVar(&timeout, "timeout", 10*time.Minute, "How long to wait for the redirect")
	cmd.Flags().BoolVar(&noWait, "no-wait", false, "Print the URL and return without waiting")
	return cmd
}

type admobAppRow struct {
	admob.App
	Alias      string `json:"alias,omitempty"`
	Registered bool   `json:"registered"`
}

type admobAppsResult struct {
	Account string        `json:"account"`
	Apps    []admobAppRow `json:"apps"`
}

// admobAliasByStoreID maps an AdMob linked store id (Play package or numeric App Store id) to the registry alias.
func admobAliasByStoreID() map[string]string {
	m := map[string]string{}
	for alias, a := range config.Apps {
		if a.PlayPackage != "" {
			m[a.PlayPackage] = alias
		}
		if a.ASCAppID != "" {
			m[a.ASCAppID] = alias
		}
	}
	return m
}

func admobAccount(c *admob.Client, override string) (string, error) {
	if override != "" {
		if !strings.HasPrefix(override, "accounts/") {
			override = "accounts/" + override
		}
		return override, nil
	}
	accts, err := c.Accounts()
	if err != nil {
		return "", err
	}
	if len(accts) == 0 {
		return "", &admob.APIError{Status: 403, Reason: "PERMISSION_DENIED", Message: "the authorized Google account has no AdMob account"}
	}
	return accts[0].Name, nil
}

func newAdMobAppsCmd() *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:   "apps",
		Short: "List the AdMob apps and the registry alias each maps to (by store id)",
		Long: `Lists the apps of the AdMob account and maps each to a registry alias by its linked store id (Play package or App Store id). Apps that are
not linked to a store listing, or whose store id is not in the registry, have no alias. Read-only. Needs appctl admob login first.`,
		Example: `  appctl admob apps
  appctl admob apps -o json
  appctl admob apps --account pub-0000000000000000`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("admob apps"); err != nil {
				return die(err)
			}
			setStore("admob")
			setMode(envelope.ModeRead)
			c, err := newAdMobClient(cmd.Context())
			if err != nil {
				return die(admobErr(err))
			}
			acct, err := admobAccount(c, account)
			if err != nil {
				return die(admobErr(err))
			}
			apps, err := c.Apps(acct)
			if err != nil {
				return die(admobErr(err))
			}
			alias := admobAliasByStoreID()
			res := admobAppsResult{Account: acct, Apps: []admobAppRow{}}
			for _, a := range apps {
				res.Apps = append(res.Apps, admobAppRow{App: a, Alias: alias[a.StoreID], Registered: alias[a.StoreID] != ""})
			}
			return render(res, func() {
				for _, a := range res.Apps {
					fmt.Printf("%-34s %-8s %-34s %-18s %s\n", a.AppID, a.Platform, trim(a.Name, 34), a.Alias, a.StoreID)
				}
			})
		},
	}
	cmd.Flags().StringVar(&account, "account", "", "AdMob publisher id (default: the first account)")
	return cmd
}

type admobReportResult struct {
	Account string             `json:"account"`
	Kind    string             `json:"kind"` // network | mediation
	Period  string             `json:"period"`
	App     string             `json:"app,omitempty"`
	Report  *admob.Report      `json:"report"`
	Totals  map[string]float64 `json:"totals"`
	Rows    []admobReportRow   `json:"rows"`
	// Every AdMob app is in rows, registered or not; these split the earnings so a consumer can see how much comes from
	// apps that have no registry alias (never dropped).
	RegisteredEarnings   float64 `json:"registered_earnings"`
	UnregisteredEarnings float64 `json:"unregistered_earnings"`
	UnregisteredApps     int     `json:"unregistered_apps"`
}

type admobReportRow struct {
	Alias      string `json:"alias,omitempty"`
	Registered bool   `json:"registered"`
	AppName    string `json:"app_name,omitempty"`
	Platform   string `json:"platform,omitempty"`
	StoreID    string `json:"store_id,omitempty"`
	admob.ReportRow
}

func newAdMobReportCmd(name, kind string) *cobra.Command {
	var app, period, account string
	var daily bool
	dims, metrics := []string{"APP"}, []string{"ESTIMATED_EARNINGS", "IMPRESSIONS", "CLICKS", "AD_REQUESTS", "MATCH_RATE", "SHOW_RATE", "IMPRESSION_RPM"}
	short := "Network report: earnings, impressions, clicks per app (and per day with --daily)"
	if kind == "mediation" {
		dims, metrics = []string{"AD_SOURCE", "APP"}, []string{"ESTIMATED_EARNINGS", "IMPRESSIONS", "CLICKS", "AD_REQUESTS", "MATCHED_REQUESTS", "OBSERVED_ECPM"}
		short = "Mediation report: earnings and eCPM per ad source and app"
	}
	cmd := &cobra.Command{
		Use:   name,
		Short: short,
		Long: short + `.

Runs the AdMob ` + kind + ` report for the last --period days ending yesterday (account time zone), read-only. --app limits the rows to one registry
alias (AdMob apps are matched to aliases by their linked store id); without it every app is returned with its alias where known. Money is in
the account currency (report.currency_code). Needs appctl admob login first; until then the command ends HUMAN_ACTION_REQUIRED with the step.`,
		Example: `  appctl admob ` + name + ` --period 30d
  appctl admob ` + name + ` --app cabinet-doors --period 7d -o json
  appctl admob ` + name + ` --app nosuchapp`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("admob " + name); err != nil {
				return die(err)
			}
			setStore("admob")
			setMode(envelope.ModeRead)
			days, err := periodDays(period)
			if err != nil {
				return die(err)
			}
			var want config.App
			if app != "" {
				if want, err = appByAlias(app); err != nil {
					return die(err)
				}
			}
			c, err := newAdMobClient(cmd.Context())
			if err != nil {
				return die(admobErr(err))
			}
			acct, err := admobAccount(c, account)
			if err != nil {
				return die(admobErr(err))
			}
			apps, err := c.Apps(acct)
			if err != nil {
				return die(admobErr(err))
			}
			byID, aliases := map[string]string{}, admobAliasByStoreID()
			info := map[string]admob.App{}
			for _, a := range apps {
				info[a.AppID] = a
				if al := aliases[a.StoreID]; al != "" {
					byID[a.AppID] = al
				}
			}
			d := dims
			if daily && kind == "network" {
				d = append(append([]string{}, dims...), "DATE")
			}
			rep, err := c.Generate(acct, kind, days, d, metrics)
			if err != nil {
				return die(admobErr(err))
			}
			res := admobReportResult{Account: acct, Kind: kind, Period: fmt.Sprintf("%dd", days), App: app, Report: rep, Totals: map[string]float64{}, Rows: []admobReportRow{}}
			for _, r := range rep.Rows {
				al := byID[r.Dimensions["APP"]]
				if app != "" && al != app {
					continue
				}
				ai := info[r.Dimensions["APP"]]
				name := firstNonEmptyStr(ai.Name, r.Dimensions["APP_label"])
				res.Rows = append(res.Rows, admobReportRow{Alias: al, Registered: al != "", AppName: name, Platform: ai.Platform, StoreID: ai.StoreID, ReportRow: r})
				if al != "" {
					res.RegisteredEarnings += r.Metrics["ESTIMATED_EARNINGS"]
				} else {
					res.UnregisteredEarnings += r.Metrics["ESTIMATED_EARNINGS"]
					res.UnregisteredApps++
				}
				for k, v := range r.Metrics {
					if k == "ESTIMATED_EARNINGS" || k == "IMPRESSIONS" || k == "CLICKS" || k == "AD_REQUESTS" || k == "MATCHED_REQUESTS" {
						res.Totals[k] += v
					}
				}
			}
			res.Report.Rows = nil // rows are returned once, with their alias
			if app != "" && len(res.Rows) == 0 {
				linked := want.PlayPackage + " / " + want.ASCAppID
				warn("ADMOB_APP_NOT_FOUND", fmt.Sprintf("no AdMob rows for %s: either it earned nothing in the period or the AdMob app is not linked to its store listing (%s); appctl admob apps shows the mapping", app, strings.Trim(linked, " /")))
			}
			sort.SliceStable(res.Rows, func(i, j int) bool {
				return res.Rows[i].Metrics["ESTIMATED_EARNINGS"] > res.Rows[j].Metrics["ESTIMATED_EARNINGS"]
			})
			return render(res, func() {
				fmt.Printf("%s report %s to %s (%s)\n", kind, rep.StartDate, rep.EndDate, rep.Currency)
				for _, r := range res.Rows {
					fmt.Printf("%-24s %10.2f earnings %8.0f impressions\n", orDefault(r.Alias, orDefault(r.AppName, r.Dimensions["APP"])+" (unregistered)"), r.Metrics["ESTIMATED_EARNINGS"], r.Metrics["IMPRESSIONS"])
				}
			})
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "Registry alias (default: every app)")
	cmd.Flags().StringVar(&period, "period", "30d", "Window ending yesterday, e.g. 7d, 30d, 90d")
	cmd.Flags().StringVar(&account, "account", "", "AdMob publisher id (default: the first account)")
	if kind == "network" {
		cmd.Flags().BoolVar(&daily, "daily", false, "One row per app and day")
	}
	return cmd
}
