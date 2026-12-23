package history

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"
)

// How a tunnel's connection ended.
const (
	TunnelDropped = "dropped"
	TunnelStopped = "stopped" // switched off, removed or restarted
	tunnelLost    = "lost"    // ferrybox ended without a goodbye
)

// TunnelRecorder hears when tunnels connect and end, and takes their lines
// for the timeline; *Service is one. No call waits or fails.
type TunnelRecorder interface {
	Recorder
	TunnelOpened(id int64, name string)
	TunnelClosed(id int64, how string)
}

// TunnelOpened implements TunnelRecorder.
func (s *Service) TunnelOpened(id int64, name string) {
	at := s.now().UnixMilli()
	s.add(ChangeTunnels, func(ctx context.Context, tx *sql.Tx) error {
		if err := closeTunnel(ctx, tx, id, at, tunnelLost); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO history_tunnels (forward_id, name, opened) VALUES (?, ?, ?)`, id, clean(name, 200), at)
		return err
	})
}

// TunnelClosed implements TunnelRecorder. A tunnel that is not open stays
// as it is.
func (s *Service) TunnelClosed(id int64, how string) {
	at := s.now().UnixMilli()
	s.add(ChangeTunnels, func(ctx context.Context, tx *sql.Tx) error { return closeTunnel(ctx, tx, id, at, how) })
}

func closeTunnel(ctx context.Context, tx *sql.Tx, id, at int64, how string) error {
	_, err := tx.ExecContext(ctx, `UPDATE history_tunnels SET closed = MAX(opened, ?), ended = ? WHERE forward_id = ? AND closed IS NULL`, at, how, id)
	return err
}

// maxSpans is how many connections of one tunnel an answer lists.
const maxSpans = 100

// TunnelSpan is one connection. To is nil while it is open.
type TunnelSpan struct {
	From  time.Time  `json:"from"`
	To    *time.Time `json:"to"`
	Ended string     `json:"ended"`
}

// TunnelHistory is one tunnel's connections, newest first.
type TunnelHistory struct {
	ID       int64        `json:"id"`
	Name     string       `json:"name"`
	Drops    int          `json:"drops"`
	LastDrop *time.Time   `json:"lastDrop"`
	Spans    []TunnelSpan `json:"spans"`
}

// TunnelBucket is one part of the range. Open is the most tunnels open at
// one time; nil when ferrybox was not running or the machine slept.
type TunnelBucket struct {
	From  time.Time `json:"from"`
	Open  *int      `json:"open"`
	Drops int       `json:"drops"`
}

// TunnelsHistory is the answer to GET /v1/history/tunnels.
type TunnelsHistory struct {
	Range
	Since   *time.Time      `json:"since"`
	Drops   int             `json:"drops"`
	Buckets []TunnelBucket  `json:"buckets"`
	Tunnels []TunnelHistory `json:"tunnels"`
}

// Tunnels is when tunnels were open, and how many at a time.
func (s *Service) Tunnels(ctx context.Context, p span) (TunnelsHistory, error) {
	now := s.now()
	out := TunnelsHistory{Range: p.at(now), Buckets: make([]TunnelBucket, p.buckets), Tunnels: []TunnelHistory{}}
	conn, _ := s.db()
	if conn == nil {
		return out, errOff
	}
	bucket := func(at time.Time) int { return int(at.Sub(out.From) / p.bucket) }
	for i := range out.Buckets {
		out.Buckets[i].From = out.From.Add(p.bucket * time.Duration(i))
	}
	var since sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT MIN(started) FROM history_running`).Scan(&since); err != nil {
		return out, err
	}
	out.Since = msPtr(since)

	// When ferrybox was running: only there a number is known.
	rows, err := conn.QueryContext(ctx, `SELECT started, seen FROM history_running WHERE seen >= ?`, out.From.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b int64
		if err := rows.Scan(&a, &b); err != nil {
			return out, err
		}
		for i := max(0, bucket(ms(a))); i <= min(p.buckets-1, bucket(ms(b))); i++ {
			if out.Buckets[i].Open == nil {
				out.Buckets[i].Open = new(int)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	type edge struct {
		at time.Time
		n  int
	}
	var edges []edge
	index := map[int64]int{}
	rows, err = conn.QueryContext(ctx, `SELECT forward_id, name, opened, closed, ended FROM history_tunnels
		WHERE (closed IS NULL OR closed >= ?) AND opened <= ? ORDER BY opened DESC, id DESC`, out.From.UnixMilli(), out.To.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, opened int64
		var closed sql.NullInt64
		var name, ended string
		if err := rows.Scan(&id, &name, &opened, &closed, &ended); err != nil {
			return out, err
		}
		i, ok := index[id]
		if !ok {
			i = len(out.Tunnels)
			index[id] = i
			out.Tunnels = append(out.Tunnels, TunnelHistory{ID: id, Name: name, Spans: []TunnelSpan{}})
		}
		t := &out.Tunnels[i]
		sp := TunnelSpan{From: ms(opened), To: msPtr(closed), Ended: ended}
		edges = append(edges, edge{sp.From, 1})
		if sp.To != nil {
			edges = append(edges, edge{*sp.To, -1})
			if b := bucket(*sp.To); ended == TunnelDropped && b < p.buckets {
				out.Drops++
				out.Buckets[b].Drops++
				t.Drops++
				if t.LastDrop == nil {
					t.LastDrop = sp.To
				}
			}
		}
		if len(t.Spans) < maxSpans {
			t.Spans = append(t.Spans, sp)
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	// Walk through the changes. One that ends as another begins (a
	// restart) counts as one tunnel, so ends come first.
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Or(a.at.Compare(b.at), a.n-b.n) })
	open, e := 0, 0
	for i := range out.Buckets {
		b := &out.Buckets[i]
		for ; e < len(edges) && !edges[e].at.After(b.From); e++ {
			open += edges[e].n
		}
		most := open
		for end := b.From.Add(p.bucket); e < len(edges) && edges[e].at.Before(end); e++ {
			open += edges[e].n
			most = max(most, open)
		}
		if b.Open != nil {
			*b.Open = most
		}
	}
	slices.SortStableFunc(out.Tunnels, func(a, b TunnelHistory) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}
