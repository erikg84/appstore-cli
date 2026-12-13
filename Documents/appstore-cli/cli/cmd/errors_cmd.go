package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/spf13/cobra"
)

// errorsListResult is the result of `appctl errors` (no code).
type errorsListResult struct {
	Count    int               `json:"count"`
	ExitCode []apperr.ExitInfo `json:"exit_codes"`
	Errors   []*apperr.Entry   `json:"errors"`
}

// errorsMatchResult is the result of `appctl errors --match`.
type errorsMatchResult struct {
	Query   string            `json:"query"`
	Best    *apperr.Entry     `json:"best"`
	Detail  string            `json:"detail,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
	Matches []matchSummary    `json:"matches"`
}

type matchSummary struct {
	Rank     int    `json:"rank"`
	Code     string `json:"code"`
	Category string `json:"category"`
	Summary  string `json:"summary"`
}

func newErrorsCmd() *cobra.Command {
	var match string
	cmd := &cobra.Command{
		Use:   "errors [CODE]",
		Short: "Error catalog: causes, confirmation steps and fixes for every appctl error code",
		Long: `Prints appctl's error catalog.

  appctl errors                       every code (code, category, exit, retryable, summary)
  appctl errors PLAY_WRONG_SIGNING_KEY  one code in full: cause, how to confirm, fix steps,
                                      next actions, retryable, an example of the upstream text
  appctl errors --match "<text>"      the best catalog entry for pasted error text (use - to
                                      read the text from stdin); extracted details such as
                                      the two SHA1 fingerprints of a wrong-key error are
                                      returned in fields

Codes are stable and never reused. Every failing appctl command already
includes its code, hint and next_actions in error{}; this command gives the
long form. Read-only, no network.`,
		Example: `  appctl errors
  appctl errors ASC_STATE_ERROR_VERSION_NOT_DELETABLE -o json
  appctl errors --match "signed with the wrong key. Found: SHA1: AA:.. expected: SHA1: BB:.."`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if match != "" && len(args) > 0 {
				return apperr.Usage("use either a CODE argument or --match, not both")
			}
			switch {
			case match != "":
				return runErrorsMatch(match)
			case len(args) == 1:
				entry := apperr.Lookup(args[0])
				if entry == nil {
					return apperr.Newf(apperr.CodeErrorCodeNotFound, "unknown error code %q (run `appctl errors` for the list)", args[0])
				}
				return render(entry, func() { printEntry(os.Stdout, entry) })
			}
			list := errorsListResult{Count: len(apperr.Catalog()), ExitCode: apperr.ExitCodes(), Errors: apperr.Catalog()}
			return render(list, func() {
				if !noHeader {
					fmt.Printf("%-44s %-13s %-5s %-5s %s\n", "CODE", "CATEGORY", "EXIT", "RETRY", "SUMMARY")
				}
				for _, e := range list.Errors {
					fmt.Printf("%-44s %-13s %-5d %-5t %s\n", e.Code, e.Category, e.ExitCode, e.Retryable, trim(e.Summary, 80))
				}
			})
		},
	}
	cmd.Flags().StringVar(&match, "match", "", "Pasted error text to match against the catalog (- reads stdin)")
	return cmd
}

func runErrorsMatch(text string) error {
	if text == "-" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		text = string(raw)
	}
	res := errorsMatchResult{Query: trim(strings.TrimSpace(text), 500), Matches: []matchSummary{}}
	matches := apperr.Match(text)
	for _, m := range matches {
		res.Matches = append(res.Matches, matchSummary{Rank: m.Position, Code: m.Entry.Code, Category: string(m.Entry.Category), Summary: m.Entry.Summary})
	}
	if len(matches) > 0 {
		res.Best, res.Detail, res.Fields = matches[0].Entry, matches[0].Detail, matches[0].Fields
	} else {
		warn("NO_CATALOG_MATCH", "no catalog entry matches this text; treat it as UNKNOWN_ERROR and read it verbatim")
	}
	return render(res, func() {
		if res.Best == nil {
			fmt.Println("No catalog entry matches that text (UNKNOWN_ERROR).")
			return
		}
		printEntry(os.Stdout, res.Best)
		if res.Detail != "" {
			fmt.Printf("\nExtracted: %s\n", res.Detail)
		}
		if len(res.Matches) > 1 {
			fmt.Println("\nOther possible matches:")
			for _, m := range res.Matches[1:] {
				fmt.Printf("  %s  %s\n", m.Code, m.Summary)
			}
		}
	})
}

func printEntry(w io.Writer, e *apperr.Entry) {
	retry := "no"
	if e.Retryable {
		retry = "yes (safe to retry with backoff)"
	}
	fmt.Fprintf(w, "%s\n  category: %s (exit %d)   retryable: %s\n  %s\n\nCause\n  %s\n\nHow to confirm\n", e.Code, e.Category, e.ExitCode, retry, e.Summary, e.Cause)
	for _, c := range e.Confirm {
		fmt.Fprintf(w, "  - %s\n", c)
	}
	fmt.Fprintln(w, "\nFix")
	for i, f := range e.Fix {
		fmt.Fprintf(w, "  %d. %s\n", i+1, f)
	}
	fmt.Fprintln(w, "\nNext actions")
	for _, a := range e.NextActions {
		fmt.Fprintf(w, "  %s\n      %s\n", a.Command, a.Why)
	}
	if e.Example != "" {
		fmt.Fprintf(w, "\nExample upstream text\n  %s\n", e.Example)
	}
}
