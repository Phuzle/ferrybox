//go:build unix

package sqlitecheck

import (
	"errors"
	"os"
	"os/exec"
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
	// macOS does not keep it, and the race detector's own memory, many times
	// the program's, would count too. No release is built with that.
	if dataLimit && !raceBuild {
		// Room for what Go reserves; the watch is the closer limit.
		limits[syscall.RLIMIT_DATA] = max(uint64(req.Memory)*2, 256<<20)
	}
	for what, n := range limits {
		if err := syscall.Setrlimit(what, &syscall.Rlimit{Cur: n, Max: n}); err != nil {
			return err
		}
	}
	// Whatever else the machine does goes first. It is no limit: a process that
	// has a lower priority already may not raise it to this one, and need not.
	if err := syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10); err != nil && !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) {
		return err
	}
	return nil
}
