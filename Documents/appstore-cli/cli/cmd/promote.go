package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/spf13/cobra"
)

func newPromoteCmd() *cobra.Command {
	var (
		app, from, to, storeFlag, status string
		dryRun, yes                      bool
		timeout                          time.Duration
	)
	cmd := &cobra.Command{
		Use:   "promote",
		Short: "Copy the latest release of one Google Play track to another",
		Long: `Copy the latest release (highest version code) of --from onto --to in one edit:
the release name, version codes and release notes are carried over. Status
defaults to "completed" (draft on production). The edit is committed ONLY with
--yes; without it (or with --dry-run) it is validated and deleted and the
result says what would happen. A destination with an in-progress or halted
rollout is refused.`,
		Example: `  appctl promote --app venus --from internal --to alpha
  appctl promote --app venus --from beta --to production --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("promote"); err != nil {
				return die(err)
			}
			if err := requireGoogle(storeFlag, "promote"); err != nil {
				return die(err)
			}
			setMode(attemptMode(yes, dryRun))
			if app == "" || from == "" || to == "" {
				return die(fmt.Errorf("--app, --from and --to are required"))
			}
			alias, pkg, err := requirePlayPackage(app)
			if err != nil {
				return die(err)
			}
			client, err := newPlayClient()
			if err != nil {
				return die(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout(timeout))
			defer cancel()
			setStore("google")
			markNeedsYes(yes, dryRun)
			report, err := client.PromoteRelease(ctx, play.PromoteOptions{Package: pkg, From: from, To: to, Status: status, Commit: yes && !dryRun})
			if report != nil {
				recordUpstream(func(u *journal.Upstream) {
					u.PlayEditID, u.VersionCodes, u.Track, u.ReleaseStatus = report.EditID, report.VersionCodes, report.To, report.Status
				})
			}
			if err != nil {
				setMode(attemptMode(yes, dryRun))
				return die(err)
			}
			plan := fmt.Sprintf("%s: copy release %q %v from %s to %s as %s", alias, report.ReleaseName, report.VersionCodes, from, to, report.Status)
			if report.Committed {
				return printRelease(releaseOutput{Action: "promote", Store: "google", App: alias, Mode: "committed", Summary: plan + " (committed)", Details: report})
			}
			mode := "not-committed"
			if dryRun {
				mode = "dry-run"
			}
			return printRelease(releaseOutput{Action: "promote", Store: "google", App: alias, Mode: mode,
				Summary: "validated, nothing changed. Would: " + plan + ". Re-run with --yes to commit.", Details: report})
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "App alias or Play package (required)")
	cmd.Flags().StringVar(&from, "from", "", "Source track (required)")
	cmd.Flags().StringVar(&to, "to", "", "Destination track (required)")
	cmd.Flags().StringVar(&storeFlag, "store", "google", storeUsageOne("google")+"; only google has tracks")
	cmd.Flags().StringVar(&status, "status", "", "Release status on the destination: draft|completed")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Validate only; never commit (same as omitting --yes)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Commit the promotion")
	cmd.Flags().DurationVar(&timeout, "timeout", 10*time.Minute, "Overall time limit")
	return cmd
}

func requireGoogle(storeFlag, what string) error {
	name, err := normalizeReleaseStore(storeFlag)
	if err != nil {
		return err
	}
	if name == "apple" {
		return apperr.Usage("%s only applies to Google Play tracks; for the App Store use `appctl submit` (phased release is set there)", what)
	}
	return nil
}
