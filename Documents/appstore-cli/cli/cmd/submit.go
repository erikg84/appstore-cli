package cmd

import (
	"fmt"
	"strings"

	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

const maxWhatsNewChars = 4000

func newSubmitCmd() *cobra.Command {
	var (
		version, build, whatsNew, whatsNewFile, releaseType, platform string
		locales                                                       []string
		phased, encryption, skipWhatsNew, dryRun, yes                 bool
	)
	cmd := &cobra.Command{
		Use:   "submit <app>",
		Short: "Submit a processed build to App Store review",
		Long: `Submit an App Store version for review in one flow:

  1. find (or create) the iOS App Store version in PREPARE_FOR_SUBMISSION and
     set its versionString (an editable version with another number is renamed)
  2. set "What's New" on each --locale
  3. attach the processed build (--version/--build must be VALID: see
     'appctl builds wait')
  4. set export compliance (usesNonExemptEncryption) when the build has no
     answer yet; the value comes from --uses-non-exempt-encryption (default false)
  5. optionally enable phased release / set the release type
  6. create (or reuse) the review submission, add the version, submit it

Without --yes (or with --dry-run) only read-only checks run and the plan is
printed. The command refuses unless the version is in PREPARE_FOR_SUBMISSION,
the build is VALID and no other submission is waiting or in review. Apple still
validates the rest of the metadata when the submission is made and answers with
its own reasons if something is missing.`,
		Example: `  appctl submit venus --version 2.4.0 --build 17 --whats-new-file notes.txt
  appctl submit venus --version 2.4.0 --build 17 --whats-new-file notes.txt --phased-release --release-type MANUAL --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("submit"); err != nil {
				return die(err)
			}
			if yes && !dryRun {
				setMode(envelope.ModeApplied)
			} else {
				setMode(envelope.ModeDryRun)
			}
			if version == "" || build == "" {
				return die(fmt.Errorf("--version and --build are required"))
			}
			alias, app, err := resolveAppRef(args[0])
			if err != nil {
				return die(err)
			}
			if err := requireASCID(app, alias); err != nil {
				return die(err)
			}
			text, err := loadText(whatsNew, whatsNewFile, "whats-new", "whats-new-file")
			if err != nil {
				return die(err)
			}
			switch {
			case text == "" && !skipWhatsNew:
				return die(fmt.Errorf("pass --whats-new-file or --whats-new (or --skip-whats-new for a first release)"))
			case text != "" && skipWhatsNew:
				return die(fmt.Errorf("--skip-whats-new conflicts with --whats-new/--whats-new-file"))
			case len([]rune(text)) > maxWhatsNewChars:
				return die(fmt.Errorf("What's New is %d characters; App Store Connect allows %d", len([]rune(text)), maxWhatsNewChars))
			}
			setStore("apple")
			client := newASCClient()
			plan, err := client.PlanSubmit(asc.SubmitOptions{
				AppID: app.ASCAppID, Platform: platform, Version: version, BuildNumber: build,
				WhatsNew: text, Locales: locales, PhasedRelease: phased, ReleaseType: releaseType,
				UsesNonExemptEncryption: encryption,
			})
			if err != nil {
				return die(err)
			}
			recordUpstream(func(u *journal.Upstream) {
				u.ASCVersionID, u.ASCBuildID = plan.VersionID, plan.BuildID
				u.SubmissionState = plan.VersionState
			})
			if dryRun || !yes {
				markNeedsYes(yes, dryRun)
				setMode(envelope.ModeDryRun)
				return render(releaseOutput{Action: "submit", Store: "apple", App: alias, Mode: "dry-run",
					Summary: fmt.Sprintf("plan for %s %s build %s (nothing changed; add --yes to run)", alias, version, build), Details: plan},
					func() { printSubmitPlan("DRY RUN", alias, plan) })
			}
			setMode(envelope.ModeApplied)
			if err := client.ExecuteSubmit(plan); err != nil {
				// The plan shows which steps were completed before the failure.
				cur.result, cur.hasResult = releaseOutput{Action: "submit", Store: "apple", App: alias, Mode: "failed",
					Summary: fmt.Sprintf("submit of %s %s build %s stopped at a failing step; steps marked done were applied", alias, version, build), Details: plan}, true
				note("submit failed part-way; see result.details.steps for which steps were done")
				return die(err)
			}
			recordUpstream(func(u *journal.Upstream) { u.ReviewSubmissionID = plan.SubmissionID() })
			if id := plan.SubmissionID(); id != "" {
				if state, err := client.ReviewSubmissionState(id); err == nil && state != "" {
					recordUpstream(func(u *journal.Upstream) { u.SubmissionState = state })
				}
			}
			return render(releaseOutput{Action: "submit", Store: "apple", App: alias, Mode: "submitted",
				Summary: fmt.Sprintf("submitted %s %s build %s for review", alias, version, build), Details: plan},
				func() { printSubmitPlan("SUBMITTED", alias, plan) })
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "Marketing version, e.g. 2.4.0 (required)")
	cmd.Flags().StringVar(&build, "build", "", "Build number (CFBundleVersion) (required)")
	cmd.Flags().StringVar(&whatsNewFile, "whats-new-file", "", "File with the What's New text")
	cmd.Flags().StringVar(&whatsNew, "whats-new", "", "What's New text")
	cmd.Flags().BoolVar(&skipWhatsNew, "skip-whats-new", false, "Do not set What's New (Apple rejects it on a first release)")
	cmd.Flags().StringSliceVar(&locales, "locale", []string{"en-US"}, "Locale(s) to set What's New on (repeatable)")
	cmd.Flags().BoolVar(&phased, "phased-release", false, "Enable phased release for the version")
	cmd.Flags().StringVar(&releaseType, "release-type", "", "MANUAL or AFTER_APPROVAL (default: unchanged)")
	cmd.Flags().BoolVar(&encryption, "uses-non-exempt-encryption", false, "Export compliance answer used when the build has none yet")
	cmd.Flags().StringVar(&platform, "platform", "IOS", "Platform (IOS)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Read-only checks and plan only (same as omitting --yes)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Actually submit for review")
	return cmd
}

func printSubmitPlan(header, alias string, plan *asc.SubmitPlan) {
	fmt.Printf("%s: %s %s (%s) build %s, version state %s\n", header, alias, plan.Version, plan.Platform, plan.BuildNumber, plan.VersionState)
	for i, step := range plan.Steps {
		mark := " "
		if step.Done {
			mark = "x"
		}
		fmt.Printf("  [%s] %d. %-24s %s\n", mark, i+1, step.Action, step.Detail)
	}
	for _, note := range plan.Notes {
		fmt.Printf("  note: %s\n", note)
	}
	if header == "DRY RUN" {
		fmt.Println(strings.TrimSpace("Re-run with --yes to perform these steps."))
	}
}
