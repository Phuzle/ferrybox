package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/notify/notifier"
)

// ListResponse is the body of GET /v1/notifications.
type ListResponse struct {
	Notifications []Notification `json:"notifications"`
	// Unread counts the open notifications not yet read (the bell's badge).
	Unread int `json:"unread"`
}

// PrefsResponse is the body of GET and PUT /v1/notifications/prefs.
type PrefsResponse struct {
	Prefs []Pref `json:"prefs"`
}

// streamPing is how often an idle stream sends a comment, so proxies keep it.
var streamPing = 25 * time.Second

// Routes implements daemon.Router. They are on the HTTP address too, behind
// the dashboard password: the bell reads, marks and dismisses them. Nothing
// here runs a command or reaches outside the workspace database.
//
//	GET  /v1/notifications                ?dismissed=1 includes dismissed ones; ?limit=N (default 100, max 1000)
//	POST /v1/notifications/{id}/read      also /v1/notifications/read-all
//	POST /v1/notifications/{id}/dismiss   also /v1/notifications/dismiss-all
//	GET  /v1/notifications/stream         server-sent events, "notification" with a Notification, for toasts,
//	                                      "change" with a Change (what to ask again for) and "show" with a Show
//	POST /v1/tabs/show           from the notification app: {"path": "/alerts/now"} -> {"url": "…"}, the tab that shows it
//	POST /v1/tabs/show/{id}      from a tab: {"url": "…"}, it does; 409 when another one was faster
//	GET  /v1/notifications/prefs
//	PUT  /v1/notifications/prefs          {"host.up": "off", ...}
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/notifications", Handler: http.HandlerFunc(s.serveList)},
		{Pattern: "POST /v1/notifications/{id}/read", Handler: s.serveMark(s.MarkRead)},
		{Pattern: "POST /v1/notifications/{id}/dismiss", Handler: s.serveMark(s.Dismiss)},
		{Pattern: "POST /v1/notifications/read-all", Handler: s.serveMark(s.MarkRead)},
		{Pattern: "POST /v1/notifications/dismiss-all", Handler: s.serveMark(s.Dismiss)},
		{Pattern: "GET /v1/notifications/stream", Handler: http.HandlerFunc(s.serveStream)},
		{Pattern: "POST " + notifier.ShowRoute, Handler: http.HandlerFunc(s.serveShow), SocketOnly: true},
		{Pattern: "POST " + notifier.ShowRoute + "/{id}", Handler: http.HandlerFunc(s.serveTake)},
		{Pattern: "GET /v1/notifications/prefs", Handler: http.HandlerFunc(s.servePrefs)},
		{Pattern: "PUT /v1/notifications/prefs", Handler: http.HandlerFunc(s.servePutPrefs)},
	}
}

func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrNotRunning), errors.Is(err, ErrTooManyStreams):
		code = http.StatusServiceUnavailable
	}
	api.WriteJSON(w, code, api.Error{Error: err.Error()})
}

func (s *Service) serveList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > keepMax {
			api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: fmt.Sprintf("limit must be 1 to %d", keepMax)})
			return
		}
		limit = n
	}
	list, unread, err := s.List(r.Context(), q.Get("dismissed") == "1", limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, ListResponse{Notifications: list, Unread: unread})
}

// serveMark runs fn on the {id} of the path, or on every open notification
// for the -all routes.
func (s *Service) serveMark(fn func(ctx context.Context, id int64) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id int64
		if v := r.PathValue("id"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n <= 0 {
				api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: "bad notification id"})
				return
			}
			id = n
		}
		if err := fn(r.Context(), id); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *Service) servePrefs(w http.ResponseWriter, r *http.Request) {
	p, err := s.Prefs(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, PrefsResponse{Prefs: p})
}

func (s *Service) servePutPrefs(w http.ResponseWriter, r *http.Request) {
	var modes map[Kind]Mode
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&modes); err != nil || len(modes) == 0 {
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: `the body must be {"<kind>": "off" | "in-app" | "alert", ...}`})
		return
	}
	if err := s.SetPrefs(r.Context(), modes); err != nil {
		if errors.Is(err, ErrNotRunning) {
			writeErr(w, err)
			return
		}
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: err.Error()})
		return
	}
	s.servePrefs(w, r)
}

// streamWrite bounds one write to a stream, so a client that stopped
// reading cannot hold a handler (and the daemon's shutdown) up.
var streamWrite = 10 * time.Second

// serveStream sends each new notification as a server-sent event until the
// client goes, the service stops, the daemon begins to shut down, or (on
// the dashboard) the session ends: it is checked again on every ping, so
// signing out or a new password ends the stream within streamPing.
func (s *Service) serveStream(w http.ResponseWriter, r *http.Request) {
	c, unsub, err := s.subscribe()
	if err != nil {
		writeErr(w, err)
		return
	}
	defer unsub()
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(format string, args ...any) bool {
		rc.SetWriteDeadline(time.Now().Add(streamWrite)) // ErrNotSupported: nothing to bound
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("retry: 5000\n: ferrybox notifications\n\n") {
		return
	}
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-closing:
			return
		case <-ping.C:
			if !api.StillAuthorized(r.Context()) || !send(": ping\n\n") {
				return
			}
		case item, ok := <-c:
			if !ok {
				return
			}
			if item.change != nil {
				// No id: a change is not kept, so there is nothing to
				// catch up on after a reconnect.
				b, err := json.Marshal(item.change)
				if err != nil || !send("event: change\ndata: %s\n\n", b) {
					return
				}
				continue
			}
			if item.show != nil {
				b, err := json.Marshal(item.show)
				if err != nil || !send("event: show\ndata: %s\n\n", b) {
					return
				}
				continue
			}
			b, err := json.Marshal(item.n)
			if err != nil || !send("event: notification\nid: %d\ndata: %s\n\n", item.n.ID, b) {
				return
			}
		}
	}
}
