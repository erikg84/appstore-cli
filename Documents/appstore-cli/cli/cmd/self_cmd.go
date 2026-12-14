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
	Version     string           `json:"version"`
	Current     *selfBuild       `json:"current,omitempty"`
	Hosts       []selfHostResult `json:"hosts"`
	Applied     bool             `json:"applied"`
	BehindHosts []string         `json:"behind_hosts,omitempty"`
	Next        string           `json:"next,omitempty"`
}

const selfRoot = "$HOME/.local/share/appctl"

// pathMarker identifies the line --fix-path appends; its presence makes re-runs no-ops.
const pathMarker = "# appctl-path"

func isLocalHost(h string) bool {
	return h == "local" || h == "localhost" || h == hostLabel()
}

func hostRun(ctx context.Context, host, script string) (procResult, error) {
	if isLocalHost(host) {
		return runProc(ctx, procSpec{Name: "bash", Args: []string{"-s"}, Stdin: script, Quiet: true})
	}
	return runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, "bash -s"}, Stdin: script, Quiet: true})
}

// hostExec runs one command string through the host's default ssh shell (cmd.exe on Windows).
func hostExec(ctx context.Context, host, command string) (procResult, error) {
	if isLocalHost(host) {
		return procResult{}, fmt.Errorf("hostExec is for remote Windows hosts")
	}
	return runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, command}, Quiet: true})
}

func hostCopy(ctx context.Context, host, local, remote string) error {
	if isLocalHost(host) {
		_, err := runProc(ctx, procSpec{Name: "bash", Args: []string{"-c", fmt.Sprintf("cp %s \"%s\"", shq(local), remote)}, Quiet: true})
		return err
	}
	r, err := runProc(ctx, procSpec{Name: "scp", Args: []string{"-o", "BatchMode=yes", local, host + ":" + strings.ReplaceAll(remote, "$HOME/", "")}, Quiet: true})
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
	// uname failed or is unknown: a Windows host answers cmd.exe's ver.
	w, werr := hostExec(ctx, host, "cmd /c ver")
	if werr == nil && strings.Contains(strings.ToLower(w.Tail), "windows") {
		arch := "amd64"
		if a, aerr := hostExec(ctx, host, "cmd /c echo %PROCESSOR_ARCHITECTURE%"); aerr == nil && strings.Contains(strings.ToUpper(a.Tail), "ARM64") {
			arch = "arm64"
		}
		return "windows", arch, nil
	}
	if uerr != nil && werr != nil {
		return "", "", apperr.Newf(apperr.CodeHostUnreachable, "host %s unreachable over ssh (uname and cmd /c ver both failed): %v %s", host, uerr, oneLine(r.Tail, 160))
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

const winDir = `%USERPROFILE%\.local\bin`

func winInstall(ctx context.Context, host, bin string, res *selfHostResult, build selfBuild) bool {
	steps := []struct{ what, cmd string }{
		{"create directory", `cmd /c "cd /d %USERPROFILE% && if not exist .local\bin mkdir .local\bin"`},
	}
	for _, s := range steps {
		if r, err := hostExec(ctx, host, s.cmd); err != nil {
			res.Status, res.Detail = "failed", s.what+": "+oneLine(r.Tail+" "+err.Error(), 300)
			return false
		}
	}
	if err := hostCopy(ctx, host, bin, ".local/bin/appctl.new.exe"); err != nil {
		res.Status, res.Detail = "failed", "scp: "+oneLine(err.Error(), 300)
		return false
	}
	swap := `cmd /c "cd /d ` + winDir + ` && (if exist appctl.exe copy /y appctl.exe appctl.exe.previous >nul) && move /y appctl.new.exe appctl.exe >nul"`
	if r, err := hostExec(ctx, host, swap); err != nil {
		res.Status, res.Detail = "failed", "swap (is appctl.exe running? close it): "+oneLine(r.Tail+" "+err.Error(), 300)
		return false
	}
	help, err := hostExec(ctx, host, `cmd /c "cd /d `+winDir+` && appctl.exe --help"`)
	if err != nil || !strings.Contains(strings.ToLower(help.Tail), "appctl") {
		res.Status, res.Detail = "failed", "verify appctl.exe --help failed; run: appctl self rollback --host "+host+" --yes: "+oneLine(help.Tail, 200)
		return false
	}
	if v, err := hostExec(ctx, host, `cmd /c "cd /d `+winDir+` && appctl.exe --version"`); err == nil {
		res.Version = lastLine(strings.TrimSpace(v.Tail))
	}
	res.Path = `%USERPROFILE%\.local\bin\appctl.exe`
	winPathCheck(ctx, host, res)
	return true
}

// winPathCheck compares `where appctl` with the installed copy; the PATH edit itself is a human action.
func winPathCheck(ctx context.Context, host string, res *selfHostResult) {
	w, err := hostExec(ctx, host, "cmd /c where appctl")
	if err != nil {
		res.Warnings = append(res.Warnings, "plain `appctl` is not on the PATH of "+host)
	} else {
		first := lastLineFirst(w.Tail)
		res.LoginPath = first
		if first != "" && !strings.Contains(strings.ToLower(first), `.local\bin\appctl.exe`) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("plain `appctl` on %s resolves to %s (e.g. an old cargo build), not %%USERPROFILE%%\\.local\\bin\\appctl.exe", host, first))
		} else if first != "" {
			return
		}
	}
	res.HumanActions = append(res.HumanActions, fmt.Sprintf(`on %s, in PowerShell: [Environment]::SetEnvironmentVariable('Path', "$env:USERPROFILE\.local\bin;" + [Environment]::GetEnvironmentVariable('Path','User'), 'User')  (then open a new session; or delete the old copy, e.g. %%USERPROFILE%%\.cargo\bin\appctl.exe). appctl does not edit the Windows PATH itself`, host))
}

func lastLineFirst(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

func winRollback(ctx context.Context, host string, res *selfHostResult) {
	cmd := `cmd /c "cd /d ` + winDir + ` && if exist appctl.exe.previous (copy /y appctl.exe appctl.exe.swap >nul && move /y appctl.exe.previous appctl.exe >nul && move /y appctl.exe.swap appctl.exe.previous >nul) else (exit /b 3)"`
	if r, err := hostExec(ctx, host, cmd); err != nil {
		res.Status, res.Detail = "failed", "no rollback point on this host (appctl.exe.previous missing) or it could not be swapped: "+oneLine(r.Tail+" "+err.Error(), 200)
		return
	}
	res.Status = "rolled-back"
	if v, err := hostExec(ctx, host, `cmd /c "cd /d `+winDir+` && appctl.exe --version"`); err == nil {
		res.Version = lastLine(strings.TrimSpace(v.Tail))
	}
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
	if goos == "windows" {
		res.Steps = []string{
			fmt.Sprintf("go build windows/%s (appctl.exe, version %s)", goarch, version),
			`scp to %USERPROFILE%\.local\bin\appctl.new.exe`,
			`keep the current copy as appctl.exe.previous (rollback point), then move the new copy over appctl.exe`,
			"verify: appctl.exe --help, then compare `where appctl` with the installed copy",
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
		if winInstall(ctx, host, bin, &res, o.build) {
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
		res.Steps = []string{`swap appctl.exe and appctl.exe.previous in %USERPROFILE%\.local\bin`, "verify appctl.exe --version"}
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
		v, verr := hostExec(ctx, host, `cmd /c "cd /d `+winDir+` && appctl.exe --version"`)
		res.Path = `%USERPROFILE%\.local\bin\appctl.exe`
		if verr != nil {
			res.Status, res.Detail = "missing", "appctl.exe is not installed in "+winDir+" (appctl self install --host "+host+" --yes)"
			winPathCheck(ctx, host, &res)
			return res
		}
		res.Version = lastLine(strings.TrimSpace(v.Tail))
		winPathCheck(ctx, host, &res)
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
			warn("SELF_PATH_SHADOWED", w)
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
			warn("SELF_PATH_SHADOWED", w)
		}
		if hr.Behind {
			res.BehindHosts = append(res.BehindHosts, h)
		}
		res.Hosts = append(res.Hosts, hr)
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
			`Reads $HOME/.local/share/appctl/previous on each host (Windows: swaps appctl.exe and appctl.exe.previous in %USERPROFILE%\.local\bin) and repoints $HOME/.local/bin/appctl at it (the release you rolled back from becomes the new previous, so running it twice flips back). Fails with SELF_INSTALL_FAILED when a host has no rollback point.`,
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
	return cmd
}

const selfInstallLong = `For each host: detect the platform over ssh (uname -sm; if uname fails, cmd /c ver identifies Windows), cross-build with CGO disabled and version, commit and source directory stamped in, copy it to $HOME/.local/share/appctl/releases/<version>-<time>/appctl, remember the previous symlink target in $HOME/.local/share/appctl/previous, atomically repoint $HOME/.local/bin/appctl and verify "appctl --version". Then it checks what plain "appctl" resolves to in the host's login shells (bash -lc, zsh -c) and reports shadowing as a warning with the exact fix; a directory that needs sudo becomes a human_action (appctl never uses sudo). --fix-path appends the PATH line to ~/.zshenv, ~/.profile and ~/.bash_profile (bash login shells skip ~/.profile when ~/.bash_profile exists), backs each file up as <file>.bak-pre-appctl-path, and marks the line with "# appctl-path" so re-runs change nothing.

PREREQUISITES it locates itself and names when missing: the Go toolchain (PATH, $GOROOT/bin, /opt/homebrew/bin, /usr/local/go/bin, ~/go/bin, ~/sdk/go*/bin) and the source checkout (--src, $APPCTL_SRC, source_dir in $APPCTL_HOME/config.json, the binary's own build metadata, its checkout, the cwd, known default paths). The first successful install records source_dir. A failed go build puts its stderr in result.hosts[].detail.

WINDOWS (blackprime, blackpicollo): cross-builds windows/amd64 appctl.exe, scp to %USERPROFILE%\.local\bin\appctl.new.exe, keeps the current copy as appctl.exe.previous, moves the new one in place and verifies "appctl.exe --help". The Windows user PATH is never edited automatically: a shadowing copy (e.g. in %USERPROFILE%\.cargo\bin) is reported with a PowerShell human_action. Other operating systems are reported unsupported_os with manual steps. The local machine is handled without ssh. Without --yes only the plan is printed.`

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
