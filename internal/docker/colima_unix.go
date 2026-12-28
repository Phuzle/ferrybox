//go:build unix

package docker

import "syscall"

// ownSession has a program go on when ferrybox ends, or its terminal does.
func ownSession() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
