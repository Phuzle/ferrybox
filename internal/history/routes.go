package history

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

const (
	defaultLimit = 50
	maxLimit     = 200
	defaultDays  = 90
	maxDays      = 400
	maxWords     = 8
	maxQuery     = 200
)

// Routes implements daemon.Router: read only, on HTTP behind the dashboard
// session and on the socket.
//
//	GET /v1/timeline               ?kind=&object=&problems=1&q=&limit=&before=
//	GET /v1/history/hosts          ?range=24h|7d|30d
//	GET /v1/history/hosts/{name}   the same, for one host
//	GET /v1/history/tunnels        ?range=
//	GET /v1/history/storage        ?days=
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/timeline", Handler: serve(func(r *http.Request) (any, error) {
			f, err := parseFilter(r.URL.Query())
			if err != nil {
				return nil, err
			}
			return s.Timeline(r.Context(), f)
		})},
		{Pattern: "GET /v1/history/hosts", Handler: serve(s.serveHosts)},
		{Pattern: "GET /v1/history/hosts/{name}", Handler: serve(s.serveHosts)},
		{Pattern: "GET /v1/history/tunnels", Handler: serve(func(r *http.Request) (any, error) {
			p, err := parseSpan(r.URL.Query())
			if err != nil {
				return nil, err
			}
			return s.Tunnels(r.Context(), p)
		})},
		{Pattern: "GET /v1/history/storage", Handler: serve(func(r *http.Request) (any, error) {
			days, err := number(r.URL.Query(), "days", defaultDays, maxDays)
			if err != nil {
				return nil, err
			}
			return s.Storage(r.Context(), days)
		})},
	}
}

func (s *Service) serveHosts(r *http.Request) (any, error) {
	p, err := parseSpan(r.URL.Query())
	if err != nil {
		return nil, err
	}
	return s.Hosts(r.Context(), p, r.PathValue("name"))
}

// badQuery is a request that cannot be answered as asked.
type badQuery struct{ error }

func bad(format string, a ...any) error { return badQuery{fmt.Errorf(format, a...)} }

func serve(answer func(*http.Request) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := answer(r)
		var q badQuery
		switch {
		case err == nil:
			api.WriteJSON(w, http.StatusOK, v)
		case errors.As(err, &q), errors.Is(err, errCursor):
			api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: err.Error()})
		case errors.Is(err, errOff):
			api.WriteJSON(w, http.StatusServiceUnavailable, api.Error{Error: err.Error()})
		default:
			api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
		}
	})
}

func number(q url.Values, name string, def, most int) (int, error) {
	v := q.Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > most {
		return 0, bad("%s: use 1 to %d", name, most)
	}
	return n, nil
}

func parseSpan(q url.Values) (span, error) {
	v := q.Get("range")
	if v == "" {
		return spans[0], nil
	}
	for _, p := range spans {
		if p.name == v {
			return p, nil
		}
	}
	return span{}, bad("range: use 24h, 7d or 30d")
}

func parseFilter(q url.Values) (Filter, error) {
	f := Filter{Object: q.Get("object"), Before: q.Get("before")}
	for _, k := range strings.Split(strings.Join(q["kind"], ","), ",") {
		if k == "" {
			continue
		}
		if !slices.Contains(Kinds, Kind(k)) {
			return f, bad("kind: use %s", kindList())
		}
		if !slices.Contains(f.Kinds, Kind(k)) {
			f.Kinds = append(f.Kinds, Kind(k))
		}
	}
	switch q.Get("problems") {
	case "", "0", "false":
	case "1", "true":
		f.Problems = true
	default:
		return f, bad("problems: use 1 or 0")
	}
	f.Words = strings.Fields(q.Get("q"))
	if len(q.Get("q")) > maxQuery || len(f.Words) > maxWords {
		return f, bad("q: use at most %d words", maxWords)
	}
	var err error
	f.Limit, err = number(q, "limit", defaultLimit, maxLimit)
	return f, err
}

func kindList() string {
	names := make([]string, len(Kinds))
	for i, k := range Kinds {
		names[i] = string(k)
	}
	return strings.Join(names, ", ")
}

// Size is n bytes for people: "412 MB".
func Size(n int64) string {
	f, unit := float64(n), "bytes"
	for _, u := range []string{"kB", "MB", "GB", "TB"} {
		if f < 1000 {
			break
		}
		f, unit = f/1000, u
	}
	if unit == "bytes" || f >= 100 {
		return fmt.Sprintf("%.0f %s", f, unit)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") + " " + unit
}

// words is d for people, in one unit: "40 minutes".
func words(d time.Duration) string {
	n, unit := int(d.Round(time.Second)/time.Second), "second"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d.Round(24*time.Hour)/(24*time.Hour)), "day"
	case d >= 90*time.Minute:
		n, unit = int(d.Round(time.Hour)/time.Hour), "hour"
	case d >= 90*time.Second:
		n, unit = int(d.Round(time.Minute)/time.Minute), "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}
