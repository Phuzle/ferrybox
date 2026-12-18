package sshm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

// Forward states, as ForwardStatus.State shows them.
const (
	StateOff        = "off"         // switched off
	StateStarting   = "starting"    // ssh is running, not yet logged in
	StateConnected  = "connected"   // logged in; the forward is up
	StateRetrying   = "retrying"    // ssh ended; waiting to start it again
	StatePortInUse  = "port-in-use" // another program has the local port; checked again with backoff
	StateNotRunning = "not-running" // the daemon is not running (CLI only)
)

// ForwardStatus is a saved forward and how it is doing.
type ForwardStatus struct {
	Forward
	State string `json:"state"`
	// Since is when it connected (RFC 3339), while connected.
	Since string `json:"since,omitempty"`
	// Retries counts the failed starts since the last connection that
	// lasted (Forwards.StableAfter).
	Retries int `json:"retries"`
	// LastError is why ssh last ended or could not start.
	LastError   string `json:"lastError,omitempty"`
	LastErrorAt string `json:"lastErrorAt,omitempty"`
	// NextTry is when it starts again, while retrying.
	NextTry string `json:"nextTry,omitempty"`
}

// Forwards is the daemon service that runs every enabled saved forward as a
// supervised `ssh -N -o ExitOnForwardFailure=yes` child: started again with
// backoff when it ends, and at once when the network changes.
type Forwards struct {
	// SSH is the ssh program; "" means "ssh" on PATH.
	SSH string
	// Args go before ferrybox's own (tests pass -F <config>).
	Args []string
	// Backoff between attempts: MinBackoff doubling to MaxBackoff, with
	// jitter. Defaults 1 s and 2 min.
	MinBackoff, MaxBackoff time.Duration
	// StableAfter is how long a connection must last for the backoff and
	// Retries to reset. Default 1 min.
	StableAfter time.Duration
	// ConnectGrace: an ssh that is still running this long after it started
	// counts as connected even if it never logged "Authenticated to" (an
	// older ssh). Default 15 s.
	ConnectGrace time.Duration
	// NetInterval is how often the network interfaces are compared.
	// Default 5 s.
	NetInterval time.Duration
	// Network returns a value that changes when the network does; nil means
	// the up, non-loopback interfaces and their addresses.
	Network func() string
	// PortFree reports whether a local forward's port can be bound; nil
	// means a real listen check.
	PortFree func(f Forward) error

	mu      sync.Mutex
	store   *ForwardStore
	log     *slog.Logger
	ctx     context.Context
	runners map[int64]*runner
	wg      sync.WaitGroup
}

var _ daemon.Service = (*Forwards)(nil)

// Name implements daemon.Service.
func (s *Forwards) Name() string { return "forwards" }

func (s *Forwards) defaults() {
	if s.SSH == "" {
		s.SSH = "ssh"
	}
	if s.MinBackoff <= 0 {
		s.MinBackoff = time.Second
	}
	if s.MaxBackoff <= 0 {
		s.MaxBackoff = 2 * time.Minute
	}
	if s.StableAfter <= 0 {
		s.StableAfter = time.Minute
	}
	if s.ConnectGrace <= 0 {
		s.ConnectGrace = 15 * time.Second
	}
	if s.NetInterval <= 0 {
		s.NetInterval = 5 * time.Second
	}
	if s.Network == nil {
		s.Network = networkState
	}
	if s.PortFree == nil {
		s.PortFree = portFree
	}
}

// Start implements daemon.Service: it starts the enabled forwards and
// watches the network.
func (s *Forwards) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.defaults()
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.store = NewForwardStore(h.DB().DB)
	s.log = h.Logger().With("service", s.Name())
	s.ctx = ctx
	s.runners = map[int64]*runner{}
	s.mu.Unlock()
	if err := s.Reload(ctx); err != nil {
		cancel()
		return nil, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.watchNetwork(ctx)
	}()
	return func(stopCtx context.Context) error {
		cancel()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}, nil
}

// started returns the store once Start has run.
func (s *Forwards) started() (*ForwardStore, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store, s.store != nil && s.ctx.Err() == nil
}

// Reload makes the running forwards match the saved ones: it starts the
// enabled ones that are not running and stops the rest.
func (s *Forwards) Reload(ctx context.Context) error {
	st, ok := s.started()
	if !ok {
		return errors.New("forwards: not running")
	}
	saved, err := st.List(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	want := map[int64]Forward{}
	for _, f := range saved {
		if f.Enabled {
			want[f.ID] = f
		}
	}
	stopped := map[int64]*runner{}
	for id, r := range s.runners {
		if f, ok := want[id]; !ok || !sameForward(f, r.f) {
			r.stop()
			delete(s.runners, id)
			stopped[id] = r
		}
	}
	for id, f := range want {
		if s.runners[id] == nil {
			r := newRunner(f)
			if old := stopped[id]; old != nil {
				r.prev = old.done // let the old ssh free the port first
			}
			s.runners[id] = r
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				r.loop(s.ctx, s)
			}()
		}
	}
	return nil
}

func sameForward(a, b Forward) bool {
	a.Enabled, b.Enabled, a.Created, b.Created = true, true, "", ""
	return a == b
}

// Status returns every saved forward with its state.
func (s *Forwards) Status(ctx context.Context) ([]ForwardStatus, error) {
	st, ok := s.started()
	if !ok {
		return nil, errors.New("forwards: not running")
	}
	saved, err := st.List(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ForwardStatus, len(saved))
	for i, f := range saved {
		out[i] = ForwardStatus{Forward: f, State: StateOff}
		if r := s.runners[f.ID]; r != nil && f.Enabled {
			out[i] = r.status()
			out[i].Forward = f
		}
	}
	return out, nil
}

// watchNetwork restarts every forward when the network changes (a new
// Wi-Fi, a VPN, waking up), instead of waiting for ssh's keep-alives to
// notice the old connection is dead.
func (s *Forwards) watchNetwork(ctx context.Context) {
	last := s.Network()
	t := time.NewTicker(s.NetInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := s.Network()
		if now == last {
			continue
		}
		last = now
		s.log.Info("network changed; restarting forwards")
		s.mu.Lock()
		for _, r := range s.runners {
			r.kick()
		}
		s.mu.Unlock()
	}
}

// networkState lists the up, non-loopback interfaces and their addresses.
func networkState() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return "error: " + err.Error()
	}
	var parts []string
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		var as []string
		for _, a := range addrs {
			as = append(as, a.String())
		}
		if len(as) == 0 {
			continue
		}
		slices.Sort(as)
		parts = append(parts, i.Name+"="+strings.Join(as, ","))
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

// portFree checks that a local forward's port can be bound, by binding it
// for a moment.
func portFree(f Forward) error {
	if !f.Local() {
		return nil
	}
	for _, addr := range f.listenAddrs() {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			if errors.Is(err, syscall.EADDRNOTAVAIL) || strings.Contains(err.Error(), "cannot assign requested address") {
				continue // no such address here (e.g. no IPv6 loopback)
			}
			if errors.Is(err, syscall.EADDRINUSE) {
				return fmt.Errorf("%s is in use by another program", addr)
			}
			return err
		}
		ln.Close()
	}
	return nil
}

// runner supervises one forward.
type runner struct {
	f      Forward
	cancel context.CancelFunc
	ctx    context.Context
	kickc  chan struct{}
	done   chan struct{} // closed when loop returns
	prev   chan struct{} // the previous runner of this forward, if any

	mu sync.Mutex
	st ForwardStatus
}

func newRunner(f Forward) *runner {
	return &runner{f: f, kickc: make(chan struct{}, 1), done: make(chan struct{}), st: ForwardStatus{Forward: f, State: StateStarting}}
}

func (r *runner) status() ForwardStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

func (r *runner) set(fn func(st *ForwardStatus)) {
	r.mu.Lock()
	fn(&r.st)
	r.mu.Unlock()
}

func (r *runner) stop() {
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// kick ends the current ssh (or the wait) so the forward starts again now.
func (r *runner) kick() {
	select {
	case r.kickc <- struct{}{}:
	default:
	}
}

func (r *runner) loop(parent context.Context, s *Forwards) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	r.ctx, r.cancel = ctx, cancel
	r.mu.Unlock()
	defer cancel()
	defer close(r.done)
	if r.prev != nil {
		select {
		case <-r.prev:
		case <-ctx.Done():
			return
		}
	}
	log := s.log.With("forward", r.f.ID, "host", r.f.Host, "spec", r.f.String())
	backoff := s.MinBackoff
	for ctx.Err() == nil {
		var err error
		state := StateRetrying
		connectedFor := time.Duration(0)
		kicked := false
		if perr := s.PortFree(r.f); perr != nil {
			err, state = perr, StatePortInUse
		} else {
			r.set(func(st *ForwardStatus) { st.State, st.NextTry, st.Since = StateStarting, "", "" })
			connectedFor, kicked, err = r.runOnce(ctx, s, log)
		}
		if ctx.Err() != nil {
			return
		}
		if connectedFor >= s.StableAfter || kicked {
			backoff = s.MinBackoff
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		if kicked {
			wait = 0
		}
		now := time.Now()
		r.set(func(st *ForwardStatus) {
			if connectedFor >= s.StableAfter {
				st.Retries = 0
			}
			if !kicked {
				st.Retries++
			}
			st.State, st.Since = state, ""
			st.LastError, st.LastErrorAt = err.Error(), now.UTC().Format(time.RFC3339)
			st.NextTry = now.Add(wait).UTC().Format(time.RFC3339)
		})
		if !kicked {
			log.Warn("forward stopped", "err", err, "retry_in", wait.Round(time.Millisecond))
		}
		select {
		case <-ctx.Done():
			return
		case <-r.kickc:
			backoff = s.MinBackoff
		case <-time.After(wait):
			backoff = min(backoff*2, s.MaxBackoff)
		}
	}
}

// sshArgs are the arguments of the ssh that runs f.
func (s *Forwards) sshArgs(f Forward) []string {
	args := append([]string(nil), s.Args...)
	return append(args,
		"-N", "-T",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "BatchMode=yes", // never wait on a prompt nobody sees
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ConnectTimeout=20",
		"-o", "ControlMaster=no", "-o", "ControlPath=none", // its own connection, not a shared master
		"-o", "PermitLocalCommand=no",
		"-o", "LogLevel=VERBOSE", // for "Authenticated to …"
		"-"+f.Kind, f.Spec(),
		"--", f.Host,
	)
}

// runOnce runs ssh until it ends, ctx ends or the runner is kicked. It
// returns how long it was connected and why it ended.
func (r *runner) runOnce(ctx context.Context, s *Forwards, log *slog.Logger) (connected time.Duration, kicked bool, err error) {
	cmd := exec.Command(s.SSH, s.sshArgs(r.f)...)
	setProcessGroup(cmd)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return 0, false, err
	}
	if err := cmd.Start(); err != nil {
		return 0, false, fmt.Errorf("starting ssh: %w", err)
	}
	log.Debug("ssh started", "pid", cmd.Process.Pid)

	var mu sync.Mutex
	var connectedAt time.Time
	markConnected := func() {
		mu.Lock()
		defer mu.Unlock()
		if !connectedAt.IsZero() {
			return
		}
		connectedAt = time.Now()
		r.set(func(st *ForwardStatus) {
			st.State, st.Since, st.NextTry = StateConnected, connectedAt.UTC().Format(time.RFC3339), ""
		})
		log.Info("forward connected")
	}
	lines := make(chan []string, 1)
	go func() {
		var tail []string
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			l := strings.TrimSpace(sc.Text())
			switch {
			case strings.HasPrefix(l, "Authenticated to "):
				markConnected()
			case l == "" || strings.HasPrefix(l, "debug") || strings.HasPrefix(l, "Authenticated using"):
			default:
				tail = append(tail, l)
				if len(tail) > 4 {
					tail = tail[1:]
				}
			}
		}
		lines <- tail
	}()
	waitc := make(chan error, 1)
	go func() {
		tail := <-lines // read stderr to the end before Wait closes it
		werr := cmd.Wait()
		if werr != nil && len(tail) > 0 {
			werr = fmt.Errorf("%w: %s", werr, strings.Join(tail, "; "))
		} else if werr == nil {
			werr = errors.New("ssh exited")
			if len(tail) > 0 {
				werr = fmt.Errorf("ssh exited: %s", strings.Join(tail, "; "))
			}
		}
		waitc <- werr
	}()
	grace := time.NewTimer(s.ConnectGrace)
	defer grace.Stop()
	for {
		select {
		case err = <-waitc:
		case <-grace.C:
			markConnected()
			continue
		case <-ctx.Done():
			killProcessGroup(cmd)
			<-waitc
			return 0, false, ctx.Err()
		case <-r.kickc:
			killProcessGroup(cmd)
			<-waitc
			kicked = true
			err = errors.New("restarted: the network changed")
		}
		break
	}
	mu.Lock()
	if !connectedAt.IsZero() {
		connected = time.Since(connectedAt)
	}
	mu.Unlock()
	return connected, kicked, err
}
