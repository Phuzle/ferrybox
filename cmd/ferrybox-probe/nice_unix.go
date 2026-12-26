//go:build unix

package main

import "syscall"

// lower makes reading give way to everything else on the server.
func lower() { syscall.Setpriority(syscall.PRIO_PROCESS, 0, 19) }
