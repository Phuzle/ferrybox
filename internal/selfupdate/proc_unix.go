//go:build unix

package selfupdate

import (
	"os/exec"
	"syscall"
)

// ownGroup starts cmd in a process group of its own, which its cancellation
// interrupts as a whole.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) }
}

// killGroup ends what is left of cmd's group. While anything is, the group
// id is not given to another, so this reaches only ours.
func killGroup(cmd *exec.Cmd) { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
