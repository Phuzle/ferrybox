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
	Version       string    `json:"version"`
	Commit        string    `json:"commit"`
	PID           int       `json:"pid"`
	StartedAt     time.Time `json:"started_at"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	Workspace     string    `json:"workspace"`
	Socket        string    `json:"socket"`
	HTTPAddr      string    `json:"http_addr"`
	// Schema is the applied migration version of each database domain.
	Schema map[string]int `json:"schema"`
}

// Backend is what the API serves. The daemon implements it.
type Backend interface {
	Status(ctx context.Context) (Status, error)
}

// Error is the body of every error response.
type Error struct {
	Error string `json:"error"`
}

// NewHandler returns the API routes. The daemon serves the same handler on
// the unix socket and, wrapped in LocalOnly, on the loopback HTTP address.
func NewHandler(b Backend) http.Handler {
	mux := http.NewServeMux()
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

// LocalOnly refuses requests whose Host header is not a loopback address or
// a .localhost name, so a web page cannot reach the daemon through DNS
// rebinding. It is not authentication: the dashboard password comes later.
func LocalOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLocalHost(r.Host) {
			writeJSON(w, http.StatusForbidden, Error{"host not allowed"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLocalHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}
