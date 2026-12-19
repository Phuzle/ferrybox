//go:build unix

package aws

import (
	"os/exec"
	"syscall"
)

// ownGroup starts cmd in a process group of its own and makes its
// cancellation kill the whole group: aws (a Python program) and anything
// it started.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// Called only while the leader has not been waited for, so the
		// group id is still its own.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
