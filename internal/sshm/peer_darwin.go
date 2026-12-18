package sshm

import "syscall"

// SOL_LOCAL and LOCAL_PEERPID from <sys/un.h>.
const (
	solLocal     = 0
	localPeerPID = 2
)

func peerPID(fd int) (int, error) { return syscall.GetsockoptInt(fd, solLocal, localPeerPID) }
