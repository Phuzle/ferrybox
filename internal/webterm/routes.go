package webterm

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/web"
)

// KeyHeader carries the key that unlock gave the page. The session cookie is
// not enough: other programs on this computer can get at a browser's cookies
// for localhost, as they are the same for every port.
const KeyHeader = "Ferrybox-Terminal-Key"

const (
	maxInput = 64 << 10 // one request's keys, or a piece of a long paste
	maxChunk = 48 << 10 // one event's output
	maxBody  = 16 << 10
)

var (
	// tick is how often a stream looks whether it may go on.
	tick = 5 * time.Second
	// streamWrite bounds one write, so a page that stopped reading does not
	// hold a stream.
	streamWrite = 10 * time.Second
	// busyAfter is how long input waits for the program to read what came
	// before.
	busyAfter = 10 * time.Second
)

// Error is the body of an error. Code says what the dashboard does about it:
// locked, ended, too_many, not_here or busy.
type Error struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// List is the body of GET /v1/terminals.
type List struct {
	Available bool `json:"available"`
	// Reason says why terminals are not available.
	Reason        string     `json:"reason"`
	UnlockedUntil *time.Time `json:"unlocked_until"`
	Terminals     []Terminal `json:"terminals"`
}

// Unlocked is the body of the answer to POST /v1/terminals/unlock.
type Unlocked struct {
	UnlockedUntil time.Time `json:"unlocked_until"`
	// Key is for this page alone: it sends it as KeyHeader.
	Key string `json:"key"`
}

// Routes implements daemon.Router. The unix socket gets the same routes and
// is refused by each: a shell has `ferrybox ssh`.
func (s *Service) Routes() []api.Route {
	on := func(pattern string, h func(http.ResponseWriter, *http.Request, web.SessionRef) error) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ref, why := s.asks(r)
			if why != "" {
				api.WriteJSON(w, http.StatusForbidden, Error{why, "not_here"})
				return
			}
			if err := h(w, r, ref); err != nil {
				s.fail(w, err)
			}
		})}
	}
	return []api.Route{
		{Pattern: "GET /v1/terminals", Handler: http.HandlerFunc(s.serveList)},
		on("POST /v1/terminals/unlock", s.serveUnlock),
		on("POST /v1/terminals/lock", func(w http.ResponseWriter, _ *http.Request, ref web.SessionRef) error {
			s.lock(ref)
			w.WriteHeader(http.StatusNoContent)
			return nil
		}),
		on("POST /v1/terminals", s.serveOpen),
		on("GET /v1/terminals/{id}/stream", s.serveStream),
		on("POST /v1/terminals/{id}/input", s.serveInput),
		on("POST /v1/terminals/{id}/resize", s.serveResize),
		on("DELETE /v1/terminals/{id}", func(w http.ResponseWriter, r *http.Request, ref web.SessionRef) error {
			if err := s.close(ref, r.PathValue("id")); err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}),
	}
}

// asks is the session that r came with, or why terminals are not for it.
func (s *Service) asks(r *http.Request) (ref web.SessionRef, why string) {
	ref, ok := web.SessionOf(r)
	switch {
	case !ok:
		return ref, "terminals are for the dashboard: use `ferrybox ssh`"
	case !supported:
		return ref, "Terminals in the dashboard do not work on Windows yet. Use Open in terminal."
	case !fromHere(r):
		return ref, "Terminals open only on the computer that ferrybox runs on, at a localhost address."
	}
	return ref, ""
}

// fromHere says whether r comes from a browser on this computer: the page's
// address is a local one, and so is every address the request passed. A
// tunnel from another computer that does not say what it is looks the same;
// the password is what stands in its way.
func fromHere(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if host != "localhost" && !strings.HasSuffix(host, ".localhost") && !loopback(host) {
		return false
	}
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !loopback(h) {
		return false
	}
	// A proxy or tunnel on this computer says who asked it, whatever name it
	// asks for.
	h := api.ForwardedHeaders(r)
	if h.Get("Forwarded") != "" {
		return false // rare, and not worth reading
	}
	for _, v := range append(h.Values("X-Forwarded-For"), h.Values("X-Real-Ip")...) {
		for _, ip := range strings.Split(v, ",") {
			if !loopback(strings.TrimSpace(ip)) {
				return false
			}
		}
	}
	return true
}

func loopback(ip string) bool {
	p := net.ParseIP(ip)
	return p != nil && p.IsLoopback()
}

func keyOf(r *http.Request) string { return r.Header.Get(KeyHeader) }

type badRequest struct{ error }

func (s *Service) fail(w http.ResponseWriter, err error) {
	code, word := http.StatusInternalServerError, ""
	var bad badRequest
	switch {
	case errors.Is(err, errLocked):
		code, word = http.StatusLocked, "locked"
	case errors.Is(err, errEnded):
		code, word = http.StatusConflict, "ended"
	case errors.Is(err, errNotFound), errors.Is(err, errNoHost):
		code = http.StatusNotFound
	case errors.Is(err, errTooMany):
		code, word = http.StatusTooManyRequests, "too_many"
	case errors.Is(err, errBusy):
		code, word = http.StatusServiceUnavailable, "busy"
	case errors.Is(err, errStopping):
		code = http.StatusServiceUnavailable
	case errors.As(err, &bad):
		code = http.StatusBadRequest
	}
	api.WriteJSON(w, code, Error{err.Error(), word})
}

var (
	errNoHost = errors.New("no such host in the ssh config")
	errBusy   = errors.New("the program in this terminal is not reading its input")
)

// decode reads a small JSON body. Its errors do not quote what was sent,
// which can be a password.
func decode(w http.ResponseWriter, r *http.Request, v any, want string) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest{errors.New("the body must be " + want)}
	}
	return nil
}

func (s *Service) serveList(w http.ResponseWriter, r *http.Request) {
	ref, why := s.asks(r)
	if why != "" {
		api.WriteJSON(w, http.StatusOK, List{Reason: why, Terminals: []Terminal{}})
		return
	}
	terms, until := s.list(ref, keyOf(r))
	api.WriteJSON(w, http.StatusOK, List{Available: true, UnlockedUntil: until, Terminals: terms})
}

func (s *Service) serveUnlock(w http.ResponseWriter, r *http.Request, ref web.SessionRef) error {
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &req, `{"password": "…"}`); err != nil {
		return err
	}
	if !web.PasswordAgain(w, r, req.Password) {
		return nil
	}
	key, until, err := s.unlock(ref)
	if err != nil {
		return err
	}
	s.log.Info("terminals unlocked in the dashboard", "client", r.RemoteAddr)
	api.WriteJSON(w, http.StatusOK, Unlocked{until, key})
	return nil
}

type sizeRequest struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

func (q sizeRequest) size() (winsize, error) {
	if q.Cols < 1 || q.Rows < 1 || q.Cols > 1000 || q.Rows > 1000 {
		return winsize{}, badRequest{errors.New("cols and rows are from 1 to 1000")}
	}
	return winsize{uint16(q.Cols), uint16(q.Rows)}, nil
}

func (s *Service) serveOpen(w http.ResponseWriter, r *http.Request, ref web.SessionRef) error {
	var req struct {
		Host string `json:"host"`
		sizeRequest
	}
	if err := decode(w, r, &req, `{"host": "…", "cols": 80, "rows": 24}`); err != nil {
		return err
	}
	size, err := req.size()
	if err != nil {
		return err
	}
	known, err := s.HasHost(req.Host)
	if err != nil {
		return err
	}
	if !known {
		return errNoHost
	}
	t, err := s.open(ref, keyOf(r), req.Host, size)
	if err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusCreated, t)
	return nil
}

// OpenRemote opens a terminal for r's page, as POST /v1/terminals does
// (the same session, unlock key, limits and "only on this computer" rule),
// that logs in to host and runs remote there with a terminal. remote is one
// line for the host's shell, every word quoted. It writes the answer: 201
// with the terminal, or the error. cols and rows of 0 are 80 by 24.
func (s *Service) OpenRemote(w http.ResponseWriter, r *http.Request, host, remote string, cols, rows int) {
	ref, why := s.asks(r)
	if why != "" {
		api.WriteJSON(w, http.StatusForbidden, Error{why, "not_here"})
		return
	}
	if err := s.openRemote(w, r, ref, host, remote, cols, rows); err != nil {
		s.fail(w, err)
	}
}

func (s *Service) openRemote(w http.ResponseWriter, r *http.Request, ref web.SessionRef, host, remote string, cols, rows int) error {
	if s.SSHRemote == nil {
		api.WriteJSON(w, http.StatusNotImplemented, Error{"Terminals in a container are not offered here.", "not_offered"})
		return nil
	}
	if cols == 0 && rows == 0 {
		cols, rows = 80, 24
	}
	size, err := sizeRequest{Cols: cols, Rows: rows}.size()
	if err != nil {
		return err
	}
	known, err := s.HasHost(host)
	if err != nil {
		return err
	}
	if !known {
		return errNoHost
	}
	t, err := s.openWith(ref, keyOf(r), host, size, func() (Command, error) { return s.SSHRemote(s.ws, host, remote) })
	if err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusCreated, t)
	return nil
}

func (s *Service) serveResize(w http.ResponseWriter, r *http.Request, ref web.SessionRef) error {
	var req sizeRequest
	if err := decode(w, r, &req, `{"cols": 80, "rows": 24}`); err != nil {
		return err
	}
	size, err := req.size()
	if err != nil {
		return err
	}
	t, _, err := s.use(ref, keyOf(r), r.PathValue("id"), false)
	if err != nil {
		return err
	}
	if err := t.resize(size); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// reply matches what a terminal sends by itself: answers to a program that
// asks for the cursor's place, the colours or the terminal's kind, and word
// that the window got or lost the focus. A program that keeps asking must not
// keep the terminals unlocked.
var reply = regexp.MustCompile(`^(?:\x1b\[[?>=]?[\d;]*\$?[Rcnty]|\x1b\[\?\d+u|\x1b\[[IO]|\x1b[P\]_][^\x07\x1b]*(?:\x07|\x1b\\))+$`)

func (s *Service) serveInput(w http.ResponseWriter, r *http.Request, ref web.SessionRef) error {
	id, key := r.PathValue("id"), keyOf(r)
	if _, _, err := s.use(ref, key, id, false); err != nil {
		return err
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInput))
	if err != nil {
		return badRequest{fmt.Errorf("at most %d bytes at a time", maxInput)}
	}
	// Once more: the body can have taken its time.
	t, u, err := s.use(ref, key, id, len(b) > 0 && !reply.Match(b))
	if err != nil {
		return err
	}
	if t.hasEnded() {
		return errEnded
	}
	if len(b) > 0 {
		wait := time.NewTimer(busyAfter)
		defer wait.Stop()
		select {
		case t.input <- piece{b, func() bool { return s.isOpen(u) }}:
		case <-u.over:
			return errLocked
		case <-t.over:
			return errEnded
		case <-t.gone:
			return errNotFound
		case <-wait.C:
			return errBusy
		case <-s.closing:
			return errStopping
		case <-r.Context().Done():
			return errBusy
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// serveStream sends a terminal's output as server-sent events until it ends,
// it is locked or closed, the session is over, or the page goes.
func (s *Service) serveStream(w http.ResponseWriter, r *http.Request, ref web.SessionRef) error {
	id, key := r.PathValue("id"), keyOf(r)
	var from int64
	v := r.Header.Get("Last-Event-ID") // the browser's own reconnect
	if v == "" {
		v = r.URL.Query().Get("from")
	}
	if v != "" {
		var err error
		if from, err = strconv.ParseInt(v, 10, 64); err != nil || from < 0 {
			return badRequest{errors.New("from is a number of bytes")}
		}
	}
	t, _, err := s.use(ref, key, id, false)
	if err != nil {
		return err
	}

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	send := func(format string, args ...any) bool {
		rc.SetWriteDeadline(time.Now().Add(streamWrite)) // ErrNotSupported: nothing to bound
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	check := time.NewTicker(tick)
	defer check.Stop()
	said := false // the start event
	for {
		// Before every piece of output: is it still unlocked, and still there?
		if _, _, err := s.use(ref, key, id, false); errors.Is(err, errLocked) {
			send("event: locked\ndata: {}\n\n")
			return nil
		} else if err != nil {
			return nil
		}
		first, out, ended, code, changed := t.next(from, maxChunk)
		if !said || first != from {
			if !send("retry: 1000\nevent: start\ndata: {\"from\": %d}\n\n", first) {
				return nil
			}
			said, from = true, first
		}
		if len(out) > 0 {
			from += int64(len(out))
			if !send("event: out\nid: %d\ndata: %s\n\n", from, base64.StdEncoding.EncodeToString(out)) {
				return nil
			}
		}
		if ended {
			send("event: end\ndata: {\"exit_code\": %d}\n\n", code)
			return nil
		}
		if len(out) > 0 {
			select {
			case <-s.closing: // also when there is always more to send
				return nil
			default:
			}
			continue
		}
		select {
		case <-changed:
		case <-t.gone:
			return nil
		case <-s.closing:
			return nil
		case <-r.Context().Done():
			return nil
		case <-check.C:
			if !api.StillAuthorized(r.Context()) || !send(": ping\n\n") {
				return nil
			}
		}
	}
}
