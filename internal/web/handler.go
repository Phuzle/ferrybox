package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// CookieName is the session cookie over plain HTTP. Over HTTPS it is
// SecureCookieName: the __Host- prefix makes the browser refuse it unless it
// is Secure, for this host only and path /, so a page served over plain HTTP
// (another localhost port, say) cannot set or replace it. Over HTTPS only
// SecureCookieName is read. Both carry the namespace (ferrybox_session,
// ferrybox-dev_session): browsers keep cookies per host, not per port, so
// the installed ferrybox and a development build on 127.0.0.1 would
// otherwise replace each other's session.
var (
	CookieName       = ns.CookieName(ns.Name())
	SecureCookieName = "__Host-" + CookieName
)

// SessionInfo is the body of GET /v1/auth/session.
type SessionInfo struct {
	Authenticated bool `json:"authenticated"`
	PasswordSet   bool `json:"password_set"`
	// Program names the ferrybox that asks: its namespace. Anyone may read
	// it, so it has no path (/v1/status has the whole command).
	Program string `json:"program"`
}

// LoginRequest is the body of POST /v1/auth/login.
type LoginRequest struct {
	Password string `json:"password"`
}

// Handler is the loopback HTTP listener's handler (wrap it in api.ForHTTP):
//   - /v1/auth/session, /v1/auth/login and /v1/auth/logout, open to all;
//   - the rest of /v1/ for a signed-in browser only, else 401: the password
//     and the sessions (passwordRoutes), then apiHandler;
//   - everything else from app, the built dashboard, with index.html for
//     paths that are not files (the app's own routes). A nil app serves a
//     page that says how to build it.
func Handler(apiHandler http.Handler, a *Auth, app fs.FS) http.Handler {
	auth := http.NewServeMux()
	auth.HandleFunc("GET /v1/auth/session", func(w http.ResponseWriter, r *http.Request) {
		set, err := a.PasswordSet(r.Context())
		if err != nil {
			api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
			return
		}
		ok, err := signedIn(a, r)
		if err != nil {
			api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
			return
		}
		api.WriteJSON(w, http.StatusOK, SessionInfo{Authenticated: ok, PasswordSet: set, Program: ns.Name()})
	})
	auth.HandleFunc("POST /v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var req LoginRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: "the body must be {\"password\": \"…\"}"})
			return
		}
		token, err := a.Login(WithClient(r.Context(), r.RemoteAddr), req.Password)
		switch {
		case errors.Is(err, ErrWrongPassword):
			api.WriteJSON(w, http.StatusUnauthorized, api.Error{Error: err.Error()})
			return
		case errors.Is(err, ErrNoPassword):
			api.WriteJSON(w, http.StatusConflict, api.Error{Error: err.Error()})
			return
		case errors.Is(err, ErrTooManyTries):
			w.Header().Set("Retry-After", strconv.Itoa(int(failWindow/time.Second)))
			api.WriteJSON(w, http.StatusTooManyRequests, api.Error{Error: err.Error()})
			return
		case err != nil:
			api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
			return
		}
		// Signing in again ends the session the browser had.
		if c, err := r.Cookie(cookieName(r)); err == nil {
			if err := a.Logout(r.Context(), c.Value); err != nil {
				a.Log.Warn("dashboard sign-in: ending the old session", "err", err)
			}
		}
		http.SetCookie(w, sessionCookie(r, token, int(SessionMax/time.Second)))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	})
	auth.HandleFunc("POST /v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(cookieName(r)); err == nil {
			if err := a.Logout(r.Context(), c.Value); err != nil {
				api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
				return
			}
		}
		http.SetCookie(w, sessionCookie(r, "", -1))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	})

	mine := passwordRoutes(a)
	static := appHandler(app)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if h, pattern := auth.Handler(r); pattern != "" {
			h.ServeHTTP(w, r)
			return
		}
		switch {
		case p == "/v1" || strings.HasPrefix(p, "/v1/"):
			ok, err := signedIn(a, r)
			if err != nil {
				api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
				return
			}
			if !ok {
				api.WriteJSON(w, http.StatusUnauthorized, api.Error{Error: "sign in to the dashboard first"})
				return
			}
			if h, pattern := mine.Handler(r); pattern != "" {
				h.ServeHTTP(w, r)
				return
			}
			// Long-lived responses check the session again (see api.StillAuthorized).
			r = r.WithContext(api.WithStillAuthorized(r.Context(), func(ctx context.Context) bool {
				ok, err := signedIn(a, r.WithContext(ctx))
				return err == nil && ok
			}))
			// And some routes ask for the password again (PasswordAgain).
			apiHandler.ServeHTTP(w, r.WithContext(withAuth(r.Context(), a)))
		default:
			static.ServeHTTP(w, r)
		}
	})
}

func signedIn(a *Auth, r *http.Request) (bool, error) {
	c, err := r.Cookie(cookieName(r))
	if err != nil {
		return false, nil
	}
	return a.Session(r.Context(), c.Value)
}

// overHTTPS says whether the browser reached the daemon over HTTPS:
// directly, or through a local proxy that says so.
func overHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// cookieName is the session cookie's name for r's scheme.
func cookieName(r *http.Request) string {
	if overHTTPS(r) {
		return SecureCookieName
	}
	return CookieName
}

// sessionCookie is Secure, and named SecureCookieName, over HTTPS.
func sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     cookieName(r),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   overHTTPS(r),
	}
}

// csp lets the app load only its own files. Inline styles are allowed for
// the positions Radix sets on popovers and tooltips. A form may go to the two
// pages of GitHub where an App is made from a manifest (Apps, Code and
// images), and nowhere else.
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self' https://github.com/settings/apps/new https://github.com/organizations/; frame-ancestors 'none'"

func securityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
}

// notBuilt is served when the binary was built without the dashboard.
const notBuilt = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>ferrybox</title></head>
<body style="font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;line-height:1.5">
<h1 style="font-size:1.25rem">This ferrybox was built without its dashboard</h1>
<p>Build it with <code>bun install</code> and <code>bun run build</code> in <code>web/</code>, then build ferrybox again.
The API under <code>/v1/</code> and the CLI work without it.</p></body></html>
`

func appHandler(app fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w.Header())
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if app == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			io.WriteString(w, notBuilt)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if fi, err := fs.Stat(app, name); err == nil && fi.Mode().IsRegular() {
				if strings.HasPrefix(name, "assets/") {
					// Vite puts a content hash in these names.
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				http.ServeFileFS(w, r, app, name)
				return
			}
			if strings.HasPrefix(name, "assets/") || path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		// The app's own routes (/ssh/hosts…) get index.html.
		index, err := fs.ReadFile(app, "index.html")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if r.Method == http.MethodGet {
			w.Write(index)
		}
	})
}
