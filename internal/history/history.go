// Package history keeps what happened: each host check, when tunnels were
// open, how much the backups take, and one timeline with a line for
// everything that ended. It only watches. The parts of the daemon hand it
// what they did (Record, HostChecks, TunnelOpened, TunnelClosed), which
// never waits and never fails: a full queue drops the line, not the work.
//
// History holds names and results only: no commands, no paths inside
// backups, no secrets and no raw error text. What ferrybox could not know,
// because the machine slept or was offline, is "not known", never "down".
package history

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Domain is the package's migration domain in the metadata database.
const Domain = "history"

// Times are Unix milliseconds. Never edit a pushed migration: add a new
// version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create the timeline, host, tunnel and storage history", SQL: `
		CREATE TABLE history_events (
			id       INTEGER NOT NULL PRIMARY KEY,
			at       INTEGER NOT NULL,
			first_at INTEGER NOT NULL,
			count    INTEGER NOT NULL DEFAULT 1,
			kind     TEXT NOT NULL,
			object   TEXT NOT NULL,
			result   TEXT NOT NULL CHECK (result IN ('ok', 'failed', 'info')),
			text     TEXT NOT NULL,
			detail   TEXT NOT NULL DEFAULT '',
			link     TEXT NOT NULL DEFAULT '',
			ref      TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE INDEX history_events_at ON history_events (at, id);
		CREATE INDEX history_events_object ON history_events (kind, object, at);
		CREATE UNIQUE INDEX history_events_ref ON history_events (ref) WHERE ref != '';

		CREATE TABLE history_host_checks (
			host       TEXT NOT NULL,
			at         INTEGER NOT NULL,
			state      TEXT NOT NULL CHECK (state IN ('up', 'slow', 'down', 'unknown')),
			latency_ms INTEGER NOT NULL,
			PRIMARY KEY (host, at)
		) STRICT, WITHOUT ROWID;
		CREATE INDEX history_host_checks_at ON history_host_checks (at);
		CREATE TABLE history_host_hours (
			host        TEXT NOT NULL,
			hour        INTEGER NOT NULL,
			up          INTEGER NOT NULL,
			slow        INTEGER NOT NULL,
			down        INTEGER NOT NULL,
			unknown     INTEGER NOT NULL,
			latency_sum INTEGER NOT NULL,
			latency_max INTEGER NOT NULL,
			PRIMARY KEY (host, hour)
		) STRICT, WITHOUT ROWID;
		CREATE INDEX history_host_hours_hour ON history_host_hours (hour);

		CREATE TABLE history_running (
			started INTEGER NOT NULL PRIMARY KEY,
			seen    INTEGER NOT NULL
		) STRICT;
		CREATE TABLE history_tunnels (
			id         INTEGER NOT NULL PRIMARY KEY,
			forward_id INTEGER NOT NULL,
			name       TEXT NOT NULL,
			opened     INTEGER NOT NULL,
			closed     INTEGER,
			ended      TEXT NOT NULL DEFAULT ''
		) STRICT;
		CREATE INDEX history_tunnels_open ON history_tunnels (forward_id) WHERE closed IS NULL;
		CREATE INDEX history_tunnels_closed ON history_tunnels (closed);

		CREATE TABLE history_storage (
			day   TEXT NOT NULL PRIMARY KEY,
			at    INTEGER NOT NULL,
			bytes INTEGER NOT NULL,
			free  INTEGER
		) STRICT, WITHOUT ROWID;
		CREATE TABLE history_storage_apps (
			day   TEXT NOT NULL,
			app   TEXT NOT NULL,
			at    INTEGER NOT NULL,
			bytes INTEGER NOT NULL,
			PRIMARY KEY (day, app)
		) STRICT, WITHOUT ROWID`},
	{Version: 2, Name: "remember when the history began", SQL: `
		CREATE TABLE history_start (
			id INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
			at INTEGER NOT NULL
		) STRICT;
		INSERT INTO history_start (id, at) SELECT 1, MIN(started) FROM history_running HAVING COUNT(*) > 0`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the history migrations to r, for tests that open
// a database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

// What is kept, and for how long.
const (
	keepEvents    = 90 * 24 * time.Hour
	maxEvents     = 20000
	keepChecks    = 7 * 24 * time.Hour
	keepHours     = 31 * 24 * time.Hour // a day more than the longest range
	keepTunnels   = 31 * 24 * time.Hour
	maxTunnelRows = 20000
	keepStorage   = 400 * 24 * time.Hour
)

const (
	queueSize = 2048
	batchSize = 256
	// batchWait gathers what comes at the same time into one write.
	batchWait = 250 * time.Millisecond
	// tickEvery is how often ferrybox notes that it runs; a gap of
	// asleepAfter between two ticks means the machine slept.
	tickEvery   = time.Minute
	asleepAfter = 3 * time.Minute
	trimEvery   = time.Hour
)

// The kinds of notify.Change sent when history grew.
const (
	ChangeTimeline = "timeline"
	ChangeHosts    = "history.hosts"
	ChangeTunnels  = "history.tunnels"
	ChangeStorage  = "history.storage"
)

// op is one queued write.
type op struct {
	change string
	do     func(ctx context.Context, tx *sql.Tx) error
}

// Service is the daemon service that keeps the history and answers its
// read-only routes. Start it before the services that hand it something, so
// it stops after them.
type Service struct {
	// Changes, when set, hears when history grew (the Change* kinds).
	Changes notify.Changer
	// Usage says how much each app's backups take now; nil keeps no
	// storage history.
	Usage func(context.Context) ([]AppSize, error)
	// Disk is the free and whole size of the disk with the backups; nil
	// asks the system about the workspace's disk.
	Disk func() (free, size int64, err error)
	// Floor is the free space below which pulls stop.
	Floor int64
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	// manual leaves the ticks to the caller and writes at once (tests).
	manual bool

	once    sync.Once
	queue   chan op
	dropped sync.Once

	mu   sync.Mutex // guards conn and log
	conn *sql.DB
	log  *slog.Logger

	// writeMu is held for a batch or a tick; it guards the rest.
	writeMu  sync.Mutex
	hosts    map[string]*hostState
	lined    bool  // the batch being written put a host's line in the timeline
	started  int64 // the running period, 0 before the first tick
	seen     time.Time
	trimmed  time.Time
	measured string // the last day with a storage point
}

var (
	_ daemon.Service = (*Service)(nil)
	_ daemon.Router  = (*Service)(nil)
	_ TunnelRecorder = (*Service)(nil)
	_ HostRecorder   = (*Service)(nil)

	errOff = errors.New("history is not running")
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "history" }

func (s *Service) init() { s.once.Do(func() { s.queue = make(chan op, queueSize) }) }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.init()
	if h.DB() == nil {
		return nil, errors.New("history: no database")
	}
	if s.Disk == nil {
		dir := h.Workspace().Dir
		s.Disk = func() (int64, int64, error) { return diskSpace(dir) }
	}
	s.mu.Lock()
	s.conn, s.log = h.DB().DB, h.Logger().With("service", s.Name())
	s.mu.Unlock()
	s.writeMu.Lock()
	s.hosts, s.started = map[string]*hostState{}, 0
	s.writeMu.Unlock()
	s.tick(ctx)

	stop, done := make(chan struct{}), make(chan struct{})
	bg := context.WithoutCancel(ctx)
	go func() {
		defer close(done)
		s.loop(bg, stop)
	}()
	return func(ctx context.Context) error {
		close(stop)
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
		s.conn = nil // what comes now is not kept, and the routes say so
		s.mu.Unlock()
		return nil
	}, nil
}

func (s *Service) db() (*sql.DB, *slog.Logger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn, s.log
}

func (s *Service) loop(ctx context.Context, stop <-chan struct{}) {
	var ticks <-chan time.Time
	if !s.manual {
		t := time.NewTicker(tickEvery)
		defer t.Stop()
		ticks = t.C
	}
	for {
		select {
		case <-stop:
			s.drain(ctx)
			s.alive(ctx)
			return
		case <-ticks:
			s.tick(ctx)
		case o := <-s.queue:
			batch := []op{o}
			d := batchWait
			if s.manual {
				d = 0
			}
			wait := time.NewTimer(d)
		more:
			for len(batch) < batchSize {
				select {
				case o := <-s.queue:
					batch = append(batch, o)
				case <-wait.C:
					break more
				case <-stop:
					break more
				}
			}
			wait.Stop()
			s.write(ctx, batch)
		}
	}
}

// drain writes what waits in the queue. Only the loop takes from the queue,
// so that lines are written in the order they came.
func (s *Service) drain(ctx context.Context) {
	for {
		var batch []op
		for len(batch) < batchSize && len(s.queue) > 0 {
			batch = append(batch, <-s.queue)
		}
		if len(batch) == 0 {
			return
		}
		s.write(ctx, batch)
	}
}

// add queues a write and never waits.
func (s *Service) add(change string, do func(context.Context, *sql.Tx) error) {
	s.init()
	select {
	case s.queue <- op{change, do}:
	default:
		if _, log := s.db(); log != nil {
			s.dropped.Do(func() { log.Warn("history: too much at once; some of it is not kept") })
		}
	}
}

// write runs a batch in one transaction and tells the dashboard.
func (s *Service) write(ctx context.Context, batch []op) {
	conn, log := s.db()
	if conn == nil {
		return
	}
	changed := map[string]bool{}
	err := s.tx(ctx, conn, func(tx *sql.Tx) error {
		s.lined = false
		for _, o := range batch {
			if err := o.do(ctx, tx); err != nil {
				log.Warn("history: a line is not kept", "what", o.change, "err", err)
				continue
			}
			changed[o.change] = true
		}
		if s.lined {
			changed[ChangeTimeline] = true
		}
		return nil
	})
	if err != nil {
		log.Warn("history: not saved", "lines", len(batch), "err", err)
		return
	}
	s.tell(changed)
}

func (s *Service) tell(changed map[string]bool) {
	if s.Changes == nil {
		return
	}
	for _, kind := range []string{ChangeTimeline, ChangeHosts, ChangeTunnels, ChangeStorage} {
		if changed[kind] {
			s.Changes.Changed(notify.Change{Kind: kind})
		}
	}
}

// tx runs fn in a transaction, holding writeMu. When it is not committed,
// what fn remembered about the hosts is forgotten, to be read again.
func (s *Service) tx(ctx context.Context, conn *sql.DB, fn func(*sql.Tx) error) (err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	defer func() {
		if err != nil {
			s.hosts = map[string]*hostState{}
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// tick is what is done now and then: note that ferrybox runs, measure the
// backups once a day, and drop what is too old.
func (s *Service) tick(ctx context.Context) {
	s.alive(ctx)
	s.measure(ctx)
	s.trim(ctx)
}

// alive notes that ferrybox is running and the machine awake.
func (s *Service) alive(ctx context.Context) {
	conn, log := s.db()
	if conn == nil {
		return
	}
	now := s.now()
	err := s.tx(ctx, conn, func(tx *sql.Tx) error {
		if s.started == 0 {
			// Tunnels still open in the history were cut off with the last
			// ferrybox: they ended, as far as is known, when it did.
			if _, err := tx.ExecContext(ctx, `UPDATE history_tunnels SET ended = 'lost',
				closed = MAX(opened, COALESCE((SELECT MAX(seen) FROM history_running), opened)) WHERE closed IS NULL`); err != nil {
				return err
			}
		}
		// Round(0): the wall clock, which goes on while the machine sleeps.
		gap := now.Round(0).Sub(s.seen.Round(0))
		start := s.started
		if start == 0 || gap > asleepAfter || gap < 0 {
			start = now.UnixMilli()
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO history_running (started, seen) VALUES (?, ?)
			ON CONFLICT (started) DO UPDATE SET seen = excluded.seen`, start, now.UnixMilli()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO history_start (id, at) VALUES (1, ?) ON CONFLICT DO NOTHING`, now.UnixMilli()); err != nil {
			return err
		}
		s.started, s.seen = start, now
		return nil
	})
	if err != nil {
		log.Warn("history: cannot note that ferrybox runs", "err", err)
	}
}

func (s *Service) trim(ctx context.Context) {
	conn, log := s.db()
	now := s.now()
	if conn == nil || (!s.trimmed.IsZero() && now.Sub(s.trimmed).Abs() < trimEvery) {
		return
	}
	s.trimmed = now
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	err := s.tx(ctx, conn, func(tx *sql.Tx) error {
		for _, q := range []struct {
			sql string
			arg int64
		}{
			{`DELETE FROM history_events WHERE at < ?`, ago(keepEvents)},
			{`DELETE FROM history_events WHERE id IN (SELECT id FROM history_events ORDER BY at DESC, id DESC LIMIT -1 OFFSET ?)`, maxEvents},
			{`DELETE FROM history_host_checks WHERE at < ?`, ago(keepChecks)},
			{`DELETE FROM history_host_hours WHERE hour < ?`, ago(keepHours)},
			{`DELETE FROM history_tunnels WHERE closed < ?`, ago(keepTunnels)},
			{`DELETE FROM history_tunnels WHERE closed IS NOT NULL AND id IN (SELECT id FROM history_tunnels ORDER BY id DESC LIMIT -1 OFFSET ?)`, maxTunnelRows},
			{`DELETE FROM history_running WHERE seen < ?`, ago(keepTunnels)},
			{`DELETE FROM history_storage WHERE at < ?`, ago(keepStorage)},
			{`DELETE FROM history_storage_apps WHERE at < ?`, ago(keepStorage)},
		} {
			if _, err := tx.ExecContext(ctx, q.sql, q.arg); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		log.Warn("history: cannot drop what is old", "err", err)
	}
}

// clean makes text one short line without control characters.
func clean(text string, most int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(text); len(r) > most {
		text = string(r[:most-1]) + "…"
	}
	return text
}

func ms(n int64) time.Time { return time.UnixMilli(n).UTC() }

func msPtr(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := ms(n.Int64)
	return &t
}
