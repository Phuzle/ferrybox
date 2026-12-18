//go:build unix

package sshm

import (
	"os/exec"
	"syscall"
	"time"
)

// setProcessGroup runs ssh in its own process group, so a ProxyCommand or
// ProxyJump child is stopped with it.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup asks ssh and its children to stop, then kills them if
// they are still there after a moment.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pgid := -cmd.Process.Pid
	syscall.Kill(pgid, syscall.SIGTERM)
	go func() {
		time.Sleep(3 * time.Second)
		syscall.Kill(pgid, syscall.SIGKILL) // harmless if the group is gone
	}()
}
