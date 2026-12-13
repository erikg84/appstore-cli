package altool

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const newHelp = `--api-key <string>   API Key
--api-issuer <id>    Issuer
--p8-file-path <filepath>  Direct path
--api-key-subject <string>`

const oldHelp = `--apiKey <api_key>
--apiIssuer <issuer_id>`

func writeIPA(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "App.ipa")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("Payload/App.app/Info.plist")
	w.Write([]byte("plist"))
	zw.Close()
	f.Close()
	return path
}

type fakeRunner struct {
	help   string
	calls  [][]string
	stdout string
	err    error
}

func (f *fakeRunner) run(ctx context.Context, name string, args ...string) (string, string, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if len(args) >= 2 && args[1] == "--help" {
		return f.help, "", nil
	}
	return f.stdout, "", f.err
}

func baseOpts(t *testing.T, r *fakeRunner) Options {
	key := filepath.Join(t.TempDir(), "AuthKey_KID123.p8")
	os.WriteFile(key, []byte("SECRET-KEY-CONTENT"), 0o600)
	return Options{File: writeIPA(t), KeyID: "KID123", IssuerID: "issuer-uuid", KeyFile: key,
		Runner: r.run, GOOS: "darwin", Home: t.TempDir(), Env: func(string) string { return "" }}
}

func TestRunUsesP8PathFlagAndRedactsPlan(t *testing.T) {
	r := &fakeRunner{help: newHelp, stdout: "No errors uploading."}
	o := baseOpts(t, r)
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	last := r.calls[len(r.calls)-1]
	joined := strings.Join(last, " ")
	for _, want := range []string{"xcrun altool --upload-app -f " + o.File, "-t ios", "--api-key KID123", "--api-issuer issuer-uuid", "--p8-file-path " + o.KeyFile} {
		if !strings.Contains(joined, want) {
			t.Errorf("command %q missing %q", joined, want)
		}
	}
	plan := strings.Join(res.Command, " ")
	if strings.Contains(plan, "KID123") || strings.Contains(plan, "issuer-uuid") || strings.Contains(plan, o.KeyFile) {
		t.Fatalf("plan leaks credentials: %s", plan)
	}
	if res.Action != "upload" {
		t.Fatalf("action %q", res.Action)
	}
}

func TestRunValidateUsesValidateVerbAndLegacyFlags(t *testing.T) {
	r := &fakeRunner{help: oldHelp}
	o := baseOpts(t, r)
	o.Validate = true
	// legacy altool: key must be in a search dir
	if err := os.MkdirAll(filepath.Join(o.Home, ".appstoreconnect", "private_keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(o.Home, ".appstoreconnect", "private_keys", "AuthKey_KID123.p8"), []byte("k"), 0o600)
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(r.calls[len(r.calls)-1], " ")
	if !strings.Contains(joined, "--validate-app") || !strings.Contains(joined, "--apiKey KID123") || strings.Contains(joined, "--p8-file-path") {
		t.Fatalf("unexpected legacy command %q", joined)
	}
}

func TestLegacyAltoolWithoutKeyInSearchDirFails(t *testing.T) {
	r := &fakeRunner{help: oldHelp}
	if _, err := Run(context.Background(), baseOpts(t, r)); err == nil || !strings.Contains(err.Error(), "AuthKey_KID123.p8") {
		t.Fatalf("expected key location error, got %v", err)
	}
	for _, c := range r.calls {
		if len(c) > 2 && c[2] == "--upload-app" {
			t.Fatal("must not call upload when the key cannot be found")
		}
	}
}

func TestPlanNeverUploads(t *testing.T) {
	r := &fakeRunner{help: newHelp}
	res, err := Plan(context.Background(), baseOpts(t, r))
	if err != nil || res.Action != "upload" {
		t.Fatalf("res=%v err=%v", res, err)
	}
	for _, c := range r.calls {
		if strings.Contains(strings.Join(c, " "), "--upload-app") {
			t.Fatalf("Plan ran an upload: %v", c)
		}
	}
}

func TestRunReportsFailureWithoutLeakingKey(t *testing.T) {
	r := &fakeRunner{help: newHelp, stdout: "ERROR: Unable to authenticate", err: errors.New("exit status 1")}
	o := baseOpts(t, r)
	_, err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "Unable to authenticate") {
		t.Fatalf("expected altool failure, got %v", err)
	}
	if strings.Contains(err.Error(), "SECRET-KEY-CONTENT") {
		t.Fatal("error leaks key content")
	}
}

func TestRunTreatsErrorOutputAsFailureEvenOnExitZero(t *testing.T) {
	r := &fakeRunner{help: newHelp, stdout: "ERROR: 90186 Invalid Pre-Release Train"}
	if _, err := Run(context.Background(), baseOpts(t, r)); err == nil {
		t.Fatal("ERROR: output must fail")
	}
}

func TestPrerequisiteFailures(t *testing.T) {
	r := &fakeRunner{help: newHelp}
	o := baseOpts(t, r)
	o.GOOS = "linux"
	if _, err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "macOS") {
		t.Errorf("linux: %v", err)
	}
	o = baseOpts(t, r)
	o.File = filepath.Join(t.TempDir(), "x.ipa")
	os.WriteFile(o.File, []byte("not a zip"), 0o600)
	if _, err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "not a valid .ipa") {
		t.Errorf("bad ipa: %v", err)
	}
	o = baseOpts(t, r)
	o.KeyFile = "/nonexistent/key.p8"
	_, err := Run(context.Background(), o)
	if err == nil || strings.Contains(err.Error(), "/nonexistent") {
		t.Errorf("missing key must be reported without the path: %v", err)
	}
	o = baseOpts(t, r)
	o.File = "/tmp/app.aab"
	if _, err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), ".ipa") {
		t.Errorf("non-ipa: %v", err)
	}
}
