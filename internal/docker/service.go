package docker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// Service is the daemon service that watches Docker. It only reads, but for
// Reconnect.
type Service struct {
	// Changed, when set, hears when Docker's health changes. It is called
	// from the goroutine that watches: do not wait in it.
	Changed func(old, new Status)
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	sys *system // nil: this computer
	// server is the one that Docker runs on; nil: this computer.
	server *server
	store  *store
	log    *slog.Logger

	// turned and asked wake the collector: Docker's health changed, and the
	// list may have.
	turned, asked chan struct{}
	// hurry has a round made now: somebody looks at a server again.
	hurry chan struct{}
	// looks has Docker's health asked at once.
	looks chan struct{}

	rounds []func(Snapshot)
	heard  []func(Event)

	repairing sync.Mutex // held while the connection is repaired
	// reconnect repairs the connection to the virtual machine in a folder;
	// nil: for real.
	reconnect func(ctx context.Context, lima string) (Reconnected, error)

	mu     sync.Mutex // guards the rest
	status Status
	place  place
	client *Client // nil unless Docker is healthy
	epoch  int     // counts the times that Docker became healthy, or ceased to be
	about  Machine // what Docker says of its machine
	root   string  // Docker's folder on it
	counts cpuCount
	boxes  map[string]*box // by ID
	listAt time.Time
	// stale are the containers to read again, and dirty those of them to
	// inspect; dirtyAll is both for all of them.
	stale, dirty map[string]bool
	dirtyAll     bool
	following    int // how many streams of events are open: one, or none
	// peaks are the most memory in 30 days, by name.
	peaks map[string]int64
	own   own
	// summed is the last minute whose sum is in the history (serverMachine).
	summed int64
	sumAt  time.Time       // when a server's sum last had all of them
	kept   map[string]bool // what the user said about protection (rules_protect.go)
}

var (
	_ daemon.Service = (*Service)(nil)
	_ daemon.Router  = (*Service)(nil)

	errOff = errors.New("docker is not being watched: ferrybox is stopping")
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "docker" }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) init(st *store, log *slog.Logger) {
	if s.sys == nil {
		s.sys = thisSystem()
	}
	s.store, s.log = st, log
	s.turned, s.asked, s.looks = make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
	s.status = Status{Health: Checking, Kind: KindLocal, Since: s.now().UTC()}
	if s.server != nil {
		s.status.Kind, s.status.Provider, s.status.Socket = KindServer, ProviderServer, s.server.tunnel.local
	}
	s.hurry = make(chan struct{}, 1)
	s.boxes, s.peaks = map[string]*box{}, map[string]int64{}
	s.stale, s.dirty = map[string]bool{}, map[string]bool{}
}

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if h.DB() == nil {
		return nil, errors.New("docker: no database")
	}
	s.init(newStore(h.DB().DB, s.now), h.Logger().With("service", s.Name()))
	bg, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	wg.Go(func() { s.watch(bg) })
	wg.Go(func() { s.collect(bg) })
	wg.Go(func() { s.keep(bg) })
	return func(ctx context.Context) error {
		cancel()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
		if s.client != nil {
			s.client.Close()
		}
		s.client = nil
		s.mu.Unlock()
		return s.store.flush(ctx, true)
	}, nil
}

// watch looks at Docker's health for as long as ctx lasts.
func (s *Service) watch(ctx context.Context) {
	m := &monitor{sys: s.sys, now: s.now, health: Checking}
	look, pause := m.look, func() time.Duration {
		if m.health == Absent {
			return absentEvery
		}
		return pingEvery
	}
	if s.server != nil {
		m := &serverMonitor{sv: s.server, now: s.now, health: Checking}
		look, pause = m.look, m.every
	}
	for {
		if v, ok := look(ctx); ok {
			s.apply(v)
		}
		every := pause()
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		case <-s.looks:
		}
	}
}

// apply takes over what a look found.
func (s *Service) apply(v verdict) {
	now := s.now().UTC()
	s.mu.Lock()
	old := s.status
	moved := v.client != s.client
	if v.place.socket != s.place.socket {
		s.status.Machine, s.status.At, s.status.Version = nil, time.Time{}, ""
		s.boxes, s.listAt = map[string]*box{}, time.Time{} // another Docker's
	}
	s.place, s.client = v.place, v.client
	s.status.Health, s.status.Why, s.status.Evidence = v.health, v.why, v.evidence
	s.status.Socket, s.status.Provider, s.status.Profile = v.place.socket, v.place.provider, v.place.profile
	turned := old.Health != v.health
	if turned {
		s.status.Since = now
	}
	if moved {
		s.epoch++
	}
	is := s.status
	s.mu.Unlock()
	if v.inside != nil {
		s.fromInside(v.inside, now)
	}
	if moved {
		wake(s.turned)
	}
	if !turned {
		return
	}
	args := []any{"from", old.Health, "to", is.Health}
	if is.Socket != "" {
		args = append(args, "socket", is.Socket)
	}
	for _, c := range is.Evidence {
		args = append(args, c.Name, c.Detail)
	}
	switch is.Health {
	case Healthy, Absent, Stopped:
		s.log.Info("docker: "+string(is.Health), args...)
	default:
		s.log.Warn("docker: "+is.Why, args...)
	}
	if s.Changed != nil {
		s.Changed(old, is)
	}
}

// keep writes the history, once a minute.
func (s *Service) keep(ctx context.Context) {
	s.mu.Lock()
	s.own.measure(s.now())
	s.mu.Unlock()
	hour := int64(0)
	told := false
	for {
		if h := s.now().Unix() / 3600; h != hour {
			if s.readPeaks(ctx) == nil {
				hour = h
			}
		}
		// A few seconds into the minute, when its last round is over.
		now := s.now()
		select {
		case <-ctx.Done():
			return
		case <-time.After(now.Truncate(time.Minute).Add(time.Minute + 3*time.Second).Sub(now)):
		}
		s.mu.Lock()
		s.own.measure(s.now())
		s.mu.Unlock()
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.store.flush(wctx, false)
		cancel()
		if err != nil && ctx.Err() == nil && !told {
			s.log.Warn("docker: the usage history is not saved", "err", err)
		}
		told = err != nil
	}
}

// readPeaks reads the most memory of each container again, as old peaks drop
// out of the 30 days.
func (s *Service) readPeaks(ctx context.Context) error {
	peaks, err := s.store.peaks(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peaks = peaks
	return nil
}

// host is the server that Docker runs on, "" for this computer.
func (s *Service) host() string {
	if s.server == nil {
		return ""
	}
	return s.server.host
}

// Socket is where Docker is reached from here now, "" when that is not known.
// For a server it is the near end of the ssh connection.
func (s *Service) Socket() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.Socket
}

// usable is the client while Docker is healthy, and which time that is.
func (s *Service) usable() (*Client, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client, s.epoch
}

func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default: // it is on its way already
	}
}

func (s *Service) ask() { wake(s.asked) }

// Client is what to talk to Docker with, and how Docker is. The client is nil
// when Docker cannot be used now; Status says why. Do not close it.
func (s *Service) Client() (*Client, Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client, s.statusLocked()
}

// Refresh has every container read again soon, setup and all, for a change
// that Docker's events may not tell. It does not wait for it.
func (s *Service) Refresh() {
	s.mu.Lock()
	s.dirtyAll = true
	s.mu.Unlock()
	if s.asked != nil {
		s.ask()
	}
}

// Routes implements daemon.Router.
func (s *Service) Routes() []api.Route { return s.engineRoutes() }
