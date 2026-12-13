package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/spf13/cobra"
)

// ageRatingResult is the result of `age-rating get` and `age-rating set`.
type ageRatingResult struct {
	App           string         `json:"app"`
	AppInfoID     string         `json:"app_info_id"`
	AppInfoState  string         `json:"app_info_state"`
	DeclarationID string         `json:"declaration_id"`
	Fields        map[string]any `json:"fields"`
	Unset         []string       `json:"unset"`          // unset and normally required
	UnsetOptional []string       `json:"unset_optional"` // unset but normally optional (regional/informational)
	Mode          string         `json:"mode,omitempty"` // dry-run | applied (set)
	Field         string         `json:"field,omitempty"`
	Previous      any            `json:"previous,omitempty"`
	Value         any            `json:"value,omitempty"`
	Applied       bool           `json:"applied"`
	Summary       string         `json:"summary,omitempty"`
}

const editableAppInfoState = "PREPARE_FOR_SUBMISSION"

// editableAgeRating finds the appInfo in PREPARE_FOR_SUBMISSION (never the live one).
func editableAgeRating(client *asc.Client, alias, ascID string) (asc.AppInfoRef, *asc.AgeRating, error) {
	infos, err := client.ListAppInfos(ascID)
	if err != nil {
		return asc.AppInfoRef{}, nil, err
	}
	var states []string
	for _, i := range infos {
		states = append(states, i.State)
		if i.State == editableAppInfoState {
			ar, err := client.AgeRatingDeclaration(i.ID)
			return i, ar, err
		}
	}
	sort.Strings(states)
	return asc.AppInfoRef{}, nil, apperr.Newf(apperr.CodeVersionNotEditable, "app %q has no appInfo in %s (states: %s); the age rating can only be edited while a version is being prepared: create the next version first", alias, editableAppInfoState, orDash(strings.Join(states, ", ")))
}

func newAgeRatingCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "age-rating", Short: "Read or set the age rating questionnaire of the editable App Store version"}
	cmd.AddCommand(newAgeRatingGet(), newAgeRatingSet())
	return cmd
}

func newAgeRatingGet() *cobra.Command {
	return &cobra.Command{
		Use:   "get <app>",
		Short: "Age rating fields of the appInfo in PREPARE_FOR_SUBMISSION, with unset fields listed",
		Long: `Reads the age rating declaration of the app's editable appInfo (state PREPARE_FOR_SUBMISSION;
the live appInfo is never read for editing). result.unset lists attributes with no value: Apple
refuses review submission while any is unset (ASC_AGE_RATING_INCOMPLETE). Read-only.`,
		Example: `  appctl age-rating get weekend-playbook -o json`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("age-rating get"); err != nil {
				return die(err)
			}
			alias, app, err := resolveAppRef(args[0])
			if err != nil {
				return die(err)
			}
			if err := requireASCID(app, alias); err != nil {
				return die(err)
			}
			setStore("apple")
			info, ar, err := editableAgeRating(newASCClient(), alias, app.ASCAppID)
			if err != nil {
				return die(err)
			}
			res := ageRatingResult{App: alias, AppInfoID: info.ID, AppInfoState: info.State, DeclarationID: ar.ID, Fields: ar.Attributes, Unset: ar.UnsetRequired(), UnsetOptional: diffStrings(ar.Unset(), ar.UnsetRequired())}
			if len(res.Unset) > 0 {
				warn("AGE_RATING_UNSET", "unset age-rating field(s): "+strings.Join(res.Unset, ", ")+"; set them with `appctl age-rating set`")
			}
			return render(res, func() {
				keys := make([]string, 0, len(ar.Attributes))
				for k := range ar.Attributes {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					v := "UNSET"
					if ar.Attributes[k] != nil {
						v = fmt.Sprint(ar.Attributes[k])
					}
					fmt.Printf("%-40s %s\n", k, v)
				}
			})
		},
	}
}

func parseAgeValue(s string) any {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true":
		return true
	case "false":
		return false
	}
	return strings.TrimSpace(s)
}

func newAgeRatingSet() *cobra.Command {
	var field, value string
	var yes, dryRun, force bool
	cmd := &cobra.Command{
		Use:   "set <app> --field NAME --value V",
		Short: "Set one age rating attribute on the editable appInfo (dry run unless --yes)",
		Long: `Sets ONE attribute of the age rating declaration (PATCH /v1/ageRatingDeclarations/{id}).
Guards: only the appInfo in PREPARE_FOR_SUBMISSION is touched (never the live one); the field must
exist in the declaration; an attribute that already has a value is NOT overwritten unless --force;
a dry run unless --yes. --value true/false become booleans, anything else is sent as text (e.g. NONE,
INFREQUENT_OR_MILD, FREQUENT_OR_INTENSE). Journaled.`,
		Example: `  appctl age-rating set weekend-playbook --field socialMedia --value false
  appctl age-rating set weekend-playbook --field socialMedia --value false --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("age-rating set"); err != nil {
				return die(err)
			}
			if field == "" || !cmd.Flags().Changed("value") {
				return apperr.Usage("--field and --value are required")
			}
			alias, app, err := resolveAppRef(args[0])
			if err != nil {
				return die(err)
			}
			if err := requireASCID(app, alias); err != nil {
				return die(err)
			}
			setStore("apple")
			setMode(attemptMode(yes, dryRun))
			client := newASCClient()
			info, ar, err := editableAgeRating(client, alias, app.ASCAppID)
			if err != nil {
				return die(err)
			}
			prev, known := ar.Attributes[field]
			if !known {
				keys := make([]string, 0, len(ar.Attributes))
				for k := range ar.Attributes {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				return apperr.Usage("unknown age-rating field %q (fields: %s)", field, strings.Join(keys, ", "))
			}
			if prev != nil && !force {
				return apperr.Newf(apperr.CodeASCStateError, "refused: age-rating field %s already has the value %v; pass --force to overwrite it (nothing was changed)", field, prev)
			}
			val := parseAgeValue(value)
			res := ageRatingResult{App: alias, AppInfoID: info.ID, AppInfoState: info.State, DeclarationID: ar.ID, Fields: ar.Attributes, Unset: ar.UnsetRequired(), UnsetOptional: diffStrings(ar.Unset(), ar.UnsetRequired()), Field: field, Previous: prev, Value: val, Mode: "dry-run"}
			if yes && !dryRun {
				if err := client.SetAgeRatingAttribute(ar.ID, field, val); err != nil {
					return die(err)
				}
				res.Mode, res.Applied = "applied", true
				res.Fields[field] = val
				res.Unset = ar.UnsetRequired()
				res.Summary = fmt.Sprintf("set %s=%v on appInfo %s (was %v)", field, val, info.ID, prev)
				setMode(envelope.ModeApplied)
				note("age-rating " + field + " set")
			} else {
				markNeedsYes(yes, dryRun)
				res.Summary = fmt.Sprintf("would set %s=%v on appInfo %s (currently %v); add --yes to apply", field, val, info.ID, prev)
				setMode(envelope.ModeDryRun)
			}
			return render(res, func() { fmt.Println(strings.ToUpper(res.Mode) + ": " + res.Summary) })
		},
	}
	cmd.Flags().StringVar(&field, "field", "", "Attribute name, e.g. socialMedia")
	cmd.Flags().StringVar(&value, "value", "", "Value: true|false or an enum text")
	cmd.Flags().BoolVar(&yes, "yes", false, "Really set it (default: dry run)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only report what would change")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite a value that is already set")
	return cmd
}
