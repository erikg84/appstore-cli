package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// localPlatform is the local host's platform, known without shelling out (a Windows box without WSL has no uname,
// and probing it through bash would report the host itself as unreachable).
var localPlatform = func() (string, string) { return runtime.GOOS, runtime.GOARCH }

// winLocalProbe reads the local Windows credential state directly (no cmd, no bash, no ssh). Tests replace it.
type winLocalProbe interface {
	Home() string                                               // %USERPROFILE%
	Exists(path string) bool                                    // file or directory
	UserEnvSet(name string) bool                                // the user environment (registry HKCU\Environment) or this process
	Icacls(dir string) string                                   // `icacls <dir>` output
	Diagnose(ctx context.Context, store string) (string, error) // `appctl diagnose --store <store> -o json` output
}

type realWinProbe struct{}

func (realWinProbe) Home() string {
	if h := os.Getenv("USERPROFILE"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}
func (realWinProbe) Exists(p string) bool { _, err := os.Stat(p); return err == nil }
func (realWinProbe) UserEnvSet(name string) bool {
	if os.Getenv(name) != "" {
		return true
	}
	return exec.Command("reg", "query", `HKCU\Environment`, "/v", name).Run() == nil
}
func (realWinProbe) Icacls(dir string) string {
	out, _ := exec.Command("icacls", dir).CombinedOutput()
	return string(out)
}
func (realWinProbe) Diagnose(ctx context.Context, store string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if store == "admob" {
		// AdMob has no diagnose scope: a real read-only call is the live check
		v := "pass"
		if exec.CommandContext(ctx, exe, "admob", "apps", "-o", "json").Run() != nil {
			v = "fail"
		}
		return `{"result":{"checks":[{"name":"credentials.admob","verdict":"` + v + `"}]}}`, nil
	}
	var buf bytes.Buffer
	c := exec.CommandContext(ctx, exe, "diagnose", "--store", store, "-o", "json")
	c.Stdout = &buf
	_ = c.Run() // a failing check still prints its JSON
	return buf.String(), nil
}

var newWinLocalProbe = func() winLocalProbe { return realWinProbe{} }

// localWinStatusTail produces the same KEY=value lines the remote status script prints, from direct reads, so the
// shared parsing and issue logic applies unchanged. Only names, booleans and verdicts are produced, never values.
func localWinStatusTail(ctx context.Context, items []credItem, stores []string, p winLocalProbe) string {
	var b strings.Builder
	dir := filepath.Join(p.Home(), ".config", "appctl")
	keys := filepath.Join(dir, "keys")
	if p.Exists(filepath.Join(dir, "env.cmd")) {
		b.WriteString("ENVFILE=yes\n")
	} else {
		b.WriteString("ENVFILE=no\n")
	}
	acl := p.Icacls(dir)
	if strings.Contains(acl, "Everyone") || strings.Contains(acl, `BUILTIN\Users`) || strings.Contains(acl, "Authenticated Users") {
		b.WriteString("KEYSDIR_MODE=open\n")
	} else {
		b.WriteString("KEYSDIR_MODE=restricted\n")
	}
	for _, it := range items {
		if p.UserEnvSet(it.Name) {
			fmt.Fprintf(&b, "VAR_%s=set\n", kvKey(it.Name))
		} else {
			fmt.Fprintf(&b, "VAR_%s=unset\n", kvKey(it.Name))
		}
		if it.File {
			if p.Exists(filepath.Join(keys, it.Remote)) {
				fmt.Fprintf(&b, "FILE_%s=yes\n", kvKey(it.Name))
			} else {
				fmt.Fprintf(&b, "FILE_%s=no\n", kvKey(it.Name))
			}
		}
	}
	for _, s := range stores {
		fmt.Fprintf(&b, "STORE=%s\n", s)
		out, err := p.Diagnose(ctx, s)
		if err != nil {
			continue
		}
		for _, name := range credentialChecks(out) {
			fmt.Fprintf(&b, "\"name\": \"%s\"\n\"verdict\": \"%s\"\n", name[0], name[1])
		}
	}
	return b.String()
}

// credentialChecks extracts (name, verdict) of the credentials.* checks from diagnose JSON.
func credentialChecks(diagJSON string) [][2]string {
	var doc struct {
		Result struct {
			Checks []struct {
				Name    string `json:"name"`
				Verdict string `json:"verdict"`
			} `json:"checks"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(diagJSON), &doc); err != nil {
		return nil
	}
	var out [][2]string
	for _, c := range doc.Result.Checks {
		if strings.HasPrefix(c.Name, "credentials.") {
			out = append(out, [2]string{c.Name, c.Verdict})
		}
	}
	return out
}
