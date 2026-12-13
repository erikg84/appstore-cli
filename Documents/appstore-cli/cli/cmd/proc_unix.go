//go:build !windows

package cmd

import (
	"os/exec"
	"syscall"
)

// setProcGroup puts the child in its own process group so a job cancel can
// signal exactly that group and never anything else.
func setProcGroup(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func detachAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func signalGroup(pgid int) error { return syscall.Kill(-pgid, syscall.SIGTERM) }
func signalPID(pid int) error    { return syscall.Kill(pid, syscall.SIGTERM) }
func pidAlive(pid int) bool      { return pid > 0 && syscall.Kill(pid, 0) == nil }
