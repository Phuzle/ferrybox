//go:build unix

package sqlitecheck

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// alone gives cmd its own process group, and so no terminal's signals.
func alone(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func kill(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

func outOfTime(st *os.ProcessState) bool {
	ws, ok := st.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGXCPU
}

// limitSelf sets the limits the system keeps, before the database is
// opened. They are hard ones: nothing in this process can raise them again.
func limitSelf(req request) error {
	limits := map[int]uint64{
		syscall.RLIMIT_CPU:    req.CPU,
		syscall.RLIMIT_FSIZE:  0, // not one byte into any file
		syscall.RLIMIT_CORE:   0,
		syscall.RLIMIT_NOFILE: 32,
	}
	if dataLimit { // macOS does not keep it
		limits[syscall.RLIMIT_DATA] = uint64(req.Memory) * 2
	}
	for what, n := range limits {
		if err := syscall.Setrlimit(what, &syscall.Rlimit{Cur: n, Max: n}); err != nil {
			return err
		}
	}
	// Whatever else the machine does goes first.
	return syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
}

// memoryOf is what another process has in memory.
func memoryOf(ctx context.Context, pid int) (int64, error) {
	b, err := exec.CommandContext(ctx, "/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, err
	}
	kb, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, errors.New("ps did not say")
	}
	return kb << 10, nil
}
