// Package ops is the daily work on an app, without a terminal (part 8 of
// Apps): its logs, live; a restart; memory and processor per container;
// variables with their history and undo; a command or a shell in a
// container; saved commands; and which app a container belongs to, for the
// SSH host page and Docker's container page.
//
// Rule 3 of the plan holds for every container it touches or shows: it
// carries ferrybox's labels AND it is in ferrybox's own record (the app, the
// environment on that host, the version and the service, under the name
// ferrybox gives it). A label alone is never enough: anyone can copy one.
//
// Secrets: a secret value goes in through PUT …/variables on an unlocked page
// and comes out only through …/variables/reveal, on an unlocked page. It is
// in no other answer, log line, event, activity line or error.
package ops

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"sync"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Host is a login on one host: the part of apps.HostLink (T-113) that this
// package uses, so that the engine's ssh link and appstest.Host both do.
type Host interface {
	// Host is the host's name, as the SSH settings name it.
	Host() string
	// Run runs argv as root, never through a shell, and gives its stdout.
	Run(ctx context.Context, argv []string, stdin []byte) ([]byte, error)
	// Stream runs argv and writes its stdout to w as it comes, until it
	// ends or ctx is done.
	Stream(ctx context.Context, argv []string, w io.Writer) error
}

// Record is the part of apps.Store that this package uses.
type Record interface {
	App(ctx context.Context, name string) (apps.App, error)
	Environment(ctx context.Context, app, env string) (apps.Environment, error)
	Version(ctx context.Context, environment int64, number int) (apps.Version, error)
	VersionsOn(ctx context.Context, environment int64, host string) ([]int, error)
	Versions(ctx context.Context, environment int64) ([]apps.Version, error)
	Variables(ctx context.Context, environment int64) ([]apps.Variable, int, error)
	SaveVariables(ctx context.Context, environment int64, revision int, changes []apps.VariableChange) (int, error)
	VariableHistory(ctx context.Context, environment int64) ([]apps.VariableRevision, error)
	Values(ctx context.Context, environment int64, revision int) ([]apps.EnvEntry, error)
	Reveal(ctx context.Context, environment int64, names []string) (apps.VariableReveal, error)
	Installation(ctx context.Context) (string, error)
	SweepGoneSecrets(ctx context.Context) error
}

var (
	_ Record = (*apps.Store)(nil)
	_ Host   = apps.HostLink(nil)
)

// Service is the daemon service of part 8. Set the fields before Start.
type Service struct {
	// Apps is the apps service, started before this one: Start takes
	// Record, Secrets and Changed from it when they are not set.
	Apps *apps.Daemon
	// Record is the apps store (apps.Daemon.Store()).
	Record Record
	// Secrets is the store's secret store, for keeping only the secret
	// revisions that are still needed (Prune) and the sweep at start.
	Secrets store.Store
	// Link gives a login on a host (the engine's ssh link). nil: the routes
	// that need a host answer 503 until the engine gives one.
	Link func(ctx context.Context, host string) (Host, error)
	// Unlocked says whether a dashboard request comes from a page that the
	// password unlocked (webterm.Service.Unlocked). nil: none does. The
	// socket is the user's own and needs no unlock.
	Unlocked func(*http.Request) bool
	// Terminals opens a terminal in the dashboard (webterm). nil: commands
	// in a container are not offered.
	Terminals Terminals
	// Changed sends a change (notify.Change) to open pages.
	Changed func(kind string, id int64)
	// History gets an activity line for each change, restart and terminal.
	History history.Recorder
	// DB holds the saved commands; nil before Start, which sets it.
	DB *sql.DB

	log     *slog.Logger
	closing <-chan struct{} // the daemon's: open streams end on it
	mu      sync.Mutex
	streams int
}

// Name implements daemon.Service.
func (s *Service) Name() string { return "apps-ops" }

// Start implements daemon.Service. It sweeps, once and in the background,
// the secret entries whose rows are gone (Sweep).
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.log = h.Logger()
	if d, ok := h.(interface{ Closing() <-chan struct{} }); ok {
		s.closing = d.Closing()
	}
	if s.DB == nil {
		s.DB = h.DB().DB
	}
	if s.Apps != nil {
		st := s.Apps.Store()
		if st == nil {
			return nil, errors.New("apps ops: the apps service has not started")
		}
		if s.Record == nil {
			s.Record = st
		}
		if s.Secrets == nil {
			s.Secrets = st.Secrets
		}
		if s.Changed == nil {
			s.Changed = s.Apps.Changed
		}
		if s.Link == nil {
			d := s.Apps
			s.Link = func(_ context.Context, host string) (Host, error) {
				if l := d.HostLink(host); l != nil {
					return l, nil
				}
				return nil, refuse(http.StatusServiceUnavailable, "no_link", "ferrybox can't reach hosts for apps yet.")
			}
		}
		s.Apps.UseFound(s.Found)
		s.Apps.UsePrune(s.Prune)
	}
	if s.Record == nil {
		return nil, errors.New("apps ops: no apps record")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Sweep(ctx); err != nil {
			s.logger().Warn("apps: could not remove the secrets of removed environments and domains", "error", fmt.Sprintf("%T", err))
		}
	}()
	return func(stop context.Context) error {
		cancel()
		select {
		case <-done:
		case <-stop.Done():
		}
		return nil
	}, nil
}

// link is a login on host.
func (s *Service) link(ctx context.Context, host string) (Host, error) {
	if s.Link == nil {
		return nil, refuse(http.StatusServiceUnavailable, "no_link", "ferrybox can't reach hosts for apps yet.")
	}
	return s.Link(ctx, host)
}

func (s *Service) logger() *slog.Logger {
	if s.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.log
}

// Routes implements daemon.Router: apps-api section 1, part 8. All are on
// HTTP; some need an unlocked page.
func (s *Service) Routes() []api.Route {
	const e = "/v1/apps/{app}/environments/{env}"
	r := func(pattern string, h func(http.ResponseWriter, *http.Request) error) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				s.fail(w, err)
			}
		})}
	}
	return []api.Route{
		r("GET "+e+"/variables", s.serveVariables),
		r("PUT "+e+"/variables", s.serveSaveVariables),
		r("GET "+e+"/variables/history", s.serveHistory),
		r("POST "+e+"/variables/undo", s.serveUndo),
		r("POST "+e+"/variables/reveal", s.serveReveal),
		r("GET "+e+"/logs", s.serveLogs),
		r("GET "+e+"/resources", s.serveResources),
		r("POST "+e+"/services/{service}/restart", s.serveRestart),
		r("POST "+e+"/terminal", s.serveTerminal),
		r("GET "+CommandsPath, s.serveCommands),
		r("PUT "+CommandsPath, s.serveSaveCommands),
	}
}

// CommandsPath is where an app's saved commands are. Not A/commands as
// apps-api section 1 has it: "GET /v1/apps/{app}/commands" and T-113's
// "GET /v1/apps/deployments/{id}" both match /v1/apps/deployments/commands,
// and ServeMux refuses the pair.
const CommandsPath = "/v1/apps/{app}/settings/commands"

// The errors of the routes, with their status and code.
type failure struct {
	status int
	code   string
	msg    string
}

func (f *failure) Error() string { return f.msg }

func refuse(status int, code, format string, a ...any) error {
	return &failure{status, code, fmt.Sprintf(format, a...)}
}

var (
	errLocked = refuse(http.StatusLocked, "locked", "This needs your dashboard password: unlock the page first.")
	// errNotOurs is a container that is not in ferrybox's record.
	errNotOurs = errors.New("that container is not one of ferrybox's apps")
)

// Error is the body of a failed call.
type Error struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	var f *failure
	switch {
	case errors.As(err, &f):
		apps.WriteJSON(w, f.status, Error{apps.Sentence(f.msg), f.code})
	case errors.Is(err, apps.ErrChanged):
		apps.WriteJSON(w, http.StatusConflict, Error{"Someone changed the variables meanwhile. Look again, then change them.", "changed"})
	case errors.Is(err, apps.ErrNotFound):
		apps.WriteJSON(w, http.StatusNotFound, Error{apps.Sentence(err.Error()), "not_found"})
	case errors.Is(err, apps.ErrBadName) || errors.Is(err, apps.ErrReserved):
		apps.WriteJSON(w, http.StatusBadRequest, Error{apps.Sentence(err.Error()), "bad_request"})
	case errors.Is(err, apps.ErrOtherOwner):
		apps.WriteJSON(w, http.StatusConflict, Error{apps.Sentence(err.Error()), "other_owner"})
	case errors.Is(err, context.Canceled):
	default:
		// The text of an unknown error is not shown or logged as it is: it
		// can come from a host or the secret store. The kind is enough.
		s.logger().Warn("apps ops", "error", fmt.Sprintf("%T", err))
		apps.WriteJSON(w, http.StatusBadGateway, Error{"ferrybox could not do that. Look at the host, then try again.", "failed"})
	}
}

// decode reads a JSON body of at most 1 MiB.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return refuse(http.StatusBadRequest, "bad_request", "The request is not what this route reads.")
	}
	return nil
}

// unlocked says whether r may carry or see a secret.
func (s *Service) unlocked(r *http.Request) bool {
	return !api.ViaHTTP(r.Context()) || s.Unlocked != nil && s.Unlocked(r)
}

var nameRE = regexp.MustCompile(apps.NamePattern)

// environment is the app's environment named in r's path, and its host.
func (s *Service) environment(r *http.Request) (apps.Environment, string, error) {
	app, env := r.PathValue("app"), r.PathValue("env")
	if !nameRE.MatchString(app) || !nameRE.MatchString(env) {
		return apps.Environment{}, "", refuse(http.StatusNotFound, "not_found", "No such app or environment.")
	}
	e, err := s.Record.Environment(r.Context(), app, env)
	if err != nil {
		return apps.Environment{}, "", err
	}
	if len(e.Hosts) != 1 {
		return e, "", refuse(http.StatusConflict, "no_host", "This environment has no host.")
	}
	return e, e.Hosts[0].Host, nil
}

func (s *Service) changed(kind string, id int64) {
	if s.Changed != nil {
		s.Changed(kind, id)
	}
}

func (s *Service) record(e history.Event) {
	if s.History != nil {
		s.History.Record(e)
	}
}

// appLink is the dashboard page of an app's environment.
func appLink(app, env string) string { return "/apps/" + app + "?env=" + env }
