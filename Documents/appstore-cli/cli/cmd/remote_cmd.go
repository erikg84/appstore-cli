package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/spf13/cobra"
)

type remoteRunResult struct {
	Host    string `json:"host"`
	Applied bool   `json:"applied"`
	Bytes   int    `json:"script_bytes"`
	Output  string `json:"output_tail,omitempty"`
}

func newRemoteCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "remote", Short: "Run generated scripts on a fleet host safely (no inline quoting)"}
	var script, scriptFile string
	var yes, dry bool
	run := &cobra.Command{Use: "run <host>", Short: "Ship a script to a host over ssh stdin (bash -s) and run it", Args: cobra.ExactArgs(1),
		Long: `Runs a script on an ssh alias without ever quoting it into an inline command: the script is sent on stdin to "bash -s", so zsh glob errors ("no matches found"), nested quotes and BSD/GNU differences in the login shell cannot break it. Use it for one-off remote steps an agent would otherwise improvise. appctl's own pipelines (sign ios, self install) use the same mechanism. The host's output tail is returned (redacted). Without --yes it only reports the script size.`,
		Example: `  appctl remote run mac-studio --script-file ./check.sh
  appctl remote run mac-studio --script 'uname -sm; ls -d ~/android-keystore-keys' --yes
  appctl remote run nowhere --script true --yes   # fails: HOST_UNREACHABLE`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("remote run"); err != nil {
				return die(err)
			}
			body := script
			if scriptFile != "" {
				raw, err := os.ReadFile(scriptFile)
				if err != nil {
					return die(apperr.Usage("cannot read --script-file: %v", err))
				}
				body = string(raw)
			}
			if body == "" {
				return die(apperr.Usage("pass --script or --script-file"))
			}
			markNeedsYes(yes, dry)
			res := remoteRunResult{Host: args[0], Bytes: len(body)}
			if !yes || dry {
				setMode(envelope.ModeDryRun)
				return render(res, func() { fmt.Printf("would run %d bytes on %s (add --yes)\n", len(body), args[0]) })
			}
			setMode(envelope.ModeApplied)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			r, err := hostRun(ctx, args[0], body+"\n")
			res.Applied, res.Output = err == nil, r.Tail
			if err != nil {
				cur.result, cur.hasResult = res, true
				return die(apperr.Newf(apperr.CodeHostUnreachable, "host %s: remote script failed: %v", args[0], err))
			}
			return render(res, func() { fmt.Println(r.Tail) })
		}}
	run.Flags().StringVar(&script, "script", "", "Script text")
	run.Flags().StringVar(&scriptFile, "script-file", "", "Script file to ship")
	run.Flags().BoolVar(&yes, "yes", false, "Run it (default: report only)")
	run.Flags().BoolVar(&dry, "dry-run", false, "Report only")
	cmd.AddCommand(run)
	return cmd
}
