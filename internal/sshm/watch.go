package sshm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

// Changed reports whether any file c read (or a folder an Include globs) was
// edited, made or deleted since: its size or modification time differs.
func (c *Config) Changed() bool {
	for path, was := range c.Stamps {
		if stampOf(path) != was {
			return true
		}
	}
	return false
}

// DefaultPollInterval is how often the Watcher looks for edits.
const DefaultPollInterval = 2 * time.Second

// Watcher is the daemon service that keeps the ssh configuration in memory
// and reads it again when a file changes. There is no file-watching
// dependency: it compares modification times every Interval.
type Watcher struct {
	// Paths default to the current user's home folder.
	Paths Paths
	// Interval defaults to DefaultPollInterval.
	Interval time.Duration
	// OnChange, if set, is called (on the watcher's goroutine) after each
	// successful reload.
	OnChange func(*Config)

	mu      sync.Mutex
	cfg     *Config
	lastErr error
}

// Name implements daemon.Service.
func (w *Watcher) Name() string { return "ssh-config" }

// Config returns the configuration last read, and the error from the last
// read if it failed (the previous good configuration is kept then).
func (w *Watcher) Config() (*Config, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg, w.lastErr
}

// Start implements daemon.Service: it reads the configuration once (a parse
// error is logged, not fatal: the user may be halfway through an edit) and
// polls until stopped.
func (w *Watcher) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if w.Paths.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("ssh config: %w", err)
		}
		w.Paths.Home = home
	}
	if w.Interval <= 0 {
		w.Interval = DefaultPollInterval
	}
	log := h.Logger().With("service", w.Name())
	w.load(log)
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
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
		// A file changed while it was being read (an editor halfway
		// through writing it): keep what we have; the next tick sees the
		// change again and reads it once it has settled.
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
			log.Warn("cannot read the ssh config; keeping the last good one", "err", err)
		}
		return
	case prevErr != nil:
		log.Info("ssh config readable again")
	}
	hosts := c.Hosts(LocalUser())
	log.Debug("ssh config read", "files", len(c.Files), "hosts", len(hosts), "linked", c.Link().Linked)
	for _, warn := range c.Warnings {
		log.Warn("ssh config", "warning", warn)
	}
	if w.OnChange != nil {
		w.OnChange(c)
	}
}

// LocalUser is the login name ssh uses for %u and "Match localuser".
func LocalUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return os.Getenv("USER")
}
