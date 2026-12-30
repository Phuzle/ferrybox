package api

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"strings"
	"time"
)

// Status is the body of GET /v1/status.
type Status struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	// Namespace is the daemon's namespace (internal/ns): "ferrybox" for the
	// installed one, "ferrybox-dev" for a development build. The dashboard
	// marks anything else as not the installed ferrybox.
	Namespace string `json:"namespace"`
	// Program is the start of a command line that reaches this daemon
	// (internal/cli), quoted for sh: "ferrybox" for the installed one.
	Program string `json:"program"`
	// SSHDir is the namespace's folder in ~/.ssh as the dashboard shows
	// it: "~/.ssh/ferrybox", "~/.ssh/ferrybox-dev" (internal/ns).
	SSHDir        string    `json:"ssh_dir,omitempty"`
	PID           int       `json:"pid"`
	StartedAt     time.Time `json:"started_at"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	Workspace     string    `json:"workspace"`
	Socket        string    `json:"socket"`
	HTTPAddr      string    `json:"http_addr"`
	// DashboardURL is the address to open the dashboard at: config.json's
	// dashboard_url (https://ferrybox.localhost behind alm proxy), else
	// http://<http_addr>, which always works too.
	DashboardURL string `json:"dashboard_url,omitempty"`
	// Schema is the applied migration version of each database domain.
	Schema map[string]int `json:"schema"`
	// Terminal and HoldFor are config.json's settings of those names (the
	// dashboard's Settings show them).
	Terminal string `json:"terminal"`
	HoldFor  string `json:"hold_for"`
	// Update is what the daemon knows about newer releases and an upgrade
	// waiting for a restart (internal/selfupdate). Absent for a development
	// build, which never checks or restarts itself.
	Update *Update `json:"update,omitempty"`
}

// Update is the update state of /v1/status and GET /v1/update.
type Update struct {
	// Current is the running version.
	Current string `json:"current"`
	// Latest is the newest release on GitHub as last checked (absent before
	// the first answer), and Available whether it is newer than what runs
	// and than what is installed already.
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
	// InstallMethod is "brew" when Homebrew installed the running binary
	// (ferrybox can upgrade it), else "other" (the user downloads it).
	InstallMethod string `json:"install_method"`
	// NotesURL is the latest release's page.
	NotesURL string `json:"notes_url,omitempty"`
	// CheckedAt is the last successful check; Error the last failure
	// (offline, rate limited), kept until a check works.
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Error     string     `json:"error,omitempty"`
	// PendingRestart says a newer ferrybox is installed on disk
	// (AvailableVersion) and the daemon restarts into it once nothing in
	// BlockedBy runs.
	PendingRestart   bool     `json:"pending_restart,omitempty"`
	BlockedBy        []string `json:"blocked_by,omitempty"`
	AvailableVersion string   `json:"available_version,omitempty"`
	// AutoRestart says the daemon can restart itself: it runs as its
	// launchd agent or systemd unit from Homebrew's opt path. Without it
	// (ferrybox serve in a terminal), a new binary waits for the user to
	// restart ferrybox.
	AutoRestart bool `json:"auto_restart"`
	// RestartError says why an installed upgrade is not used (the new
	// binary does not run).
	RestartError string `json:"restart_error,omitempty"`
	// Upgrading says an upgrade job runs (GET /v1/update has its log).
	Upgrading bool `json:"upgrading,omitempty"`
	// Progress is how far a running upgrade is.
	Progress *UpdateProgress `json:"progress,omitempty"`
}

// The steps of an upgrade, in order.
const (
	UpdateStepFormula  = "formula"  // reading the tap's newest formula
	UpdateStepDownload = "download" // brew downloads the release
	UpdateStepInstall  = "install"  // brew puts it in place
)

// UpdateProgress is how far a running upgrade is.
type UpdateProgress struct {
	Step string `json:"step"`
	// Since is when the step began.
	Since time.Time `json:"since"`
	// Done and Total are the download's bytes, and Rate its bytes a second
	// over the last seconds; 0 when they are not known.
	Done  int64 `json:"done_bytes"`
	Total int64 `json:"total_bytes,omitempty"`
	Rate  int64 `json:"bytes_per_second,omitempty"`
	// IdleSeconds is how long the download has brought nothing.
	IdleSeconds int64 `json:"idle_seconds,omitempty"`
	// Cancellable: stopping now leaves everything as it was.
	Cancellable bool `json:"cancellable,omitempty"`
	// Connecting: the download has asked GitHub and no byte has come yet.
	Connecting bool `json:"connecting,omitempty"`
	// Note says how it is downloaded when that is not the usual way
	// ("Homebrew downloads it: …").
	Note string `json:"note,omitempty"`
}

// UpdateJob is the running or last upgrade: the tap's newest formula, then
// brew upgrade.
type UpdateJob struct {
	Running bool       `json:"running"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	// Log is what brew printed (its last 64 KiB).
	Log   string `json:"log"`
	Error string `json:"error,omitempty"`
	// Cancelled: the user stopped it before anything was installed.
	Cancelled bool `json:"cancelled,omitempty"`
	// Installed is the version brew put on disk, when it changed.
	Installed string `json:"installed,omitempty"`
}

// UpdateResponse is the body of GET /v1/update.
type UpdateResponse struct {
	Update Update     `json:"update"`
	Job    *UpdateJob `json:"job,omitempty"`
}

// Backend is what the API serves. The daemon implements it.
type Backend interface {
	Status(ctx context.Context) (Status, error)
}

// Error is the body of every error response.
type Error struct {
	Error string `json:"error"`
}

// Route is an API route a daemon service adds (see daemon.Router).
type Route struct {
	// Pattern is a ServeMux pattern with a method: "GET /v1/hosts".
	Pattern string
	Handler http.Handler
	// SocketOnly keeps the route off the HTTP address. Every HTTP route is
	// behind the dashboard session (internal/web), as well as the Host
	// allowlist and cross-origin check (ForHTTP), so routes a dashboard
	// screen needs go there, including ones that change things. SocketOnly
	// is for what the browser must not do: routes that carry secrets in
	// (a prompt's password answer) or run commands only the CLI should.
	SocketOnly bool
}

type stillAuthorizedKey struct{}

// WithStillAuthorized gives a long-lived request (an event stream) a way to
// ask whether whoever opened it may still see it: internal/web adds one
// that checks the dashboard session again.
func WithStillAuthorized(ctx context.Context, f func(context.Context) bool) context.Context {
	return context.WithValue(ctx, stillAuthorizedKey{}, f)
}

// StillAuthorized runs the check WithStillAuthorized added; without one
// (the socket, which only the user can open) it is true.
func StillAuthorized(ctx context.Context) bool {
	f, ok := ctx.Value(stillAuthorizedKey{}).(func(context.Context) bool)
	return !ok || f(ctx)
}

// NewHandler returns the API routes for the unix socket: every route.
func NewHandler(b Backend, routes ...Route) http.Handler { return newHandler(b, routes, true) }

// NewHTTPHandler returns the routes for the loopback HTTP address: those not
// marked SocketOnly. Wrap it in ForHTTP.
func NewHTTPHandler(b Backend, routes ...Route) http.Handler { return newHandler(b, routes, false) }

type viaHTTPKey struct{}

// ViaHTTP reports whether the request came in on the loopback HTTP address
// (the dashboard) rather than the unix socket. A route on both uses it to
// apply the dashboard's stricter rules (e.g. /v1/prompts answers).
func ViaHTTP(ctx context.Context) bool {
	v, _ := ctx.Value(viaHTTPKey{}).(bool)
	return v
}

func newHandler(b Backend, routes []Route, socket bool) http.Handler {
	h := newMux(b, routes, socket)
	if socket {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), viaHTTPKey{}, true)))
	})
}

func newMux(b Backend, routes []Route, socket bool) http.Handler {
	mux := http.NewServeMux()
	for _, r := range routes {
		if socket || !r.SocketOnly {
			mux.Handle(r.Pattern, r.Handler)
		}
	}
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		st, err := b.Status(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, Error{err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	return jsonErrors(mux)
}

// jsonErrors lets mux answer unknown paths (404) and wrong methods (405, with
// its Allow header) but sends the body as an Error.
func jsonErrors(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r) // through the mux, so r.PathValue works
			return
		}
		cw := &codeWriter{ResponseWriter: w, code: http.StatusNotFound}
		h.ServeHTTP(cw, r)
		writeJSON(w, cw.code, Error{http.StatusText(cw.code) + ": " + r.Method + " " + r.URL.Path})
	})
}

// codeWriter keeps the status code and headers a handler sets and drops its
// body.
type codeWriter struct {
	http.ResponseWriter
	code int
}

func (c *codeWriter) WriteHeader(code int)        { c.code = code }
func (c *codeWriter) Write(b []byte) (int, error) { return len(b), nil }

// DefaultHosts are the Host names the HTTP API always answers to.
var DefaultHosts = []string{"localhost", "127.0.0.1", "::1"}

// ForHTTP wraps the API for the loopback HTTP listener, which a browser can
// reach:
//   - the Host header must be one of DefaultHosts or extraHosts (names set
//     in config, the listen address), so a web page cannot reach the daemon
//     through DNS rebinding;
//   - non-safe methods (POST, PUT, DELETE…) from another origin are refused
//     (http.CrossOriginProtection: Sec-Fetch-Site, or Origin against Host),
//     so a web page cannot make the browser send writes (CSRF);
//   - X-Forwarded-* headers reach next only on a request for a name in
//     extraHosts (ferrybox.localhost behind a local proxy): the direct
//     addresses, localhost and loopback IPs, have no proxy in front, so
//     there the headers are the client's own words and are dropped.
//
// What a trusted X-Forwarded-Proto decides is only the session cookie's name
// and its Secure flag (internal/web). A program that connects to the port
// with a made-up Host and header gains nothing by it.
//
// It is not authentication: internal/web puts the routes behind the
// dashboard password.
func ForHTTP(next http.Handler, extraHosts []string) http.Handler {
	allowed := map[string]bool{}
	proxied := map[string]bool{} // names a local proxy may serve
	for _, h := range DefaultHosts {
		allowed[h] = true
	}
	for _, h := range extraHosts {
		h = normalizeHost(h)
		if !allowed[h] && net.ParseIP(h) == nil {
			proxied[h] = true
		}
		allowed[h] = true
	}
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusForbidden, Error{"cross-origin request refused"})
	}))
	protected := cop.Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := normalizeHost(r.Host)
		if !allowed[host] {
			writeJSON(w, http.StatusForbidden, Error{"host not allowed"})
			return
		}
		if !proxied[host] {
			if r2 := withoutForwarded(r); r2 != r {
				r = r2.WithContext(context.WithValue(r2.Context(), droppedKey{}, r.Header))
			}
		}
		protected.ServeHTTP(w, r)
	})
}

type droppedKey struct{}

// ForwardedHeaders is where to look for what a proxy says about the original
// request, also when ForHTTP dropped it. It can be the client's own words, so
// only ever refuse by it.
func ForwardedHeaders(r *http.Request) http.Header {
	if h, ok := r.Context().Value(droppedKey{}).(http.Header); ok {
		return h
	}
	return r.Header
}

// withoutForwarded is r without the headers a proxy describes the original
// request with.
func withoutForwarded(r *http.Request) *http.Request {
	forwarded := func(k string) bool { return k == "Forwarded" || strings.HasPrefix(k, "X-Forwarded-") }
	for k := range r.Header {
		if forwarded(k) {
			r2 := new(http.Request)
			*r2 = *r
			r2.Header = r.Header.Clone()
			maps.DeleteFunc(r2.Header, func(k string, _ []string) bool { return forwarded(k) })
			return r2
		}
	}
	return r
}

// normalizeHost drops the port, IPv6 brackets, case and a trailing dot.
func normalizeHost(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
}

// WriteJSON writes v as a JSON response; services use it for their routes.
func WriteJSON(w http.ResponseWriter, code int, v any) { writeJSON(w, code, v) }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}
