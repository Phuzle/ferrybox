package sshm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Each saved forward has a log and a connection history (T-66), kept in
// the workspace database next to it and deleted with it:
//
//   - the log: ferrybox's own lines about it (starting, connected, dropped,
//     retrying) and what ssh, aws and session-manager-plugin wrote, line by
//     line, secrets hidden (aws.Scrub);
//   - the history: one entry per thing that happened to the connection
//     (HistoryEntry), for the dashboard's table.
//
// Both are capped: the newest LogKeep lines and HistoryKeep entries of a
// forward, and none older than LogMaxAge.
const (
	LogKeep     = 500
	HistoryKeep = 200
	LogMaxAge   = 30 * 24 * time.Hour
	// logLineMax caps one stored line, in bytes.
	logLineMax = 2000
)

// Log line streams: who wrote the line.
const (
	LogFerrybox = "ferrybox" // ferrybox itself
	LogStderr   = "stderr"   // ssh, or aws (an SSM forward)
	LogStdout   = "stdout"   // session-manager-plugin (an SSM forward)
)

// History events.
const (
	HistStarting       = "starting"        // ferrybox starts it (switched on, a new profile, the daemon starting)
	HistConnected      = "connected"       // it is up; LocalPort says where
	HistFailed         = "failed"          // it ended before it connected; repeats fold into one entry (Count)
	HistDropped        = "dropped"         // it ended after it connected
	HistRestarted      = "restarted"       // ferrybox started it again on purpose (the network changed, a sign-in)
	HistNotAllowed     = "not-allowed"     // AWS refused the profile; not retried
	HistNeedsTool      = "needs-tool"      // a program it needs (session-manager-plugin) is not installed; not retried
	HistStopped        = "stopped"         // switched off, or the daemon stopped
	HistProfileChanged = "profile-changed" // it runs as another AWS profile from now on
)

// tsLayout is how log and history times are stored: UTC, milliseconds,
// always the same length, so the text sorts as the time does.
const tsLayout = "2006-01-02T15:04:05.000Z"

func stamp(t time.Time) string { return t.UTC().Format(tsLayout) }

// A LogLine is one line of a forward's log.
type LogLine struct {
	ID     int64  `json:"id"`
	At     string `json:"at"`
	Stream string `json:"stream"`
	Text   string `json:"text"`
}

// LogResponse is the answer to GET /v1/forwards/{id}/log: lines oldest
// first. Next is the id to send as ?since= for the lines after these.
// Enabled says whether the forward is switched on, so a reader following
// the log (fbx forwards log -f, the dashboard) stops once it is switched
// off (T-78); the route sets it, Log leaves it nil, and a daemon older
// than it does not send it.
type LogResponse struct {
	Lines   []LogLine `json:"lines"`
	Next    int64     `json:"next"`
	Enabled *bool     `json:"enabled,omitempty"`
}

// A HistoryEntry is one thing that happened to a forward's connection.
type HistoryEntry struct {
	ID    int64  `json:"id"`
	At    string `json:"at"`
	Event string `json:"event"`
	// LocalPort is where it listens (starting, connected).
	LocalPort int `json:"localPort,omitempty"`
	// Profile is the AWS profile an SSM forward runs as (starting,
	// profile-changed: the new one).
	Profile string `json:"profile,omitempty"`
	// DurationMs is how long it had been connected (dropped, restarted,
	// stopped).
	DurationMs int64 `json:"durationMs,omitempty"`
	// Reason says why, in ferrybox's words or the program's (secrets
	// hidden).
	Reason string `json:"reason,omitempty"`
	// Count is how many times it happened in a row (a failure that
	// repeats), LastAt the latest; 1 and "" for most.
	Count  int    `json:"count"`
	LastAt string `json:"lastAt,omitempty"`
}

// HistoryResponse is the answer to GET /v1/forwards/{id}/history, newest
// first.
type HistoryResponse struct {
	Entries []HistoryEntry `json:"entries"`
}

// cleanLine is what is kept of a line: secrets hidden, control characters
// (terminal colours) dropped, valid UTF-8, at most logLineMax bytes.
func cleanLine(s string) string {
	s = strings.ToValidUTF8(s, "?")
	s = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = aws.Scrub(strings.TrimSpace(s))
	if len(s) > logLineMax {
		cut := logLineMax
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

// AddLog appends a line to forward id's log and drops what is past the
// caps. An empty line is not kept.
func (s *ForwardStore) AddLog(ctx context.Context, id int64, stream, text string) (LogLine, error) {
	l := LogLine{At: stamp(s.Now()), Stream: stream, Text: cleanLine(text)}
	if l.Text == "" {
		return l, nil
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO ssh_forward_log (forward_id, at, stream, text) VALUES (?, ?, ?, ?)`, id, l.At, l.Stream, l.Text)
	if err != nil {
		return l, err
	}
	if l.ID, err = res.LastInsertId(); err != nil {
		return l, err
	}
	return l, s.prune(ctx, "ssh_forward_log", id, LogKeep)
}

// prune keeps the newest keep rows of forward id in table, none older
// than LogMaxAge.
func (s *ForwardStore) prune(ctx context.Context, table string, id int64, keep int) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM `+table+` WHERE forward_id = ? AND (at < ? OR id <= (
		SELECT id FROM `+table+` WHERE forward_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?))`,
		id, stamp(s.Now().Add(-LogMaxAge)), id, keep)
	return err
}

// PruneOld drops every log line and history entry older than LogMaxAge,
// also of forwards that no longer write (the daemon runs it at start).
func (s *ForwardStore) PruneOld(ctx context.Context) error {
	cut := stamp(s.Now().Add(-LogMaxAge))
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM ssh_forward_log WHERE at < ?`, cut); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM ssh_forward_history WHERE at < ? AND (last_at = '' OR last_at < ?)`, cut, cut)
	return err
}

// Log returns forward id's log, oldest first: the newest limit lines, or
// with since > 0 the first limit lines after the line with that id.
func (s *ForwardStore) Log(ctx context.Context, id, since int64, limit int) (LogResponse, error) {
	if limit < 1 || limit > LogKeep {
		limit = LogKeep
	}
	var rows *sql.Rows
	var err error
	if since > 0 {
		rows, err = s.DB.QueryContext(ctx, `SELECT id, at, stream, text FROM ssh_forward_log
			WHERE forward_id = ? AND id > ? ORDER BY id LIMIT ?`, id, since, limit)
	} else {
		rows, err = s.DB.QueryContext(ctx, `SELECT id, at, stream, text FROM (
			SELECT id, at, stream, text FROM ssh_forward_log WHERE forward_id = ? ORDER BY id DESC LIMIT ?) ORDER BY id`, id, limit)
	}
	out := LogResponse{Lines: []LogLine{}, Next: since}
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var l LogLine
		if err := rows.Scan(&l.ID, &l.At, &l.Stream, &l.Text); err != nil {
			return out, err
		}
		out.Lines = append(out.Lines, l)
		out.Next = l.ID
	}
	return out, rows.Err()
}

// AddHistory records e for forward id (its ID, At and Count are set). A
// failure with the same reason as the entry before it folds into that
// one: its Count goes up and LastAt is now.
func (s *ForwardStore) AddHistory(ctx context.Context, id int64, e HistoryEntry) (HistoryEntry, error) {
	e.At, e.Count, e.LastAt = stamp(s.Now()), 1, ""
	e.Reason = cleanLine(e.Reason)
	e.Profile = cleanLine(e.Profile)
	if e.Event == HistFailed {
		var last HistoryEntry
		err := s.DB.QueryRowContext(ctx, `SELECT id, at, event, reason, count FROM ssh_forward_history
			WHERE forward_id = ? ORDER BY id DESC LIMIT 1`, id).Scan(&last.ID, &last.At, &last.Event, &last.Reason, &last.Count)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return e, err
		}
		if err == nil && last.Event == HistFailed && last.Reason == e.Reason {
			last.Count++
			last.LastAt = e.At
			_, err := s.DB.ExecContext(ctx, `UPDATE ssh_forward_history SET count = ?, last_at = ? WHERE id = ?`, last.Count, last.LastAt, last.ID)
			return last, err
		}
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO ssh_forward_history (forward_id, at, event, local_port, profile, duration_ms, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, id, e.At, e.Event, e.LocalPort, e.Profile, e.DurationMs, e.Reason)
	if err != nil {
		return e, err
	}
	if e.ID, err = res.LastInsertId(); err != nil {
		return e, err
	}
	return e, s.prune(ctx, "ssh_forward_history", id, HistoryKeep)
}

// History returns forward id's history, newest first, at most limit
// entries.
func (s *ForwardStore) History(ctx context.Context, id int64, limit int) ([]HistoryEntry, error) {
	if limit < 1 || limit > HistoryKeep {
		limit = HistoryKeep
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, at, event, local_port, profile, duration_ms, reason, count, last_at
		FROM ssh_forward_history WHERE forward_id = ? ORDER BY id DESC LIMIT ?`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistoryEntry{}
	for rows.Next() {
		var e HistoryEntry
		if err := rows.Scan(&e.ID, &e.At, &e.Event, &e.LocalPort, &e.Profile, &e.DurationMs, &e.Reason, &e.Count, &e.LastAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- what the supervisor writes

// linesPerMinute caps the program output one forward logs a minute, so a
// program that floods its stderr cannot churn the database; ferrybox's own
// lines are always kept.
const linesPerMinute = 300

// changeEvery is how often at most one kind of change of one forward goes
// to Changes: the first at once, the rest of a burst as one after it.
const changeEvery = 200 * time.Millisecond

type lineBudget struct {
	mu      sync.Mutex
	start   time.Time
	n       int
	skipped int
}

// take reports whether one more line fits in this minute, and how many
// were left out in the minute that just ended.
func (b *lineBudget) take(now time.Time) (ok bool, skipped int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Sub(b.start) >= time.Minute {
		skipped = b.skipped
		b.start, b.n, b.skipped = now, 0, 0
	}
	if b.n >= linesPerMinute {
		b.skipped++
		return false, skipped
	}
	b.n++
	return true, skipped
}

// storeCtx bounds one write of the log or history; it never ends with the
// forward, so the last lines of a stopping one are kept.
func storeCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

// logLine adds a line to r's forward's log. Program output past
// linesPerMinute is left out, and said so.
func (s *Forwards) logLine(r *runner, stream, text string) {
	if stream != LogFerrybox {
		ok, skipped := r.lines.take(time.Now())
		if skipped > 0 {
			s.addLog(r.f.ID, LogFerrybox, fmt.Sprintf("(%d lines of output left out: more than %d a minute)", skipped, linesPerMinute))
		}
		if !ok {
			return
		}
	}
	r.setLast(text)
	s.addLog(r.f.ID, stream, text)
}

// setLast keeps text as r's newest log line, for Activity.
func (r *runner) setLast(text string) {
	r.mu.Lock()
	r.last = text
	r.mu.Unlock()
}

func (s *Forwards) addLog(id int64, stream, text string) {
	ctx, cancel := storeCtx()
	defer cancel()
	if _, err := s.store.AddLog(ctx, id, stream, text); err != nil {
		// A forward deleted meanwhile has no log to add to.
		s.log.Debug("could not add to the forward's log", "forward", id, "err", err)
		return
	}
	s.changed("forward.log", id)
}

// note adds e to forward id's history and line, if any, to its log.
func (s *Forwards) note(r *runner, e HistoryEntry, line string) {
	if line != "" {
		r.setLast(line)
	}
	s.noteID(r.f.ID, e, line)
	s.record(r, e)
}

// record hands e to History: when the forward was open, and for the
// timeline its problems and their end. What the user did, a start and a
// restart on purpose get no line there.
func (s *Forwards) record(r *runner, e HistoryEntry) {
	if s.History == nil {
		return
	}
	line := history.Event{Kind: history.Tunnel, Object: forwardTitle(r.f), Result: history.Failed, Link: r.link()}
	switch e.Event {
	case HistStarting:
		return
	case HistConnected:
		s.History.TunnelOpened(r.f.ID, line.Object)
		line.Result, line.Text = history.OK, "Tunnel is back"
	case HistDropped:
		s.History.TunnelClosed(r.f.ID, history.TunnelDropped)
		line.Text = "Tunnel dropped"
		if e.DurationMs > 0 {
			line.Detail = "It was open for " + roundDuration(time.Duration(e.DurationMs)*time.Millisecond)
		}
	case HistFailed:
		line.Text = "Tunnel did not open"
	case HistNotAllowed:
		line.Text = "AWS did not allow the tunnel"
	case HistNeedsTool:
		line.Text = "A tool the tunnel needs is not installed"
	default:
		s.History.TunnelClosed(r.f.ID, history.TunnelStopped)
		return
	}
	r.mu.Lock()
	had := r.trouble
	trouble := e.Event != HistConnected
	r.trouble = trouble
	r.mu.Unlock()
	if had || trouble {
		s.History.Record(line)
	}
}

func (s *Forwards) noteID(id int64, e HistoryEntry, line string) {
	ctx, cancel := storeCtx()
	if _, err := s.store.AddHistory(ctx, id, e); err != nil {
		s.log.Debug("could not add to the forward's history", "forward", id, "err", err)
	} else {
		s.changed("forward.history", id)
	}
	cancel()
	if line != "" {
		s.addLog(id, LogFerrybox, line)
	}
}

// changed tells Changes that forward id's log or history grew: at once,
// then at most once per changeEvery while it keeps growing.
func (s *Forwards) changed(kind string, id int64) {
	if s.Changes == nil {
		return
	}
	c := notify.Change{Kind: kind, ID: id}
	s.changeMu.Lock()
	if s.changes == nil {
		s.changes = map[notify.Change]bool{}
	}
	if _, waiting := s.changes[c]; waiting {
		s.changes[c] = true // send one more when the wait is over
		s.changeMu.Unlock()
		return
	}
	s.changes[c] = false
	s.changeMu.Unlock()
	s.Changes.Changed(c)
	time.AfterFunc(changeEvery, func() {
		s.changeMu.Lock()
		again := s.changes[c]
		delete(s.changes, c)
		s.changeMu.Unlock()
		if again {
			s.changed(kind, id)
		}
	})
}

// stopFor says why the next Reload stops forward id, for its history. A
// forward with no runner (switched off) gets e at once if idle is set.
func (s *Forwards) stopFor(id int64, e HistoryEntry, idle bool) {
	s.mu.Lock()
	r := s.runners[id]
	if r != nil {
		s.stopWhy[id] = e
	}
	s.mu.Unlock()
	if r == nil && idle {
		s.noteID(id, e, historyLine(e))
	}
}

// stopped records why r's runner ended (its why, else a plain stop).
func (r *runner) stopped(s *Forwards) {
	r.mu.Lock()
	e := HistoryEntry{Event: HistStopped}
	if r.why != nil {
		e = *r.why
	}
	r.mu.Unlock()
	s.note(r, e, historyLine(e))
}

// historyLine is the log line for a history entry the routes and the
// daemon's stop add.
func historyLine(e HistoryEntry) string {
	var b strings.Builder
	switch e.Event {
	case HistStopped:
		b.WriteString("Stopped")
	case HistRestarted:
		b.WriteString("Starting again")
	case HistProfileChanged:
		b.WriteString("Profile changed")
	default:
		b.WriteString(e.Event)
	}
	if e.Reason != "" {
		b.WriteString(": " + e.Reason)
	}
	if e.DurationMs > 0 {
		b.WriteString(" (connected for " + roundDuration(time.Duration(e.DurationMs)*time.Millisecond) + ")")
	}
	return b.String()
}

// local is where r's forward listens, for the log.
func (r *runner) local() string {
	if r.f.Kind == "R" {
		return fmt.Sprintf("port %d of %s", r.f.BindPort, r.f.Host)
	}
	addr := r.f.BindAddr
	if addr == "" {
		addr = "localhost"
	}
	return net.JoinHostPort(addr, strconv.Itoa(r.f.BindPort))
}

// describe is the forward in words, for the log's first line.
func (r *runner) describe() string {
	f := r.f
	if f.Via == ViaKubectl {
		ns := f.Namespace
		if ns == "" {
			ns = "its default namespace"
		}
		s := fmt.Sprintf("%s to %s port %d in %s, kubeconfig context %s", r.local(), f.Resource, f.TargetPort, ns, f.Host)
		if p := r.status().AWSProfile; p != "" {
			s += " (AWS profile " + p + ")"
		}
		return s
	}
	if f.Via == ViaSSM {
		s := fmt.Sprintf("%s to %s through %s as AWS profile %s", r.local(), net.JoinHostPort(f.TargetHost, strconv.Itoa(f.TargetPort)), f.Instance, f.Host)
		if f.Region != "" {
			s += " in " + f.Region
		}
		return s
	}
	return f.String() + " through " + f.Host
}

// kickErr is why a kicked runner restarted.
func (r *runner) kickErr() error {
	r.mu.Lock()
	why := r.kickWhy
	r.mu.Unlock()
	if why == "" {
		why = "the network changed"
	}
	return errors.New("restarted: " + why)
}

// clause is err's text without a full stop at the end, to go inside a
// sentence of the log.
func clause(err error) string { return strings.TrimRight(err.Error(), ". ") }

// roundDuration is d for people: whole seconds, or milliseconds under one.
func roundDuration(d time.Duration) string {
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

// by says who made a change: the dashboard or the CLI.
func by(ctx context.Context) string {
	if api.ViaHTTP(ctx) {
		return "from the dashboard"
	}
	return "from the CLI"
}
