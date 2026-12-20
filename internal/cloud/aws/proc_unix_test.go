//go:build unix

package aws

import (
	"syscall"
	"time"
)

// processGone waits up to d for pid to exit; one still there is killed.
func processGone(pid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}
