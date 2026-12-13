package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// handExamples are the worked examples written by people: the command's own
// Example lines plus the helpSpec examples.
func handExamples(c *cobra.Command, path string) []helpEx {
	var out []helpEx
	for _, l := range strings.Split(c.Example, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			ex := helpEx{Cmd: l}
			if i := strings.Index(l, "   #"); i > 0 {
				ex.Cmd, ex.Note = strings.TrimSpace(l[:i]), strings.TrimSpace(l[i+4:])
			}
			ex.Fail = strings.Contains(strings.ToLower(ex.Note), "fail")
			out = append(out, ex)
		}
	}
	out = append(out, helpSpecs[path].Examples...)
	return out
}

func longOf(c *cobra.Command, path string) string {
	if c.Long != "" {
		return c.Long
	}
	return helpSpecs[path].Long
}

// renderHelp builds the long help of one command from the command tree, its
// capSpec, its helpSpec and the error catalog, so it cannot drift from the code.
func renderHelp(root, c *cobra.Command) string {
	path := pathOf(root, c)
	spec, hasSpec := capSpecs[path]
	hs := helpSpecs[path]
	var b strings.Builder
	title := "appctl " + path
	fmt.Fprintf(&b, "%s - %s\n\n", title, c.Short)
	if l := longOf(c, path); l != "" {
		b.WriteString(strings.TrimSpace(l) + "\n\n")
	}
	if hs.When != "" {
		fmt.Fprintf(&b, "WHEN TO USE\n  %s\n\n", hs.When)
	}
	if len(hs.Prereqs) > 0 {
		b.WriteString("PREREQUISITES\n")
		for _, p := range hs.Prereqs {
			fmt.Fprintf(&b, "  - %s\n", p)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "USAGE\n  %s\n", c.UseLine())
	if len(c.Commands()) > 0 {
		b.WriteString("\nSUBCOMMANDS\n")
		for _, s := range c.Commands() {
			if s.Hidden || s.Name() == "help" {
				continue
			}
			fmt.Fprintf(&b, "  %-18s %s\n", s.Name(), s.Short)
		}
	}
	if fl := flagLines(c); fl != "" {
		b.WriteString("\nFLAGS\n" + fl)
	}
	if c.Runnable() {
		codes := []int{0, 1, 2}
		if hasSpec {
			codes = spec.exitCodes()
		}
		b.WriteString("\nEXIT CODES\n")
		for _, e := range apperr.ExitCodes() {
			for _, k := range codes {
				if k == e.Code {
					fmt.Fprintf(&b, "  %d  %-12s %s\n", e.Code, e.Name, trim(e.Meaning, 110))
				}
			}
		}
		if hasSpec && spec.Result != nil {
			b.WriteString("\nJSON OUTPUT (-o json: one envelope on stdout; command data is `result`)\n")
			b.WriteString(shapeLines(reflect.TypeOf(spec.Result)))
		}
		b.WriteString("\nEXAMPLES\n")
		exs := handExamples(c, path)
		hasFail := false
		for _, e := range exs {
			if e.Fail {
				hasFail = true
			}
		}
		for _, e := range exs {
			mark := ""
			if e.Fail {
				mark = "  [FAILURE SCENARIO]"
			}
			if e.Note != "" {
				fmt.Fprintf(&b, "  %s\n      # %s%s\n", e.Cmd, e.Note, mark)
			} else {
				fmt.Fprintf(&b, "  %s%s\n", e.Cmd, mark)
			}
		}
		if len(exs) < 3 {
			fmt.Fprintf(&b, "  appctl %s %s -o json\n      # machine-readable envelope\n", path, argHint(c))
		}
		if !hasFail {
			fmt.Fprintf(&b, "  appctl %s --no-such-flag\n      # [FAILURE SCENARIO] fails USAGE_ERROR (exit 2); nothing was changed. Fix the flag; list them with: appctl %s --help\n", path, path)
		}
		b.WriteString("\nCOMMON ERRORS\n")
		seen := map[string]bool{}
		var codesList []string
		if hasSpec {
			codesList = append(codesList, spec.Errors...)
		}
		for k := range hs.Errors {
			codesList = append(codesList, k)
		}
		codesList = append(codesList, apperr.CodeUsageError)
		for _, code := range codesList {
			if seen[code] {
				continue
			}
			seen[code] = true
			e := apperr.Lookup(code)
			if e == nil {
				continue
			}
			fix := hs.Errors[code]
			if fix == "" && len(e.Fix) > 0 {
				fix = e.Fix[0]
			}
			fmt.Fprintf(&b, "  %-36s exit %d  %s\n      fix: %s\n", code, e.ExitCode, e.Summary, fix)
		}
		b.WriteString("  (every code: appctl errors; guide: appctl help troubleshooting-index)\n")
		b.WriteString("\nSIDE EFFECTS\n")
		switch {
		case len(hs.SideEffects) > 0:
			for _, s := range hs.SideEffects {
				fmt.Fprintf(&b, "  - %s\n", s)
			}
		case hasSpec && spec.Mutating:
			b.WriteString("  - Changes store state, but only with --yes; without it the command is a dry run.\n")
		case hasSpec && spec.NeedsYes:
			b.WriteString("  - Writes local files only, and only with --yes.\n")
		default:
			b.WriteString("  - None: read-only.\n")
		}
		b.WriteString("\nUNDO\n")
		switch {
		case hs.Undo != "":
			fmt.Fprintf(&b, "  %s\n", hs.Undo)
		case hasSpec && (spec.Mutating || spec.NeedsYes):
			b.WriteString("  See appctl help limitations and the journal (appctl journal) for what was done; per-store undo commands are in the related guides.\n")
		default:
			b.WriteString("  Nothing to undo.\n")
		}
		if hasSpec && spec.Note != "" {
			fmt.Fprintf(&b, "\nNOTES\n  %s\n", spec.Note)
		}
	}
	b.WriteString("\nSEE ALSO\n")
	see := append([]string{}, hs.See...)
	see = append(see, "appctl capabilities --command \""+path+"\"", "appctl help troubleshooting-index")
	for _, s := range see {
		fmt.Fprintf(&b, "  %s\n", s)
	}
	return b.String()
}

func argHint(c *cobra.Command) string {
	parts := strings.Fields(c.Use)
	if len(parts) > 1 {
		return strings.Join(parts[1:], " ")
	}
	return ""
}

func flagLines(c *cobra.Command) string {
	var b strings.Builder
	add := func(f *pflag.Flag) {
		fi := flagInfo(f)
		name := "--" + fi.Name
		if fi.Shorthand != "" {
			name = "-" + fi.Shorthand + ", " + name
		}
		def := ""
		if fi.Default != "" && fi.Default != "false" && fi.Default != "0" && fi.Default != "[]" {
			def = fmt.Sprintf(" (default %s)", fi.Default)
		}
		req := ""
		if fi.Required {
			req = " (required)"
		}
		fmt.Fprintf(&b, "  %-30s %-9s %s%s%s\n", name, fi.Type, fi.Description, def, req)
	}
	c.LocalFlags().VisitAll(add)
	return b.String()
}

func shapeLines(t reflect.Type) string {
	for t.Kind() == reflect.Ptr || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return fmt.Sprintf("  result: %s\n", t.Kind())
	}
	var b strings.Builder
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if f.Anonymous && name == "" {
				ft := f.Type
				for ft.Kind() == reflect.Ptr {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct {
					walk(ft)
					continue
				}
			}
			if name == "" {
				name = f.Name
			}
			opt := ""
			if strings.Contains(opts, "omitempty") {
				opt = " (optional)"
			}
			fmt.Fprintf(&b, "  result.%s: %s%s\n", name, typeName(f.Type), opt)
		}
	}
	walk(t)
	return b.String()
}

func typeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Ptr:
		return typeName(t.Elem())
	case reflect.Slice, reflect.Array:
		return "[" + typeName(t.Elem()) + "]"
	case reflect.Map:
		return "map"
	case reflect.Struct:
		return "object"
	case reflect.Interface:
		return "any"
	}
	return t.Kind().String()
}

// rootHelp is the top-level help: the cobra listing plus how to find the guides.
func rootHelp(root *cobra.Command) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(root.Long) + "\n\nGUIDES (appctl help <topic>)\n")
	for _, t := range topicList() {
		fmt.Fprintf(&b, "  %-22s %s\n", t.ID, t.Title)
	}
	b.WriteString("\nEvery command has long help: appctl <command> --help (or appctl help <command>).\nFull manual: appctl docs --all   Machine-readable: appctl docs --json   Agents: appctl capabilities -o json\n\nCOMMANDS\n")
	for _, c := range root.Commands() {
		if c.Hidden || c.Name() == "help" || c.Name() == "completion" {
			continue
		}
		fmt.Fprintf(&b, "  %-14s %s\n", c.Name(), c.Short)
	}
	b.WriteString("\nGLOBAL FLAGS\n" + strings.TrimRight(root.PersistentFlags().FlagUsages(), "\n") + "\n")
	return b.String()
}

type helpTopicResult struct {
	Topic string `json:"topic"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

type helpCmdResult struct {
	Command string `json:"command"`
	Help    string `json:"help"`
}

func newHelpCmd(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use: "help [topic|command...]", Aliases: []string{"guide"}, Short: "Guides and long help: appctl help release-ios, appctl help <command>",
		Long: "Without arguments lists every guide topic and command. With a topic id prints that guide (release-android, release-ios, release-both, signing-ios, signing-android, keystores, versioning, age-rating, reviews, history, diagnose, errors, journal, resume, human-steps, new-app-onboarding, fleet-rollout, troubleshooting-index, limitations, coverage, frictions). With a command path prints its long help. -o json returns the text in result.",
		Example: `  appctl help
  appctl help release-both
  appctl help sign ios`,
		DisableFlagParsing: false,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				txt := rootHelp(root)
				return render(helpCmdResult{Command: "", Help: txt}, func() { fmt.Print(txt) })
			}
			if len(args) == 1 {
				if t, ok := helpTopics[args[0]]; ok {
					body := t.Body()
					return render(helpTopicResult{Topic: t.ID, Title: t.Title, Body: body}, func() { fmt.Printf("%s\n\n%s", strings.ToUpper(t.Title), body) })
				}
			}
			c, _, err := root.Find(args)
			if err != nil || c == root {
				var ids []string
				for _, t := range topicList() {
					ids = append(ids, t.ID)
				}
				return die(apperr.Newf(apperr.CodePlaybookNotFound, "no guide or command %q (guides: %s)", strings.Join(args, " "), strings.Join(ids, ", ")))
			}
			txt := renderHelp(root, c)
			return render(helpCmdResult{Command: pathOf(root, c), Help: txt}, func() { fmt.Print(txt) })
		},
	}
}

// installHelp routes --help of every command through renderHelp.
func installHelp(root *cobra.Command) {
	root.AddCommand(newHelpCmd(root))
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		if c == root {
			fmt.Fprint(c.OutOrStdout(), rootHelp(root))
			return
		}
		fmt.Fprint(c.OutOrStdout(), renderHelp(root, c))
	})
}

// ── manual ──

func buildManual(root *cobra.Command) string {
	var b strings.Builder
	b.WriteString("# appctl manual\n\nGenerated by `appctl docs --all`; do not edit by hand (a test fails when it is stale: regenerate with `go test ./cli/cmd -run TestManualIsCurrent -update`).\n\n")
	b.WriteString("## Contents\n\n- Guides\n- Commands\n- Error catalog\n- Release coverage matrix\n- Known frictions\n\n")
	b.WriteString("## Guides\n\n")
	for _, t := range topicList() {
		if t.ID == "coverage" || t.ID == "frictions" || t.ID == "errors" || t.ID == "troubleshooting-index" {
			continue
		}
		fmt.Fprintf(&b, "### %s (`appctl help %s`)\n\n```text\n%s```\n\n", t.Title, t.ID, ensureNL(t.Body()))
	}
	b.WriteString("### Symptom to command (`appctl help troubleshooting-index`)\n\n```text\n" + ensureNL(helpTopics["troubleshooting-index"].Body()) + "```\n\n")
	b.WriteString("## Commands\n\n")
	for _, c := range treeCommands(root) {
		fmt.Fprintf(&b, "### appctl %s\n\n```text\n%s```\n\n", pathOf(root, c), ensureNL(renderHelp(root, c)))
	}
	b.WriteString("## Error catalog\n\nExit codes: 0 ok, 1 failure, 2 usage, 3 not found, 4 auth, 5 precondition/human step, 6 upstream (retry), 7 partial.\n\n")
	for _, e := range apperr.Catalog() {
		fmt.Fprintf(&b, "### %s\n\n- Exit code: %d (%s)\n- Meaning: %s\n- Cause: %s\n- How to confirm:\n", e.Code, e.ExitCode, e.Category, e.Summary, e.Cause)
		for _, s := range e.Confirm {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
		b.WriteString("- Fix:\n")
		for _, s := range e.Fix {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Release coverage matrix\n\n" + strings.SplitN(coverageMarkdown(), "\n\n", 2)[1] + "\n")
	b.WriteString("## Known frictions\n\n" + strings.SplitN(frictionsMarkdown(), "\n\n", 3)[2] + "\n")
	return b.String()
}

func ensureNL(s string) string {
	if !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}

type docsJSON struct {
	Topics   []helpTopicResult `json:"topics"`
	Commands []helpCmdResult   `json:"commands"`
	Errors   []*apperr.Entry   `json:"errors"`
	Coverage []covRow          `json:"coverage"`
}

func newDocsCmd() *cobra.Command {
	var all, asJSON, coverage, frictionsF bool
	var out string
	cmd := &cobra.Command{
		Use: "docs", Short: "The full manual (markdown), or a machine-readable dump of all help", Args: cobra.NoArgs,
		Long: `Prints documentation generated from the live command tree, capability specs and error catalog (so it cannot drift):
  --all        the whole manual as markdown (guides, every command's long help, the error catalog, the coverage matrix, the known frictions)
  --json       every guide, every command's help text, the error catalog and the coverage matrix as one JSON document
  --coverage   docs/RELEASE-COVERAGE.md content (manual step -> appctl command -> test)
  --frictions  docs/KNOWN-FRICTIONS.md content
  --out FILE   write instead of printing
docs/MANUAL.md, docs/RELEASE-COVERAGE.md and docs/KNOWN-FRICTIONS.md in the repo are these outputs; tests fail when they are stale.`,
		Example: `  appctl docs --all > MANUAL.md
  appctl docs --json | jq '.topics[].topic'
  appctl docs --coverage --out docs/RELEASE-COVERAGE.md`,
		RunE: func(cmd *cobra.Command, args []string) error {
			root := cmd.Root()
			var text string
			switch {
			case asJSON:
				d := docsJSON{Errors: apperr.Catalog(), Coverage: coverageMatrix}
				for _, t := range topicList() {
					d.Topics = append(d.Topics, helpTopicResult{Topic: t.ID, Title: t.Title, Body: t.Body()})
				}
				for _, c := range treeCommands(root) {
					d.Commands = append(d.Commands, helpCmdResult{Command: pathOf(root, c), Help: renderHelp(root, c)})
				}
				raw, _ := json.MarshalIndent(d, "", "  ")
				if out != "" {
					return die(os.WriteFile(out, raw, 0o644))
				}
				return render(d, func() { fmt.Println(string(raw)) })
			case coverage:
				text = coverageMarkdown()
			case frictionsF:
				text = frictionsMarkdown()
			case all:
				text = buildManual(root)
			default:
				var ids []string
				for _, t := range topicList() {
					ids = append(ids, t.ID)
				}
				sort.Strings(ids)
				text = "Use --all (manual), --json, --coverage or --frictions. Guides: " + strings.Join(ids, ", ") + "\n"
			}
			if out != "" {
				return die(os.WriteFile(out, []byte(text), 0o644))
			}
			return render(map[string]string{"markdown": text}, func() { fmt.Print(text) })
		},
	}
	f := cmd.Flags()
	f.BoolVar(&all, "all", false, "Print the full markdown manual")
	f.BoolVar(&asJSON, "json", false, "Print all docs as one JSON document")
	f.BoolVar(&coverage, "coverage", false, "Print the release coverage matrix (markdown)")
	f.BoolVar(&frictionsF, "frictions", false, "Print the known-frictions table (markdown)")
	f.StringVar(&out, "out", "", "Write to this file instead of stdout")
	return cmd
}

func init() {
	regSpec("docs", capSpec{Modes: mRead, Result: map[string]string{}, Note: "Generated from the command tree; no network."})
	regSpec("onboard-placeholder-never-used", capSpec{})
	delete(capSpecs, "onboard-placeholder-never-used")
	regHelp("docs", helpSpec{When: "You want the whole manual in one document, or all help as JSON for an agent.",
		Examples: []helpEx{{Cmd: "appctl docs --all --out docs/MANUAL.md"}, {Cmd: "appctl docs --json -o json"}, {Cmd: "appctl docs", Note: "without a flag it only lists what to pass", Fail: false}},
		See:      []string{"help", "capabilities"}})
}
