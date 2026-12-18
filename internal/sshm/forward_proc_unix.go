//go:build unix

package sshm

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// setProcessGroup runs ssh in its own process group, so a ProxyCommand or
// ProxyJump child is stopped with it.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// signalGroup sends sig to the process group led by pid.
func signalGroup(pid int, sig syscall.Signal) { syscall.Kill(-pid, sig) }

// groupAlive reports whether any process is left in pid's group. While one
// is, the group id cannot be given to another group, so signalling it
// reaches only ours.
func groupAlive(pid int) bool { return syscall.Kill(-pid, 0) == nil }

const (
	sigTerm = syscall.SIGTERM
	sigKill = syscall.SIGKILL
)

// commandOf returns the command line ps shows for pid, or "" if there is
// no such process.
func commandOf(ctx context.Context, pid int) string {
	out, err := exec.CommandContext(ctx, "ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// killCmd is not needed where signalGroup works.
func killCmd(*exec.Cmd) {}
