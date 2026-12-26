package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Kind is what a timeline line is about.
type Kind string

const (
	Backup  Kind = "backup"
	Restore Kind = "restore"
	Tunnel  Kind = "tunnel"
	Host    Kind = "host"
	SignIn  Kind = "sign-in"
	Key     Kind = "key"
	Docker  Kind = "docker" // containers
	Change  Kind = "change" // config, retention, apps, ferrybox updates
)

// Kinds lists every kind.
var Kinds = []Kind{Backup, Restore, Tunnel, Host, SignIn, Key, Docker, Change}

// Result is how what a line tells of ended.
type Result string

const (
	OK     Result = "ok"
	Failed Result = "failed"
	Info   Result = "info"
)

// Event is one line of the timeline: something that ended. It holds names
// and ferrybox's own words only. Never put a command, a path inside a
// backup, a secret or another program's error text in it: Link is the page
// that has those.
type Event struct {
	// At defaults to now.
	At     time.Time
	Kind   Kind
	Object string // what it happened to: "shop/database", a host, a key
	Result Result
	Text   string // "Backed up"
	Detail string // "412 MB, 1.9 MB new"
	Link   string // a dashboard path
	// Ref names a line that comes from another record and may be handed
	// over again: it is kept once.
	Ref string
}

// Recorder takes timeline lines; *Service is one. Record never waits and
// never fails.
type Recorder interface{ Record(Event) }

const (
	// Repeats within foldWithin of the last one share its line, which
	// covers at most foldMost.
	foldWithin = time.Hour
	foldMost   = 24 * time.Hour
)

// Record implements Recorder.
func (s *Service) Record(e Event) {
	if e.At.IsZero() {
		e.At = s.now()
	}
	s.add(ChangeTimeline, func(ctx context.Context, tx *sql.Tx) error { return insertEvent(ctx, tx, e) })
}

func insertEvent(ctx context.Context, tx *sql.Tx, e Event) error {
	e.Object, e.Text, e.Detail = clean(e.Object, 200), clean(e.Text, 200), clean(e.Detail, 200)
	at := e.At.UnixMilli()
	if e.Ref == "" {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM history_events
			WHERE kind = ? AND object = ? AND at >= ? AND result = ? AND text = ? AND ref = '' AND first_at >= ?
			ORDER BY at DESC, id DESC LIMIT 1`,
			e.Kind, e.Object, at-foldWithin.Milliseconds(), e.Result, e.Text, at-foldMost.Milliseconds()).Scan(&id)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE history_events SET at = MAX(at, ?), count = count + 1, detail = ?, link = ? WHERE id = ?`,
				at, e.Detail, e.Link, id)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO history_events (at, first_at, kind, object, result, text, detail, link, ref)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (ref) WHERE ref != '' DO NOTHING`,
		at, at, e.Kind, e.Object, e.Result, e.Text, e.Detail, e.Link, e.Ref)
	return err
}

// Line is a timeline line as the API shows it.
type Line struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	First  time.Time `json:"first"`
	Count  int       `json:"count"`
	Kind   Kind      `json:"kind"`
	Object string    `json:"object"`
	Result Result    `json:"result"`
	Text   string    `json:"text"`
	Detail string    `json:"detail,omitempty"`
	Link   string    `json:"link,omitempty"`
}

// Timeline is the answer to GET /v1/timeline.
type Timeline struct {
	Events []Line     `json:"events"`
	Next   string     `json:"next"`
	Since  *time.Time `json:"since"`
}

// Filter says which lines to list.
type Filter struct {
	Kinds    []Kind
	Object   string
	Problems bool
	Words    []string
	Limit    int
	Before   string // Timeline.Next of the page before
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

var errCursor = errors.New("before is not the next of an earlier answer")

// Timeline lists lines, newest first.
func (s *Service) Timeline(ctx context.Context, f Filter) (Timeline, error) {
	out := Timeline{Events: []Line{}}
	conn, _ := s.db()
	if conn == nil {
		return out, errOff
	}
	where, args := []string{"1"}, []any{}
	and := func(cond string, a ...any) { where, args = append(where, cond), append(args, a...) }
	if len(f.Kinds) > 0 {
		in := make([]any, len(f.Kinds))
		for i, k := range f.Kinds {
			in[i] = k
		}
		and("kind IN (?"+strings.Repeat(", ?", len(in)-1)+")", in...)
	}
	if f.Object != "" {
		and("object = ?", f.Object)
	}
	if f.Problems {
		and("result = 'failed'")
	}
	for _, w := range f.Words {
		and(`(object || ' ' || text || ' ' || detail) LIKE ? ESCAPE '\'`, "%"+likeEscaper.Replace(w)+"%")
	}
	if f.Before != "" {
		a, b, _ := strings.Cut(f.Before, "-")
		at, err1 := strconv.ParseInt(a, 10, 64)
		id, err2 := strconv.ParseInt(b, 10, 64)
		if err1 != nil || err2 != nil {
			return out, errCursor
		}
		and("(at < ? OR (at = ? AND id < ?))", at, at, id)
	}
	// When the history began, not its oldest line: an imported change is
	// older, and a repeat moves its line up.
	var since sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT MAX(at, ?) FROM history_start`, s.now().Add(-keepEvents).UnixMilli()).Scan(&since); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Since = msPtr(since)
	rows, err := conn.QueryContext(ctx, `SELECT id, at, first_at, count, kind, object, result, text, detail, link FROM history_events
		WHERE `+strings.Join(where, " AND ")+` ORDER BY at DESC, id DESC LIMIT ?`, append(args, f.Limit+1)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var l Line
		var at, first int64
		if err := rows.Scan(&l.ID, &at, &first, &l.Count, &l.Kind, &l.Object, &l.Result, &l.Text, &l.Detail, &l.Link); err != nil {
			return out, err
		}
		if len(out.Events) == f.Limit {
			last := out.Events[f.Limit-1]
			out.Next = fmt.Sprintf("%d-%d", last.At.UnixMilli(), last.ID)
			break
		}
		l.At, l.First = ms(at), ms(first)
		out.Events = append(out.Events, l)
	}
	return out, rows.Err()
}
