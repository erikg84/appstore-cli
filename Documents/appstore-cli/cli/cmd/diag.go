package cmd

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

type diagCheck struct {
	Name       string `json:"name"`
	Verdict    string `json:"verdict"`
	Detail     string `json:"detail,omitempty"`
	Fix        string `json:"fix,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
	Network    bool   `json:"network_call,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

type diagResult struct {
	Command string         `json:"command"`
	Verdict string         `json:"verdict"`
	Checks  []diagCheck    `json:"checks"`
	Summary map[string]int `json:"summary"`
}

// diagSeams let tests replace the network checks.
var (
	diagASCPing  = func() (int, error) { return ascClient().Ping() }
	diagPlayPing = func(ctx context.Context, pkg string) error {
		c, err := playClient()
		if err != nil {
			return err
		}
		return c.Ping(ctx, pkg)
	}
	diagServerPing = func(addr string) error {
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Get(strings.TrimRight(addr, "/") + "/healthz")
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("healthz answered %s", resp.Status)
		}
		return nil
	}
)

func newDiagCmd() *cobra.Command {
	var appFlag string
	var offline bool
	cmd := &cobra.Command{
		Use:   "diag",
		Short: "Validate credentials and API connectivity (real, read-only API calls)",
		Long: `Checks that credentials exist AND work by calling the APIs (read-only):

  asc_key / play_key / asc_analytics_key   key files exist
  asc_api    signs a JWT and calls GET /v1/apps?limit=1 on App Store Connect
  play_auth  fetches a Google OAuth token for the service account
  play_api   opens and discards a Play edit for one app (--app, default: first
             configured app with a Play package) - the permission releases need
  firebase_project, server, journal        configuration / proxy / journal dir

Each check reports its own verdict, the error code and the fix. --offline
skips the network checks. Exit 0 when nothing failed; otherwise the error is
DIAG_CHECKS_FAILED (exit 5, or 4 when a failing check is an auth problem).`,
		Example: `  appctl diag
  appctl diag --app venus -o json
  appctl diag --offline`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			creds := config.Load()
			var checks []diagCheck
			add := func(c diagCheck) { checks = append(checks, c) }
			timed := func(name string, fn func() diagCheck) {
				start := time.Now()
				c := fn()
				c.Name, c.Network = name, true
				c.DurationMS = time.Since(start).Milliseconds()
				add(c)
			}
			fromErr := func(err error, store, okDetail, fix string) diagCheck {
				if err == nil {
					return diagCheck{Verdict: "pass", Detail: okDetail}
				}
				e := apperr.Classify(err, store, map[string]string{"app": appFlag})
				f := fix
				if e.Hint != "" {
					f = e.Hint
				}
				return diagCheck{Verdict: "fail", Detail: trim(oneLine(e.Message, 200), 200), Fix: f, ErrorCode: e.Code}
			}

			// Key files.
			if _, err := os.Stat(creds.ASCKeyFile); err == nil {
				add(diagCheck{Name: "asc_key", Verdict: "pass", Detail: creds.ASCKeyFile})
			} else {
				add(diagCheck{Name: "asc_key", Verdict: "fail", Detail: creds.ASCKeyFile, ErrorCode: apperr.CodeMissingCredentials,
					Fix: "Set ASC_KEY_FILE env var to path of your .p8 key"})
			}
			if _, err := os.Stat(creds.PlayKeyFile); err == nil {
				add(diagCheck{Name: "play_key", Verdict: "pass", Detail: creds.PlayKeyFile})
			} else {
				add(diagCheck{Name: "play_key", Verdict: "fail", Detail: creds.PlayKeyFile, ErrorCode: apperr.CodeMissingCredentials,
					Fix: "Set PLAY_KEY_FILE env var to path of your service account JSON"})
			}

			// Real API calls.
			if offline {
				add(diagCheck{Name: "asc_api", Verdict: "warn", Detail: "skipped (--offline)"})
				add(diagCheck{Name: "play_auth", Verdict: "warn", Detail: "skipped (--offline)"})
				add(diagCheck{Name: "play_api", Verdict: "warn", Detail: "skipped (--offline)"})
			} else {
				timed("asc_api", func() diagCheck {
					n, err := diagASCPing()
					return fromErr(err, "apple", fmt.Sprintf("JWT accepted; GET /v1/apps?limit=1 returned %d app(s) (key id %s)", n, creds.ASCKeyID), "Run `appctl errors --match` with the message")
				})
				timed("play_auth", func() diagCheck {
					return fromErr(diagPlayPing(context.Background(), ""), "google", "OAuth token obtained for the service account", "Check PLAY_KEY_FILE")
				})
				pkg, alias := diagPlayTarget(appFlag)
				if pkg == "" {
					add(diagCheck{Name: "play_api", Verdict: "warn", Detail: "no app with a Play package to test; pass --app"})
				} else {
					timed("play_api", func() diagCheck {
						ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
						defer cancel()
						c := fromErr(diagPlayPing(ctx, pkg), "google", fmt.Sprintf("opened and discarded an edit for %s (%s)", alias, pkg), "Check the service account's per-app permission in Play Console")
						return c
					})
				}
			}

			// Configuration.
			if creds.FirebaseProjectID != "" {
				add(diagCheck{Name: "firebase_project", Verdict: "pass", Detail: creds.FirebaseProjectID})
			} else {
				add(diagCheck{Name: "firebase_project", Verdict: "warn", Detail: "(not set)",
					Fix: "Set FIREBASE_PROJECT_ID for firebase metrics/crashes commands"})
			}
			if serverAddr != "" {
				if offline {
					add(diagCheck{Name: "server", Verdict: "warn", Detail: "skipped (--offline)"})
				} else {
					timed("server", func() diagCheck {
						if err := diagServerPing(serverAddr); err != nil {
							return diagCheck{Verdict: "fail", Detail: serverAddr, ErrorCode: apperr.CodeServerUnreachable,
								Fix: "appctl-server not reachable at " + serverAddr}
						}
						return diagCheck{Verdict: "pass", Detail: serverAddr}
					})
				}
			} else {
				add(diagCheck{Name: "server", Verdict: "warn", Detail: "(not configured)",
					Fix: "Pass --server http://host:port to proxy through appctl-server"})
			}
			if _, err := os.Stat(creds.ASCAnalyticsKeyFile); err == nil {
				add(diagCheck{Name: "asc_analytics_key", Verdict: "pass", Detail: filepath.Base(creds.ASCAnalyticsKeyFile)})
			} else {
				add(diagCheck{Name: "asc_analytics_key", Verdict: "warn", Detail: "(not found)",
					Fix: "Optional: set ASC_ANALYTICS_KEY_FILE for richer installs data"})
			}
			if err := journal.Writable(); err != nil {
				add(diagCheck{Name: "journal", Verdict: "warn", Detail: journal.Dir(), ErrorCode: apperr.CodeJournalUnavailable,
					Fix: "Set APPCTL_HOME to a writable directory (journal writes failing never fail a command)"})
			} else {
				add(diagCheck{Name: "journal", Verdict: "pass", Detail: journal.Path()})
			}

			pass, warnN, fail := 0, 0, 0
			var failing []string
			authFail := false
			for _, c := range checks {
				switch c.Verdict {
				case "pass":
					pass++
				case "warn":
					warnN++
					warn("DIAG_"+strings.ToUpper(c.Name), c.Name+": "+c.Detail)
				case "fail":
					fail++
					failing = append(failing, c.Name)
					if e := apperr.Lookup(c.ErrorCode); e != nil && (e.Category == apperr.CatAuth || e.Category == apperr.CatPermission) {
						authFail = true
					}
				}
			}
			overall := "pass"
			if fail > 0 {
				overall = "fail"
			} else if warnN > 0 {
				overall = "warn"
			}
			sort.Strings(failing)
			result := diagResult{Command: "diag", Verdict: overall, Checks: checks,
				Summary: map[string]int{"pass": pass, "warn": warnN, "fail": fail}}

			err := render(result, func() {
				fmt.Println("appctl Diagnostics")
				fmt.Println("──────────────────")
				for _, c := range checks {
					code := ""
					if c.ErrorCode != "" {
						code = " [" + c.ErrorCode + "]"
					}
					fmt.Printf("  %-22s %-6s  %s%s\n", c.Name, c.Verdict, c.Detail, code)
					if c.Fix != "" {
						fmt.Printf("  %-22s        Fix: %s\n", "", c.Fix)
					}
				}
				fmt.Printf("\n%d checks: %d pass, %d warn, %d fail\n", pass+warnN+fail, pass, warnN, fail)
			})
			if err != nil {
				return err
			}
			if fail > 0 {
				e := apperr.Newf(apperr.CodeDiagChecksFailed, "diag: %d of %d checks failed (%s)", fail, len(checks), strings.Join(failing, ", "))
				e.Hint = "Apply the `fix` of each failing check in result.checks[] (" + strings.Join(failing, ", ") + "), then re-run `appctl diag`."
				if authFail {
					e.Category, e.ExitCode = apperr.CatAuth, apperr.ExitAuth
				}
				return e
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&appFlag, "app", "", "App alias whose Play package is used for the play_api check")
	cmd.Flags().BoolVar(&offline, "offline", false, "Skip the network checks (files and configuration only)")
	return cmd
}

// diagPlayTarget picks the Play package for the access check.
func diagPlayTarget(alias string) (pkg, name string) {
	if alias != "" {
		if _, app, err := resolveAppRef(alias); err == nil {
			return app.PlayPackage, alias
		}
		return "", alias
	}
	aliases := make([]string, 0, len(config.Apps))
	for a, app := range config.Apps {
		if app.PlayPackage != "" {
			aliases = append(aliases, a)
		}
	}
	sort.Strings(aliases)
	if len(aliases) == 0 {
		return "", ""
	}
	return config.Apps[aliases[0]].PlayPackage, aliases[0]
}
