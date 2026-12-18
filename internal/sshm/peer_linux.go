package sshm

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func peerPID(fd int) (int, error) {
	u, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(u.Pid), nil
}

// clockTicks is USER_HZ, the unit of /proc/<pid>/stat starttime: 100 on
// every Linux architecture Go supports.
const clockTicks = 100

// procInfo reads pid's parent, name and start time from /proc.
func procInfo(pid int) (procStat, error) {
	if pid <= 0 {
		return procStat{}, fmt.Errorf("process %d: bad pid", pid)
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, fmt.Errorf("process %d: %w", pid, err)
	}
	s := string(b)
	// pid (comm) state ppid ... starttime(22) ...; comm may hold spaces
	// and parentheses.
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return procStat{}, fmt.Errorf("process %d: bad stat", pid)
	}
	f := strings.Fields(s[end+1:])
	if len(f) < 20 {
		return procStat{}, fmt.Errorf("process %d: bad stat", pid)
	}
	ppid, err1 := strconv.Atoi(f[1])
	ticks, err2 := strconv.ParseInt(f[19], 10, 64)
	if err1 != nil || err2 != nil {
		return procStat{}, fmt.Errorf("process %d: bad stat", pid)
	}
	// Uptime and now are read together; start keeps now's monotonic
	// reading, so comparing it with another time.Now is immune to
	// wall-clock jumps.
	up, err := os.ReadFile("/proc/uptime")
	now := time.Now()
	if err != nil {
		return procStat{}, err
	}
	uf := strings.Fields(string(up))
	if len(uf) < 1 {
		return procStat{}, fmt.Errorf("/proc/uptime: %q", up)
	}
	secs, err := strconv.ParseFloat(uf[0], 64)
	if err != nil {
		return procStat{}, fmt.Errorf("/proc/uptime: %w", err)
	}
	ago := time.Duration((secs - float64(ticks)/clockTicks) * float64(time.Second))
	return procStat{ppid: ppid, name: s[open+1 : end], start: now.Add(-ago), startID: ticks}, nil
}
