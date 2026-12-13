package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/spf13/cobra"
)

// fleetHosts are the ssh aliases of the fleet, for `--hosts all`.
var fleetHosts = []string{"macbook-pro", "mac-studio", "mac-mini", "dualrig", "singlerig", "dell-xps", "blackprime", "blackpicollo"}

type selfHostResult struct {
	Host     string   `json:"host"`
	Platform string   `json:"platform,omitempty"` // goos/goarch
	Status   string   `json:"status"`             // planned | installed | rolled-back | failed | unsupported
	Release  string   `json:"release,omitempty"`
	Previous string   `json:"previous,omitempty"`
	Version  string   `json:"version,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Steps    []string `json:"steps,omitempty"`
}

type selfResult struct {
	Version string           `json:"version"`
	Hosts   []selfHostResult `json:"hosts"`
	Applied bool             `json:"applied"`
}

const selfRoot = "$HOME/.local/share/appctl"

func isLocalHost(h string) bool {
	return h == "local" || h == "localhost" || h == hostLabel()
}

func hostRun(ctx context.Context, host, script string) (procResult, error) {
	if isLocalHost(host) {
		return runProc(ctx, procSpec{Name: "bash", Args: []string{"-s"}, Stdin: script, Quiet: true})
	}
	return runProc(ctx, procSpec{Name: "ssh", Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, "bash -s"}, Stdin: script, Quiet: true})
}

func hostCopy(ctx context.Context, host, local, remote string) error {
	if isLocalHost(host) {
		_, err := runProc(ctx, procSpec{Name: "bash", Args: []string{"-c", fmt.Sprintf("cp %s \"%s\"", shq(local), remote)}, Quiet: true})
		return err
	}
	_, err := runProc(ctx, procSpec{Name: "scp", Args: []string{"-o", "BatchMode=yes", local, host + ":" + strings.ReplaceAll(remote, "$HOME/", "")}, Quiet: true})
	return err
}

func detectPlatform(ctx context.Context, host string) (goos, goarch string, err error) {
	r, err := hostRun(ctx, host, "uname -sm\n")
	if err != nil {
		return "", "", apperr.Newf(apperr.CodeHostUnreachable, "host %s unreachable: %v", host, err)
	}
	f := strings.Fields(strings.TrimSpace(r.Tail))
	if len(f) < 2 {
		return "", "", apperr.Newf(apperr.CodeSelfInstallFailed, "install of appctl on %s failed: cannot detect the platform (uname -sm gave %q); this host has no POSIX shell, install by hand", host, strings.TrimSpace(r.Tail))
	}
	switch strings.ToLower(f[0]) {
	case "darwin":
		goos = "darwin"
	case "linux":
		goos = "linux"
	default:
		return "", "", apperr.Newf(apperr.CodeSelfInstallFailed, "install of appctl on %s failed: unsupported OS %s (install by hand)", host, f[0])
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

func buildForPlatform(ctx context.Context, src, goos, goarch, version, outDir string) (string, error) {
	out := filepath.Join(outDir, fmt.Sprintf("appctl-%s-%s", goos, goarch))
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	_ = os.MkdirAll(outDir, 0o755)
	_, err := runProc(ctx, procSpec{Dir: src, Env: []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"}, Name: "go",
		Args: []string{"build", "-trimpath", "-ldflags", "-X github.com/dallaslabs/appctl/cli/cmd.Version=" + version, "-o", out, "."}, Label: "go build " + goos + "/" + goarch})
	if err != nil {
		return "", apperr.Newf(apperr.CodeSelfInstallFailed, "install of appctl failed: go build %s/%s failed: %v", goos, goarch, err)
	}
	return out, nil
}

func installOne(ctx context.Context, host, src, version, outDir string, apply bool) selfHostResult {
	res := selfHostResult{Host: host, Status: "planned"}
	goos, goarch, err := detectPlatform(ctx, host)
	if err != nil {
		res.Status, res.Detail = "failed", oneLine(err.Error(), 200)
		if strings.Contains(err.Error(), "unsupported") || strings.Contains(err.Error(), "no POSIX") {
			res.Status = "unsupported"
		}
		return res
	}
	res.Platform = goos + "/" + goarch
	rel := fmt.Sprintf("%s-%s", version, time.Now().UTC().Format("20060102T150405Z"))
	res.Release = rel
	res.Steps = []string{
		fmt.Sprintf("go build %s/%s (version %s)", goos, goarch, version),
		fmt.Sprintf("copy to %s/releases/%s/appctl", selfRoot, rel),
		"remember the current symlink target in " + selfRoot + "/previous (rollback point)",
		"atomically repoint $HOME/.local/bin/appctl at the new release",
		"verify: appctl --version reports " + version,
	}
	if !apply {
		return res
	}
	bin, err := buildForPlatform(ctx, src, goos, goarch, version, outDir)
	if err != nil {
		res.Status, res.Detail = "failed", oneLine(err.Error(), 200)
		return res
	}
	if _, err := hostRun(ctx, host, fmt.Sprintf("mkdir -p \"%s/releases/%s\" \"$HOME/.local/bin\"\n", selfRoot, rel)); err != nil {
		res.Status, res.Detail = "failed", "mkdir: "+oneLine(err.Error(), 160)
		return res
	}
	if err := hostCopy(ctx, host, bin, fmt.Sprintf("%s/releases/%s/appctl", selfRoot, rel)); err != nil {
		res.Status, res.Detail = "failed", "copy: "+oneLine(err.Error(), 160)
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
		res.Status, res.Detail = "failed", "install script: "+oneLine(err.Error(), 160)
		return res
	}
	got := strings.TrimSpace(r.Tail)
	res.Version = lastLine(got)
	if !strings.Contains(got, version) {
		res.Status, res.Detail = "failed", fmt.Sprintf("version check failed: expected %s, the host reports %q; run appctl self rollback --host %s --yes", version, res.Version, host)
		return res
	}
	res.Status = "installed"
	return res
}

func rollbackOne(ctx context.Context, host string, apply bool) selfHostResult {
	res := selfHostResult{Host: host, Status: "planned"}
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

func selfSrcDefault() string {
	if v := os.Getenv("APPCTL_SRC"); v != "" {
		return v
	}
	if wd, err := os.Getwd(); err == nil {
		for d := wd; d != "/" && d != "."; d = filepath.Dir(d) {
			if fileExists(filepath.Join(d, "cli", "main.go")) {
				return filepath.Join(d, "cli")
			}
			if fileExists(filepath.Join(d, "main.go")) && fileExists(filepath.Join(d, "go.mod")) {
				return d
			}
		}
	}
	return ""
}

func resolveHosts(s string) []string {
	if s == "all" {
		return append([]string(nil), fleetHosts...)
	}
	return splitHosts(s)
}

func runSelf(kind string, hosts []string, src, version, outDir string, yes, dryRun bool) error {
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
	if src == "" {
		src = selfSrcDefault()
	}
	if kind == "install" && src == "" {
		return die(apperr.Usage("cannot find the appctl source: pass --src <dir with main.go> or set APPCTL_SRC"))
	}
	if outDir == "" {
		outDir = filepath.Join(os.TempDir(), "appctl-dist-"+cur.id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	res := selfResult{Version: version, Applied: apply}
	failed := 0
	for _, h := range hosts {
		var hr selfHostResult
		if kind == "rollback" {
			hr = rollbackOne(ctx, h, apply)
		} else {
			hr = installOne(ctx, h, src, version, outDir, apply)
		}
		if hr.Status == "failed" {
			failed++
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
	return render(res, func() {
		for _, h := range res.Hosts {
			fmt.Printf("%-14s %-12s %-14s %s %s\n", h.Host, h.Status, h.Platform, h.Version, h.Detail)
		}
		if !apply {
			fmt.Println("dry run: re-run with --yes to apply")
		}
	})
}

func errIf(c bool, msg string) error {
	if c {
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func newSelfCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "self", Short: "Install, roll back and roll out appctl itself across the fleet",
		Long: "Fleet install of the CLI: build per OS/arch, install to $HOME/.local/share/appctl/releases/<id>, switch $HOME/.local/bin/appctl by symlink, verify the version, roll back with one command."}
	var hosts, src, outDir string
	var yes, dryRun bool
	mk := func(use, short, long, ex, kind string) *cobra.Command {
		c := &cobra.Command{Use: use, Short: short, Long: long, Example: ex, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := noServer("self " + use); err != nil {
					return die(err)
				}
				return runSelf(kind, resolveHosts(hosts), src, selfVersion(), outDir, yes, dryRun)
			}}
		fl := c.Flags()
		fl.StringVar(&hosts, "hosts", "", "Comma-separated ssh aliases, or all ("+strings.Join(fleetHosts, ",")+")")
		fl.StringVar(&hosts, "host", "", "Alias of --hosts for a single host")
		fl.StringVar(&src, "src", "", "appctl cli module directory to build from (default: found from the cwd or $APPCTL_SRC)")
		fl.StringVar(&outDir, "out", "", "Directory for cross-built binaries (default: a temp dir)")
		fl.BoolVar(&yes, "yes", false, "Apply (default: print the plan)")
		fl.BoolVar(&dryRun, "dry-run", false, "Print the plan only")
		return c
	}
	cmd.AddCommand(
		mk("install", "Build appctl for each host's OS/arch and install it with a rollback point",
			`For each host: detect the platform over ssh (uname -sm), cross-build with CGO disabled and the version stamped in, copy it to $HOME/.local/share/appctl/releases/<version>-<time>/appctl, remember the previous symlink target in $HOME/.local/share/appctl/previous, atomically repoint $HOME/.local/bin/appctl and verify "appctl --version". A failed verification marks the host failed and names the rollback command. The local machine is handled without ssh. Hosts without a POSIX shell (Windows) are reported unsupported: install those by hand. Without --yes only the plan is printed.`,
			`  appctl self install --hosts mac-studio --yes
  appctl self install --hosts all
  appctl self install --hosts dell-xps --yes   # unsupported/unreachable hosts are reported per host`, "install"),
		mk("rollback", "Point appctl on each host back at the previous release",
			`Reads $HOME/.local/share/appctl/previous on each host and repoints $HOME/.local/bin/appctl at it (the release you rolled back from becomes the new previous, so running it twice flips back). Fails with SELF_INSTALL_FAILED when a host has no rollback point.`,
			`  appctl self rollback --host mac-studio --yes
  appctl self rollback --hosts mac-studio,dualrig
  appctl self rollback --host never-installed --yes   # fails: no rollback point`, "rollback"),
		mk("rollout", "Install on many hosts, one after another, stopping at the first failure",
			`Rolls the current build out to the listed hosts in order via the install procedure. Use --dry-run first. After a failure the remaining hosts are untouched; fix or roll back that host and run again (installs are idempotent: a new release id is created each time).`,
			`  appctl self rollout --hosts all --dry-run
  appctl self rollout --hosts macbook-pro,mac-studio,mac-mini --yes
  appctl self rollout --hosts blackprime --yes   # Windows: reported unsupported`, "install"),
	)
	return cmd
}

func selfVersion() string {
	v := appctlVersion()
	if v == "" {
		return "dev"
	}
	return v
}
