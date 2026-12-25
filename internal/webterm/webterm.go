// Package webterm is the terminal in the dashboard: ssh sessions that the
// daemon runs and a browser shows.
//
// A shell on every server is the most a dashboard session can give, so a
// session alone is not enough:
//   - a terminal only ever runs `ferrybox ssh -- <host>`, for a host that the
//     ssh config names;
//   - the dashboard password, typed again, unlocks terminals for that one
//     browser session, until UnlockIdle after the last key and at most
//     UnlockMax. While they are locked, nothing goes in or out;
//   - they work only on the computer that ferrybox runs on (fromHere);
//   - a terminal belongs to the session that opened it and ends with it.
//
// What is typed and shown is never logged or stored: the last bufferSize
// bytes of output are in memory until the terminal is closed.
package webterm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/web"
)

const (
	// UnlockIdle is how long terminals stay unlocked after the last key.
	UnlockIdle = 15 * time.Minute
	// UnlockMax is when the password is asked again whatever happens.
	UnlockMax = 8 * time.Hour
	// AbandonAfter ends the terminals of a session that no page asks about
	// any more. An open page asks every minute.
	AbandonAfter = time.Hour
	// MaxRunning bounds the terminals of all sessions together.
	MaxRunning = 8

	// maxKept bounds one session's terminals, with those that ended.
	maxKept = 16
)

// checkEvery is how often the service looks for sessions that ended.
var checkEvery = 5 * time.Second

var (
	errLocked   = errors.New("terminals are locked: type your dashboard password")
	errEnded    = errors.New("this terminal has ended")
	errNotFound = errors.New("no such terminal")
	errTooMany  = fmt.Errorf("%d terminals are open already: close one first", MaxRunning)
	errStopping = errors.New("ferrybox is stopping")
)

// Command is what a terminal runs.
type Command struct {
	Argv []string
	Env  []string
}

// Service is the daemon service.
type Service struct {
	// HasHost says whether the ssh config names host.
	HasHost func(host string) (bool, error)
	// SSH is the command that logs in to host, one that HasHost knows.
	SSH func(ws daemon.Workspace, host string) (Command, error)
	// History gets a line when a terminal opens and when it closes.
	History history.Recorder
	// Now is the clock for the lock; tests set it.
	Now func() time.Time

	log     *slog.Logger
	ws      daemon.Workspace
	closing <-chan struct{}

	mu       sync.Mutex
	sessions map[string]*session
	running  int // terminals that run or are about to
	stopped  bool
	ends     sync.WaitGroup // one for each running terminal
}

// session is what one browser session has here.
type session struct {
	ref web.SessionRef
	// unlocked is when the password was typed, used the last key after it.
	// Both are zero while locked.
	unlocked, used time.Time
	seen           time.Time // the last request
	terms          []*terminal
}

// Name implements daemon.Service.
func (s *Service) Name() string { return "terminals" }

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if s.Now == nil {
		s.Now = time.Now
	}
	s.ws, s.log = h.Workspace(), h.Logger().With("service", s.Name())
	s.closing = make(<-chan struct{})
	if c, ok := h.(interface{ Closing() <-chan struct{} }); ok {
		s.closing = c.Closing()
	}
	s.mu.Lock()
	s.sessions, s.stopped = map[string]*session{}, false
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(checkEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.check(ctx)
			}
		}
	}()
	return func(ctx context.Context) error {
		cancel()
		<-done
		s.mu.Lock()
		s.stopped = true
		for id := range s.sessions {
			s.drop(id)
		}
		s.mu.Unlock()
		ended := make(chan struct{})
		go func() { s.ends.Wait(); close(ended) }()
		select {
		case <-ended:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("terminals: %w", ctx.Err())
		}
	}, nil
}

// Busy implements selfupdate.Busy: a restart would cut these off.
func (s *Service) Busy() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, b := range s.sessions {
		for _, t := range b.terms {
			if !t.hasEnded() {
				out = append(out, "a terminal to "+t.host)
			}
		}
	}
	slices.Sort(out)
	return out
}

// check ends the terminals of sessions that are over (signed out, a new
// password, too old) or that no page has asked about for AbandonAfter, and
// forgets sessions that have nothing left here.
func (s *Service) check(ctx context.Context) {
	s.mu.Lock()
	refs := make([]web.SessionRef, 0, len(s.sessions))
	for _, b := range s.sessions {
		refs = append(refs, b.ref)
	}
	s.mu.Unlock()
	for _, ref := range refs {
		// Not while holding mu: the database can be busy.
		live, err := ref.Live(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("terminals: checking a dashboard session", "err", err)
			}
			live = true // asked again in a moment; each request checks for itself
		}
		s.mu.Lock()
		if b := s.sessions[ref.ID]; b != nil {
			s.relock(b)
			// seen has Go's monotonic clock, which on macOS stands still
			// while the computer sleeps: an hour asleep abandons nothing.
			if !live || s.Now().Sub(b.seen) > AbandonAfter || (len(b.terms) == 0 && b.unlocked.IsZero()) {
				s.drop(ref.ID)
			}
		}
		s.mu.Unlock()
	}
}

// drop ends what a session has and forgets it. Callers hold mu.
func (s *Service) drop(id string) {
	b := s.sessions[id]
	delete(s.sessions, id)
	for _, t := range b.terms {
		t.forget()
	}
}

// of is ref's session, seen now. Callers hold mu.
func (s *Service) of(ref web.SessionRef) *session {
	b := s.sessions[ref.ID]
	if b == nil {
		b = &session{ref: ref}
		s.sessions[ref.ID] = b
	}
	b.seen = s.Now()
	s.relock(b)
	return b
}

// until is when b locks, zero while it is locked. Callers hold mu.
func (b *session) until() time.Time {
	if b.unlocked.IsZero() {
		return time.Time{}
	}
	idle, most := b.used.Add(UnlockIdle), b.unlocked.Add(UnlockMax)
	if most.Before(idle) {
		return most
	}
	return idle
}

// relock locks b when its time is over. Callers hold mu.
func (s *Service) relock(b *session) {
	until := b.until()
	if until.IsZero() {
		return
	}
	// By the wall clock too: the monotonic one stands still while a Mac
	// sleeps, and a lid closed for the night must lock the terminals.
	now := s.Now()
	if !now.Before(until) || !now.Round(0).Before(until.Round(0)) {
		b.lock()
	}
}

func (b *session) lock() {
	b.unlocked, b.used = time.Time{}, time.Time{}
	for _, t := range b.terms {
		t.wake()
	}
}

// unlock is after ref's browser gave the password.
func (s *Service) unlock(ref web.SessionRef) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return time.Time{}, errStopping
	}
	b := s.of(ref)
	b.unlocked = s.Now()
	b.used = b.unlocked
	return b.until(), nil
}

func (s *Service) lock(ref web.SessionRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.sessions[ref.ID]; b != nil {
		b.lock()
	}
}

// list is ref's terminals, oldest first, and when they lock.
func (s *Service) list(ref web.SessionRef) ([]Terminal, *time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Terminal{}
	if s.stopped {
		return out, nil
	}
	b := s.of(ref)
	for _, t := range b.terms {
		out = append(out, t.info())
	}
	if until := b.until(); !until.IsZero() {
		return out, &until
	}
	return out, nil
}

// use finds ref's terminal id for a request that shows or types something:
// only while unlocked. key says that a key was pressed.
func (s *Service) use(ref web.SessionRef, id string, key bool) (*terminal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil, errStopping
	}
	b := s.of(ref)
	i := slices.IndexFunc(b.terms, func(t *terminal) bool { return t.id == id })
	if i < 0 {
		return nil, errNotFound
	}
	if b.unlocked.IsZero() {
		return nil, errLocked
	}
	if key {
		b.used = s.Now()
	}
	return b.terms[i], nil
}

// open starts a terminal for ref.
func (s *Service) open(ref web.SessionRef, host string, size winsize) (Terminal, error) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return Terminal{}, errStopping
	}
	if s.of(ref).unlocked.IsZero() {
		s.mu.Unlock()
		return Terminal{}, errLocked
	}
	if s.running >= MaxRunning {
		s.mu.Unlock()
		return Terminal{}, errTooMany
	}
	s.running++
	s.ends.Add(1)
	s.mu.Unlock()

	t, err := s.start(host, size)
	if err != nil {
		s.mu.Lock()
		s.running--
		s.mu.Unlock()
		s.ends.Done()
		return Terminal{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// The session can have ended meanwhile, or been locked.
	b := s.sessions[ref.ID]
	if b == nil || s.stopped {
		t.forget()
		return Terminal{}, errLocked
	}
	if !b.unlocked.IsZero() {
		b.used = s.Now()
	}
	b.terms = append(b.terms, t)
	if len(b.terms) > maxKept {
		// One is there: MaxRunning is less.
		i := slices.IndexFunc(b.terms, (*terminal).hasEnded)
		b.terms[i].forget()
		b.terms = slices.Delete(b.terms, i, i+1)
	}
	return t.info(), nil
}

// start runs ssh. The caller has counted it in running and ends.
func (s *Service) start(host string, size winsize) (*terminal, error) {
	cmd, err := s.SSH(s.ws, host)
	if err != nil {
		return nil, err
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	t, err := startTerminal(hex.EncodeToString(id), host, cmd, size, s.Now)
	if err != nil {
		return nil, fmt.Errorf("starting ssh: %w", err)
	}
	s.log.Info("opened a terminal in the dashboard", "host", host)
	s.record(host, "Opened a terminal", "")
	go func() {
		defer s.ends.Done()
		<-t.over
		s.mu.Lock()
		s.running--
		s.mu.Unlock()
		took := s.Now().Sub(t.started)
		s.log.Info("a terminal in the dashboard ended", "host", host, "after", took.Round(time.Second).String())
		s.record(host, "Closed a terminal", "after "+length(took))
	}()
	return t, nil
}

func (s *Service) record(host, text, detail string) {
	if s.History != nil {
		s.History.Record(history.Event{Kind: history.Host, Object: host, Result: history.Info, Text: text, Detail: detail, Link: hostLink(host)})
	}
}

// close ends ref's terminal id and forgets it.
func (s *Service) close(ref web.SessionRef, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.sessions[ref.ID]
	if b == nil {
		return errNotFound
	}
	b.seen = s.Now()
	i := slices.IndexFunc(b.terms, func(t *terminal) bool { return t.id == id })
	if i < 0 {
		return errNotFound
	}
	b.terms[i].forget()
	b.terms = slices.Delete(b.terms, i, i+1)
	return nil
}

var _ interface {
	daemon.Service
	daemon.Router
} = (*Service)(nil)

// length is how long a terminal was open: "40 s", "12 min", "2 h 5 min".
func length(d time.Duration) string {
	switch m := int(d.Round(time.Minute) / time.Minute); {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d/time.Second))
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	default:
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
}

func hostLink(host string) string { return "/ssh/hosts/" + url.PathEscape(host) }
