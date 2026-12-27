package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// Domain is the package's migration domain in the metadata database.
const Domain = "notify"

// Never edit a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create notifications and their settings", SQL: `
		CREATE TABLE notifications (
			id           INTEGER NOT NULL PRIMARY KEY,
			kind         TEXT NOT NULL,
			severity     TEXT NOT NULL,
			title        TEXT NOT NULL,
			body         TEXT NOT NULL DEFAULT '',
			link         TEXT NOT NULL DEFAULT '',
			dedupe_key   TEXT NOT NULL DEFAULT '',
			count        INTEGER NOT NULL DEFAULT 1,
			created_at   INTEGER NOT NULL,
			updated_at   INTEGER NOT NULL,
			read_at      INTEGER,
			dismissed_at INTEGER
		) STRICT;
		CREATE INDEX notifications_open_key ON notifications (dedupe_key) WHERE dismissed_at IS NULL AND dedupe_key != '';
		CREATE TABLE notify_prefs (
			kind TEXT NOT NULL PRIMARY KEY,
			mode TEXT NOT NULL CHECK (mode IN ('off', 'in-app', 'alert'))
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the notify migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

const (
	// DefaultAlertEvery is how often one dedupe key may show an alert.
	DefaultAlertEvery = 5 * time.Minute
	// DefaultAlertsPerMinute caps alerts of every key together.
	DefaultAlertsPerMinute = 6
	// keepDismissed is how long dismissed notifications are kept; keepMax
	// caps the table.
	keepDismissed = 30 * 24 * time.Hour
	keepMax       = 1000
	// subBuffer is how many notifications a slow stream may lag behind
	// before it misses some.
	subBuffer = 32
)

// ErrNotRunning is returned by Post before Start or after the service stops.
var ErrNotRunning = errors.New("notify: the notification service is not running")

// ErrNotFound is returned for a notification id that does not exist.
var ErrNotFound = errors.New("no such notification")

// Notification is a kept event, as the API shows it.
type Notification struct {
	ID       int64    `json:"id"`
	Kind     Kind     `json:"kind"`
	Severity Severity `json:"severity"`
	Title    string   `json:"title"`
	Body     string   `json:"body,omitempty"`
	Link     string   `json:"link,omitempty"`
	Key      string   `json:"key,omitempty"`
	// Count is how many events were folded into this one.
	Count     int       `json:"count"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Read      bool      `json:"read"`
	Dismissed bool      `json:"dismissed"`
	// Alerted says whether this event was also shown as a desktop alert
	// (stream only).
	Alerted bool `json:"alerted,omitempty"`
}

// Service is the daemon service that keeps notifications, shows alerts and
// serves /v1/notifications. Start it before the services that post to it.
type Service struct {
	// Alerter shows desktop alerts; nil means the macOS notifier app in
	// the workspace (falling back to Desktop()), or Desktop() elsewhere.
	// An Alerter that is a LinkAlerter gets each alert's dashboard page.
	Alerter Alerter
	// BaseURL is the dashboard that alerts link to, e.g.
	// "http://127.0.0.1:7319"; "" means the daemon's DashboardURL.
	BaseURL string
	// Version is ferrybox's version, for the notifier app's Info.plist.
	Version string
	// Now is the clock (tests); nil means time.Now.
	Now func() time.Time
	// AlertEvery and AlertsPerMinute limit alerts; 0 means the defaults.
	AlertEvery      time.Duration
	AlertsPerMinute int

	// Hook hears of every event before it is kept or shown, also of kinds
	// that are off. With false it is neither: something else tells of it.
	// kept, when not nil, is called once Post did its part without an error.
	Hook func(ctx context.Context, e Event) (post bool, kept func())

	mu        sync.Mutex
	db        *sql.DB
	log       *slog.Logger
	ctx       context.Context
	cancel    context.CancelFunc
	closing   <-chan struct{}
	wg        sync.WaitGroup
	subs      map[chan streamItem]struct{}
	shows     map[string]chan string // who waits for a tab, by Show.ID
	lastAlert map[string]time.Time   // by dedupe key
	alerts    []time.Time            // alerts of the last minute
}

var (
	_ daemon.Service = (*Service)(nil)
	_ daemon.Router  = (*Service)(nil)
	_ Poster         = (*Service)(nil)
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "notify" }

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	d := h.DB()
	if d == nil {
		return nil, errors.New("no database")
	}
	if s.BaseURL == "" {
		if a, ok := h.(interface{ DashboardURL() string }); ok {
			s.BaseURL = a.DashboardURL()
		}
	}
	log := h.Logger().With("service", s.Name())
	if s.Alerter == nil {
		s.Alerter = serviceAlerter(h.Workspace().Dir, s.Version, s.BaseURL, log)
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.AlertEvery <= 0 {
		s.AlertEvery = DefaultAlertEvery
	}
	if s.AlertsPerMinute <= 0 {
		s.AlertsPerMinute = DefaultAlertsPerMinute
	}
	closing := make(<-chan struct{})
	if c, ok := h.(interface{ Closing() <-chan struct{} }); ok {
		closing = c.Closing()
	}
	s.mu.Lock()
	s.db, s.log, s.closing = d.DB, log, closing
	s.ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	s.subs = map[chan streamItem]struct{}{}
	s.shows = map[string]chan string{}
	s.lastAlert = map[string]time.Time{}
	if p, ok := s.Alerter.(Preparer); ok {
		pctx := s.ctx
		s.wg.Go(func() { p.Prepare(pctx) })
	}
	s.mu.Unlock()
	return s.stop, nil
}

func (s *Service) stop(ctx context.Context) error {
	s.mu.Lock()
	if s.db == nil {
		s.mu.Unlock()
		return nil
	}
	s.db = nil
	s.cancel()
	for c := range s.subs {
		close(c)
		delete(s.subs, c)
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Post keeps e (unless its kind is off), sends it to the dashboard's
// streams and, if its kind is set to alert and the rate limits allow, shows
// it as a desktop alert. The alert runs in the background.
func (s *Service) Post(ctx context.Context, e Event) (err error) {
	if err := e.check(); err != nil {
		return err
	}
	if e.Severity == "" {
		e.Severity = Info
	}
	s.mu.Lock()
	d := s.db
	s.mu.Unlock()
	if d == nil {
		return ErrNotRunning
	}
	if s.Hook != nil {
		post, kept := s.Hook(ctx, e)
		if kept != nil {
			defer func() {
				if err == nil {
					kept()
				}
			}()
		}
		if !post {
			return nil
		}
	}
	mode, err := s.mode(ctx, d, e.Kind)
	if err != nil {
		return err
	}
	if e.Quiet && mode != Off {
		return s.renew(ctx, d, e)
	}
	if mode == Off || (e.NoRow && (mode != Alert || e.NoAlert)) {
		return nil
	}
	if e.NoRow {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.db != nil {
			s.alert(e, s.Now())
		}
		return nil
	}
	n, err := s.keep(ctx, d, e)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil // stopped meanwhile
	}
	if mode == Alert && !e.NoAlert {
		n.Alerted = s.alert(e, n.UpdatedAt)
	}
	for c := range s.subs {
		select {
		case c <- streamItem{n: &n}:
		default: // a stream that does not keep up misses toasts, not the list
		}
	}
	return nil
}

// Change says that something the dashboard shows has changed, so it asks
// again now instead of at its next poll: e.g. {"kind": "forward.log",
// "id": 3} when tunnel 3 wrote to its log. It goes down the stream as a
// "change" event and is not kept, never alerts and has no settings.
type Change struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id,omitempty"`
}

// Changer takes Changes; *Service is one.
type Changer interface {
	Changed(c Change)
}

// Changed sends c to every open stream. A stream that does not keep up
// misses it (the dashboard still polls); before Start it goes nowhere.
func (s *Service) Changed(c Change) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for sub := range s.subs {
		select {
		case sub <- streamItem{change: &c}:
		default:
		}
	}
}

// streamItem is what a stream sends: one of these.
type streamItem struct {
	n      *Notification
	change *Change
	show   *Show
}

// alert shows e as a desktop alert in the background if the limits allow,
// and reports whether it did. The caller holds s.mu.
func (s *Service) alert(e Event, now time.Time) bool {
	if !s.allowAlert(e.Kind, e.Key, now) {
		return false
	}
	alerter, actx, log, url := s.Alerter, s.ctx, s.log, PageURL(s.BaseURL, e)
	s.wg.Go(func() {
		var err error
		if la, ok := alerter.(LinkAlerter); ok {
			err = la.AlertLink(actx, e.Title, e.Body, url, e.Key)
		} else {
			err = alerter.Alert(actx, e.Title, e.Body)
		}
		if err != nil && actx.Err() == nil {
			log.Warn("desktop alert failed", "kind", e.Kind, "err", err)
		}
	})
	return true
}

// allowAlert applies the per-key and overall alert limits. A prompt waiting
// for the user is never held back: ssh is stuck until they answer, and a
// burst of other alerts (a network drop) must not hide it. Prompts do not
// count against the limits either. The caller holds s.mu.
func (s *Service) allowAlert(kind Kind, key string, now time.Time) bool {
	if kind == PromptWaiting {
		return true
	}
	if key != "" {
		if last, ok := s.lastAlert[key]; ok && now.Sub(last) < s.AlertEvery {
			return false
		}
	}
	cut := now.Add(-time.Minute)
	i := 0
	for i < len(s.alerts) && !s.alerts[i].After(cut) {
		i++
	}
	s.alerts = s.alerts[i:]
	if len(s.alerts) >= s.AlertsPerMinute {
		return false
	}
	s.alerts = append(s.alerts, now)
	if key != "" {
		for k, t := range s.lastAlert { // forget keys past their wait
			if now.Sub(t) >= s.AlertEvery {
				delete(s.lastAlert, k)
			}
		}
		s.lastAlert[key] = now
	}
	return true
}

// keep stores e: a new row, or, when e has the key of a notification not yet
// dismissed, that row updated (whatever its kind, so "vps is down" becomes
// "vps is back up") and marked unread again.
func (s *Service) keep(ctx context.Context, d *sql.DB, e Event) (Notification, error) {
	now := s.Now()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return Notification{}, err
	}
	defer tx.Rollback()
	var id int64
	if e.Key != "" {
		err := tx.QueryRowContext(ctx, `SELECT id FROM notifications WHERE dedupe_key = ? AND dismissed_at IS NULL
			ORDER BY id DESC LIMIT 1`, e.Key).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Notification{}, err
		}
	}
	if id != 0 {
		_, err = tx.ExecContext(ctx, `UPDATE notifications SET kind = ?, severity = ?, title = ?, body = ?, link = ?,
			count = count + 1, updated_at = ?, read_at = NULL WHERE id = ?`,
			e.Kind, e.Severity, e.Title, e.Body, e.Link, now.UnixMilli(), id)
	} else {
		var res sql.Result
		res, err = tx.ExecContext(ctx, `INSERT INTO notifications (kind, severity, title, body, link, dedupe_key, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, e.Kind, e.Severity, e.Title, e.Body, e.Link, e.Key, now.UnixMilli(), now.UnixMilli())
		if err == nil {
			id, err = res.LastInsertId()
		}
	}
	if err != nil {
		return Notification{}, err
	}
	// Prune: dismissed ones after keepDismissed, and the oldest past keepMax.
	if _, err := tx.ExecContext(ctx, `DELETE FROM notifications WHERE dismissed_at IS NOT NULL AND dismissed_at < ?`,
		now.Add(-keepDismissed).UnixMilli()); err != nil {
		return Notification{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM notifications WHERE id <= (SELECT id FROM notifications ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		keepMax); err != nil {
		return Notification{}, err
	}
	n, err := get(ctx, tx, id)
	if err != nil {
		return Notification{}, err
	}
	return n, tx.Commit()
}

// renew has the open row with e's key say what e does, and nothing else.
func (s *Service) renew(ctx context.Context, d *sql.DB, e Event) error {
	if e.Key == "" {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notifications SET kind = ?, severity = ?, title = ?, body = ?, link = ?, updated_at = ?
		WHERE dedupe_key = ? AND dismissed_at IS NULL`, e.Kind, e.Severity, e.Title, e.Body, e.Link, s.Now().UnixMilli(), e.Key)
	return err
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

const columns = `id, kind, severity, title, body, link, dedupe_key, count, created_at, updated_at, read_at, dismissed_at`

type scanner interface{ Scan(dest ...any) error }

func scan(r scanner) (Notification, error) {
	var n Notification
	var created, updated int64
	var read, dismissed sql.NullInt64
	if err := r.Scan(&n.ID, &n.Kind, &n.Severity, &n.Title, &n.Body, &n.Link, &n.Key, &n.Count, &created, &updated, &read, &dismissed); err != nil {
		return Notification{}, err
	}
	n.CreatedAt, n.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	n.Read, n.Dismissed = read.Valid, dismissed.Valid
	return n, nil
}

func get(ctx context.Context, q querier, id int64) (Notification, error) {
	n, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM notifications WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Notification{}, ErrNotFound
	}
	return n, err
}

func (s *Service) running() (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, ErrNotRunning
	}
	return s.db, nil
}

// List returns the newest notifications first, at most limit, with or
// without the dismissed ones, and how many are unread and not dismissed.
func (s *Service) List(ctx context.Context, dismissed bool, limit int) ([]Notification, int, error) {
	d, err := s.running()
	if err != nil {
		return nil, 0, err
	}
	where := `WHERE dismissed_at IS NULL`
	if dismissed {
		where = ``
	}
	rows, err := d.QueryContext(ctx, `SELECT `+columns+` FROM notifications `+where+` ORDER BY updated_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		n, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var unread int
	err = d.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE read_at IS NULL AND dismissed_at IS NULL`).Scan(&unread)
	return out, unread, err
}

// mark sets read_at or dismissed_at (column) on one notification, or on
// every open one when id is 0. Dismissing also marks read.
func (s *Service) mark(ctx context.Context, column string, id int64) error {
	d, err := s.running()
	if err != nil {
		return err
	}
	now := s.Now().UnixMilli()
	set := `read_at = coalesce(read_at, ?)`
	if column == "dismissed_at" {
		set = `read_at = coalesce(read_at, ?), dismissed_at = coalesce(dismissed_at, ?)`
	}
	args := []any{now}
	if column == "dismissed_at" {
		args = append(args, now)
	}
	q := `UPDATE notifications SET ` + set + ` WHERE dismissed_at IS NULL`
	if id != 0 {
		q = `UPDATE notifications SET ` + set + ` WHERE id = ?`
		args = append(args, id)
	}
	res, err := d.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 && id != 0 {
		return ErrNotFound
	}
	return nil
}

// MarkRead marks a notification read; id 0 marks every open one.
func (s *Service) MarkRead(ctx context.Context, id int64) error { return s.mark(ctx, "read_at", id) }

// DismissKey dismisses the open notifications with key, e.g. a prompt's
// once it is answered. A key with none is not an error.
func (s *Service) DismissKey(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	d, err := s.running()
	if err != nil {
		return err
	}
	now := s.Now().UnixMilli()
	_, err = d.ExecContext(ctx, `UPDATE notifications SET read_at = coalesce(read_at, ?), dismissed_at = ?
		WHERE dedupe_key = ? AND dismissed_at IS NULL`, now, now, key)
	return err
}

// Dismiss dismisses a notification; id 0 dismisses every open one.
func (s *Service) Dismiss(ctx context.Context, id int64) error {
	return s.mark(ctx, "dismissed_at", id)
}

// Pref is one kind's setting.
type Pref struct {
	Kind    Kind `json:"kind"`
	Mode    Mode `json:"mode"`
	Default Mode `json:"default"`
}

// Prefs returns every kind's setting.
func (s *Service) Prefs(ctx context.Context) ([]Pref, error) {
	d, err := s.running()
	if err != nil {
		return nil, err
	}
	set, err := storedModes(ctx, d)
	if err != nil {
		return nil, err
	}
	out := make([]Pref, 0, len(Kinds))
	for _, k := range Kinds {
		p := Pref{Kind: k, Mode: DefaultModes[k], Default: DefaultModes[k]}
		if m, ok := set[k]; ok {
			p.Mode = m
		}
		out = append(out, p)
	}
	return out, nil
}

// SetPrefs changes the settings of the kinds in modes, all or none.
func (s *Service) SetPrefs(ctx context.Context, modes map[Kind]Mode) error {
	for k, m := range modes {
		if _, ok := DefaultModes[k]; !ok {
			return fmt.Errorf("unknown kind %q", k)
		}
		switch m {
		case Off, InApp, Alert:
		default:
			return fmt.Errorf("%s: the mode must be off, in-app or alert, not %q", k, m)
		}
	}
	d, err := s.running()
	if err != nil {
		return err
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, m := range modes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO notify_prefs (kind, mode) VALUES (?, ?)
			ON CONFLICT (kind) DO UPDATE SET mode = excluded.mode`, k, m); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func storedModes(ctx context.Context, d *sql.DB) (map[Kind]Mode, error) {
	rows, err := d.QueryContext(ctx, `SELECT kind, mode FROM notify_prefs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Kind]Mode{}
	for rows.Next() {
		var k Kind
		var m Mode
		if err := rows.Scan(&k, &m); err != nil {
			return nil, err
		}
		out[k] = m
	}
	return out, rows.Err()
}

// mode is kind's setting: the stored one, the default, or in-app for a kind
// this version does not know.
func (s *Service) mode(ctx context.Context, d *sql.DB, k Kind) (Mode, error) {
	var m Mode
	err := d.QueryRowContext(ctx, `SELECT mode FROM notify_prefs WHERE kind = ?`, k).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		if m, ok := DefaultModes[k]; ok {
			return m, nil
		}
		return InApp, nil
	}
	return m, err
}

// ErrTooManyStreams is returned by subscribe when maxSubs streams are open.
var ErrTooManyStreams = errors.New("too many notification streams are open")

// maxSubs caps open streams (a tab each).
const maxSubs = 16

// subscribe returns a channel of new notifications and changes, closed
// when the service stops, and a func to stop receiving.
func (s *Service) subscribe() (<-chan streamItem, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, nil, ErrNotRunning
	}
	if len(s.subs) >= maxSubs {
		return nil, nil, ErrTooManyStreams
	}
	c := make(chan streamItem, subBuffer)
	s.subs[c] = struct{}{}
	return c, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[c]; ok {
			delete(s.subs, c)
			close(c)
		}
	}, nil
}
