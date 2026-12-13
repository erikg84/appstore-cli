package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
)

// A job is one long-running appctl command (build, sign, release run) tracked
// under $APPCTL_HOME/jobs/<id>.json with its pid, the process groups of the
// children it started, a log and its final envelope. Agents use `appctl jobs`
// instead of pkill or tailing raw logs; cancel signals only this job's own
// processes.
type jobRec struct {
	ID       string   `json:"job_id"`
	Command  string   `json:"command"`
	App      string   `json:"app,omitempty"`
	Status   string   `json:"status"` // running | done | failed | cancelled
	PID      int      `json:"pid"`
	Children []int    `json:"child_pgids,omitempty"`
	Started  string   `json:"started"`
	Finished string   `json:"finished,omitempty"`
	Log      string   `json:"log"`
	Output   string   `json:"output,omitempty"`
	Exit     int      `json:"exit_code,omitempty"`
	Args     []string `json:"args,omitempty"`
}

func jobsDir() string { return filepath.Join(journal.Dir(), "jobs") }

var (
	jobMu    sync.Mutex
	curJob   *jobRec
	jobDepth int
)

func (j *jobRec) save() {
	_ = os.MkdirAll(jobsDir(), 0o700)
	raw, _ := json.MarshalIndent(j, "", "  ")
	_ = os.WriteFile(filepath.Join(jobsDir(), j.ID+".json"), raw, 0o600)
}

func loadJob(id string) (*jobRec, error) {
	raw, err := os.ReadFile(filepath.Join(jobsDir(), id+".json"))
	if err != nil {
		return nil, apperr.Newf(apperr.CodeReleaseRunNotFound, "no job %q (see appctl jobs list)", id)
	}
	var j jobRec
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, err
	}
	if j.Status == "running" && !pidAlive(j.PID) {
		j.Status = "failed"
	}
	return &j, nil
}

// startJob registers the running command; nested calls (release run -> build) share the outer job.
func startJob(command, app string) func(err error) {
	jobMu.Lock()
	defer jobMu.Unlock()
	jobDepth++
	if jobDepth > 1 {
		return func(error) { jobMu.Lock(); jobDepth--; jobMu.Unlock() }
	}
	id := os.Getenv("APPCTL_JOB_ID")
	if id == "" {
		id = "job-" + cur.id
	}
	j := &jobRec{ID: id, Command: command, App: app, Status: "running", PID: os.Getpid(), Started: time.Now().UTC().Format(time.RFC3339),
		Log: filepath.Join(jobsDir(), id+".log")}
	if old, err := loadJob(id); err == nil {
		j.Log, j.Output, j.Args = old.Log, old.Output, old.Args
	}
	curJob = j
	j.save()
	return func(err error) {
		jobMu.Lock()
		defer jobMu.Unlock()
		jobDepth--
		if curJob != nil {
			curJob.Finished = time.Now().UTC().Format(time.RFC3339)
			curJob.Status = "done"
			if err != nil {
				curJob.Status = "failed"
			}
			if cj, e := loadJobRaw(curJob.ID); e == nil && cj.Status == "cancelled" {
				curJob.Status = "cancelled"
			}
			curJob.save()
			curJob = nil
		}
	}
}

func loadJobRaw(id string) (*jobRec, error) {
	raw, err := os.ReadFile(filepath.Join(jobsDir(), id+".json"))
	if err != nil {
		return nil, err
	}
	var j jobRec
	return &j, json.Unmarshal(raw, &j)
}

func jobTrackPID(pid int) {
	jobMu.Lock()
	defer jobMu.Unlock()
	if curJob != nil {
		curJob.Children = append(curJob.Children, pid)
		curJob.save()
	}
}

func jobUntrackPID(pid int) {
	jobMu.Lock()
	defer jobMu.Unlock()
	if curJob != nil {
		var keep []int
		for _, c := range curJob.Children {
			if c != pid {
				keep = append(keep, c)
			}
		}
		curJob.Children = keep
		curJob.save()
	}
}

// withJobFlags adds --detach and --follow to a long-running command. --detach
// re-executes appctl in its own session, returns the job id at once, and the
// job's envelope is collected with `appctl jobs wait <id>`.
func withJobFlags(c *cobra.Command) *cobra.Command {
	var detach, follow bool
	c.Flags().BoolVar(&detach, "detach", false, "Run as a background job and return its id immediately (then: appctl jobs wait|status|logs <id>)")
	c.Flags().BoolVar(&follow, "follow", false, "Stream progress to stderr while running (the default; kept for scripts)")
	orig := c.RunE
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if !detach || os.Getenv("APPCTL_JOB_ID") != "" {
			return orig(cmd, args)
		}
		exe, err := os.Executable()
		if err != nil {
			return die(err)
		}
		id := "job-" + cur.id
		var childArgs []string
		for _, a := range os.Args[1:] {
			if a != "--detach" && a != "--detach=true" {
				childArgs = append(childArgs, a)
			}
		}
		if !contains(childArgs, "-o") && !contains(childArgs, "--output") && !contains(childArgs, "--output=json") {
			childArgs = append([]string{"-o", "json"}, childArgs...)
		}
		_ = os.MkdirAll(jobsDir(), 0o700)
		logPath := filepath.Join(jobsDir(), id+".log")
		outPath := filepath.Join(jobsDir(), id+".out.json")
		lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return die(err)
		}
		of, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return die(err)
		}
		child := exec.Command(exe, childArgs...)
		child.Env = append(os.Environ(), "APPCTL_JOB_ID="+id)
		child.Stdout, child.Stderr = of, lf
		child.SysProcAttr = detachAttr()
		j := &jobRec{ID: id, Command: strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), "appctl")), Status: "running", Started: time.Now().UTC().Format(time.RFC3339), Log: logPath, Output: outPath, Args: childArgs}
		if err := child.Start(); err != nil {
			return die(err)
		}
		j.PID = child.Process.Pid
		j.save()
		go func() { _ = child.Wait() }()
		_ = child.Process.Release()
		res := map[string]any{"job_id": id, "pid": j.PID, "log": logPath, "output": outPath, "next": []string{"appctl jobs status " + id, "appctl jobs logs " + id + " --tail 50", "appctl jobs wait " + id, "appctl jobs cancel " + id + " --yes"}}
		return render(res, func() {
			fmt.Printf("started job %s (pid %d)\nlog %s\nwait: appctl jobs wait %s\n", id, j.PID, logPath, id)
		})
	}
	return c
}

type jobsListResult struct {
	Jobs []jobRec `json:"jobs"`
}

func newJobsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "jobs", Short: "Tracked long-running jobs (build, sign, release run): list, status, logs, wait, cancel"}
	cmd.AddCommand(
		&cobra.Command{Use: "list", Short: "List jobs, newest first", Args: cobra.NoArgs,
			Long:    "Lists $APPCTL_HOME/jobs/*.json. A job whose process is gone while still marked running is reported failed (it was killed). Read-only.",
			Example: "  appctl jobs list\n  appctl jobs list -o json\n  appctl jobs status job-nosuch",
			RunE: func(cmd *cobra.Command, args []string) error {
				files, _ := filepath.Glob(filepath.Join(jobsDir(), "*.json"))
				res := jobsListResult{Jobs: []jobRec{}}
				for _, f := range files {
					if strings.HasSuffix(f, ".out.json") {
						continue
					}
					if j, err := loadJob(strings.TrimSuffix(filepath.Base(f), ".json")); err == nil {
						res.Jobs = append(res.Jobs, *j)
					}
				}
				sort.Slice(res.Jobs, func(a, b int) bool { return res.Jobs[a].Started > res.Jobs[b].Started })
				return render(res, func() {
					for _, j := range res.Jobs {
						fmt.Printf("%-34s %-9s %-18s %s\n", j.ID, j.Status, j.Command, j.App)
					}
				})
			}},
		&cobra.Command{Use: "status <job-id>", Short: "Show one job", Args: cobra.ExactArgs(1),
			Long:    "Shows status (running, done, failed, cancelled), pid, start/finish time, log and output paths. Exit code is 0 even for a failed job: read result.status.",
			Example: "  appctl jobs status job-20261213T101500Z-ab12cd34\n  appctl jobs status job-20261213T101500Z-ab12cd34 -o json\n  appctl jobs status nosuch   # fails: not found",
			RunE: func(cmd *cobra.Command, args []string) error {
				j, err := loadJob(args[0])
				if err != nil {
					return die(err)
				}
				return render(j, func() { fmt.Printf("%s %s pid %d log %s\n", j.ID, j.Status, j.PID, j.Log) })
			}},
	)
	var tail int
	logs := &cobra.Command{Use: "logs <job-id>", Short: "Print the tail of a job's log", Args: cobra.ExactArgs(1),
		Long:    "Prints the last --tail lines of the job log (progress lines of appctl plus redacted tool output).",
		Example: "  appctl jobs logs job-20261213T101500Z-ab12cd34 --tail 80\n  appctl jobs logs job-20261213T101500Z-ab12cd34 -o json\n  appctl jobs logs nosuch   # fails: not found",
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := loadJob(args[0])
			if err != nil {
				return die(err)
			}
			raw, _ := os.ReadFile(j.Log)
			lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
			if tail > 0 && len(lines) > tail {
				lines = lines[len(lines)-tail:]
			}
			res := map[string]any{"job_id": j.ID, "status": j.Status, "lines": lines}
			return render(res, func() { fmt.Println(strings.Join(lines, "\n")) })
		}}
	logs.Flags().IntVar(&tail, "tail", 60, "Number of trailing lines")
	var timeout time.Duration
	wait := &cobra.Command{Use: "wait <job-id>", Short: "Block until a job finishes and print its envelope", Args: cobra.ExactArgs(1),
		Long:    "Polls the job until it is no longer running (or --timeout), then prints the job's own envelope (result and error) so the caller sees exactly what a foreground run would have printed.",
		Example: "  appctl jobs wait job-20261213T101500Z-ab12cd34 --timeout 30m\n  appctl release run cabinet-doors --version 5.0.2 --notes-file n.txt --yes --detach\n  appctl jobs wait nosuch   # fails: not found",
		RunE: func(cmd *cobra.Command, args []string) error {
			deadline := time.Now().Add(timeout)
			for {
				j, err := loadJob(args[0])
				if err != nil {
					return die(err)
				}
				if j.Status != "running" {
					var out any
					if raw, e := os.ReadFile(j.Output); e == nil {
						_ = json.Unmarshal(raw, &out)
					}
					res := map[string]any{"job_id": j.ID, "status": j.Status, "envelope": out}
					return render(res, func() { fmt.Printf("%s %s\n", j.ID, j.Status) })
				}
				if time.Now().After(deadline) {
					return die(apperr.Newf(apperr.CodeASCTimeout, "timed out waiting for job %s (still running; appctl jobs wait %s --timeout 1h)", j.ID, j.ID))
				}
				time.Sleep(2 * time.Second)
			}
		}}
	wait.Flags().DurationVar(&timeout, "timeout", 60*time.Minute, "Give up waiting after this long (the job keeps running)")
	var yes, dry bool
	cancel := &cobra.Command{Use: "cancel <job-id>", Short: "Stop one job: signals only its own process and the process groups it started", Args: cobra.ExactArgs(1),
		Long:    "Sends SIGTERM to the job's appctl process and to each process group the job started (gradle, xcodebuild, ssh). It never matches by name, so unrelated processes and your ssh session are untouched. Without --yes it shows what it would signal.",
		Example: "  appctl jobs cancel job-20261213T101500Z-ab12cd34\n  appctl jobs cancel job-20261213T101500Z-ab12cd34 --yes\n  appctl jobs cancel nosuch --yes   # fails: not found",
		RunE: func(cmd *cobra.Command, args []string) error {
			j, err := loadJob(args[0])
			if err != nil {
				return die(err)
			}
			markNeedsYes(yes, dry)
			res := map[string]any{"job_id": j.ID, "pid": j.PID, "child_pgids": j.Children, "was": j.Status, "signalled": false}
			if !yes || dry {
				setMode(envelope.ModeDryRun)
				return render(res, func() { fmt.Printf("would signal pid %d and groups %v\n", j.PID, j.Children) })
			}
			setMode(envelope.ModeApplied)
			for _, g := range j.Children {
				_ = signalGroup(g)
			}
			if raw, e := loadJobRaw(j.ID); e == nil && raw.Status == "running" {
				if pidAlive(raw.PID) {
					_ = signalPID(raw.PID)
				}
				raw.Status, raw.Finished = "cancelled", time.Now().UTC().Format(time.RFC3339)
				raw.save()
			}
			res["signalled"] = true
			return render(res, func() { fmt.Println("cancelled", j.ID) })
		}}
	cancel.Flags().BoolVar(&yes, "yes", false, "Signal the job (default: show only)")
	cancel.Flags().BoolVar(&dry, "dry-run", false, "Show only")
	cmd.AddCommand(logs, wait, cancel)
	return cmd
}

// installJobFlags adds --detach/--follow to every long-running command.
func installJobFlags(root *cobra.Command) {
	for _, p := range [][]string{{"build", "android"}, {"build", "ios"}, {"sign", "ios"}, {"release", "run"}, {"release", "resume"}} {
		if c, _, err := root.Find(p); err == nil && c != root {
			withJobFlags(c)
		}
	}
}
