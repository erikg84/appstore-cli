package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/dallaslabs/appctl/core/redact"
)

type credHost struct {
	kind     string // linux | windows | dead
	files    map[string]string
	env      map[string]bool // variables set in the login shell after push
	wired    bool
	tamper   bool   // the copy arrives corrupted
	liveFail string // store whose live check fails
	noAppctl bool
	scripts  map[string]string
	calls    []string
}

type credFleet struct {
	mu    sync.Mutex
	hosts map[string]*credHost
	log   []string
}

// shaVerdict emulates the host-side comparison: only a verdict line leaves the host.
func shaVerdict(name, want, content string) string {
	if sumOf(content) == want {
		return "SHA_OK " + name
	}
	return "SHA_BAD " + name
}

func sumOf(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// secrets are assembled so that no secret-shaped literal sits in the source
var (
	secretKeyText = "TOP" + "SECRET" + "-KEY-" + "BODY"
	secretKeyID   = "KEY" + "ID" + "7Q" + "X9"
	secretIssuer  = "1111" + "2222-3333-4444-" + "5555-666677778888"
	secretPlay    = "{\"private_key\":\"PLAY" + "SECRET" + "BODY\"}"
)

func useCredsSource(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	p8 := filepath.Join(dir, "AuthKey_X.p8")
	pj := filepath.Join(dir, "play.json")
	an := filepath.Join(dir, "AuthKey_AN.p8")
	_ = os.WriteFile(p8, []byte(secretKeyText), 0o600)
	_ = os.WriteFile(pj, []byte(secretPlay), 0o600)
	_ = os.WriteFile(an, []byte(secretKeyText+"-ANALYTICS"), 0o600)
	t.Setenv("ASC_KEY_FILE", p8)
	t.Setenv("ASC_KEY_ID", secretKeyID)
	t.Setenv("ASC_ISSUER_ID", secretIssuer)
	t.Setenv("ASC_ANALYTICS_KEY_FILE", an)
	t.Setenv("ASC_ANALYTICS_KEY_ID", "AN"+"KEY"+"01")
	t.Setenv("ASC_ANALYTICS_ISSUER_ID", secretIssuer)
	t.Setenv("PLAY_KEY_FILE", pj)
}

var (
	reChmod   = regexp.MustCompile(`chmod 600 "\$K/([^"]+)"`)
	reWinH    = regexp.MustCompile(`keys\\([^"]+)" SHA256`)
	reWinWant = regexp.MustCompile(`"!H!"=="([0-9a-f]{64})"`)
	reChk     = regexp.MustCompile(`chk '([^']+)' '([0-9a-f]{64})'`)
	reExp     = regexp.MustCompile(`export ([A-Z_]+)=`)
	reSetx    = regexp.MustCompile(`setx ([A-Z_]+) `)
)

func useCredFleet(t *testing.T, hosts map[string]*credHost) *credFleet {
	t.Helper()
	cf := &credFleet{hosts: hosts}
	old, oldGo := runProc, goLookup
	inner := func(ctx context.Context, s procSpec) (procResult, error) {
		cf.mu.Lock()
		defer cf.mu.Unlock()
		cf.log = append(cf.log, s.Name+" "+strings.Join(s.Args, " "))
		switch s.Name {
		case "scp":
			dst := s.Args[len(s.Args)-1]
			parts := strings.SplitN(dst, ":", 2)
			h := cf.hosts[parts[0]]
			if h == nil || h.kind == "dead" {
				return procResult{}, errors.New("exit status 255")
			}
			b, _ := os.ReadFile(s.Args[len(s.Args)-2])
			if strings.HasSuffix(parts[1], ".cmd") {
				if h.scripts == nil {
					h.scripts = map[string]string{}
				}
				h.scripts[parts[1]] = string(b)
				return procResult{}, nil
			}
			body := string(b)
			if h.tamper {
				body += "X"
			}
			if h.files == nil {
				h.files = map[string]string{}
			}
			h.files[parts[1]] = body
			return procResult{}, nil
		case "bash":
			h := cf.hosts["local"]
			if h == nil || len(s.Args) == 0 || s.Args[0] != "-s" {
				return procResult{}, nil
			}
			return cf.posix(h, s.Stdin)
		case "ssh":
			host, cmd := s.Args[len(s.Args)-2], s.Args[len(s.Args)-1]
			h := cf.hosts[host]
			if h == nil || h.kind == "dead" {
				return procResult{Tail: "ssh: connect to host " + host + ": Connection refused"}, errors.New("exit status 255")
			}
			h.calls = append(h.calls, cmd+" | "+s.Stdin)
			if cmd != "bash -s" {
				return cf.win(h, cmd)
			}
			if h.kind == "windows" {
				return procResult{Tail: "'bash' is not recognized"}, errors.New("exit status 1")
			}
			return cf.posix(h, s.Stdin)
		}
		return procResult{}, nil
	}
	// like the real runner, every captured line passes through redact.Text: a digest echoed by a script would be blanked
	runProc = func(ctx context.Context, s procSpec) (procResult, error) {
		r, err := inner(ctx, s)
		lines := strings.Split(r.Tail, "\n")
		for i, l := range lines {
			lines[i] = redact.Text(l)
		}
		r.Tail = strings.Join(lines, "\n")
		return r, err
	}
	t.Cleanup(func() { runProc, goLookup = old, oldGo })
	return cf
}

func (cf *credFleet) liveTail(h *credHost, stores []string) string {
	if h.noAppctl {
		return "APPCTL=missing\n"
	}
	var b strings.Builder
	for _, s := range stores {
		b.WriteString("STORE=" + s + "\n")
		v := "pass"
		if h.liveFail == s {
			v = "fail"
		}
		b.WriteString("        \"name\": \"credentials.env\",\n        \"verdict\": \"pass\",\n        \"name\": \"credentials.auth\",\n        \"verdict\": \"" + v + "\",\n")
	}
	return b.String()
}

func storesIn(s string) []string {
	var out []string
	for _, st := range []string{"apple", "google", "admob"} {
		if st == "admob" {
			if strings.Contains(s, "STORE=admob") {
				out = append(out, st)
			}
			continue
		}
		if strings.Contains(s, "for s in") && strings.Contains(strings.SplitN(s, "for s in", 2)[1][:30], st) {
			out = append(out, st)
		}
	}
	return out
}

func (cf *credFleet) posix(h *credHost, sc string) (procResult, error) {
	switch {
	case strings.HasPrefix(sc, "uname"):
		return procResult{Tail: "Linux x86_64"}, nil
	case strings.Contains(sc, "appctl-creds-op: prep"):
		return procResult{Tail: "PREP_OK"}, nil
	case strings.Contains(sc, "appctl-creds-op: finalize"):
		var out []string
		for _, m := range reChk.FindAllStringSubmatch(sc, -1) {
			out = append(out, shaVerdict(m[1], m[2], h.files[".config/appctl/keys/"+m[1]]))
		}
		if h.env == nil {
			h.env = map[string]bool{}
		}
		for _, m := range reExp.FindAllStringSubmatch(sc, -1) {
			h.env[m[1]] = true
		}
		h.wired = true
		return procResult{Tail: strings.Join(out, "\n") + "\nWIRE_ADDED x"}, nil
	case strings.Contains(sc, "appctl-creds-op: remove"):
		for _, m := range regexp.MustCompile(`rm -f "\$K/([^"]+)"`).FindAllStringSubmatch(sc, -1) {
			delete(h.files, ".config/appctl/keys/"+m[1])
		}
		for _, m := range regexp.MustCompile(`# appctl-creds:(\w+):begin`).FindAllStringSubmatch(sc, -1) {
			_ = m
		}
		h.env, h.wired = nil, false
		return procResult{Tail: "REMOVE_OK"}, nil
	case strings.Contains(sc, "appctl-creds-op: status"):
		var b strings.Builder
		if h.wired {
			b.WriteString("ENVFILE=yes\nWIRED=.zshenv\nWIRED=.profile\nWIRED=.bash_profile\n")
		} else {
			b.WriteString("ENVFILE=no\n")
		}
		for _, n := range []string{"ASC_KEY_FILE", "ASC_ANALYTICS_KEY_FILE", "PLAY_KEY_FILE", "ADMOB_CLIENT_FILE", "ADMOB_TOKEN_FILE"} {
			if strings.HasPrefix(n, "ADMOB") && !strings.Contains(sc, n) {
				continue
			}
			b.WriteString(h.varLine(n, true))
		}
		for _, n := range []string{"ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_ANALYTICS_KEY_ID", "ASC_ANALYTICS_ISSUER_ID"} {
			b.WriteString(h.varLine(n, false))
		}
		b.WriteString(cf.liveTail(h, storesIn(sc)))
		return procResult{Tail: b.String()}, nil
	case strings.Contains(sc, "appctl diagnose"):
		return procResult{Tail: cf.liveTail(h, storesIn(sc))}, nil
	}
	return procResult{}, nil
}

func (h *credHost) varLine(n string, file bool) string {
	k := kvKey(n)
	if !h.env[n] {
		return "VAR_" + k + "=unset\n"
	}
	s := "VAR_" + k + "=set\n"
	if file {
		s += "FILE_" + k + "=yes\nMODE_" + k + "=600\n"
	}
	return s
}

func (cf *credFleet) win(h *credHost, cmd string) (procResult, error) {
	if h.kind != "windows" {
		return procResult{Tail: "not found"}, errors.New("exit status 127")
	}
	switch {
	case cmd == "ver":
		return procResult{Tail: "Microsoft Windows [Version 10.0.1]"}, nil
	case cmd == "echo %PROCESSOR_ARCHITECTURE%":
		return procResult{Tail: "AMD64"}, nil
	case strings.HasPrefix(cmd, "del "):
		return procResult{}, nil
	case strings.HasPrefix(cmd, "appctl-creds-"):
		body := h.scripts[cmd]
		switch {
		case strings.Contains(body, "icacls") && !strings.Contains(body, "reg query"):
			return procResult{Tail: "STEP=acl RC=0"}, nil
		case strings.Contains(body, "certutil"):
			var out []string
			names, wants := reWinH.FindAllStringSubmatch(body, -1), reWinWant.FindAllStringSubmatch(body, -1)
			for i, m := range names {
				out = append(out, shaVerdict(m[1], wants[i][1], h.files[".config/appctl/keys/"+m[1]]))
			}
			if h.env == nil {
				h.env = map[string]bool{}
			}
			for _, m := range reSetx.FindAllStringSubmatch(body, -1) {
				h.env[m[1]] = true
			}
			return procResult{Tail: strings.Join(out, "\n") + "\nSTEP=env-written"}, nil
		case strings.Contains(body, "REMOVE_OK"):
			for k := range h.files {
				delete(h.files, k)
			}
			h.env = nil
			return procResult{Tail: "REMOVE_OK"}, nil
		case strings.Contains(body, "reg query"):
			var b strings.Builder
			b.WriteString("ENVFILE=yes\nKEYSDIR_MODE=restricted\n")
			for _, n := range []string{"ASC_KEY_FILE", "ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_ANALYTICS_KEY_FILE", "ASC_ANALYTICS_KEY_ID", "ASC_ANALYTICS_ISSUER_ID", "PLAY_KEY_FILE", "ADMOB_CLIENT_FILE", "ADMOB_TOKEN_FILE"} {
				if strings.HasPrefix(n, "ADMOB") && !strings.Contains(body, n) {
					continue
				}
				if h.env[n] {
					b.WriteString("VAR_" + kvKey(n) + "=set\n")
					if strings.HasSuffix(n, "_FILE") {
						b.WriteString("FILE_" + kvKey(n) + "=yes\n")
					}
				} else {
					b.WriteString("VAR_" + kvKey(n) + "=unset\n")
				}
			}
			b.WriteString(cf.liveTail(h, winStores(body)))
			return procResult{Tail: b.String()}, nil
		default: // live check
			return procResult{Tail: cf.liveTail(h, winStores(body))}, nil
		}
	}
	return procResult{Tail: "'" + cmd + "' is not recognized"}, errors.New("exit status 1")
}

func winStores(body string) []string {
	out := []string{"apple", "google"}
	if strings.Contains(body, "STORE=admob") {
		out = []string{"admob"}
	}
	return out
}

func allText(v any) string { return mustJSON(v) }

func assertNoSecrets(t *testing.T, label, text string) {
	t.Helper()
	for _, s := range []string{secretKeyText, secretKeyID, secretIssuer, "PLAY" + "SECRET", "AN" + "KEY" + "01"} {
		if strings.Contains(text, s) {
			t.Fatalf("%s leaks a credential value (%d chars)", label, len(s))
		}
	}
}

func TestSelfCredsPushRemove(t *testing.T) {
	newFixture(t)
	useCredsSource(t)
	cf := useCredFleet(t, map[string]*credHost{
		"lin": {kind: "linux"}, "win": {kind: "windows"}, "dead": {kind: "dead"},
		"bad": {kind: "linux", tamper: true}, "failauth": {kind: "linux", liveFail: "google"}, "noapp": {kind: "linux", noAppctl: true},
	})
	// the plan changes nothing, lists the exact files and never touches a key
	env, code := runJSON(t, "self", "creds", "push", "--hosts", "lin,win")
	hs := credHostsByAlias(resultOf(t, env))
	if code != 0 || hs["lin"]["status"] != "planned" || hs["win"]["status"] != "planned" || env["mode"] != "dry-run" {
		t.Fatalf("plan: %d %v", code, mustJSON(hs))
	}
	if !strings.Contains(mustJSON(hs["lin"]["files"]), ".config/appctl/keys/asc-key.p8") || !strings.Contains(mustJSON(hs["win"]["files"]), `.config\\appctl\\keys\\play-service-account.json`) || !strings.Contains(mustJSON(hs["win"]["files"]), "HKCU") {
		t.Fatalf("files must be auditable: %v %v", hs["lin"]["files"], hs["win"]["files"])
	}
	for _, c := range cf.log {
		if strings.HasPrefix(c, "scp") || strings.Contains(c, "bash -s") && !strings.Contains(c, "uname") {
			// detection calls are fine; copies and scripts are not
			if strings.HasPrefix(c, "scp") {
				t.Fatalf("the plan copied a file: %s", c)
			}
		}
	}
	for _, h := range cf.hosts {
		if len(h.files) != 0 || len(h.scripts) != 0 {
			t.Fatal("the plan changed a host")
		}
	}
	assertNoSecrets(t, "plan", mustJSON(env))

	// refuse unreachable hosts before anything else
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "dead", "--yes")
	if code == 0 || hostsOf(t, env)["dead"]["status"] != "refused" {
		t.Fatalf("unreachable must be refused: %d %v", code, mustJSON(env["result"]))
	}

	// push to a POSIX and a Windows host
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "lin,win", "--yes")
	hs = credHostsByAlias(resultOf(t, env))
	if code != 0 || hs["lin"]["status"] != "pushed" || hs["win"]["status"] != "pushed" {
		t.Fatalf("push: %d %v %v", code, mustJSON(hs), env["error"])
	}
	assertNoSecrets(t, "push envelope", mustJSON(env))
	lin := cf.hosts["lin"]
	if lin.files[".config/appctl/keys/asc-key.p8"] != secretKeyText || lin.files[".config/appctl/keys/play-service-account.json"] != secretPlay || !lin.wired {
		t.Fatalf("linux copy: %v", lin.files)
	}
	// ids appear only inside the script that is shipped on stdin, never in an argv
	for _, c := range cf.log {
		if strings.HasPrefix(c, "ssh") || strings.HasPrefix(c, "scp") {
			assertNoSecrets(t, "argv", c)
		}
	}
	winH := cf.hosts["win"]
	fin := winH.scripts["appctl-creds-finalize.cmd"]
	prep := winH.scripts["appctl-creds-prep.cmd"]
	if !strings.Contains(prep, "icacls") || !strings.Contains(prep, `/inheritance:r`) || !strings.Contains(fin, "setx ASC_KEY_FILE") || !strings.Contains(fin, "setx PLAY_KEY_FILE") {
		t.Fatalf("windows scripts: %s / %s", prep, fin)
	}
	for _, n := range reSetx.FindAllStringSubmatch(fin, -1) {
		if !strings.HasPrefix(n[1], "ASC_") && n[1] != "PLAY_KEY_FILE" {
			t.Fatalf("setx limited to the credential names, got %s", n[1])
		}
	}
	if strings.Contains(fin, secretKeyText) || strings.Contains(fin, "PLAY"+"SECRET") {
		t.Fatal("key text must never be inside a script")
	}
	// the journal names hosts only
	jb, _ := os.ReadFile(filepath.Join(os.Getenv("APPCTL_HOME"), "journal.jsonl"))
	assertNoSecrets(t, "journal", string(jb))
	if !strings.Contains(string(jb), "self creds push") || !strings.Contains(string(jb), "host lin") {
		t.Fatalf("push must be journaled with host names: %s", jb)
	}

	// a corrupted copy is detected by sha256 and removed
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "bad", "--yes")
	if code == 0 || !strings.Contains(mustJSON(env), "sha256") || errCode(env) != "CREDS_PUSH_FAILED" {
		t.Fatalf("tamper: %d %v", code, env["error"])
	}
	if len(cf.hosts["bad"].files) != 0 {
		t.Fatalf("the corrupted copy must be removed: %v", cf.hosts["bad"].files)
	}
	// live check failing is a failure with the undo command; no appctl is a warning-level issue
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "failauth", "--yes")
	if code == 0 || !strings.Contains(mustJSON(env), "creds remove") {
		t.Fatalf("live failure: %d %v", code, env["error"])
	}
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "noapp", "--yes")
	h := credHostsByAlias(resultOf(t, env))["noapp"]
	if code != 0 || h["status"] != "pushed" || !strings.Contains(mustJSON(h["issues"]), "not installed") {
		t.Fatalf("no appctl on host: %d %v", code, mustJSON(h))
	}

	// --only limits the items; an unknown value lists the accepted ones
	cf2 := useCredFleet(t, map[string]*credHost{"lin": {kind: "linux"}})
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "lin", "--only", "android", "--yes")
	if code != 0 || len(cf2.hosts["lin"].files) != 1 || cf2.hosts["lin"].files[".config/appctl/keys/play-service-account.json"] == "" {
		t.Fatalf("--only android: %d %v", code, cf2.hosts["lin"].files)
	}
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "lin", "--only", "windows", "--yes")
	if code != 2 || !strings.Contains(mustJSON(env["error"]), "accepted values") {
		t.Fatalf("bad --only: %d %v", code, env["error"])
	}

	// remove
	cf3 := useCredFleet(t, map[string]*credHost{"lin": {kind: "linux", files: map[string]string{".config/appctl/keys/asc-key.p8": "x"}, wired: true}, "win": {kind: "windows", files: map[string]string{"k": "x"}}})
	env, code = runJSON(t, "self", "creds", "remove", "--hosts", "lin,win")
	if code != 0 || len(cf3.hosts["lin"].files) != 1 {
		t.Fatalf("remove plan must not delete: %d", code)
	}
	env, code = runJSON(t, "self", "creds", "remove", "--hosts", "lin,win", "--yes")
	if code != 0 || len(cf3.hosts["lin"].files) != 0 || cf3.hosts["lin"].wired || len(cf3.hosts["win"].files) != 0 {
		t.Fatalf("remove: %d %v", code, env["error"])
	}
	if !strings.Contains(cf3.hosts["lin"].calls[len(cf3.hosts["lin"].calls)-1], "UNWIRED") {
		t.Fatal("remove must unwire the startup files")
	}
}

func TestSelfCredsStatus(t *testing.T) {
	newFixture(t)
	useCredsSource(t)
	cf := useCredFleet(t, map[string]*credHost{
		"lin":  {kind: "linux", files: map[string]string{}, env: map[string]bool{"ASC_KEY_FILE": true, "ASC_KEY_ID": true, "ASC_ISSUER_ID": true, "PLAY_KEY_FILE": true, "ASC_ANALYTICS_KEY_FILE": true, "ASC_ANALYTICS_KEY_ID": true, "ASC_ANALYTICS_ISSUER_ID": true}, wired: true},
		"none": {kind: "linux"}, "dead": {kind: "dead"}, "half": {kind: "linux", env: map[string]bool{"ASC_KEY_FILE": true}, wired: true},
		"win":  {kind: "windows", env: map[string]bool{"ASC_KEY_FILE": true, "ASC_KEY_ID": true, "ASC_ISSUER_ID": true, "PLAY_KEY_FILE": true, "ASC_ANALYTICS_KEY_FILE": true, "ASC_ANALYTICS_KEY_ID": true, "ASC_ANALYTICS_ISSUER_ID": true}},
		"auth": {kind: "linux", liveFail: "apple", env: map[string]bool{"ASC_KEY_FILE": true, "ASC_KEY_ID": true, "ASC_ISSUER_ID": true, "PLAY_KEY_FILE": true, "ASC_ANALYTICS_KEY_FILE": true, "ASC_ANALYTICS_KEY_ID": true, "ASC_ANALYTICS_ISSUER_ID": true}, wired: true},
	})
	env, code := runJSON(t, "self", "creds", "status", "--hosts", "lin,none,dead,half,win,auth")
	hs := credHostsByAlias(resultOf(t, env))
	want := map[string]string{"lin": "ok", "none": "missing", "dead": "unreachable", "half": "partial", "win": "ok", "auth": "partial"}
	for h, s := range want {
		if hs[h]["status"] != s {
			t.Errorf("%s: %v want %s (%v)", h, hs[h]["status"], s, hs[h]["issues"])
		}
	}
	if code != 0 || env["mode"] != "read" {
		t.Fatalf("status is read-only and exits 0: %d %v", code, env["mode"])
	}
	if !strings.Contains(mustJSON(hs["auth"]["issues"]), "failed on this host") {
		t.Fatalf("live failure must show: %v", hs["auth"]["issues"])
	}
	if !strings.Contains(mustJSON(hs["lin"]["wired"]), ".bash_profile") {
		t.Fatalf("wired: %v", hs["lin"]["wired"])
	}
	assertNoSecrets(t, "status", mustJSON(env))
	for _, c := range cf.log {
		if strings.HasPrefix(c, "scp") && !strings.HasSuffix(c, ".cmd") && !strings.Contains(c, ".cmd") {
			t.Fatal("status copied a key file")
		}
	}
	// the source side lists names and booleans for this host
	src := mustJSON(resultOf(t, env)["source"])
	if !strings.Contains(src, "ASC_KEY_FILE") || !strings.Contains(src, "play_key_file") && !strings.Contains(src, "PLAY_KEY_FILE") {
		t.Fatalf("source: %s", src)
	}
}

func credHostsByAlias(r map[string]any) map[string]map[string]any { return hostByAlias(r) }

func hostsOf(t *testing.T, env map[string]any) map[string]map[string]any {
	return credHostsByAlias(resultOf(t, env))
}

// TestCredsScriptsOnRealShell runs the POSIX scripts with real bash/awk against a temp HOME: modes, sections,
// idempotent wiring with backups, --only semantics, and a clean remove.
func TestCredsScriptsOnRealShell(t *testing.T) {
	home := t.TempDir()
	_ = os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("export A=1"), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".profile"), []byte("# p\n"), 0o644)
	run := func(script string) string {
		c := exec.Command("bash", "-s")
		c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		c.Stdin = strings.NewReader(script)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("script failed: %v\n%s\n%s", err, out, script)
		}
		return string(out)
	}
	src := t.TempDir()
	mk := func(name, body string) string {
		p := filepath.Join(src, name)
		_ = os.WriteFile(p, []byte(body), 0o644)
		return p
	}
	apple := []credItem{
		{Name: "ASC_KEY_FILE", Store: "apple", File: true, Remote: "asc-key.p8", Local: mk("a.p8", secretKeyText)},
		{Name: "ASC_KEY_ID", Store: "apple", Value: "KEY1"}, {Name: "ASC_ISSUER_ID", Store: "apple", Value: "iss-1"},
	}
	google := []credItem{{Name: "PLAY_KEY_FILE", Store: "google", File: true, Remote: "play-service-account.json", Local: mk("p.json", secretPlay)}}
	wantOf := func(items []credItem) map[string]string {
		m := map[string]string{}
		for _, it := range items {
			if it.File {
				m[it.Remote], _ = sha256File(it.Local)
			}
		}
		return m
	}
	push := func(items []credItem) string {
		run(posixPrepScript())
		for _, it := range items {
			if it.File {
				b, _ := os.ReadFile(it.Local)
				_ = os.WriteFile(filepath.Join(home, ".config/appctl/keys", it.Remote), b, 0o644) // scp would use the umask
			}
		}
		return run(posixFinalizeScript(items, wantOf(items)))
	}
	out := push(apple)
	sum, _ := sha256File(apple[0].Local)
	if strings.Contains(out, sum) || redact.Text(out) != out || !strings.Contains(out, "SHA_OK asc-key.p8") || strings.Count(out, "WIRE_ADDED") != 3 {
		t.Fatalf("finalize output: %s", out)
	}
	mode := func(rel string) os.FileMode {
		st, err := os.Stat(filepath.Join(home, rel))
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode().Perm()
	}
	if mode(".config/appctl") != 0o700 || mode(".config/appctl/keys") != 0o700 || mode(".config/appctl/keys/asc-key.p8") != 0o600 || mode(".config/appctl/env") != 0o600 {
		t.Fatalf("modes: %v %v %v %v", mode(".config/appctl"), mode(".config/appctl/keys"), mode(".config/appctl/keys/asc-key.p8"), mode(".config/appctl/env"))
	}
	envb, _ := os.ReadFile(filepath.Join(home, ".config/appctl/env"))
	if !strings.Contains(string(envb), `export ASC_KEY_FILE="$HOME/.config/appctl/keys/asc-key.p8"`) || !strings.Contains(string(envb), "export ASC_KEY_ID='KEY1'") || strings.Contains(string(envb), secretKeyText) {
		t.Fatalf("env file: %s", envb)
	}
	// google push keeps the apple section; wiring is not duplicated
	out = push(google)
	if strings.Count(out, "WIRE_OK") != 3 || strings.Contains(out, "WIRE_ADDED") {
		t.Fatalf("second push must not rewire: %s", out)
	}
	envb, _ = os.ReadFile(filepath.Join(home, ".config/appctl/env"))
	if !strings.Contains(string(envb), "ASC_KEY_ID") || !strings.Contains(string(envb), "PLAY_KEY_FILE") {
		t.Fatalf("sections lost: %s", envb)
	}
	// re-push of apple replaces its section instead of duplicating it
	push(apple)
	envb, _ = os.ReadFile(filepath.Join(home, ".config/appctl/env"))
	if strings.Count(string(envb), "export ASC_KEY_ID") != 1 {
		t.Fatalf("duplicated section: %s", envb)
	}
	for _, f := range []string{".zshenv", ".profile", ".bash_profile"} {
		b, _ := os.ReadFile(filepath.Join(home, f))
		if strings.Count(string(b), credMarker) != 1 {
			t.Fatalf("%s: %q", f, b)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".bash_profile.bak-pre-appctl-creds")); string(b) != "export A=1" {
		t.Fatalf("backup: %q", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".zshenv.bak-pre-appctl-creds")); err == nil {
		t.Fatal("no backup for a file that did not exist")
	}
	// status script: names and booleans only, from a login shell that sources the wiring
	st := run(posixStatusScript(append(append([]credItem{}, apple...), google...), nil))
	kv := parseKV(st)
	if kv["VAR_ASC_KEY_FILE"] != "set" || kv["FILE_ASC_KEY_FILE"] != "yes" || kv["MODE_ASC_KEY_FILE"] != "600" || kv["VAR_PLAY_KEY_FILE"] != "set" || kv["ENVFILE"] != "yes" {
		t.Fatalf("status: %v", kv)
	}
	assertNoSecrets(t, "status script output", st)
	// remove only apple: google stays wired
	run(posixRemoveScript(apple, []string{"apple"}))
	envb, _ = os.ReadFile(filepath.Join(home, ".config/appctl/env"))
	if strings.Contains(string(envb), "ASC_KEY_ID") || !strings.Contains(string(envb), "PLAY_KEY_FILE") {
		t.Fatalf("remove --only apple: %s", envb)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/appctl/keys/asc-key.p8")); err == nil {
		t.Fatal("the apple key must be gone")
	}
	// remove the rest: env, keys, wiring and directories go; backups stay
	out = run(posixRemoveScript(google, []string{"google"}))
	if !strings.Contains(out, "REMOVE_OK") || strings.Count(out, "UNWIRED") != 3 {
		t.Fatalf("remove: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/appctl")); err == nil {
		t.Fatal("the appctl directory must be gone when empty")
	}
	b, _ := os.ReadFile(filepath.Join(home, ".bash_profile"))
	if strings.Contains(string(b), credMarker) || !strings.Contains(string(b), "export A=1") {
		t.Fatalf("unwired bash_profile: %q", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".bash_profile.bak-pre-appctl-creds")); err != nil {
		t.Fatal("backups are kept")
	}
}

func TestCredSourceValidation(t *testing.T) {
	t.Setenv("ASC_KEY_FILE", "/nonexistent/key.p8")
	t.Setenv("ASC_KEY_ID", "bad value; rm -rf")
	t.Setenv("PLAY_KEY_FILE", "/nonexistent/play.json")
	_, problems := credSources("")
	joined := strings.Join(problems, "|")
	for _, want := range []string{"ASC_KEY_FILE: the key file does not exist", "ASC_KEY_ID: the value has characters", "PLAY_KEY_FILE: the key file does not exist"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing problem %q in %s", want, joined)
		}
	}
	items, _ := credSources("google")
	names := itemNames(items)
	sort.Strings(names)
	if strings.Join(names, ",") != "PLAY_KEY_FILE" {
		t.Fatalf("--only google: %v", names)
	}
	// the push refuses a broken source before touching any host
	newFixture(t)
	useCredFleet(t, map[string]*credHost{"lin": {kind: "linux"}})
	env, code := runJSON(t, "self", "creds", "push", "--hosts", "lin", "--yes")
	if code == 0 || errCode(env) != "CREDS_PUSH_FAILED" {
		t.Fatalf("broken source: %d %v", code, env["error"])
	}
}

// TestCredsHashToolFormats puts fake hash tools first on PATH: a BSD-style sha256sum must be parsed, an unusable
// tool skipped, and "no tool works" must be reported instead of compared.
func TestCredsHashToolFormats(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "k.p8")
	_ = os.WriteFile(file, []byte(secretKeyText), 0o600)
	want, _ := sha256File(file)
	fake := t.TempDir()
	put := func(name, body string) {
		_ = os.WriteFile(filepath.Join(fake, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	}
	run := func() string {
		c := exec.Command("bash", "-s")
		c.Env = []string{"PATH=" + fake + ":/usr/bin:/bin", "HOME=" + dir}
		c.Stdin = strings.NewReader(posixHashFunc + "hashf " + file + "\n")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// shasum broken, sha256sum prints the BSD format "SHA256 (file) = <digest>" in upper case
	put("shasum", "echo 'usage: shasum [OPTION]'; exit 1")
	put("sha256sum", "echo \"SHA256 ($1) = $(echo "+strings.ToUpper(want)+")\"")
	if got := run(); got != want {
		t.Fatalf("BSD-style sha256sum: got %q want %q", got, want)
	}
	// sha256sum printing garbage is skipped in favor of the next tool (openssl is real on this host)
	put("sha256sum", "echo not-a-digest")
	if _, err := exec.LookPath("openssl"); err == nil {
		if got := run(); got != want {
			t.Fatalf("garbage sha256sum must be skipped: got %q", got)
		}
	}
	// nothing usable: a clear message, never a bogus digest
	put("openssl", "echo broken")
	put("sha256", "echo broken")
	if got := run(); !strings.HasPrefix(got, "NOHASH(tried: shasum, sha256sum, openssl, sha256)") {
		t.Fatalf("no tool: %q", got)
	}
	// the Go side never accepts a malformed value as a digest
	if digestOf("SHA256 (x) = nothex") != "" || digestOf("ab cd") != "" {
		t.Fatal("malformed output must not parse as a digest")
	}
	spaced := strings.Join(regexp.MustCompile("..").FindAllString(want, -1), " ")
	if digestOf(spaced) != want || parseSHAResults("SHA_OK k.p8\nSHA_BAD z\nNOHASH y")["k.p8"] != "ok" {
		t.Fatal("spaced (old certutil) and upper-case digests must normalize")
	}
}

// Friction 21: captured output goes through redact.Text, which blanks any 40+ character token. Everything the
// code parses from a host must therefore be short, and digests must be compared on the host.
func TestCapturedOutputTokensSurviveRedaction(t *testing.T) {
	digest := sumOf("x")
	if redact.Text("SHA k="+digest) == "SHA k="+digest {
		t.Fatal("premise: a 64-hex digest is redacted in captured output")
	}
	for _, line := range []string{"SHA_OK asc-key.p8", "SHA_BAD asc-key.p8", "NOHASH play-service-account.json", "STEP=acl RC=0", "WIRE_ADDED /home/u/.zshenv", "VERSION=1.4.0 (abc123def456)", "abc123def456"} {
		if redact.Text(line) != line {
			t.Errorf("a token the code parses is mangled by redaction: %q -> %q", line, redact.Text(line))
		}
	}
	if !gitSHA.MatchString("abc123def456") || len("abc123def456") >= 40 {
		t.Fatal("commit ids must stay under 40 characters")
	}
	// a wrong expectation is reported by the host as SHA_BAD, never echoed
	dir := t.TempDir()
	p := filepath.Join(dir, "k")
	_ = os.WriteFile(p, []byte(secretKeyText), 0o600)
	home := t.TempDir()
	c := exec.Command("bash", "-s")
	c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	items := []credItem{{Name: "PLAY_KEY_FILE", Store: "google", File: true, Remote: "play-service-account.json", Local: p}}
	script := posixPrepScript() + "cp " + p + " \"$HOME/.config/appctl/keys/play-service-account.json\"\n" + posixFinalizeScript(items, map[string]string{"play-service-account.json": sumOf("other")})
	c.Stdin = strings.NewReader(script)
	out, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "SHA_BAD play-service-account.json") || strings.Contains(string(out), sumOf(secretKeyText)) {
		t.Fatalf("%v %s", err, out)
	}
}

const (
	admobClientBody = "{\"installed\":{\"client_id\":\"ADMOB" + "CLIENT\"}}"
	admobTokenBody  = "{\"refresh_token\":\"ADMOB" + "REFRESH\"}"
)

func useAdMobSource(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	cl, tk := filepath.Join(dir, "admob-client.json"), filepath.Join(dir, "tok.json")
	_ = os.WriteFile(cl, []byte(admobClientBody), 0o600)
	_ = os.WriteFile(tk, []byte(admobTokenBody), 0o600)
	t.Setenv("ADMOB_CLIENT_FILE", cl)
	t.Setenv("ADMOB_TOKEN_FILE", tk)
}

// AdMob client file and refresh token travel like the other keys: sha256 verified, mode 600 / user ACL, env set, never
// printed, and the live check is a real appctl admob call.
func TestSelfCredsAdMob(t *testing.T) {
	newFixture(t)
	useCredsSource(t)
	useAdMobSource(t)
	cf := useCredFleet(t, map[string]*credHost{"lin": {kind: "linux"}, "win": {kind: "windows"}, "badlive": {kind: "linux", liveFail: "admob"}})
	env, code := runJSON(t, "self", "creds", "push", "--hosts", "lin,win", "--yes")
	if code != 0 {
		t.Fatalf("push: %d %v %v", code, mustJSON(env["result"]), env["error"])
	}
	lin := cf.hosts["lin"]
	if lin.files[".config/appctl/keys/admob-client.json"] != admobClientBody || lin.files[".config/appctl/keys/admob-token.json"] != admobTokenBody {
		t.Fatalf("linux copy: %v", lin.files)
	}
	if !lin.env["ADMOB_CLIENT_FILE"] || !lin.env["ADMOB_TOKEN_FILE"] {
		t.Fatalf("ADMOB_* must be exported on the host: %v", lin.env)
	}
	fin := cf.hosts["win"].scripts["appctl-creds-finalize.cmd"]
	for _, want := range []string{"setx ADMOB_CLIENT_FILE", "setx ADMOB_TOKEN_FILE", `keys\admob-token.json`, "env-admob.cmd"} {
		if !strings.Contains(fin, want) {
			t.Fatalf("windows finalize lacks %q: %s", want, fin)
		}
	}
	// neither the client nor the token text appears anywhere in output, scripts or argv
	for _, s := range []string{"ADMOB" + "CLIENT", "ADMOB" + "REFRESH"} {
		if strings.Contains(mustJSON(env), s) || strings.Contains(fin, s) {
			t.Fatalf("AdMob value leaked: %s", s)
		}
		for _, c := range cf.log {
			if strings.HasPrefix(c, "ssh") || strings.HasPrefix(c, "scp") {
				if strings.Contains(c, s) {
					t.Fatalf("argv leaked: %s", c)
				}
			}
		}
	}
	// status carries AdMob: the variables and a live check
	env, code = runJSON(t, "self", "creds", "status", "--hosts", "lin,win")
	hs := credHostsByAlias(resultOf(t, env))
	for _, h := range []string{"lin", "win"} {
		m := mustJSON(hs[h]["vars"])
		if code != 0 || hs[h]["status"] != "ok" || !strings.Contains(m, "ADMOB_CLIENT_FILE") || !strings.Contains(m, "ADMOB_TOKEN_FILE") {
			t.Fatalf("%s status: %d %v", h, code, mustJSON(hs[h]))
		}
	}
	// a failing AdMob live check is reported as a failure of that store
	env, code = runJSON(t, "self", "creds", "push", "--hosts", "badlive", "--yes")
	if code == 0 || !strings.Contains(mustJSON(env), "admob") {
		t.Fatalf("admob live failure: %d %v", code, env["error"])
	}
	// --only admob distributes just those two files
	cf2 := useCredFleet(t, map[string]*credHost{"lin": {kind: "linux"}})
	_, code = runJSON(t, "self", "creds", "push", "--hosts", "lin", "--only", "admob", "--yes")
	if code != 0 || len(cf2.hosts["lin"].files) != 2 {
		t.Fatalf("--only admob: %d %v", code, cf2.hosts["lin"].files)
	}
	// the live-check scripts call a real read-only command
	if !strings.Contains(posixLiveBlock([]string{"admob"}), "appctl admob apps") || !strings.Contains(winLiveBlock([]string{"admob"}), "appctl admob apps") {
		t.Fatal("the AdMob live check must run appctl admob apps")
	}
}
