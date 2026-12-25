//go:build !windows

package webterm

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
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
	return pty.Setsize(f, &pty.Winsize{Cols: size.cols, Rows: size.rows})
}

func hangUp(p *os.Process) { p.Signal(syscall.SIGHUP) }
