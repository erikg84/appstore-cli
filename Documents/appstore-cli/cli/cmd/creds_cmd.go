package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/admob"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/spf13/cobra"
)

// ---- source: what this host would distribute ------------------------------
//
// Only publishing credentials move: the App Store Connect API key (.p8 + key id + issuer id, optionally the
// analytics key) and the Play service-account JSON. Signing keystores and their passwords are NEVER copied
// (use `appctl keystore fetch`); the env file holds no keystore reference at all.

type credItem struct {
	Name     string // environment variable
	Store    string // apple | google
	File     bool   // the variable points at a key file that is copied
	Remote   string // file name under the keys directory (File only)
	Local    string // source path on this host (File only)
	Value    string // identifier value (non-File); never printed
	Optional bool
}

var safeCredValue = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// credSources resolves the items for the requested store ("" = both) from the same configuration the
// commands use (environment first, then the built-in defaults) and returns problems that block a push.
func credSources(only string) (items []credItem, problems []string) {
	c := config.Load()
	add := func(it credItem) { items = append(items, it) }
	if only == "" || only == "apple" {
		add(credItem{Name: "ASC_KEY_FILE", Store: "apple", File: true, Remote: "asc-key.p8", Local: c.ASCKeyFile})
		add(credItem{Name: "ASC_KEY_ID", Store: "apple", Value: c.ASCKeyID})
		add(credItem{Name: "ASC_ISSUER_ID", Store: "apple", Value: c.ASCIssuerID})
		if fileExists(c.ASCAnalyticsKeyFile) {
			add(credItem{Name: "ASC_ANALYTICS_KEY_FILE", Store: "apple", File: true, Remote: "asc-analytics-key.p8", Local: c.ASCAnalyticsKeyFile, Optional: true})
			add(credItem{Name: "ASC_ANALYTICS_KEY_ID", Store: "apple", Value: c.ASCAnalyticsKeyID, Optional: true})
			add(credItem{Name: "ASC_ANALYTICS_ISSUER_ID", Store: "apple", Value: c.ASCAnalyticsIssuerID, Optional: true})
		}
	}
	if only == "" || only == "google" {
		add(credItem{Name: "PLAY_KEY_FILE", Store: "google", File: true, Remote: "play-service-account.json", Local: c.PlayKeyFile})
	}
	if only == "" || only == "admob" {
		client := strings.TrimSpace(os.Getenv("ADMOB_CLIENT_FILE"))
		if client == "" {
			home, _ := os.UserHomeDir()
			client = filepath.Join(home, ".config", "appctl", "keys", "admob-client.json")
		}
		token := admob.TokenFile()
		// optional in the default set: only hosts that have been authorized for AdMob distribute it
		if only == "admob" || fileExists(client) || fileExists(token) {
			add(credItem{Name: "ADMOB_CLIENT_FILE", Store: "admob", File: true, Remote: "admob-client.json", Local: client, Optional: only != "admob"})
			add(credItem{Name: "ADMOB_TOKEN_FILE", Store: "admob", File: true, Remote: "admob-token.json", Local: token, Optional: only != "admob"})
		}
	}
	for _, it := range items {
		switch {
		case it.File && !fileExists(it.Local):
			problems = append(problems, it.Name+": the key file does not exist on this host")
		case !it.File && it.Value == "":
			problems = append(problems, it.Name+": not set on this host")
		case !it.File && !safeCredValue.MatchString(it.Value):
			problems = append(problems, it.Name+": the value has characters outside [A-Za-z0-9._-]; refusing to write it into a shell/cmd script")
		}
	}
	return
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func itemNames(items []credItem) []string {
	var n []string
	for _, it := range items {
		n = append(n, it.Name)
	}
	return n
}

func storesOf(items []credItem) []string {
	var out []string
	for _, s := range []string{"apple", "google", "admob"} {
		for _, it := range items {
			if it.Store == s {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// ---- results ---------------------------------------------------------------

type credsVar struct {
	Name       string `json:"name"`
	Store      string `json:"store"`
	Set        bool   `json:"set"`
	File       bool   `json:"is_file,omitempty"`
	FileExists bool   `json:"file_exists,omitempty"`
	Mode       string `json:"mode,omitempty"` // POSIX octal; Windows: restricted|open
	SafeMode   bool   `json:"safe_mode,omitempty"`
}

type credsLive struct {
	Store   string `json:"store"`
	Check   string `json:"check"`
	Verdict string `json:"verdict"`
}

type credsHost struct {
	Host     string      `json:"host"`
	Platform string      `json:"platform,omitempty"`
	Status   string      `json:"status"` // ok | partial | missing | unreachable | planned | pushed | removed | failed | refused
	Vars     []credsVar  `json:"vars,omitempty"`
	EnvFile  bool        `json:"env_file,omitempty"`
	Wired    []string    `json:"wired,omitempty"`
	Live     []credsLive `json:"live,omitempty"`
	Files    []string    `json:"files,omitempty"` // exactly what push creates / remove deletes on this host
	Steps    []string    `json:"steps,omitempty"`
	Issues   []string    `json:"issues,omitempty"`
	Detail   string      `json:"detail,omitempty"`
}

type credsResult struct {
	Action  string      `json:"action"`
	Only    string      `json:"only,omitempty"`
	Source  []credsVar  `json:"source,omitempty"` // this host, same shape as hosts[].vars
	Hosts   []credsHost `json:"hosts"`
	Applied bool        `json:"applied"`
	Note    string      `json:"note,omitempty"`
}

// ---- layout per OS ----------------------------------------------------------

const (
	posixCredDir = "$HOME/.config/appctl"
	winCredDir   = `%USERPROFILE%\.config\appctl`
	credMarker   = "appctl-creds"
)

var posixWireFiles = []string{".zshenv", ".profile", ".bash_profile"}

func posixFiles(items []credItem) []string {
	files := []string{}
	for _, it := range items {
		if it.File {
			files = append(files, posixCredDir+"/keys/"+it.Remote)
		}
	}
	files = append(files, posixCredDir+"/env")
	for _, w := range posixWireFiles {
		files = append(files, "$HOME/"+w+" (one line marked # "+credMarker+"; backup "+w+".bak-pre-"+credMarker+")")
	}
	return files
}

func winFilesOf(items []credItem) []string {
	files := []string{}
	for _, it := range items {
		if it.File {
			files = append(files, winCredDir+`\keys\`+it.Remote)
		}
	}
	for _, s := range storesOf(items) {
		files = append(files, winCredDir+`\env-`+s+`.cmd`)
	}
	files = append(files, winCredDir+`\env.cmd`)
	for _, it := range items {
		files = append(files, `HKCU\Environment\`+it.Name+` (user environment value set by setx)`)
	}
	return files
}

// ---- POSIX scripts ----------------------------------------------------------

// posixHashFunc tries each tool in order and accepts the first whose output contains a 64-hex digest, whatever the
// format ("hash  file", "SHA256 (file) = hash"). A non-GNU sha256sum (mac-studio: /sbin/sha256sum) is skipped, not trusted.
const posixHashFunc = `hashf() { f="$1"; for t in "shasum -a 256" "sha256sum" "openssl dgst -sha256" "sha256"; do c="${t%% *}"; command -v "$c" >/dev/null 2>&1 || continue; h=$($t "$f" 2>/dev/null | grep -Eo '[0-9a-fA-F]{64}' | head -1); if [ -n "$h" ]; then echo "$h" | tr 'A-F' 'a-f'; return 0; fi; done; echo "NOHASH(tried: shasum, sha256sum, openssl, sha256)"; return 0; }
`

func posixPrepScript() string {
	return `# appctl-creds-op: prep
set -e
umask 077
D="$HOME/.config/appctl"
mkdir -p "$D/keys"
chmod 700 "$D" "$D/keys"
echo "PREP_OK"
`
}

// posixFinalizeScript sets modes, reports sha256 of each copied file, rewrites the sections of the pushed
// stores in ~/.config/appctl/env (other stores' sections are kept) and wires the env file idempotently.
func posixFinalizeScript(items []credItem, want map[string]string) string {
	var b strings.Builder
	b.WriteString("# appctl-creds-op: finalize\nset -e\numask 077\nD=\"$HOME/.config/appctl\"\nK=\"$D/keys\"\nchmod 700 \"$D\" \"$K\"\n")
	b.WriteString(posixHashFunc)
	// The comparison happens here and only SHA_OK/SHA_BAD/NOHASH leave the host: captured output passes through
	// redact.Text, which blanks any 40+ character token, so a digest echoed back is unreadable (friction 21).
	b.WriteString(`chk() { got=$(hashf "$K/$1"); case "$got" in NOHASH*) echo "NOHASH $1";; *) if [ "$got" = "$2" ]; then echo "SHA_OK $1"; else echo "SHA_BAD $1"; fi;; esac; }` + "\n")
	for _, it := range items {
		if it.File {
			fmt.Fprintf(&b, "chmod 600 \"$K/%s\"; chk '%s' '%s'\n", it.Remote, it.Remote, strings.ToLower(want[it.Remote]))
		}
	}
	b.WriteString("touch \"$D/env\"; chmod 600 \"$D/env\"\n")
	for _, s := range storesOf(items) {
		fmt.Fprintf(&b, `awk 'BEGIN{skip=0} $0=="# %[1]s:%[2]s:begin"{skip=1;next} $0=="# %[1]s:%[2]s:end"{skip=0;next} !skip{print}' "$D/env" > "$D/env.new"`+"\n", credMarker, s)
		fmt.Fprintf(&b, "{ echo '# %s:%s:begin'\n", credMarker, s)
		for _, it := range items {
			if it.Store != s {
				continue
			}
			if it.File {
				fmt.Fprintf(&b, "  echo 'export %s=\"$HOME/.config/appctl/keys/%s\"'\n", it.Name, it.Remote)
			} else {
				fmt.Fprintf(&b, "  echo %s\n", shq("export "+it.Name+"="+shq(it.Value)))
			}
		}
		fmt.Fprintf(&b, "  echo '# %s:%s:end'\n} >> \"$D/env.new\"\nchmod 600 \"$D/env.new\"; mv -f \"$D/env.new\" \"$D/env\"\n", credMarker, s)
	}
	b.WriteString(posixWireBlock())
	return b.String()
}

func posixWireBlock() string {
	return `LINE='[ -f "$HOME/.config/appctl/env" ] && . "$HOME/.config/appctl/env"  # ` + credMarker + `'
for f in "$HOME/.zshenv" "$HOME/.profile" "$HOME/.bash_profile"; do
  if [ -f "$f" ] && grep -q '` + credMarker + `' "$f"; then echo "WIRE_OK $f"; continue; fi
  if [ -f "$f" ] && [ ! -e "$f.bak-pre-` + credMarker + `" ]; then cp -p "$f" "$f.bak-pre-` + credMarker + `"; fi
  if [ -s "$f" ] && [ -n "$(tail -c 1 "$f")" ]; then printf '\n' >> "$f"; fi
  printf '%s\n' "$LINE" >> "$f"
  echo "WIRE_ADDED $f"
done
`
}

// posixRemoveScript deletes what push created for the given stores; when no store section is left the env
// file is deleted and the wiring lines are removed (the .bak-pre-appctl-creds backups are kept).
func posixRemoveScript(items []credItem, stores []string) string {
	var b strings.Builder
	b.WriteString("# appctl-creds-op: remove\nset -e\nD=\"$HOME/.config/appctl\"\nK=\"$D/keys\"\n")
	for _, it := range items {
		if it.File {
			fmt.Fprintf(&b, "rm -f \"$K/%s\" && echo \"REMOVED %s\"\n", it.Remote, it.Remote)
		}
	}
	b.WriteString("if [ -f \"$D/env\" ]; then\n")
	for _, s := range stores {
		fmt.Fprintf(&b, `  awk 'BEGIN{skip=0} $0=="# %[1]s:%[2]s:begin"{skip=1;next} $0=="# %[1]s:%[2]s:end"{skip=0;next} !skip{print}' "$D/env" > "$D/env.new" && mv -f "$D/env.new" "$D/env"`+"\n", credMarker, s)
	}
	b.WriteString(`  if ! grep -q '^export ' "$D/env"; then rm -f "$D/env"; echo "REMOVED env"; fi
fi
if [ ! -f "$D/env" ]; then
  for f in "$HOME/.zshenv" "$HOME/.profile" "$HOME/.bash_profile"; do
    if [ -f "$f" ] && grep -q '` + credMarker + `' "$f"; then grep -v '` + credMarker + `' "$f" > "$f.appctl-tmp" || true; cat "$f.appctl-tmp" > "$f"; rm -f "$f.appctl-tmp"; echo "UNWIRED $f"; fi
  done
fi
rmdir "$K" 2>/dev/null || true
rmdir "$D" 2>/dev/null || true
echo "REMOVE_OK"
`)
	return b.String()
}

// posixStatusScript prints names, booleans and modes only.
func posixStatusScript(items []credItem, stores []string) string {
	var files, ids []string
	for _, it := range items {
		if it.File {
			files = append(files, it.Name)
		} else {
			ids = append(ids, it.Name)
		}
	}
	var b strings.Builder
	b.WriteString("# appctl-creds-op: status\n")
	b.WriteString(`D="$HOME/.config/appctl"
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1" 2>/dev/null; }
echo "ENVFILE=$([ -f "$D/env" ] && echo yes || echo no)"
echo "KEYSDIR_MODE=$(mode "$D/keys")"
for f in .zshenv .profile .bash_profile; do if [ -f "$HOME/$f" ] && grep -q '` + credMarker + `' "$HOME/$f"; then echo "WIRED=$f"; fi; done
bash -lc 'mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1" 2>/dev/null; }
for n in ` + strings.Join(files, " ") + `; do v=$(printenv "$n"); k=$(echo "$n" | sed s/TOKEN/TKN/); if [ -n "$v" ]; then echo "VAR_$k=set"; if [ -f "$v" ]; then echo "FILE_$k=yes"; echo "MODE_$k=$(mode "$v")"; else echo "FILE_$k=no"; fi; else echo "VAR_$k=unset"; fi; done
for n in ` + strings.Join(ids, " ") + `; do v=$(printenv "$n"); k=$(echo "$n" | sed s/TOKEN/TKN/); if [ -n "$v" ]; then echo "VAR_$k=set"; else echo "VAR_$k=unset"; fi; done'
`)
	b.WriteString(posixLiveBlock(stores))
	return b.String()
}

func posixLiveBlock(stores []string) string {
	var diag, admobOn []string
	for _, s := range stores {
		if s == "admob" {
			admobOn = append(admobOn, s)
		} else {
			diag = append(diag, s)
		}
	}
	out := `if ! bash -lc 'command -v appctl' >/dev/null 2>&1; then echo "APPCTL=missing"; else
for s in ` + strings.Join(diag, " ") + `; do
  echo "STORE=$s"
  bash -lc "appctl diagnose --store $s -o json" 2>/dev/null | grep -A2 '"name": "credentials\.' | grep -E '"(name|verdict)"' || true
done
`
	if len(admobOn) > 0 {
		// AdMob has no diagnose scope: the live check is a real read-only call that needs the client file and token
		out += `echo "STORE=admob"
echo '"name": "credentials.admob"'
if bash -lc "appctl admob apps -o json" >/dev/null 2>&1; then echo '"verdict": "pass"'; else echo '"verdict": "fail"'; fi
`
	}
	return out + "fi\n"
}

// ---- Windows scripts ----------------------------------------------------------

func winPrepScript() string {
	return `@echo off
set "D=%USERPROFILE%\.config\appctl"
if not exist "%D%\keys" mkdir "%D%\keys"
icacls "%D%" /inheritance:r /grant:r "%USERNAME%:(OI)(CI)F" >nul
echo STEP=acl RC=%errorlevel%
`
}

func winFinalizeScript(items []credItem, want map[string]string) string {
	var b strings.Builder
	b.WriteString("@echo off\r\nsetlocal enabledelayedexpansion\r\nset \"D=%USERPROFILE%\\.config\\appctl\"\r\n")
	for _, it := range items {
		if it.File {
			fmt.Fprintf(&b, "set \"H=\"\r\nfor /f \"skip=1 tokens=*\" %%%%h in ('certutil -hashfile \"%%D%%\\keys\\%s\" SHA256 ^| findstr /v /c:\"CertUtil\"') do if not defined H set \"H=%%%%h\"\r\n", it.Remote)
			fmt.Fprintf(&b, "set \"H=!H: =!\"\r\nif not defined H (echo NOHASH %s) else if /i \"!H!\"==\"%s\" (echo SHA_OK %s) else (echo SHA_BAD %s)\r\n", it.Remote, strings.ToLower(want[it.Remote]), it.Remote, it.Remote)
		}
	}
	for _, s := range storesOf(items) {
		fmt.Fprintf(&b, "echo @echo off>\"%%D%%\\env-%s.cmd\"\r\n", s)
		for _, it := range items {
			if it.Store != s {
				continue
			}
			if it.File {
				fmt.Fprintf(&b, "echo set \"%s=%%D%%\\keys\\%s\">>\"%%D%%\\env-%s.cmd\"\r\n", it.Name, it.Remote, s)
				fmt.Fprintf(&b, "setx %s \"%%D%%\\keys\\%s\" >nul\r\n", it.Name, it.Remote)
			} else {
				fmt.Fprintf(&b, "echo set \"%s=%s\">>\"%%D%%\\env-%s.cmd\"\r\n", it.Name, it.Value, s)
				fmt.Fprintf(&b, "setx %s \"%s\" >nul\r\n", it.Name, it.Value)
			}
		}
	}
	b.WriteString("echo @echo off>\"%D%\\env.cmd\"\r\n")
	b.WriteString("echo if exist \"%%~dp0env-apple.cmd\" call \"%%~dp0env-apple.cmd\">>\"%D%\\env.cmd\"\r\n")
	b.WriteString("echo if exist \"%%~dp0env-google.cmd\" call \"%%~dp0env-google.cmd\">>\"%D%\\env.cmd\"\r\n")
	b.WriteString("echo if exist \"%%~dp0env-admob.cmd\" call \"%%~dp0env-admob.cmd\">>\"%D%\\env.cmd\"\r\n")
	b.WriteString("echo STEP=env-written\r\n")
	return b.String()
}

func winRemoveScript(items []credItem, stores []string) string {
	var b strings.Builder
	b.WriteString("@echo off\r\nset \"D=%USERPROFILE%\\.config\\appctl\"\r\n")
	for _, it := range items {
		if it.File {
			fmt.Fprintf(&b, "del /f /q \"%%D%%\\keys\\%s\" >nul 2>&1 && echo REMOVED %s\r\n", it.Remote, it.Remote)
		}
		fmt.Fprintf(&b, "reg delete HKCU\\Environment /v %s /f >nul 2>&1\r\n", it.Name)
	}
	for _, s := range stores {
		fmt.Fprintf(&b, "del /f /q \"%%D%%\\env-%s.cmd\" >nul 2>&1\r\n", s)
	}
	b.WriteString("if not exist \"%D%\\env-apple.cmd\" if not exist \"%D%\\env-google.cmd\" if not exist \"%D%\\env-admob.cmd\" del /f /q \"%D%\\env.cmd\" >nul 2>&1\r\n")
	b.WriteString("rmdir \"%D%\\keys\" >nul 2>&1\r\nrmdir \"%D%\" >nul 2>&1\r\necho REMOVE_OK\r\n")
	return b.String()
}

func winStatusScript(items []credItem, stores []string) string {
	var b strings.Builder
	b.WriteString("@echo off\r\nset \"D=%USERPROFILE%\\.config\\appctl\"\r\n")
	b.WriteString("if exist \"%D%\\env.cmd\" (echo ENVFILE=yes) else (echo ENVFILE=no)\r\n")
	b.WriteString("icacls \"%D%\" 2>nul | findstr /i /c:\"Everyone\" /c:\"BUILTIN\\Users\" /c:\"Authenticated Users\" >nul\r\nif errorlevel 1 (echo KEYSDIR_MODE=restricted) else (echo KEYSDIR_MODE=open)\r\n")
	for _, it := range items {
		fmt.Fprintf(&b, "reg query HKCU\\Environment /v %s >nul 2>&1\r\nif errorlevel 1 (echo VAR_%s=unset) else (echo VAR_%s=set)\r\n", it.Name, kvKey(it.Name), kvKey(it.Name))
		if it.File {
			fmt.Fprintf(&b, "if exist \"%%D%%\\keys\\%s\" (echo FILE_%s=yes) else (echo FILE_%s=no)\r\n", it.Remote, kvKey(it.Name), kvKey(it.Name))
		}
	}
	b.WriteString(winLiveBlock(stores))
	return b.String()
}

func winLiveBlock(stores []string) string {
	var b strings.Builder
	b.WriteString("where appctl >nul 2>&1\r\nif errorlevel 1 (echo APPCTL=missing & exit /b 0)\r\n")
	for _, s := range stores {
		if s == "admob" {
			b.WriteString("echo STORE=admob\r\necho \"name\": \"credentials.admob\"\r\nappctl admob apps -o json >nul 2>&1\r\nif errorlevel 1 (echo \"verdict\": \"fail\") else (echo \"verdict\": \"pass\")\r\n")
			continue
		}
		fmt.Fprintf(&b, "echo STORE=%s\r\nappctl diagnose --store %s -o json > \"%%TEMP%%\\appctl-creds-%s.json\" 2>nul\r\n", s, s, s)
		fmt.Fprintf(&b, "powershell -NoProfile -Command \"$j = Get-Content -Raw $env:TEMP\\appctl-creds-%s.json | ConvertFrom-Json; $j.result.checks | Where-Object { $_.name -like 'credentials.*' } | ForEach-Object { '\\\"name\\\": \\\"' + $_.name + '\\\"'; '\\\"verdict\\\": \\\"' + $_.verdict + '\\\"' }\"\r\n", s)
		fmt.Fprintf(&b, "del /f /q \"%%TEMP%%\\appctl-creds-%s.json\" >nul 2>&1\r\n", s)
	}
	return b.String()
}

// ---- parsing ---------------------------------------------------------------

var (
	reName    = regexp.MustCompile(`"name": "([^"]+)"`)
	reVerdict = regexp.MustCompile(`"verdict": "([^"]+)"`)
)

// parseLive reads STORE=/name/verdict lines; appctlMissing reports APPCTL=missing.
func parseLive(tail string) (live []credsLive, appctlMissing bool) {
	store, name := "", ""
	for _, l := range strings.Split(tail, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case l == "APPCTL=missing":
			appctlMissing = true
		case strings.HasPrefix(l, "STORE="):
			store = strings.TrimPrefix(l, "STORE=")
		default:
			if m := reName.FindStringSubmatch(l); m != nil {
				name = m[1]
			} else if m := reVerdict.FindStringSubmatch(l); m != nil && name != "" {
				live = append(live, credsLive{Store: store, Check: name, Verdict: m[1]})
				name = ""
			}
		}
	}
	return
}

// parseSHAResults reads the host-side comparison: name -> "ok" | "bad" | "nohash".
func parseSHAResults(tail string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(tail, "\n") {
		f := strings.Fields(l)
		if len(f) != 2 {
			continue
		}
		switch f[0] {
		case "SHA_OK":
			m[f[1]] = "ok"
		case "SHA_BAD":
			m[f[1]] = "bad"
		case "NOHASH":
			m[f[1]] = "nohash"
		}
	}
	return m
}

var reDigest = regexp.MustCompile(`[0-9a-fA-F]{64}`)

// digestOf returns the first 64-hex digest in s (spaces between byte pairs, as old certutil prints, are ignored),
// or "" when there is none, so a malformed tool output can never compare equal to a real digest.
func digestOf(s string) string {
	if m := reDigest.FindString(s); m != "" {
		return strings.ToLower(m)
	}
	if m := reDigest.FindString(strings.ReplaceAll(s, " ", "")); m != "" {
		return strings.ToLower(m)
	}
	return ""
}

// kvKey is the name used in the status output lines. Captured process output passes through redact.Text, which blanks
// the value of any assignment whose name contains "token", so TOKEN is spelled TKN on the wire.
func kvKey(name string) string { return strings.ReplaceAll(name, "TOKEN", "TKN") }

func modeSafe(m string) bool {
	m = strings.TrimSpace(m)
	return m == "restricted" || (len(m) >= 3 && strings.HasSuffix(m, "00"))
}

// hostVars builds credsVar rows from the status script output.
func hostVars(items []credItem, kv map[string]string) []credsVar {
	var out []credsVar
	for _, it := range items {
		k := kvKey(it.Name)
		v := credsVar{Name: it.Name, Store: it.Store, File: it.File, Set: kv["VAR_"+k] == "set"}
		if it.File {
			v.FileExists = kv["FILE_"+k] == "yes"
			v.Mode = kv["MODE_"+k]
			v.SafeMode = v.FileExists && (v.Mode == "" && kv["KEYSDIR_MODE"] == "restricted" || modeSafe(v.Mode))
		}
		out = append(out, v)
	}
	return out
}

func credsIssues(items []credItem, h *credsHost, requireLive bool) {
	for _, v := range h.Vars {
		switch {
		case !v.Set:
			h.Issues = append(h.Issues, v.Name+": not set in a login shell")
		case v.File && !v.FileExists:
			h.Issues = append(h.Issues, v.Name+": the file it points to does not exist")
		case v.File && !v.SafeMode:
			h.Issues = append(h.Issues, v.Name+": key file permissions are too open (mode "+v.Mode+"); expected 600")
		}
	}
	for _, l := range h.Live {
		if l.Verdict == "fail" {
			h.Issues = append(h.Issues, fmt.Sprintf("%s %s: failed on this host", l.Store, l.Check))
		}
	}
}

func classifyCredsHost(h *credsHost, items []credItem) {
	set := 0
	for _, v := range h.Vars {
		if v.Set {
			set++
		}
	}
	switch {
	case set == 0 && !h.EnvFile:
		h.Status = "missing"
	case len(h.Issues) == 0:
		h.Status = "ok"
	default:
		h.Status = "partial"
	}
}

// ---- operations ---------------------------------------------------------------

type credsOpts struct {
	only  string
	apply bool
}

func credsStatusOne(ctx context.Context, host string, items []credItem) credsHost {
	h := credsHost{Host: host}
	if host == "local" {
		h.Host = config.HostAlias()
	}
	goos, goarch, err := detectPlatform(ctx, host)
	if err != nil {
		h.Status, h.Detail = "unreachable", oneLine(err.Error(), 300)
		return h
	}
	h.Platform = goos + "/" + goarch
	stores := storesOf(items)
	var r procResult
	if isLocalHost(host) && goos == "windows" {
		// the local Windows host is read directly: no bash/WSL, no ssh to itself
		r = procResult{Tail: localWinStatusTail(ctx, items, stores, newWinLocalProbe())}
	} else if goos == "windows" {
		r, err = winScriptRun(ctx, host, "appctl-creds-status.cmd", winStatusScript(items, stores))
	} else {
		r, err = hostRun(ctx, host, posixStatusScript(items, stores))
	}
	if err != nil && strings.TrimSpace(r.Tail) == "" {
		h.Status, h.Detail = "unreachable", oneLine(err.Error(), 300)
		return h
	}
	kv := parseKV(r.Tail)
	h.EnvFile = kv["ENVFILE"] == "yes"
	for _, l := range strings.Split(r.Tail, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "WIRED=") {
			h.Wired = append(h.Wired, strings.TrimPrefix(strings.TrimSpace(l), "WIRED="))
		}
	}
	h.Vars = hostVars(items, kv)
	var missing bool
	h.Live, missing = parseLive(r.Tail)
	if missing {
		h.Issues = append(h.Issues, "appctl is not installed on this host: the live credential check could not run (appctl self install --hosts "+host+" --yes)")
	} else if len(h.Live) == 0 && len(h.Vars) > 0 {
		h.Issues = append(h.Issues, "appctl diagnose returned no credential checks on this host (old appctl or no login-shell env): run appctl self status --hosts "+host)
	}
	credsIssues(items, &h, !missing)
	classifyCredsHost(&h, items)
	return h
}

func credsPushOne(ctx context.Context, host string, items []credItem, o credsOpts) credsHost {
	h := credsHost{Host: host}
	goos, goarch, err := detectPlatform(ctx, host)
	if err != nil {
		h.Status, h.Detail = "refused", "host unreachable or unsupported, nothing was changed: "+oneLine(err.Error(), 300)
		return h
	}
	h.Platform = goos + "/" + goarch
	win := goos == "windows"
	if win {
		h.Files = winFilesOf(items)
		h.Steps = []string{`create %USERPROFILE%\.config\appctl\keys and restrict it with icacls to the current user`, "scp each key file", "compare sha256 (certutil) with the local file", `write env-<store>.cmd and env.cmd, set the user environment variables with setx`, "run appctl diagnose credential checks on the host"}
	} else {
		h.Files = posixFiles(items)
		h.Steps = []string{"mkdir -m 700 ~/.config/appctl/keys", "scp each key file (modes set to 600)", "compare sha256 with the local file", "write ~/.config/appctl/env (mode 600) and wire it into ~/.zshenv, ~/.profile, ~/.bash_profile (marker, backups)", "run appctl diagnose credential checks on the host (login shell)"}
	}
	if !o.apply {
		h.Status = "planned"
		return h
	}
	fail := func(msg string) credsHost {
		h.Status, h.Detail = "failed", msg
		return h
	}
	var r procResult
	if win {
		r, err = winScriptRun(ctx, host, "appctl-creds-prep.cmd", winPrepScript())
	} else {
		r, err = hostRun(ctx, host, posixPrepScript())
	}
	if err != nil {
		return fail("prepare directory: " + oneLine(r.Tail+" "+err.Error(), 300))
	}
	want := map[string]string{}
	for _, it := range items {
		if !it.File {
			continue
		}
		sum, err := sha256File(it.Local)
		if err != nil {
			return fail("cannot read the source key file for " + it.Name)
		}
		want[it.Remote] = sum
		dest := ".config/appctl/keys/" + it.Remote
		if err := hostCopy(ctx, host, it.Local, dest); err != nil {
			return fail("copy of " + it.Name + " failed: " + oneLine(err.Error(), 200))
		}
	}
	if win {
		r, err = winScriptRun(ctx, host, "appctl-creds-finalize.cmd", winFinalizeScript(items, want))
	} else {
		r, err = hostRun(ctx, host, posixFinalizeScript(items, want))
	}
	if err != nil {
		return fail("finalize: " + oneLine(r.Tail+" "+err.Error(), 300))
	}
	got := parseSHAResults(r.Tail)
	for name := range want {
		if got[name] != "ok" {
			credsRollbackFiles(ctx, host, items, win)
			if got[name] == "nohash" {
				return fail("no sha256 tool on the host produced a valid 64-hex digest for " + name + " (tried shasum -a 256, sha256sum, openssl dgst -sha256, sha256); the copy was removed")
			}
			return fail("sha256 of the copied key " + name + " differs from the local file (or could not be computed); the copy was removed")
		}
	}
	// verify with the credential checks of appctl diagnose in a login shell on the host
	stores := storesOf(items)
	var lr procResult
	if win {
		lr, _ = winScriptRun(ctx, host, "appctl-creds-live.cmd", "@echo off\r\n"+winLiveBlock(stores))
	} else {
		lr, _ = hostRun(ctx, host, posixLiveBlock(stores))
	}
	var missing bool
	h.Live, missing = parseLive(lr.Tail)
	bad := false
	for _, l := range h.Live {
		if l.Verdict != "pass" {
			bad = true
			h.Issues = append(h.Issues, fmt.Sprintf("%s %s: %s on this host", l.Store, l.Check, l.Verdict))
		}
	}
	switch {
	case bad:
		return fail("the files and variables are in place but the live credential check does not pass on this host (see live[] and issues[]); run appctl self creds remove --hosts " + host + " --yes to undo")
	case missing:
		h.Issues = append(h.Issues, "appctl is not installed on this host, so the live credential check was skipped (appctl self install --hosts "+host+" --yes)")
	case len(h.Live) == 0:
		h.Issues = append(h.Issues, "appctl diagnose returned no credential checks on this host (old appctl?): not verified live")
	}
	h.Status = "pushed"
	return h
}

// credsRollbackFiles removes the copied key files after a failed hash comparison.
func credsRollbackFiles(ctx context.Context, host string, items []credItem, win bool) {
	if win {
		_, _ = winScriptRun(ctx, host, "appctl-creds-remove.cmd", winRemoveScript(items, storesOf(items)))
		return
	}
	_, _ = hostRun(ctx, host, posixRemoveScript(items, storesOf(items)))
}

func credsRemoveOne(ctx context.Context, host string, items []credItem, o credsOpts) credsHost {
	h := credsHost{Host: host}
	goos, goarch, err := detectPlatform(ctx, host)
	if err != nil {
		h.Status, h.Detail = "refused", "host unreachable or unsupported, nothing was changed: "+oneLine(err.Error(), 300)
		return h
	}
	h.Platform = goos + "/" + goarch
	win := goos == "windows"
	if win {
		h.Files = winFilesOf(items)
	} else {
		h.Files = posixFiles(items)
	}
	h.Steps = []string{"delete the key files and the env sections listed in files for the selected stores", "when no store section is left: delete the env file and remove the wiring lines (backups are kept)"}
	if !o.apply {
		h.Status = "planned"
		return h
	}
	var r procResult
	if win {
		r, err = winScriptRun(ctx, host, "appctl-creds-remove.cmd", winRemoveScript(items, storesOf(items)))
	} else {
		r, err = hostRun(ctx, host, posixRemoveScript(items, storesOf(items)))
	}
	if err != nil || !strings.Contains(r.Tail, "REMOVE_OK") {
		h.Status, h.Detail = "failed", "remove: "+oneLine(r.Tail+" "+fmt.Sprint(err), 300)
		return h
	}
	h.Status = "removed"
	return h
}

func localCredsVars(items []credItem) []credsVar {
	var out []credsVar
	for _, it := range items {
		v := credsVar{Name: it.Name, Store: it.Store, File: it.File, Set: it.File || it.Value != ""}
		if it.File {
			if st, err := os.Stat(it.Local); err == nil {
				v.FileExists = true
				if keyFileOS == "windows" {
					// Synthetic mode bits on Windows (MO-16): judge the ACL, as the remote status does.
					switch p := windowsKeyPrivacy(it.Local); {
					case !p.Known:
						v.Mode, v.SafeMode = "unknown", true // not verified; not reported as too open
					case p.Private:
						v.Mode, v.SafeMode = "restricted", true
					default:
						v.Mode = "open"
					}
				} else {
					v.Mode = fmt.Sprintf("%o", st.Mode().Perm())
					v.SafeMode = st.Mode().Perm()&0o077 == 0
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func runCreds(kind string, hosts []string, only string, yes, dryRun bool) error {
	if len(hosts) == 0 && kind == "status" {
		hosts = []string{"local"} // G12: no --hosts means this host, checked in place (no ssh to itself)
	}
	if len(hosts) == 0 {
		return die(apperr.Usage("pass --hosts a,b (or --hosts all: %s)", strings.Join(fleetHosts, ", ")))
	}
	canon, err := parseOneStoreOrAll(only)
	if err != nil {
		return die(err)
	}
	apply := yes && !dryRun && kind != "status"
	if kind == "status" {
		setMode(envelope.ModeRead)
	} else {
		markNeedsYes(yes, dryRun)
		if apply {
			setMode(envelope.ModeApplied)
		} else {
			setMode(envelope.ModeDryRun)
		}
	}
	items, problems := credSources(canon)
	if kind == "push" && len(problems) > 0 {
		return die(apperr.Newf(apperr.CodeCredsPushFailed, "creds push failed: the source on this host is incomplete: %s", strings.Join(problems, "; ")))
	}
	if kind != "push" {
		// status and remove only need the names and file layout, not valid local values
		items, _ = credSources(canon)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	res := credsResult{Action: kind, Only: canon, Applied: apply, Source: localCredsVars(items)}
	if kind == "push" {
		res.Note = "Private keys will live on each target host; revoke by rotating the key at the provider. Signing keystores are never copied."
	}
	failed := 0
	for _, h := range hosts {
		var hr credsHost
		switch kind {
		case "status":
			hr = credsStatusOne(ctx, h, items)
		case "push":
			hr = credsPushOne(ctx, h, items, credsOpts{only: canon, apply: apply})
		default:
			hr = credsRemoveOne(ctx, h, items, credsOpts{only: canon, apply: apply})
		}
		if hr.Status == "failed" || hr.Status == "refused" {
			failed++
		}
		if apply { // host names only: no variable names with values, no paths of secrets
			journalPhase("self creds "+kind, "", "", envelope.ModeApplied, errIf(hr.Status == "failed" || hr.Status == "refused", "host "+h), "host "+h, hr.Status)
		}
		res.Hosts = append(res.Hosts, hr)
	}
	if failed > 0 && kind != "status" {
		cur.result, cur.hasResult = res, true
		return die(apperr.Newf(apperr.CodeCredsPushFailed, "creds %s failed or was refused on %d of %d hosts (see result.hosts[].detail)", kind, failed, len(hosts)))
	}
	return render(res, func() {
		for _, h := range res.Hosts {
			fmt.Printf("%-14s %-12s %-14s %s\n", h.Host, h.Status, h.Platform, h.Detail)
			for _, i := range h.Issues {
				fmt.Println("    issue:", i)
			}
		}
		if kind != "status" && !apply {
			fmt.Println("dry run: re-run with --yes to apply")
		}
	})
}

func parseOneStoreOrAll(only string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(only), "admob") {
		return "admob", nil
	}
	c, err := parseStore(only)
	if err != nil {
		return "", err
	}
	if c == "all" {
		c = ""
	}
	return c, nil
}

func newCredsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "creds", Short: "Distribute publishing credentials to fleet hosts (status, push, remove)",
		Long: "Moves the App Store Connect API key and the Play service-account key from this host to other fleet hosts so agents there can run real store commands, checks them, and removes them again. Run `appctl help credentials` for the exact files created per OS and the security trade-off."}
	var hosts, only string
	var yes, dryRun bool
	mk := func(use, short, long, ex string) *cobra.Command {
		c := &cobra.Command{Use: use, Short: short, Long: long, Example: ex, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := noServer("self creds " + use); err != nil {
					return die(err)
				}
				return runCreds(use, resolveHosts(hosts), only, yes, dryRun)
			}}
		fl := c.Flags()
		fl.StringVar(&hosts, "hosts", "", "Comma-separated ssh aliases, or all ("+strings.Join(fleetHosts, ",")+")")
		fl.StringVar(&hosts, "host", "", "Alias of --hosts for a single host")
		fl.StringVar(&only, "only", "", "Only this store: apple|ios or google|android|play (default: both)")
		if use != "status" {
			fl.BoolVar(&yes, "yes", false, "Apply (default: print the plan)")
			fl.BoolVar(&dryRun, "dry-run", false, "Print the plan only")
		}
		return c
	}
	cmd.AddCommand(
		mk("status", "Per host: which credential variables resolve, key file modes, and whether live auth works (names and booleans only)",
			`Read-only. Without --hosts it checks this host in place. For each host: whether ASC_KEY_FILE, ASC_KEY_ID, ASC_ISSUER_ID, the optional ASC_ANALYTICS_* variables and PLAY_KEY_FILE resolve in a login shell, whether each key file exists and has safe permissions (600; Windows: directory restricted to the user), whether the env file is wired into the login shells, and the credential checks of "appctl diagnose" run on the host (ASC JWT accepted, Google OAuth token obtained). Prints names, modes and booleans only, never values.`,
			"  appctl self creds status\n  appctl self creds status --hosts all\n  appctl self creds status --host mac-studio --only apple -o json\n  appctl self creds status --hosts deadhost   # unreachable hosts are reported per host"),
		mk("push", "Copy the publishing keys to hosts and wire them into the login shells (plan unless --yes)",
			`Copies the .p8 key(s) and the Play service-account JSON to ~/.config/appctl/keys (mode 700, files 600; Windows: %USERPROFILE%\.config\appctl\keys restricted with icacls), compares sha256 after the copy, writes ~/.config/appctl/env (mode 600; Windows: env-<store>.cmd + env.cmd and setx for the pushed names) and wires it idempotently into ~/.zshenv, ~/.profile and ~/.bash_profile (marker "# appctl-creds", backups <file>.bak-pre-appctl-creds). Then runs the credential checks of appctl diagnose on the host. Unreachable hosts are refused before anything is changed. Source: this host's environment/credential files; keystores and signing passwords are never copied. Journaled with host names only. Without --yes only the plan (with the exact files) is printed. See: appctl help credentials.`,
			"  appctl self creds push --hosts mac-studio\n  appctl self creds push --hosts mac-studio,dualrig --only apple --yes\n  appctl self creds push --hosts deadhost --yes   # refused: unreachable"),
		mk("remove", "Delete what push created on hosts and unwire the env file",
			`Deletes the key files and the env sections that push created for the selected stores (--only), and, when nothing is left, the env file and the marker lines in ~/.zshenv, ~/.profile and ~/.bash_profile (Windows: the files and the HKCU\Environment values). The .bak-pre-appctl-creds backups are kept. Revoking the keys themselves is done by rotating them at the provider. Without --yes only the plan is printed.`,
			"  appctl self creds remove --hosts mac-studio\n  appctl self creds remove --hosts mac-studio --only google --yes\n  appctl self creds remove --hosts all --yes"),
	)
	return cmd
}
