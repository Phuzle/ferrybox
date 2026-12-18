package sshm

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SOL_LOCAL and LOCAL_PEERPID from <sys/un.h>.
const (
	solLocal     = 0
	localPeerPID = 2
)

func peerPID(fd int) (int, error) { return syscall.GetsockoptInt(fd, solLocal, localPeerPID) }

// procParent is pid's parent and program name (base name).
func procParent(pid int) (ppid int, name string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "ppid=", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, "", fmt.Errorf("process %d: %w", pid, err)
	}
	f := strings.Fields(strings.TrimSpace(string(out)))
	if len(f) < 2 {
		return 0, "", fmt.Errorf("process %d: ps said %q", pid, out)
	}
	ppid, err = strconv.Atoi(f[0])
	if err != nil {
		return 0, "", fmt.Errorf("process %d: ps said %q", pid, out)
	}
	return ppid, filepath.Base(strings.Join(f[1:], " ")), nil
}
