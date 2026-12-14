package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
)

// diagnoseChecks is the ordered check table (see `appctl diagnose --help`).
var diagnoseChecks = []checkSpec{
	{name: "credentials.env", group: "credentials", fn: (*diagnoser).checkEnv},
	{name: "credentials.asc_key_file", group: "credentials", scope: "apple", fn: func(d *diagnoser) diagnoseCheck { return d.keyFile(d.creds.ASCKeyFile, "ASC_KEY_FILE", false) }},
	{name: "credentials.play_key_file", group: "credentials", scope: "google", fn: func(d *diagnoser) diagnoseCheck { return d.keyFile(d.creds.PlayKeyFile, "PLAY_KEY_FILE", true) }},
	{name: "credentials.asc_auth", group: "credentials", scope: "apple", needs: []string{"credentials.asc_key_file"}, fn: (*diagnoser).checkASCAuth},
	{name: "credentials.play_auth", group: "credentials", scope: "google", needs: []string{"credentials.play_key_file"}, fn: (*diagnoser).checkPlayAuth},

	{name: "registry.static", group: "registry", fn: (*diagnoser).checkRegistryStatic},
	{name: "apple.app_record", group: "registry", scope: "apple", needsApp: true, needs: []string{"credentials.asc_auth"}, fn: (*diagnoser).checkAppRecord},
	{name: "play.access", group: "registry", scope: "google", needsApp: true, needs: []string{"credentials.play_auth"}, fn: (*diagnoser).checkPlayAccess},
	{name: "registry.consistency", group: "registry", needsApp: true, fn: (*diagnoser).checkRegistryConsistency},
	{name: "registry.live_all", group: "registry", deep: true, needs: []string{"credentials.asc_auth", "credentials.play_auth"}, fn: (*diagnoser).checkRegistryLiveAll},

	{name: "apple.versions", group: "apple", scope: "apple", needsApp: true, needs: []string{"apple.app_record"}, fn: (*diagnoser).checkAppleVersions},
	{name: "apple.builds", group: "apple", scope: "apple", needsApp: true, needs: []string{"apple.app_record"}, fn: (*diagnoser).checkAppleBuilds},
	{name: "apple.review_submissions", group: "apple", scope: "apple", needsApp: true, needs: []string{"apple.app_record"}, fn: (*diagnoser).checkReviewSubmissions},
	{name: "apple.whats_new", group: "apple", scope: "apple", needsApp: true, needs: []string{"apple.app_record"}, fn: (*diagnoser).checkWhatsNew},
	{name: "apple.age_rating", group: "apple", scope: "apple", needsApp: true, needs: []string{"apple.app_record"}, fn: (*diagnoser).checkAgeRating},
	{name: "apple.reviews_unanswered", group: "apple", scope: "apple", needsApp: true, needs: []string{"apple.app_record"}, fn: (*diagnoser).checkUnansweredReviews},
	{name: "apple.certificates", group: "apple", scope: "apple", needs: []string{"credentials.asc_auth"}, fn: (*diagnoser).checkCertificates},
	{name: "apple.profiles", group: "apple", scope: "apple", needs: []string{"credentials.asc_auth"}, fn: (*diagnoser).checkProfiles},
	{name: "asc.agreements", group: "apple", scope: "apple", fn: (*diagnoser).checkAgreements},

	{name: "play.reports_bucket", group: "google", scope: "google", needs: []string{"credentials.play_auth"}, fn: (*diagnoser).checkPlayReportsBucket},
	{name: "play.tracks", group: "google", scope: "google", needsApp: true, needs: []string{"play.access"}, fn: (*diagnoser).checkPlayTracks},
	{name: "play.rollouts", group: "google", scope: "google", needsApp: true, needs: []string{"play.access"}, fn: (*diagnoser).checkPlayRollouts},
	{name: "play.version_codes", group: "google", scope: "google", needsApp: true, needs: []string{"play.access"}, fn: (*diagnoser).checkPlayVersionCodes},

	{name: "signing.known_keys", group: "signing", scope: "google", needsApp: true, fn: (*diagnoser).checkKnownKeys},
	{name: "aab.bundle", group: "artifacts", scope: "google", fn: (*diagnoser).checkAABBundle},
	{name: "aab.signing", group: "artifacts", scope: "google", fn: (*diagnoser).checkAABSigning},
	{name: "ipa.metadata", group: "artifacts", scope: "apple", fn: (*diagnoser).checkIPAMetadata},
	{name: "ipa.build_number", group: "artifacts", scope: "apple", fn: (*diagnoser).checkIPABuildNumber},
	{name: "ipa.profile", group: "artifacts", scope: "apple", fn: (*diagnoser).checkIPAProfile},
	{name: "ipa.signer", group: "artifacts", scope: "apple", deep: true, fn: (*diagnoser).checkIPASigner},

	{name: "local.bundletool", group: "local", scope: "google", fn: (*diagnoser).checkBundletool},
	{name: "local.tools", group: "local", scope: "apple", fn: (*diagnoser).checkLocalTools},
	{name: "local.identities", group: "local", scope: "apple", fn: (*diagnoser).checkLocalIdentities},
	{name: "local.keychain", group: "local", scope: "apple", fn: (*diagnoser).checkLocalKeychain},

	{name: "journal.recent_failures", group: "journal", needsApp: true, fn: (*diagnoser).checkJournalFailures},
}

// ── credentials ─────────────────────────────────────────────────────────

func (d *diagnoser) checkEnv() diagnoseCheck {
	ev := map[string]any{}
	var defaults []string
	names := []string{"ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_KEY_FILE", "PLAY_KEY_FILE"}
	if !d.apple {
		names = []string{"PLAY_KEY_FILE"}
	}
	if !d.google {
		names = names[:len(names)-1]
	}
	for _, n := range names {
		s := envState(n)
		ev[n] = s // presence only, never the value
		if s == "default" {
			defaults = append(defaults, n)
		}
	}
	if len(defaults) > 0 {
		return warnCheck("using built-in defaults for "+strings.Join(defaults, ", ")+" (not set in the environment)",
			"credentials come from built-in default paths/ids instead of the environment, which breaks on other machines/shells",
			"Export "+strings.Join(defaults, ", ")+" (they are normally set in ~/.zshrc) in the shell that runs appctl.", ev,
			act("appctl diag --offline", "file-level credential check"))
	}
	return okCheck("all credential variables are set in the environment", ev)
}

func (d *diagnoser) keyFile(path, env string, isPlay bool) diagnoseCheck {
	ev := map[string]any{"env": env, "path": path}
	st, err := os.Stat(path)
	if err != nil {
		ev["exists"] = false
		return failCheck(env+" file does not exist: "+path, apperr.CodeMissingCredentials, "the credential key file is missing, so every call to the store fails before it starts",
			"Set "+env+" to the real key file path and make sure it exists.", ev, act("appctl diag --offline", "re-check the key files"), act("appctl errors "+apperr.CodeMissingCredentials, "cause and fix"))
	}
	ev["exists"], ev["size_bytes"] = true, st.Size()
	if !st.Mode().IsRegular() {
		return failCheck(env+" is not a regular file", apperr.CodeMissingCredentials, "the credential path is a directory or special file", "Point "+env+" at the key file itself.", ev)
	}
	mode := st.Mode().Perm()
	win := keyFileOS == "windows"
	if !win {
		ev["mode"] = fmt.Sprintf("%04o", mode)
		ev["world_readable"], ev["group_readable"] = mode&0o004 != 0, mode&0o040 != 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		fix := "chmod 600 the file and make sure it belongs to the user running appctl."
		if win {
			fix = "Give the user running appctl read access to the file (icacls), keeping other users out."
		}
		return failCheck(env+" is not readable by this user", apperr.CodeMissingCredentials, "the key file exists but this OS user cannot read it", fix, ev)
	}
	// Report only structure, never contents.
	if isPlay {
		var j map[string]any
		if json.Unmarshal(raw, &j) != nil {
			ev["valid_json"] = false
			return failCheck("PLAY_KEY_FILE is not valid JSON", apperr.CodeMissingCredentials, "the Play service account file is not a JSON key", "Download a fresh service account JSON key from Google Cloud and point PLAY_KEY_FILE at it.", ev)
		}
		ev["valid_json"], ev["type"] = true, j["type"]
		_, hasKey := j["private_key"]
		ev["has_private_key"] = hasKey
		if j["type"] != "service_account" || !hasKey {
			return failCheck("PLAY_KEY_FILE is not a service account key (type/private_key missing)", apperr.CodeMissingCredentials, "the file is JSON but not a Google service account key", "Use a service account JSON key (Google Cloud > IAM > Service Accounts > Keys).", ev)
		}
	} else {
		ev["looks_like_p8"] = strings.Contains(string(raw), "PRIVATE KEY")
		if ev["looks_like_p8"] == false {
			return failCheck("ASC_KEY_FILE does not look like a .p8 private key", apperr.CodeMissingCredentials, "the App Store Connect key file is not a PEM private key", "Use the AuthKey_<id>.p8 downloaded from App Store Connect > Users and Access > Integrations.", ev)
		}
	}
	if win {
		// Go's mode bits are synthetic on Windows (0666 for any writable file): judge the ACL instead.
		p := windowsKeyPrivacy(path)
		ev["privacy_method"] = "windows_acl"
		switch {
		case !p.Known:
			ev["private"] = "unknown"
			return okCheck(env+" exists, structure ok; privacy not verified ("+p.Note+")", ev)
		case !p.Private:
			ev["private"], ev["other_readers"] = false, p.Readers
			return warnCheck(fmt.Sprintf("%s is readable by other accounts (%s)", env, strings.Join(p.Readers, ", ")),
				"a store credential key file's ACL lets accounts other than its owner, SYSTEM and Administrators read it",
				`icacls "`+path+`" /inheritance:r /grant:r "%USERNAME%:F"`, ev)
		}
		ev["private"] = true
		return okCheck(env+" exists, ACL private (owner/SYSTEM/Administrators only), structure ok", ev)
	}
	if mode&0o004 != 0 || mode&0o040 != 0 {
		who := "group"
		if mode&0o004 != 0 {
			who = "world"
		}
		return warnCheck(fmt.Sprintf("%s is %s-readable (mode %04o)", env, who, mode),
			"a store credential key file is readable by other users (mode "+fmt.Sprintf("%04o", mode)+")",
			"chmod 600 "+path, ev)
	}
	return okCheck(fmt.Sprintf("%s exists, mode %04o, structure ok", env, mode), ev)
}

func (d *diagnoser) checkASCAuth() diagnoseCheck {
	d.ascCalls++
	n, err := diagASCPing()
	if err != nil {
		c := d.fromErr(err, "apple", "App Store Connect JWT")
		return c
	}
	c := okCheck("JWT accepted: GET /v1/apps?limit=1 answered", map[string]any{"apps_on_first_page": n})
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkPlayAuth() diagnoseCheck {
	if err := diagPlayPing(d.ctx, ""); err != nil {
		return d.fromErr(err, "google", "Google OAuth token")
	}
	c := okCheck("OAuth token obtained for the service account", nil)
	c.NetworkCall = true
	return c
}

// ── registry ────────────────────────────────────────────────────────────

func (d *diagnoser) checkRegistryStatic() diagnoseCheck {
	aliases := make([]string, 0, len(config.Apps))
	for a := range config.Apps {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)
	seenASC, seenPkg := map[string][]string{}, map[string][]string{}
	for _, a := range aliases {
		app := config.Apps[a]
		if app.ASCAppID != "" {
			seenASC[app.ASCAppID] = append(seenASC[app.ASCAppID], a)
		}
		if app.PlayPackage != "" {
			seenPkg[app.PlayPackage] = append(seenPkg[app.PlayPackage], a)
		}
	}
	var dups []string
	for id, as := range seenASC {
		if len(as) > 1 {
			dups = append(dups, fmt.Sprintf("ASC id %s is used by %s", id, strings.Join(as, ", ")))
		}
	}
	for p, as := range seenPkg {
		if len(as) > 1 {
			dups = append(dups, fmt.Sprintf("Play package %s is used by %s", p, strings.Join(as, ", ")))
		}
	}
	sort.Strings(dups)
	ev := map[string]any{"aliases": len(aliases), "duplicates": dups}
	if d.haveApp {
		ev["alias"], ev["asc_app_id"], ev["play_package"] = d.alias, d.app.ASCAppID, d.app.PlayPackage
		ev["upload_key_sha1_configured"] = config.UploadKeySHA1(d.alias) != ""
		if d.apple && d.app.ASCAppID == "" {
			return failCheck(fmt.Sprintf("alias %q has no App Store Connect id", d.alias), apperr.CodeNoASCID, "the registry has no ASC id for this alias, so Apple commands cannot work",
				"Add ASCAppID for the alias in core/config/config.go (or run with --store google).", ev, act("appctl apps", "the registry"))
		}
		if d.google && d.app.PlayPackage == "" {
			return failCheck(fmt.Sprintf("alias %q has no Google Play package", d.alias), apperr.CodeNoPlayPackage, "the registry has no Play package for this alias, so Play commands cannot work",
				"Add PlayPackage for the alias in core/config/config.go (or run with --store apple).", ev, act("appctl apps", "the registry"))
		}
	}
	if len(dups) > 0 {
		return warnCheck(strings.Join(dups, "; "), "two aliases share one store id/package, so commands may act on the wrong app", "Remove the duplicate alias from the registry.", ev, act("appctl apps", "the registry"))
	}
	return okCheck(fmt.Sprintf("%d aliases, no duplicate store ids", len(aliases)), ev)
}

func (d *diagnoser) checkAppRecord() diagnoseCheck {
	info, err := d.ascClient().GetApp(d.app.ASCAppID)
	if err != nil {
		c := d.fromErr(err, "apple", "GET /v1/apps/"+d.app.ASCAppID)
		if c.Evidence != nil {
			c.Evidence["alias"], c.Evidence["asc_app_id"] = d.alias, d.app.ASCAppID
		}
		if st, _ := c.Evidence["http_status"].(int); st == 404 || st == 403 {
			c.cause = fmt.Sprintf("registry alias %q points at ASC id %s, which answers HTTP %d for this key (wrong id, deleted app, or the key has no access to it)", d.alias, d.app.ASCAppID, st)
			c.Fix = "Verify the id in App Store Connect (App Information > Apple ID) and fix core/config/config.go, or grant the API key access to the app."
			c.NextActions = append(c.NextActions, act("appctl apps", "the registry"))
		}
		return c
	}
	d.ascApp = info
	c := okCheck(fmt.Sprintf("ASC app %s exists: %q, bundle id %s", info.ID, info.Name, info.BundleID), map[string]any{"alias": d.alias, "asc_app_id": info.ID, "name": info.Name, "bundle_id": info.BundleID})
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkPlayAccess() diagnoseCheck {
	pkg := d.app.PlayPackage
	if err := diagPlayPing(d.ctx, pkg); err != nil {
		c := d.fromErr(err, "google", "open a Play edit for "+pkg)
		c.Evidence["package"], c.Evidence["alias"] = pkg, d.alias
		if st, _ := c.Evidence["http_status"].(int); st == 404 || st == 403 {
			c.cause = fmt.Sprintf("Play package %s answers HTTP %d for the service account (wrong package in the registry, app not created in Play Console, or the account lacks per-app permission)", pkg, st)
			c.Fix = "In Play Console > Users and permissions, grant the service account access to this app (Release apps to testing tracks), and verify the package name."
		}
		return c
	}
	d.playOK = true
	c := okCheck("service account can open and discard an edit for "+pkg, map[string]any{"package": pkg, "alias": d.alias})
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkRegistryConsistency() diagnoseCheck {
	ev := map[string]any{"alias": d.alias, "asc_app_id": d.app.ASCAppID, "play_package": d.app.PlayPackage}
	playState := "not_checked"
	if c, ok := d.byName["play.access"]; ok {
		playState = map[string]string{"pass": "ok", "fail": "failed", "skip": "not_checked", "warn": "ok"}[c.Verdict]
	}
	ev["play_access"] = playState
	appleState := "not_checked"
	if c, ok := d.byName["apple.app_record"]; ok {
		appleState = map[string]string{"pass": "ok", "fail": "failed", "skip": "not_checked", "warn": "ok"}[c.Verdict]
	}
	ev["apple_app_record"] = appleState
	if d.ascApp != nil {
		ev["asc_bundle_id"], ev["asc_app_name"] = d.ascApp.BundleID, d.ascApp.Name
		if d.app.PlayPackage != "" {
			ev["bundle_matches_play_package"] = d.ascApp.BundleID == d.app.PlayPackage
		}
	}
	if appleState == "failed" || playState == "failed" {
		return warnCheck("registry cannot be fully verified: a store lookup failed (see apple.app_record / play.access)", "the registry entry could not be verified against the store", "Fix the failing lookup first.", ev)
	}
	if d.ascApp != nil && d.app.PlayPackage != "" && d.ascApp.BundleID != d.app.PlayPackage {
		return warnCheck(fmt.Sprintf("iOS bundle id %s and Android package %s differ", d.ascApp.BundleID, d.app.PlayPackage),
			"the iOS bundle id and Android package differ (fine if intended; wrong if the alias mixes two apps)", "Confirm both ids belong to the same product; if not, fix the alias in core/config/config.go.", ev, act("appctl apps", "the registry"))
	}
	return okCheck("alias, ASC id, bundle id and Play package are consistent", ev)
}

func (d *diagnoser) checkRegistryLiveAll() diagnoseCheck {
	aliases := make([]string, 0, len(config.Apps))
	for a := range config.Apps {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)
	var broken []map[string]any
	client := d.ascClient()
	for _, a := range aliases {
		app := config.Apps[a]
		row := map[string]any{"alias": a}
		bad := false
		if app.ASCAppID != "" && d.apple {
			if info, err := client.GetApp(app.ASCAppID); err != nil {
				e := apperr.Classify(err, "apple", nil)
				row["apple"], bad = e.Code, true
			} else if app.PlayPackage != "" && info.BundleID == "" {
				row["apple"] = "no bundle id"
			}
		}
		if app.PlayPackage != "" && d.google {
			if err := diagPlayPing(d.ctx, app.PlayPackage); err != nil {
				e := apperr.Classify(err, "google", nil)
				row["google"], bad = e.Code, true
			}
		}
		if bad {
			broken = append(broken, row)
		}
	}
	ev := map[string]any{"aliases_checked": len(aliases), "broken": broken}
	c := okCheck(fmt.Sprintf("all %d aliases resolve in the stores", len(aliases)), ev)
	if len(broken) > 0 {
		c = warnCheck(fmt.Sprintf("%d alias(es) have store ids that 404/403 or are inaccessible", len(broken)), "some registry aliases point at ids/packages the credentials cannot see",
			"Fix or remove the listed aliases in core/config/config.go (evidence.broken lists each alias and error code).", ev, act("appctl apps", "the registry"))
	}
	c.NetworkCall = true
	return c
}

// ── App Store ───────────────────────────────────────────────────────────

func (d *diagnoser) loadVersions() error {
	if d.versions != nil {
		return nil
	}
	v, err := d.ascClient().ListVersionDetails(d.app.ASCAppID)
	if err != nil {
		return err
	}
	d.versions = v
	return nil
}

func (d *diagnoser) loadSubs() error {
	if d.subs != nil {
		return nil
	}
	s, err := d.ascClient().ListReviewSubmissions(d.app.ASCAppID)
	if err != nil {
		return err
	}
	d.subs = s
	return nil
}

func (d *diagnoser) loadBuilds() error {
	if d.builds != nil {
		return nil
	}
	b, err := d.ascClient().ListBuildDetails(d.app.ASCAppID, 200)
	if err != nil {
		return err
	}
	if b == nil {
		b = []asc.BuildRef{}
	}
	d.builds = b
	return nil
}

func ageDays(ts string, now time.Time) int {
	t := parseTS(ts)
	if t.IsZero() {
		return 0
	}
	return int(now.Sub(t).Hours() / 24)
}

func (d *diagnoser) checkAppleVersions() diagnoseCheck {
	if err := d.loadVersions(); err != nil {
		return d.fromErr(err, "apple", "list App Store versions")
	}
	ev := map[string]any{}
	counts := map[string]int{}
	var rows []map[string]any
	worst := okCheck("", nil)
	setWorst := func(c diagnoseCheck) {
		rank := map[string]int{"pass": 0, "warn": 1, "fail": 2}
		if rank[c.Verdict] > rank[worst.Verdict] {
			worst = c
		}
	}
	for i, v := range d.versions {
		counts[v.State]++
		if i < 10 {
			rows = append(rows, map[string]any{"version": v.VersionString, "platform": v.Platform, "state": v.State, "created": datePart(v.CreatedDate), "age_days": ageDays(v.CreatedDate, d.now), "id": v.ID})
		}
		switch {
		case appleRejected[v.State]:
			setWorst(failCheck(fmt.Sprintf("version %s is %s", v.VersionString, v.State), "", fmt.Sprintf("App Review rejected version %s (%s)", v.VersionString, v.State),
				"Read the rejection in App Store Connect > App Review > Resolution Center (the API does not expose it), fix the issue, upload a new build and resubmit.", nil,
				act("appctl capabilities --playbook rejected-app", "ordered steps for a rejected version"), act("appctl history "+d.alias+" --store apple", "submission and rejection timeline")))
		case v.State == "WAITING_FOR_REVIEW" || v.State == "IN_REVIEW":
			setWorst(warnCheck(fmt.Sprintf("version %s is %s", v.VersionString, v.State), fmt.Sprintf("version %s is %s: a new review submission is refused while one is in flight (%s)", v.VersionString, v.State, apperr.CodeASCReviewInProgress),
				"Wait for the review to finish, or cancel the submission in App Store Connect before submitting another version.", nil, act("appctl release status "+d.alias, "live and pending versions"), act("appctl errors "+apperr.CodeASCReviewInProgress, "cause and fix")))
			worst.ErrorCode = apperr.CodeASCReviewInProgress
		case v.State == "PENDING_DEVELOPER_RELEASE":
			setWorst(warnCheck(fmt.Sprintf("version %s is approved and waiting for you to release it", v.VersionString), fmt.Sprintf("version %s passed review but its release type is manual: it is not live until released", v.VersionString),
				"Release it in App Store Connect (Release This Version).", nil, act("appctl release status "+d.alias, "live and pending versions")))
		case v.State == "PREPARE_FOR_SUBMISSION" && ageDays(v.CreatedDate, d.now) > 7:
			setWorst(warnCheck(fmt.Sprintf("version %s has been in PREPARE_FOR_SUBMISSION for %d days", v.VersionString, ageDays(v.CreatedDate, d.now)),
				fmt.Sprintf("a draft version %s was created %d days ago and never submitted (stuck draft)", v.VersionString, ageDays(v.CreatedDate, d.now)),
				"Submit it (appctl submit) or delete the unused draft: `appctl versions delete <app> <version> --yes` (only allowed before any build upload for the first version).", nil,
				act("appctl history "+d.alias+" --store apple", "what happened to this version"), act("appctl capabilities --playbook release-ios", "ordered iOS release steps")))
		}
	}
	ev["states"], ev["newest"] = counts, rows
	if worst.Verdict == "pass" {
		c := okCheck(fmt.Sprintf("%d versions; none stuck, rejected or in review", len(d.versions)), ev)
		c.NetworkCall = true
		return c
	}
	worst.Evidence = ev
	worst.NetworkCall = true
	return worst
}

func buildNum(s string) []int {
	var out []int
	for _, p := range strings.Split(s, ".") {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

// cmpBuild compares build numbers numerically (dotted), falling back to strings.
func cmpBuild(a, b string) int {
	x, y := buildNum(a), buildNum(b)
	if x == nil || y == nil {
		return strings.Compare(a, b)
	}
	for i := 0; i < len(x) || i < len(y); i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			if p < q {
				return -1
			}
			return 1
		}
	}
	return 0
}

func (d *diagnoser) checkAppleBuilds() diagnoseCheck {
	if err := d.loadBuilds(); err != nil {
		return d.fromErr(err, "apple", "list builds")
	}
	if len(d.builds) == 0 {
		c := okCheck("no builds uploaded yet", map[string]any{"builds": 0})
		c.NetworkCall = true
		return c
	}
	counts := map[string]int{}
	highest := map[string]string{}
	var rows []map[string]any
	for i, b := range d.builds { // newest upload first
		counts[b.ProcessingState]++
		if i < 8 {
			rows = append(rows, map[string]any{"build": b.Number, "version": b.Version, "state": b.ProcessingState, "uploaded": datePart(b.UploadedDate), "expired": b.Expired, "id": b.ID})
		}
		if h, ok := highest[b.Version]; !ok || cmpBuild(b.Number, h) > 0 {
			highest[b.Version] = b.Number
		}
	}
	ev := map[string]any{"states": counts, "newest": rows, "highest_build_per_version": highest}
	newest := d.builds[0]
	// Non-monotonic: a later upload (earlier in the newest-first list) whose number does not exceed an earlier one of the same version.
	var nonMono []string
	for i, b := range d.builds {
		for _, older := range d.builds[i+1:] {
			if older.Version == b.Version && cmpBuild(b.Number, older.Number) <= 0 {
				nonMono = append(nonMono, fmt.Sprintf("%s build %s uploaded after build %s", b.Version, b.Number, older.Number))
				break
			}
		}
	}
	ev["non_monotonic"] = nonMono
	var c diagnoseCheck
	switch {
	case newest.ProcessingState == "INVALID" || newest.ProcessingState == "FAILED":
		c = failCheck(fmt.Sprintf("the newest build %s (%s) is %s", newest.Number, orDash(newest.Version), newest.ProcessingState), apperr.CodeASCBuildInvalid,
			fmt.Sprintf("Apple rejected the processing of build %s (%s)", newest.Number, orDash(newest.Version)),
			"Apple emails the reason to the Account Holder; fix the binary, bump the build number and upload again.", ev,
			act("appctl errors "+apperr.CodeASCBuildInvalid, "cause and fix"), act("appctl builds "+d.alias, "all builds and their states"))
	case newest.ProcessingState == "PROCESSING":
		c = warnCheck(fmt.Sprintf("the newest build %s (%s) is still processing", newest.Number, orDash(newest.Version)), fmt.Sprintf("build %s is still PROCESSING; it cannot be submitted yet (%s)", newest.Number, apperr.CodeASCBuildProcessing),
			"Wait: `appctl builds wait <app> --version V --build N`.", ev, act("appctl builds "+d.alias, "all builds and their states"))
		c.ErrorCode = apperr.CodeASCBuildProcessing
	case newest.Expired:
		c = warnCheck(fmt.Sprintf("the newest build %s (%s) has expired", newest.Number, orDash(newest.Version)), "the newest uploaded build expired (TestFlight builds expire after 90 days) and cannot be submitted",
			"Upload a new build with a higher build number.", ev, act("appctl capabilities --playbook release-ios", "ordered iOS release steps"))
	case len(nonMono) > 0:
		c = warnCheck("build numbers are not monotonic: "+nonMono[0], "a later upload carries a build number that does not exceed an earlier one of the same version (Apple requires increasing numbers)",
			"Always upload a build number higher than every earlier build of the same version.", ev, act("appctl builds "+d.alias, "all builds"))
	default:
		c = okCheck(fmt.Sprintf("newest build %s (%s) is %s; build numbers increase", newest.Number, orDash(newest.Version), newest.ProcessingState), ev)
	}
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkReviewSubmissions() diagnoseCheck {
	if err := d.loadSubs(); err != nil {
		return d.fromErr(err, "apple", "list review submissions")
	}
	if err := d.loadVersions(); err != nil {
		return d.fromErr(err, "apple", "list App Store versions")
	}
	names := map[string]string{}
	for _, v := range d.versions {
		names[v.ID] = v.VersionString
	}
	var rows []map[string]any
	var blockers []string
	var rejected []string
	for i, s := range d.subs {
		var vs []string
		for _, it := range s.Items {
			if n := names[it.VersionID]; n != "" {
				vs = append(vs, n)
			}
		}
		if i < 8 {
			rows = append(rows, map[string]any{"id": s.ID, "state": s.State, "submitted": datePart(s.SubmittedDate), "versions": vs, "items": len(s.Items)})
		}
		switch s.State {
		case "WAITING_FOR_REVIEW", "IN_REVIEW":
			blockers = append(blockers, fmt.Sprintf("submission %s%s is %s", s.ID, ifThen(len(vs) > 0, " ("+strings.Join(vs, ",")+")"), s.State))
		case "UNRESOLVED_ISSUES":
			rejected = append(rejected, strings.Join(vs, ","))
		case "READY_FOR_REVIEW":
			if len(s.Items) == 0 {
				blockers = append(blockers, fmt.Sprintf("submission %s is an empty draft", s.ID))
			}
		}
	}
	ev := map[string]any{"submissions": rows, "total": len(d.subs)}
	switch {
	case len(rejected) > 0:
		c := failCheck(fmt.Sprintf("review submission has unresolved issues for %s", strings.Join(rejected, ", ")), "", fmt.Sprintf("App Review rejected version %s (%s)", strings.Join(rejected, ","), "REJECTED"),
			"Open Resolution Center in App Store Connect, resolve the issues, upload a new build and resubmit.", ev, act("appctl capabilities --playbook rejected-app", "ordered steps for a rejected version"))
		c.NetworkCall = true
		return c
	case len(blockers) > 0:
		c := warnCheck(blockers[0], "a review submission is open and blocks a new submission ("+apperr.CodeASCReviewInProgress+")", "Wait for it, or cancel the submission in App Store Connect.", ev, act("appctl errors "+apperr.CodeASCReviewInProgress, "cause and fix"))
		c.ErrorCode = apperr.CodeASCReviewInProgress
		c.NetworkCall = true
		return c
	}
	c := okCheck(fmt.Sprintf("%d review submissions; none open or unresolved", len(d.subs)), ev)
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkWhatsNew() diagnoseCheck {
	if err := d.loadVersions(); err != nil {
		return d.fromErr(err, "apple", "list App Store versions")
	}
	var pending *asc.VersionDetail
	hasLive := false
	for i := range d.versions {
		v := d.versions[i]
		if v.State == "READY_FOR_SALE" || v.State == "REPLACED_WITH_NEW_VERSION" {
			hasLive = true
		}
		if pending == nil && (v.State == "PREPARE_FOR_SUBMISSION" || appleRejected[v.State]) {
			pending = &d.versions[i]
		}
	}
	if pending == nil {
		return okCheck("no editable version pending; nothing to check", map[string]any{"pending_version": nil})
	}
	if !hasLive {
		return okCheck(fmt.Sprintf("version %s is the first release; What's New is not required", pending.VersionString), map[string]any{"pending_version": pending.VersionString})
	}
	notes, err := d.ascClient().VersionWhatsNew(pending.ID)
	if err != nil {
		return d.fromErr(err, "apple", "read What's New of "+pending.VersionString)
	}
	var missing []string
	for loc, text := range notes {
		if strings.TrimSpace(text) == "" {
			missing = append(missing, loc)
		}
	}
	sort.Strings(missing)
	ev := map[string]any{"pending_version": pending.VersionString, "localizations": len(notes), "missing_locales": missing}
	if len(notes) == 0 || len(missing) > 0 {
		c := warnCheck(fmt.Sprintf("version %s has no What's New text for %s", pending.VersionString, orDefault(strings.Join(missing, ","), "any locale")),
			fmt.Sprintf("the pending version %s has no What's New text, which App Store Connect requires for updates (%s)", pending.VersionString, apperr.CodeASCMissingWhatsNew),
			"Pass --whats-new-file to `appctl submit`, or fill What's New in App Store Connect.", ev, act("appctl errors "+apperr.CodeASCMissingWhatsNew, "cause and fix"))
		c.ErrorCode, c.NetworkCall = apperr.CodeASCMissingWhatsNew, true
		return c
	}
	c := okCheck(fmt.Sprintf("version %s has What's New in %d locale(s)", pending.VersionString, len(notes)), ev)
	c.NetworkCall = true
	return c
}

func daysLeft(ts string, now time.Time) (int, bool) {
	t := parseTS(ts)
	if t.IsZero() {
		return 0, false
	}
	return int(t.Sub(now).Hours() / 24), true
}

func (d *diagnoser) checkCertificates() diagnoseCheck {
	certs, err := d.ascClient().ListCertificates()
	if err != nil {
		return softPermission(d.fromErr(err, "apple", "list certificates"))
	}
	var rows []map[string]any
	distTotal, distActive := 0, 0
	var expiring, expired []string
	for _, c := range certs {
		dl, ok := daysLeft(c.ExpirationDate, d.now)
		row := map[string]any{"id": c.ID, "type": c.Type, "name": orDefault(c.DisplayName, c.Name), "expires": datePart(c.ExpirationDate)}
		if ok {
			row["days_left"] = dl
		}
		rows = append(rows, row)
		isDist := strings.Contains(c.Type, "DISTRIBUTION")
		if isDist {
			distTotal++
			if ok && dl >= 0 {
				distActive++
			}
		}
		if ok && dl < 0 {
			expired = append(expired, c.ID)
		} else if ok && dl <= 60 {
			expiring = append(expiring, fmt.Sprintf("%s (%d days)", c.ID, dl))
		}
	}
	ev := map[string]any{"certificates": rows, "distribution_total": distTotal, "distribution_active": distActive, "distribution_limit": 3, "expired": expired, "expiring_within_60_days": expiring}
	var c diagnoseCheck
	switch {
	case distTotal > 0 && distActive == 0:
		c = failCheck("every Distribution certificate has expired", apperr.CodeIOSNoDistIdentity, "no valid Distribution certificate exists, so App Store builds cannot be signed", "Create a new Distribution certificate (Xcode > Settings > Accounts > Manage Certificates, or developer.apple.com).", ev,
			act("appctl signing certs list", "certificates with days left"), act("appctl errors "+apperr.CodeIOSNoDistIdentity, "cause and fix"))
	case distTotal >= 3:
		c = warnCheck(fmt.Sprintf("%d Distribution certificates: at the limit of 3", distTotal), "the team is at the Distribution certificate limit (3); creating another fails ("+apperr.CodeASCCertLimit+")",
			"Reuse an existing certificate; revoke unused ones after deleting their profiles: `appctl signing certs list`.", ev, act("appctl signing certs list", "certificates and the profiles that use them"), act("appctl errors "+apperr.CodeASCCertLimit, "cause and fix"))
		c.ErrorCode = apperr.CodeASCCertLimit
	case len(expiring) > 0:
		c = warnCheck("certificate(s) expire within 60 days: "+strings.Join(expiring, ", "), "a signing certificate expires within 60 days; builds signed with it stop working afterwards",
			"Create the replacement certificate and regenerate the affected profiles before the date.", ev, act("appctl signing certs list", "certificates with days left"))
	default:
		c = okCheck(fmt.Sprintf("%d certificates; %d active Distribution (limit 3); none expiring within 60 days", len(certs), distActive), ev)
	}
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkProfiles() diagnoseCheck {
	profs, err := d.ascClient().ListProfiles()
	if err != nil {
		return softPermission(d.fromErr(err, "apple", "list provisioning profiles"))
	}
	bundle := ""
	if d.ascApp != nil {
		bundle = d.ascApp.BundleID
	}
	var rows []map[string]any
	var bad []string
	for _, p := range profs {
		if bundle != "" && p.BundleID != bundle {
			continue
		}
		dl, ok := daysLeft(p.ExpirationDate, d.now)
		row := map[string]any{"id": p.ID, "name": p.Name, "state": p.State, "type": p.Type, "bundle_id": p.BundleID, "expires": datePart(p.ExpirationDate)}
		if ok {
			row["days_left"] = dl
		}
		rows = append(rows, row)
		switch {
		case p.State == "INVALID" || (ok && dl < 0):
			bad = append(bad, fmt.Sprintf("%s (%s) is %s", p.Name, p.ID, orDefault(strings.Join(nonEmpty(p.State, ifThen(ok && dl < 0, "expired")), "/"), "invalid")))
		case ok && dl <= 60:
			bad = append(bad, fmt.Sprintf("%s (%s) expires in %d days", p.Name, p.ID, dl))
		}
	}
	ev := map[string]any{"profiles": rows, "scoped_to_bundle_id": bundle, "total_profiles": len(profs), "problems": bad}
	var c diagnoseCheck
	if len(bad) > 0 {
		c = warnCheck(bad[0], "a provisioning profile is invalid, expired or expires within 60 days", "Regenerate the profile (Xcode automatic signing, or developer.apple.com) and delete the stale one.", ev,
			act("appctl signing profiles list", "profiles with clutter hints"))
	} else {
		c = okCheck(fmt.Sprintf("%d profile(s)%s; none invalid or expiring within 60 days", len(rows), ifThen(bundle != "", " for "+bundle)), ev)
	}
	c.NetworkCall = true
	return c
}

func ifThen(cond bool, s string) string {
	if cond {
		return s
	}
	return ""
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// softPermission downgrades a 403 on an admin-only endpoint to a warning.
func softPermission(c diagnoseCheck) diagnoseCheck {
	if c.Verdict == "fail" {
		if e := apperr.Lookup(c.ErrorCode); e != nil && e.Category == apperr.CatPermission {
			c.Verdict = "warn"
			c.cause = "the API key's role cannot read this resource (needs Admin/App Manager); the check is incomplete"
		}
	}
	return c
}

func (d *diagnoser) checkAgreements() diagnoseCheck {
	if d.ascCalls == 0 {
		return skipCheck("no App Store Connect call was made, so agreement problems could not surface")
	}
	for _, e := range d.ascErrors {
		if e.Code == apperr.CodeASCAgreementRequired {
			return failCheck("an agreement is missing or expired (the API answered with a required-agreement error)", apperr.CodeASCAgreementRequired,
				"a Paid Apps / Program License Agreement is missing or expired; the Account Holder must accept it", "The Account Holder accepts the new agreement in App Store Connect > Business (or developer.apple.com > Agreements).",
				map[string]any{"error_message": oneLine(e.Message, 200)}, act("appctl errors "+apperr.CodeASCAgreementRequired, "cause and fix"))
		}
	}
	return okCheck(fmt.Sprintf("none of the %d App Store Connect call(s) reported an agreement problem", d.ascCalls), map[string]any{"calls": d.ascCalls})
}

// ── Google Play ─────────────────────────────────────────────────────────

func (d *diagnoser) loadPlay() error {
	if d.playHist != nil {
		return nil
	}
	client, err := newPlayClient()
	if err != nil {
		return err
	}
	h, err := client.ReadHistory(d.ctx, d.app.PlayPackage)
	if err != nil {
		return err
	}
	d.playHist = h
	return nil
}

func (d *diagnoser) checkPlayTracks() diagnoseCheck {
	if err := d.loadPlay(); err != nil {
		return d.fromErr(err, "google", "read Play tracks")
	}
	h := d.playHist
	var rows []map[string]any
	maxTrack := int64(0)
	for _, r := range h.Releases {
		row := map[string]any{"track": r.Track, "name": r.Name, "status": r.Status, "version_codes": r.VersionCodes, "has_release_notes": r.HasNotes}
		if r.UserFraction != nil {
			row["user_fraction"] = *r.UserFraction
		}
		rows = append(rows, row)
		if m := maxCode(r.VersionCodes); m > maxTrack {
			maxTrack = m
		}
	}
	maxBundle := int64(0)
	for _, b := range h.Bundles {
		if b.VersionCode > maxBundle {
			maxBundle = b.VersionCode
		}
	}
	ev := map[string]any{"releases": rows, "highest_version_code_on_tracks": maxTrack, "highest_uploaded_version_code": maxBundle, "uploaded_bundles": len(h.Bundles)}
	if h.BundlesErr != nil {
		ev["bundles_error"] = oneLine(h.BundlesErr.Error(), 160)
	}
	var c diagnoseCheck
	switch {
	case maxBundle > maxTrack && len(h.Releases) > 0:
		c = warnCheck(fmt.Sprintf("uploaded versionCode %d is not on any track (highest on a track: %d)", maxBundle, maxTrack),
			fmt.Sprintf("a bundle with versionCode %d was uploaded but never released to a track (a failed or abandoned upload); that versionCode is burned", maxBundle),
			"Release a bundle with a versionCode above "+fmt.Sprint(maxBundle)+" (the burned code cannot be reused).", ev, act("appctl history "+d.alias+" --store google", "upload and release timeline"))
	default:
		c = okCheck(fmt.Sprintf("%d release(s) across tracks; highest versionCode on tracks %d, highest uploaded %d", len(h.Releases), maxTrack, maxBundle), ev)
	}
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkPlayRollouts() diagnoseCheck {
	if err := d.loadPlay(); err != nil {
		return d.fromErr(err, "google", "read Play tracks")
	}
	var active []string
	var drafts []string
	rows := []map[string]any{}
	for _, r := range d.playHist.Releases {
		switch r.Status {
		case "inProgress", "halted":
			pct := ""
			if r.UserFraction != nil {
				pct = fmt.Sprintf(" at %.1f%%", *r.UserFraction*100)
			}
			active = append(active, fmt.Sprintf("%s %s%s (versionCodes %s)", r.Track, r.Status, pct, codesString(r.VersionCodes)))
			row := map[string]any{"track": r.Track, "status": r.Status, "version_codes": r.VersionCodes}
			if r.UserFraction != nil {
				row["user_fraction"] = *r.UserFraction
			}
			rows = append(rows, row)
		case "draft":
			drafts = append(drafts, fmt.Sprintf("%s draft (versionCodes %s)", r.Track, codesString(r.VersionCodes)))
		}
	}
	ev := map[string]any{"active_rollouts": rows, "drafts": drafts}
	switch {
	case len(active) > 0:
		c := warnCheck("rollout in flight: "+active[0], "a track has an inProgress/halted rollout: new releases to that track are refused ("+apperr.CodePlayRolloutInProgress+")",
			"Finish it with `appctl rollout complete --app <app> --track <track> --yes`, or replace it after halting.", ev,
			act("appctl rollout complete --app "+d.alias+" --track production", "dry run of completing the rollout"), act("appctl errors "+apperr.CodePlayRolloutInProgress, "cause and fix"))
		c.ErrorCode, c.NetworkCall = apperr.CodePlayRolloutInProgress, true
		return c
	case len(drafts) > 0:
		c := warnCheck("draft release left on a track: "+drafts[0], "a draft release sits on a track and is not live (it must be finished in Play Console or rolled out)",
			"Roll it out with `appctl rollout set` or finish it in Play Console.", ev, act("appctl tracks "+d.alias, "current track releases"))
		c.NetworkCall = true
		return c
	}
	c := okCheck("no rollout in progress or halted; no stray drafts", ev)
	c.NetworkCall = true
	return c
}

func (d *diagnoser) highestCodes() (tracks, bundles int64) {
	if d.playHist == nil {
		return 0, 0
	}
	for _, r := range d.playHist.Releases {
		if m := maxCode(r.VersionCodes); m > tracks {
			tracks = m
		}
	}
	for _, b := range d.playHist.Bundles {
		if b.VersionCode > bundles {
			bundles = b.VersionCode
		}
	}
	return
}

func (d *diagnoser) checkPlayVersionCodes() diagnoseCheck {
	if err := d.loadPlay(); err != nil {
		return d.fromErr(err, "google", "read Play versionCodes")
	}
	t, b := d.highestCodes()
	next := t
	if b > next {
		next = b
	}
	by := map[string]int64{}
	for _, r := range d.playHist.Releases {
		if m := maxCode(r.VersionCodes); m > by[r.Track] {
			by[r.Track] = m
		}
	}
	c := okCheck(fmt.Sprintf("the next upload needs versionCode > %d", next), map[string]any{"highest_on_tracks": t, "highest_uploaded": b, "next_must_exceed": next, "by_track": by})
	c.NetworkCall = true
	return c
}

// ── signing and artifacts ───────────────────────────────────────────────

type sigRef struct {
	Name  string `json:"name"`
	SHA1  string `json:"sha1"`
	TS    string `json:"ts,omitempty"`
	Match *bool  `json:"matches_bundle,omitempty"`
}

// signingReferences gathers every known SHA1 for the upload key.
func (d *diagnoser) signingReferences() (refs []sigRef, expectedTS, successTS string) {
	if v := play.NormalizeFingerprint(config.UploadKeySHA1(d.alias)); v != "" {
		refs = append(refs, sigRef{Name: "registry_upload_key_sha1", SHA1: v})
	}
	var wrong, success *journal.Record
	recs := d.loadJournal()
	for i := range recs { // newest first
		r := recs[i]
		if r.ErrorCode == apperr.CodePlayWrongSigningKey && wrong == nil && r.Fields["expected_sha1"] != "" {
			wrong = &recs[i]
		}
		if r.Command == "upload" && r.Outcome == journal.OutcomeOK && r.Mode != "dry-run" && r.Artifact != nil && r.Artifact.SignerSHA1 != "" && success == nil && journal.CanonStore(r.Store) == "google" {
			success = &recs[i]
		}
	}
	if wrong != nil {
		refs = append(refs, sigRef{Name: "play_expected_in_last_wrong_key_failure", SHA1: play.NormalizeFingerprint(wrong.Fields["expected_sha1"]), TS: wrong.TS})
		expectedTS = wrong.TS
	}
	if success != nil {
		refs = append(refs, sigRef{Name: "signer_of_last_successful_upload", SHA1: success.Artifact.SignerSHA1, TS: success.TS})
		successTS = success.TS
	}
	if d.matched != nil {
		if v := play.NormalizeFingerprint(d.matched.Fields["expected_sha1"]); v != "" {
			refs = append(refs, sigRef{Name: "play_expected_in_pasted_error", SHA1: v})
		}
	}
	return
}

func (d *diagnoser) checkKnownKeys() diagnoseCheck {
	refs, _, _ := d.signingReferences()
	ev := map[string]any{"references": refs}
	if refs == nil {
		ev["references"] = []sigRef{}
	}
	var pastedFound string
	if d.matched != nil {
		pastedFound = play.NormalizeFingerprint(d.matched.Fields["found_sha1"])
		if pastedFound != "" {
			ev["signed_with_per_pasted_error"] = pastedFound
		}
	}
	if len(refs) == 0 {
		return okCheck("no signing references recorded yet; appctl records the signer SHA1 of every Play upload from now on", ev)
	}
	// Do the references agree with each other?
	distinct := map[string]bool{}
	for _, r := range refs {
		if r.SHA1 != "" {
			distinct[r.SHA1] = true
		}
	}
	if pastedFound != "" {
		for _, r := range refs {
			if r.Name == "play_expected_in_pasted_error" || r.Name == "signer_of_last_successful_upload" || r.Name == "registry_upload_key_sha1" {
				if r.SHA1 != pastedFound {
					fix := "Sign the bundle with the upload key whose SHA1 is " + r.SHA1 + " (" + strings.ReplaceAll(r.Name, "_", " ") + "), then re-run `appctl diagnose <app> --aab FILE`."
					return failCheck(fmt.Sprintf("the failing bundle was signed with %s but the known upload key is %s", pastedFound, r.SHA1), apperr.CodePlayWrongSigningKey,
						"the bundle was signed with a key other than the registered Play upload key (expected "+r.SHA1+", got "+pastedFound+")", fix, ev,
						act("appctl capabilities --playbook wrong-signing-key", "ordered steps to re-sign with the right key"), act("appctl errors "+apperr.CodePlayWrongSigningKey, "cause and fix"))
				}
			}
		}
	}
	if len(distinct) > 1 {
		return warnCheck("the known upload-key SHA1 references disagree with each other", "the registry, Play's expected key and the last successful signer do not agree on one upload key SHA1",
			"Decide which key is the Play upload key (Play Console > App integrity > App signing) and correct the registry upload_key_sha1.", ev,
			act("appctl journal --app "+d.alias+" --command upload --limit 10", "uploads and their signer SHA1"))
	}
	return okCheck(fmt.Sprintf("%d reference(s) agree on one upload key SHA1", len(refs)), ev)
}

func (d *diagnoser) checkAABBundle() diagnoseCheck {
	if d.aab == "" {
		return skipCheck("pass --aab FILE to check a bundle")
	}
	info, err := play.ReadBundleInfo(d.aab)
	if err != nil {
		return failCheck("cannot read the bundle: "+oneLine(err.Error(), 160), apperr.CodeArtifactInvalid, "the file is not a valid Android App Bundle", "Rebuild the bundle (./gradlew bundleRelease) and pass the resulting .aab.", map[string]any{"file": filepath.Base(d.aab)})
	}
	ev := map[string]any{"file": filepath.Base(d.aab), "package": info.Package, "version_name": info.VersionName, "version_code": info.VersionCode}
	if d.haveApp && d.app.PlayPackage != "" && info.Package != d.app.PlayPackage {
		ev["registry_package"] = d.app.PlayPackage
		return failCheck(fmt.Sprintf("bundle package %s does not match the registry package %s", info.Package, d.app.PlayPackage), apperr.CodePlayPackageMismatch,
			"the bundle belongs to a different application id than the app in the registry", "Use the right app alias or rebuild with the correct applicationId.", ev, act("appctl errors "+apperr.CodePlayPackageMismatch, "cause and fix"))
	}
	if d.haveApp && d.playOKOrLoad() {
		t, b := d.highestCodes()
		hi := t
		if b > hi {
			hi = b
		}
		ev["highest_existing_version_code"] = hi
		used := false
		for _, bb := range d.playHist.Bundles {
			if bb.VersionCode == info.VersionCode {
				used = true
			}
		}
		if used || info.VersionCode <= hi {
			return failCheck(fmt.Sprintf("versionCode %d is not above the highest existing %d", info.VersionCode, hi), apperr.CodePlayVersionCodeUsed,
				fmt.Sprintf("versionCode %d was already used or is not higher than %d; Play rejects it", info.VersionCode, hi), "Bump versionCode in the app's build file to above "+fmt.Sprint(hi)+" and rebuild.", ev,
				act("appctl errors "+apperr.CodePlayVersionCodeUsed, "cause and fix"), act("appctl tracks "+d.alias, "current releases"))
		}
		return okCheck(fmt.Sprintf("package matches; versionCode %d is above the highest existing %d", info.VersionCode, hi), ev)
	}
	return okCheck(fmt.Sprintf("bundle is valid: %s %s (%d); Play state not compared", info.Package, info.VersionName, info.VersionCode), ev)
}

// playOKOrLoad loads the Play history when it is reachable (best effort).
func (d *diagnoser) playOKOrLoad() bool {
	if d.playHist != nil {
		return true
	}
	if c, ok := d.byName["play.access"]; ok && c.Verdict == "fail" {
		return false
	}
	return d.loadPlay() == nil
}

func (d *diagnoser) checkAABSigning() diagnoseCheck {
	if d.aab == "" {
		return skipCheck("pass --aab FILE to check the signing certificate")
	}
	signers, err := play.ReadBundleSigners(d.aab)
	if err != nil {
		return failCheck("cannot read the bundle signature: "+oneLine(err.Error(), 160), apperr.CodeArtifactInvalid, "the bundle's signature block cannot be parsed", "Re-sign the bundle with jarsigner/Gradle signingConfig.", map[string]any{"file": filepath.Base(d.aab)})
	}
	if len(signers) == 0 {
		return failCheck("the bundle is not signed (no META-INF/*.RSA|DSA|EC)", apperr.CodePlayWrongSigningKey, "an unsigned bundle is rejected by Play",
			"Sign the bundle with the Play upload key (Gradle signingConfig, or jarsigner).", map[string]any{"file": filepath.Base(d.aab), "signers": []play.Signer{}}, act("appctl capabilities --playbook wrong-signing-key", "ordered steps"))
	}
	s := signers[0]
	refs, expectedTS, successTS := d.signingReferences()
	for i := range refs {
		m := refs[i].SHA1 == s.SHA1
		refs[i].Match = &m
	}
	ev := map[string]any{"file": filepath.Base(d.aab), "bundle_sha1": s.SHA1, "bundle_sha256": s.SHA256, "subject": s.Subject, "certificate_expired": s.Expired, "signers": len(signers), "references": refs}
	if refs == nil {
		ev["references"] = []sigRef{}
	}
	if s.Expired {
		return failCheck("the signing certificate of the bundle has expired", apperr.CodePlayWrongSigningKey, "the bundle is signed with an expired certificate", "Sign with the current upload key.", ev)
	}
	get := func(name string) *sigRef {
		for i := range refs {
			if refs[i].Name == name {
				return &refs[i]
			}
		}
		return nil
	}
	staleExpected := expectedTS != "" && successTS != "" && successTS > expectedTS // a later upload worked, so the old complaint is history
	if r := get("play_expected_in_last_wrong_key_failure"); r != nil && !*r.Match && !staleExpected {
		return failCheck(fmt.Sprintf("bundle SHA1 %s is not the key Play expected (%s) in the last wrong-key failure", s.SHA1, r.SHA1), apperr.CodePlayWrongSigningKey,
			"the bundle is signed with a different key than the one Play expects ("+r.SHA1+")", "Re-sign the bundle with the upload key whose SHA1 is "+r.SHA1+".", ev,
			act("appctl capabilities --playbook wrong-signing-key", "ordered steps to re-sign"), act("appctl errors "+apperr.CodePlayWrongSigningKey, "cause and fix"))
	}
	if r := get("registry_upload_key_sha1"); r != nil && !*r.Match {
		return failCheck(fmt.Sprintf("bundle SHA1 %s differs from the registry upload_key_sha1 %s", s.SHA1, r.SHA1), apperr.CodePlayWrongSigningKey,
			"the bundle is signed with a key other than the app's registered upload key ("+r.SHA1+")", "Re-sign with the registered upload key, or correct upload_key_sha1 if the registry is outdated.", ev,
			act("appctl capabilities --playbook wrong-signing-key", "ordered steps to re-sign"))
	}
	if r := get("signer_of_last_successful_upload"); r != nil && !*r.Match {
		return warnCheck(fmt.Sprintf("bundle SHA1 %s differs from the signer of the last successful upload (%s)", s.SHA1, r.SHA1),
			"the bundle's signer differs from the key that last uploaded successfully ("+r.SHA1+"), so Play will probably reject it", "Sign with the key whose SHA1 is "+r.SHA1+", or confirm in Play Console that the upload key was rotated.", ev,
			act("appctl journal --app "+d.alias+" --command upload --limit 10", "previous uploads and their signer SHA1"))
	}
	if len(refs) == 0 {
		return warnCheck("no reference SHA1 to compare with (registry upload_key_sha1, a past wrong-key failure or a past successful upload)", "the bundle's signing key cannot be verified: nothing to compare it with",
			"Set APPCTL_UPLOAD_KEY_SHA1_<ALIAS> (or upload_key_sha1 in the registry) to the SHA1 shown in Play Console > App integrity > Upload key certificate.", ev)
	}
	return okCheck(fmt.Sprintf("bundle SHA1 %s matches all %d reference(s)", s.SHA1, len(refs)), ev)
}

func (d *diagnoser) readIPA() (altool.IPADetail, *diagnoseCheck) {
	det, err := altool.ReadIPADetail(d.ipa, d.now)
	if err != nil {
		c := failCheck("cannot read the archive: "+oneLine(err.Error(), 160), apperr.CodeArtifactInvalid, "the file is not a valid iOS app archive", "Re-export the archive (xcodebuild -exportArchive) and pass the resulting .ipa.", map[string]any{"file": filepath.Base(d.ipa)})
		return det, &c
	}
	return det, nil
}

func (d *diagnoser) checkIPAMetadata() diagnoseCheck {
	if d.ipa == "" {
		return skipCheck("pass --ipa FILE to check an archive")
	}
	det, bad := d.readIPA()
	if bad != nil {
		return *bad
	}
	ev := map[string]any{"file": filepath.Base(d.ipa), "bundle_id": det.BundleID, "version": det.Version, "build": det.Build}
	if det.Profile != nil {
		ev["team_id"] = det.Profile.TeamID
	}
	if det.BundleID == "" || det.Build == "" {
		return failCheck("the archive's Info.plist has no bundle id or build number", apperr.CodeArtifactInvalid, "Info.plist lacks CFBundleIdentifier/CFBundleVersion", "Re-export the archive from a valid Xcode project.", ev)
	}
	if d.haveApp && d.apple && d.ascApp == nil && d.app.ASCAppID != "" {
		if c, ok := d.byName["apple.app_record"]; !ok || c.Verdict == "pass" {
			if info, err := d.ascClient().GetApp(d.app.ASCAppID); err == nil {
				d.ascApp = info
			}
		}
	}
	if d.ascApp != nil {
		ev["asc_bundle_id"] = d.ascApp.BundleID
		if d.ascApp.BundleID != det.BundleID {
			return failCheck(fmt.Sprintf("archive bundle id %s is not the app's bundle id %s", det.BundleID, d.ascApp.BundleID), apperr.CodeArtifactInvalid,
				"the archive belongs to another App Store Connect app than the alias", "Use the right alias or fix PRODUCT_BUNDLE_IDENTIFIER in the Xcode project.", ev, act("appctl apps", "the registry"))
		}
	}
	return okCheck(fmt.Sprintf("%s %s (%s)", det.BundleID, det.Version, det.Build), ev)
}

func (d *diagnoser) checkIPABuildNumber() diagnoseCheck {
	if d.ipa == "" {
		return skipCheck("pass --ipa FILE to compare the build number")
	}
	det, bad := d.readIPA()
	if bad != nil {
		return skipCheck("archive unreadable (see ipa.metadata)")
	}
	if !d.haveApp || d.app.ASCAppID == "" {
		return skipCheck("needs an app with an App Store Connect id to compare build numbers")
	}
	if err := d.loadBuilds(); err != nil {
		return d.fromErr(err, "apple", "list builds")
	}
	highest, highestAny := "", ""
	for _, b := range d.builds {
		if b.Version == det.Version && (highest == "" || cmpBuild(b.Number, highest) > 0) {
			highest = b.Number
		}
		if highestAny == "" || cmpBuild(b.Number, highestAny) > 0 {
			highestAny = b.Number
		}
	}
	ev := map[string]any{"ipa_version": det.Version, "ipa_build": det.Build, "highest_build_same_version": highest, "highest_build_any_version": highestAny}
	if highest != "" && cmpBuild(det.Build, highest) <= 0 {
		return failCheck(fmt.Sprintf("build %s is not higher than the existing build %s of version %s", det.Build, highest, det.Version), apperr.CodeASCBuildNumberNotHigher,
			fmt.Sprintf("build number %s was already used (highest is %s) for version %s; App Store Connect rejects it", det.Build, highest, det.Version),
			"Set CFBundleVersion above "+highest+" and re-export.", ev, act("appctl errors "+apperr.CodeASCBuildNumberNotHigher, "cause and fix"), act("appctl builds "+d.alias, "all builds"))
	}
	if err := d.loadVersions(); err == nil {
		for _, v := range d.versions {
			if v.VersionString == det.Version && (v.State == "READY_FOR_SALE" || v.State == "REPLACED_WITH_NEW_VERSION") {
				ev["version_state"] = v.State
				return warnCheck(fmt.Sprintf("version %s is already %s; a new build for a released version train is refused", det.Version, v.State),
					"the archive's marketing version "+det.Version+" is already live/released, so Apple will not accept more builds for it", "Bump CFBundleShortVersionString to a new version.", ev)
			}
		}
	}
	return okCheck(fmt.Sprintf("build %s is higher than the existing %s for version %s", det.Build, orDash(highest), det.Version), ev)
}

func (d *diagnoser) checkIPAProfile() diagnoseCheck {
	if d.ipa == "" {
		return skipCheck("pass --ipa FILE to check the embedded provisioning profile")
	}
	det, bad := d.readIPA()
	if bad != nil {
		return skipCheck("archive unreadable (see ipa.metadata)")
	}
	if det.Profile == nil {
		return failCheck("no embedded provisioning profile: "+det.ProfileErr, apperr.CodeIOSProfileMismatch, "the archive carries no provisioning profile, so it was not signed for distribution",
			"Export with method app-store-connect and a valid App Store profile.", map[string]any{"file": filepath.Base(d.ipa)}, act("appctl errors "+apperr.CodeIOSProfileMismatch, "cause and fix"))
	}
	p := det.Profile
	ev := map[string]any{"name": p.Name, "type": p.Type, "team_id": p.TeamID, "team_name": p.TeamName, "application_identifier": p.AppID, "expires_at": p.ExpiresAt, "days_left": p.DaysLeft, "expired": p.Expired, "certificates": p.Certificates, "uuid": p.UUID}
	na := []apperr.NextAction{act("appctl errors "+apperr.CodeIOSProfileMismatch, "cause and fix"), act("appctl signing profiles list", "profiles known to App Store Connect")}
	switch {
	case p.Expired:
		return failCheck(fmt.Sprintf("the embedded profile %q expired %d day(s) ago", p.Name, -p.DaysLeft), apperr.CodeIOSProfileMismatch,
			fmt.Sprintf("the provisioning profile %q embedded in the archive has expired", p.Name), "Regenerate the App Store profile (Xcode automatic signing or developer.apple.com) and re-export the archive.", ev, na...)
	case p.Type != "app-store":
		return failCheck(fmt.Sprintf("the embedded profile %q is of type %s, not app-store", p.Name, p.Type), apperr.CodeIOSProfileMismatch,
			fmt.Sprintf("the archive was exported with a %s profile; only an App Store distribution profile can be uploaded", p.Type), "Re-export with method app-store-connect.", ev, na...)
	}
	for _, c := range p.Certificates {
		if c.Expired {
			return failCheck(fmt.Sprintf("the profile embeds an expired certificate (%s)", c.Subject), apperr.CodeIOSProfileMismatch, "the profile's signing certificate has expired", "Regenerate the profile with a valid Distribution certificate.", ev, na...)
		}
	}
	if det.BundleID != "" && p.AppID != "" && !strings.HasSuffix(p.AppID, "."+det.BundleID) && !strings.HasSuffix(p.AppID, ".*") {
		return failCheck(fmt.Sprintf("the profile's application identifier %s does not cover bundle id %s", p.AppID, det.BundleID), apperr.CodeIOSProfileMismatch, "the profile was made for another bundle id", "Use the App Store profile of this bundle id.", ev, na...)
	}
	if p.DaysLeft <= 30 {
		return warnCheck(fmt.Sprintf("the embedded profile expires in %d days", p.DaysLeft), "the embedded provisioning profile expires within 30 days", "Regenerate it before the date.", ev, na...)
	}
	return okCheck(fmt.Sprintf("profile %q (%s), team %s, %d days left", p.Name, p.Type, p.TeamID, p.DaysLeft), ev)
}

// ── journal ─────────────────────────────────────────────────────────────

func (d *diagnoser) checkJournalFailures() diagnoseCheck {
	recs := d.loadJournal()
	if d.journalErr != nil {
		return skipCheck("the journal is unavailable: " + oneLine(d.journalErr.Error(), 120))
	}
	unresolved := d.unresolvedFailures()
	var rows []map[string]any
	newestCode := ""
	for _, r := range recs {
		if r.ErrorCode == "" || r.Mode == "dry-run" || unresolved[r.ErrorCode] == 0 {
			continue
		}
		if len(rows) < 5 {
			rows = append(rows, map[string]any{"ts": r.TS, "command": r.Command, "mode": r.Mode, "error_code": r.ErrorCode, "message": oneLine(r.ErrorMessage, 160)})
		}
		if newestCode == "" {
			newestCode = r.ErrorCode
		}
	}
	ev := map[string]any{"records_for_app": len(recs), "unresolved_by_code": unresolved, "recent": rows}
	if newestCode == "" {
		return okCheck(fmt.Sprintf("no unresolved failures in the last 30 days (%d journal record(s) for this app)", len(recs)), ev)
	}
	e := apperr.Lookup(newestCode)
	var na []apperr.NextAction
	cause, fix := "an earlier appctl command failed and was never followed by a success", ""
	if e != nil {
		cause, fix = e.Summary, e.Hint
		na = append(na, act("appctl errors "+e.Code, "cause, confirmation and fix"))
	}
	na = append(na, act("appctl history "+d.alias, "the timeline around the failure"))
	c := warnCheck(fmt.Sprintf("unresolved failure: %s (%d recorded)", newestCode, unresolved[newestCode]), cause, fix, ev, na...)
	c.ErrorCode = newestCode
	return c
}

func (d *diagnoser) checkAgeRating() diagnoseCheck {
	infos, err := d.ascClient().ListAppInfos(d.app.ASCAppID)
	if err != nil {
		return d.fromErr(err, "apple", "list appInfos")
	}
	for _, i := range infos {
		if i.State != editableAppInfoState {
			continue
		}
		ar, err := d.ascClient().AgeRatingDeclaration(i.ID)
		if err != nil {
			return d.fromErr(err, "apple", "read the age rating declaration")
		}
		unset := ar.UnsetRequired()
		ev := map[string]any{"app_info_id": i.ID, "declaration_id": ar.ID, "fields": len(ar.Attributes), "unset": unset, "unset_optional": diffStrings(ar.Unset(), unset)}
		if len(unset) > 0 {
			// A past or pasted ASC_AGE_RATING_INCOMPLETE proves Apple blocks on it: fail. Otherwise Apple
			// may still accept it (the required set changes over time), so it is a warning.
			confirmed := d.unresolvedFailures()[apperr.CodeASCAgeRatingIncomplete] > 0 || (d.matched != nil && d.matched.Code == apperr.CodeASCAgeRatingIncomplete)
			sum := "age rating has unset field(s): " + strings.Join(unset, ", ")
			cause := "the age rating questionnaire has unset field(s) (" + strings.Join(unset, ", ") + "); App Store Connect can refuse the review submission with a misleading 'This resource cannot be reviewed'"
			fix := "Set each unset field: `appctl age-rating set " + d.alias + " --field " + unset[0] + " --value false --yes` (true if the app has that content)."
			na := []apperr.NextAction{act("appctl age-rating get "+d.alias, "all age-rating fields"), act("appctl errors "+apperr.CodeASCAgeRatingIncomplete, "cause and fix")}
			var c diagnoseCheck
			if confirmed {
				c = failCheck(sum, apperr.CodeASCAgeRatingIncomplete, cause, fix, ev, na...)
			} else {
				c = warnCheck(sum, cause, fix, ev, na...)
				c.ErrorCode = apperr.CodeASCAgeRatingIncomplete
			}
			c.NetworkCall = true
			return c
		}
		c := okCheck(fmt.Sprintf("all %d age-rating fields are set", len(ar.Attributes)), ev)
		c.NetworkCall = true
		return c
	}
	c := okCheck("no appInfo is being prepared; age rating needs no edit", map[string]any{"app_info_states": infos})
	c.NetworkCall = true
	return c
}

func (d *diagnoser) checkUnansweredReviews() diagnoseCheck {
	d.ascCalls++
	revs, err := d.ascClient().ListReviewDetails(d.app.ASCAppID, asc.ReviewQuery{Limit: 100})
	if err != nil {
		return softPermission(d.fromErr(err, "apple", "list customer reviews"))
	}
	var low []string
	for _, r := range revs {
		if !r.HasResponse && r.Rating > 0 && r.Rating <= 2 {
			low = append(low, r.ID)
		}
	}
	if len(low) > 5 {
		low = low[:5]
	}
	n := 0
	for _, r := range revs {
		if !r.HasResponse && r.Rating > 0 && r.Rating <= 2 {
			n++
		}
	}
	ev := map[string]any{"reviews_checked": len(revs), "unanswered_low_rated": n, "sample_ids": low}
	c := okCheck(fmt.Sprintf("no unanswered 1-2 star reviews among the latest %d", len(revs)), ev)
	if n > 0 {
		c = warnCheck(fmt.Sprintf("%d unanswered 1-2 star review(s)", n), "low-rated reviews have no developer response (not a publishing blocker; replying can improve the rating)",
			"Reply publicly: see the respond-to-reviews playbook.", ev, act("appctl reviews list "+d.alias+" --unanswered --rating 1", "unanswered 1-star reviews"), act("appctl capabilities --playbook respond-to-reviews", "ordered steps to reply"))
	}
	c.NetworkCall = true
	return c
}

func diffStrings(all, remove []string) []string {
	rm := map[string]bool{}
	for _, r := range remove {
		rm[r] = true
	}
	out := []string{}
	for _, a := range all {
		if !rm[a] {
			out = append(out, a)
		}
	}
	return out
}

// diagPlayReports probes the Play bulk-reports bucket; tests replace it.
var diagPlayReports = func(ctx context.Context) error {
	c, err := playReportClient()
	if err != nil {
		return err
	}
	return c.ProbeReportsBucket()
}

func (d *diagnoser) checkPlayReportsBucket() diagnoseCheck {
	if err := diagPlayReports(d.ctx); err != nil {
		if herr := playReportsErr(err); herr != err {
			bucketID, bucketSrc := play.ReportsBucket()
			c := failCheck("the service account cannot list the Play bulk-reports bucket (GCS 403): installs, acquisition, crash, earnings and sales reports will fail", apperr.CodeHumanActionRequired,
				"GCS answers 403 both when the service account lacks the Play Console permission \"View app information and download bulk reports (read-only)\" (storage.objects.list) or has not received it yet (up to 24 hours), and when the bucket id is wrong; appctl cannot tell which and never guesses a bucket id",
				"Human step: "+playReportsGrantStep(), map[string]any{"missing_grant": "View app information and download bulk reports (read-only)", "gcs_permission": "storage.objects.list", "bucket": bucketID, "bucket_source": bucketSrc,
					"possible_causes": []string{"grant not propagated yet (retry; up to 24 hours)", "wrong bucket id (Play Console > Download reports > Copy Cloud Storage URI, then export PLAY_REPORTS_BUCKET)"}},
				act(asciiHelpHumanSteps, "the exact Play Console step"), act("appctl diagnose --store google", "re-check after the change"))
			c.NetworkCall = true
			return c
		}
		c := d.fromErr(err, "google", "list the Play bulk-reports bucket")
		c.NetworkCall = true
		return c
	}
	bid, bsrc := play.ReportsBucket()
	c := okCheck("the service account can list the Play bulk-reports bucket", map[string]any{"grant": "View app information and download bulk reports (read-only)", "bucket": bid, "bucket_source": bsrc})
	c.NetworkCall = true
	return c
}

// lookPath is a seam for tool discovery.
var lookPath = exec.LookPath

func (d *diagnoser) checkBundletool() diagnoseCheck {
	p, err := lookPath("bundletool")
	if err != nil {
		return warnCheck("bundletool is not installed: AAB inspection and APK size estimates are unavailable", "bundletool is not on PATH", "brew install bundletool (macOS) or download bundletool.jar and put a bundletool wrapper on PATH",
			map[string]any{"bundletool": false}, act("appctl project check <app>", "per-app profile checks, including bundletool"))
	}
	return okCheck("bundletool found: "+filepath.Base(p), map[string]any{"bundletool": true})
}
