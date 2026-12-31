// Package webterm is the terminal in the dashboard: ssh sessions that the
// daemon runs and a browser shows.
//
// A shell on every server is the most a dashboard session can give, so a
// session alone is not enough:
//   - a terminal only ever runs `ferrybox ssh -- <host>`, for a host that the
//     ssh config names;
//   - the dashboard password, typed again, unlocks terminals for that one
//     page, which gets a key that is not the session's cookie, until
//     UnlockIdle after the last key pressed and for UnlockMax at most. While
//     they are locked, nothing goes in or out;
//   - they work only on the computer that ferrybox runs on (fromHere);
//   - a terminal belongs to the session that opened it and ends with it.
//
// What is typed and shown is never logged or stored: the last bufferSize
// bytes of output are in memory until the terminal is closed.
package webterm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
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

	// maxUnlocks bounds the pages of one session that are unlocked at once.
	maxUnlocks = 16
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
	// SSHRemote is the command that logs in to host and runs remote there
	// with a terminal (OpenRemote: a shell in an app's container). nil:
	// OpenRemote answers 501.
	SSHRemote func(ws daemon.Workspace, host, remote string) (Command, error)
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
	ref     web.SessionRef
	unlocks map[[sha256.Size]byte]*unlock // by the hash of the page's key
	seen    time.Time                     // the last request
	terms   []*terminal
}

// unlock is one page's: from the password until it locks.
type unlock struct {
	at, used time.Time     // when the password was typed, and the last key
	over     chan struct{} // closed when it locks
}

// until is when u locks. Callers hold Service.mu.
func (u *unlock) until() time.Time {
	idle, most := u.used.Add(UnlockIdle), u.at.Add(UnlockMax)
	if most.Before(idle) {
		return most
	}
	return idle
}

// expired says whether u's time is over: by the wall clock too, as the
// monotonic one stands still while a Mac sleeps, and a lid closed for the
// night must lock the terminals. Callers hold Service.mu.
func (u *unlock) expired(now time.Time) bool {
	until := u.until()
	return !now.Before(until) || !now.Round(0).Before(until.Round(0))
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
			if !live || s.Now().Sub(b.seen) > AbandonAfter || (len(b.terms) == 0 && len(b.unlocks) == 0) {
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
	b.lock()
	for _, t := range b.terms {
		t.forget()
	}
}

// of is ref's session, seen now. Callers hold mu.
func (s *Service) of(ref web.SessionRef) *session {
	b := s.sessions[ref.ID]
	if b == nil {
		b = &session{ref: ref, unlocks: map[[sha256.Size]byte]*unlock{}}
		s.sessions[ref.ID] = b
	}
	b.seen = s.Now()
	s.relock(b)
	return b
}

// relock locks the pages whose time is over. Callers hold mu.
func (s *Service) relock(b *session) {
	now := s.Now()
	for k, u := range b.unlocks {
		if u.expired(now) {
			b.relock(k)
		}
	}
}

func (b *session) relock(k [sha256.Size]byte) {
	close(b.unlocks[k].over)
	delete(b.unlocks, k)
	for _, t := range b.terms {
		t.wake()
	}
}

func (b *session) lock() {
	for k := range b.unlocks {
		b.relock(k)
	}
}

// isOpen says whether u is still unlocked.
func (s *Service) isOpen(u *unlock) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-u.over:
		return false
	default:
		return !u.expired(s.Now())
	}
}

// unlock is after ref's browser gave the password: it makes the page's key.
func (s *Service) unlock(ref web.SessionRef) (key string, until time.Time, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	key = hex.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return "", time.Time{}, errStopping
	}
	b := s.of(ref)
	if len(b.unlocks) >= maxUnlocks {
		var oldest [sha256.Size]byte
		var at time.Time
		for k, u := range b.unlocks {
			if at.IsZero() || u.used.Before(at) {
				oldest, at = k, u.used
			}
		}
		b.relock(oldest)
	}
	u := &unlock{at: s.Now(), used: s.Now(), over: make(chan struct{})}
	b.unlocks[sha256.Sum256([]byte(key))] = u
	return key, u.until(), nil
}

// Unlocked says whether r comes from a page that the password unlocked, for
// other parts of ferrybox whose routes need that too. It is not a key press:
// asking does not keep the page unlocked.
func (s *Service) Unlocked(r *http.Request) bool {
	ref, why := s.asks(r)
	if why != "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.sessions[ref.ID]
	if b == nil || s.stopped {
		return false
	}
	s.relock(b)
	return b.unlocks[sha256.Sum256([]byte(keyOf(r)))] != nil
}

func (s *Service) lock(ref web.SessionRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.sessions[ref.ID]; b != nil {
		b.lock()
	}
}

// list is ref's terminals, oldest first, and when they lock for the page that
// has key.
func (s *Service) list(ref web.SessionRef, key string) ([]Terminal, *time.Time) {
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
	if u := b.unlocks[sha256.Sum256([]byte(key))]; u != nil {
		until := u.until()
		return out, &until
	}
	return out, nil
}

// use finds ref's terminal id for a request that shows or types something:
// only while key is unlocked. pressed says that a key was pressed.
func (s *Service) use(ref web.SessionRef, key, id string, pressed bool) (*terminal, *unlock, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil, nil, errStopping
	}
	b := s.of(ref)
	i := slices.IndexFunc(b.terms, func(t *terminal) bool { return t.id == id })
	if i < 0 {
		return nil, nil, errNotFound
	}
	u := b.unlocks[sha256.Sum256([]byte(key))]
	if u == nil {
		return nil, nil, errLocked
	}
	if pressed {
		u.used = s.Now()
	}
	return b.terms[i], u, nil
}

// open starts a terminal for ref.
func (s *Service) open(ref web.SessionRef, key, host string, size winsize) (Terminal, error) {
	return s.openWith(ref, key, host, size, func() (Command, error) { return s.SSH(s.ws, host) })
}

// openWith opens a terminal that runs what mk gives, under the same unlock,
// limits and session as every other.
func (s *Service) openWith(ref web.SessionRef, key, host string, size winsize, mk func() (Command, error)) (Terminal, error) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return Terminal{}, errStopping
	}
	u := s.of(ref).unlocks[sha256.Sum256([]byte(key))]
	if u == nil {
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

	t, err := s.start(host, size, mk)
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
	u.used = s.Now()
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
func (s *Service) start(host string, size winsize, mk func() (Command, error)) (*terminal, error) {
	cmd, err := mk()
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
