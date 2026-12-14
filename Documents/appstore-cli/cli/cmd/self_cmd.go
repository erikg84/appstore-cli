package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

// fleetHosts are the ssh aliases of the fleet, for `--hosts all`.
var fleetHosts = []string{"macbook-pro", "mac-studio", "mac-mini", "dualrig", "singlerig", "dell-xps", "blackprime", "blackpicollo"}

// knownSourceDirs are checked last when no source directory was given or recorded.
var knownSourceDirs = []string{
	"/Volumes/Repository/project/appstore-cli/Documents/appstore-cli/cli",
	"~/appstore-cli/cli", "~/src/appstore-cli/cli", "~/code/appstore-cli/cli", "~/Documents/appstore-cli/cli",
}

type selfHostResult struct {
	Host         string   `json:"host"`
	Platform     string   `json:"platform,omitempty"` // goos/goarch
	Status       string   `json:"status"`             // planned | installed | rolled-back | failed | unsupported_os | current | behind | missing | unreachable | unknown
	Release      string   `json:"release,omitempty"`
	Previous     string   `json:"previous,omitempty"`
	Version      string   `json:"version,omitempty"` // what `appctl --version` printed
	Commit       string   `json:"commit,omitempty"`
	Path         string   `json:"path,omitempty"`       // where the installed build lives
	LoginPath    string   `json:"login_path,omitempty"` // what plain `appctl` resolves to in a login shell
	Behind       bool     `json:"behind,omitempty"`
	Detail       string   `json:"detail,omitempty"`
	Steps        []string `json:"steps,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	HumanActions []string `json:"human_actions,omitempty"`
}

type selfBuild struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
	Source  string `json:"source,omitempty"`
}

type selfResult struct {
	Version      string           `json:"version"`
	Current      *selfBuild       `json:"current,omitempty"`
	Hosts        []selfHostResult `json:"hosts"`
	Applied      bool             `json:"applied"`
	BehindHosts  []string         `json:"behind_hosts,omitempty"`
	BlockedHosts []string         `json:"blocked_hosts,omitempty"` // behind, but the host blocks unsigned builds (Smart App Control)
	Next         string           `json:"next,omitempty"`
}

const selfRoot = "$HOME/.local/share/appctl"

// pathMarker identifies the line --fix-path appends; its presence makes re-runs no-ops.
const pathMarker = "# appctl-path"

func isLocalHost(h string) bool {
	return h == "local" || h == "localhost" || h == hostLabel()
}

// sshNoise are banner/warning fragments OpenSSH prints on stderr with exit status 0 (or alongside a real
// error); they are never a failure by themselves (the exit status decides) and are dropped from details.
var sshNoise = []string{
	"post-quantum", "store now, decrypt later", "server may need to be upgraded", "openssh.com/pq",
	"failed to create stream fd", "permanently added", "pseudo-terminal will not be allocated",
}

// cleanSSH removes known ssh banner lines from combined process output.
func cleanSSH(s string) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		low := strings.ToLower(l)
		noisy := strings.HasPrefix(strings.TrimSpace(l), "** ")
		for _, n := range sshNoise {
			if strings.Contains(low, n) {
				noisy = true
			}
		}
		if !noisy {
			keep = append(keep, l)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

func cleaned(r procResult, err error) (procResult, error) {
	r.Tail = cleanSSH(r.Tail)
	return r, err
}

func hostRun(ctx context.Context, host, script string) (procResult, error) {
	if isLocalHost(host) {
		return cleaned(runProc(ctx, procSpec{Name: "bash", Args: []string{"-s"}, Stdin: script, Quiet: true}))
	}
	return cleaned(runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, "bash -s"}, Stdin: script, Quiet: true}))
}

// hostExec runs one command through the host's default ssh shell (cmd.exe on Windows). Never prefix
// "cmd /c": sshd already wraps the string and the extra layer leaves a stray quote ('ver"' is not recognized).
// Commands must not start with a double quote; anything with quoting goes through winScript.
func hostExec(ctx context.Context, host, command string) (procResult, error) {
	if isLocalHost(host) {
		return procResult{}, fmt.Errorf("hostExec is for remote Windows hosts")
	}
	return cleaned(runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, command}, Quiet: true}))
}

func hostCopy(ctx context.Context, host, local, remote string) error {
	if isLocalHost(host) {
		_, err := runProc(ctx, procSpec{Name: "bash", Args: []string{"-c", fmt.Sprintf("cp %s \"%s\"", shq(local), remote)}, Quiet: true})
		return err
	}
	r, err := cleaned(runProc(ctx, procSpec{Name: "scp", Args: []string{"-o", "BatchMode=yes", local, host + ":" + strings.ReplaceAll(remote, "$HOME/", "")}, Quiet: true}))
	if err != nil && strings.TrimSpace(r.Tail) != "" {
		return fmt.Errorf("%v: %s", err, oneLine(r.Tail, 300))
	}
	return err
}

// ---- prerequisites: Go toolchain and source directory --------------------

// goLookup finds the go binary; tests replace it.
var goLookup = findGo

func goSearchDirs() []string {
	var d []string
	if r := os.Getenv("GOROOT"); r != "" {
		d = append(d, filepath.Join(r, "bin"))
	}
	home, _ := os.UserHomeDir()
	d = append(d, "/opt/homebrew/bin", "/usr/local/go/bin", "/usr/local/bin", "/usr/lib/go/bin")
	if home != "" {
		d = append(d, filepath.Join(home, "go", "bin"))
		if m, _ := filepath.Glob(filepath.Join(home, "sdk", "go*", "bin")); len(m) > 0 {
			d = append(d, m...)
		}
	}
	return d
}

func findGo() (string, error) {
	if p, err := exec.LookPath("go"); err == nil {
		return p, nil
	}
	for _, d := range goSearchDirs() {
		p := filepath.Join(d, "go")
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", missingGoError()
}

func missingGoError() error {
	return apperr.Newf(apperr.CodeSelfInstallFailed,
		"install of appctl failed: prerequisite missing: the Go toolchain was not found on PATH or in %s. Install it (macOS: brew install go; Linux: https://go.dev/dl/) or set GOROOT, then re-run", strings.Join(goSearchDirs(), ", "))
}

type selfConfig struct {
	SourceDir string `json:"source_dir,omitempty"`
}

func selfConfigPath() string { return filepath.Join(journal.Dir(), "config.json") }

func readSelfConfig() selfConfig {
	var c selfConfig
	if b, err := os.ReadFile(selfConfigPath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// recordSourceDir remembers the checkout in $APPCTL_HOME/config.json (best effort).
func recordSourceDir(dir string) {
	if dir == "" || readSelfConfig().SourceDir == dir {
		return
	}
	c := readSelfConfig()
	c.SourceDir = dir
	if b, err := json.MarshalIndent(c, "", "  "); err == nil {
		_ = os.MkdirAll(filepath.Dir(selfConfigPath()), 0o755)
		_ = os.WriteFile(selfConfigPath(), b, 0o644)
	}
}

// asCLIDir maps a repo root or cli directory to the Go module directory holding main.go ("" if neither).
func asCLIDir(d string) string {
	if d == "" {
		return ""
	}
	d = expandHome(d)
	if fileExists(filepath.Join(d, "main.go")) && fileExists(filepath.Join(d, "go.mod")) {
		return d
	}
	if fileExists(filepath.Join(d, "cli", "main.go")) {
		return filepath.Join(d, "cli")
	}
	return ""
}

// selfSrcCandidates lists where the source may be, in priority order, with a label for the error text.
func selfSrcCandidates() [][2]string {
	var c [][2]string
	add := func(how, d string) { c = append(c, [2]string{how, d}) }
	add("$APPCTL_SRC", os.Getenv("APPCTL_SRC"))
	add("source_dir in "+selfConfigPath(), readSelfConfig().SourceDir)
	add("build metadata of this binary (SourceDir)", SourceDir)
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		exeDir = filepath.Dir(exe)
	}
	add("the checkout containing this binary", walkUpToCLI(exeDir))
	wd, _ := os.Getwd()
	add("the current directory's checkout", walkUpToCLI(wd))
	for _, k := range knownSourceDirs {
		add("known default checkout", k)
	}
	return c
}

func walkUpToCLI(from string) string {
	for d := from; d != "" && d != "/" && d != "." && d != filepath.Dir(d); d = filepath.Dir(d) {
		if asCLIDir(d) != "" {
			return d
		}
	}
	return ""
}

// resolveSelfSrc returns the module dir to build, or an error naming every place that was tried.
func resolveSelfSrc(flag string) (string, error) {
	if flag != "" {
		if d := asCLIDir(flag); d != "" {
			return d, nil
		}
		return "", apperr.Usage("--src %s has no main.go and go.mod (and no cli/main.go): pass the appctl cli module directory", flag)
	}
	var tried []string
	for _, c := range selfSrcCandidates() {
		if d := asCLIDir(c[1]); d != "" {
			return d, nil
		}
		v := c[1]
		if v == "" {
			v = "(unset or not found)"
		}
		tried = append(tried, c[0]+" = "+v)
	}
	return "", apperr.Newf(apperr.CodeSelfInstallFailed,
		"install of appctl failed: prerequisite missing: the appctl source checkout was not found (tried: %s). Pass --src <dir with main.go>, set APPCTL_SRC, or add {\"source_dir\": \"...\"} to %s", strings.Join(tried, "; "), selfConfigPath())
}

func selfSrcDefault() string {
	d, _ := resolveSelfSrc("")
	return d
}

var gitSHA = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// sourceBuild reads the commit and dirty state of the checkout (best effort; empty when git is absent).
func sourceBuild(ctx context.Context, src, version string) selfBuild {
	b := selfBuild{Version: version, Source: src}
	if r, err := runProc(ctx, procSpec{Dir: src, Name: "git", Args: []string{"rev-parse", "--short=12", "HEAD"}, Quiet: true}); err == nil {
		if sha := lastLine(strings.TrimSpace(r.Tail)); gitSHA.MatchString(sha) {
			b.Commit = sha
		}
	}
	if b.Commit != "" {
		if r, err := runProc(ctx, procSpec{Dir: src, Name: "git", Args: []string{"status", "--porcelain", "--untracked-files=no"}, Quiet: true}); err == nil && strings.TrimSpace(r.Tail) != "" {
			b.Dirty = true
		}
	}
	return b
}

// ---- platform detection ---------------------------------------------------

type unsupportedOSError struct{ host, os string }

func (e unsupportedOSError) Error() string {
	return fmt.Sprintf("install of appctl on %s failed: unsupported OS %q", e.host, e.os)
}

func detectPlatform(ctx context.Context, host string) (goos, goarch string, err error) {
	if isLocalHost(host) {
		// the local host is known from the Go runtime: never probe it with uname/ver (no WSL on a Windows box)
		goos, goarch = localPlatform()
		return goos, goarch, nil
	}
	// Windows first: its default shell answers plain `ver`; a POSIX host does not. (Probing uname first
	// could hit a WSL or Git bash on a Windows box and mislabel it Linux.)
	w, werr := hostExec(ctx, host, "ver")
	if werr != nil || !strings.Contains(strings.ToLower(w.Tail), "windows") {
		if o, oerr := hostExec(ctx, host, "echo %OS%"); oerr == nil && strings.Contains(strings.ToLower(o.Tail), "windows_nt") {
			w, werr = o, nil
		}
	}
	if werr == nil && strings.Contains(strings.ToLower(w.Tail), "windows") {
		arch := "amd64"
		if a, aerr := hostExec(ctx, host, "echo %PROCESSOR_ARCHITECTURE%"); aerr == nil && strings.Contains(strings.ToUpper(a.Tail), "ARM64") {
			arch = "arm64"
		}
		return "windows", arch, nil
	}
	r, uerr := hostRun(ctx, host, "uname -sm\n")
	f := strings.Fields(strings.TrimSpace(r.Tail))
	low := strings.ToLower(r.Tail)
	if uerr == nil && len(f) >= 2 && !strings.Contains(low, "not recognized") && !strings.Contains(low, "command not found") {
		switch strings.ToLower(f[0]) {
		case "darwin":
			goos = "darwin"
		case "linux":
			goos = "linux"
		default:
			return "", "", unsupportedOSError{host, f[0]}
		}
		switch f[1] {
		case "arm64", "aarch64":
			goarch = "arm64"
		case "x86_64", "amd64":
			goarch = "amd64"
		default:
			return "", "", apperr.Newf(apperr.CodeSelfInstallFailed, "install of appctl on %s failed: unsupported CPU %s", host, f[1])
		}
		return goos, goarch, nil
	}
	if uerr != nil && werr != nil {
		return "", "", apperr.Newf(apperr.CodeHostUnreachable, "host %s unreachable: neither a Windows shell (ver) nor a POSIX shell (uname -sm) answered over ssh (ver: %v %s; uname: %v %s); check `ssh %s ver` by hand", host, werr, oneLine(w.Tail, 120), uerr, oneLine(r.Tail, 120), host)
	}
	return "", "", unsupportedOSError{host, strings.TrimSpace(firstNonEmptyStr(r.Tail, w.Tail))}
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func manualInstallSteps(goos, goarch string) []string {
	return []string{
		fmt.Sprintf("on a machine with Go: cd <appctl>/cli && GOOS=%s GOARCH=%s CGO_ENABLED=0 go build -trimpath -o appctl .", goos, goarch),
		"copy the binary to the host and put it in a directory on the login-shell PATH",
		"verify on the host: appctl --version",
	}
}

func buildForPlatform(ctx context.Context, src, goos, goarch string, build selfBuild, outDir string) (string, error) {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	out := filepath.Join(outDir, fmt.Sprintf("appctl-%s-%s%s", goos, goarch, ext))
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	gobin, err := goLookup()
	if err != nil {
		return "", err
	}
	_ = os.MkdirAll(outDir, 0o755)
	ld := "-X github.com/dallaslabs/appctl/cli/cmd.Version=" + build.Version +
		" -X github.com/dallaslabs/appctl/cli/cmd.Commit=" + build.Commit +
		" -X github.com/dallaslabs/appctl/cli/cmd.SourceDir=" + src
	env := []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"}
	if d := filepath.Dir(gobin); d != "." {
		env = append(env, "PATH="+d+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	r, err := runProc(ctx, procSpec{Dir: src, Env: env, Name: gobin,
		Args: []string{"build", "-trimpath", "-buildvcs=false", "-ldflags", ld, "-o", out, "."}, Label: "go build " + goos + "/" + goarch})
	if err != nil {
		return "", apperr.Newf(apperr.CodeSelfInstallFailed, "install of appctl failed: go build %s/%s in %s failed: %v: %s", goos, goarch, src, err, oneLine(r.Tail, 900))
	}
	return out, nil
}

// ---- login-shell PATH verification and --fix-path ------------------------

// verifyScript reports the installed build and what plain `appctl` resolves to in login shells.
const verifyScript = `L="$HOME/.local/bin/appctl"
echo "HOME_DIR=$HOME"
echo "INSTALLED_PATH=$L"
if [ -x "$L" ]; then echo "INSTALLED_VERSION=$("$L" --version 2>&1 | tail -n 1)"; else echo "INSTALLED_VERSION="; fi
P=$(bash -lc 'command -v appctl' 2>/dev/null | tail -n 1)
echo "LOGIN_BASH=$P"
if [ -n "$P" ]; then if [ -w "$(dirname "$P")" ]; then echo "LOGIN_BASH_DIR_WRITABLE=yes"; else echo "LOGIN_BASH_DIR_WRITABLE=no"; fi; echo "LOGIN_VERSION=$(bash -lc 'appctl --version' 2>&1 | tail -n 1)"; fi
if command -v zsh >/dev/null 2>&1; then
  Z=$(zsh -c 'command -v appctl' 2>/dev/null | tail -n 1)
  echo "LOGIN_ZSH=$Z"
  if [ -n "$Z" ]; then if [ -w "$(dirname "$Z")" ]; then echo "LOGIN_ZSH_DIR_WRITABLE=yes"; else echo "LOGIN_ZSH_DIR_WRITABLE=no"; fi; fi
fi
`

// fixPathScript appends the PATH line to the three startup files, once, after backing each up.
// bash login shells read ~/.bash_profile and skip ~/.profile when it exists, so all three are needed.
const fixPathScript = `set -e
LINE='export PATH="$HOME/.local/bin:$PATH"  ` + pathMarker + ` (added by appctl self install --fix-path)'
for f in "$HOME/.zshenv" "$HOME/.profile" "$HOME/.bash_profile"; do
  if [ -f "$f" ] && grep -q 'appctl-path' "$f"; then echo "PATH_OK $f"; continue; fi
  if [ -f "$f" ] && [ ! -e "$f.bak-pre-appctl-path" ]; then cp -p "$f" "$f.bak-pre-appctl-path"; fi
  if [ -s "$f" ] && [ -n "$(tail -c 1 "$f")" ]; then printf '\n' >> "$f"; fi
  printf '%s\n' "$LINE" >> "$f"
  echo "PATH_ADDED $f"
done
`

func parseKV(tail string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(tail, "\n") {
		if i := strings.Index(l, "="); i > 0 && !strings.ContainsAny(l[:i], " \t") {
			m[strings.TrimSpace(l[:i])] = strings.TrimSpace(l[i+1:])
		}
	}
	return m
}

// pathFindings turns the verifyScript output into warnings and human actions.
func pathFindings(host string, kv map[string]string) (warns, human []string) {
	want := kv["HOME_DIR"] + "/.local/bin/appctl"
	fixPath := fmt.Sprintf("appctl self install --host %s --fix-path --yes", host)
	for _, sh := range []struct{ name, key string }{{"bash -l", "LOGIN_BASH"}, {"zsh", "LOGIN_ZSH"}} {
		p, present := kv[sh.key]
		if !present {
			continue // zsh not installed
		}
		switch {
		case p == "":
			warns = append(warns, fmt.Sprintf("plain `appctl` is not found by %s on %s; fix: %s", sh.name, host, fixPath))
		case p != want:
			w := fmt.Sprintf("%s on %s resolves `appctl` to %s, which shadows %s", sh.name, host, p, want)
			if kv[sh.key+"_DIR_WRITABLE"] == "no" {
				w += fmt.Sprintf("; the directory is not writable by this user. Fix: %s (puts ~/.local/bin first), and remove the old copy", fixPath)
				ha := fmt.Sprintf("on %s run: sudo mv %s %s.old-pre-appctl (appctl never uses sudo)", host, p, p)
				if !hasStr(human, ha) {
					human = append(human, ha)
				}
			} else {
				w += fmt.Sprintf("; fix: %s, or remove it: mv %s %s.old-pre-appctl", fixPath, p, p)
			}
			warns = append(warns, w)
		}
	}
	return
}

func hasStr(l []string, s string) bool {
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}

// ---- Windows ---------------------------------------------------------------
//
// Everything that needs quoting runs as a generated .cmd script that is scp'd to the user's profile
// directory and executed through the default shell (the same ship-a-script rule as the POSIX hosts).
// Plain one-liners (ver, echo, where, if exist) are sent directly and never start with a quote.

type winTarget struct {
	Profile string   // %USERPROFILE%
	Where   []string // every `where appctl` hit, first = what PATH finds
	Target  string   // the appctl.exe to replace or create
	InPlace bool     // Target is the copy PATH already finds
	Shadow  string   // first PATH hit that is NOT the target (needs a human)
}

const winNewName = "appctl-self-new.exe"

func winLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func winUnder(p, dir string) bool {
	p, dir = strings.ToLower(p), strings.ToLower(strings.TrimRight(dir, `\`))
	return dir != "" && strings.HasPrefix(p, dir+`\`)
}

// winResolve decides where appctl.exe goes: replace in place the copy `where appctl` finds when it lives
// under the user's profile (that is what PATH already resolves), else %USERPROFILE%\.local\bin.
func winResolve(ctx context.Context, host string) (winTarget, error) {
	var t winTarget
	r, err := hostExec(ctx, host, "echo %USERPROFILE%")
	lines := winLines(r.Tail)
	if err != nil || len(lines) == 0 || strings.Contains(lines[len(lines)-1], "%") {
		return t, fmt.Errorf("cannot read %%USERPROFILE%% on %s: %v %s", host, err, oneLine(r.Tail, 120))
	}
	t.Profile = lines[len(lines)-1]
	if w, werr := hostExec(ctx, host, "where appctl"); werr == nil {
		t.Where = winLines(w.Tail)
	}
	t.Target = t.Profile + `\.local\bin\appctl.exe`
	if len(t.Where) > 0 && winUnder(t.Where[0], t.Profile) && strings.HasSuffix(strings.ToLower(t.Where[0]), `appctl.exe`) {
		t.Target, t.InPlace = t.Where[0], true
	} else if len(t.Where) > 0 {
		t.Shadow = t.Where[0]
	}
	return t, nil
}

func winScriptRun(ctx context.Context, host, name, body string) (procResult, error) {
	f, err := os.CreateTemp("", "appctl-self-*.cmd")
	if err != nil {
		return procResult{}, err
	}
	defer os.Remove(f.Name())
	_, _ = f.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	f.Close()
	if err := hostCopy(ctx, host, f.Name(), name); err != nil {
		return procResult{}, fmt.Errorf("scp of %s: %v", name, err)
	}
	r, rerr := hostExec(ctx, host, name)
	_, _ = hostExec(ctx, host, "del "+name)
	return r, rerr
}

// winInstallScript logs STEP=<name> RC=<errorlevel> after every command, keeps the verify output instead of
// discarding it (a policy block message is the whole diagnosis), retries a transient lock, and restores
// the previous copy on any failure. Exit codes: 2 keep-previous, 3 move-new, 4 verify, 5 blocked by policy.
func winInstallScript(target string) string {
	return `@echo off
setlocal
set "NEW=%USERPROFILE%\` + winNewName + `"
set "T=` + target + `"
set "OUT=%TEMP%\appctl-verify.txt"
for %%I in ("%T%") do set "D=%%~dpI"
if not exist "%D%" mkdir "%D%"
if exist "%T%.previous" del /f /q "%T%.previous"
set "HAD=0"
if exist "%T%" set "HAD=1"
echo STEP=target T=%T% HAD=%HAD%
if "%HAD%"=="0" goto place
move /y "%T%" "%T%.previous" >nul
set "RC=%errorlevel%"
echo STEP=keep-previous RC=%RC%
if not "%RC%"=="0" (
  echo STEP_FAILED=keep-previous-copy
  exit /b 2
)
:place
move /y "%NEW%" "%T%" >nul
set "RC=%errorlevel%"
echo STEP=move-new RC=%RC%
if not "%RC%"=="0" (
  echo STEP_FAILED=move-new-copy
  goto restore3
)
set "TRY=0"
:verify
set /a TRY+=1
"%T%" --help > "%OUT%" 2>&1
set "RC=%errorlevel%"
echo STEP=verify-help RC=%RC% TRY=%TRY%
if "%RC%"=="0" goto verified
findstr /i /c:"blocked by" /c:"Device Guard" /c:"Application Control" /c:"Smart App Control" /c:"administrator has blocked" "%OUT%" >nul
if not errorlevel 1 goto blocked
if %TRY% LSS 3 (
  ping -n 3 127.0.0.1 >nul
  goto verify
)
echo STEP_FAILED=verify-help
set "EXIT=4"
goto failed
:blocked
echo STEP_FAILED=blocked-by-policy
set "EXIT=5"
:failed
for /f "usebackq delims=" %%l in ("%OUT%") do echo VERIFY_OUT=%%l
del /f /q "%T%" >nul 2>&1
if exist "%T%.previous" move /y "%T%.previous" "%T%" >nul
if exist "%T%" echo STEP=restore-previous RESTORED=yes
exit /b %EXIT%
:restore3
if exist "%T%.previous" move /y "%T%.previous" "%T%" >nul
exit /b 3
:verified
for /f "delims=" %%v in ('"%T%" --version 2^>^&1') do echo VERSION=%%v
echo INSTALLED=%T%
exit /b 0
`
}

func winRollbackScript(target string) string {
	return `@echo off
setlocal
set "T=` + target + `"
if not exist "%T%.previous" (
  echo NO_PREVIOUS
  exit /b 3
)
move /y "%T%" "%T%.swap" >nul
if errorlevel 1 (
  echo STEP_FAILED=swap
  exit /b 2
)
move /y "%T%.previous" "%T%" >nul
if errorlevel 1 (
  move /y "%T%.swap" "%T%" >nul
  echo STEP_FAILED=restore
  exit /b 4
)
move /y "%T%.swap" "%T%.previous" >nul
for /f "delims=" %%v in ('"%T%" --version 2^>^&1') do echo VERSION=%%v
exit /b 0
`
}

func winVersionScript(target string) string {
	return "@echo off\nfor /f \"delims=\" %%v in ('\"" + target + "\" --version 2^>^&1') do echo VERSION=%%v\n"
}

func winVersionOf(ctx context.Context, host, target string) (string, error) {
	r, err := winScriptRun(ctx, host, "appctl-self-run.cmd", winVersionScript(target))
	return parseKV(r.Tail)["VERSION"], err
}

func winSteps(t winTarget, version string, goarch string) []string {
	where := "install to " + t.Target
	if t.InPlace {
		where = "replace in place the copy PATH already finds: " + t.Target
	}
	steps := []string{
		fmt.Sprintf("go build windows/%s (appctl.exe, version %s)", goarch, version),
		"scp to %USERPROFILE%\\" + winNewName,
		"generated .cmd script (scp'd, run through the default cmd shell): " + where,
		"keep the current copy as " + t.Target + ".previous (rollback point), move the new one in, verify appctl.exe --help (the old copy is restored if it fails)",
		"re-check `where appctl`: the first hit must be the installed copy",
	}
	if t.Shadow != "" {
		steps = append(steps, "human action: "+t.Shadow+" shadows the new copy (not under the user profile)")
	}
	return steps
}

// winPathCheck compares `where appctl` with the target; the Windows PATH edit itself stays a human action.
func winPathCheck(ctx context.Context, host, target string, res *selfHostResult) {
	w, err := hostExec(ctx, host, "where appctl")
	lines := winLines(w.Tail)
	if err != nil || len(lines) == 0 {
		res.Warnings = append(res.Warnings, "plain `appctl` is not on the PATH of "+host)
	} else {
		res.LoginPath = lines[0]
		if strings.EqualFold(lines[0], target) {
			return
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("plain `appctl` on %s resolves to %s, not the installed %s", host, lines[0], target))
	}
	res.HumanActions = append(res.HumanActions, fmt.Sprintf(`on %s, in PowerShell: [Environment]::SetEnvironmentVariable('Path', "%s;" + [Environment]::GetEnvironmentVariable('Path','User'), 'User') (then open a new session), or delete the older copy. appctl does not edit the Windows PATH itself`, host, filepath.Dir(strings.ReplaceAll(target, `\`, "/"))))
}

// winSAC reads the Smart App Control / App Control state without admin rights.
// "enforced" means unsigned binaries without cloud reputation (every self-built appctl.exe) are blocked.
func winSAC(ctx context.Context, host string) string {
	r, err := hostExec(ctx, host, `reg query HKLM\SYSTEM\CurrentControlSet\Control\CI\Policy /v VerifiedAndReputablePolicyState`)
	if err != nil {
		return ""
	}
	switch {
	case strings.Contains(r.Tail, "0x1"):
		return "enforced"
	case strings.Contains(r.Tail, "0x2"):
		return "evaluation"
	}
	return "off"
}

func sacWarning(host string) string {
	return fmt.Sprintf("Smart App Control is enforcing on %s: an unsigned appctl.exe built here is blocked (\"blocked by your organization's Device Guard policy\") unless it is Authenticode-signed by a trusted CA or already has cloud reputation; an install will be rolled back", host)
}

func sacHumanActions(host string) []string {
	return []string{
		"on " + host + ": sign appctl.exe with a certificate that chains to a Microsoft-trusted CA (Authenticode, e.g. Azure Trusted Signing or an EV/OV code-signing cert), then re-run appctl self install; appctl cannot sign",
		"or, as the owner's decision on " + host + ": Windows Security > App & browser control > Smart App Control settings > Off (turning it off cannot be undone without resetting Windows; appctl never changes it)",
		"until then the existing appctl.exe on " + host + " stays in place (the failed install restored it)",
	}
}

// stepLines returns the STEP=... trace lines and the verify output of a script run.
func winTrace(tail string) (steps, out []string) {
	for _, l := range winLines(tail) {
		switch {
		case strings.HasPrefix(l, "STEP="):
			steps = append(steps, strings.TrimPrefix(l, "STEP="))
		case strings.HasPrefix(l, "VERIFY_OUT="):
			out = append(out, strings.TrimPrefix(l, "VERIFY_OUT="))
		}
	}
	return
}

func winInstall(ctx context.Context, host, bin string, t winTarget, res *selfHostResult) bool {
	if err := hostCopy(ctx, host, bin, winNewName); err != nil {
		res.Status, res.Detail = "failed", "scp: "+oneLine(err.Error(), 400)
		return false
	}
	r, err := winScriptRun(ctx, host, "appctl-self-install.cmd", winInstallScript(t.Target))
	kv := parseKV(r.Tail)
	res.Path = t.Target
	steps, out := winTrace(r.Tail)
	if err != nil || kv["STEP_FAILED"] != "" {
		res.Status = "failed"
		why := kv["STEP_FAILED"]
		blocked := why == "blocked-by-policy" || strings.Contains(strings.ToLower(strings.Join(out, " ")), "device guard")
		switch {
		case blocked:
			res.Detail = fmt.Sprintf("the new appctl.exe is blocked from running by Windows code-integrity policy (Smart App Control / Device Guard) and was rolled back. Script trace: %s. Output: %s",
				strings.Join(steps, "; "), oneLine(strings.Join(out, " "), 400))
			for _, a := range sacHumanActions(host) {
				if !hasStr(res.HumanActions, a) {
					res.HumanActions = append(res.HumanActions, a)
				}
			}
		default:
			res.Detail = fmt.Sprintf("windows install step %q failed (the previous copy was restored; if appctl.exe is running, close it). Script trace: %s. Verify output: %s. ssh: %v",
				why, strings.Join(steps, "; "), oneLine(strings.Join(out, " "), 400), err)
		}
		return false
	}
	res.Version = kv["VERSION"]
	winPathCheck(ctx, host, t.Target, res)
	return true
}

func winRollback(ctx context.Context, host string, res *selfHostResult) {
	t, err := winResolve(ctx, host)
	if err != nil {
		res.Status, res.Detail = "failed", err.Error()
		return
	}
	cands := append([]string(nil), t.Where...)
	cands = append(cands, t.Profile+`\.local\bin\appctl.exe`)
	target := ""
	for _, c := range cands {
		if r, e := hostExec(ctx, host, `if exist `+`"`+c+`.previous"`+` echo YES`); e == nil && strings.Contains(r.Tail, "YES") {
			target = c
			break
		}
	}
	if target == "" {
		res.Status, res.Detail = "failed", "no rollback point on this host: no appctl.exe.previous next to "+strings.Join(cands, ", ")
		return
	}
	r, err := winScriptRun(ctx, host, "appctl-self-rollback.cmd", winRollbackScript(target))
	kv := parseKV(r.Tail)
	if err != nil || kv["STEP_FAILED"] != "" {
		res.Status, res.Detail = "failed", fmt.Sprintf("windows rollback step %q failed: %s %v", kv["STEP_FAILED"], oneLine(r.Tail, 300), err)
		return
	}
	res.Status, res.Version, res.Path = "rolled-back", kv["VERSION"], target
}

// ---- install / rollback / status -------------------------------------------

type installOpts struct {
	src, outDir string
	build       selfBuild
	apply       bool
	fixPath     bool
}

func installOne(ctx context.Context, host string, o installOpts) selfHostResult {
	res := selfHostResult{Host: host, Status: "planned"}
	goos, goarch, err := detectPlatform(ctx, host)
	if err != nil {
		res.Status, res.Detail = "failed", oneLine(err.Error(), 400)
		var ue unsupportedOSError
		if asUnsupported(err, &ue) {
			res.Status = "unsupported_os"
			res.Steps = manualInstallSteps("?", "?")
			res.Detail += "; manual steps are listed in steps"
		}
		return res
	}
	res.Platform = goos + "/" + goarch
	version := o.build.Version
	rel := fmt.Sprintf("%s-%s", version, time.Now().UTC().Format("20060102T150405Z"))
	res.Release = rel
	var wt winTarget
	if goos == "windows" {
		var werr error
		if wt, werr = winResolve(ctx, host); werr != nil {
			res.Status, res.Detail = "failed", oneLine(werr.Error(), 300)
			return res
		}
		res.Steps = winSteps(wt, version, goarch)
		res.Path = wt.Target
		if winSAC(ctx, host) == "enforced" {
			res.Warnings = append(res.Warnings, sacWarning(host))
			res.HumanActions = append(res.HumanActions, sacHumanActions(host)...)
		}
	} else {
		res.Steps = []string{
			fmt.Sprintf("go build %s/%s (version %s, commit %s)", goos, goarch, version, shortSHA(o.build.Commit)),
			fmt.Sprintf("copy to %s/releases/%s/appctl", selfRoot, rel),
			"remember the current symlink target in " + selfRoot + "/previous (rollback point)",
			"atomically repoint $HOME/.local/bin/appctl at the new release",
			"verify: appctl --version reports " + version,
		}
		if o.fixPath {
			res.Steps = append(res.Steps, "append `export PATH=\"$HOME/.local/bin:$PATH\"` to ~/.zshenv, ~/.profile, ~/.bash_profile (backups <file>.bak-pre-appctl-path, idempotent)")
		}
		res.Steps = append(res.Steps, "verify plain `appctl` on the login-shell PATH (bash -lc, zsh -c) resolves to the new build; shadowing is reported with the exact fix")
	}
	if !o.apply {
		return res
	}
	bin, err := buildForPlatform(ctx, o.src, goos, goarch, o.build, o.outDir)
	if err != nil {
		res.Status, res.Detail = "failed", oneLine(err.Error(), 1200)
		return res
	}
	if goos == "windows" {
		if winInstall(ctx, host, bin, wt, &res) {
			res.Status = "installed"
		}
		return res
	}
	if r, err := hostRun(ctx, host, fmt.Sprintf("mkdir -p \"%s/releases/%s\" \"$HOME/.local/bin\"\n", selfRoot, rel)); err != nil {
		res.Status, res.Detail = "failed", "mkdir: "+oneLine(r.Tail+" "+err.Error(), 300)
		return res
	}
	if err := hostCopy(ctx, host, bin, fmt.Sprintf("%s/releases/%s/appctl", selfRoot, rel)); err != nil {
		res.Status, res.Detail = "failed", "copy: "+oneLine(err.Error(), 300)
		return res
	}
	script := fmt.Sprintf(`set -e
R="%s"
L="$HOME/.local/bin/appctl"
chmod 755 "$R/releases/%s/appctl"
if [ -L "$L" ]; then readlink "$L" > "$R/previous"; elif [ -e "$L" ]; then mkdir -p "$R/releases/pre-existing" && cp "$L" "$R/releases/pre-existing/appctl" && echo "$R/releases/pre-existing/appctl" > "$R/previous"; fi
ln -sfn "$R/releases/%s/appctl" "$L.new" && mv -f "$L.new" "$L"
"$L" --version
`, selfRoot, rel, rel)
	r, err := hostRun(ctx, host, script)
	if err != nil {
		res.Status, res.Detail = "failed", "install script: "+oneLine(r.Tail+" "+err.Error(), 300)
		return res
	}
	got := strings.TrimSpace(r.Tail)
	res.Version = lastLine(got)
	res.Path = "$HOME/.local/bin/appctl"
	if !strings.Contains(got, version) || (o.build.Commit != "" && !strings.Contains(got, shortSHA(o.build.Commit))) {
		res.Status, res.Detail = "failed", fmt.Sprintf("version check failed: expected %s commit %s, the host reports %q; run appctl self rollback --host %s --yes", version, shortSHA(o.build.Commit), res.Version, host)
		return res
	}
	res.Status = "installed"
	if o.fixPath {
		fr, ferr := hostRun(ctx, host, fixPathScript)
		if ferr != nil {
			res.Warnings = append(res.Warnings, "--fix-path failed: "+oneLine(fr.Tail+" "+ferr.Error(), 300))
		} else {
			for _, l := range strings.Split(fr.Tail, "\n") {
				if strings.HasPrefix(l, "PATH_ADDED") || strings.HasPrefix(l, "PATH_OK") {
					res.Steps = append(res.Steps, strings.TrimSpace(l))
				}
			}
		}
	}
	vr, verr := hostRun(ctx, host, verifyScript)
	if verr != nil {
		res.Warnings = append(res.Warnings, "could not verify the login-shell PATH: "+oneLine(verr.Error(), 200))
		return res
	}
	kv := parseKV(vr.Tail)
	res.LoginPath = kv["LOGIN_BASH"]
	res.Warnings, res.HumanActions = pathFindings(host, kv)
	return res
}

func asUnsupported(err error, out *unsupportedOSError) bool {
	if ue, ok := err.(unsupportedOSError); ok {
		*out = ue
		return true
	}
	return false
}

func warnCodeFor(w string) string {
	if strings.Contains(w, "Smart App Control") {
		return "SELF_WINDOWS_APP_CONTROL"
	}
	return "SELF_PATH_SHADOWED"
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	if s == "" {
		return "unknown"
	}
	return s
}

func rollbackOne(ctx context.Context, host string, apply bool) selfHostResult {
	res := selfHostResult{Host: host, Status: "planned"}
	goos, goarch, derr := detectPlatform(ctx, host)
	if derr == nil {
		res.Platform = goos + "/" + goarch
	}
	if goos == "windows" {
		res.Steps = []string{"find the appctl.exe that has an appctl.exe.previous next to it (the copy `where appctl` finds, else %USERPROFILE%\\.local\\bin)", "swap the two files with a generated .cmd script", "verify appctl.exe --version"}
		if apply {
			winRollback(ctx, host, &res)
		}
		return res
	}
	res.Steps = []string{"read " + selfRoot + "/previous", "repoint $HOME/.local/bin/appctl at it", "verify appctl --version"}
	if !apply {
		return res
	}
	script := fmt.Sprintf(`set -e
R="%s"
L="$HOME/.local/bin/appctl"
[ -s "$R/previous" ] || { echo "NO_PREVIOUS" >&2; exit 3; }
P=$(cat "$R/previous")
[ -e "$P" ] || { echo "PREVIOUS_MISSING $P" >&2; exit 4; }
cur=$(readlink "$L" 2>/dev/null || true)
ln -sfn "$P" "$L.new" && mv -f "$L.new" "$L"
[ -n "$cur" ] && echo "$cur" > "$R/previous" || true
"$L" --version
`, selfRoot)
	r, err := hostRun(ctx, host, script)
	if err != nil {
		res.Status, res.Detail = "failed", "no rollback point on this host (nothing was installed with appctl self install) or it is gone: "+oneLine(r.Tail+" "+err.Error(), 160)
		return res
	}
	res.Status, res.Version = "rolled-back", lastLine(r.Tail)
	return res
}

var commitRe = regexp.MustCompile(`commit ([0-9a-f]{7,40})`)

func statusOne(ctx context.Context, host string, cur selfBuild) selfHostResult {
	res := selfHostResult{Host: host}
	goos, goarch, err := detectPlatform(ctx, host)
	if err != nil {
		res.Status, res.Detail = "unreachable", oneLine(err.Error(), 300)
		var ue unsupportedOSError
		if asUnsupported(err, &ue) {
			res.Status = "unsupported_os"
		}
		return res
	}
	res.Platform = goos + "/" + goarch
	if goos == "windows" {
		t, terr := winResolve(ctx, host)
		if terr != nil {
			res.Status, res.Detail = "unreachable", oneLine(terr.Error(), 300)
			return res
		}
		res.Path = t.Target
		if len(t.Where) == 0 {
			if r, e := hostExec(ctx, host, `if exist "`+t.Target+`" echo YES`); e != nil || !strings.Contains(r.Tail, "YES") {
				res.Status, res.Detail = "missing", "no appctl.exe found by `where appctl` or at "+t.Target+" (appctl self install --host "+host+" --yes)"
				return res
			}
		}
		ver, verr := winVersionOf(ctx, host, t.Target)
		if verr != nil || ver == "" {
			res.Status, res.Detail = "missing", "appctl.exe at "+t.Target+" does not run: "+oneLine(fmt.Sprint(verr), 200)
			return res
		}
		res.Version = ver
		winPathCheck(ctx, host, t.Target, &res)
		if winSAC(ctx, host) == "enforced" {
			res.Warnings = append(res.Warnings, sacWarning(host))
		}
	} else {
		r, rerr := hostRun(ctx, host, verifyScript)
		if rerr != nil {
			res.Status, res.Detail = "unreachable", oneLine(r.Tail+" "+rerr.Error(), 300)
			return res
		}
		kv := parseKV(r.Tail)
		res.Path, res.Version, res.LoginPath = kv["INSTALLED_PATH"], kv["INSTALLED_VERSION"], kv["LOGIN_BASH"]
		if kv["INSTALLED_VERSION"] == "" {
			res.Status, res.Detail = "missing", "no appctl at $HOME/.local/bin/appctl (appctl self install --host "+host+" --yes)"
			res.Warnings, res.HumanActions = pathFindings(host, kv)
			return res
		}
		res.Warnings, res.HumanActions = pathFindings(host, kv)
		if kv["LOGIN_VERSION"] != "" && kv["LOGIN_VERSION"] != kv["INSTALLED_VERSION"] {
			res.Warnings = append(res.Warnings, fmt.Sprintf("the login shell runs a different build (%s) than the installed one (%s)", kv["LOGIN_VERSION"], kv["INSTALLED_VERSION"]))
		}
	}
	if lv := strings.ToLower(res.Version); strings.Contains(lv, "unknown flag") || strings.Contains(lv, "unrecognized") || strings.Contains(lv, "unexpected argument") {
		res.Version = "legacy build (does not support --version)"
	}
	if m := commitRe.FindStringSubmatch(res.Version); m != nil {
		res.Commit = m[1]
	}
	switch {
	case cur.Commit == "":
		res.Status, res.Detail = "unknown", "the source checkout has no readable git commit to compare with"
	case res.Commit == "":
		res.Status, res.Behind = "behind", true
		res.Detail = "the installed build carries no commit id (installed by an older appctl); reinstall"
	case strings.HasPrefix(cur.Commit, res.Commit) || strings.HasPrefix(res.Commit, cur.Commit):
		res.Status = "current"
	default:
		res.Status, res.Behind = "behind", true
		res.Detail = fmt.Sprintf("host build %s, current %s", shortSHA(res.Commit), shortSHA(cur.Commit))
	}
	return res
}

func resolveHosts(s string) []string {
	if s == "all" {
		return append([]string(nil), fleetHosts...)
	}
	return splitHosts(s)
}

func runSelf(kind string, hosts []string, src, version, outDir string, fixPath, yes, dryRun bool) error {
	if kind == "status" {
		return runSelfStatus(hosts, src, version)
	}
	if len(hosts) == 0 {
		return die(apperr.Usage("pass --hosts a,b (or --hosts all: %s)", strings.Join(fleetHosts, ", ")))
	}
	apply := yes && !dryRun
	markNeedsYes(yes, dryRun)
	if apply {
		setMode(envelope.ModeApplied)
	} else {
		setMode(envelope.ModeDryRun)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	opts := installOpts{apply: apply, fixPath: fixPath}
	if kind == "install" {
		if _, err := goLookup(); err != nil {
			return die(err)
		}
		d, err := resolveSelfSrc(src)
		if err != nil {
			return die(err)
		}
		opts.src = d
		opts.build = sourceBuild(ctx, d, version)
		if outDir == "" {
			outDir = filepath.Join(os.TempDir(), "appctl-dist-"+cur.id)
		}
		opts.outDir = outDir
	}
	res := selfResult{Version: version, Applied: apply}
	if kind == "install" {
		b := opts.build
		res.Current = &b
	}
	failed := 0
	for _, h := range hosts {
		var hr selfHostResult
		if kind == "rollback" {
			hr = rollbackOne(ctx, h, apply)
		} else {
			hr = installOne(ctx, h, opts)
		}
		if hr.Status == "failed" {
			failed++
		}
		if apply && hr.Status == "installed" {
			recordSourceDir(opts.src)
		}
		for _, w := range hr.Warnings {
			warn(warnCodeFor(w), w)
		}
		if apply {
			journalPhase("self "+kind, "", "", envelope.ModeApplied, errIf(hr.Status == "failed", hr.Detail), "host "+h, hr.Status)
		}
		res.Hosts = append(res.Hosts, hr)
	}
	if failed > 0 && apply {
		cur.result, cur.hasResult = res, true
		e := apperr.Newf(apperr.CodeSelfInstallFailed, "install of appctl failed on %d of %d hosts (see result.hosts[].detail)", failed, len(hosts))
		return die(e)
	}
	return render(res, func() { printSelf(res, apply) })
}

func runSelfStatus(hosts []string, src, version string) error {
	setMode(envelope.ModeRead)
	if len(hosts) == 0 {
		hosts = []string{"local"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b := selfBuild{Version: version, Commit: buildCommit()}
	if d, err := resolveSelfSrc(src); err == nil {
		b = sourceBuild(ctx, d, version)
		recordSourceDir(d)
	} else {
		note("source checkout not found; comparing with this binary's own commit")
	}
	res := selfResult{Version: version, Current: &b}
	for _, h := range hosts {
		hr := statusOne(ctx, h, b)
		for _, w := range hr.Warnings {
			warn(warnCodeFor(w), w)
		}
		if hr.Behind && strings.Contains(strings.Join(hr.Warnings, " "), "Smart App Control") {
			res.BlockedHosts = append(res.BlockedHosts, h)
			hr.Detail += "; cannot be updated until Windows code-integrity policy allows the build (see human_actions)"
			hr.HumanActions = append(hr.HumanActions, sacHumanActions(h)...)
			res.Hosts = append(res.Hosts, hr)
			continue
		}
		if hr.Behind {
			res.BehindHosts = append(res.BehindHosts, h)
		}
		res.Hosts = append(res.Hosts, hr)
	}
	if len(res.BlockedHosts) > 0 {
		warn("SELF_HOSTS_BLOCKED", fmt.Sprintf("%d host(s) behind but blocked by Smart App Control: %s (human action needed; rollout would be rolled back)", len(res.BlockedHosts), strings.Join(res.BlockedHosts, ",")))
	}
	if len(res.BehindHosts) > 0 {
		res.Next = "appctl self rollout --hosts " + strings.Join(res.BehindHosts, ",") + " --yes"
		warn("SELF_HOSTS_BEHIND", fmt.Sprintf("%d host(s) behind commit %s: %s", len(res.BehindHosts), shortSHA(b.Commit), res.Next))
	}
	return render(res, func() {
		fmt.Printf("current build: %s commit %s\n", b.Version, shortSHA(b.Commit))
		printSelf(res, true)
		if res.Next != "" {
			fmt.Println("next:", res.Next)
		}
	})
}

func printSelf(res selfResult, apply bool) {
	for _, h := range res.Hosts {
		fmt.Printf("%-14s %-14s %-14s %s %s\n", h.Host, h.Status, h.Platform, h.Version, h.Detail)
		for _, w := range h.Warnings {
			fmt.Println("    warning:", w)
		}
		for _, a := range h.HumanActions {
			fmt.Println("    HUMAN:", a)
		}
	}
	if !apply {
		fmt.Println("dry run: re-run with --yes to apply")
	}
}

func errIf(c bool, msg string) error {
	if c {
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func newSelfCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "self", Short: "Install, roll back, roll out and check appctl itself across the fleet",
		Long: "Fleet install of the CLI: build per OS/arch, install to $HOME/.local/share/appctl/releases/<id>, switch $HOME/.local/bin/appctl by symlink, verify the build and the login-shell PATH, roll back with one command, and report which hosts are behind."}
	var hosts, src, outDir string
	var yes, dryRun, fixPath bool
	mk := func(use, short, long, ex, kind string, withFix bool) *cobra.Command {
		c := &cobra.Command{Use: use, Short: short, Long: long, Example: ex, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := noServer("self " + use); err != nil {
					return die(err)
				}
				return runSelf(kind, resolveHosts(hosts), src, selfVersion(), outDir, fixPath, yes, dryRun)
			}}
		fl := c.Flags()
		fl.StringVar(&hosts, "hosts", "", "Comma-separated ssh aliases, or all ("+strings.Join(fleetHosts, ",")+")")
		fl.StringVar(&hosts, "host", "", "Alias of --hosts for a single host")
		if kind != "rollback" {
			fl.StringVar(&src, "src", "", "appctl cli module directory to build from (default: $APPCTL_SRC, source_dir in $APPCTL_HOME/config.json, this binary's build metadata, its checkout, the cwd, then known default paths)")
		}
		if kind == "install" {
			fl.StringVar(&outDir, "out", "", "Directory for cross-built binaries (default: a temp dir)")
		}
		if kind != "status" {
			fl.BoolVar(&yes, "yes", false, "Apply (default: print the plan)")
			fl.BoolVar(&dryRun, "dry-run", false, "Print the plan only")
		}
		if withFix {
			fl.BoolVar(&fixPath, "fix-path", false, "Idempotently put $HOME/.local/bin first on PATH in ~/.zshenv, ~/.profile and ~/.bash_profile (backups <file>.bak-pre-appctl-path); POSIX hosts only, never sudo")
		}
		return c
	}
	cmd.AddCommand(
		mk("install", "Build appctl for each host's OS/arch and install it with a rollback point",
			selfInstallLong, selfInstallExamples, "install", true),
		mk("rollback", "Point appctl on each host back at the previous release",
			`Reads $HOME/.local/share/appctl/previous on each host (Windows: swaps appctl.exe and appctl.exe.previous next to the copy where appctl finds) and repoints $HOME/.local/bin/appctl at it (the release you rolled back from becomes the new previous, so running it twice flips back). Fails with SELF_INSTALL_FAILED when a host has no rollback point.`,
			`  appctl self rollback --host mac-studio --yes
  appctl self rollback --hosts mac-studio,dualrig
  appctl self rollback --host never-installed --yes   # fails: no rollback point`, "rollback", false),
		mk("rollout", "Install on many hosts, one after another, stopping at the first failure",
			`Rolls the current build out to the listed hosts in order via the install procedure (same prerequisites, same Windows support, same --fix-path). Use --dry-run first, and "appctl self status --hosts all" afterwards to verify the whole fleet in one call. Installs are idempotent: a new release id is created each time.`,
			`  appctl self rollout --hosts all --dry-run
  appctl self rollout --hosts macbook-pro,mac-studio,mac-mini --fix-path --yes
  appctl self rollout --hosts blackprime --yes   # Windows: appctl.exe in %USERPROFILE%\.local\bin`, "install", true),
		mk("status", "Show the installed build, its path and which hosts are behind the current commit",
			`Read-only. For each host: installed build id (version and commit from "appctl --version"), the install path, what plain "appctl" resolves to in a login shell (bash -lc, zsh -c; Windows: where appctl) with shadowing warnings, and whether the host is behind the commit of the source checkout. result.behind_hosts and result.next give the rollout command. Without --hosts only this machine is checked.`,
			`  appctl self status --hosts all
  appctl self status --hosts mac-studio,dualrig -o json
  appctl self status --hosts deadhost   # unreachable hosts are reported per host`, "status", false),
	)
	cmd.AddCommand(newCredsCmd())
	return cmd
}

const selfInstallLong = `For each host: detect the platform over ssh (uname -sm; if uname fails, cmd /c ver identifies Windows), cross-build with CGO disabled and version, commit and source directory stamped in, copy it to $HOME/.local/share/appctl/releases/<version>-<time>/appctl, remember the previous symlink target in $HOME/.local/share/appctl/previous, atomically repoint $HOME/.local/bin/appctl and verify "appctl --version". Then it checks what plain "appctl" resolves to in the host's login shells (bash -lc, zsh -c) and reports shadowing as a warning with the exact fix; a directory that needs sudo becomes a human_action (appctl never uses sudo). --fix-path appends the PATH line to ~/.zshenv, ~/.profile and ~/.bash_profile (bash login shells skip ~/.profile when ~/.bash_profile exists), backs each file up as <file>.bak-pre-appctl-path, and marks the line with "# appctl-path" so re-runs change nothing.

PREREQUISITES it locates itself and names when missing: the Go toolchain (PATH, $GOROOT/bin, /opt/homebrew/bin, /usr/local/go/bin, ~/go/bin, ~/sdk/go*/bin) and the source checkout (--src, $APPCTL_SRC, source_dir in $APPCTL_HOME/config.json, the binary's own build metadata, its checkout, the cwd, known default paths). The first successful install records source_dir. A failed go build puts its stderr in result.hosts[].detail.

WINDOWS (blackprime, blackpicollo): detected with the default shell's plain "ver" / "echo %OS%" (never "cmd /c ...": sshd already wraps the command and the extra layer leaves a stray quote). All steps that need quoting run as a generated .cmd script that is scp'd to the profile directory and executed (CRLF, exit status decides). The new appctl.exe is scp'd, then the script keeps the current copy as appctl.exe.previous (rename, so a running exe is fine), moves the new one in and verifies "appctl.exe --help", restoring the old copy on failure. Target: the copy "where appctl" already finds when it lives under %USERPROFILE% (e.g. %USERPROFILE%\.cargo\bin\appctl.exe), replaced in place; otherwise %USERPROFILE%\.local\bin\appctl.exe, and the shadowing copy or the missing PATH entry is reported with a PowerShell human_action (appctl never edits the Windows PATH). The install script logs STEP=<name> RC=<errorlevel> per step, keeps the verify output, retries transient locks and restores the previous copy on any failure; result.hosts[].detail carries that trace. Windows Smart App Control / Device Guard blocks unsigned executables without cloud reputation ("blocked by your organization's Device Guard policy"): the plan and status read its state (reg query HKLM\SYSTEM\CurrentControlSet\Control\CI\Policy VerifiedAndReputablePolicyState), warn up front, and a blocked install is rolled back with human_actions (sign appctl.exe with a certificate from a Microsoft-trusted CA, or the owner turns Smart App Control off, which cannot be undone without a Windows reset). appctl never changes that policy. Other operating systems are reported unsupported_os with manual steps. OpenSSH banner noise on stderr (post-quantum warning, "Failed to create stream fd") never counts as a failure and is stripped from details. The local machine is handled without ssh. Without --yes only the plan is printed.`

const selfInstallExamples = `  appctl self install --hosts mac-studio --yes
  appctl self install --hosts all --fix-path
  appctl self install --hosts dell-xps --yes   # missing Go or source is named as the missing prerequisite`

func selfVersion() string {
	v := appctlVersion()
	if v == "" {
		return "dev"
	}
	return v
}
