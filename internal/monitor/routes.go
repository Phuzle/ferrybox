package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Routes implements daemon.Router.
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/monitor", Handler: http.HandlerFunc(s.serveList)},
		{Pattern: "GET /v1/monitor/{host}", Handler: s.of(s.serveHost)},
		{Pattern: "GET /v1/monitor/{host}/check", Handler: http.HandlerFunc(s.serveCheck)},
		{Pattern: "POST /v1/monitor/{host}", Handler: http.HandlerFunc(s.serveOn)},
		{Pattern: "DELETE /v1/monitor/{host}", Handler: s.of(s.serveOff)},
		{Pattern: "GET /v1/monitor/{host}/job", Handler: http.HandlerFunc(s.serveJob)},
		{Pattern: "POST /v1/monitor/{host}/collect", Handler: s.of(s.serveCollect)},
		{Pattern: "GET /v1/monitor/{host}/history", Handler: s.of(s.serveHistory)},
		{Pattern: "GET /v1/monitor/{host}/events", Handler: s.of(s.serveEvents)},
	}
}

func (s *Service) answer(w http.ResponseWriter, err error) {
	var r *refusal
	switch {
	case errors.As(err, &r):
		api.WriteJSON(w, r.status, r.Refusal)
	case errors.Is(err, confirm.ErrStale):
		api.WriteJSON(w, http.StatusConflict, Refusal{"That question is out of date. Look again, and decide anew.", "confirm_stale"})
	case errors.Is(err, context.Canceled):
		api.WriteJSON(w, http.StatusServiceUnavailable, Refusal{"It was cut off.", "canceled"})
	default:
		s.log.Error("monitor: a request failed", "err", err)
		api.WriteJSON(w, http.StatusInternalServerError, Refusal{"ferrybox could not read what it keeps: " + clean(err.Error(), 200), "failed"})
	}
}

// of finds the server that a route is about.
func (s *Service) of(do func(w http.ResponseWriter, r *http.Request, b *box) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.PathValue("host")
		b := s.box(host)
		if b == nil {
			if sshm.ValidHost(host) != nil {
				host = "This host"
			}
			s.answer(w, refuse(http.StatusNotFound, "not_monitored", "%s is not monitored.", host))
			return
		}
		if err := do(w, r, b); err != nil {
			s.answer(w, err)
		}
	})
}

func (s *Service) serveList(w http.ResponseWriter, _ *http.Request) {
	api.WriteJSON(w, http.StatusOK, HostList{s.Hosts()})
}

func (s *Service) serveHost(w http.ResponseWriter, r *http.Request, b *box) error {
	if r.URL.Query().Get("watch") == "1" {
		s.watch(b)
	}
	api.WriteJSON(w, http.StatusOK, s.view(b))
	return nil
}

func (s *Service) serveCheck(w http.ResponseWriter, r *http.Request) {
	c, err := s.Check(r.Context(), r.PathValue("host"))
	if err != nil {
		s.answer(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, c)
}

// Check looks whether a server can be monitored. A server that cannot be
// asked is an answer too.
func (s *Service) Check(ctx context.Context, host string) (Check, error) {
	if _, err := s.known(host); err != nil {
		return Check{}, err
	}
	l, err := s.lookAt(ctx, host)
	if ctx.Err() != nil {
		return Check{}, ctx.Err()
	}
	if l.Files == nil {
		l.Files = []File{}
	}
	if r := (*refusal)(nil); errors.As(err, &r) {
		return Check{Code: r.Code, Reason: r.Error(), Files: l.Files}, nil
	}
	if err != nil {
		code, why := sshProblem(host, err)
		return Check{Code: code, Reason: why + ".", Files: l.Files}, nil
	}
	if other := s.sameServer(host, l); other != "" && l.Can {
		l.Can, l.Code = false, CodeSame
		l.Reason = fmt.Sprintf("%s is the same server as %s, which is monitored already.", host, other)
	}
	return l.Check, nil
}

func (s *Service) serveOn(w http.ResponseWriter, r *http.Request) {
	var in SwitchOn
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in)
	if err != nil && !errors.Is(err, io.EOF) {
		s.answer(w, refuse(http.StatusBadRequest, "bad_request", "That request cannot be read."))
		return
	}
	j, err := s.SwitchOn(r.Context(), r.PathValue("host"), in.Health)
	if err != nil {
		s.answer(w, err)
		return
	}
	api.WriteJSON(w, http.StatusAccepted, j)
}

func (s *Service) serveOff(w http.ResponseWriter, r *http.Request, b *box) error {
	q, host := r.URL.Query(), b.host()
	keep := true
	switch q.Get("history") {
	case "", "keep":
	case "remove":
		keep = false
	default:
		return refuse(http.StatusBadRequest, "bad_request", "history is keep or remove.")
	}
	forget, everyone := q.Get("forget") == "1", q.Get("everyone") == "1"
	if forget && everyone {
		return refuse(http.StatusBadRequest, "bad_request", "A server that is gone for good has nothing to remove for everyone.")
	}
	if b.off() {
		if keep && q.Get("history") != "" {
			return refuse(http.StatusConflict, "off", "%s is not monitored any more, and its history is kept.", host)
		}
		keep = false // that is all there is to switch off
	}
	// The command line asks by itself.
	if api.ViaHTTP(r.Context()) {
		target := fmt.Sprintf("monitor off %q keep=%t forget=%t everyone=%t", host, keep, forget, everyone)
		ok, err := s.tokens.Take(s.now(), q.Get("confirm"), target)
		if err != nil {
			return err
		}
		if !ok {
			token, until := s.tokens.Issue(s.now(), target)
			api.WriteJSON(w, http.StatusConflict, Confirm{Error: "This needs a yes.", Code: "confirm_needed", Confirm: token, Expires: until, Host: s.view(b)})
			return nil
		}
	}
	j, err := s.SwitchOff(r.Context(), host, keep, forget, everyone)
	if err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusAccepted, j)
	return nil
}

func (s *Service) serveJob(w http.ResponseWriter, r *http.Request) {
	j, ok := s.job(r.PathValue("host"))
	if !ok {
		s.answer(w, refuse(http.StatusNotFound, "no_job", "Nothing was switched since ferrybox started."))
		return
	}
	api.WriteJSON(w, http.StatusOK, j)
}

func (s *Service) serveCollect(w http.ResponseWriter, r *http.Request, b *box) error {
	if err := s.collectNow(r.Context(), b); err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusOK, s.view(b))
	return nil
}

func spanOf(r *http.Request) (span, error) {
	n := r.URL.Query().Get("range")
	if n == "" {
		n = "24h"
	}
	p, ok := spanNamed(n)
	if !ok {
		return p, refuse(http.StatusBadRequest, "bad_range", "range is one of 1h, 24h, 7d, 30d and 1y.")
	}
	return p, nil
}

func (s *Service) serveHistory(w http.ResponseWriter, r *http.Request, b *box) error {
	p, err := spanOf(r)
	if err != nil {
		return err
	}
	h, err := b.st.history(r.Context(), r.URL.Query().Get("container"), p, s.now())
	if errors.Is(err, errNoSeries) {
		return refuse(http.StatusNotFound, "no_container", "There is no history of a container with that name.")
	}
	if err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusOK, h)
	return nil
}

func (s *Service) serveEvents(w http.ResponseWriter, r *http.Request, b *box) error {
	p, err := spanOf(r)
	if err != nil {
		return err
	}
	list, err := s.events(r.Context(), b, p.long())
	if err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusOK, EventList{list})
	return nil
}

// events are what happened on a server in the last while, newest first.
func (s *Service) events(ctx context.Context, b *box, long time.Duration) ([]Event, error) {
	now := s.now()
	from := now.Add(-long).Unix()
	saved, err := b.st.saved(ctx, from, now.Add(time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	owns, err := b.st.owns(ctx, from)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// An event can have come before its container's name was known.
	for i := range saved {
		if n, ok := b.names[saved[i].container]; ok {
			saved[i].container = n.name
		}
	}
	out := fold(saved, owns)
	if out == nil {
		out = []Event{}
	}
	return slices.Clip(out), nil
}
