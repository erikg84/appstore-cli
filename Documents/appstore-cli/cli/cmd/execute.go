package cmd

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"runtime/debug"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/redact"
	"github.com/dallaslabs/appctl/core/telemetry"
	"github.com/spf13/cobra"
)

// Version is set at build time: -ldflags "-X github.com/dallaslabs/appctl/cli/cmd.Version=1.2.3".
var Version = ""

// Commit and SourceDir are stamped by `appctl self install`:
// -X .../cmd.Commit=<git sha> -X .../cmd.SourceDir=<checkout the build came from>.
var (
	Commit    = ""
	SourceDir = ""
)

// buildCommit returns the stamped commit, else the VCS revision of a `go build`.
func buildCommit() string {
	if Commit != "" {
		return Commit
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return ""
}

// buildID is what `appctl --version` prints: version plus commit, so a rollout can be verified.
func buildID() string {
	if c := buildCommit(); c != "" {
		// 12 hex chars: a full 40-hex sha is redacted from process output as secret-shaped
		if len(c) > 12 {
			c = c[:12]
		}
		return appctlVersion() + " commit " + c
	}
	return appctlVersion()
}

// appctlVersion returns the build version, falling back to VCS info.
func appctlVersion() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		rev, dirty := "", ""
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					dirty = "-dirty"
				}
			}
		}
		if rev != "" {
			if len(rev) > 7 {
				rev = rev[:7]
			}
			return "dev-" + rev + dirty
		}
	}
	return "dev"
}

// Execute runs appctl against os.Args and returns the process exit code.
func Execute() int {
	return execute(rootCmd, os.Args[1:], os.Stdout, os.Stderr)
}

func execute(root *cobra.Command, args []string, stdout, stderr io.Writer) int {
	code, _ := executeErr(root, args, stdout, stderr)
	return code
}

// executeErr is the one place that runs a command tree, classifies failures,
// prints the response (JSON envelope on stdout, or one human error line on
// stderr), writes the journal and decides the exit code. It also returns the
// raw error cobra/RunE produced (for tests).
func executeErr(root *cobra.Command, args []string, stdout, stderr io.Writer) (int, error) {
	telemetry.Reset()
	r := newRun()
	cur = r

	prevHelp := root.HelpFunc()
	root.SetHelpFunc(func(c *cobra.Command, a []string) {
		r.helped = true
		prevHelp(c, a)
	})
	root.SetArgs(args)
	cmd, runErr := root.ExecuteC()
	if cmd == nil {
		cmd = root
	}
	if r.helped && runErr == nil {
		return apperr.ExitOK, nil
	}

	path := commandPath(root, cmd, args)
	jsonMode := outputFormat == "json" || jsonRequested(args)

	var final *apperr.Error
	switch {
	case runErr != nil:
		final = apperr.Classify(runErr, r.store, map[string]string{"app": r.app})
	case strictMode && r.needsYes:
		final = apperr.Newf(apperr.CodeRefusedNeedsYes, "refused: %s needs --yes to apply (--strict was set); nothing was changed", path)
		final = apperr.Classify(final, r.store, map[string]string{"app": r.app})
	case r.rowsFailed > 0 && r.rowsOK == 0:
		final = r.rowErrs[0]
	}
	partial := final == nil && r.rowsFailed > 0
	if partial {
		warn(apperr.CodePartialFailure, fmt.Sprintf("%d of %d parts failed; the rest of result is valid", r.rowsFailed, r.rowsFailed+r.rowsOK))
	}

	if spec, ok := capabilitySpec(path); ok && spec.Journal {
		if err := writeJournal(r, path, args, final); err != nil {
			warn(apperr.CodeJournalUnavailable, "could not write the publish journal: "+redact.Text(err.Error()))
			if !jsonMode {
				fmt.Fprintf(stderr, "warning: could not write the publish journal (%s): %s\n", journal.Path(), redact.Text(err.Error()))
			}
		}
	}

	exit := apperr.ExitOK
	verdict := envelope.Pass
	switch {
	case final != nil:
		exit, verdict = final.ExitCode, envelope.Fail
	case partial:
		exit, verdict = apperr.ExitPartial, envelope.Warn
	case len(r.warnings) > 0:
		verdict = envelope.Warn
	}

	if jsonMode {
		env := envelope.Envelope{
			SchemaVersion: envelope.SchemaVersion,
			Verdict:       verdict,
			Command:       path,
			Mode:          r.mode,
			Warnings:      r.warnings,
			Error:         final,
			Meta: envelope.Meta{
				AppctlVersion: appctlVersion(),
				RunID:         r.id,
				StartedAt:     r.start.UTC().Format(time.RFC3339Nano),
				DurationMS:    time.Since(r.start).Milliseconds(),
				Host:          envelope.Host(),
				StoreCalls:    telemetry.Count(),
			},
		}
		if r.hasResult {
			env.Result = r.result
		}
		_, _ = stdout.Write(env.Marshal())
	} else if final != nil {
		printHumanError(stderr, final)
	}
	return exit, runErr
}

// printHumanError prints one failure, once, to stderr.
func printHumanError(w io.Writer, e *apperr.Error) {
	fmt.Fprintf(w, "Error [%s]: %s\n", e.Code, e.Message)
	if e.Hint != "" {
		fmt.Fprintf(w, "  hint: %s\n", e.Hint)
	}
	if len(e.NextActions) > 0 {
		fmt.Fprintf(w, "  next: %s   (%s)\n", e.NextActions[0].Command, e.NextActions[0].Why)
	}
	retry := ""
	if e.Retryable {
		retry = ", retryable"
	}
	fmt.Fprintf(w, "  exit code %d (%s%s)\n", e.ExitCode, e.Category, retry)
}

func commandPath(root, cmd *cobra.Command, args []string) string {
	if cmd != root {
		return strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), root.Name()))
	}
	var words []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		words = append(words, a)
		if len(words) == 2 {
			break
		}
	}
	return strings.Join(words, " ")
}

// jsonRequested scans raw args so a usage error before flag parsing still
// answers in the format the caller asked for.
func jsonRequested(args []string) bool {
	for i, a := range args {
		switch {
		case a == "-o" || a == "--output":
			if i+1 < len(args) && args[i+1] == "json" {
				return true
			}
		case a == "-ojson" || a == "--output=json" || a == "-o=json":
			return true
		}
	}
	return false
}

// redactArgs makes the command line safe to store: secret-named flags are
// masked, free-text flags reduced to their length, paths to base names, and
// every remaining token is scrubbed for secret-looking content.
func redactArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			out = append(out, redact.Arg(a))
			continue
		}
		name := strings.TrimLeft(a, "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			out = append(out, a[:len(a)-len(name)]+name[:eq]+"="+redact.Flag(name[:eq], name[eq+1:]))
			continue
		}
		out = append(out, a)
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			// A following token is (probably) this flag's value.
			out = append(out, redact.Flag(name, args[i+1]))
			i++
		}
	}
	return out
}

func osUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

func writeJournal(r *runState, path string, args []string, final *apperr.Error) error {
	rec := journal.Record{
		RunID:         r.id,
		TS:            r.start.UTC().Format(time.RFC3339Nano),
		Host:          envelope.Host(),
		OSUser:        osUser(),
		AppctlVersion: appctlVersion(),
		Command:       path,
		Args:          redactArgs(args),
		App:           r.app,
		Store:         r.store,
		Mode:          r.mode,
		Outcome:       journal.OutcomeOK,
		Artifact:      r.artifact,
		DurationMS:    time.Since(r.start).Milliseconds(),
		StoreCalls:    telemetry.Count(),
		Notes:         r.notes,
	}
	if !upstreamIsEmpty(r.upstream) {
		u := r.upstream
		rec.Upstream = &u
	}
	if final != nil {
		rec.ErrorCode = final.Code
		rec.ErrorMessage = trim(redact.Text(strings.Join(strings.Fields(final.Message), " ")), 400)
		rec.Outcome = journal.OutcomeFailed
		if final.Upstream != nil && len(final.Upstream.Fields) > 0 {
			rec.Fields = map[string]string{}
			for k, v := range final.Upstream.Fields {
				rec.Fields[k] = trim(redact.Text(v), 200)
			}
		}
		switch final.Category {
		case apperr.CatUsage, apperr.CatNotFound, apperr.CatPrecondition, apperr.CatValidation:
			if final.Upstream == nil {
				rec.Outcome = journal.OutcomeRefused
			}
		}
	}
	return journal.Append(rec)
}

func upstreamIsEmpty(u journal.Upstream) bool {
	return u.PlayEditID == "" && len(u.VersionCodes) == 0 && u.Track == "" && u.ReleaseStatus == "" && u.RolloutFraction == nil &&
		u.ASCVersionID == "" && u.ASCBuildID == "" && u.BuildProcessing == "" && u.ReviewSubmissionID == "" && u.SubmissionState == ""
}
