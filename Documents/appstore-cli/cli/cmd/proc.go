package cmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/redact"
)

// procSpec describes one external process (gradle, xcodebuild, git, ssh, scp, tar).
type procSpec struct {
	Dir   string
	Env   []string // extra KEY=VALUE pairs (may carry secrets: never logged)
	Name  string
	Args  []string
	Stdin string
	Log   string // file the combined output is appended to (redacted)
	Label string // progress label
	Quiet bool   // no progress heartbeat
}

type procResult struct {
	Tail string // last lines of combined output
	Code int
}

// progressOut receives long-running progress (stderr; replaced by tests).
var progressOut io.Writer = os.Stderr

// runProc is the seam every external process goes through; tests replace it
// with a fake that records argv and fabricates artifacts.
var runProc = realRunProc

func realRunProc(ctx context.Context, s procSpec) (procResult, error) {
	cmd := exec.CommandContext(ctx, s.Name, s.Args...)
	cmd.Dir = s.Dir
	setProcGroup(cmd)
	cmd.Env = append(os.Environ(), s.Env...)
	if s.Stdin != "" {
		cmd.Stdin = strings.NewReader(s.Stdin)
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	var logf *os.File
	if s.Log != "" {
		_ = os.MkdirAll(filepath.Dir(s.Log), 0o700)
		logf, _ = os.OpenFile(s.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		defer func() {
			if logf != nil {
				logf.Close()
			}
		}()
	}
	var mu sync.Mutex
	var tail []string
	last := ""
	done := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			line := redact.Text(sc.Text())
			mu.Lock()
			tail = append(tail, line)
			if len(tail) > 120 {
				tail = tail[len(tail)-120:]
			}
			last = line
			mu.Unlock()
			if logf != nil {
				fmt.Fprintln(logf, line)
			}
		}
		close(done)
	}()
	start := time.Now()
	stop := make(chan struct{})
	if !s.Quiet {
		go func() {
			t := time.NewTicker(20 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					mu.Lock()
					l := last
					mu.Unlock()
					fmt.Fprintf(progressOut, "[%s] still running (%s elapsed): %s\n", orDefault(s.Label, s.Name), time.Since(start).Round(time.Second), trim(l, 100))
				}
			}
		}()
	}
	err := cmd.Start()
	if err == nil {
		jobTrackPID(cmd.Process.Pid)
		err = cmd.Wait()
		jobUntrackPID(cmd.Process.Pid)
	}
	pw.Close()
	<-done
	close(stop)
	mu.Lock()
	res := procResult{Tail: strings.Join(tail, "\n")}
	mu.Unlock()
	if err != nil {
		res.Code = 1
		if ee, ok := err.(*exec.ExitError); ok {
			res.Code = ee.ExitCode()
		}
		return res, fmt.Errorf("%s exited with status %d", orDefault(s.Label, s.Name), res.Code)
	}
	return res, nil
}

// progress prints one progress line to stderr (never stdout: stdout is the envelope).
func progress(format string, a ...any) {
	fmt.Fprintf(progressOut, "[appctl] "+format+"\n", a...)
}

// journalPhase appends one journal record for a phase of a multi-step command
// (so a crashed or backgrounded run still leaves a trail). Failures are ignored.
func journalPhase(command, app, store, mode string, err error, notes ...string) {
	rec := journal.Record{SchemaVersion: 1, RunID: cur.id, TS: time.Now().UTC().Format(time.RFC3339Nano), Host: hostLabel(), OSUser: osUser(),
		AppctlVersion: appctlVersion(), Command: command, App: app, Store: store, Mode: mode, Outcome: journal.OutcomeOK, Notes: notes}
	if err != nil {
		rec.Outcome = journal.OutcomeFailed
		e := apperr.Classify(err, store, nil)
		rec.ErrorCode, rec.ErrorMessage = e.Code, trim(redact.Text(e.Message), 300)
	}
	_ = journal.Append(rec)
}

func hostLabel() string {
	h, _ := os.Hostname()
	return h
}
