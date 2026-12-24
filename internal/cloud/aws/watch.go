package aws

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/store"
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
	// OnChange, if set, is called after each successful read (one call at
	// a time: on the watcher's goroutine, or on an API handler's after a
	// write; see reload).
	OnChange func(*Config)
	// AWSPath is the aws binary the API runs; empty means "aws" on $PATH.
	AWSPath string
	// Tunnels, if set, are the SSM forwards: deleting an SSO session
	// switches off those of its profiles, and reverting it switches them
	// back on.
	Tunnels Tunnels
	// OnProfilesRemoved, if set, hears which profiles a delete removed
	// (the database cache forgets them).
	OnProfilesRemoved func(profiles []string)
	// Secrets opens the secret store that static keys move into (T-44);
	// nil means keys.OpenStore on the daemon's workspace.
	Secrets func() (store.Store, error)
	// Self is the ferrybox a credential_process line runs; nil means
	// StableSelf.
	Self func() (string, error)
	// History, when set, gets a timeline line for each change ferrybox made
	// to the files (the CLI too) and for each sign-in run here.
	History history.Recorder

	mu      sync.Mutex
	cfg     *Config
	lastErr error
	logins  map[string]*loginState // sign-ins started from the API
	// accounts shares and keeps the accounts aws lists for an SSO session.
	accounts oneCall[[]Account]
	log      *slog.Logger    // aws's failures; set by Start
	ctx      context.Context // ends when the service stops
	tempDir  string          // CLI.TempDir: <workspace>/tmp; set by Start
	wsDir    string          // the daemon's workspace; set by Start

	editMu sync.Mutex // one API edit at a time
	loadMu sync.Mutex // one read of the files at a time, stored in order
	told   string     // the newest change History has; loadMu guards it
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
	w.wsDir = h.Workspace().Dir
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

// reload reads the files now, as the next tick would, and returns what
// it read (also when that was not kept because the file changed while
// being read). The API calls it after it writes ~/.aws/config, so the
// next request sees the change, and when a name it looks up is missing
// from the copy in memory (an edit made since the last tick).
func (w *Watcher) reload() (*Config, error) {
	w.mu.Lock()
	log := w.log
	w.mu.Unlock()
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return w.loadRead(log)
}

func (w *Watcher) load(log *slog.Logger) { w.loadRead(log) }

func (w *Watcher) loadRead(log *slog.Logger) (*Config, error) {
	w.loadMu.Lock()
	defer w.loadMu.Unlock()
	c, err := Load(w.Paths)
	if err == nil && c.Changed() {
		// Written to while being read: the next tick reads it again.
		return c, nil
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
		return nil, err
	case prevErr != nil:
		log.Info("AWS config readable again")
	}
	log.Debug("AWS config read", "profiles", len(c.Profiles()))
	for _, warn := range c.Warnings() {
		log.Warn("AWS config", "warning", warn)
	}
	w.tellHistory()
	if w.OnChange != nil {
		w.OnChange(c)
	}
	return c, nil
}
