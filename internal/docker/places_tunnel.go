package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Tests make these shorter.
var (
	tunnelLeastPause = time.Second
	tunnelMostPause  = 2 * time.Minute
	// tunnelStable is how long a connection must last for the pauses to begin
	// small again.
	tunnelStable = time.Minute
	// tunnelLogin is what a login gets, jump hosts and all.
	tunnelLogin = 45 * time.Second
	// tunnelSocket is what the socket gets to be there after the login.
	tunnelSocket = 3 * time.Second
)

// tunnel keeps one `ssh -N` to a server that has the server's Docker socket
// here, at local. ssh is started again when it ends, with growing pauses, and
// at once when kick says so.
type tunnel struct {
	host, local, remote string
	ssh                 sshTool
	log                 *slog.Logger
	// started and ended keep note of the process, so that a ferrybox that was
	// killed leaves none behind.
	started func(pid int, command string)
	ended   func(pid int)
	kicks   chan struct{}

	mu    sync.Mutex
	up    bool
	since time.Time // of up
	tried bool      // a first try is over
	err   error     // why it is not up
	words *tunnelWords
	// moved is called when the connection is there, or no longer. It must not
	// wait.
	moved func()
	again int // how often it was made anew because of a kick
}

// errAgain is why a connection is not up that was asked to be made anew.
var errAgain = errors.New("it is being made again")

func newTunnel(host, local, remote string, tool sshTool, log *slog.Logger) *tunnel {
	return &tunnel{host: host, local: local, remote: remote, ssh: tool, log: log.With("server", host),
		started: func(int, string) {}, ended: func(int) {}, moved: func() {}, kicks: make(chan struct{}, 1)}
}

// tunnelState is how a connection is.
type tunnelState struct {
	up    bool
	since time.Time
	tried bool
	err   error
}

func (t *tunnel) state() tunnelState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return tunnelState{t.up, t.since, t.tried, t.err}
}

// restart makes the connection anew and waits for how that goes.
func (t *tunnel) restart(ctx context.Context) error {
	t.mu.Lock()
	before := t.again
	t.mu.Unlock()
	t.kick()
	for {
		t.mu.Lock()
		again, up, err := t.again, t.up, t.err
		t.mu.Unlock()
		if again != before && (up || err != errAgain) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// kick starts the connection anew, now.
func (t *tunnel) kick() { wake(t.kicks) }

func (t *tunnel) set(up bool, err error) {
	t.mu.Lock()
	t.up, t.err, t.tried = up, err, true
	if up {
		t.since = time.Now()
	}
	if err == errAgain {
		t.again++
	}
	moved := t.moved
	t.mu.Unlock()
	moved()
}

func (t *tunnel) setMoved(do func()) {
	t.mu.Lock()
	t.moved = do
	t.mu.Unlock()
}

// aim has the next connection lead to another socket there. It says whether
// that is another one.
func (t *tunnel) aim(remote string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if remote == "" || remote == t.remote {
		return false
	}
	t.remote = remote
	return true
}

// refused says whether the server's sshd does not forward to a socket at all.
func (t *tunnel) refused() bool {
	t.mu.Lock()
	w := t.words
	t.mu.Unlock()
	return w != nil && strings.Contains(w.String(), "administratively prohibited")
}

// run keeps the connection until ctx ends. No process is left then.
func (t *tunnel) run(ctx context.Context) {
	defer os.Remove(t.local)
	pause := tunnelLeastPause
	for ctx.Err() == nil {
		lasted, kicked, err := t.once(ctx)
		if ctx.Err() != nil {
			return
		}
		if kicked || lasted >= tunnelStable {
			pause = tunnelLeastPause
		}
		if kicked {
			t.set(false, errAgain)
			continue
		}
		t.set(false, err)
		wait := pause/2 + rand.N(pause/2+1)
		t.log.Info("docker: no connection to the server", "err", err, "again_in", wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-t.kicks:
			t.set(false, errAgain)
			pause = tunnelLeastPause
		case <-time.After(wait):
			pause = min(2*pause, tunnelMostPause)
		}
	}
}

// arguments of the ssh that keeps the connection.
func (t *tunnel) arguments(ctx context.Context) []string {
	args := append(t.ssh.options(), "-N",
		"-o", "ClearAllForwardings=no",
		// Ports that the user's settings open for this host may be taken by
		// the user's own ssh. That is no reason to end: only the socket counts,
		// and once looks whether it is there.
		"-o", "ExitOnForwardFailure=no",
		"-o", "GatewayPorts=no",
		"-o", "StreamLocalBindUnlink=yes", "-o", "StreamLocalBindMask=0177",
		"-o", "LogLevel=VERBOSE") // for "Authenticated to"
	if t.knowsFork(ctx) {
		args = append(args, "-o", "ForkAfterAuthentication=no")
	}
	t.mu.Lock()
	remote := t.remote
	t.mu.Unlock()
	return append(args, "-L", t.local+":"+remote, "--", t.host)
}

// knowsFork says whether this ssh has the option (OpenSSH 8.7), which others
// refuse. A user's settings can have it, and ssh would then leave us.
func (t *tunnel) knowsFork(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, t.ssh.program(), append(append([]string{}, t.ssh.args...), "-G", "--", t.host)...).Output()
	return err == nil && bytes.Contains(bytes.ToLower(out), []byte("\nforkafterauthentication "))
}

// once runs ssh until it ends, ctx ends, or it is kicked.
func (t *tunnel) once(ctx context.Context) (lasted time.Duration, kicked bool, err error) {
	// The user's settings for the host can have changed since the last time.
	cmd := exec.Command(t.ssh.program(), t.arguments(ctx)...)
	if ctx.Err() != nil {
		return 0, false, ctx.Err()
	}
	_ = os.Remove(t.local)
	said := &tunnelWords{login: make(chan struct{})}
	cmd.Stderr, cmd.Env = said, t.ssh.env()
	t.mu.Lock()
	t.words = said
	t.mu.Unlock()
	sshm.ProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return 0, false, fmt.Errorf("ssh could not be started: %w", err)
	}
	pid := cmd.Process.Pid
	t.started(pid, strings.Join(cmd.Args, " "))
	defer t.ended(pid)
	done := make(chan struct{})
	code := -1
	go func() {
		_ = cmd.Wait()
		code = cmd.ProcessState.ExitCode()
		close(done)
	}()
	var upAt time.Time
	over := func() (time.Duration, bool, error) {
		sshm.StopLeft(pid) // a jump host's ssh may still be there
		if !upAt.IsZero() {
			lasted = time.Since(upAt)
		}
		return lasted, false, &sshError{code, said.String()}
	}

	login := time.NewTimer(tunnelLogin)
	defer login.Stop()
	select {
	case <-done:
		return over()
	case <-ctx.Done():
		sshm.StopGroup(cmd, done)
		return 0, false, ctx.Err()
	case <-t.kicks:
		sshm.StopGroup(cmd, done)
		return 0, true, nil
	case <-login.C:
		sshm.StopGroup(cmd, done)
		return 0, false, context.DeadlineExceeded
	case <-said.login:
	}
	for end := time.Now().Add(tunnelSocket); ; {
		if _, err := os.Lstat(t.local); err == nil {
			break
		}
		if time.Now().After(end) {
			sshm.StopGroup(cmd, done)
			return 0, false, &sshError{-1, said.String()}
		}
		select {
		case <-done:
			return over()
		case <-ctx.Done():
			sshm.StopGroup(cmd, done)
			return 0, false, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	upAt = time.Now()
	t.log.Info("docker: connected to the server")
	t.set(true, nil)
	select {
	case <-done:
		return over()
	case <-ctx.Done():
		sshm.StopGroup(cmd, done)
		return time.Since(upAt), false, ctx.Err()
	case <-t.kicks:
		sshm.StopGroup(cmd, done)
		return time.Since(upAt), true, nil
	}
}

// tunnelWords is what ssh says: it notices the login, and keeps the end.
type tunnelWords struct {
	login chan struct{}

	mu   sync.Mutex
	in   bool
	part []byte
	tail []string
}

func (w *tunnelWords) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.part = append(w.part, p...)
	for {
		i := bytes.IndexByte(w.part, '\n')
		if i < 0 {
			if len(w.part) > 8<<10 {
				w.part = nil
			}
			return len(p), nil
		}
		line := strings.TrimSpace(string(w.part[:i]))
		w.part = w.part[i+1:]
		if strings.HasPrefix(line, "Authenticated to ") {
			if !w.in {
				w.in = true
				close(w.login)
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "debug") || strings.HasPrefix(line, "Authenticated using") {
			continue
		}
		if w.tail = append(w.tail, line); len(w.tail) > 20 {
			w.tail = w.tail[1:]
		}
	}
}

func (w *tunnelWords) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(append(append([]string{}, w.tail...), strings.TrimSpace(string(w.part))), "\n")
}
