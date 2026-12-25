package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/web"
)

// Options configures a daemon.
type Options struct {
	Workspace Workspace
	// HTTPAddr overrides config.json's http_addr when set (e.g. "127.0.0.1:0"
	// in tests). It must be a loopback address.
	HTTPAddr string
	Version  string
	Commit   string
	// Stderr, when set, also gets the log as text. The log file always gets
	// it as JSON.
	Stderr io.Writer
	// Services run alongside the API (see Service), started in order and
	// stopped in reverse.
	Services []Service
	// Dashboard is the built web app served at / on the HTTP address
	// (ui.App() in ferrybox serve). Nil serves a page that says it was not
	// built.
	Dashboard fs.FS
	// Update, when set, is the update part of /v1/status
	// (selfupdate.Updater.Status).
	Update func() *api.Update
	// ShortName, when set, says whether the short command name runs this
	// ferrybox (setup.PlanShortLink); the settings show it.
	ShortName func() bool
}

// Daemon is a running ferrybox serve.
type Daemon struct {
	ws      Workspace
	version string
	commit  string
	started time.Time
	log     *slog.Logger
	logFile *os.File
	lock    *Lock
	db      *db.DB

	httpLn, sockLn net.Listener
	httpSrv        *http.Server
	sockSrv        *http.Server
	services       []runningService
	routes         []api.Route
	// settings guards terminal and holdFor, which the settings routes change
	// while it runs (settings.go), and config.json while they write it.
	settings sync.Mutex
	// terminal and holdFor are config.json's, for Status.
	terminal, holdFor string
	// settingsUsers are the services that want to know of a change.
	settingsUsers []SettingsUser
	shortName     func() bool
	// dashboardURL is config.json's, "" when unset (DashboardURL).
	dashboardURL string
	update       func() *api.Update

	stdlog       *stdlogWriter
	prevLogOut   io.Writer
	prevLogFlags int

	errc         chan error    // serve errors
	closing      chan struct{} // closed when Shutdown begins
	shutdownOnce sync.Once
	shutdownErr  error
}

// ShutdownTimeout is how long Run waits for requests in flight to finish.
const ShutdownTimeout = 10 * time.Second

// Run starts the daemon and serves until ctx is cancelled (SIGINT/SIGTERM in
// ferrybox serve), then shuts down gracefully.
func Run(ctx context.Context, opts Options) error {
	d, err := Start(ctx, opts)
	if err != nil {
		return err
	}
	var serveErr error
	select {
	case <-ctx.Done():
		d.log.Info("shutting down", "reason", context.Cause(ctx))
	case serveErr = <-d.errc:
		d.log.Error("server stopped", "err", serveErr)
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ShutdownTimeout)
	defer cancel()
	return errors.Join(serveErr, d.Shutdown(sctx))
}

// Start takes the workspace lock, opens the database and starts listening.
// It returns once both listeners are up. Call Shutdown to stop.
func Start(ctx context.Context, opts Options) (_ *Daemon, err error) {
	ws := opts.Workspace
	if ws.Dir == "" {
		return nil, errors.New("daemon: no workspace")
	}
	tightened, err := ws.ensure()
	if err != nil {
		return nil, err
	}

	d := &Daemon{ws: ws, version: opts.Version, commit: opts.Commit, started: time.Now(), errc: make(chan error, 2),
		closing: make(chan struct{}), update: opts.Update, shortName: opts.ShortName}
	// Undo whatever was set up if a later step fails.
	defer func() {
		if err != nil {
			d.close()
		}
	}()

	// The lock comes first, so a second daemon touches nothing.
	if d.lock, err = AcquireLock(ws.LockPath()); err != nil {
		return nil, err
	}

	cfg, err := LoadConfig(ws.ConfigPath())
	if err != nil {
		return nil, err
	}
	d.dashboardURL = cfg.DashboardURL
	if opts.HTTPAddr != "" {
		if err := checkLoopback(opts.HTTPAddr); err != nil {
			return nil, fmt.Errorf("http address: %w", err)
		}
		if opts.HTTPAddr != cfg.HTTPAddr {
			d.dashboardURL = "" // the proxy points at the configured port
		}
		cfg.HTTPAddr = opts.HTTPAddr
	}

	d.setSettings(cfg)
	if err := d.openLog(cfg, opts.Stderr); err != nil {
		return nil, err
	}
	if tightened {
		d.log.Warn("workspace was open to other users; set it to 0700", "dir", ws.Dir)
	}

	if d.db, err = db.Open(ctx, ws.Dir); err != nil {
		return nil, err
	}

	if err := d.listen(cfg.HTTPAddr); err != nil {
		return nil, err
	}
	if err := d.startServices(ctx, opts.Services); err != nil {
		return nil, err
	}
	d.routes = append(d.routes, d.settingsRoutes()...)
	h := api.NewHandler(d, d.routes...)
	d.sockSrv = &http.Server{Handler: h, ConnContext: api.ConnContext, ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(d.log.Handler(), slog.LevelWarn)}
	// The loopback HTTP address serves the dashboard, and the API to a
	// signed-in browser only.
	auth := web.NewAuth(d.db.DB)
	auth.Log = d.log
	dash := web.Handler(api.NewHTTPHandler(d, d.routes...), auth, opts.Dashboard)
	d.httpSrv = &http.Server{Handler: api.ForHTTP(dash, cfg.HTTPHosts(d.HTTPAddr())), ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(d.log.Handler(), slog.LevelWarn)}
	go d.serve(d.sockSrv, d.sockLn)
	go d.serve(d.httpSrv, d.httpLn)

	d.log.Info("ferrybox serving", "version", d.version, "pid", os.Getpid(), "workspace", ws.Dir,
		"socket", ws.SocketPath(), "http", "http://"+d.HTTPAddr())
	return d, nil
}

func (d *Daemon) openLog(cfg Config, stderr io.Writer) error {
	level, err := cfg.slogLevel()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(d.ws.LogPath(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("log: %w", err)
	}
	d.logFile = f
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler = slog.NewJSONHandler(f, opts)
	if stderr != nil {
		h = slog.NewMultiHandler(h, slog.NewTextHandler(stderr, opts))
	}
	d.log = slog.New(h)
	d.captureStdlog()
	return nil
}

func (d *Daemon) listen(httpAddr string) error {
	sock := d.ws.SocketPath()
	// We hold the lock, so a socket file here is left over from a daemon
	// that did not exit cleanly.
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("socket: %w", err)
	}
	ln, err := listenUnix(sock)
	if err != nil {
		return fmt.Errorf("socket: %w", err)
	}
	d.sockLn = ln
	if err := os.Chmod(sock, 0o600); err != nil {
		return fmt.Errorf("socket: %w", err)
	}

	if d.httpLn, err = net.Listen("tcp", httpAddr); err != nil {
		return fmt.Errorf("dashboard address %s: %w (set http_addr in %s)", httpAddr, err, d.ws.ConfigPath())
	}
	return nil
}

func (d *Daemon) serve(srv *http.Server, ln net.Listener) {
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		d.errc <- err
	}
}

// HTTPAddr is the address the dashboard API is listening on.
func (d *Daemon) HTTPAddr() string { return d.httpLn.Addr().String() }

// DashboardURL is where to open the dashboard: config.json's dashboard_url,
// or the HTTP address itself. Alerts link there.
func (d *Daemon) DashboardURL() string {
	if d.dashboardURL != "" {
		return d.dashboardURL
	}
	return "http://" + d.HTTPAddr()
}

// SocketPath is the API socket.
func (d *Daemon) SocketPath() string { return d.ws.SocketPath() }

// DB is the metadata database, for services the daemon hosts.
func (d *Daemon) DB() *db.DB { return d.db }

// Logger is the daemon's logger.
func (d *Daemon) Logger() *slog.Logger { return d.log }

// Closing is closed when Shutdown begins, before it waits for requests in
// flight: long-lived responses (event streams) end on it, so they do not
// hold the shutdown up. Services find it with an interface check on their
// Host, as test hosts may not have it.
func (d *Daemon) Closing() <-chan struct{} { return d.closing }

// Status implements api.Backend.
func (d *Daemon) Status(ctx context.Context) (api.Status, error) {
	schema, err := d.db.Applied(ctx)
	if err != nil {
		return api.Status{}, err
	}
	var update *api.Update
	if d.update != nil {
		update = d.update()
	}
	terminal, holdFor := d.currentSettings()
	return api.Status{
		Update:        update,
		Version:       d.version,
		Commit:        d.commit,
		Namespace:     ns.Name(),
		Program:       cli.Program(),
		SSHDir:        "~/.ssh/" + ns.Name(),
		PID:           os.Getpid(),
		StartedAt:     d.started.UTC().Truncate(time.Second),
		UptimeSeconds: int64(time.Since(d.started).Seconds()),
		Workspace:     d.ws.Dir,
		Socket:        d.ws.SocketPath(),
		HTTPAddr:      d.HTTPAddr(),
		DashboardURL:  d.DashboardURL(),
		Schema:        schema,
		Terminal:      terminal,
		HoldFor:       holdFor,
	}, nil
}

// Shutdown stops accepting requests, waits for those in flight (until ctx
// ends), then closes the database and releases the lock. It is safe to call
// more than once.
func (d *Daemon) Shutdown(ctx context.Context) error {
	d.shutdownOnce.Do(func() {
		close(d.closing)
		var errs []error
		for _, srv := range []*http.Server{d.sockSrv, d.httpSrv} {
			if err := srv.Shutdown(ctx); err != nil {
				errs = append(errs, err)
				srv.Close()
			}
		}
		// Services get their own time: the servers may have used up ctx.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ShutdownTimeout)
		errs = append(errs, d.stopServices(sctx)...)
		cancel()
		d.log.Info("stopped")
		errs = append(errs, d.close())
		d.shutdownErr = errors.Join(errs...)
	})
	return d.shutdownErr
}

// close releases everything Start set up, in reverse order.
func (d *Daemon) close() error {
	var errs []error
	if d.httpLn != nil {
		d.httpLn.Close()
	}
	if d.sockLn != nil {
		d.sockLn.Close() // also removes the socket file
	}
	if len(d.services) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
		errs = append(errs, d.stopServices(ctx)...)
		cancel()
	}
	if d.db != nil {
		errs = append(errs, d.db.Close())
	}
	d.restoreStdlog()
	if d.logFile != nil {
		errs = append(errs, d.logFile.Close())
	}
	errs = append(errs, d.lock.Release())
	return errors.Join(errs...)
}
