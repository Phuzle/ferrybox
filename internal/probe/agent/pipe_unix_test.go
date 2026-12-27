//go:build unix

package agent

import "syscall"

func pipe(name string) { syscall.Mkfifo(name, 0o666) }
