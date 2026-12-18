//go:build !unix

package sshm

import (
	"context"
	"os/exec"
	"syscall"
)

func setProcessGroup(*exec.Cmd)             {}
func signalGroup(int, syscall.Signal)       {}
func groupAlive(int) bool                   { return false }
func commandOf(context.Context, int) string { return "" }

const (
	sigTerm = syscall.SIGTERM
	sigKill = syscall.SIGKILL
)

// killCmd kills ssh itself where there are no process groups.
func killCmd(cmd *exec.Cmd) {
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
}
