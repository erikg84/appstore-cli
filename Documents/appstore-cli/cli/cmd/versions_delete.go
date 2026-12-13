package cmd

import (
	"fmt"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

// versionDeleteResult is the result of `versions delete`.
type versionDeleteResult struct {
	App      string `json:"app"`
	Platform string `json:"platform"`
	Version  string `json:"version"`
	State    string `json:"state"`
	Deleted  bool   `json:"deleted"`
	Summary  string `json:"summary"`
}

// deletableVersionStates are the only states appctl will delete. These
// versions were never submitted for review, so nothing has been released.
var deletableVersionStates = map[string]bool{
	"PREPARE_FOR_SUBMISSION": true,
}

func newVersionsDeleteCmd() *cobra.Command {
	var (
		platform string
		yes      bool
	)
	cmd := &cobra.Command{
		Use:   "delete <app> <version>",
		Short: "Delete an App Store version that was never submitted",
		Long: `Delete an App Store version record that is still in PREPARE_FOR_SUBMISSION.

Only never-submitted versions can be deleted; versions in any other state
(including READY_FOR_SALE and anything in review) are refused. Without --yes
this command only prints what it would delete (dry run). Deleting is
irreversible: the version's metadata and screenshots are lost.

Apple only allows deleting the FIRST version of a platform, and not once any
build has been uploaded for it. For any later version the API answers 409
STATE_ERROR and appctl shows Apple's reasons. An unwanted later draft cannot be
deleted; leave it unsubmitted and reuse it (rename its version string) for the
next release.`,
		Example: `  appctl versions delete iss-spotter 7.0.0            # dry run
  appctl versions delete iss-spotter 7.0.0 --yes      # really delete`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("versions delete"); err != nil {
				return die(err)
			}
			if yes {
				setMode(envelope.ModeApplied)
			} else {
				setMode(envelope.ModeDryRun)
			}
			app, err := appByAlias(args[0])
			if err != nil {
				return die(err)
			}
			if err := requireASCID(app, args[0]); err != nil {
				return die(err)
			}
			setStore("apple")
			refs, err := newASCClient().FindVersions(app.ASCAppID)
			if err != nil {
				return die(err)
			}
			var matches []int
			for i, ref := range refs {
				if ref.VersionString == args[1] && (platform == "" || strings.EqualFold(ref.Platform, platform)) {
					matches = append(matches, i)
				}
			}
			if len(matches) == 0 {
				return die(apperr.Newf(apperr.CodeVersionNotFound, "no version %q found for %s", args[1], args[0]))
			}
			if len(matches) > 1 {
				return die(apperr.Newf(apperr.CodeVersionAmbiguous, "version %q matches %d platforms; pass --platform (e.g. IOS)", args[1], len(matches)))
			}
			ref := refs[matches[0]]
			recordUpstream(func(u *journal.Upstream) { u.ASCVersionID, u.SubmissionState = ref.ID, ref.State })
			if !deletableVersionStates[ref.State] {
				return die(apperr.Newf(apperr.CodeVersionDeleteState, "refusing to delete %s %s %s: state is %s (only PREPARE_FOR_SUBMISSION can be deleted)",
					args[0], ref.Platform, ref.VersionString, ref.State))
			}
			res := versionDeleteResult{App: args[0], Platform: ref.Platform, Version: ref.VersionString, State: ref.State}
			if !yes {
				markNeedsYes(yes, false)
				setMode(envelope.ModeDryRun)
				res.Summary = fmt.Sprintf("would delete %s %s %s (state %s). Re-run with --yes to delete.", args[0], ref.Platform, ref.VersionString, ref.State)
				return render(res, func() { fmt.Println("DRY RUN: " + res.Summary) })
			}
			setMode(envelope.ModeApplied)
			if err := newASCClient().DeleteVersion(ref.ID); err != nil {
				return die(err)
			}
			res.Deleted = true
			res.Summary = fmt.Sprintf("Deleted %s %s %s (was %s).", args[0], ref.Platform, ref.VersionString, ref.State)
			return render(res, func() { fmt.Println(res.Summary) })
		},
	}
	cmd.Flags().StringVar(&platform, "platform", "", "Platform to disambiguate (IOS, MAC_OS, TV_OS, VISION_OS)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Actually delete (default is a dry run)")
	return cmd
}
