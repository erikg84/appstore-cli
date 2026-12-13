package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/spf13/cobra"
)

func newUploadCmd() *cobra.Command {
	var (
		app, file, track, storeFlag, status string
		notes, notesFile, notesLang         string
		dryRun, yes, validateOnly           bool
		timeout                             time.Duration
	)
	cmd := &cobra.Command{
		Use:   "upload",
		Short: "Upload an .aab to Google Play or an .ipa to App Store Connect",
		Long: `Upload a build to a store.

Google Play (.aab): uses the Edits API: edits.insert, bundles.upload,
tracks.update (one release: the uploaded versionCode, release name = the
bundle's versionName, optional release notes), edits.validate. The edit is
committed ONLY with --yes; without it the edit is validated and then deleted
and the result says what WOULD happen. --dry-run never touches the network: it
only checks the bundle locally (package matches the app, versionName/Code,
notes length). Status defaults to "completed" (draft on production).

Apple (.ipa): runs 'xcrun altool --upload-app' (the only supported way to
deliver the binary) with the ASC_KEY_ID / ASC_ISSUER_ID / ASC_KEY_FILE
credentials. It is delivered ONLY with --yes; otherwise the local checks run
and the redacted command is shown. --validate-only runs altool's
--validate-app (Apple checks the build, nothing is delivered; it needs no --yes). After an upload
use 'appctl builds wait' to wait for processing.`,
		Example: `  appctl upload --store google --app venus --file app.aab --track internal --notes-file CHANGELOG.txt
  appctl upload --store google --app venus --file app.aab --track internal --yes
  appctl upload --store apple --file App.ipa --dry-run
  appctl upload --store apple --file App.ipa --validate-only
  appctl upload --store apple --file App.ipa --yes`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("upload"); err != nil {
				return die(err)
			}
			if file == "" {
				return die(fmt.Errorf("--file is required"))
			}
			absFile, err := filepath.Abs(file)
			if err != nil {
				return die(err)
			}
			storeName, err := normalizeReleaseStore(storeFlag)
			if err != nil {
				return die(err)
			}
			if storeName == "" {
				switch strings.ToLower(filepath.Ext(absFile)) {
				case ".aab":
					storeName = "google"
				case ".ipa":
					storeName = "apple"
				default:
					return die(fmt.Errorf("cannot infer the store from %q; pass --store google|apple (.aab or .ipa)", filepath.Ext(absFile)))
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout(timeout))
			defer cancel()
			setMode(attemptMode(yes, dryRun))
			if storeName == "apple" {
				switch {
				case validateOnly:
					setMode(envelope.ModeValidate)
				case !yes || dryRun:
					setMode(envelope.ModeDryRun)
				}
				return uploadApple(ctx, app, absFile, dryRun, yes, validateOnly)
			}
			return uploadGoogle(ctx, app, absFile, track, status, notes, notesFile, notesLang, dryRun, yes)
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "App alias or Play package (required for google)")
	cmd.Flags().StringVar(&file, "file", "", "Path to the .aab or .ipa (required)")
	cmd.Flags().StringVar(&track, "track", "internal", "Play track: internal|alpha|beta|production")
	cmd.Flags().StringVar(&storeFlag, "store", "", "google or apple (default: inferred from the file extension)")
	cmd.Flags().StringVar(&status, "status", "", "Play release status: draft|completed (default completed; draft on production)")
	cmd.Flags().StringVar(&notes, "notes", "", "Play release notes text (max 500 characters)")
	cmd.Flags().StringVar(&notesFile, "notes-file", "", "Read Play release notes from a file")
	cmd.Flags().StringVar(&notesLang, "notes-lang", "en-US", "Release notes language")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Check locally only; make no store call that changes anything (Play: no network at all)")
	cmd.Flags().BoolVar(&yes, "yes", false, "Really commit/deliver (default: validate and discard)")
	cmd.Flags().BoolVar(&validateOnly, "validate-only", false, "Apple: ask Apple to validate the IPA instead of uploading it")
	cmd.Flags().DurationVar(&timeout, "timeout", 60*time.Minute, "Overall time limit")
	return cmd
}

func uploadGoogle(ctx context.Context, appRef, file, track, status, notes, notesFile, notesLang string, dryRun, yes bool) error {
	if appRef == "" {
		return die(fmt.Errorf("--app is required for Google Play uploads"))
	}
	alias, pkg, err := requirePlayPackage(appRef)
	if err != nil {
		return die(err)
	}
	setStore("google")
	text, err := loadText(notes, notesFile, "notes", "notes-file")
	if err != nil {
		return die(err)
	}
	opts := play.UploadOptions{Package: pkg, File: file, Track: track, Status: status, Notes: text, NotesLang: notesLang, Commit: yes && !dryRun}
	resolved, info, err := play.ResolveUpload(opts)
	if err != nil {
		return die(err)
	}
	recordAAB(file, info)
	recordUpstream(func(u *journal.Upstream) { u.Track, u.ReleaseStatus = resolved.Track, resolved.Status })
	plan := fmt.Sprintf("upload %s (versionCode %d, versionName %q) of %s to %s as a %s release",
		filepath.Base(file), info.VersionCode, info.VersionName, alias, resolved.Track, resolved.Status)
	if dryRun {
		return printRelease(releaseOutput{Action: "upload", Store: "google", App: alias, Mode: "dry-run",
			Summary: "would " + plan + " (local checks passed; nothing sent)", Details: uploadSummary{Package: resolved.Package, Track: resolved.Track, Status: resolved.Status,
				ReleaseName: resolved.ReleaseName, VersionCode: info.VersionCode, NotesLang: notesLangIf(resolved)}})
	}
	client, err := newPlayClient()
	if err != nil {
		return die(err)
	}
	markNeedsYes(yes, dryRun)
	report, err := client.UploadBundle(ctx, opts)
	if report != nil {
		recordUpstream(func(u *journal.Upstream) {
			u.PlayEditID = report.EditID
			if report.VersionCode != 0 {
				u.VersionCodes = []int64{report.VersionCode}
			}
		})
	}
	if err != nil {
		setMode(attemptMode(yes, dryRun))
		return die(err)
	}
	mode, summary := "not-committed", fmt.Sprintf("uploaded as versionCode %d and validated; the edit was deleted, nothing is live. Re-run with --yes to commit. Would have: %s", report.VersionCode, plan)
	if report.Committed {
		mode, summary = "committed", fmt.Sprintf("%s (committed, edit %s, versionCode %d)", plan, report.EditID, report.VersionCode)
	}
	return printRelease(releaseOutput{Action: "upload", Store: "google", App: alias, Mode: mode, Summary: summary, Details: report})
}

func uploadApple(ctx context.Context, appRef, file string, dryRun, yes, validateOnly bool) error {
	label := ""
	setStore("apple")
	recordIPA(file)
	if appRef != "" {
		alias, app, err := resolveAppRef(appRef)
		if err != nil {
			return die(err)
		}
		if app.ASCAppID == "" {
			return die(fmt.Errorf("app %q has no App Store Connect ID", alias))
		}
		label = alias
	}
	creds := config.Load()
	opts := altool.Options{File: file, KeyID: creds.ASCKeyID, IssuerID: creds.ASCIssuerID, KeyFile: creds.ASCKeyFile, Validate: validateOnly}
	tuneAltool(&opts)
	if dryRun || (!yes && !validateOnly) {
		markNeedsYes(yes, dryRun)
		plan, err := altool.Plan(ctx, opts)
		if err != nil {
			return die(err)
		}
		verb := "upload"
		if validateOnly {
			verb = "validate"
		}
		return printRelease(releaseOutput{Action: "upload", Store: "apple", App: label, Mode: "dry-run",
			Summary: fmt.Sprintf("would %s %s with: %s (add --yes to run it)", verb, filepath.Base(file), strings.Join(plan.Command, " ")),
			Details: plan})
	}
	res, err := altool.Run(ctx, opts)
	if err != nil {
		if validateOnly {
			setMode(envelope.ModeValidate)
		} else {
			setMode(envelope.ModeApplied)
		}
		if res != nil && res.Output != "" {
			// altool's own output is the evidence; the classifier reads it from the error text.
			note("altool " + res.Action + " failed")
		}
		return die(err)
	}
	mode, summary := "uploaded", fmt.Sprintf("delivered %s to App Store Connect; next: appctl builds wait <app> --version V --build N", filepath.Base(file))
	if validateOnly {
		mode, summary = "validated", fmt.Sprintf("Apple validated %s (nothing delivered)", filepath.Base(file))
	}
	return printRelease(releaseOutput{Action: "upload", Store: "apple", App: label, Mode: mode, Summary: summary, Details: res})
}

func notesLangIf(o play.UploadOptions) string {
	if o.Notes == "" {
		return ""
	}
	return o.NotesLang
}
