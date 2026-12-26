package monitor

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

const (
	// together is how long after each other containers change to be one event,
	// as in a release.
	together = 10 * time.Minute
	// shortGap is a silence, or a start of the probe, that nobody needs to
	// hear of.
	shortGap  = 10 * time.Minute
	mostShown = 200
)

// saved is an event as it is in the store.
type saved struct {
	id        int64
	kind      string
	at        int64
	since     int64 // 0: none
	container string
	mount     string
	limit     int64
	count     int
	bytes     int64
	clean     bool
}

// own is one of ferrybox's own events. ended is 0 while it goes on.
type own struct {
	id        int64
	kind      string
	at, ended int64
}

func (s store) saved(ctx context.Context, from, to int64) ([]saved, error) {
	var out []saved
	err := each(ctx, s.conn, func(rows *sql.Rows) error {
		var e saved
		var since sql.NullInt64
		if err := rows.Scan(&e.id, &e.kind, &e.at, &since, &e.container, &e.mount, &e.limit, &e.count, &e.bytes, &e.clean); err != nil {
			return err
		}
		e.since = since.Int64
		out = append(out, e)
		return nil
	}, `SELECT id, kind, at, since, container, mount, mem_limit, count, bytes, clean FROM events WHERE at >= ? AND at <= ? ORDER BY at, id`, from, to)
	return out, err
}

func (s store) owns(ctx context.Context, from int64) ([]own, error) {
	var out []own
	err := each(ctx, s.conn, func(rows *sql.Rows) error {
		var o own
		var ended sql.NullInt64
		if err := rows.Scan(&o.id, &o.kind, &o.at, &ended); err != nil {
			return err
		}
		o.ended = ended.Int64
		out = append(out, o)
		return nil
	}, `SELECT id, kind, at, ended FROM own WHERE ended IS NULL OR ended >= ? ORDER BY at, id`, from)
	return out, err
}

// open is the own event of a kind that goes on, if there is one.
func (s store) open(ctx context.Context, kind string) (own, bool, error) {
	o := own{kind: kind}
	err := s.conn.QueryRowContext(ctx, `SELECT id, at FROM own WHERE kind = ? AND ended IS NULL ORDER BY id DESC LIMIT 1`, kind).Scan(&o.id, &o.at)
	if err == sql.ErrNoRows {
		return own{}, false, nil
	}
	return o, err == nil, err
}

// begin notes that something goes on since at, once.
func (s store) begin(ctx context.Context, kind string, at time.Time) error {
	if _, there, err := s.open(ctx, kind); there || err != nil {
		return err
	}
	_, err := s.conn.ExecContext(ctx, `INSERT INTO own (kind, at) VALUES (?, ?)`, kind, at.Unix())
	return err
}

// end ends an own event as another kind, or as if it never was (kind "").
func (s store) end(ctx context.Context, o own, kind string, at time.Time) error {
	if kind == "" {
		_, err := s.conn.ExecContext(ctx, `DELETE FROM own WHERE id = ?`, o.id)
		return err
	}
	_, err := s.conn.ExecContext(ctx, `UPDATE own SET kind = ?, ended = ? WHERE id = ?`, kind, max(o.at, at.Unix()), o.id)
	return err
}

// kills is how often each container was ended for lack of memory since then.
func (s store) kills(ctx context.Context, since int64) (map[string]int, error) {
	out := map[string]int{}
	err := each(ctx, s.conn, func(rows *sql.Rows) error {
		var c string
		var n int
		err := rows.Scan(&c, &n)
		out[c] = n
		return err
	}, `SELECT container, SUM(MAX(count, 1)) FROM events WHERE kind = ? AND container <> '' AND at >= ? GROUP BY container`, probe.EventOOM, since)
	return out, err
}

// measured is how many minutes were measured between two times.
func (s store) measured(ctx context.Context, from, to int64) (int, error) {
	n := 0
	err := each(ctx, s.conn, func(rows *sql.Rows) error {
		var at int64
		var b []byte
		if err := rows.Scan(&at, &b); err != nil {
			return err
		}
		for i, p := range unpack(b, minutes.slots(), true) {
			if t := at + int64(i)*minutes.step; p.ok && t >= from && t < to {
				n++
			}
		}
		return nil
	}, `SELECT at, points FROM blocks WHERE res = ? AND series = (SELECT id FROM series WHERE name = '') AND at > ? AND at < ?`, minutes.step, from-minutes.block, to)
	return n, err
}

func when(sec int64) time.Time { return time.Unix(sec, 0).UTC() }

func whenPtr(sec int64) *time.Time {
	if sec == 0 {
		return nil
	}
	t := when(sec)
	return &t
}

// fold makes of all that happened what a person would tell, newest first:
// the same thing several times is one event, and so is a release that
// replaces some containers.
func fold(list []saved, owns []own) []Event {
	var out []Event
	kills := map[string]*Event{}
	sick := map[string]*Event{}
	starts := map[string]*Event{}
	type change struct {
		from, last int64
		gone, came map[string]bool
	}
	var changes []*change
	for _, e := range list { // oldest first
		id := fmt.Sprintf("%s:%d:%d", e.kind, e.at, e.id)
		switch e.kind {
		case probe.EventOOM:
			k := kills[e.container]
			if k == nil {
				k = &Event{ID: "oom:" + e.container, Kind: e.kind, Container: e.container}
				kills[e.container] = k
			}
			k.At = when(e.at)
			k.Limit = cmp.Or(e.limit, k.Limit)
			for range min(max(e.count, 1), mostShown) {
				k.Times = append(k.Times, k.At)
			}
		case probe.EventUnhealthy:
			if sick[e.container] == nil {
				sick[e.container] = &Event{ID: id, Kind: e.kind, At: when(e.at), Container: e.container, Open: true}
			}
		case probe.EventHealthy:
			if k := sick[e.container]; k != nil {
				k.Ended, k.Open = whenPtr(e.at), false
				out = append(out, *k)
				delete(sick, e.container)
			}
		case probe.EventNew, probe.EventGone:
			var c *change
			if n := len(changes); n > 0 && e.at-changes[n-1].last <= int64(together/time.Second) && e.at-changes[n-1].from <= 6*int64(together/time.Second) {
				c = changes[n-1]
			} else {
				c = &change{from: e.at, gone: map[string]bool{}, came: map[string]bool{}}
				changes = append(changes, c)
			}
			c.last = e.at
			if e.kind == probe.EventNew && e.count > 0 {
				// The same one as before.
				k := starts[e.container]
				if k == nil {
					k = &Event{ID: "restarted:" + e.container, Kind: EventRestarted, Container: e.container}
					starts[e.container] = k
				}
				k.At = when(e.at)
				k.Times = append(k.Times, k.At)
				k.Count += e.count
				delete(c.gone, e.container)
				break
			}
			// What came and went again, or the other way round, is told by
			// both.
			if e.kind == probe.EventNew {
				c.came[e.container] = true
			} else {
				c.gone[e.container] = true
			}
		case probe.EventBoot:
			// It was away from when it was last seen to its start.
			x := Event{ID: id, Kind: e.kind, At: when(cmp.Or(e.since, e.at)), Ended: whenPtr(e.at), Clean: e.clean}
			out = append(out, x)
		case probe.EventStart:
			if e.since != 0 && e.at-e.since >= int64(shortGap/time.Second) {
				out = append(out, Event{ID: id, Kind: e.kind, At: when(e.since), Ended: whenPtr(e.at)})
			}
		default:
			out = append(out, Event{ID: id, Kind: e.kind, At: when(e.at), Container: e.container, Bytes: e.bytes, Mount: e.mount, Limit: e.limit})
		}
	}
	for n, k := range starts {
		kills["\x00"+n] = k
	}
	for _, k := range kills {
		slices.Reverse(k.Times)
		if len(k.Times) > mostShown {
			k.Times = k.Times[:mostShown]
		}
		if len(k.Times) < 2 {
			k.Times = nil
		}
		out = append(out, *k)
	}
	for _, k := range sick {
		out = append(out, *k)
	}
	for _, c := range changes {
		var both, came, gone []string
		for n := range c.came {
			if c.gone[n] {
				both = append(both, n)
			} else {
				came = append(came, n)
			}
		}
		for n := range c.gone {
			if !c.came[n] {
				gone = append(gone, n)
			}
		}
		for kind, names := range map[string][]string{EventReplaced: both, probe.EventNew: came, probe.EventGone: gone} {
			if len(names) == 0 {
				continue
			}
			slices.Sort(names)
			x := Event{ID: fmt.Sprintf("%s:%d:%s", kind, c.from, names[0]), Kind: kind, At: when(c.last)}
			if x.Containers = names; len(names) == 1 {
				x.Container, x.Containers = names[0], nil
			}
			out = append(out, x)
		}
	}
	for _, o := range owns {
		out = append(out, Event{ID: fmt.Sprintf("own:%d", o.id), Kind: o.kind, At: when(o.at), Ended: whenPtr(o.ended), Open: o.ended == 0})
	}
	slices.SortFunc(out, func(a, b Event) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(a.ID, b.ID)) })
	if len(out) > mostShown {
		out = out[:mostShown]
	}
	for i := range out {
		if out[i].Times == nil {
			out[i].Times = []time.Time{}
		}
	}
	return out
}
