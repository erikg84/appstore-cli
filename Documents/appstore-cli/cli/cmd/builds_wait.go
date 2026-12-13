package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

func newBuildsWaitCmd() *cobra.Command {
	var (
		version, build    string
		timeout, interval time.Duration
	)
	cmd := &cobra.Command{
		Use:   "wait <app>",
		Short: "Wait until an uploaded build finishes processing (VALID)",
		Long: `Poll App Store Connect until the build identified by --version (marketing
version) and --build (build number) has processingState VALID. A build that
is not listed yet is waited for too, because processing starts a few minutes
after the upload. Exits non-zero when processing ends FAILED/INVALID or the
--timeout expires. Read-only.`,
		Example: `  appctl builds wait venus --version 2.4.0 --build 17
  appctl builds wait venus --version 2.4.0 --build 17 --timeout 45m --interval 20s`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("builds wait"); err != nil {
				return die(err)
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
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			setStore("apple")
			ref, err := newASCClient().WaitForBuild(ctx, app.ASCAppID, version, build, interval, func(state string) {
				if outputFormat != "json" {
					fmt.Fprintf(os.Stderr, "%s build %s (%s): %s\n", time.Now().Format("15:04:05"), build, version, state)
				}
			})
			if ref != nil {
				recordUpstream(func(u *journal.Upstream) { u.ASCBuildID, u.BuildProcessing = ref.ID, ref.ProcessingState })
			}
			if err != nil {
				return die(err)
			}
			return render(buildWaitResult{App: alias, Version: version, Build: ref}, func() {
				fmt.Printf("build %s (%s) of %s is %s\n", ref.Number, version, alias, ref.ProcessingState)
			})
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "Marketing version (required)")
	cmd.Flags().StringVar(&build, "build", "", "Build number (required)")
	cmd.Flags().DurationVar(&timeout, "timeout", 45*time.Minute, "Give up after this long")
	cmd.Flags().DurationVar(&interval, "interval", 30*time.Second, "Poll interval")
	return cmd
}

type buildWaitResult struct {
	App     string        `json:"app"`
	Version string        `json:"version"`
	Build   *asc.BuildRef `json:"build"`
}
