package cmd

import (
	"context"
	"errors"
	"github.com/dallaslabs/appctl/core/redact"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const testSHA = "0123456789ab"

type fakeHost struct {
	kind        string // "linux" | "windows" | "freebsd" | "dead"
	verify      string // verifyScript output before --fix-path
	verifyFixed string // after --fix-path
	hasInstall  bool
	fixed       bool
	fixRuns     int
	buildErr    string
	winWhere    string
	winVersion  string
	noise       bool // prefix every ssh output with the OpenSSH post-quantum banner
	winFail     string
	winBlock    bool // Smart App Control blocks the new exe
	sac         bool
	winFiles    map[string]bool
	scripts     map[string]string
	cmds        []string
	scp         []string
}

const pqBanner = "** WARNING: connection is not using a post-quantum key exchange algorithm.\n** This session may be vulnerable to \"store now, decrypt later\" attacks.\n** The server may need to be upgraded. See https://openssh.com/pq.html\n"

type fleetFake struct {
	mu     sync.Mutex
	hosts  map[string]*fakeHost
	goArgs [][]string
	goOut  []string
	proc   []string
}

func kvOut(home, bash, zsh, bashWritable, ver string) string {
	o := "HOME_DIR=" + home + "\nINSTALLED_PATH=" + home + "/.local/bin/appctl\nINSTALLED_VERSION=" + ver + "\nLOGIN_BASH=" + bash + "\n"
	if bash != "" {
		o += "LOGIN_BASH_DIR_WRITABLE=" + bashWritable + "\nLOGIN_VERSION=" + ver + "\n"
	}
	if zsh != "-" {
		o += "LOGIN_ZSH=" + zsh + "\n"
	}
	return o
}

func curVer() string { return "appctl version " + selfVersion() + " commit " + testSHA }

// useFleet fakes git, go, ssh and scp for the self commands, and the Go/source prerequisites.
func useFleet(t *testing.T, hosts map[string]*fakeHost) (*fleetFake, string) {
	t.Helper()
	ff := &fleetFake{hosts: hosts}
	src := t.TempDir()
	_ = os.WriteFile(filepath.Join(src, "main.go"), []byte("package main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "go.mod"), []byte("module x\n"), 0o644)
	oldGo, oldRun, oldKnown := goLookup, runProc, knownSourceDirs
	goLookup = func() (string, error) { return "go", nil }
	knownSourceDirs = nil
	runProc = func(ctx context.Context, s procSpec) (procResult, error) {
		ff.mu.Lock()
		defer ff.mu.Unlock()
		ff.proc = append(ff.proc, s.Name+" "+strings.Join(s.Args, " "))
		switch s.Name {
		case "git":
			if len(s.Args) > 0 && s.Args[0] == "rev-parse" {
				return procResult{Tail: testSHA}, nil
			}
			return procResult{}, nil
		case "go":
			ff.goArgs = append(ff.goArgs, s.Args)
			for i, a := range s.Args {
				if a == "-o" {
					ff.goOut = append(ff.goOut, s.Args[i+1])
				}
			}
			for _, h := range ff.hosts {
				if h.buildErr != "" {
					return procResult{Tail: h.buildErr}, errors.New("exit status 1")
				}
			}
			for i, a := range s.Args {
				if a == "-o" {
					_ = os.WriteFile(s.Args[i+1], []byte("bin"), 0o755)
				}
			}
			return procResult{}, nil
		case "scp":
			target := s.Args[len(s.Args)-1]
			h := ff.hosts[strings.SplitN(target, ":", 2)[0]]
			if h != nil {
				h.scp = append(h.scp, target)
				if b, err := os.ReadFile(s.Args[len(s.Args)-2]); err == nil && strings.HasSuffix(target, ".cmd") {
					if h.scripts == nil {
						h.scripts = map[string]string{}
					}
					h.scripts[strings.SplitN(target, ":", 2)[1]] = string(b)
				}
			}
			return procResult{}, nil
		case "ssh":
			host, cmd := s.Args[len(s.Args)-2], s.Args[len(s.Args)-1]
			h := ff.hosts[host]
			if h == nil || h.kind == "dead" {
				return procResult{Tail: pqBanner + "ssh: connect to host " + host + " port 22: Connection refused"}, errors.New("exit status 255")
			}
			if cmd != "bash -s" {
				h.cmds = append(h.cmds, cmd)
				return ff.winCmd(h, cmd)
			}
			sc := s.Stdin
			switch {
			case strings.HasPrefix(sc, "uname"):
				switch h.kind {
				case "windows":
					return procResult{Tail: "'bash' is not recognized as an internal or external command"}, errors.New("exit status 1")
				case "freebsd":
					return procResult{Tail: "FreeBSD amd64"}, nil
				}
				return procResult{Tail: "Linux x86_64"}, nil
			case strings.Contains(sc, "PATH_ADDED"):
				h.fixRuns++
				h.fixed = true
				if h.fixRuns > 1 {
					return procResult{Tail: "PATH_OK /h/.zshenv\nPATH_OK /h/.profile\nPATH_OK /h/.bash_profile"}, nil
				}
				return procResult{Tail: "PATH_ADDED /h/.zshenv\nPATH_ADDED /h/.profile\nPATH_ADDED /h/.bash_profile"}, nil
			case strings.Contains(sc, "LOGIN_BASH="):
				if h.fixed && h.verifyFixed != "" {
					return procResult{Tail: h.verifyFixed}, nil
				}
				return procResult{Tail: h.verify}, nil
			case strings.Contains(sc, "ln -sfn") && strings.Contains(sc, "previous"):
				if strings.Contains(sc, "NO_PREVIOUS") && !h.hasInstall {
					return procResult{Tail: "NO_PREVIOUS"}, errors.New("exit 3")
				}
				h.hasInstall = true
				return procResult{Tail: curVer()}, nil
			}
			return procResult{}, nil
		}
		return procResult{}, nil
	}
	inner := runProc
	runProc = func(ctx context.Context, s procSpec) (procResult, error) {
		r, err := inner(ctx, s)
		if s.Name == "ssh" || s.Name == "scp" {
			for host, h := range ff.hosts {
				if h.noise && strings.Contains(strings.Join(s.Args, " "), host) {
					r.Tail = pqBanner + r.Tail // ssh banner noise on stderr, exit status unaffected
				}
			}
		}
		// the real runner redacts every captured line; the fake must too, or a parser that needs a long token passes here and fails live
		lines := strings.Split(r.Tail, "\n")
		for i, l := range lines {
			lines[i] = redact.Text(l)
		}
		r.Tail = strings.Join(lines, "\n")
		return r, err
	}
	t.Cleanup(func() { goLookup, runProc, knownSourceDirs = oldGo, oldRun, oldKnown })
	return ff, src
}

func scriptVar(body, name string) string {
	for _, l := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, `set "`+name+`=`) {
			return strings.TrimSuffix(strings.TrimPrefix(l, `set "`+name+`=`), `"`)
		}
	}
	return ""
}

// winCmd emulates cmd.exe as the default ssh shell. A command that starts with `cmd /c` reproduces the
// real wrapper bug (a stray quote), so the code under test must never send one.
func (ff *fleetFake) winCmd(h *fakeHost, cmd string) (procResult, error) {
	if strings.HasPrefix(cmd, "cmd /c") || strings.HasPrefix(cmd, `"`) {
		return procResult{Tail: `'` + strings.TrimPrefix(cmd, "cmd /c ") + `"' is not recognized as an internal or external command`}, errors.New("exit status 1")
	}
	if h.kind != "windows" {
		if strings.HasPrefix(cmd, "echo ") {
			return procResult{Tail: strings.TrimPrefix(cmd, "echo ")}, nil
		}
		return procResult{Tail: "bash: " + cmd + ": command not found"}, errors.New("exit status 127")
	}
	if h.winFiles == nil {
		h.winFiles = map[string]bool{}
	}
	switch {
	case cmd == "ver":
		return procResult{Tail: "\nMicrosoft Windows [Version 10.0.26300.1]"}, nil
	case cmd == "echo %OS%":
		return procResult{Tail: "Windows_NT"}, nil
	case cmd == "echo %PROCESSOR_ARCHITECTURE%":
		return procResult{Tail: "AMD64"}, nil
	case cmd == "echo %USERPROFILE%":
		return procResult{Tail: `C:\Users\u`}, nil
	case cmd == "where appctl":
		if h.winWhere == "" {
			return procResult{Tail: "INFO: Could not find files for the given pattern(s)."}, errors.New("exit status 1")
		}
		return procResult{Tail: h.winWhere}, nil
	case strings.HasPrefix(cmd, "if exist "):
		p := strings.TrimSuffix(strings.TrimPrefix(cmd, `if exist "`), `" echo YES`)
		if h.winFiles[p] || (strings.HasSuffix(p, ".previous") && false) {
			return procResult{Tail: "YES"}, nil
		}
		return procResult{}, nil
	case strings.HasPrefix(cmd, "reg query") && strings.Contains(cmd, "VerifiedAndReputablePolicyState"):
		if h.sac {
			return procResult{Tail: "    VerifiedAndReputablePolicyState    REG_DWORD    0x1"}, nil
		}
		return procResult{Tail: "    VerifiedAndReputablePolicyState    REG_DWORD    0x0"}, nil
	case strings.HasPrefix(cmd, "del "):
		return procResult{}, nil
	case strings.HasPrefix(cmd, "appctl-self-"):
		body := h.scripts[cmd]
		switch {
		case strings.Contains(body, "STEP_FAILED=move-new-copy"):
			t := scriptVar(body, "T")
			if h.winBlock {
				return procResult{Tail: "STEP=target T=" + t + " HAD=1\nSTEP=keep-previous RC=0\nSTEP=move-new RC=0\nSTEP=verify-help RC=1 TRY=1\nSTEP_FAILED=blocked-by-policy\nVERIFY_OUT=C:\\x\\appctl.exe was blocked by your organization's Device Guard policy.\nVERIFY_OUT=Contact your support person for more info.\nSTEP=restore-previous RESTORED=yes"}, errors.New("exit status 5")
			}
			if h.winFail != "" {
				return procResult{Tail: "STEP=verify-help RC=4 TRY=3\nSTEP_FAILED=" + h.winFail + "\nVERIFY_OUT=boom"}, errors.New("exit status 4")
			}
			if h.winFiles[t] {
				h.winFiles[t+".previous"] = true
			}
			h.winFiles[t] = true
			h.hasInstall = true
			return procResult{Tail: "VERSION=" + curVer() + "\nINSTALLED=" + t}, nil
		case strings.Contains(body, "NO_PREVIOUS"):
			t := scriptVar(body, "T")
			if !h.winFiles[t+".previous"] {
				return procResult{Tail: "NO_PREVIOUS"}, errors.New("exit status 3")
			}
			return procResult{Tail: "VERSION=appctl version previous"}, nil
		default: // version probe
			if h.winVersion == "" && !h.hasInstall {
				return procResult{Tail: "is not recognized"}, errors.New("exit status 1")
			}
			return procResult{Tail: "VERSION=" + firstNonEmptyStr(h.winVersion, curVer())}, nil
		}
	}
	return procResult{Tail: "'" + cmd + "' is not recognized"}, errors.New("exit status 1")
}

func hostByAlias(r map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, h := range r["hosts"].([]any) {
		m := h.(map[string]any)
		out[m["host"].(string)] = m
	}
	return out
}

func TestSelfAndRemote(t *testing.T) {
	newFixture(t)
	dist := t.TempDir()
	good := kvOut("/home/u", "/home/u/.local/bin/appctl", "/home/u/.local/bin/appctl", "yes", curVer())
	ff, src := useFleet(t, map[string]*fakeHost{
		"linux1": {kind: "linux", verify: good}, "winhost": {kind: "windows", winWhere: `C:\Users\u\.local\bin\appctl.exe`},
		"bsd": {kind: "freebsd"}, "deadhost": {kind: "dead"}, "fresh": {kind: "linux", verify: good},
	})
	env, code := runJSON(t, "self", "rollout", "--hosts", "linux1,winhost,bsd,deadhost", "--src", src, "--out", dist, "--dry-run")
	st := hostByAlias(resultOf(t, env))
	if code != 0 || st["linux1"]["status"] != "planned" || st["winhost"]["status"] != "planned" || st["winhost"]["platform"] != "windows/amd64" ||
		st["bsd"]["status"] != "unsupported_os" || st["deadhost"]["status"] != "failed" || !strings.Contains(st["deadhost"]["detail"].(string), "unreachable") {
		t.Fatalf("plan: %d %v", code, mustJSON(st))
	}
	if len(st["bsd"]["steps"].([]any)) == 0 {
		t.Fatal("unsupported OS must list manual steps")
	}
	if len(ff.goOut) != 0 {
		t.Fatal("dry run built something")
	}
	env, code = runJSON(t, "self", "install", "--hosts", "linux1", "--src", src, "--out", dist, "--yes")
	if code != 0 || hostByAlias(resultOf(t, env))["linux1"]["status"] != "installed" {
		t.Fatalf("install: %d %v", code, env["error"])
	}
	if _, err := os.Stat(filepath.Join(dist, "appctl-linux-amd64")); err != nil {
		t.Fatalf("cross build output missing: %v", err)
	}
	if _, code = runJSON(t, "self", "rollback", "--host", "linux1", "--yes"); code != 0 {
		t.Fatalf("rollback: %d", code)
	}
	env, code = runJSON(t, "self", "rollback", "--host", "fresh", "--yes")
	if code != 5 || errCode(env) != "SELF_INSTALL_FAILED" {
		t.Fatalf("no rollback point: %d %v", code, env["error"])
	}
	if _, code = runJSON(t, "self", "install", "--hosts", "deadhost", "--src", src, "--out", dist, "--yes"); code == 0 {
		t.Fatal("unreachable host must fail")
	}
	// remote run ships the script on stdin, never inline
	fp := useProc(t, func(s procSpec) (procResult, error) { return procResult{Tail: "done"}, nil })
	runJSON(t, "remote", "run", "linux1", "--script", "echo 'quoted \"stuff\"' *.ipa")
	if len(fp.Calls) != 0 {
		t.Fatal("remote run without --yes executed")
	}
	env, code = runJSON(t, "remote", "run", "linux1", "--script", "echo 'quoted \"stuff\"' *.ipa", "--yes")
	c := fp.Calls[0]
	if code != 0 || c.Name != "ssh" || !strings.Contains(c.Stdin, "*.ipa") || strings.Contains(strings.Join(c.Args, " "), "*.ipa") {
		t.Fatalf("remote run: %d %+v", code, c)
	}
}

func TestSelfPrerequisites(t *testing.T) {
	newFixture(t)
	good := kvOut("/home/u", "/home/u/.local/bin/appctl", "-", "yes", curVer())
	ff, src := useFleet(t, map[string]*fakeHost{"h1": {kind: "linux", verify: good}})
	t.Setenv("APPCTL_SRC", "")
	oldSrc := SourceDir
	SourceDir = ""
	t.Cleanup(func() { SourceDir = oldSrc })

	// Go missing: the failure names the prerequisite and where it looked
	goLookup = func() (string, error) { return "", findGoMissing() }
	env, code := runJSON(t, "self", "install", "--hosts", "h1", "--src", src, "--dry-run")
	if code == 0 || errCode(env) != "SELF_INSTALL_FAILED" || !strings.Contains(mustJSON(env["error"]), "Go toolchain") {
		t.Fatalf("missing go: %d %v", code, env["error"])
	}
	goLookup = func() (string, error) { return "go", nil }

	// Go found outside PATH (minimal ssh PATH)
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "bin", "go"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", "/nonexistent")
	t.Setenv("GOROOT", root)
	if p, err := findGo(); err != nil || p != filepath.Join(root, "bin", "go") {
		t.Fatalf("findGo outside PATH: %q %v", p, err)
	}

	// source: nothing known -> every place tried is named
	other := t.TempDir()
	t.Chdir(other)
	env, code = runJSON(t, "self", "install", "--hosts", "h1", "--dry-run")
	msg := mustJSON(env["error"])
	if code == 0 || !strings.Contains(msg, "source checkout was not found") || !strings.Contains(msg, "$APPCTL_SRC") || !strings.Contains(msg, "source_dir") {
		t.Fatalf("missing source: %d %s", code, msg)
	}
	// a recorded source_dir is used
	_ = os.WriteFile(selfConfigPath(), []byte(`{"source_dir":"`+src+`"}`), 0o644)
	env, code = runJSON(t, "self", "install", "--hosts", "h1", "--dry-run")
	if code != 0 {
		t.Fatalf("recorded source_dir not used: %d %v", code, env["error"])
	}
	// the build binary knows where it came from; APPCTL_SRC wins over config
	t.Setenv("APPCTL_SRC", src)
	_ = os.Remove(selfConfigPath())
	if d, err := resolveSelfSrc(""); err != nil || d != src {
		t.Fatalf("APPCTL_SRC: %q %v", d, err)
	}
	t.Setenv("APPCTL_SRC", "")
	SourceDir = src
	if d, err := resolveSelfSrc(""); err != nil || d != src {
		t.Fatalf("build metadata SourceDir: %q %v", d, err)
	}
	SourceDir = ""

	// a successful install records source_dir and stamps commit + source into the binary
	if _, code = runJSON(t, "self", "install", "--hosts", "h1", "--src", src, "--yes"); code != 0 {
		t.Fatalf("install: %d", code)
	}
	if readSelfConfig().SourceDir != src {
		t.Fatalf("source_dir not recorded: %+v", readSelfConfig())
	}
	ld := strings.Join(ff.goArgs[0], " ")
	if !strings.Contains(ld, "cmd.Commit="+testSHA) || !strings.Contains(ld, "cmd.SourceDir="+src) || !strings.Contains(ld, "-buildvcs=false") {
		t.Fatalf("go build args: %s", ld)
	}

	// go build stderr reaches result.hosts[].detail
	ff.hosts["h1"].buildErr = "cmd/x.go:12:3: undefined: nope"
	out2 := t.TempDir()
	env, code = runJSON(t, "self", "install", "--hosts", "h1", "--src", src, "--out", out2, "--yes")
	d := hostByAlias(resultOf(t, env))["h1"]["detail"].(string)
	if code == 0 || !strings.Contains(d, "undefined: nope") || !strings.Contains(d, "go build linux/amd64") {
		t.Fatalf("build stderr missing from detail: %d %q", code, d)
	}
}

func findGoMissing() error { return missingGoError() }

func TestSelfPathVerification(t *testing.T) {
	newFixture(t)
	good := kvOut("/home/u", "/home/u/.local/bin/appctl", "/home/u/.local/bin/appctl", "yes", curVer())
	shadow := kvOut("/home/u", "/usr/local/bin/appctl", "/home/u/.local/bin/appctl", "no", "appctl version old")
	ff, src := useFleet(t, map[string]*fakeHost{
		"clean": {kind: "linux", verify: good}, "shadowed": {kind: "linux", verify: shadow},
		"fixable": {kind: "linux", verify: shadow, verifyFixed: good},
		"nozsh":   {kind: "linux", verify: kvOut("/home/u", "/home/u/.local/bin/appctl", "-", "yes", curVer())},
		"lost":    {kind: "linux", verify: kvOut("/home/u", "", "", "yes", curVer())},
	})
	env, code := runJSON(t, "self", "install", "--hosts", "clean,shadowed,nozsh,lost", "--src", src, "--yes")
	hs := hostByAlias(resultOf(t, env))
	if code != 0 || hs["clean"]["warnings"] != nil || hs["nozsh"]["warnings"] != nil {
		t.Fatalf("clean hosts must not warn: %d %v", code, mustJSON(hs))
	}
	w := mustJSON(hs["shadowed"]["warnings"])
	if !strings.Contains(w, "/usr/local/bin/appctl") || !strings.Contains(w, "--fix-path") || !strings.Contains(w, "shadows") {
		t.Fatalf("shadow warning: %s", w)
	}
	ha := mustJSON(hs["shadowed"]["human_actions"])
	if !strings.Contains(ha, "sudo mv /usr/local/bin/appctl") || !strings.Contains(ha, "never uses sudo") {
		t.Fatalf("shadow human action: %s", ha)
	}
	if !strings.Contains(mustJSON(env["warnings"]), "SELF_PATH_SHADOWED") {
		t.Fatalf("envelope warnings: %v", env["warnings"])
	}
	if !strings.Contains(mustJSON(hs["lost"]["warnings"]), "not found by bash -l") {
		t.Fatalf("missing from PATH: %v", hs["lost"]["warnings"])
	}
	if ff.hosts["shadowed"].fixRuns != 0 {
		t.Fatal("--fix-path ran without the flag")
	}
	// --fix-path edits the startup files, then the re-verification is clean; sudo is never invoked
	env, code = runJSON(t, "self", "install", "--hosts", "fixable", "--src", src, "--fix-path", "--yes")
	h := hostByAlias(resultOf(t, env))["fixable"]
	if code != 0 || ff.hosts["fixable"].fixRuns != 1 || h["warnings"] != nil || !strings.Contains(mustJSON(h["steps"]), "PATH_ADDED /h/.bash_profile") {
		t.Fatalf("fix-path: %d %v", code, mustJSON(h))
	}
	for _, p := range ff.proc {
		if strings.Contains(p, "sudo") {
			t.Fatalf("sudo invoked: %s", p)
		}
	}
	// the plan mentions --fix-path steps
	env, _ = runJSON(t, "self", "install", "--hosts", "clean", "--src", src, "--fix-path")
	if !strings.Contains(mustJSON(env), "bak-pre-appctl-path") {
		t.Fatal("plan lacks the fix-path step")
	}
}

// TestFixPathScriptIsIdempotent runs the real script against a temp HOME.
func TestFixPathScriptIsIdempotent(t *testing.T) {
	home := t.TempDir()
	_ = os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("export A=1"), 0o644) // no trailing newline
	_ = os.WriteFile(filepath.Join(home, ".profile"), []byte("# profile\n"), 0o644)
	run := func() string {
		c := exec.Command("bash", "-s")
		c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		c.Stdin = strings.NewReader(fixPathScript)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("script: %v %s", err, out)
		}
		return string(out)
	}
	first := run()
	if strings.Count(first, "PATH_ADDED") != 3 {
		t.Fatalf("first run: %s", first)
	}
	snap := map[string]string{}
	for _, f := range []string{".zshenv", ".profile", ".bash_profile"} {
		b, _ := os.ReadFile(filepath.Join(home, f))
		snap[f] = string(b)
		if strings.Count(string(b), `export PATH="$HOME/.local/bin:$PATH"`) != 1 || !strings.Contains(string(b), pathMarker) {
			t.Fatalf("%s: %q", f, b)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".bash_profile.bak-pre-appctl-path")); string(b) != "export A=1" {
		t.Fatalf("bash_profile backup: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".profile.bak-pre-appctl-path")); string(b) != "# profile\n" {
		t.Fatalf("profile backup: %q", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".zshenv.bak-pre-appctl-path")); err == nil {
		t.Fatal("a file that did not exist needs no backup")
	}
	if !strings.Contains(snap[".bash_profile"], "export A=1\nexport PATH=") {
		t.Fatalf("existing last line must be kept on its own line: %q", snap[".bash_profile"])
	}
	second := run()
	if strings.Count(second, "PATH_OK") != 3 || strings.Contains(second, "PATH_ADDED") {
		t.Fatalf("second run must be a no-op: %s", second)
	}
	for f, want := range snap {
		if b, _ := os.ReadFile(filepath.Join(home, f)); string(b) != want {
			t.Fatalf("%s changed on re-run", f)
		}
	}
}

func TestSelfWindows(t *testing.T) {
	newFixture(t)
	ff, src := useFleet(t, map[string]*fakeHost{
		// installed by cargo under the profile: replace in place
		"cargo": {kind: "windows", noise: true, winWhere: "C:\\Users\\u\\.cargo\\bin\\appctl.exe", winFiles: map[string]bool{`C:\Users\u\.cargo\bin\appctl.exe`: true}},
		// nothing installed
		"fresh": {kind: "windows", noise: true},
		// a system-wide copy outside the profile shadows
		"sys":  {kind: "windows", winWhere: "C:\\Windows\\System32\\appctl.exe"},
		"dead": {kind: "dead", noise: true},
	})
	dist := t.TempDir()
	env, code := runJSON(t, "self", "install", "--hosts", "cargo,fresh,sys", "--src", src, "--out", dist)
	hs := hostByAlias(resultOf(t, env))
	if code != 0 || hs["cargo"]["status"] != "planned" || hs["cargo"]["platform"] != "windows/amd64" {
		t.Fatalf("plan: %d %v", code, mustJSON(hs))
	}
	if hs["cargo"]["path"] != `C:\Users\u\.cargo\bin\appctl.exe` || !strings.Contains(mustJSON(hs["cargo"]["steps"]), "replace in place") {
		t.Fatalf("must replace the copy PATH finds: %v", mustJSON(hs["cargo"]))
	}
	if hs["fresh"]["path"] != `C:\Users\u\.local\bin\appctl.exe` || hs["sys"]["path"] != `C:\Users\u\.local\bin\appctl.exe` {
		t.Fatalf("fallback target: %v %v", hs["fresh"]["path"], hs["sys"]["path"])
	}
	if len(ff.goOut) != 0 || len(ff.hosts["cargo"].scp) != 0 {
		t.Fatal("the plan must not build or copy")
	}
	env, code = runJSON(t, "self", "install", "--hosts", "cargo,fresh,sys", "--src", src, "--out", dist, "--yes")
	hs = hostByAlias(resultOf(t, env))
	for _, h := range []string{"cargo", "fresh", "sys"} {
		if code != 0 || hs[h]["status"] != "installed" {
			t.Fatalf("install %s: %d %v", h, code, mustJSON(hs[h]))
		}
	}
	if _, err := os.Stat(filepath.Join(dist, "appctl-windows-amd64.exe")); err != nil {
		t.Fatalf("windows build missing: %v", err)
	}
	c := ff.hosts["cargo"]
	if len(c.scp) != 2 || !strings.HasSuffix(c.scp[0], ":appctl-self-new.exe") || !strings.HasSuffix(c.scp[1], ":appctl-self-install.cmd") {
		t.Fatalf("scp: %v", c.scp)
	}
	body := c.scripts["appctl-self-install.cmd"]
	if !strings.Contains(body, `set "T=C:\Users\u\.cargo\bin\appctl.exe"`) || !strings.Contains(body, `"%T%.previous"`) || !strings.Contains(body, "--help") {
		t.Fatalf("install script: %s", body)
	}
	if !strings.Contains(body, "\r\n") {
		t.Fatal("scripts must use CRLF line endings")
	}
	// no wrapper, no quoted first character, anywhere
	for h, fh := range ff.hosts {
		for _, cmd := range fh.cmds {
			if strings.HasPrefix(cmd, "cmd /c") || strings.HasPrefix(cmd, `"`) {
				t.Fatalf("%s: forbidden command shape %q", h, cmd)
			}
		}
	}
	if hs["cargo"]["warnings"] != nil {
		t.Fatalf("in-place replace needs no PATH warning: %v", mustJSON(hs["cargo"]))
	}
	if !strings.Contains(mustJSON(hs["fresh"]["human_actions"]), "SetEnvironmentVariable") || !strings.Contains(mustJSON(hs["fresh"]["warnings"]), "not on the PATH") {
		t.Fatalf("fresh host needs the PATH human action: %v", mustJSON(hs["fresh"]))
	}
	if !strings.Contains(mustJSON(hs["sys"]["warnings"]), `System32\\appctl.exe`) || !strings.Contains(mustJSON(hs["sys"]["human_actions"]), "SetEnvironmentVariable") {
		t.Fatalf("shadow outside the profile: %v", mustJSON(hs["sys"]))
	}
	if strings.Contains(mustJSON(env), "post-quantum") {
		t.Fatalf("ssh banner leaked into the envelope: %s", mustJSON(env))
	}
	// rollback swaps in place; the .previous file exists because a copy was there
	env, code = runJSON(t, "self", "rollback", "--host", "cargo", "--yes")
	if code != 0 || hostByAlias(resultOf(t, env))["cargo"]["status"] != "rolled-back" || !strings.Contains(c.scripts["appctl-self-rollback.cmd"], `move /y "%T%.previous" "%T%"`) {
		t.Fatalf("windows rollback: %d %v", code, mustJSON(env["error"]))
	}
	env, code = runJSON(t, "self", "rollback", "--host", "sys", "--yes")
	if code == 0 {
		t.Fatalf("sys had no previous copy at its own path but .local was installed: %d", code)
	}
	// unreachable stays unreachable; banner noise is not part of the detail
	env, code = runJSON(t, "self", "install", "--hosts", "dead", "--src", src, "--out", dist, "--yes")
	d := mustJSON(env)
	if code == 0 || !strings.Contains(d, "unreachable") || strings.Contains(d, "post-quantum") || strings.Contains(d, "store now") {
		t.Fatalf("dead host: %d %s", code, d)
	}
}

func TestSelfWindowsPolicyBlockAndDiagnostics(t *testing.T) {
	newFixture(t)
	ff, src := useFleet(t, map[string]*fakeHost{
		"sac":   {kind: "windows", sac: true, winBlock: true, winVersion: "appctl version dev commit 333333333333", winWhere: `C:\Users\u\.cargo\bin\appctl.exe`, winFiles: map[string]bool{`C:\Users\u\.cargo\bin\appctl.exe`: true}},
		"flaky": {kind: "windows", winFail: "verify-help", winWhere: `C:\Users\u\.cargo\bin\appctl.exe`, winFiles: map[string]bool{`C:\Users\u\.cargo\bin\appctl.exe`: true}},
	})
	dist := t.TempDir()
	// the plan already warns about Smart App Control and lists the human options
	env, code := runJSON(t, "self", "install", "--hosts", "sac", "--src", src, "--out", dist)
	h := hostByAlias(resultOf(t, env))["sac"]
	if code != 0 || !strings.Contains(mustJSON(h["warnings"]), "Smart App Control") || !strings.Contains(mustJSON(h["human_actions"]), "Authenticode") {
		t.Fatalf("plan: %d %v", code, mustJSON(h))
	}
	if !strings.Contains(mustJSON(env["warnings"]), "SELF_WINDOWS_APP_CONTROL") {
		t.Fatalf("warning code: %v", env["warnings"])
	}
	// status: behind but blocked, and not offered as a rollout target
	env, code = runJSON(t, "self", "status", "--hosts", "sac", "--src", src)
	r := resultOf(t, env)
	if code != 0 || mustJSON(r["blocked_hosts"]) != `["sac"]` || r["behind_hosts"] != nil || r["next"] != nil || !strings.Contains(mustJSON(env["warnings"]), "SELF_HOSTS_BLOCKED") {
		t.Fatalf("status of a blocked host: %d %v", code, mustJSON(r))
	}
	// the install is rolled back and the detail carries the trace and the block message
	env, code = runJSON(t, "self", "install", "--hosts", "sac,flaky", "--src", src, "--out", dist, "--yes")
	hs := hostByAlias(resultOf(t, env))
	d := hs["sac"]["detail"].(string)
	if code == 0 || hs["sac"]["status"] != "failed" || !strings.Contains(d, "Device Guard") || !strings.Contains(d, "verify-help RC=1") || !strings.Contains(d, "rolled back") {
		t.Fatalf("blocked: %d %q", code, d)
	}
	if n := strings.Count(mustJSON(hs["sac"]["human_actions"]), "Smart App Control settings"); n != 1 {
		t.Fatalf("human actions must not repeat: %d", n)
	}
	if !strings.Contains(mustJSON(hs["sac"]["human_actions"]), "Smart App Control settings") || !strings.Contains(mustJSON(hs["sac"]["human_actions"]), "stays in place") {
		t.Fatalf("human actions: %v", hs["sac"]["human_actions"])
	}
	fd := hs["flaky"]["detail"].(string)
	if !strings.Contains(fd, "boom") || !strings.Contains(fd, "TRY=3") || !strings.Contains(fd, "verify-help") {
		t.Fatalf("a plain verify failure must carry trace and output: %q", fd)
	}
	// the script logs every ERRORLEVEL, keeps the verify output, retries, and never discards it
	body := ff.hosts["sac"].scripts["appctl-self-install.cmd"]
	for _, want := range []string{"STEP=keep-previous RC=", "STEP=move-new RC=", "STEP=verify-help RC=%RC% TRY=%TRY%", "LSS 3", `> "%OUT%" 2>&1`, "VERIFY_OUT=", "Device Guard", "blocked-by-policy"} {
		if !strings.Contains(body, want) {
			t.Errorf("install script lacks %q", want)
		}
	}
	if strings.Contains(body, "--help >nul") {
		t.Error("verify output must not be discarded")
	}
}

func TestCleanSSHNoiseAndExitStatus(t *testing.T) {
	in := pqBanner + "Failed to create stream fd: Resource temporarily unavailable\nLinux x86_64"
	if got := cleanSSH(in); got != "Linux x86_64" {
		t.Fatalf("cleanSSH: %q", got)
	}
	// a POSIX host whose uname output is wrapped in the banner is still detected (exit status decides)
	newFixture(t)
	_, src := useFleet(t, map[string]*fakeHost{"nz": {kind: "linux", noise: true, verify: kvOut("/h", "/h/.local/bin/appctl", "-", "yes", curVer())}})
	env, code := runJSON(t, "self", "install", "--hosts", "nz", "--src", src)
	h := hostByAlias(resultOf(t, env))["nz"]
	if code != 0 || h["platform"] != "linux/amd64" {
		t.Fatalf("banner broke detection: %d %v", code, mustJSON(h))
	}
}

func TestSelfStatus(t *testing.T) {
	newFixture(t)
	cur := kvOut("/home/u", "/home/u/.local/bin/appctl", "-", "yes", curVer())
	old := kvOut("/home/u", "/home/u/.local/bin/appctl", "-", "yes", "appctl version dev commit 111111111111")
	none := "HOME_DIR=/home/u\nINSTALLED_PATH=/home/u/.local/bin/appctl\nINSTALLED_VERSION=\nLOGIN_BASH=\n"
	shadow := kvOut("/home/u", "/usr/local/bin/appctl", "-", "no", curVer())
	_, src := useFleet(t, map[string]*fakeHost{
		"cur": {kind: "linux", verify: cur}, "old": {kind: "linux", verify: old}, "none": {kind: "linux", verify: none},
		"shad": {kind: "linux", verify: shadow}, "dead": {kind: "dead"}, "win": {kind: "windows", noise: true, winWhere: `C:\Users\u\.local\bin\appctl.exe`, winVersion: "appctl version dev commit 2222222222222222222222222222222222222222"},
	})
	env, code := runJSON(t, "self", "status", "--hosts", "cur,old,none,shad,dead,win", "--src", src)
	r := resultOf(t, env)
	hs := hostByAlias(r)
	want := map[string]string{"cur": "current", "old": "behind", "none": "missing", "shad": "current", "dead": "unreachable", "win": "behind"}
	for h, s := range want {
		if hs[h]["status"] != s {
			t.Errorf("%s: %v want %s", h, hs[h]["status"], s)
		}
	}
	if code != 0 || env["mode"] != "read" || hs["cur"]["commit"] != testSHA || hs["cur"]["path"] != "/home/u/.local/bin/appctl" {
		t.Fatalf("status: %d %v", code, mustJSON(hs["cur"]))
	}
	if mustJSON(r["behind_hosts"]) != `["old","win"]` || r["next"] != "appctl self rollout --hosts old,win --yes" {
		t.Fatalf("behind: %v %v", r["behind_hosts"], r["next"])
	}
	if hs["shad"]["login_path"] != "/usr/local/bin/appctl" || !strings.Contains(mustJSON(hs["shad"]["warnings"]), "shadows") {
		t.Fatalf("status must show login-shell shadowing: %v", mustJSON(hs["shad"]))
	}
	if !strings.Contains(mustJSON(env["warnings"]), "SELF_HOSTS_BEHIND") {
		t.Fatalf("warnings: %v", env["warnings"])
	}
	cur2 := r["current"].(map[string]any)
	if cur2["commit"] != testSHA {
		t.Fatalf("current build: %v", cur2)
	}
	// appctl --version carries the commit
	old2 := Commit
	Commit = "abc123def456"
	t.Cleanup(func() { Commit = old2 })
	if !strings.Contains(buildID(), "commit abc123def456") {
		t.Fatalf("buildID %q", buildID())
	}
}
