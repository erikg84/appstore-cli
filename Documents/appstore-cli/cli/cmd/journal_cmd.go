package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

type journalExportResult struct {
	Path    string `json:"path"`
	Count   int    `json:"count"`
	Written string `json:"written_to,omitempty"`
	// Records holds the exported lines when -o json and no --out file is used.
	Records []journal.Record `json:"records,omitempty"`
}

func newJournalCmd() *cobra.Command {
	var f journal.Filter
	var since, until string
	var store string
	cmd := &cobra.Command{
		Use:   "journal",
		Short: "What was published, tried or failed (append-only history of mutating commands)",
		Long: `Query the publish journal: one record for every upload, promote, rollout, submit,
versions delete and builds wait invocation (including dry runs, refusals and failures).

Location: $APPCTL_HOME/journal.jsonl (default ~/.local/state/appctl/journal.jsonl),
JSON Lines, directory 0700, file 0600, rotated at 10 MiB (journal.jsonl.1..5 are
read too). Records never contain secrets: arguments are redacted, file paths are
reduced to base names, free-text flags are recorded by length only.

Each record: run_id, ts, host, os_user, appctl_version, command, args, app, store,
mode, outcome (ok|refused|failed), error_code, error_message, upstream (play edit
id, version codes, track, ASC version/build/submission ids and state), artifact
(name, sha256, size, version name/code, build version), duration_ms, store_calls.
Newest first. Read-only.`,
		Example: `  appctl journal --app venus --limit 10
  appctl journal --outcome failed --since 7d -o json
  appctl journal --store google --command upload
  appctl journal export > journal-backup.jsonl`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cs, serr := parseStore(store)
			if serr != nil {
				return die(serr)
			}
			if cs == "all" {
				cs = ""
			}
			f.Store = cs
			if since != "" {
				t, err := journal.ParseSince(since, time.Now())
				if err != nil {
					return apperr.Usage("%s", err.Error())
				}
				f.Since = t
			}
			if until != "" {
				t, err := journal.ParseSince(until, time.Now())
				if err != nil {
					return apperr.Usage("%s", strings.Replace(err.Error(), "--since", "--until", 1))
				}
				f.Until = t
			}
			res, err := journal.Query(f)
			if err != nil {
				return apperr.Wrap(apperr.CodeJournalUnavailable, fmt.Errorf("journal: %w", err))
			}
			if res.Skipped > 0 {
				warn("JOURNAL_LINES_SKIPPED", fmt.Sprintf("%d unparseable journal line(s) were skipped", res.Skipped))
			}
			return render(res, func() {
				if !noHeader {
					fmt.Printf("%-25s %-16s %-14s %-8s %-9s %-8s %-9s %s\n", "TIME (UTC)", "COMMAND", "APP", "STORE", "MODE", "OUTCOME", "DURATION", "ERROR CODE")
				}
				for _, r := range res.Records {
					fmt.Printf("%-25s %-16s %-14s %-8s %-9s %-8s %-9s %s\n", trim(r.TS, 25), trim(r.Command, 16), trim(r.App, 14), r.Store, r.Mode, r.Outcome,
						fmt.Sprintf("%dms", r.DurationMS), r.ErrorCode)
				}
				if res.Total > len(res.Records) {
					fmt.Printf("(%d of %d matching records shown; raise --limit)\n", len(res.Records), res.Total)
				}
				if res.Total == 0 {
					fmt.Printf("No journal records (%s).\n", res.Path)
				}
			})
		},
	}
	cmd.Flags().StringVar(&f.App, "app", "", "Only this app alias")
	cmd.Flags().StringVar(&since, "since", "", "Only records newer than this: 24h, 7d, 2w, 2026-12-01 or RFC3339")
	cmd.Flags().StringVar(&until, "until", "", "Only records older than this (same formats as --since)")
	cmd.Flags().StringVar(&store, "store", "", "Only this store: apple|ios or google|android|play (all|both = no filter)")
	cmd.Flags().StringVar(&f.Command, "command", "", "Only this command, e.g. upload, \"rollout halt\", submit")
	cmd.Flags().StringVar(&f.Outcome, "outcome", "", "Only this outcome: ok|refused|failed")
	cmd.Flags().StringVar(&f.ErrorCode, "error-code", "", "Only records with this error code")
	cmd.Flags().IntVar(&f.Limit, "limit", 50, "Maximum records to return (0 = all)")

	var out string
	export := &cobra.Command{
		Use:   "export",
		Short: "Export the whole journal as JSON Lines (for ingestion elsewhere)",
		Long: `Writes every journal record, oldest first, as JSON Lines to stdout (or to --out FILE,
mode 0600). With -o json the envelope's result carries the path and count (and the
records when no --out is given) instead of raw lines.`,
		Example: `  appctl journal export > journal.jsonl
  appctl journal export --out /tmp/journal.jsonl -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			res := journalExportResult{Path: journal.Path()}
			var w io.Writer = os.Stdout
			var file *os.File
			if out != "" {
				fh, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
				if err != nil {
					return apperr.Wrap(apperr.CodeJournalUnavailable, fmt.Errorf("journal: %w", err))
				}
				defer fh.Close()
				file, w = fh, fh
				res.Written = out
			}
			if outputFormat == "json" && file == nil {
				all, err := journal.Query(journal.Filter{})
				if err != nil {
					return apperr.Wrap(apperr.CodeJournalUnavailable, fmt.Errorf("journal: %w", err))
				}
				for i, j := 0, len(all.Records)-1; i < j; i, j = i+1, j-1 { // oldest first
					all.Records[i], all.Records[j] = all.Records[j], all.Records[i]
				}
				res.Records, res.Count = all.Records, len(all.Records)
				return render(res, func() {})
			}
			if outputFormat == "json" {
				w = file
			}
			n, err := journal.Export(w)
			if err != nil {
				return apperr.Wrap(apperr.CodeJournalUnavailable, fmt.Errorf("journal: %w", err))
			}
			res.Count = n
			cur.result, cur.hasResult = res, true
			if outputFormat != "json" && file != nil {
				fmt.Fprintf(os.Stderr, "exported %d record(s) to %s\n", n, strings.TrimSpace(out))
			}
			return nil
		},
	}
	export.Flags().StringVar(&out, "out", "", "Write to this file instead of stdout")
	cmd.AddCommand(export)
	return cmd
}
