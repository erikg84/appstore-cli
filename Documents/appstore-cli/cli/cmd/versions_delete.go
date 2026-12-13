package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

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
			if serverAddr != "" {
				return die(fmt.Errorf("versions delete does not support --server; run it directly"))
			}
			app, err := appByAlias(args[0])
			if err != nil {
				return die(err)
			}
			if err := requireASCID(app, args[0]); err != nil {
				return die(err)
			}
			refs, err := ascClient().FindVersions(app.ASCAppID)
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
				return die(fmt.Errorf("no version %q found for %s", args[1], args[0]))
			}
			if len(matches) > 1 {
				return die(fmt.Errorf("version %q matches %d platforms; pass --platform (e.g. IOS)", args[1], len(matches)))
			}
			ref := refs[matches[0]]
			if !deletableVersionStates[ref.State] {
				return die(fmt.Errorf("refusing to delete %s %s %s: state is %s (only PREPARE_FOR_SUBMISSION can be deleted)",
					args[0], ref.Platform, ref.VersionString, ref.State))
			}
			if !yes {
				fmt.Printf("DRY RUN: would delete %s %s %s (state %s). Re-run with --yes to delete.\n",
					args[0], ref.Platform, ref.VersionString, ref.State)
				return nil
			}
			if err := ascClient().DeleteVersion(ref.ID); err != nil {
				return die(err)
			}
			fmt.Printf("Deleted %s %s %s (was %s).\n", args[0], ref.Platform, ref.VersionString, ref.State)
			return nil
		},
	}
	cmd.Flags().StringVar(&platform, "platform", "", "Platform to disambiguate (IOS, MAC_OS, TV_OS, VISION_OS)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Actually delete (default is a dry run)")
	return cmd
}
