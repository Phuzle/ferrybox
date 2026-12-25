//go:build !windows

package webterm

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// supported says whether this computer has pseudo-terminals.
const supported = true

// startPTY starts cmd as the leader of its own session, with a new
// pseudo-terminal, and returns our end of it.
func startPTY(cmd *exec.Cmd, size winsize) (*os.File, error) {
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: size.cols, Rows: size.rows})
	if err != nil {
		return nil, err
	}
	// The package's file blocks: closing it would wait for a read that may
	// never return. A non-blocking one lets go at once.
	syscall.ForkLock.RLock()
	fd, err := syscall.Dup(int(f.Fd()))
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err == nil {
		err = syscall.SetNonblock(fd, true)
	}
	f.Close()
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, err
	}
	return os.NewFile(uintptr(fd), "pty"), nil
}

func setSize(f *os.File, size winsize) error {
	c, err := f.SyscallConn()
	if err != nil {
		return nil // closed
	}
	// Not pty.Setsize: it takes the file's number and uses it later, when the
	// terminal can be closed and the number another file's.
	var failed error
	if err := c.Control(func(fd uintptr) {
		failed = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: size.cols, Row: size.rows})
	}); err != nil {
		return nil // closed
	}
	return failed
}

func hangUp(p *os.Process) { p.Signal(syscall.SIGHUP) }
