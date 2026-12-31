//go:build unix

package code

import (
	"os/exec"
	"syscall"
)

// ownGroup starts cmd in a process group of its own, which its cancellation
// ends as a whole: git leaves the work to programs it starts.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
