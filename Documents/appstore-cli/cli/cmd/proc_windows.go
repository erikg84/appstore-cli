//go:build windows

package cmd

import (
	"os"
	"os/exec"
	"syscall"
)

func setProcGroup(c *exec.Cmd)         {}
func detachAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{} }
func signalGroup(pgid int) error       { return nil }
func signalPID(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
func pidAlive(pid int) bool { _, err := os.FindProcess(pid); return err == nil }
