package webterm

import (
	"bytes"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const (
	// bufferSize is how much output a terminal keeps for a page that comes
	// back: a reload, or a terminal that was not on screen.
	bufferSize = 1 << 20
	// maxRate bounds the output taken from ssh, in bytes a second. A program
	// that never stops printing then waits, as in any terminal, rather than
	// keep this computer busy.
	maxRate = 4 << 20
	// drainFor is how long output may still come after ssh has ended. A
	// connection that ssh keeps open for later (ControlPersist) can hold on
	// to the terminal long after.
	drainFor = 500 * time.Millisecond
	// killAfter is how long ssh gets to end when it is told to.
	killAfter = 2 * time.Second
)

// winsize is a terminal's size in characters.
type winsize struct{ cols, rows uint16 }

// Terminal is a terminal as the API shows it.
type Terminal struct {
	ID        string    `json:"id"`
	Host      string    `json:"host"`
	StartedAt time.Time `json:"started_at"`
	State     string    `json:"state"` // running or ended
	ExitCode  *int      `json:"exit_code,omitempty"`
}

// piece is input on its way. may says whether it may still be typed.
type piece struct {
	b   []byte
	may func() bool
}

// terminal is one ssh in a pseudo-terminal.
type terminal struct {
	id, host string
	started  time.Time
	pty      *os.File
	cmd      *exec.Cmd
	input    chan piece    // to write, one waiting at most
	gone     chan struct{} // closed when it was closed here
	over     chan struct{} // closed when ssh has ended and all output is in

	mu      sync.Mutex
	changed chan struct{} // closed and replaced when something below changes, or by wake
	buf     []byte        // the last output
	total   int64         // bytes of output in all; buf ends there
	ended   bool
	code    int
	closed  bool // gone is closed
}

func startTerminal(id, host string, c Command, size winsize, now func() time.Time) (*terminal, error) {
	cmd := exec.Command(c.Argv[0], c.Argv[1:]...)
	cmd.Env = c.Env
	f, err := startPTY(cmd, size)
	if err != nil {
		return nil, err
	}
	t := &terminal{id: id, host: host, started: now(), pty: f, cmd: cmd,
		input: make(chan piece, 1), gone: make(chan struct{}), over: make(chan struct{}), changed: make(chan struct{})}
	read := make(chan struct{})
	go func() { defer close(read); t.readAll() }()
	go t.writeAll()
	go func() {
		err := cmd.Wait()
		select {
		case <-read:
		case <-time.After(drainFor):
		}
		t.pty.Close()
		<-read
		t.mu.Lock()
		t.ended, t.code = true, exitCode(cmd, err)
		t.mu.Unlock()
		t.wake()
		close(t.over)
	}()
	return t, nil
}

// exitCode is the program's, or 128 and the signal that ended it, as in a
// shell.
func exitCode(cmd *exec.Cmd, err error) int {
	if err == nil {
		return 0
	}
	if cmd.ProcessState == nil {
		return 255
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}

func (t *terminal) readAll() {
	b := make([]byte, 32<<10)
	for {
		n, err := t.pty.Read(b)
		if n > 0 {
			t.add(b[:n])
			time.Sleep(time.Duration(n) * time.Second / maxRate)
		}
		if err != nil {
			return // the end: EOF on macOS, EIO on Linux
		}
	}
}

func (t *terminal) add(b []byte) {
	t.mu.Lock()
	if len(t.buf)+len(b) > 2*bufferSize {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-bufferSize:]...)
	}
	t.buf = append(t.buf, b...)
	t.total += int64(len(b))
	t.mu.Unlock()
	t.wake()
}

// next is the output after byte from, at most max of it, and the number of
// its first byte: more than from when that is gone already. changed is closed
// when there may be more; ended says that there will not.
func (t *terminal) next(from int64, max int) (first int64, out []byte, ended bool, code int, changed <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	kept := t.buf[len(t.buf)-min(len(t.buf), bufferSize):]
	first = t.total - int64(len(kept))
	if from >= first && from <= t.total {
		kept, first = kept[min(from-first, int64(len(kept))):], from
	} else if i := bytes.IndexByte(kept[:min(len(kept), 4096)], '\n'); i >= 0 {
		// Start with a whole line, not in the middle of a colour.
		kept, first = kept[i+1:], first+int64(i+1)
	}
	out = bytes.Clone(kept[:min(len(kept), max)])
	return first, out, t.ended && len(out) == len(kept), t.code, t.changed
}

// wake lets every stream look again.
func (t *terminal) wake() {
	t.mu.Lock()
	defer t.mu.Unlock()
	close(t.changed)
	t.changed = make(chan struct{})
}

func (t *terminal) writeAll() {
	for {
		select {
		case p := <-t.input:
			if !p.may() {
				continue // locked since
			}
			if _, err := t.pty.Write(p.b); err != nil {
				return
			}
		case <-t.over:
			return
		}
	}
}

func (t *terminal) resize(size winsize) error {
	if t.hasEnded() {
		return nil
	}
	return setSize(t.pty, size)
}

func (t *terminal) hasEnded() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ended
}

func (t *terminal) info() Terminal {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := Terminal{ID: t.id, Host: t.host, StartedAt: t.started, State: "running"}
	if t.ended {
		out.State, out.ExitCode = "ended", &t.code
	}
	return out
}

// forget ends ssh, if it runs, and every stream. It does not wait.
func (t *terminal) forget() {
	t.mu.Lock()
	was := t.closed
	t.closed = true
	t.buf = nil
	t.mu.Unlock()
	if was {
		return
	}
	close(t.gone)
	go func() {
		// Closing it hangs up, as closing a terminal's window does.
		t.pty.Close()
		hangUp(t.cmd.Process)
		select {
		case <-t.over:
		case <-time.After(killAfter):
			t.cmd.Process.Kill()
		}
	}()
}
