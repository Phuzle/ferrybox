//go:build unix

package docker

import (
	"os/exec"
	"syscall"
)

// setLeftOver starts cmd as a tunnel does, in a group of its own.
func setLeftOver(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func syskill(pid int) { syscall.Kill(pid, syscall.SIGKILL) }
