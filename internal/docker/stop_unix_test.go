//go:build unix

package docker

import "syscall"

func stopProcess(pid int) error { return syscall.Kill(pid, syscall.SIGSTOP) }
