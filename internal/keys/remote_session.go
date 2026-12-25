package keys

import (
	"context"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// maxSessionStderr is how much of ssh's messages a Session keeps: the end.
const maxSessionStderr = 8 << 10

// Session is one ssh login that runs one script with its input and output
// open. The caller reads Out to its end or calls Close; what comes out of it
// is the server's word and has no limit here.
type Session struct {
	In  io.WriteCloser
	Out io.Reader

	r      Remote
	ctx    context.Context
	host   string
	cancel context.CancelFunc
	stderr tail
	ended  chan struct{}
	err    error // read it after ended
}

// Open logs in to host and runs script there (POSIX sh, whatever the login
// shell). ssh is stopped when ctx ends.
func (r Remote) Open(ctx context.Context, host, script string) (*Session, error) {
	if err := checkDestination(host); err != nil {
		return nil, err
	}
	line, err := remotesh.Command(script)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{r: r, ctx: ctx, host: host, cancel: cancel, ended: make(chan struct{})}
	cmd := r.command(ctx, host, line)
	cmd.WaitDelay = 2 * time.Second // a ProxyCommand that outlives ssh
	out, w := io.Pipe()
	s.Out, cmd.Stdout, cmd.Stderr = out, w, &s.stderr
	if s.In, err = cmd.StdinPipe(); err != nil {
		cancel()
		return nil, err
	}
	wait, err := r.start(cmd)
	if err != nil {
		cancel()
		return nil, r.failure(ctx, host, "", err)
	}
	go func() {
		err := wait()
		if err == exec.ErrWaitDelay {
			err = nil
		}
		s.err = err
		close(s.ended)
		w.Close()
	}()
	return s, nil
}

// Close ends the login: the script's input ends, and ssh is stopped if it
// does not end by itself soon.
func (s *Session) Close() {
	s.In.Close()
	if out, ok := s.Out.(*io.PipeReader); ok {
		out.Close() // nobody reads any more: ssh must not wait for that
	}
	select {
	case <-s.ended:
	case <-time.After(2 * time.Second):
	}
	s.cancel()
	<-s.ended
}

// Failure says why the login ended, in the words of ssh. Call it once Out has
// ended.
func (s *Session) Failure() error {
	<-s.ended
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 10*time.Second)
	defer cancel()
	return s.r.failure(ctx, s.host, s.stderr.String(), s.err)
}

// tail keeps the end of what is written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p[max(0, len(p)-maxSessionStderr):]...)
	if n := len(t.b) - maxSessionStderr; n > 0 {
		t.b = append(t.b[:0], t.b[n:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
