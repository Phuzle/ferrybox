package docker

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// span is a range of the history: n points, step apart.
type span struct {
	name string
	step time.Duration
	n    int
	from source
}

// source is the table a span is made of.
type source int

const (
	fromDetail source = iota
	fromMinutes
	fromHours
)

// About 300 points each, as wide as a chart: more would not be seen.
var spans = []span{
	{"1h", 10 * time.Second, 360, fromDetail},
	{"24h", 5 * time.Minute, 288, fromMinutes},
	{"7d", 30 * time.Minute, 336, fromMinutes},
	{"30d", 2 * time.Hour, 360, fromHours},
	{"1y", 24 * time.Hour, 365, fromHours},
}

// Ranges are the names of the spans, for help.
func Ranges() string {
	names := make([]string, len(spans))
	for i, p := range spans {
		names[i] = p.name
	}
	return strings.Join(names, ", ")
}

func spanNamed(name string) (span, bool) {
	for _, p := range spans {
		if p.name == name {
			return p, true
		}
	}
	return span{}, false
}

// errNoSeries: nothing was ever measured under that name.
var errNoSeries = errors.New("there is no history of a container with that name")

// series reads the history of one container, or of the machine. A step in
// which nobody measured has no value: the chart shows a hole there.
func (s *store) series(ctx context.Context, name string, p span) (Series, error) {
	machine := name == machineName
	if machine && p.step < time.Minute {
		p.step, p.n = time.Minute, int(time.Duration(p.n)*p.step/time.Minute) // measured once a minute
	}
	step := int64(p.step / time.Second)
	end := (s.now().Unix()/step + 1) * step
	start := end - int64(p.n)*step

	buckets := make([]bucket, p.n)
	put := func(at int64, v point) {
		if v.ok && at >= start && at < end {
			buckets[(at-start)/step].add(v)
		}
	}
	// Before the tables, as a flush in between would else hide its minute.
	detail := s.waiting(name)
	var id int64
	err := s.conn.QueryRowContext(ctx, `SELECT id FROM docker_series WHERE name = ?`, name).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if len(detail) == 0 && !machine {
			return Series{}, errNoSeries
		}
	case err != nil:
		return Series{}, err
	default:
		if err := s.read(ctx, id, p, start, end, detail, put); err != nil {
			return Series{}, err
		}
	}
	putDetail(detail, p, put)

	out := Series{From: time.Unix(start, 0).UTC(), Step: step, CPU: make([]*float64, p.n), Memory: make([]*float64, p.n)}
	if !machine {
		out.NetIn, out.NetOut = make([]*float64, p.n), make([]*float64, p.n)
	}
	for i, b := range buckets {
		if b.n == 0 {
			continue
		}
		n := float64(b.n)
		out.CPU[i] = number(round2(float64(b.cpu) * cpuUnit / n))
		out.Memory[i] = number(float64(int64(float64(b.mem) * float64(memUnit) / n)))
		if !machine {
			out.NetIn[i], out.NetOut[i] = number(round2(float64(b.in)/n)), number(round2(float64(b.out)/n))
		}
	}
	return out, nil
}

type bucket struct{ n, cpu, mem, in, out int64 }

func (b *bucket) add(p point) {
	b.n++
	b.cpu += p.cpu
	b.mem += p.mem
	b.in += p.netIn
	b.out += p.netOut
}

func number(f float64) *float64 { return &f }

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }

// empty is a span in which nothing was measured.
func (s *store) empty(p span) Series {
	step := int64(p.step / time.Second)
	return Series{From: time.Unix((s.now().Unix()/step+1-int64(p.n))*step, 0).UTC(), Step: step,
		CPU: make([]*float64, p.n), Memory: make([]*float64, p.n), NetIn: make([]*float64, p.n), NetOut: make([]*float64, p.n)}
}

// waiting are a series' minutes that are not written yet.
func (s *store) waiting(name string) map[int64][]point {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[int64][]point{}
	for m, series := range s.pending {
		if slots := series[name]; slots != nil {
			out[m] = slices.Clone(slots[:])
		}
	}
	return out
}

// putDetail puts detail in pieces as long as the span's other points, so that
// each counts for its own time: 10 seconds, whole minutes or whole hours.
func putDetail(detail map[int64][]point, p span, put func(int64, point)) {
	hours := map[int64][]point{}
	for m, slots := range detail {
		switch p.from {
		case fromDetail:
			for i, v := range slots {
				put(m*60+int64(i)*int64(slotLength/time.Second), v)
			}
		case fromMinutes:
			put(m*60, merge(slots))
		case fromHours:
			hours[m/60] = append(hours[m/60], slots...)
		}
	}
	for h, slots := range hours {
		put(h*3600, merge(slots))
	}
}

// read puts a series' points of a span from the coarse table, and adds to
// detail the hours that are not in it yet.
func (s *store) read(ctx context.Context, id int64, p span, start, end int64, detail map[int64][]point, put func(int64, point)) error {
	rolled := start / 3600 // the first hour to read as detail
	if p.from != fromDetail {
		var last sql.NullInt64
		if err := s.conn.QueryRowContext(ctx, `SELECT MAX(hour) FROM docker_hours WHERE hour <= ?`, end/3600).Scan(&last); err != nil {
			return err
		}
		if last.Valid {
			rolled = max(rolled, last.Int64+1)
		}
	}
	switch p.from {
	case fromMinutes:
		var hour int64
		var b []byte
		err := s.each(ctx, []any{&hour, &b}, func() {
			for i, v := range unpack(b, 60, true) {
				put(hour*3600+int64(i)*60, v)
			}
		}, `SELECT hour, points FROM docker_minutes WHERE series = ? AND hour >= ? AND hour < ?`, id, start/3600, rolled)
		if err != nil {
			return err
		}
	case fromHours:
		var hour int64
		v := point{ok: true}
		err := s.each(ctx, []any{&hour, &v.cpu, &v.mem, &v.netIn, &v.netOut}, func() { put(hour*3600, v) },
			`SELECT hour, cpu, mem, net_in, net_out FROM docker_hours WHERE series = ? AND hour >= ? AND hour < ?`, id, start/3600, rolled)
		if err != nil {
			return err
		}
	}
	var m int64
	var b []byte
	return s.each(ctx, []any{&m, &b}, func() {
		slots := unpack(b, slotsPerMinute, false)
		for i, v := range detail[m] { // this minute is written in part, and waits in part
			if v.ok {
				slots[i] = v
			}
		}
		detail[m] = slots
	}, `SELECT minute, points FROM docker_detail WHERE minute >= ? AND minute < ? AND series = ?`, max(rolled*60, start/60), (end+59)/60, id)
}

// each scans every row into to, and calls do.
func (s *store) each(ctx context.Context, to []any, do func(), query string, args ...any) error {
	rows, err := s.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(to...); err != nil {
			return err
		}
		do()
	}
	return rows.Err()
}
