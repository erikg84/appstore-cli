package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/keystore"
	"github.com/spf13/cobra"
)

// remoteRunner is the seam for ssh keystore search.
var remoteRunner keystore.RemoteRunner = keystore.SSHRunner

type keystoreFindResult struct {
	App          string               `json:"app"`
	ExpectedSHA1 string               `json:"expected_sha1"`
	ExpectedFrom string               `json:"expected_from"`
	Candidates   []keystore.Candidate `json:"candidates"`
	Best         *keystore.Candidate  `json:"best,omitempty"`
	HostErrors   map[string]string    `json:"host_errors,omitempty"`
	Note         string               `json:"manifest_note,omitempty"`
}

type keystoreVerifyResult struct {
	App          string   `json:"app"`
	Path         string   `json:"path,omitempty"`
	Alias        string   `json:"alias,omitempty"`
	SHA1         string   `json:"sha1,omitempty"`
	ExpectedSHA1 string   `json:"expected_sha1"`
	ExpectedFrom string   `json:"expected_from"`
	Matches      bool     `json:"matches"`
	Note         string   `json:"manifest_note,omitempty"`
	Notes        []string `json:"notes,omitempty"`
}

// expectedUploadSHA1 returns the SHA1 Play expects: the profile value, else
// the one the last PLAY_WRONG_SIGNING_KEY failure in the journal reported.
func expectedUploadSHA1(alias string, k config.Keystore) (sha1, from string) {
	if v := keystore.NormalizeSHA1(config.UploadKeySHA1(alias)); v != "" && k.ExpectedSHA1 == "" {
		return v, "registry/env"
	}
	if v := keystore.NormalizeSHA1(k.ExpectedSHA1); v != "" {
		return v, "profile"
	}
	if res, err := journal.Query(journal.Filter{App: alias, ErrorCode: apperr.CodePlayWrongSigningKey, Limit: 1}); err == nil && len(res.Records) > 0 {
		if v := keystore.NormalizeSHA1(res.Records[0].Fields["expected_sha1"]); v != "" {
			return v, "journal PLAY_WRONG_SIGNING_KEY"
		}
	}
	if res, err := journal.Query(journal.Filter{App: alias, Command: "upload", Outcome: journal.OutcomeOK, Limit: 1}); err == nil && len(res.Records) > 0 && res.Records[0].Artifact != nil {
		if v := keystore.NormalizeSHA1(res.Records[0].Artifact.SignerSHA1); v != "" {
			return v, "journal: signer of the last successful upload"
		}
	}
	return "", ""
}

func androidProfileOf(alias string) (config.Profile, *config.AndroidProfile, error) {
	p, err := loadProfile(alias)
	if err != nil {
		return p, nil, err
	}
	if p.Android == nil {
		return p, nil, apperr.Newf(apperr.CodeProjectProfileMissing, "no project profile for app %q on host %s: it has no Android section (appctl project init %s)", alias, config.HostAlias(), alias)
	}
	return p, p.Android, nil
}

func splitHosts(s string) []string {
	var out []string
	for _, h := range strings.Split(s, ",") {
		if h = strings.TrimSpace(h); h != "" {
			out = append(out, h)
		}
	}
	return out
}

func newKeystoreCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "keystore", Short: "Find, verify and unlock the Android upload keystore (never prints a password)",
		Long: "Android signing without guessing: find the keystore file by certificate fingerprint across disks and hosts, verify it against the SHA1 Play expects, and discover which environment variable or zshrc-style entry opens it. Only variable NAMES are ever reported."}
	cmd.AddCommand(newKeystoreFind(), newKeystoreVerify(), newKeystoreResolve(), newKeystoreFetch())
	return cmd
}

func newKeystoreFind() *cobra.Command {
	var hosts string
	var dirs []string
	cmd := &cobra.Command{
		Use: "find <app>", Short: "Search disks and hosts for the keystore holding the expected upload key", Args: cobra.ExactArgs(1),
		Long: `Walks ~/android-keystore-keys, ~/Documents, ~/.android, ~/keystores and any signing-backup-* directory (plus --dir) on this host
and, with --hosts, on each ssh alias (macbook-pro, mac-studio, ...; the files are read over ssh and never stored). Every keystore is
inspected by certificate fingerprint, so a keystore is recognised by WHAT it contains, not by its name; candidates whose SHA1 equals the
expected upload key (profile, else the SHA1 Play reported in the last PLAY_WRONG_SIGNING_KEY failure) come first. PKCS12 stores are opened
with a discovered password via keytool when one exists. Read-only; no password is printed.`,
		Example: `  appctl keystore find weekend-playbook --hosts mac-studio
  appctl keystore find cabinet-doors -o json
  appctl keystore find weekend-playbook --dir /Volumes/EXTERNAL-DRIVE/_archive   # fails: KEYSTORE_NOT_FOUND when no match`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, _, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			_, a, err := androidProfileOf(alias)
			if err != nil {
				return die(err)
			}
			exp, from := expectedUploadSHA1(alias, a.Keystore)
			res := keystoreFindResult{App: alias, ExpectedSHA1: exp, ExpectedFrom: from, Candidates: []keystore.Candidate{}, Note: a.Keystore.Note}
			searchDirs := append(keystore.DefaultSearchDirs(userHome()), dirs...)
			res.Candidates = append(res.Candidates, keystore.FindLocal(searchDirs, []string{config.ExpandHome(a.Keystore.Path)}, exp, otherHook(a.Keystore))...)
			for _, h := range splitHosts(hosts) {
				rem, err := keystore.FindRemote(context.Background(), remoteRunner, h, []string{"~/android-keystore-keys", "~/Documents", "/Volumes/EXTERNAL-DRIVE/_archive/signing-backup-*"}, exp, otherHook(a.Keystore))
				if err != nil {
					if res.HostErrors == nil {
						res.HostErrors = map[string]string{}
					}
					res.HostErrors[h] = oneLine(err.Error(), 120)
					warn(apperr.CodeHostUnreachable, "host "+h+" unreachable: "+oneLine(err.Error(), 100))
					continue
				}
				res.Candidates = append(res.Candidates, rem...)
			}
			for i := range res.Candidates {
				if res.Candidates[i].Matches {
					c := res.Candidates[i]
					res.Best = &c
					break
				}
			}
			if err := render(res, func() {
				fmt.Printf("expected upload SHA1 %s (from %s)\n", orDefault(exp, "-"), orDefault(from, "nowhere"))
				for _, c := range res.Candidates {
					mark := "  "
					if c.Matches {
						mark = "=>"
					}
					fmt.Printf("%s %-12s %-5s %s aliases=%v\n", mark, c.Host, c.Kind, c.Path, c.Aliases)
				}
			}); err != nil {
				return err
			}
			if res.Best == nil {
				return die(apperr.Newf(apperr.CodeKeystoreNotFound, "no keystore found for %s with the expected upload key %s (searched %d files)", alias, orDefault(exp, "(unknown)"), len(res.Candidates)))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&hosts, "hosts", "", "Comma-separated ssh aliases to search too (e.g. mac-studio,macbook-pro)")
	cmd.Flags().StringSliceVar(&dirs, "dir", nil, "Extra directory to search (repeatable)")
	return cmd
}

func newKeystoreVerify() *cobra.Command {
	return &cobra.Command{
		Use: "verify <app>", Short: "Check the profile's keystore against the SHA1 Play expects (detects a wrong manifest entry)", Args: cobra.ExactArgs(1),
		Long: `Opens the keystore named in the profile and compares its certificate fingerprint with the expected upload key. A mismatch is the
"wrong keystore" situation that Play reports as PLAY_WRONG_SIGNING_KEY: the command says which SHA1 Play expects (profile, else the
last journal failure) and which SHA1 the file has, and points to the keystore that does match. JKS needs no password; PKCS12 needs a
discoverable one (see keystore resolve). Read-only.`,
		Example: `  appctl keystore verify cabinet-doors
  appctl keystore verify weekend-playbook -o json
  appctl keystore verify weekend-playbook   # fails with KEYSTORE_NOT_FOUND / KEYSTORE_WRONG_KEY and the right file to use`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, _, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			_, a, err := androidProfileOf(alias)
			if err != nil {
				return die(err)
			}
			exp, from := expectedUploadSHA1(alias, a.Keystore)
			res := keystoreVerifyResult{App: alias, ExpectedSHA1: exp, ExpectedFrom: from, Note: a.Keystore.Note}
			path, cands := locateKeystore(a.Keystore)
			if path == "" {
				_ = render(res, func() { fmt.Println("no keystore found") })
				return die(apperr.Newf(apperr.CodeKeystoreNotFound, "no keystore found for %s (expected upload key %s)", alias, orDefault(exp, "unknown")))
			}
			res.Path = path
			r, rerr := keystore.Resolve(keystore.Options{Path: path, Alias: orDefault(a.Keystore.Alias, "upload"), Expected: exp, PreferStore: a.Keystore.PasswordEnv, PreferKey: a.Keystore.KeyPasswordEnv,
				Files: keystore.CredentialFiles(userHome()), Env: os.Getenv, Exec: keytoolExec})
			if r != nil {
				res.Alias, res.SHA1, res.Matches, res.Notes = r.Alias, r.SHA1, r.SHA1Match, r.Notes
			}
			if rerr != nil && res.SHA1 == "" {
				return die(rerr)
			}
			if res.SHA1 == "" {
				_ = render(res, func() { fmt.Println("fingerprint unreadable without a password") })
				return die(apperr.Newf(apperr.CodeKeystorePasswordNone, "no password source opened the keystore %s (PKCS12 fingerprints need the password)", filepath.Base(path)))
			}
			if exp != "" && !res.Matches {
				e := apperr.Newf(apperr.CodeKeystoreWrongKey, "keystore %s does not contain the expected upload key %s (found %s)", filepath.Base(path), exp, res.SHA1)
				for _, c := range cands {
					if c.Matches {
						e.NextActions = append([]apperr.NextAction{{Command: fmt.Sprintf("appctl project set %s --keystore %s --alias %s --yes", alias, c.Path, c.Alias), Why: "this keystore carries the expected SHA1"}}, e.NextActions...)
					}
				}
				_ = render(res, func() { fmt.Println("MISMATCH:", e.Message) })
				return die(e)
			}
			return render(res, func() { fmt.Printf("%s: SHA1 %s matches=%v\n", filepath.Base(path), res.SHA1, res.Matches) })
		},
	}
}

type keystoreResolveResult struct {
	App string `json:"app"`
	*keystore.Resolution
}

func newKeystoreResolve() *cobra.Command {
	var files []string
	cmd := &cobra.Command{
		Use: "resolve <app>", Short: "Find which environment variable or file entry opens the keystore (names only, never values)", Args: cobra.ExactArgs(1),
		Long: `Tries every password candidate against the keystore: the variables the profile names first, then any environment variable or
zshrc/zprofile/bashrc/gradle.properties/keystore.properties entry whose NAME looks like a store or key password. A candidate is accepted
only if it really opens the keystore (JKS integrity digest and key decryption in pure Go; keytool for PKCS12). The result lists the
SOURCE of the store password and of the key password (for example env:CABINETDOORS_RELEASE_STORE_PASSWORD) and how many candidates were
tried; values are held in memory for the build only and are never printed, journaled or put in an argument list. appctl build android uses this.`,
		Example: `  appctl keystore resolve cabinet-doors
  appctl keystore resolve weekend-playbook --file ~/.secrets.env -o json
  appctl keystore resolve weekend-playbook   # fails with KEYSTORE_PASSWORD_NOT_FOUND when no source matches`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, _, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, a, err := androidProfileOf(alias)
			if err != nil {
				return die(err)
			}
			res, err := resolveKeystoreFor(alias, p, a, files)
			if res == nil {
				return die(err)
			}
			if rerr := render(keystoreResolveResult{App: alias, Resolution: res}, func() {
				fmt.Printf("keystore %s alias %s sha1 %s matches=%v\n", filepath.Base(res.Path), res.Alias, res.SHA1, res.SHA1Match)
				fmt.Printf("  store password: %s\n  key password:   %s\n  tried %d candidates from %d files\n", srcName(res.StoreSource), srcName(res.KeySource), res.Tried, len(res.Sources))
			}); rerr != nil {
				return rerr
			}
			return die(err)
		},
	}
	cmd.Flags().StringSliceVar(&files, "file", nil, "Extra zshrc-style or .properties file to scan for passwords (repeatable)")
	return cmd
}

func srcName(s *keystore.Source) string {
	if s == nil {
		return "(not found)"
	}
	return s.String()
}

// resolveKeystoreFor locates the keystore and finds its passwords. The error
// (when any) classifies the failure; the Resolution is returned alongside.
func resolveKeystoreFor(alias string, p config.Profile, a *config.AndroidProfile, extraFiles []string) (*keystore.Resolution, error) {
	exp, _ := expectedUploadSHA1(alias, a.Keystore)
	path, _ := locateKeystore(a.Keystore)
	if path == "" {
		return nil, apperr.Newf(apperr.CodeKeystoreNotFound, "no keystore found for %s (expected upload key %s); run appctl keystore find %s --hosts mac-studio", alias, orDefault(exp, "unknown"), alias)
	}
	repo := p.RepoPath()
	files := keystore.CredentialFiles(userHome(), extraFiles...)
	if repo != "" && a.SigningPropsFile != "" {
		files = append(files, filepath.Join(repo, a.SigningPropsFile))
	}
	res, err := keystore.Resolve(keystore.Options{Path: path, Alias: orDefault(a.Keystore.Alias, "upload"), Expected: exp, PreferStore: a.Keystore.PasswordEnv, PreferKey: a.Keystore.KeyPasswordEnv,
		Files: files, Env: os.Getenv, Exec: keytoolExec})
	if res == nil {
		return nil, err
	}
	switch {
	case exp != "" && res.SHA1 != "" && !res.SHA1Match:
		return res, apperr.Newf(apperr.CodeKeystoreWrongKey, "keystore %s does not contain the expected upload key %s (found %s)", filepath.Base(path), exp, res.SHA1)
	case res.StoreSource == nil:
		return res, apperr.Newf(apperr.CodeKeystorePasswordNone, "no password source opened the keystore %s (tried %d candidates)", filepath.Base(path), res.Tried)
	case res.KeySource == nil:
		return res, apperr.Newf(apperr.CodeKeystorePasswordNone, "no password source opened the key %s in keystore %s (store password found via %s)", res.Alias, filepath.Base(path), res.StoreSource)
	}
	return res, nil
}

type keystoreFetchResult struct {
	App     string `json:"app"`
	From    string `json:"from"`
	To      string `json:"to"`
	Written bool   `json:"written"`
	Bytes   int    `json:"bytes"`
}

func newKeystoreFetch() *cobra.Command {
	var host string
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use: "fetch <app>", Short: "Copy the matching keystore from another host to this host and record it in the profile", Args: cobra.ExactArgs(1),
		Long: `Runs the same fingerprint search as keystore find on --host and copies the matching keystore over ssh to the profile's keystore path
(mode 0600; an existing different file is never overwritten), then saves that path in the project profile. Without --yes it only says
what it would copy. The keystore never touches a log or the journal, only its basename.`,
		Example: `  appctl keystore fetch weekend-playbook --host mac-studio
  appctl keystore fetch weekend-playbook --host mac-studio --yes
  appctl keystore fetch cabinet-doors --host nowhere --yes   # fails: KEYSTORE_NOT_FOUND`,
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, _, err := registryApp(args[0])
			if err != nil {
				return die(err)
			}
			p, a, err := androidProfileOf(alias)
			if err != nil {
				return die(err)
			}
			exp, _ := expectedUploadSHA1(alias, a.Keystore)
			cands, err := keystore.FindRemote(context.Background(), remoteRunner, host, []string{"~/android-keystore-keys", "~/Documents", "/Volumes/EXTERNAL-DRIVE/_archive/signing-backup-*"}, exp, otherHook(a.Keystore))
			if err != nil {
				return die(apperr.Newf(apperr.CodeHostUnreachable, "host %s unreachable: %v", host, err))
			}
			var best *keystore.Candidate
			for i := range cands {
				if cands[i].Matches {
					best = &cands[i]
					break
				}
			}
			if best == nil {
				return die(apperr.Newf(apperr.CodeKeystoreNotFound, "no keystore found on %s with the expected upload key %s", host, orDefault(exp, "unknown")))
			}
			dest := config.ExpandHome(a.Keystore.Path)
			if dest == "" {
				dest = filepath.Join(userHome(), "android-keystore-keys", filepath.Base(best.Path))
			}
			res := keystoreFetchResult{App: alias, From: host + ":" + best.Path, To: dest}
			markNeedsYes(yes, dryRun)
			if !yes || dryRun {
				setMode("dry-run")
				return render(res, func() { fmt.Printf("would copy %s -> %s (add --yes)\n", res.From, res.To) })
			}
			setMode("applied")
			data, err := remoteRunner(context.Background(), host, "cat '"+strings.ReplaceAll(best.Path, "'", "")+"'")
			if err != nil || len(data) == 0 {
				return die(apperr.Newf(apperr.CodeHostUnreachable, "host %s unreachable: cannot read %s", host, filepath.Base(best.Path)))
			}
			if old, err := os.ReadFile(dest); err == nil && string(old) != string(data) {
				return die(apperr.Newf(apperr.CodeKeystoreWrongKey, "keystore %s does not contain the expected upload key: %s already exists with different content; move it away first", filepath.Base(dest), dest))
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
				return die(err)
			}
			if err := os.WriteFile(dest, data, 0o600); err != nil {
				return die(err)
			}
			res.Written, res.Bytes = true, len(data)
			a2 := *a
			a2.Keystore.Path = dest
			if best.Alias != "" {
				a2.Keystore.Alias = best.Alias
			}
			p.Android = &a2
			if _, err := config.SaveProfile(journal.Dir(), p); err != nil {
				return die(err)
			}
			note("keystore " + filepath.Base(dest) + " fetched from " + host)
			return render(res, func() { fmt.Printf("copied %s -> %s and updated the profile\n", res.From, res.To) })
		},
	}
	cmd.Flags().StringVar(&host, "host", "mac-studio", "ssh alias to copy from")
	cmd.Flags().BoolVar(&yes, "yes", false, "Copy the file (default: dry run)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print only")
	return cmd
}
