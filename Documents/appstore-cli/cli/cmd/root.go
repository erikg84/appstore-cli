package cmd

import (
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/spf13/cobra"
)

var (
	serverAddr   string
	outputFormat string
	noHeader     bool
	strictMode   bool
)

var rootCmd = newRootCmd()

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:     "appctl",
		Version: buildID(),
		Short:   "Unified CLI for App Store Connect and Google Play Console",
		Long: `appctl lets you query and manage your iOS and Android apps from a single tool.

It connects directly to:
  • Apple App Store Connect REST API  (JWT/ES256 auth)
  • Google Play Developer API         (OAuth2 service account)
  • Google Play Reporting API         (dynamic app discovery)
  • Google Cloud Storage pubsite bucket (earnings, sales, stats CSVs)

Credentials are loaded from environment variables (see below) with sensible
defaults for this machine. You can also proxy all calls through a running
appctl-server with --server.

Environment variables:
  ASC_KEY_FILE             Path to primary .p8 key     (default: ~/Downloads/AuthKey_746FSCD2PK.p8)
  ASC_KEY_ID               Primary App Store key ID     (default: 746FSCD2PK)
  ASC_ISSUER_ID            App Store Connect issuer ID  (default: e68d90fb-c9b8-41dd-ad08-947afe7459ae)
  ASC_ANALYTICS_KEY_FILE   Optional analytics-only key  (default: ~/Downloads/AuthKey_79PWD5WB3S.p8)
  ASC_ANALYTICS_KEY_ID     Optional analytics key ID    (default: 79PWD5WB3S)
  ASC_ANALYTICS_ISSUER_ID  Optional analytics issuer    (default: ASC_ISSUER_ID)
  PLAY_KEY_FILE            Path to service account JSON (default: ~/Downloads/play-service-account.json)
  APPCTL_HOME              State directory for the publish journal (default: ~/.local/state/appctl)

Using appctl as an AI agent:
  appctl -o json <cmd>     One JSON envelope on stdout (schema_version "2"): verdict, command,
                           mode, result, warnings, error{code,hint,next_actions,...}, meta.
  Exit codes               0 ok | 1 failure | 2 usage | 3 not found | 4 auth/permission |
                           5 precondition refused | 6 upstream/transient (retryable) | 7 partial
  appctl capabilities      Machine-readable catalog of every command, flags, guards, playbooks
  appctl errors [CODE]     Error catalog; appctl errors --match "<pasted error text>"
  appctl journal           What was published, tried or failed (append-only history)
  Mutating commands are a dry run unless --yes; add --strict to make that exit 5.`,
	}
	configureRoot(root)
	root.AddCommand(
		newAppsCmd(),
		newVersionsCmd(),
		newBuildsCmd(),
		newTracksCmd(),
		newPublishedCmd(),
		newReleaseCmd(),
		newUploadCmd(),
		newPromoteCmd(),
		newRolloutCmd(),
		newSubmitCmd(),
		newReviewsCmd(),
		newInstallsCmd(),
		newIAPCmd(),
		newSubscriptionsCmd(),
		newTestFlightCmd(),
		newReportsCmd(),
		newUsersCmd(),
		newFirebaseCmd(),
		newVitalsCmd(),
		newListingCmd(),
		newPolicyCmd(),
		newAdMobCmd(),
		newDiagCmd(),
		newDiagnoseCmd(),
		newHistoryCmd(),
		newSigningCmd(),
		newAgeRatingCmd(),
		newCheatsheetCmd(),
		newErrorsCmd(),
		newCapabilitiesCmd(),
		newJournalCmd(),
		newProjectCmd(),
		newVersionCmd(),
		newKeystoreCmd(),
		newBuildCmd(),
		newSignCmd(),
		newSelfCmd(),
		newOnboardCmd(),
		newJobsCmd(),
		newRemoteCmd(),
		newDocsCmd(),
	)
	installHelp(root)
	installJobFlags(root)
	return root
}

// configureRoot installs the global flags and the central error plumbing.
// Errors are never printed by cobra: execute() classifies and prints them once.
func configureRoot(root *cobra.Command) {
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return apperr.Wrap(apperr.CodeUsageError, err)
	})
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		switch outputFormat {
		case "table", "json":
			return nil
		default:
			return apperr.Usage("invalid --output %q — expected table or json", outputFormat)
		}
	}
	root.PersistentFlags().StringVar(&serverAddr, "server", "", "Proxy requests through a running appctl-server (e.g. http://localhost:8080)")
	root.PersistentFlags().StringVarP(&outputFormat, "output", "o", "table", "Output format: table or json (json = one schema_version 2 envelope on stdout)")
	root.PersistentFlags().BoolVar(&noHeader, "no-header", false, "Suppress column headers in table output")
	root.PersistentFlags().BoolVar(&strictMode, "strict", false, "Report a dry run caused by a missing --yes as a refusal (exit 5, REFUSED_NEEDS_YES)")
}
