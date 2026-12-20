package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// MaintenanceEvery is how often the service prunes snapshots and sweeps
// blobs; the first run is MaintenanceDelay after the daemon starts.
const (
	MaintenanceEvery = 24 * time.Hour
	MaintenanceDelay = 10 * time.Minute
)

// Service runs the push API inside `ferrybox serve`: the sync store in
// <workspace>/sync, the receipt keys in the workspace's secret store, and
// the listener at push_addr. It also prunes and sweeps once a day, and
// scrubs (re-reads every blob) once a week.
type Service struct {
	// Addr overrides config.json's push_addr (tests use "127.0.0.1:0").
	Addr string
	// OpenSecrets opens the secret store for a workspace folder; nil means
	// keys.OpenStore. Tests use a memory store.
	OpenSecrets func(dir string) (secrets.Store, error)
	// NoMaintenance turns off the daily prune and sweep and the weekly
	// scrub (tests).
	NoMaintenance bool
	// ScrubRate caps a scrub's read rate (store.ScrubOptions.Rate).
	ScrubRate int64

	mu    sync.Mutex
	addr  string
	store *store.Store
	log   *slog.Logger
	bg    context.Context // ends when the service stops
	wg    *sync.WaitGroup
	// pushes counts push API requests in flight, and lastPush is when the
	// last one ended (Busy).
	pushes   int
	lastPush time.Time
}

// pushQuiet is how long after its last request a push counts as still
// going: a backup is many requests (blobs, then the snapshot).
const pushQuiet = 30 * time.Second

// countPushes wraps the push API so Busy sees uploads in flight.
func (s *Service) countPushes(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.pushes++
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.pushes--
			s.lastPush = time.Now()
			s.mu.Unlock()
		}()
		h.ServeHTTP(w, r)
	})
}

// Busy says a backup is being pushed (selfupdate.Busy).
func (s *Service) Busy() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pushes > 0 || (!s.lastPush.IsZero() && time.Since(s.lastPush) < pushQuiet) {
		return []string{"a backup upload"}
	}
	return nil
}

// Scrubbing says a scrub runs; it can take long, so a restart waits for it
// only so long (selfupdate's Soft).
func (s *Service) Scrubbing() []string {
	if st := s.Store(); st != nil && st.ScrubProgress() != nil {
		return []string{"a backup scrub"}
	}
	return nil
}

var (
	_ daemon.Service = (*Service)(nil)
	_ daemon.Router  = (*Service)(nil)
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "sync" }

// ListenAddr is the address the push API listens on, once started.
func (s *Service) ListenAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Store is the open sync store, once started.
func (s *Service) Store() *store.Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store
}

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	ws := h.Workspace()
	log := h.Logger()
	addr := s.Addr
	if addr == "" {
		cfg, err := daemon.LoadConfig(ws.ConfigPath())
		if err != nil {
			return nil, err
		}
		addr = cfg.PushAddr
	}
	open := s.OpenSecrets
	if open == nil {
		open = keys.OpenStore
	}
	sec, err := open(ws.Dir)
	if err != nil {
		return nil, fmt.Errorf("sync: secret store: %w", err)
	}
	st, err := store.Open(store.Options{Dir: filepath.Join(ws.Dir, "sync"), DB: h.DB(), Secrets: sec, Log: log})
	if err != nil {
		return nil, err
	}
	// Make (or read) the receipt key now, so a secret store that cannot be
	// used fails serve rather than the first commit.
	if _, err := st.EnsureReceiptKey(ctx); err != nil {
		return nil, fmt.Errorf("sync: receipt key: %w", err)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("sync: push address %s: %w (set push_addr in %s)", addr, err, ws.ConfigPath())
	}
	srv := &http.Server{
		Handler:           s.countPushes(NewHandler(st, log)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	var wg sync.WaitGroup
	mctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.addr, s.store, s.log, s.bg, s.wg = ln.Addr().String(), st, log, mctx, &wg
	s.mu.Unlock()
	log.Info("sync push API listening", "addr", ln.Addr().String())

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("sync push API stopped", "err", err)
		}
	}()
	if !s.NoMaintenance {
		wg.Add(1)
		go func() {
			defer wg.Done()
			maintain(mctx, st, log, store.ScrubOptions{Rate: s.ScrubRate})
		}()
	}
	return func(ctx context.Context) error {
		cancel()
		err := srv.Shutdown(ctx)
		if err != nil {
			// Requests still running past the deadline: cut them off before
			// the daemon closes the database under them.
			srv.Close()
		}
		wg.Wait()
		return err
	}, nil
}

// maintain prunes and sweeps every MaintenanceEvery until ctx ends, and
// scrubs when one is due (store.ScrubEvery).
func maintain(ctx context.Context, st *store.Store, log *slog.Logger, scrub store.ScrubOptions) {
	t := time.NewTimer(MaintenanceDelay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// Not while `snapshots scrub -now` scrubs in its own process (it
		// started while the daemon was not running): a sweep would delete
		// blobs under it. The next round does it.
		if unlock, ok, err := st.LockMaintenance(); err != nil {
			log.Error("sync: maintenance lock", "err", err)
		} else if !ok {
			log.Info("sync: another process is scrubbing; prune and sweep wait for the next round")
		} else {
			if n, err := st.Prune(ctx); err != nil {
				log.Error("sync: prune failed", "err", err)
			} else if n > 0 {
				log.Info("sync: pruned snapshots", "count", n)
			}
			if res, err := st.Sweep(ctx); err != nil {
				log.Error("sync: sweep failed", "err", err)
			} else if res.Blobs > 0 || len(res.Skipped) > 0 {
				log.Info("sync: swept blobs", "blobs", res.Blobs, "bytes", res.Bytes, "skipped", res.Skipped)
			}
			unlock()
		}
		if due, err := st.ScrubDue(ctx); err != nil {
			log.Error("sync: scrub", "err", err)
		} else if due {
			// Errors and damage are logged by Scrub; ErrScrubRunning means
			// "Verify now" got there first.
			st.Scrub(ctx, scrub)
		}
		t.Reset(MaintenanceEvery)
	}
}

// ScrubStatus is the answer to GET /v1/sync/scrub.
type ScrubStatus struct {
	// Running is the scrub in progress, if any.
	Running *store.ScrubReport `json:"running,omitempty"`
	// Last is the newest scrub, finished or cut short.
	Last *store.ScrubReport `json:"last,omitempty"`
	// Bad lists the blobs found damaged; Damaged the snapshots using them.
	Bad     []store.BadBlob         `json:"bad"`
	Damaged []store.DamagedSnapshot `json:"damaged"`
}

// Routes implements daemon.Router: the scrub's status, and "Verify now".
//
//	GET  /v1/sync/scrub  ScrubStatus
//	POST /v1/sync/scrub  start a scrub now (socket only); 202 with ScrubStatus
func (s *Service) Routes() []api.Route {
	return []api.Route{
		// Socket-only until the dashboard has a login (T-27): the status
		// names tenants' damaged snapshots.
		{Pattern: "GET /v1/sync/scrub", Handler: http.HandlerFunc(s.handleScrubStatus), SocketOnly: true},
		{Pattern: "POST /v1/sync/scrub", Handler: http.HandlerFunc(s.handleScrubNow), SocketOnly: true},
	}
}

func (s *Service) handleScrubStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.ScrubStatus(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, st)
}

func (s *Service) handleScrubNow(w http.ResponseWriter, r *http.Request) {
	if err := s.ScrubNow(); err != nil && !errors.Is(err, store.ErrScrubRunning) {
		writeAPIError(w, http.StatusServiceUnavailable, err)
		return
	}
	st, err := s.ScrubStatus(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err)
		return
	}
	writeAPIJSON(w, http.StatusAccepted, st)
}

// ScrubStatus returns the running and last scrub and what they found.
func (s *Service) ScrubStatus(ctx context.Context) (*ScrubStatus, error) {
	st := s.Store()
	if st == nil {
		return nil, errors.New("sync is not running")
	}
	return StatusOf(ctx, st)
}

// StatusOf reads a store's scrub status (the CLI uses it without a daemon).
func StatusOf(ctx context.Context, st *store.Store) (*ScrubStatus, error) {
	out := &ScrubStatus{Running: st.ScrubProgress(), Bad: []store.BadBlob{}, Damaged: []store.DamagedSnapshot{}}
	var err error
	if out.Last, err = st.LastScrub(ctx); err != nil {
		return nil, err
	}
	bad, err := st.BadBlobs(ctx)
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		out.Bad = bad
		if out.Damaged, err = st.DamagedSnapshots(ctx); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ScrubNow starts a scrub in the background ("Verify now"). It returns
// store.ErrScrubRunning if one is running already.
func (s *Service) ScrubNow() error {
	s.mu.Lock()
	st, bg, wg, log := s.store, s.bg, s.wg, s.log
	s.mu.Unlock()
	if st == nil || bg.Err() != nil {
		return errors.New("sync is not running")
	}
	if p := st.ScrubProgress(); p != nil {
		return store.ErrScrubRunning
	}
	started := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := st.Scrub(bg, store.ScrubOptions{Rate: s.ScrubRate, OnStart: func() { started <- nil }})
		if err != nil && !errors.Is(err, store.ErrScrubRunning) {
			log.Error("sync: scrub failed", "err", err)
		}
		select {
		case started <- err: // it never started: say why
		default: // OnStart already answered
		}
	}()
	return <-started
}

func writeAPIJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, code int, err error) {
	writeAPIJSON(w, code, api.Error{Error: err.Error()})
}
