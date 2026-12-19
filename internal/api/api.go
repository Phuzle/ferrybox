package api

import (
	"context"
	"encoding/json"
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
	Namespace     string    `json:"namespace"`
	PID           int       `json:"pid"`
	StartedAt     time.Time `json:"started_at"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	Workspace     string    `json:"workspace"`
	Socket        string    `json:"socket"`
	HTTPAddr      string    `json:"http_addr"`
	// Schema is the applied migration version of each database domain.
	Schema map[string]int `json:"schema"`
	// Terminal and HoldFor are config.json's settings of those names (the
	// dashboard's Settings show them).
	Terminal string `json:"terminal"`
	HoldFor  string `json:"hold_for"`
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
//     so a web page cannot make the browser send writes (CSRF).
//
// It is not authentication: internal/web puts the routes behind the
// dashboard password.
func ForHTTP(next http.Handler, extraHosts []string) http.Handler {
	allowed := map[string]bool{}
	for _, h := range append(append([]string(nil), DefaultHosts...), extraHosts...) {
		allowed[normalizeHost(h)] = true
	}
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusForbidden, Error{"cross-origin request refused"})
	}))
	protected := cop.Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[normalizeHost(r.Host)] {
			writeJSON(w, http.StatusForbidden, Error{"host not allowed"})
			return
		}
		protected.ServeHTTP(w, r)
	})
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
