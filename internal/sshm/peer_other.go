//go:build !darwin && !linux

package sshm

import "errors"

var errNoPeer = errors.New("finding a socket peer's process is not supported on this system")

func peerPID(int) (int, error)                          { return 0, errNoPeer }
func procParent(int) (ppid int, name string, err error) { return 0, "", errNoPeer }
