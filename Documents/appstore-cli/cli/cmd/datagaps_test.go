package cmd

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"

	"github.com/dallaslabs/appctl/core/apperr"
)

// G1: a GCS 403 on the Play bulk-reports bucket is a human step, not UPSTREAM_REJECTED.
func TestPlayReportsForbiddenIsHumanAction(t *testing.T) {
	gcs403 := &googleapi.Error{Code: 403, Message: "sa@x.iam.gserviceaccount.com does not have storage.objects.list access to the Google Cloud Storage bucket."}
	err := playReportsErr(gcs403)
	var e *apperr.Error
	if !errors.As(err, &e) || e.Code != apperr.CodeHumanActionRequired {
		t.Fatalf("want HUMAN_ACTION_REQUIRED, got %v", err)
	}
	if !strings.Contains(e.Message, "View app information and download bulk reports") || len(e.NextActions) == 0 || e.NextActions[0].Command != "appctl diagnose --store google" {
		t.Fatalf("the exact console step: %+v", e)
	}
	if got := apperr.Classify(err, "google", nil); got.Code != apperr.CodeHumanActionRequired || got.ExitCode != apperr.ExitPrecondition {
		t.Fatalf("classify: %s exit %d", got.Code, got.ExitCode)
	}
	other := errors.New("dial tcp: i/o timeout")
	if playReportsErr(other) != other || playReportsErr(nil) != nil {
		t.Fatal("other errors pass through")
	}

	old := diagPlayReports
	t.Cleanup(func() { diagPlayReports = old })
	diagPlayReports = func(ctx context.Context) error { return gcs403 }
	d := &diagnoser{ctx: context.Background(), byName: map[string]diagnoseCheck{}}
	c := d.checkPlayReportsBucket()
	if c.Verdict != "fail" || c.ErrorCode != apperr.CodeHumanActionRequired || !strings.Contains(c.Fix, "View app information and download bulk reports") || c.Evidence["gcs_permission"] != "storage.objects.list" {
		t.Fatalf("diagnose must name the missing grant: %+v", c)
	}
	diagPlayReports = func(ctx context.Context) error { return nil }
	if c := d.checkPlayReportsBucket(); c.Verdict != "pass" {
		t.Fatalf("pass: %+v", c)
	}
}

// G1 follow-up: the 403 names both causes (grant not propagated, wrong bucket id), never guesses a bucket,
// and the financial reports name their own permission.
func TestPlayReportsBucketCausesAndFinancialPermission(t *testing.T) {
	gcs403 := &googleapi.Error{Code: 403, Message: "does not have storage.objects.list access to the Google Cloud Storage bucket. Permission may be denied, or it may not exist"}
	t.Setenv("PLAY_REPORTS_BUCKET", "")
	var e *apperr.Error
	if !errors.As(playReportsErr(gcs403), &e) || !strings.Contains(e.Message, "24 hours") || !strings.Contains(e.Message, "Copy Cloud Storage URI") || !strings.Contains(e.Message, "built-in default") {
		t.Fatalf("both causes: %+v", e)
	}
	t.Setenv("PLAY_REPORTS_BUCKET", "gs://pubsite_prod_123/stats")
	if !errors.As(playReportsErr(gcs403), &e) || !strings.Contains(e.Message, "pubsite_prod_123 (from env PLAY_REPORTS_BUCKET)") {
		t.Fatalf("configured bucket is shown: %+v", e)
	}
	if !errors.As(playFinancialErr(gcs403), &e) || !strings.Contains(e.Message, "View financial data, orders, and cancellation survey responses") || e.Code != apperr.CodeHumanActionRequired {
		t.Fatalf("financial permission: %+v", e)
	}
	d := &diagnoser{ctx: context.Background(), byName: map[string]diagnoseCheck{}}
	old := diagPlayReports
	t.Cleanup(func() { diagPlayReports = old })
	diagPlayReports = func(ctx context.Context) error { return gcs403 }
	c := d.checkPlayReportsBucket()
	if c.Evidence["bucket"] != "pubsite_prod_123" || c.Evidence["bucket_source"] != "env PLAY_REPORTS_BUCKET" || c.Evidence["possible_causes"] == nil {
		t.Fatalf("diagnose evidence: %+v", c.Evidence)
	}
}

// G9: bundletool is reported, not required.
func TestBundletoolIsReported(t *testing.T) {
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	d := &diagnoser{ctx: context.Background()}
	if c := d.checkBundletool(); c.Verdict != "warn" || !strings.Contains(c.Fix, "brew install bundletool") || c.Evidence["bundletool"] != false {
		t.Fatalf("missing: %+v", c)
	}
	lookPath = func(string) (string, error) { return "/opt/homebrew/bin/bundletool", nil }
	if c := d.checkBundletool(); c.Verdict != "pass" || c.Evidence["bundletool"] != true {
		t.Fatalf("present: %+v", c)
	}
}

// G12: status without --hosts checks this host in place.
func TestSelfCredsStatusDefaultsToLocalHost(t *testing.T) {
	newFixture(t)
	useCredsSource(t)
	cf := useCredFleet(t, map[string]*credHost{"local": {kind: "linux", env: map[string]bool{"ASC_KEY_FILE": true}, wired: true}})
	env, code := runJSON(t, "self", "creds", "status")
	if code != 0 || env["mode"] != "read" {
		t.Fatalf("status without --hosts: %d %v", code, env["error"])
	}
	hs := credHostsByAlias(resultOf(t, env))
	if len(hs) != 1 {
		t.Fatalf("exactly the local host: %v", mustJSON(hs))
	}
	for _, c := range cf.log {
		if strings.HasPrefix(c, "ssh") {
			t.Fatalf("the local host must not be reached over ssh: %s", c)
		}
	}
	// push and remove still demand --hosts
	if _, code := runJSON(t, "self", "creds", "push"); code != 2 {
		t.Fatalf("push without --hosts must be a usage error, exit %d", code)
	}
}

type fakeWinProbe struct {
	files map[string]bool
	env   map[string]bool
	acl   string
	calls []string
}

func (f *fakeWinProbe) Home() string { return `C:\Users\erik` }
func (f *fakeWinProbe) Exists(p string) bool {
	f.calls = append(f.calls, "exists "+p)
	return f.files[strings.ReplaceAll(p, "/", `\`)]
}
func (f *fakeWinProbe) UserEnvSet(n string) bool { return f.env[n] }
func (f *fakeWinProbe) Icacls(string) string     { return f.acl }
func (f *fakeWinProbe) Diagnose(ctx context.Context, store string) (string, error) {
	return `{"result":{"checks":[{"name":"credentials.asc","verdict":"pass"},{"name":"other.x","verdict":"fail"}]}}`, nil
}

// The local Windows host is detected from the Go runtime and read directly: no uname, no bash, no WSL, no ssh.
func TestSelfCredsStatusLocalWindowsNeedsNoShell(t *testing.T) {
	newFixture(t)
	useCredsSource(t)
	oldPlat, oldProbe := localPlatform, newWinLocalProbe
	t.Cleanup(func() { localPlatform, newWinLocalProbe = oldPlat, oldProbe })
	localPlatform = func() (string, string) { return "windows", "amd64" }
	probe := &fakeWinProbe{
		files: map[string]bool{},
		env:   map[string]bool{"ASC_KEY_FILE": true, "ASC_KEY_ID": true, "ASC_ISSUER_ID": true, "PLAY_KEY_FILE": true, "ASC_ANALYTICS_KEY_FILE": true, "ASC_ANALYTICS_KEY_ID": true, "ASC_ANALYTICS_ISSUER_ID": true},
		acl:   `C:\Users\erik\.config\appctl NT AUTHORITY\SYSTEM:(F)`,
	}
	for _, f := range []string{"asc-key.p8", "play-service-account.json", "asc-analytics-key.p8"} {
		probe.files[`C:\Users\erik\.config\appctl\keys\`+f] = true
	}
	probe.files[`C:\Users\erik\.config\appctl\env.cmd`] = true
	newWinLocalProbe = func() winLocalProbe { return probe }
	// any attempt to shell out (bash, ssh, uname) would be a regression: fail the test on it
	cf := useCredFleet(t, map[string]*credHost{})
	env, code := runJSON(t, "self", "creds", "status")
	if code != 0 {
		t.Fatalf("status: %d %v", code, mustJSON(env))
	}
	hs := credHostsByAlias(resultOf(t, env))
	for _, h := range hs {
		m := h
		if m["status"] == "unreachable" || m["platform"] != "windows/amd64" || m["status"] != "ok" {
			t.Fatalf("local windows host: %v", mustJSON(m))
		}
	}
	for _, c := range cf.log {
		if strings.Contains(c, "bash") || strings.Contains(c, "ssh") || strings.Contains(c, "uname") {
			t.Fatalf("the local Windows host must not be probed through a shell: %s", c)
		}
	}
	// a missing key file and an open keys directory are reported, still without a shell
	delete(probe.files, `C:\Users\erik\.config\appctl\keys\asc-key.p8`)
	probe.acl = `C:\Users\erik\.config\appctl BUILTIN\Users:(RX)`
	env, _ = runJSON(t, "self", "creds", "status")
	if !strings.Contains(mustJSON(env["result"]), "does not exist") {
		t.Fatalf("missing key file must be reported: %v", mustJSON(env["result"]))
	}
}

func TestDetectPlatformLocalUsesRuntime(t *testing.T) {
	old := localPlatform
	t.Cleanup(func() { localPlatform = old })
	localPlatform = func() (string, string) { return "windows", "arm64" }
	goos, goarch, err := detectPlatform(context.Background(), "local")
	if err != nil || goos != "windows" || goarch != "arm64" {
		t.Fatalf("local platform: %s/%s %v", goos, goarch, err)
	}
}
