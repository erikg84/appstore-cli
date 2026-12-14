package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReleaseVerifyAndOnboard(t *testing.T) {
	f := newFixture(t)
	_ = f
	useProc(t, func(procSpec) (procResult, error) { return procResult{}, nil })
	useASC(t, map[string]string{"GET /v1/apps/111/appStoreVersions": `{"data":[{"id":"v1","attributes":{"versionString":"1.0.0","appStoreState":"READY_FOR_SALE","platform":"IOS"}}]}`})
	usePlay(t, `{"tracks":[{"track":"production","releases":[{"name":"1.0.0","status":"completed","versionCodes":["5"]}]}]}`, "")
	env, code := runJSON(t, "release", "verify", fixAlias, "--stores", "google", "--version", "1.0.0", "--android-code", "5")
	if code != 0 || resultOf(t, env)["verdict"] != "pass" {
		t.Fatalf("verify: %d %v", code, env["error"])
	}
	env, code = runJSON(t, "release", "verify", fixAlias, "--stores", "google", "--version", "1.0.0", "--android-code", "999")
	if code != 5 || errCode(env) != "RELEASE_VERIFY_MISMATCH" {
		t.Fatalf("mismatch: %d %v", code, env["error"])
	}
	rows := resultOf(t, env)["rows"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["ok"] != false {
		t.Fatalf("rows: %v", rows)
	}
	// onboard: checklist always ends with the console-only human steps
	env, code = runJSON(t, "onboard", fixAlias, "--offline")
	r := resultOf(t, env)
	if len(r["human_steps"].([]any)) < 5 {
		t.Fatalf("human steps: %v", r["human_steps"])
	}
	env, code = runJSON(t, "onboard", "brand-new-app", "--offline")
	if code != 5 || !strings.Contains(mustJSON(env), "core/config/config.go") {
		t.Fatalf("unknown app onboarding: %d %v", code, mustJSON(env))
	}
}

func TestJobs(t *testing.T) {
	newFixture(t)
	// a finished job is listed
	useProc(t, func(procSpec) (procResult, error) { return procResult{}, nil })
	runJSON(t, "build", "ios", fixAlias)
	env, code := runJSON(t, "jobs", "list")
	jobs := resultOf(t, env)["jobs"].([]any)
	if code != 0 || len(jobs) == 0 || jobs[0].(map[string]any)["command"] != "build ios" {
		t.Fatalf("jobs list: %d %v", code, jobs)
	}
	// cancel signals only the job's own process group
	mine := exec.Command("sleep", "60")
	mine.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	other := exec.Command("sleep", "60")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := mine.Start(); err != nil {
		t.Skip("cannot start sleep")
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = mine.Process.Kill(); _, _ = other.Process.Wait() }()
	j := &jobRec{ID: "job-test-cancel", Command: "build android", Status: "running", PID: os.Getpid() + 100000, Children: []int{mine.Process.Pid}, Started: time.Now().UTC().Format(time.RFC3339), Log: filepath.Join(jobsDir(), "x.log")}
	j.save()
	env, code = runJSON(t, "jobs", "cancel", j.ID)
	if code != 0 || env["mode"] != "dry-run" {
		t.Fatalf("cancel dry run: %d %v", code, env)
	}
	if err := syscall.Kill(mine.Process.Pid, 0); err != nil {
		t.Fatal("dry run killed the process")
	}
	_, code = runJSON(t, "jobs", "cancel", j.ID, "--yes")
	done := make(chan error, 1)
	go func() { done <- mine.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("job process group was not signalled")
	}
	if err := syscall.Kill(other.Process.Pid, 0); err != nil {
		t.Fatal("an unrelated process was signalled")
	}
	env, _ = runJSON(t, "jobs", "status", j.ID)
	if resultOf(t, env)["status"] != "cancelled" {
		t.Fatalf("status: %v", env)
	}
	env, code = runJSON(t, "jobs", "status", "nosuch")
	if code != 3 {
		t.Fatalf("missing job: %d", code)
	}
}
