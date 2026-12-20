package aws

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

// DefaultPollInterval is how often the Watcher looks for edits.
const DefaultPollInterval = 2 * time.Second

// Watcher is the daemon service that keeps the AWS files in memory and
// reads them again when one changes (size or modification time, every
// Interval; no file-watching dependency), like sshm.Watcher.
type Watcher struct {
	// Paths default to DefaultPaths().
	Paths Paths
	// Interval defaults to DefaultPollInterval.
	Interval time.Duration
	// OnChange, if set, is called (on the watcher's goroutine) after each
	// successful read.
	OnChange func(*Config)
	// AWSPath is the aws binary the API runs; empty means "aws" on $PATH.
	AWSPath string

	mu      sync.Mutex
	cfg     *Config
	lastErr error
	logins  map[string]*loginState // sign-ins started from the API
	// accounts shares and keeps the accounts aws lists for an SSO session.
	accounts oneCall[[]Account]
	log      *slog.Logger    // aws's failures; set by Start
	ctx      context.Context // ends when the service stops
	tempDir  string          // CLI.TempDir: <workspace>/tmp; set by Start

	editMu sync.Mutex // one API edit at a time
}

// Name implements daemon.Service.
func (w *Watcher) Name() string { return "aws-config" }

// Config returns the files as last read, and the error from the last read
// if it failed (the previous good read is kept then).
func (w *Watcher) Config() (*Config, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg, w.lastErr
}

// Start implements daemon.Service: it reads the files once (an error is
// logged, not fatal) and polls until stopped.
func (w *Watcher) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if w.Paths.Home == "" {
		p, err := DefaultPaths()
		if err != nil {
			return nil, err
		}
		w.Paths = p
	}
	if w.Interval <= 0 {
		w.Interval = DefaultPollInterval
	}
	log := h.Logger().With("service", w.Name())
	tmp := "" // no workspace (tests): the system's temp folder
	if ws := h.Workspace().Dir; ws != "" {
		tmp = filepath.Join(ws, "tmp")
		CleanInputs(tmp)
	}
	w.mu.Lock()
	w.log = log
	w.tempDir = tmp
	w.mu.Unlock()
	w.load(log)
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	w.mu.Lock()
	w.ctx = ctx
	w.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(w.Interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				w.mu.Lock()
				cfg, failed := w.cfg, w.lastErr != nil
				w.mu.Unlock()
				if failed || cfg == nil || cfg.Changed() {
					w.load(log)
				}
			}
		}
	}()
	return func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}, nil
}

func (w *Watcher) load(log *slog.Logger) {
	c, err := Load(w.Paths)
	if err == nil && c.Changed() {
		// Written to while being read: the next tick reads it again.
		return
	}
	w.mu.Lock()
	prevErr := w.lastErr
	if err != nil {
		w.lastErr = err
	} else {
		w.cfg, w.lastErr = c, nil
	}
	w.mu.Unlock()
	switch {
	case err != nil:
		if prevErr == nil || prevErr.Error() != err.Error() {
			log.Warn("cannot read the AWS config; keeping the last good one", "err", err)
		}
		return
	case prevErr != nil:
		log.Info("AWS config readable again")
	}
	log.Debug("AWS config read", "profiles", len(c.Profiles()))
	for _, warn := range c.Warnings() {
		log.Warn("AWS config", "warning", warn)
	}
	if w.OnChange != nil {
		w.OnChange(c)
	}
}
