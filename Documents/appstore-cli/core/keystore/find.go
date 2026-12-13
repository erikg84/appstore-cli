package keystore

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Candidate is one keystore file found on disk (or on another host).
type Candidate struct {
	Host    string   `json:"host"` // "local" or an ssh alias
	Path    string   `json:"path"`
	Kind    string   `json:"kind"` // jks | other
	Aliases []string `json:"aliases,omitempty"`
	SHA1s   []string `json:"sha1s,omitempty"`  // certificate fingerprints of every entry
	Matches bool     `json:"matches_expected"` // some entry has the expected SHA1
	Alias   string   `json:"matching_alias,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// DefaultSearchDirs are the places upload keystores live on this fleet.
func DefaultSearchDirs(home string) []string {
	return []string{filepath.Join(home, "android-keystore-keys"), filepath.Join(home, "Documents"), filepath.Join(home, ".android"), filepath.Join(home, "keystores"),
		"/Volumes/EXTERNAL-DRIVE/_archive/signing-backup-*"}
}

var ksExt = regexp.MustCompile(`(?i)\.(jks|keystore|p12|pfx)$`)

// Inspect reads one keystore's public facts (no password).
func Inspect(host, path string, data []byte, expected string) Candidate {
	return inspect(host, path, data, expected, nil)
}

// OtherHook fills aliases and SHA1s of a non-JKS keystore (e.g. via keytool and a found password).
type OtherHook func(path string) (aliases, sha1s []string)

func inspect(host, path string, data []byte, expected string, hook OtherHook) Candidate {
	c := Candidate{Host: host, Path: path, Kind: "other"}
	j, err := ParseJKS(data)
	if err != nil {
		c.Note = err.Error()
		if hook != nil {
			if a, s := hook(path); len(s) > 0 {
				c.Kind, c.Note, c.Aliases, c.SHA1s = "pkcs12", "opened with a discovered password (source names only via keystore resolve)", a, s
				exp := NormalizeSHA1(expected)
				for i, x := range s {
					if exp != "" && x == exp {
						c.Matches, c.Alias = true, a[i]
					}
				}
			}
		}
		return c
	}
	c.Kind = "jks"
	exp := NormalizeSHA1(expected)
	for _, e := range j.Entries {
		c.Aliases = append(c.Aliases, e.Alias)
		c.SHA1s = append(c.SHA1s, e.CertSHA1)
		if exp != "" && e.CertSHA1 == exp {
			c.Matches, c.Alias = true, e.Alias
		}
	}
	return c
}

// FindLocal walks the search dirs (globs allowed) up to depth 4 and inspects every keystore file.
func FindLocal(dirs []string, extraFiles []string, expected string, hook OtherHook) []Candidate {
	seen := map[string]bool{}
	var out []Candidate
	add := func(p string) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if seen[p] {
			return
		}
		seen[p] = true
		data, err := os.ReadFile(p)
		if err != nil || len(data) > 4<<20 {
			return
		}
		out = append(out, inspect("local", p, data, expected, hook))
	}
	for _, f := range extraFiles {
		if f != "" {
			add(f)
		}
	}
	for _, d := range dirs {
		roots, _ := filepath.Glob(d)
		if len(roots) == 0 {
			roots = []string{d}
		}
		for _, root := range roots {
			base := strings.Count(root, string(filepath.Separator))
			_ = filepath.WalkDir(root, func(p string, de os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if de.IsDir() {
					if strings.Count(p, string(filepath.Separator))-base >= 4 || strings.HasPrefix(de.Name(), ".git") || de.Name() == "node_modules" || de.Name() == "Library" {
						return filepath.SkipDir
					}
					return nil
				}
				if ksExt.MatchString(de.Name()) {
					add(p)
				}
				return nil
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Matches && !out[j].Matches })
	return out
}

// RemoteRunner runs a command on another host (ssh in production, fake in tests).
type RemoteRunner func(ctx context.Context, host string, remoteCmd string) ([]byte, error)

// SSHRunner runs remoteCmd through `ssh -o BatchMode=yes`.
func SSHRunner(ctx context.Context, host, remoteCmd string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", host, remoteCmd).Output()
}

// FindRemote lists keystore files on host and inspects each by reading it over
// the same channel (nothing is stored locally; no password is involved).
func FindRemote(ctx context.Context, run RemoteRunner, host string, dirs []string, expected string, hook OtherHook) ([]Candidate, error) {
	cmd := "for d in " + strings.Join(dirs, " ") + `; do [ -d "$d" ] && find "$d" -maxdepth 4 \( -iname '*.jks' -o -iname '*.keystore' \) -type f 2>/dev/null; done`
	listing, err := run(ctx, host, cmd)
	if err != nil && len(listing) == 0 {
		return nil, err
	}
	var out []Candidate
	for _, p := range strings.Fields(string(listing)) {
		data, err := run(ctx, host, "cat '"+strings.ReplaceAll(p, "'", "")+"'")
		if err != nil || len(data) == 0 {
			continue
		}
		c := inspect(host, p, data, expected, nil)
		if c.Kind == "other" && hook != nil {
			// PKCS12: open a short-lived private copy (0600) with a locally discovered password, then delete it.
			if dir, err := os.MkdirTemp("", "appctl-ks-"); err == nil {
				tmp := filepath.Join(dir, "k")
				if os.WriteFile(tmp, data, 0o600) == nil {
					c = inspect(host, p, data, expected, func(string) ([]string, []string) { return hook(tmp) })
				}
				os.RemoveAll(dir)
			}
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Matches && !out[j].Matches })
	return out, nil
}
