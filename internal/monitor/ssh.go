package monitor

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// sshTool runs the user's own ssh, with the user's own settings for the host.
type sshTool struct {
	prog string   // "" is ssh
	args []string // before ferrybox's own; tests pass -F
}

// options go before the host. The first value of an option wins, so these also
// undo what the user's settings may have for the host: the connection is
// ferrybox's own, asks nobody anything, and gives the server nothing.
func (t sshTool) options() []string {
	return append(append([]string{}, t.args...),
		"-T",
		"-o", "BatchMode=yes",
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
		"-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "Tunnel=no",
		"-o", "PermitLocalCommand=no", "-o", "RemoteCommand=none",
		"-o", "ClearAllForwardings=yes")
}

// sshError is an ssh that did not do what it should.
type sshError struct {
	code int    // of the command; 255 and -1 are ssh's own
	said string // all it said
}

func (e *sshError) Error() string { return sshReason(e.said) }

// sshReason is what ssh said last. It says other things before.
func sshReason(said string) string {
	reason := ""
	for line := range strings.Lines(said) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "debug") && !strings.HasPrefix(line, "Authenticat") && !strings.HasPrefix(line, "**") {
			reason = line
		}
	}
	return cmp.Or(clean(reason, 200), "ssh ended without a reason")
}

// mostText is what is taken of an answer that has no limit of its own.
const mostText = 256 << 10

// text is run for a script with a short answer.
func (t sshTool) text(ctx context.Context, host, script string, in io.Reader) (string, error) {
	out := &limited{most: mostText}
	err := t.run(ctx, host, script, in, out)
	return out.String(), err
}

// run has host run a POSIX script, whatever its login shell is, with in as
// its input (nil: none), and writes what it says to out. ssh is ended when ctx
// is.
func (t sshTool) run(ctx context.Context, host, script string, in io.Reader, out *limited) error {
	line, err := remotesh.Command(script)
	if err != nil {
		return err
	}
	cmd := exec.Command(cmp.Or(t.prog, "ssh"), append(t.options(), "--", host, line)...)
	said := &limited{most: 64 << 10}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, said
	// There is nobody to answer in a window either.
	cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=never")
	sshm.ProcessGroup(cmd)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ssh could not be started: %w", err)
	}
	ended := make(chan struct{})
	var failed error
	go func() { failed = cmd.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-out.full():
		sshm.StopGroup(cmd, ended)
		return errTooMuch
	case <-ctx.Done():
		sshm.StopGroup(cmd, ended)
		return ctx.Err()
	}
	select {
	case <-out.full():
		return errTooMuch
	default:
	}
	var exit *exec.ExitError
	switch {
	case failed == nil, errors.Is(failed, exec.ErrWaitDelay):
		return nil
	case errors.As(failed, &exit):
		return &sshError{exit.ExitCode(), said.String()}
	}
	return failed
}

var (
	errTooMuch = errors.New("the server sent far more than it should")
	errGarbage = errors.New("the server's answer makes no sense")
	errCut     = errors.New("the server's answer was cut off")
)

// limited keeps what is written to it, up to most bytes. It is written by a
// process that may outlive the wait for it.
type limited struct {
	most int
	// mark is noticed: marked is when it was first there.
	mark   []byte
	marked time.Time
	also   io.Writer // gets all of it too, if it is not nil

	mu   sync.Mutex
	b    bytes.Buffer
	over chan struct{}
	shut bool
}

func (l *limited) full() chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.over == nil {
		l.over = make(chan struct{})
	}
	return l.over
}

func (l *limited) Write(p []byte) (int, error) {
	over := l.full()
	if l.also != nil {
		_, _ = l.also.Write(p)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	from := max(0, l.b.Len()-len(l.mark))
	if room := l.most - l.b.Len(); len(p) > room {
		l.b.Write(p[:max(0, room)])
		if !l.shut {
			l.shut = true
			close(over)
		}
	} else {
		l.b.Write(p)
	}
	if len(l.mark) > 0 && l.marked.IsZero() && bytes.Contains(l.b.Bytes()[from:], l.mark) {
		l.marked = time.Now()
	}
	return len(p), nil
}

func (l *limited) String() string { return string(l.bytes()) }

func (l *limited) bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.b.Bytes())
}

// age is how long ago the mark was there.
func (l *limited) age() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.marked.IsZero() {
		return 0
	}
	return time.Since(l.marked)
}

// sshProblem says in plain words why ssh did not get in to host.
func sshProblem(host string, err error) (code, why string) {
	var e *sshError
	if !errors.As(err, &e) {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return CodeSSH, host + " did not answer in time"
		case errors.Is(err, errTooMuch), errors.Is(err, errGarbage), errors.Is(err, errCut):
			return CodeGarbage, host + " answered, but " + err.Error()
		}
		return CodeSSH, "ssh to " + host + " failed: " + clean(err.Error(), 200)
	}
	switch sshm.LoginError(e.said) {
	case "host_key":
		if strings.Contains(e.said, "IDENTIFICATION HAS CHANGED") {
			return CodeHostKey, host + " shows another host key than before. If nobody set it up anew, somebody may be in between. Check it before you connect again"
		}
		return CodeHostKey, "ssh does not know the host key of " + host + " yet. Connect once with `ssh " + host + "`, compare the key, and say yes"
	case "auth_failed":
		if said := strings.ToLower(e.said); strings.Contains(said, "password") || strings.Contains(said, "keyboard-interactive") {
			return CodePassword, host + " asks for a password, or your key has a passphrase and is locked. ferrybox does not ask for either in the background"
		}
		return CodePassword, host + " did not let ferrybox in. If your key has a passphrase, it is locked: ferrybox does not ask for it in the background"
	case "unreachable":
		return CodeSSH, host + " cannot be reached: " + e.Error()
	}
	return CodeSSH, "ssh to " + host + " failed: " + e.Error()
}

// clean makes a server's text safe to show: one line, no control characters
// or ones that change how others are read, and at most most characters.
func clean(s string, most int) string {
	if len(s) > 4*most {
		s = s[:4*most]
	}
	n := 0
	s = strings.Map(func(r rune) rune {
		switch {
		case n >= most:
			return -1
		case r == '\t' || r == '\n' || r == '\r':
			r = ' '
		case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Co), r == utf8.RuneError:
			return -1
		}
		n++
		return r
	}, s)
	return strings.TrimSpace(s)
}

// plainUser is a login name that needs no quotes in a shell.
var plainUser = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]{0,63}$`)
