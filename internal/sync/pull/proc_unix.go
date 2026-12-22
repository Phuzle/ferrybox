//go:build unix

package pull

import (
	"os/exec"
	"syscall"
	"time"
)

// ownGroup runs cmd in its own process group, so what it starts (a
// ProxyJump's ssh) is stopped with it.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// stopGroup ends pid's process group: TERM, and KILL after grace.
func stopGroup(pid int, grace time.Duration, exited <-chan struct{}) {
	syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(grace):
	}
	if syscall.Kill(-pid, 0) == nil {
		syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// diskFree is how much of dir's disk this user can still use.
func diskFree(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
