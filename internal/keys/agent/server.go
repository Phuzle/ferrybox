package agent

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	sshagent "golang.org/x/crypto/ssh/agent"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// SocketName is the agent socket's name in the workspace.
const SocketName = "agent.sock"

// Server serves an Agent on a unix socket.
type Server struct {
	agent *Agent
	ln    net.Listener
	path  string
	log   *slog.Logger

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// MaxConns caps open agent connections; more are closed at once. ssh keeps
// one open per session at most, so this is far above normal use.
const MaxConns = 128

// IdleTimeout closes a connection that sends no request for this long (a
// var for tests).
var IdleTimeout = 10 * time.Minute

// idleConn sets a read deadline before every read, so a client that stops
// talking does not hold a connection (and Close) forever.
type idleConn struct{ net.Conn }

func (c idleConn) Read(p []byte) (int, error) {
	c.SetReadDeadline(time.Now().Add(IdleTimeout))
	return c.Conn.Read(p)
}

// Listen creates the socket at path (0600) and returns a Server ready to
// Serve. The folder holding path must be private (fsperm: yours, no access
// for others), so nobody else can reach the socket in the moment before it
// is chmodded. A socket left at path by an agent that did not exit cleanly
// is replaced; any other file there is an error. The caller must make sure
// no other agent uses path (the daemon holds the workspace lock).
func Listen(path string, a *Agent) (*Server, error) {
	if err := fsperm.Check(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("agent: socket folder: %w", err)
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("agent: %s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("agent: %w", err)
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("agent: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("agent: %w", err)
	}
	return &Server{agent: a, ln: ln, path: path, log: a.log, conns: map[net.Conn]struct{}{}}, nil
}

// Path is the socket's path.
func (s *Server) Path() string { return s.path }

// Serve accepts connections until Close, serving each in its own goroutine.
// It returns nil after Close.
func (s *Server) Serve() error {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return fmt.Errorf("agent: accept: %w", err)
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			c.Close()
			return nil
		}
		if len(s.conns) >= MaxConns {
			s.mu.Unlock()
			s.log.Warn("agent: too many connections; closing a new one", "max", MaxConns)
			c.Close()
			continue
		}
		s.conns[c] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.handle(c)
	}
}

func (s *Server) handle(c net.Conn) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		c.Close()
	}()
	// ServeAgent returns io.EOF when the client hangs up.
	if err := sshagent.ServeAgent(s.agent, idleConn{c}); err != nil && !isClosed(err) {
		s.log.Debug("agent: connection ended", "err", err)
	}
}

func isClosed(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF)
}

// Close stops accepting, cancels pending confirmations, closes open
// connections and waits for their handlers. Closing the listener removes the
// socket; nothing else is removed later, so a slow Close cannot delete the
// socket of a daemon started after it. It is safe to call more than once.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.agent.Stop()
	err := s.ln.Close() // unlinks the socket
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return err
}

// Start listens on path and serves a in the background until Close. An
// accept error after start is logged; the daemon keeps running without the
// agent rather than stopping.
func Start(path string, a *Agent) (*Server, error) {
	srv, err := Listen(path, a)
	if err != nil {
		return nil, err
	}
	go func() {
		if err := srv.Serve(); err != nil {
			srv.log.Error("agent stopped", "socket", path, "err", err)
		}
	}()
	srv.log.Info("agent listening", "socket", path)
	return srv, nil
}
