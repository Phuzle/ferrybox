package history

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/url"
	"slices"
	"time"
)

// The states of a host check. HostUnknown is a check that says nothing
// about the host: the machine slept or was offline.
const (
	HostUp      = "up"
	HostSlow    = "slow"
	HostDown    = "down"
	HostUnknown = "unknown"
)

// HostCheck is one host's result in a round of checks.
type HostCheck struct {
	Host string
	// Addr is what was checked; hosts may share one.
	Addr      string
	State     string
	LatencyMS int64
	// Reason is why it is down, in ferrybox's words.
	Reason string
	// Silent: it is down and nothing answered in the whole round, so it
	// may as well be this machine's network (Service.judge).
	Silent bool
}

// HostRecorder takes the results of a round; *Service is one. HostChecks
// never waits and never fails.
type HostRecorder interface {
	HostChecks(at time.Time, checks []HostCheck)
}

// hostGap is a time without checks after which nobody can say how long a
// host was down.
const hostGap = 20 * time.Minute

// hostState is the last known state of a host. since is when it went down,
// zero when that is not known; last is zero until its first check since the
// start.
type hostState struct {
	known string
	since time.Time
	last  time.Time
}

// HostChecks implements HostRecorder. A host that went down or came back
// gets its line in the timeline here, so that a change while ferrybox was
// restarted or the machine offline is seen too.
func (s *Service) HostChecks(at time.Time, checks []HostCheck) {
	if len(checks) == 0 {
		return
	}
	s.add(ChangeHosts, func(ctx context.Context, tx *sql.Tx) error {
		checks := slices.Clone(checks)
		if err := s.judge(ctx, tx, checks); err != nil {
			return err
		}
		for _, c := range checks {
			if err := s.hostCheck(ctx, tx, at, c); err != nil {
				return err
			}
		}
		return nil
	})
}

// judge decides what a round in which nothing answered says. Two or more
// addresses that answered in their last known check and went silent together
// are this machine's network: the round is "not known". An address that was
// down already proves nothing, so one that never answers hides no outage.
//
// The last known check is read back after a restart, but the network may
// have changed since: the first silent round of a host is "not known" too,
// and the next one is judged as above.
func (s *Service) judge(ctx context.Context, tx *sql.Tx, checks []HostCheck) error {
	went := map[string]bool{}
	for _, c := range checks {
		h, err := s.hostState(ctx, tx, c.Host)
		if err != nil {
			return err
		}
		if c.Silent && (h.known == HostUp || h.known == HostSlow) {
			went[c.Addr] = true
		}
	}
	for i := range checks {
		c := &checks[i]
		if c.Silent && (len(went) > 1 || s.hosts[c.Host].last.IsZero()) {
			c.State, c.Reason = HostUnknown, ""
		}
	}
	return nil
}

// hostState is what is remembered of a host, read back at first.
func (s *Service) hostState(ctx context.Context, tx *sql.Tx, host string) (*hostState, error) {
	if h := s.hosts[host]; h != nil {
		return h, nil
	}
	h := &hostState{}
	err := tx.QueryRowContext(ctx, `SELECT state FROM history_host_checks WHERE host = ? AND state != 'unknown' ORDER BY at DESC LIMIT 1`,
		host).Scan(&h.known)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	s.hosts[host] = h
	return h, nil
}

func (s *Service) hostCheck(ctx context.Context, tx *sql.Tx, at time.Time, c HostCheck) error {
	if c.State != HostUp && c.State != HostSlow {
		c.LatencyMS = 0
	}
	h, err := s.hostState(ctx, tx, c.Host)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO history_host_checks (host, at, state, latency_ms) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		c.Host, at.UnixMilli(), c.State, c.LatencyMS)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	is := func(state string) int {
		if c.State == state {
			return 1
		}
		return 0
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO history_host_hours (host, hour, up, slow, down, unknown, latency_sum, latency_max)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (host, hour) DO UPDATE SET up = up + excluded.up, slow = slow + excluded.slow,
			down = down + excluded.down, unknown = unknown + excluded.unknown,
			latency_sum = latency_sum + excluded.latency_sum, latency_max = MAX(latency_max, excluded.latency_max)`,
		c.Host, at.Truncate(time.Hour).UnixMilli(), is(HostUp), is(HostSlow), is(HostDown), is(HostUnknown), c.LatencyMS, c.LatencyMS); err != nil {
		return err
	}
	if c.State == HostUnknown || at.Round(0).Sub(h.last.Round(0)) > hostGap {
		h.since = time.Time{}
	}
	h.last = at
	if c.State == HostUnknown {
		return nil
	}
	was := h.known
	h.known = c.State
	if was == "" || (was == HostDown) == (c.State == HostDown) {
		return nil
	}
	e := Event{At: at, Kind: Host, Object: c.Host, Link: "/ssh/hosts/" + url.PathEscape(c.Host)}
	if c.State == HostDown {
		h.since = at
		e.Result, e.Text, e.Detail = Failed, "Host went down", c.Reason
	} else {
		e.Result, e.Text = OK, "Host is back up"
		if !h.since.IsZero() {
			e.Detail = "It was down for " + words(at.Sub(h.since))
		}
		h.since = time.Time{}
	}
	s.lined = true
	return insertEvent(ctx, tx, e)
}

// span is a range a history route can show.
type span struct {
	name    string
	bucket  time.Duration
	buckets int
	step    time.Duration // the range ends at a whole step
}

var spans = []span{
	{"24h", 30 * time.Minute, 48, 30 * time.Minute},
	{"7d", 3 * time.Hour, 56, time.Hour},
	{"30d", 24 * time.Hour, 30, time.Hour},
}

// Range is the time a history answer covers, cut in buckets.
type Range struct {
	Range         string    `json:"range"`
	BucketSeconds int       `json:"bucketSeconds"`
	From          time.Time `json:"from"`
	To            time.Time `json:"to"`
}

func (p span) at(now time.Time) Range {
	to := now.UTC().Truncate(p.step).Add(p.step)
	return Range{p.name, int(p.bucket / time.Second), to.Add(-p.bucket * time.Duration(p.buckets)), to}
}

// HostBucket is one part of the range. State is the worst seen in it.
type HostBucket struct {
	From         time.Time `json:"from"`
	State        string    `json:"state"`
	Up           int       `json:"up"`
	Slow         int       `json:"slow"`
	Down         int       `json:"down"`
	Unknown      int       `json:"unknown"`
	LatencyMS    *int64    `json:"latencyMs"`
	MaxLatencyMS *int64    `json:"maxLatencyMs"`

	latencySum, latencyMax int64
}

func (b *HostBucket) add(o HostBucket) {
	b.Up, b.Slow, b.Down, b.Unknown = b.Up+o.Up, b.Slow+o.Slow, b.Down+o.Down, b.Unknown+o.Unknown
	b.latencySum, b.latencyMax = b.latencySum+o.latencySum, max(b.latencyMax, o.latencyMax)
}

// settle works out what the counts mean.
func (b *HostBucket) settle() {
	switch {
	case b.Down > 0:
		b.State = HostDown
	case b.Slow > 0:
		b.State = HostSlow
	case b.Up > 0:
		b.State = HostUp
	default:
		b.State = HostUnknown
	}
	if n := int64(b.Up + b.Slow); n > 0 {
		mean, most := (b.latencySum+n/2)/n, b.latencyMax
		b.LatencyMS, b.MaxLatencyMS = &mean, &most
	}
}

// HostHistory is one host's checks in the range.
type HostHistory struct {
	Host  string     `json:"host"`
	Since *time.Time `json:"since"`
	// UpPercent is of the checks with a known answer; nil with none.
	UpPercent *float64     `json:"upPercent"`
	LatencyMS *int64       `json:"latencyMs"`
	Buckets   []HostBucket `json:"buckets"`
}

// HostsHistory is the answer to GET /v1/history/hosts.
type HostsHistory struct {
	Range
	Hosts []HostHistory `json:"hosts"`
}

// Hosts is the check history of every host that has some in the range, or
// of only, which is listed even with none.
func (s *Service) Hosts(ctx context.Context, p span, only string) (HostsHistory, error) {
	out := HostsHistory{Range: p.at(s.now()), Hosts: []HostHistory{}}
	conn, _ := s.db()
	if conn == nil {
		return out, errOff
	}
	index := map[string]int{}
	host := func(name string) *HostHistory {
		i, ok := index[name]
		if !ok {
			i = len(out.Hosts)
			index[name] = i
			h := HostHistory{Host: name, Buckets: make([]HostBucket, p.buckets)}
			for b := range h.Buckets {
				h.Buckets[b].From = out.From.Add(p.bucket * time.Duration(b))
			}
			out.Hosts = append(out.Hosts, h)
		}
		return &out.Hosts[i]
	}
	if only != "" {
		host(only)
	}
	// The checks themselves for a day, the sums per hour for longer.
	query := `SELECT host, hour, up, slow, down, unknown, latency_sum, latency_max FROM history_host_hours
		WHERE hour >= ? AND (? = '' OR host = ?) ORDER BY host, hour`
	if p.name == "24h" {
		query = `SELECT host, at, state = 'up', state = 'slow', state = 'down', state = 'unknown', latency_ms, latency_ms FROM history_host_checks
			WHERE at >= ? AND (? = '' OR host = ?) ORDER BY host, at`
	}
	rows, err := conn.QueryContext(ctx, query, out.From.UnixMilli(), only, only)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var at int64
		var b HostBucket
		if err := rows.Scan(&name, &at, &b.Up, &b.Slow, &b.Down, &b.Unknown, &b.latencySum, &b.latencyMax); err != nil {
			return out, err
		}
		// A clock set back leaves checks from "later": they are not shown.
		if i := int(ms(at).Sub(out.From) / p.bucket); i < p.buckets {
			host(name).Buckets[i].add(b)
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for i := range out.Hosts {
		h := &out.Hosts[i]
		var all HostBucket
		for b := range h.Buckets {
			all.add(h.Buckets[b])
			h.Buckets[b].settle()
		}
		all.settle()
		h.LatencyMS = all.LatencyMS
		if up, known := all.Up+all.Slow, all.Up+all.Slow+all.Down; known > 0 {
			// Rounded down, so that 100 means every check.
			pc := math.Floor(float64(up)*1000/float64(known)) / 10
			h.UpPercent = &pc
		}
		var since sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT MIN(hour) FROM history_host_hours WHERE host = ?`, h.Host).Scan(&since); err != nil {
			return out, err
		}
		h.Since = msPtr(since)
	}
	return out, nil
}
