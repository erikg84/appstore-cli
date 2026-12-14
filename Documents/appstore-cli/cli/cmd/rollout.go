package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/spf13/cobra"
)

type rolloutFlags struct {
	app, track, store string
	dryRun, yes       bool
	timeout           time.Duration
}

func newRolloutCmd() *cobra.Command {
	f := &rolloutFlags{}
	cmd := &cobra.Command{
		Use:   "rollout",
		Short: "Set, halt or complete a Google Play staged rollout",
		Long: `Change the staged rollout of the active release on a Google Play track. Every
subcommand edits one release and sends the track's other releases back
unchanged. The edit is committed ONLY with --yes; without it (or with
--dry-run) it is validated and deleted and the result says what would happen.`,
	}
	cmd.PersistentFlags().StringVar(&f.app, "app", "", "App alias or Play package (required)")
	cmd.PersistentFlags().StringVar(&f.track, "track", "production", "Track")
	cmd.PersistentFlags().StringVar(&f.store, "store", "google", storeUsageOne("google")+"; only google has rollouts")
	cmd.PersistentFlags().BoolVar(&f.dryRun, "dry-run", false, "Validate only; never commit (same as omitting --yes)")
	cmd.PersistentFlags().BoolVar(&f.yes, "yes", false, "Commit the change")
	cmd.PersistentFlags().DurationVar(&f.timeout, "timeout", 10*time.Minute, "Overall time limit")

	var percentage float64
	set := &cobra.Command{
		Use:     "set",
		Short:   "Set the rollout percentage (100 completes the release)",
		Example: "  appctl rollout set --app venus --percentage 10 --yes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			setMode(attemptMode(f.yes, f.dryRun))
			if !cmd.Flags().Changed("percentage") {
				return die(fmt.Errorf("--percentage is required"))
			}
			if percentage <= 0 || percentage > 100 {
				return die(fmt.Errorf("--percentage %.1f out of range (0, 100]", percentage))
			}
			return runRollout(f, play.RolloutSet, percentage/100)
		},
	}
	set.Flags().Float64Var(&percentage, "percentage", 0, "Percent of users (0-100]")
	halt := &cobra.Command{
		Use:   "halt",
		Short: "Halt the in-progress rollout",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, args []string) error { return runRollout(f, play.RolloutHalt, 0) },
	}
	complete := &cobra.Command{
		Use:   "complete",
		Short: "Roll the in-progress or halted release out to everyone",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, args []string) error { return runRollout(f, play.RolloutComplete, 0) },
	}
	cmd.AddCommand(set, halt, complete)
	return cmd
}

func runRollout(f *rolloutFlags, action string, fraction float64) error {
	setMode(attemptMode(f.yes, f.dryRun))
	if err := noServer("rollout"); err != nil {
		return die(err)
	}
	if err := requireGoogle(f.store, "rollout"); err != nil {
		return die(err)
	}
	if f.app == "" {
		return die(fmt.Errorf("--app is required"))
	}
	alias, pkg, err := requirePlayPackage(f.app)
	if err != nil {
		return die(err)
	}
	client, err := newPlayClient()
	if err != nil {
		return die(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout(f.timeout))
	defer cancel()
	setStore("google")
	markNeedsYes(f.yes, f.dryRun)
	report, err := client.ChangeRollout(ctx, play.RolloutOptions{Package: pkg, Track: f.track, Action: action, Fraction: fraction, Commit: f.yes && !f.dryRun})
	if report != nil {
		recordUpstream(func(u *journal.Upstream) {
			u.PlayEditID, u.VersionCodes, u.Track, u.ReleaseStatus, u.RolloutFraction = report.EditID, report.VersionCodes, report.Track, report.ToStatus, report.UserFraction
		})
	}
	if err != nil {
		setMode(attemptMode(f.yes, f.dryRun))
		return die(err)
	}
	note("rollout " + action)
	change := fmt.Sprintf("%s: %s release %v on %s: %s -> %s", alias, action, report.VersionCodes, f.track, report.FromStatus, report.ToStatus)
	if report.UserFraction != nil {
		change += fmt.Sprintf(" at %.1f%%", *report.UserFraction*100)
	}
	if report.Committed {
		return printRelease(releaseOutput{Action: "rollout", Store: "google", App: alias, Mode: "committed", Summary: change + " (committed)", Details: report})
	}
	mode := "not-committed"
	if f.dryRun {
		mode = "dry-run"
	}
	return printRelease(releaseOutput{Action: "rollout", Store: "google", App: alias, Mode: mode,
		Summary: "validated, nothing changed. Would: " + change + ". Re-run with --yes to commit.", Details: report})
}
