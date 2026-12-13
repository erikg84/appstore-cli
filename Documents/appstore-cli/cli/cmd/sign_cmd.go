package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

var keychainLockedRe = regexp.MustCompile(`(?i)errSecInternalComponent|User interaction is not allowed|keychain.*(is )?locked`)

type signStep struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pending | done | blocked | failed | skipped
	Detail string `json:"detail,omitempty"`
}

type humanBlock struct {
	Step          string   `json:"step"`
	Reason        string   `json:"reason"`
	HumanActions  []string `json:"human_actions"`
	ResumeCommand string   `json:"resume_command"`
}

type signState struct {
	ID        string          `json:"id"`
	App       string          `json:"app"`
	Archive   string          `json:"archive"`
	Host      string          `json:"host"`
	RemoteDir string          `json:"remote_dir"`
	Out       string          `json:"out"`
	IPA       string          `json:"ipa,omitempty"`
	Done      map[string]bool `json:"done"`
}

type signResult struct {
	App       string         `json:"app"`
	RunID     string         `json:"run_id"`
	Host      string         `json:"host"`
	Archive   string         `json:"archive"`
	IPA       string         `json:"ipa,omitempty"`
	Preflight []projectCheck `json:"preflight"`
	Artifacts []artifactRef  `json:"artifacts"`
	HostCheck *hostCheck     `json:"host_check,omitempty"`
	Steps     []signStep     `json:"steps"`
	Plan      []string       `json:"plan,omitempty"`
	Blocked   *humanBlock    `json:"blocked,omitempty"`
	Validated bool           `json:"validated"`
	LogTail   string         `json:"log_tail,omitempty"`
	Next      []string       `json:"next,omitempty"`
}

func signDir(id string) string { return filepath.Join(journal.Dir(), "sign", id) }

func (s *signState) save() {
	_ = os.MkdirAll(signDir(s.ID), 0o700)
	raw, _ := json.MarshalIndent(s, "", "  ")
	_ = os.WriteFile(filepath.Join(signDir(s.ID), "state.json"), raw, 0o600)
}

func loadSignState(id string) (*signState, error) {
	raw, err := os.ReadFile(filepath.Join(signDir(id), "state.json"))
	if err != nil {
		return nil, apperr.Usage("no sign run %q under %s", id, filepath.Join(journal.Dir(), "sign"))
	}
	var s signState
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	if s.Done == nil {
		s.Done = map[string]bool{}
	}
	return &s, nil
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func exportOptionsPlist(teamID string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>method</key><string>app-store-connect</string>
<key>signingStyle</key><string>automatic</string>
<key>teamID</key><string>` + teamID + `</string>
<key>destination</key><string>export</string>
<key>uploadSymbols</key><true/>
</dict></plist>
`
}

// signPreflight proves the account already has what automatic signing needs;
// appctl never creates certificates or profiles (the account caps Distribution certs at 3).
func signPreflight(alias string, p config.Profile, host, archive string, probe bool) []projectCheck {
	var out []projectCheck
	add := func(n, v, s, fix, code string) {
		out = append(out, projectCheck{Name: n, Verdict: v, Summary: s, Fix: fix, Code: code})
	}
	i := p.IOS
	if i == nil || i.BundleID == "" {
		add("profile.ios", "fail", "no iOS bundle id in the profile", "appctl project set "+alias+" --bundle-id <id> --yes", apperr.CodeProjectCheckFailed)
		return out
	}
	if i.TeamID == "" {
		add("profile.team_id", "fail", "no team id in the profile (needed for ExportOptions.plist)", "appctl project set "+alias+" --team-id <TEAMID> --yes", apperr.CodeProjectCheckFailed)
	} else {
		add("profile.team_id", "pass", i.TeamID, "", "")
	}
	if archive != "" {
		if m, _ := filepath.Glob(filepath.Join(archive, "Products", "Applications", "*.app", "Info.plist")); len(m) == 0 {
			add("archive.valid", "fail", "no app inside "+archive, "appctl build ios "+alias, apperr.CodeBuildArtifactMismatch)
		} else if info := altool.ParseInfoPlist([]byte(readOrEmpty(m[0]))); info.BundleID != i.BundleID {
			add("archive.valid", "fail", fmt.Sprintf("archive bundle id %s != profile %s", info.BundleID, i.BundleID), "rebuild: appctl build ios "+alias, apperr.CodeBuildArtifactMismatch)
		} else {
			add("archive.valid", "pass", fmt.Sprintf("%s %s build %s", info.BundleID, info.Version, info.Build), "", "")
		}
	}
	creds := config.Load()
	if creds.ASCKeyID == "" || creds.ASCIssuerID == "" || !fileExists(creds.ASCKeyFile) {
		add("asc.credentials", "fail", "ASC_KEY_ID / ASC_ISSUER_ID / ASC_KEY_FILE are not all set (key file must exist)", "export ASC_KEY_FILE, ASC_KEY_ID, ASC_ISSUER_ID", apperr.CodeMissingCredentials)
		return out
	}
	add("asc.credentials", "pass", "ASC key configured (values not shown)", "", "")
	client := newASCClient()
	certs, err := client.ListCertificates()
	if err != nil {
		add("signing.certs", "fail", "cannot list certificates: "+oneLine(err.Error(), 100), "appctl signing certs list", apperr.Classify(err, "apple", nil).Code)
		return out
	}
	dist := 0
	for _, c := range certs {
		if isDistribution(c) && isActiveCert(c) {
			dist++
		}
	}
	if dist == 0 {
		add("signing.certs", "fail", "no active Distribution certificate; appctl will not create one (cap is 3)", "appctl signing certs list; a human installs an existing Distribution .p12 on the signing host", apperr.CodeSignPreconditionFailed)
	} else {
		add("signing.certs", "pass", fmt.Sprintf("%d active Distribution certificate(s) of the 3 allowed", dist), "", "")
	}
	profs, err := client.ListProfiles()
	if err != nil {
		add("signing.profiles", "fail", "cannot list profiles: "+oneLine(err.Error(), 100), "appctl signing profiles list", apperr.Classify(err, "apple", nil).Code)
		return out
	}
	active := 0
	for _, pr := range profs {
		if pr.BundleID == i.BundleID && strings.Contains(pr.Type, "APP_STORE") && pr.State == "ACTIVE" {
			active++
		}
	}
	if active > 1 {
		add("signing.clutter", "fail", fmt.Sprintf("%d ACTIVE App Store profiles for %s: duplicate clutter (a past automation created extras); remove the duplicates before signing", active, i.BundleID), "appctl signing profiles list; appctl signing profiles delete <id> --yes", apperr.CodeSignPreconditionFailed)
	}
	if active == 0 {
		add("signing.profiles", "fail", "no ACTIVE App Store provisioning profile for "+i.BundleID+"; appctl will not create one", "appctl signing profiles list; a human creates the profile in the developer portal", apperr.CodeSignPreconditionFailed)
	} else {
		add("signing.profiles", "pass", fmt.Sprintf("%d active App Store profile(s) for %s", active, i.BundleID), "", "")
	}
	if probe {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if _, err := runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=8", host, "true"}, Quiet: true}); err != nil {
			add("host.reachable", "fail", "ssh to "+host+" failed", "ssh -o BatchMode=yes "+host+" true", apperr.CodeSignHostUnreachable)
			return out
		}
		add("host.reachable", "pass", host, "", "")
		keyPath := remoteKeyPath(creds)
		if _, err := runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", host, "test -f " + shq(keyPath)}, Quiet: true}); err != nil {
			add("host.asc_key", "fail", "the ASC API key file is not on "+host+" at "+keyPath, fmt.Sprintf("scp \"$ASC_KEY_FILE\" %s:%s   (a human copies the key; appctl never moves key files)", host, keyPath), apperr.CodeMissingCredentials)
		} else {
			add("host.asc_key", "pass", "ASC key present on "+host, "", "")
		}
	}
	return out
}

func remoteKeyPath(c config.Credentials) string {
	if v := os.Getenv("APPCTL_SIGN_REMOTE_KEY_FILE"); v != "" {
		return v
	}
	return "$HOME/private_keys/AuthKey_" + c.ASCKeyID + ".p8"
}

func newSignCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "sign", Short: "Sign release artifacts on the right host (iOS: export an IPA on the signing host)",
		Long: "Signing pipelines that need another host. iOS signing happens on the Mac that holds the Distribution identity; appctl ships the archive there over ssh, exports with automatic signing and the App Store Connect API key, brings the IPA back and validates it with Apple."}
	cmd.AddCommand(newSignIOS())
	return cmd
}

func newSignIOS() *cobra.Command {
	var archive, host, resume, out string
	var yes, dryRun, checkHost bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use: "ios [app]", Short: "Ship an archive to the signing host, exportArchive with automatic signing, fetch and validate the IPA", Args: cobra.MaximumNArgs(1),
		Long: `Turns an unsigned .xcarchive (appctl build ios) into a validated, signed IPA:

  0. preflight (read-only, runs even without --yes): the archive's bundle id, the ASC key, at least one active Distribution
     certificate (appctl never creates one; the account cap is 3) and an ACTIVE App Store profile for the bundle id (never created
     either), ssh to the host and the API key file on it. Anything missing REFUSES with the exact fix.
  1. tar the archive and copy it to the signing host (scp)
  2. generate ExportOptions.plist (method app-store-connect, automatic signing, the profile's team id) and copy it
  3. ssh <host>: xcodebuild -exportArchive -allowProvisioningUpdates -authenticationKeyPath/ID/IssuerID (key id/issuer come from
     ASC_KEY_ID/ASC_ISSUER_ID and are sent over the ssh stdin, not in a process list; nothing secret is printed or journaled)
  4. copy the IPA back, verify bundle id / version / build and the embedded profile (app-store type, not expired)
  5. appctl upload --validate-only equivalent (altool --validate-app): Apple validates, nothing is delivered

LOCKED KEYCHAIN: if the export fails with errSecInternalComponent / "User interaction is not allowed" the run STOPS with error
HUMAN_ACTION_REQUIRED and result.blocked holding the exact command for the human owner, e.g.
  ssh -t mac-studio 'security unlock-keychain ~/Library/Keychains/login.keychain-db'
then: appctl sign ios --resume <run-id> --yes. Only the owner types that password. Without --yes the plan and preflight are printed.`,
		Example: `  appctl sign ios cabinet-doors --archive ~/.local/state/appctl/builds/bld-1/iosApp.xcarchive
  appctl sign ios cabinet-doors --archive iosApp.xcarchive --host mac-studio --yes
  appctl sign ios --resume sign-20261213-101500-ab12 --yes   # after the human unlocked the keychain`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("sign ios"); err != nil {
				return die(err)
			}
			if err := noServer("sign ios"); err != nil {
				return die(err)
			}
			res, err := runSignIOS(signOpts{App: firstArg(args), Archive: archive, Host: host, Resume: resume, Out: out, Yes: yes, DryRun: dryRun, CheckHost: checkHost, Timeout: timeout})
			if err != nil {
				return err
			}
			return render(res, func() {
				if res.HostCheck != nil {
					fmt.Printf("host %s ready: keychain unlocked, identity %s\n", res.Host, res.HostCheck.Identity)
					return
				}
				if res.IPA == "" {
					fmt.Println("DRY RUN: preflight passed; steps that --yes would run:")
					for _, s := range res.Plan {
						fmt.Println("  -", s)
					}
					return
				}
				fmt.Printf("signed and validated %s\n  ipa %s\n", res.App, res.IPA)
			})
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&checkHost, "check-host", false, "Only test (without prompting) that the signing host is reachable, its login keychain is unlocked and a Distribution identity is present")
	fl.StringVar(&archive, "archive", "", "Unsigned .xcarchive from appctl build ios")
	fl.StringVar(&host, "host", "", "ssh alias of the signing host (default: the profile's signing_host, else mac-studio)")
	fl.StringVar(&resume, "resume", "", "Resume sign run <id> (after a human step)")
	fl.StringVar(&out, "out", "", "Directory for the IPA (default $APPCTL_HOME/sign/<run-id>)")
	fl.BoolVar(&yes, "yes", false, "Run the pipeline (default: preflight and plan only)")
	fl.BoolVar(&dryRun, "dry-run", false, "Preflight and plan only")
	fl.DurationVar(&timeout, "timeout", 60*time.Minute, "Overall time limit")
	return cmd
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return oneLine(lines[len(lines)-1], 200)
}

func firstArg(a []string) string {
	if len(a) > 0 {
		return a[0]
	}
	return ""
}

type signOpts struct {
	App, Archive, Host, Resume, Out string
	Yes, DryRun, CheckHost          bool
	Timeout                         time.Duration
}

// runSignIOS is the iOS signing pipeline (shared by `sign ios` and `release run`).
func runSignIOS(o signOpts) (res signResult, err error) {
	jobDone := startJob("sign ios", o.App)
	defer func() { jobDone(err) }()
	archive, host, resume, out, yes, dryRun, timeout := o.Archive, o.Host, o.Resume, o.Out, o.Yes, o.DryRun, o.Timeout
	setStore("apple")
	var st *signState
	var alias string
	if resume != "" {
		if st, err = loadSignState(resume); err != nil {
			return res, die(err)
		}
		alias, archive, host = st.App, st.Archive, st.Host
	} else {
		if o.App == "" || (archive == "" && !o.CheckHost) {
			return res, die(apperr.Usage("pass <app> and --archive (or --resume <run-id>)"))
		}
		alias = o.App
	}
	alias, _, err = registryApp(alias)
	if err != nil {
		return res, die(err)
	}
	p, err := loadProfile(alias)
	if err != nil {
		return res, die(err)
	}
	if p.IOS == nil {
		return res, die(apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for app %q on host %s: it has no iOS section", alias, config.HostAlias()))
	}
	if host == "" {
		host = orDefault(p.IOS.SigningHost, "mac-studio")
	}
	if o.CheckHost {
		hc := checkSigningHost(host, p)
		res = signResult{App: alias, Host: host, Steps: []signStep{}, Preflight: []projectCheck{}, HostCheck: &hc}
		setMode(envelope.ModeRead)
		if !hc.Ready {
			cur.result, cur.hasResult = res, true
			e := apperr.Newf(apperr.CodeSignPreconditionFailed, "signing precondition failed: host %s is not ready: %s", host, hc.Reason)
			e.NextActions = hc.nextActions(host, alias)
			return res, die(e)
		}
		return res, nil
	}
	if st == nil {
		absArchive, _ := filepath.Abs(archive)
		st = &signState{ID: "sign-" + strings.TrimPrefix(cur.id, "run-"), App: alias, Archive: absArchive, Host: host, Out: out, Done: map[string]bool{}}
		st.RemoteDir = "/tmp/appctl-" + st.ID
		if st.Out == "" {
			st.Out = signDir(st.ID)
		}
	}
	yesNow := yes && !dryRun
	markNeedsYes(yes, dryRun)
	res = signResult{App: alias, RunID: st.ID, Host: host, Archive: st.Archive, Steps: []signStep{}}
	res.Preflight = signPreflight(alias, p, host, st.Archive, yesNow)
	for _, c := range res.Preflight {
		if c.Verdict == "fail" {
			setMode(envelope.ModeDryRun)
			cur.result, cur.hasResult = res, true
			code := orDefault(c.Code, apperr.CodeSignPreconditionFailed)
			e := apperr.Newf(code, "signing precondition failed: %s: %s", c.Name, c.Summary)
			if code != apperr.CodeSignPreconditionFailed {
				e = apperr.Newf(code, "%s", c.Summary)
			}
			if c.Fix != "" {
				e.NextActions = []apperr.NextAction{{Command: c.Fix, Why: c.Name}}
			}
			return res, die(e)
		}
	}
	creds := config.Load()
	keyPath := remoteKeyPath(creds)
	rdir := st.RemoteDir
	archBase := filepath.Base(st.Archive)
	res.Plan = []string{
		fmt.Sprintf("tar -czf <tmp>/archive.tgz -C %s %s && scp it to %s:%s/", filepath.Dir(st.Archive), archBase, host, rdir),
		fmt.Sprintf("scp ExportOptions.plist (method app-store-connect, automatic signing, team %s) to %s:%s/", p.IOS.TeamID, host, rdir),
		fmt.Sprintf("ssh %s: xcodebuild -exportArchive -archivePath %s/%s -exportPath %s/export -exportOptionsPlist %s/ExportOptions.plist -allowProvisioningUpdates -authenticationKeyPath <remote key> -authenticationKeyID $ASC_KEY_ID -authenticationKeyIssuerID $ASC_ISSUER_ID", host, rdir, archBase, rdir, rdir),
		fmt.Sprintf("scp %s:%s/export/*.ipa -> %s ; verify bundle id/version/build/profile ; altool --validate-app", host, rdir, st.Out),
	}
	if !yesNow {
		setMode(envelope.ModeDryRun)
		return res, nil
	}
	setMode(envelope.ModeApplied)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	logf := filepath.Join(signDir(st.ID), "sign.log")
	sshArgs := func(rcmd string) []string { return []string{"-o", "BatchMode=yes", host, rcmd} }
	step := func(name string, fn func() error) error {
		if st.Done[name] {
			res.Steps = append(res.Steps, signStep{Name: name, Status: "skipped", Detail: "already done in this run"})
			return nil
		}
		progress("sign ios %s: %s ...", alias, name)
		err := fn()
		s := signStep{Name: name, Status: "done"}
		if err != nil {
			s.Status, s.Detail = "failed", oneLine(err.Error(), 160)
		} else {
			st.Done[name] = true
			st.save()
		}
		res.Steps = append(res.Steps, s)
		journalPhase("sign ios:"+name, alias, "apple", envelope.ModeApplied, err, "run "+st.ID, "host "+host)
		return err
	}
	st.save()
	finishFail := func(e error) error {
		cur.result, cur.hasResult = res, true
		note("sign run " + st.ID)
		return die(e)
	}
	if err := step("ship", func() error {
		tgz := filepath.Join(signDir(st.ID), "archive.tgz")
		if _, err := runProc(ctx, procSpec{Name: "tar", Args: []string{"-czf", tgz, "-C", filepath.Dir(st.Archive), archBase}, Log: logf, Quiet: true}); err != nil {
			return err
		}
		if _, err := runProc(ctx, procSpec{Name: "ssh", Args: sshArgs("mkdir -p " + shq(rdir)), Log: logf, Quiet: true}); err != nil {
			return apperr.Newf(apperr.CodeSignHostUnreachable, "signing host %s unreachable: %v", host, err)
		}
		if _, err := runProc(ctx, procSpec{Name: "scp", Args: []string{"-o", "BatchMode=yes", tgz, host + ":" + rdir + "/archive.tgz"}, Log: logf, Label: "scp archive"}); err != nil {
			return err
		}
		_, err := runProc(ctx, procSpec{Name: "ssh", Args: sshArgs("cd " + shq(rdir) + " && tar -xzf archive.tgz && rm archive.tgz"), Log: logf, Quiet: true})
		return err
	}); err != nil {
		return res, finishFail(err)
	}
	if err := step("options", func() error {
		local := filepath.Join(signDir(st.ID), "ExportOptions.plist")
		if err := os.WriteFile(local, []byte(exportOptionsPlist(p.IOS.TeamID)), 0o600); err != nil {
			return err
		}
		_, err := runProc(ctx, procSpec{Name: "scp", Args: []string{"-o", "BatchMode=yes", local, host + ":" + rdir + "/ExportOptions.plist"}, Log: logf, Quiet: true})
		return err
	}); err != nil {
		return res, finishFail(err)
	}
	blocked := false
	err = step("export", func() error {
		script := fmt.Sprintf("cd %s && rm -rf export && xcodebuild -exportArchive -archivePath %s -exportPath export -exportOptionsPlist ExportOptions.plist -allowProvisioningUpdates -authenticationKeyPath \"%s\" -authenticationKeyID \"$ASC_KEY_ID\" -authenticationKeyIssuerID \"$ASC_ISSUER_ID\"\n",
			shq(rdir), shq(archBase), keyPath)
		pre := fmt.Sprintf("ASC_KEY_ID=%s ASC_ISSUER_ID=%s\nexport ASC_KEY_ID ASC_ISSUER_ID\n", shq(creds.ASCKeyID), shq(creds.ASCIssuerID))
		r, err := runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", host, "bash -s"}, Stdin: pre + script, Log: logf, Label: "xcodebuild -exportArchive"})
		res.LogTail = r.Tail
		if err != nil {
			if keychainLockedRe.MatchString(r.Tail) {
				blocked = true
				return apperr.Newf(apperr.CodeIOSKeychainLocked, "codesign: errSecInternalComponent on %s (login keychain locked)", host)
			}
			return apperr.Newf(apperr.CodeSignExportFailed, "exportArchive failed on %s: %s", host, lastLine(r.Tail))
		}
		return nil
	})
	if blocked {
		unlock := fmt.Sprintf("ssh -t %s 'security unlock-keychain ~/Library/Keychains/login.keychain-db'", host)
		resumeCmd := fmt.Sprintf("appctl sign ios --resume %s --yes", st.ID)
		res.Blocked = &humanBlock{Step: "export", Reason: "the login keychain on " + host + " is locked (errSecInternalComponent); only the owner may type its password",
			HumanActions: []string{unlock}, ResumeCommand: resumeCmd}
		res.Steps[len(res.Steps)-1].Status = "blocked"
		e := apperr.Newf(apperr.CodeHumanActionRequired, "human action required: unlock the login keychain on %s, then run %s", host, resumeCmd)
		e.NextActions = []apperr.NextAction{{Command: unlock, Why: "HUMAN: unlock the login keychain on the signing host (type the password yourself)"}, {Command: resumeCmd, Why: "resume the export after the unlock"}}
		cur.result, cur.hasResult = res, true
		note("sign run " + st.ID + " blocked: keychain locked")
		return res, die(e)
	}
	if err != nil {
		return res, finishFail(err)
	}
	if err := step("fetch", func() error {
		if err := os.MkdirAll(st.Out, 0o700); err != nil {
			return err
		}
		r, err := hostRun(ctx, host, "find "+shq(rdir+"/export")+" -maxdepth 1 -type f -name '*.ipa' | head -1\n")
		if err != nil {
			return fmt.Errorf("no IPA in %s/export on %s", rdir, host)
		}
		remote := strings.TrimSpace(strings.Split(strings.TrimSpace(r.Tail), "\n")[0])
		st.IPA = filepath.Join(st.Out, filepath.Base(remote))
		_, err = runProc(ctx, procSpec{Name: "scp", Args: []string{"-o", "BatchMode=yes", host + ":" + remote, st.IPA}, Log: logf, Label: "scp ipa"})
		return err
	}); err != nil {
		return res, finishFail(err)
	}
	res.IPA = st.IPA
	res.Artifacts = append(res.Artifacts, newArtifactRef(st.IPA, "ipa"))
	if err := step("verify", func() error {
		d, err := altool.ReadIPADetail(st.IPA, time.Now())
		if err != nil {
			return apperr.Newf(apperr.CodeBuildArtifactMismatch, "built artifact does not match: cannot read the IPA: %v", err)
		}
		var bad []string
		if d.BundleID != p.IOS.BundleID {
			bad = append(bad, fmt.Sprintf("bundle id %s != %s", d.BundleID, p.IOS.BundleID))
		}
		if d.Profile == nil {
			bad = append(bad, "no embedded provisioning profile")
		} else {
			if d.Profile.Type != "app-store" {
				bad = append(bad, "profile type "+d.Profile.Type+" is not app-store")
			}
			if d.Profile.Expired {
				bad = append(bad, "embedded profile expired")
			}
		}
		if len(bad) > 0 {
			return apperr.Newf(apperr.CodeBuildArtifactMismatch, "built artifact does not match: %s", strings.Join(bad, "; "))
		}
		return nil
	}); err != nil {
		return res, finishFail(err)
	}
	if err := step("validate", func() error {
		opts := altool.Options{File: st.IPA, KeyID: creds.ASCKeyID, IssuerID: creds.ASCIssuerID, KeyFile: creds.ASCKeyFile, Validate: true}
		tuneAltool(&opts)
		_, err := altool.Run(ctx, opts)
		return err
	}); err != nil {
		return res, finishFail(err)
	}
	res.Validated = true
	_, _ = runProc(ctx, procSpec{Name: "ssh", Args: sshArgs("rm -rf " + shq(rdir)), Quiet: true})
	recordIPA(st.IPA)
	res.Next = []string{fmt.Sprintf("appctl upload --store apple --file %s --yes -o json", st.IPA)}
	return res, nil

}

type hostCheck struct {
	Host      string `json:"host"`
	Ready     bool   `json:"ready"`
	Reachable bool   `json:"reachable"`
	Unlocked  bool   `json:"keychain_unlocked"`
	Identity  string `json:"identity,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func (h hostCheck) nextActions(host, alias string) []apperr.NextAction {
	switch {
	case !h.Reachable:
		return []apperr.NextAction{{Command: "appctl remote run " + host + " --script true --yes", Why: "ssh to the signing host fails; fix ssh first"}}
	case h.Identity == "":
		return []apperr.NextAction{{Command: "appctl signing certs list", Why: "no Distribution identity in the host keychain: a human installs the existing Distribution certificate (appctl never creates one)"}}
	}
	return []apperr.NextAction{{Command: "ssh -t " + host + " 'security unlock-keychain ~/Library/Keychains/login.keychain-db'", Why: "HUMAN: unlock the login keychain (type the password yourself)"},
		{Command: "appctl sign ios " + alias + " --check-host", Why: "re-check before starting the archive"}}
}

// checkSigningHost tests, without prompting, that ssh works, a Distribution
// identity exists and codesign can really use it (a locked keychain fails here
// with errSecInternalComponent, exactly as the export would 10 minutes later).
func checkSigningHost(host string, p config.Profile) hostCheck {
	hc := hostCheck{Host: host}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	script := `set -u
ID=$(security find-identity -v -p codesigning 2>/dev/null | grep -E 'Apple Distribution|iPhone Distribution' | head -1 | sed -E 's/^ *[0-9]+\) ([0-9A-F]+) .*/\1/')
if [ -z "$ID" ]; then echo NO_IDENTITY; exit 0; fi
echo "IDENTITY $ID"
T=$(mktemp -d); cp /bin/echo "$T/probe"
if codesign --force -s "$ID" "$T/probe" >"$T/out" 2>&1; then echo UNLOCKED; else cat "$T/out"; echo LOCKED; fi
rm -rf "$T"
`
	r, err := hostRun(ctx, host, script)
	if err != nil {
		hc.Reason = "ssh to " + host + " failed"
		return hc
	}
	hc.Reachable = true
	for _, l := range strings.Split(r.Tail, "\n") {
		if strings.HasPrefix(l, "IDENTITY ") {
			hc.Identity = strings.TrimPrefix(l, "IDENTITY ")
		}
	}
	switch {
	case strings.Contains(r.Tail, "NO_IDENTITY"):
		hc.Reason = "no Apple Distribution identity in the login keychain"
	case strings.Contains(r.Tail, "UNLOCKED"):
		hc.Unlocked, hc.Ready = true, true
	default:
		hc.Reason = "login keychain is locked (codesign cannot use the identity)"
	}
	return hc
}
