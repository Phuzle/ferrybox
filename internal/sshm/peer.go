package sshm

import (
	"errors"
	"fmt"
	"net"
	"time"
)

// PeerPID is the process id of the other end of a unix socket connection,
// from the kernel (LOCAL_PEERPID on macOS, SO_PEERCRED on Linux).
func PeerPID(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a unix socket connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var pid int
	var perr error
	if err := raw.Control(func(fd uintptr) { pid, perr = peerPID(int(fd)) }); err != nil {
		return 0, err
	}
	if perr != nil {
		return 0, fmt.Errorf("peer pid: %w", perr)
	}
	if pid <= 0 {
		return 0, errors.New("peer pid unknown")
	}
	return pid, nil
}

// procStat is what askpass needs to know about a process.
type procStat struct {
	ppid int
	name string
	// start is when the process started, carrying a monotonic clock
	// reading (on Linux within about 10 ms), so it compares with a
	// time.Now despite wall-clock changes. startID is the kernel's own
	// start stamp, equal for the same process every time it is read, so a
	// pid that was reused has another one.
	start   time.Time
	startID int64
}
