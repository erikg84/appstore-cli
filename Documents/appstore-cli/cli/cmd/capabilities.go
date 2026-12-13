package cmd

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type capFlag struct {
	Name        string `json:"name"`
	Shorthand   string `json:"shorthand,omitempty"`
	Type        string `json:"type"`
	Default     string `json:"default"`
	Required    bool   `json:"required"`
	Description string `json:"description"`
}

type capCommand struct {
	Path           string         `json:"path"`
	Usage          string         `json:"usage"`
	Purpose        string         `json:"purpose"`
	Runnable       bool           `json:"runnable"`
	Aliases        []string       `json:"aliases,omitempty"`
	Flags          []capFlag      `json:"flags"`
	RequiredFlags  []string       `json:"required_flags,omitempty"`
	ReadOnly       bool           `json:"read_only"`
	Mutating       bool           `json:"mutating"`
	NeedsYes       bool           `json:"needs_yes"`
	Journaled      bool           `json:"journaled"`
	SupportsServer bool           `json:"supports_server"`
	CallsStores    bool           `json:"calls_stores"`
	Modes          []string       `json:"modes,omitempty"`
	Preconditions  []string       `json:"preconditions,omitempty"`
	Guards         []string       `json:"guards,omitempty"`
	ExitCodes      []int          `json:"exit_codes"`
	ResultSchema   any            `json:"result_schema,omitempty"`
	DetailsSchemas map[string]any `json:"result_details_schemas,omitempty"`
	RelatedErrors  []string       `json:"related_error_codes,omitempty"`
	Examples       []string       `json:"examples,omitempty"`
	Note           string         `json:"note,omitempty"`
}

type capabilitiesResult struct {
	Tool        string            `json:"tool"`
	Version     string            `json:"version"`
	Contract    map[string]any    `json:"contract"`
	ExitCodes   []apperr.ExitInfo `json:"exit_codes"`
	GlobalFlags []capFlag         `json:"global_flags"`
	Commands    []capCommand      `json:"commands"`
	Playbooks   []playbook        `json:"playbooks"`
	ErrorCodes  []string          `json:"error_codes"`
	// Limitations are permanent facts an agent must not retry around.
	Limitations []string          `json:"limitations"`
	Journal     map[string]string `json:"journal"`
}

func newCapabilitiesCmd() *cobra.Command {
	var cmdFilter, playbookID string
	cmd := &cobra.Command{
		Use:     "capabilities",
		Aliases: []string{"agent-guide"},
		Short:   "Machine-readable catalog of every command, guard, exit code and scenario playbook (for AI agents)",
		Long: `Prints everything an agent needs to drive appctl without guessing:

  contract      the envelope shape, modes, verdicts
  exit_codes    0..7 and what to do about each
  commands[]    path, purpose, flags (type/default/required), read-only vs mutating,
                needs_yes, preconditions and guards, exit codes, result schema,
                related error codes
  playbooks[]   ordered, exact-command recipes: release android, release ios,
                check what is live, troubleshoot a failed upload, rejected app,
                wrong signing key, locked keychain, rollback/halt a rollout
  error_codes   every catalog code (details: appctl errors CODE)

The command list is generated from the live command tree, so it cannot drift;
a test fails if a command lacks a catalog entry. --command "<path>" and
--playbook <id> narrow the output. Read-only, no network. Alias: agent-guide.`,
		Example: `  appctl capabilities -o json
  appctl capabilities --command "rollout halt" -o json
  appctl capabilities --playbook wrong-signing-key`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			res := buildCapabilities(cmd.Root())
			if cmdFilter != "" {
				want := strings.TrimSpace(strings.TrimPrefix(cmdFilter, "appctl "))
				var keep []capCommand
				for _, c := range res.Commands {
					if c.Path == want {
						keep = append(keep, c)
					}
				}
				if len(keep) == 0 {
					return apperr.Newf(apperr.CodePlaybookNotFound, "unknown command path %q (see `appctl capabilities` for the paths)", cmdFilter)
				}
				res.Commands = keep
			}
			if playbookID != "" {
				var keep []playbook
				for _, p := range res.Playbooks {
					if p.ID == playbookID {
						keep = append(keep, p)
					}
				}
				if len(keep) == 0 {
					ids := make([]string, 0, len(playbooks))
					for _, p := range playbooks {
						ids = append(ids, p.ID)
					}
					return apperr.Newf(apperr.CodePlaybookNotFound, "unknown playbook %q (available: %s)", playbookID, strings.Join(ids, ", "))
				}
				res.Playbooks = keep
				if cmdFilter == "" {
					res.Commands = nil
				}
			}
			return render(res, func() { printCapabilities(res) })
		},
	}
	cmd.Flags().StringVar(&cmdFilter, "command", "", `Only this command path, e.g. "upload" or "rollout halt"`)
	cmd.Flags().StringVar(&playbookID, "playbook", "", "Only this scenario playbook (id from the playbooks list)")
	return cmd
}

// treeCommands walks the command tree (excluding help/completion builtins).
func treeCommands(root *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.Hidden || sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			out = append(out, sub)
			walk(sub)
		}
	}
	walk(root)
	sort.Slice(out, func(i, j int) bool { return pathOf(root, out[i]) < pathOf(root, out[j]) })
	return out
}

func pathOf(root, c *cobra.Command) string {
	return strings.TrimSpace(strings.TrimPrefix(c.CommandPath(), root.Name()))
}

func flagInfo(f *pflag.Flag) capFlag {
	req := false
	if v, ok := f.Annotations[cobra.BashCompOneRequiredFlag]; ok && len(v) > 0 && v[0] == "true" {
		req = true
	}
	return capFlag{Name: f.Name, Shorthand: f.Shorthand, Type: f.Value.Type(), Default: f.DefValue, Required: req, Description: f.Usage}
}

func buildCapabilities(root *cobra.Command) capabilitiesResult {
	res := capabilitiesResult{
		Tool:    "appctl",
		Version: appctlVersion(),
		Contract: map[string]any{
			"schema_version": envelope.SchemaVersion,
			"how_to_use":     "Run commands with -o json. stdout carries exactly one JSON object; read verdict first, then error.code / error.next_actions on failure. The process exit code mirrors error.category (see exit_codes).",
			"envelope_fields": map[string]string{
				"verdict":  "pass | warn | fail",
				"command":  "command path, e.g. \"rollout halt\"",
				"mode":     "read | dry-run | validate | applied (what the command did or, on failure, attempted)",
				"result":   "command-specific payload (schema per command below); present on success and on some failures (partial data)",
				"warnings": "[{code,message}] non-fatal observations; any warning makes the verdict warn",
				"error":    "only on failure: {code,category,message,hint,retryable,next_actions[{command,why}],upstream{store,http_status,api_codes,detail,fields},exit_code}",
				"meta":     "{appctl_version,run_id,started_at,duration_ms,host,store_calls}",
			},
			"modes": map[string]string{
				"read":     "only reads from stores",
				"dry-run":  "planned or locally checked only; nothing was sent that changes state",
				"validate": "validated with the store and discarded (Play edit deleted / Apple validate-only); nothing is live",
				"applied":  "changed state at a store",
			},
			"mutation_policy": "Mutating commands never change a store without --yes. Add --strict to turn 'dry run because --yes is missing' into exit 5 REFUSED_NEEDS_YES.",
			"idempotency":     "Re-running a dry-run or validate is always safe. Re-running an applied command is not idempotent: check `appctl journal` and `appctl release status` first.",
		},
		ExitCodes:   apperr.ExitCodes(),
		Playbooks:   playbooks,
		ErrorCodes:  apperr.Codes(),
		Limitations: []string{resolutionCenterNote},
		Journal: map[string]string{
			"path":   "$APPCTL_HOME/journal.jsonl (default ~/.local/state/appctl/journal.jsonl)",
			"format": "JSON Lines, append-only, dir 0700 file 0600, rotated at 10 MiB",
			"query":  "appctl journal [--app A] [--since 7d] [--store S] [--command C] [--outcome ok|refused|failed] [--limit N] -o json",
			"export": "appctl journal export > journal.jsonl",
		},
	}
	root.PersistentFlags().VisitAll(func(f *pflag.Flag) { res.GlobalFlags = append(res.GlobalFlags, flagInfo(f)) })
	for _, c := range treeCommands(root) {
		path := pathOf(root, c)
		spec, hasSpec := capSpecs[path]
		cc := capCommand{
			Path: path, Usage: c.UseLine(), Purpose: c.Short, Runnable: c.Runnable(), Aliases: c.Aliases,
			Flags: []capFlag{}, Mutating: spec.Mutating, NeedsYes: spec.NeedsYes, Journaled: spec.Journal,
			SupportsServer: spec.Server, CallsStores: spec.Net, Modes: spec.Modes, Preconditions: spec.Preconditions, Guards: spec.Guards,
			RelatedErrors: spec.Errors, Note: spec.Note,
		}
		if c.Example != "" {
			for _, line := range strings.Split(c.Example, "\n") {
				if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
					cc.Examples = append(cc.Examples, line)
				}
			}
		}
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			fi := flagInfo(f)
			cc.Flags = append(cc.Flags, fi)
			if fi.Required {
				cc.RequiredFlags = append(cc.RequiredFlags, fi.Name)
			}
		})
		for _, r := range spec.Required {
			if !contains(cc.RequiredFlags, r) {
				cc.RequiredFlags = append(cc.RequiredFlags, r)
			}
		}
		cc.ReadOnly = !spec.Mutating
		if cc.Runnable && hasSpec {
			cc.ExitCodes = spec.exitCodes()
			if spec.Result != nil {
				cc.ResultSchema = schemaOf(reflect.TypeOf(spec.Result), 0)
			}
			if len(spec.Details) > 0 {
				cc.DetailsSchemas = map[string]any{}
				for k, v := range spec.Details {
					cc.DetailsSchemas[k] = schemaOf(reflect.TypeOf(v), 0)
				}
			}
		} else {
			cc.ExitCodes = []int{0, 1, 2}
		}
		res.Commands = append(res.Commands, cc)
	}
	return res
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// schemaOf derives a small JSON-schema-like description from a Go type, so the
// documented result shape is the real struct and cannot drift.
func schemaOf(t reflect.Type, depth int) any {
	if depth > 6 {
		return map[string]any{"type": "object"}
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem(), depth+1)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem(), depth+1)}
	case reflect.Interface:
		return map[string]any{"description": "varies (see result_details_schemas)"}
	case reflect.Struct:
		props := map[string]any{}
		var optional []string
		var collect func(t reflect.Type)
		collect = func(t reflect.Type) {
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				if !f.IsExported() {
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, opts, _ := strings.Cut(tag, ",")
				if f.Anonymous && name == "" {
					ft := f.Type
					for ft.Kind() == reflect.Ptr {
						ft = ft.Elem()
					}
					if ft.Kind() == reflect.Struct {
						collect(ft)
						continue
					}
				}
				if name == "" {
					name = f.Name
				}
				props[name] = schemaOf(f.Type, depth+1)
				if strings.Contains(opts, "omitempty") {
					optional = append(optional, name)
				}
			}
		}
		collect(t)
		sort.Strings(optional)
		out := map[string]any{"type": "object", "properties": props}
		if len(optional) > 0 {
			out["optional"] = optional
		}
		return out
	}
	return map[string]any{"type": t.Kind().String()}
}

func printCapabilities(res capabilitiesResult) {
	if len(res.Commands) == 0 && len(res.Playbooks) == 1 {
		printPlaybook(res.Playbooks[0])
		return
	}
	fmt.Printf("appctl %s - machine-readable catalog (use -o json for full detail)\n\n", res.Version)
	fmt.Println("Exit codes:")
	for _, e := range res.ExitCodes {
		fmt.Printf("  %d  %-12s %s\n", e.Code, e.Name, e.Meaning)
	}
	fmt.Println("\nCommands:")
	for _, c := range res.Commands {
		kind := "read-only"
		if c.Mutating {
			kind = "MUTATING (needs --yes)"
		}
		fmt.Printf("  %-26s %-24s %s\n", c.Path, kind, c.Purpose)
		if len(res.Commands) == 1 {
			for _, f := range c.Flags {
				req := ""
				if f.Required {
					req = " (required)"
				}
				fmt.Printf("      --%-18s %-9s default %-10q %s%s\n", f.Name, f.Type, f.Default, f.Description, req)
			}
			for _, g := range c.Guards {
				fmt.Printf("      guard: %s\n", g)
			}
			for _, p := range c.Preconditions {
				fmt.Printf("      precondition: %s\n", p)
			}
			fmt.Printf("      exit codes: %v   related errors: %s\n", c.ExitCodes, strings.Join(c.RelatedErrors, ", "))
		}
	}
	if len(res.Playbooks) > 0 {
		fmt.Println("\nPlaybooks (appctl capabilities --playbook ID):")
		for _, p := range res.Playbooks {
			fmt.Printf("  %-24s %s\n", p.ID, p.Title)
		}
	}
}

func printPlaybook(p playbook) {
	fmt.Printf("%s: %s\nWhen: %s\n\n", p.ID, p.Title, p.When)
	for _, s := range p.Steps {
		who := ""
		if s.Human {
			who = " [HUMAN]"
		}
		fmt.Printf("%2d.%s %s\n", s.N, who, s.Purpose)
		if s.Command != "" {
			fmt.Printf("      $ %s\n", s.Command)
		}
		if s.Expect != "" {
			fmt.Printf("      expect: %s\n", s.Expect)
		}
		if s.OnFailure != "" {
			fmt.Printf("      on failure: %s\n", s.OnFailure)
		}
	}
}
