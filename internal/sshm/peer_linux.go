package sshm

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func peerPID(fd int) (int, error) {
	u, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(u.Pid), nil
}

// procParent is pid's parent and program name, from /proc/<pid>/stat.
func procParent(pid int) (ppid int, name string, err error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, "", fmt.Errorf("process %d: %w", pid, err)
	}
	s := string(b)
	// pid (comm) state ppid ...; comm may hold spaces and parentheses.
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return 0, "", fmt.Errorf("process %d: bad stat", pid)
	}
	f := strings.Fields(s[end+1:])
	if len(f) < 2 {
		return 0, "", fmt.Errorf("process %d: bad stat", pid)
	}
	ppid, err = strconv.Atoi(f[1])
	return ppid, s[open+1 : end], err
}
