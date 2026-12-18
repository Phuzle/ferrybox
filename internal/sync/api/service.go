package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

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
// the listener at push_addr. It also prunes and sweeps once a day.
type Service struct {
	// Addr overrides config.json's push_addr (tests use "127.0.0.1:0").
	Addr string
	// OpenSecrets opens the secret store for a workspace folder; nil means
	// keys.OpenStore. Tests use a memory store.
	OpenSecrets func(dir string) (secrets.Store, error)
	// NoMaintenance turns off the daily prune and sweep (tests).
	NoMaintenance bool

	mu    sync.Mutex
	addr  string
	store *store.Store
}

var _ daemon.Service = (*Service)(nil)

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
		Handler:           NewHandler(st, log),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	s.mu.Lock()
	s.addr, s.store = ln.Addr().String(), st
	s.mu.Unlock()
	log.Info("sync push API listening", "addr", ln.Addr().String())

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("sync push API stopped", "err", err)
		}
	}()
	mctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if !s.NoMaintenance {
		wg.Add(1)
		go func() {
			defer wg.Done()
			maintain(mctx, st, log)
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

// maintain prunes and sweeps every MaintenanceEvery until ctx ends.
func maintain(ctx context.Context, st *store.Store, log *slog.Logger) {
	t := time.NewTimer(MaintenanceDelay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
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
		t.Reset(MaintenanceEvery)
	}
}
