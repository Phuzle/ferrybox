package alerts

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
)

const maxBody = 64 << 10

// Refusal is the body of an error.
type Refusal struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// Confirm is the 409 body of a removal from the dashboard that was not
// confirmed yet.
type Confirm struct {
	Refusal
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
}

// Routes implements daemon.Router. They are on the socket and, behind the
// dashboard's session, on HTTP. None gives away a secret.
//
//	GET    /v1/alerts                        ?ended_before=<time>: List
//	GET    /v1/alerts/{id}                   Detail
//	POST   /v1/alerts/{id}/snooze            SnoozeRequest: Alert
//	DELETE /v1/alerts/{id}/snooze            Alert
//	GET    /v1/alerts/rules                  {rules: [Rule]}
//	POST   /v1/alerts/rules                  Rule: Rule
//	PUT    /v1/alerts/rules/{id}             Rule: Rule
//	DELETE /v1/alerts/rules/{id}             ?confirm=
//	GET    /v1/alerts/channels               {channels: [Channel]}
//	POST   /v1/alerts/channels               ChannelInput: Channel
//	PUT    /v1/alerts/channels/{id}          ChannelInput: Channel
//	DELETE /v1/alerts/channels/{id}          ?confirm=
//	POST   /v1/alerts/channels/{id}/test     TestResult
//	POST   /v1/alerts/channels/relay/connect Connect
//	GET    /v1/alerts/channels/relay/connect/{id} Connect
//	GET    /v1/alerts/settings               Settings
//	PUT    /v1/alerts/settings               Settings, of which what is left out stays
//
// Errors are a Refusal.
func (s *Service) Routes() []api.Route {
	on := func(pattern string, h func(w http.ResponseWriter, r *http.Request) (any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v, err := h(w, r)
			var no *refusal
			var ask *Confirm
			switch {
			case err == nil && v == nil:
				w.WriteHeader(http.StatusNoContent)
			case err == nil:
				api.WriteJSON(w, http.StatusOK, v)
			case errors.As(err, &ask):
				api.WriteJSON(w, http.StatusConflict, ask)
			case errors.As(err, &no):
				api.WriteJSON(w, no.status, Refusal{no.text, no.code})
			default:
				if r.Context().Err() == nil {
					s.log.Warn("alerts: a request failed", "err", err)
				}
				api.WriteJSON(w, http.StatusInternalServerError, Refusal{"The alerts could not be read or saved.", "failed"})
			}
		})}
	}
	return []api.Route{
		on("GET /v1/alerts", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			var before time.Time
			if v := r.URL.Query().Get("ended_before"); v != "" {
				var err error
				if before, err = time.Parse(time.RFC3339, v); err != nil {
					return nil, bad("ended_before is a time.")
				}
			}
			return s.list(r.Context(), before)
		}),
		on("GET /v1/alerts/{id}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return s.detail(r.Context(), r.PathValue("id"))
		}),
		on("POST /v1/alerts/{id}/snooze", func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q SnoozeRequest
			if err := read(w, r, &q); err != nil {
				return nil, err
			}
			return s.snooze(r.Context(), r.PathValue("id"), q)
		}),
		// One pattern for three, as net/http cannot tell them apart: an alert,
		// a rule or a channel.
		on("DELETE /v1/alerts/{of}/{id}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			of, id := r.PathValue("of"), r.PathValue("id")
			switch {
			case of == "rules":
				if err := s.confirmed(r, "rule "+id, "Nobody is told by this rule any more."); err != nil {
					return nil, err
				}
				return nil, s.removeRule(r.Context(), id)
			case of == "channels":
				if err := s.confirmed(r, "channel "+id, "Nothing is sent there any more, and its secret is removed."); err != nil {
					return nil, err
				}
				return nil, s.removeChannel(r.Context(), id)
			case id == "snooze":
				return s.wake(r.Context(), of)
			}
			return nil, refuse(404, "not_found", "There is no such address.")
		}),

		on("GET /v1/alerts/rules", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			list, err := s.ruleList(r.Context())
			return map[string]any{"rules": list}, err
		}),
		on("POST /v1/alerts/rules", func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q Rule
			if err := read(w, r, &q); err != nil {
				return nil, err
			}
			q.ID = ""
			return s.saveRule(r.Context(), q)
		}),
		on("PUT /v1/alerts/rules/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q Rule
			if err := read(w, r, &q); err != nil {
				return nil, err
			}
			q.ID = r.PathValue("id")
			return s.saveRule(r.Context(), q)
		}),

		on("GET /v1/alerts/channels", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			list, err := s.channelList(r.Context())
			return map[string]any{"channels": list}, err
		}),
		on("POST /v1/alerts/channels", func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q ChannelInput
			if err := read(w, r, &q); err != nil {
				return nil, err
			}
			return s.addChannel(r.Context(), "", q)
		}),
		on("PUT /v1/alerts/channels/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q ChannelInput
			if err := read(w, r, &q); err != nil {
				return nil, err
			}
			return s.addChannel(r.Context(), r.PathValue("id"), q)
		}),
		on("POST /v1/alerts/channels/{id}/test", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return s.tryChannel(r.Context(), r.PathValue("id"))
		}),
		on("POST /v1/alerts/channels/relay/connect", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return s.connectRelay(r.Context())
		}),
		on("GET /v1/alerts/channels/relay/connect/{id}", func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return s.connectOf(r.PathValue("id"))
		}),

		on("GET /v1/alerts/settings", func(http.ResponseWriter, *http.Request) (any, error) { return s.settingsNow(), nil }),
		on("PUT /v1/alerts/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q Settings
			if err := read(w, r, &q); err != nil {
				return nil, err
			}
			if q.Quiet != nil {
				if err := q.Quiet.check(); err != nil {
					return nil, err
				}
			}
			if err := s.setSettings(r.Context(), func(set *settings) {
				if q.Quiet != nil {
					set.Quiet = *q.Quiet
				}
				if q.Silent != nil {
					set.Silent = *q.Silent
				}
				if q.Peers != nil {
					set.Peers = *q.Peers
				}
			}); err != nil {
				return nil, err
			}
			return s.settingsNow(), nil
		}),
	}
}

func (c *Confirm) Error() string { return c.Refusal.Error }

// confirmed asks once before something is removed. A program on the socket
// has asked the user itself.
func (s *Service) confirmed(r *http.Request, target, what string) error {
	if !api.ViaHTTP(r.Context()) {
		return nil
	}
	now := s.now()
	ok, err := s.tokens.Take(now, r.URL.Query().Get("confirm"), target)
	if errors.Is(err, confirm.ErrStale) {
		return refuse(409, "confirm_stale", "%s", sentence(strings.ToUpper(err.Error()[:1])+err.Error()[1:]))
	}
	if ok {
		return nil
	}
	token, expires := s.tokens.Issue(now, target)
	return &Confirm{Refusal{what, "confirm_needed"}, token, expires}
}

func read(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return bad("ferrybox does not know %s, so nothing was changed.", clean(name, 60))
		}
		return bad("The body must be a JSON object with the right fields.")
	}
	if _, more := dec.Token(); more != io.EOF {
		return bad("The body must be one JSON object.")
	}
	return nil
}
