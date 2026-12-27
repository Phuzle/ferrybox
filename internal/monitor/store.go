package monitor

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/probe"
)

// Domain is the migration domain of the list of monitored servers, in the
// main database. Each server's figures are in a file of its own.
const (
	Domain     = "monitor"
	hostDomain = "monitor_host"
)

// Times are Unix milliseconds in the list, seconds in the history. Never edit
// a pushed migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create the monitored servers", SQL: `
		CREATE TABLE monitor_hosts (
			host    TEXT NOT NULL PRIMARY KEY, -- its name in the ssh settings
			file    TEXT NOT NULL UNIQUE,      -- its database, in the workspace's folder monitor
			address TEXT NOT NULL,             -- user@name:port when it was last seen, to know it again
			since   INTEGER NOT NULL,          -- switched on
			off     INTEGER                    -- switched off: only the history is left
		) STRICT`},
	{Version: 2, Name: "give this ferrybox a seat", SQL: `
		CREATE TABLE monitor_seat (
			id   INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
			name TEXT NOT NULL -- of its own rules at every probe (probe.SeatsDir)
		) STRICT`},
}

var hostMigrations = []db.Migration{
	{Version: 1, Name: "create the figures of a server", SQL: `
		CREATE TABLE about ( -- what is known of the server, as JSON
			key   TEXT NOT NULL PRIMARY KEY,
			value TEXT NOT NULL
		) STRICT, WITHOUT ROWID;
		CREATE TABLE series (
			id   INTEGER NOT NULL PRIMARY KEY,
			name TEXT NOT NULL UNIQUE, -- of the container; '' is the server
			seen INTEGER NOT NULL      -- its last sample
		) STRICT;
		CREATE TABLE blocks (
			res    INTEGER NOT NULL, -- seconds of a point: 15, 60 or 3600
			series INTEGER NOT NULL,
			at     INTEGER NOT NULL, -- where the block begins
			points BLOB NOT NULL,
			PRIMARY KEY (res, series, at)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE names ( -- of containers, by the first 12 characters of the ID
			id      TEXT NOT NULL PRIMARY KEY,
			name    TEXT NOT NULL,
			running INTEGER NOT NULL,
			seen    INTEGER NOT NULL
		) STRICT, WITHOUT ROWID;
		CREATE TABLE disks ( -- the least that was used in an hour
			mount TEXT NOT NULL,
			hour  INTEGER NOT NULL,
			used  INTEGER NOT NULL,
			PRIMARY KEY (mount, hour)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE events ( -- the probe's
			id        INTEGER NOT NULL,
			raw       INTEGER NOT NULL, -- its time by the server's clock: a new probe can count from 1 again
			at        INTEGER NOT NULL,
			since     INTEGER,
			kind      TEXT NOT NULL,
			container TEXT NOT NULL,
			mount     TEXT NOT NULL,
			mem_limit INTEGER NOT NULL,
			count     INTEGER NOT NULL,
			bytes     INTEGER NOT NULL,
			clean     INTEGER NOT NULL,
			told      INTEGER NOT NULL DEFAULT 0, -- those who listen heard of it
			PRIMARY KEY (id, raw)
		) STRICT, WITHOUT ROWID;
		CREATE INDEX events_at ON events (at);
		CREATE TABLE own ( -- ferrybox's
			id    INTEGER NOT NULL PRIMARY KEY,
			kind  TEXT NOT NULL,
			at    INTEGER NOT NULL,
			ended INTEGER
		) STRICT;
		CREATE INDEX own_at ON own (at)`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the package's migrations to r, for tests that open
// a database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

func openHostDB(ctx context.Context, path string) (*db.DB, error) {
	r := db.NewRegistry()
	r.Register(hostDomain, hostMigrations...)
	d, err := db.OpenFile(ctx, path, r)
	if err != nil {
		return nil, fmt.Errorf("its history cannot be opened: %w", err)
	}
	// It is one of several, and little is asked at the same time.
	d.SetMaxOpenConns(3)
	d.SetMaxIdleConns(1)
	return d, nil
}

// row is a server in the list.
type row struct {
	host, file, address string
	since               time.Time
	off                 *time.Time
}

type hostList struct{ conn *sql.DB }

func (l hostList) all(ctx context.Context) ([]row, error) {
	rows, err := l.conn.QueryContext(ctx, `SELECT host, file, address, since, off FROM monitor_hosts ORDER BY host`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		var r row
		var since int64
		var off sql.NullInt64
		if err := rows.Scan(&r.host, &r.file, &r.address, &since, &off); err != nil {
			return nil, err
		}
		r.since = time.UnixMilli(since).UTC()
		if off.Valid {
			t := time.UnixMilli(off.Int64).UTC()
			r.off = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (l hostList) save(ctx context.Context, r row) error {
	var off any
	if r.off != nil {
		off = r.off.UnixMilli()
	}
	_, err := l.conn.ExecContext(ctx, `INSERT INTO monitor_hosts (host, file, address, since, off) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (host) DO UPDATE SET file = excluded.file, address = excluded.address, since = excluded.since, off = excluded.off`,
		r.host, r.file, r.address, r.since.UnixMilli(), off)
	return err
}

func (l hostList) rename(ctx context.Context, from, to string) error {
	_, err := l.conn.ExecContext(ctx, `UPDATE monitor_hosts SET host = ? WHERE host = ?`, to, from)
	return err
}

func (l hostList) remove(ctx context.Context, host string) error {
	_, err := l.conn.ExecContext(ctx, `DELETE FROM monitor_hosts WHERE host = ?`, host)
	return err
}

// The history is kept three times, coarser and for longer. The points of a
// time are packed into one value: as rows of their own they would take many
// times the space.
type resolution struct {
	step, block int64 // seconds
	keep        int64
}

var (
	fine    = resolution{15, 600, 24 * 3600}
	minutes = resolution{60, 3600, 30 * 24 * 3600}
	hours   = resolution{3600, 24 * 3600, 366 * 24 * 3600}

	resolutions = []resolution{fine, minutes, hours}
)

func (r resolution) slots() int { return int(r.block / r.step) }

// What is kept, at most: a server that sends nonsense cannot fill the disk.
const (
	mostSeries = 300
	mostEvents = 5000
	mostOwn    = 1000
	keepEvents = 366 * 24 * 3600
	keepDisks  = 60 * 24 // hours
	keepNames  = 40 * 24 * 3600
	serverName = "" // no container has it
)

// store keeps what is known of one server.
type store struct {
	conn *sql.DB
}

// seat is this ferrybox's name at the probes. It is made once, by chance, and
// says nothing about whose it is.
func (l hostList) seat(ctx context.Context) (string, error) {
	b := make([]byte, 8)
	rand.Read(b)
	if _, err := l.conn.ExecContext(ctx, `INSERT INTO monitor_seat (id, name) VALUES (1, ?) ON CONFLICT (id) DO NOTHING`, hex.EncodeToString(b)); err != nil {
		return "", err
	}
	var name string
	err := l.conn.QueryRowContext(ctx, `SELECT name FROM monitor_seat`).Scan(&name)
	return name, err
}

// known is the server as it was last heard from, kept through a restart.
type known struct {
	Head *probe.Head `json:"head,omitempty"`
	Last *lastSample `json:"last,omitempty"`
	// Heard is by this computer's clock, the cursors by the server's.
	Heard int64 `json:"heard"`
	Since int64 `json:"since"`
	Fine  int64 `json:"fine"`
	// Offset is how much the server's clock is ahead, in seconds; 0 when it
	// is right.
	Offset float64 `json:"offset,omitempty"`
	Sum    string  `json:"sum,omitempty"` // of the program that was installed
	// Address is what the host's name led to.
	Address string `json:"address,omitempty"`
}

// lastSample is the newest figures.
type lastSample struct {
	At     int64         `json:"at"`
	Sample *probe.Sample `json:"sample"`
}

func (s store) known(ctx context.Context) (known, error) {
	var k known
	var text string
	err := s.conn.QueryRowContext(ctx, `SELECT value FROM about WHERE key = 'known'`).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return k, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(text), &k)
	}
	return k, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func saveKnown(ctx context.Context, x execer, k known) error {
	b, err := json.Marshal(k)
	if err != nil {
		return err
	}
	_, err = x.ExecContext(ctx, `INSERT INTO about (key, value) VALUES ('known', ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, string(b))
	return err
}

// name is a container's name, and whether it ran when Docker was last asked.
type name struct {
	name    string
	running bool
}

func (s store) names(ctx context.Context) (map[string]name, error) {
	out := map[string]name{}
	err := each(ctx, s.conn, func(rows *sql.Rows) error {
		var id string
		var n name
		if err := rows.Scan(&id, &n.name, &n.running); err != nil {
			return err
		}
		out[id] = n
		return nil
	}, `SELECT id, name, running FROM names`)
	return out, err
}

// each has do scan every row.
func each(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, do func(*sql.Rows) error, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := do(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// slot is one point of a series, on its way to its place.
type slot struct {
	res    resolution
	series string
	at     int64 // where the point begins
	p      point
}

// batch is what one visit brought, checked and by this computer's clock.
type batch struct {
	slots  []slot
	disks  map[string]map[int64]int64 // mount, hour: the least used
	names  map[string]name            // nil: Docker was not asked, or not allowed
	events []probe.Event              // with the container's name
	given  []probe.Event              // the same, as they came: with its ID
	raw    []int64                    // of each event, its own time
	known  known
}

// put stores a batch: all of it, or nothing. The same batch twice is the same
// as once, and what comes late goes to its place.
func (s store) put(ctx context.Context, b batch, now time.Time) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := s.series(ctx, tx, b.slots)
	if err != nil {
		return err
	}
	type key struct {
		res    int64
		series string
		at     int64
	}
	groups := map[key][]slot{}
	for _, x := range b.slots {
		if ids[x.series] == 0 || x.at < now.Unix()-x.res.keep {
			continue
		}
		k := key{x.res.step, x.series, x.at - x.at%x.res.block}
		groups[k] = append(groups[k], x)
	}
	for k, list := range groups {
		id, res, wide := ids[k.series], list[0].res, k.series == serverName
		all, err := loadBlock(ctx, tx, res, id, k.at, wide)
		if err != nil {
			return err
		}
		for _, x := range list {
			all[(x.at-k.at)/res.step] = x.p
		}
		if err := saveBlock(ctx, tx, res, id, k.at, all, wide); err != nil {
			return err
		}
		if res != minutes {
			continue
		}
		// A block of minutes is an hour, which is one point of the next.
		day := k.at - k.at%hours.block
		of, err := loadBlock(ctx, tx, hours, id, day, wide)
		if err != nil {
			return err
		}
		of[(k.at-day)/hours.step] = merge(all)
		if err := saveBlock(ctx, tx, hours, id, day, of, wide); err != nil {
			return err
		}
	}
	for mount, list := range b.disks {
		for hour, used := range list {
			if _, err := tx.ExecContext(ctx, `INSERT INTO disks (mount, hour, used) VALUES (?, ?, ?)
				ON CONFLICT (mount, hour) DO UPDATE SET used = MIN(used, excluded.used)`, mount, hour, used); err != nil {
				return err
			}
		}
	}
	if b.names != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE names SET running = 0`); err != nil {
			return err
		}
		for id, n := range b.names {
			if _, err := tx.ExecContext(ctx, `INSERT INTO names (id, name, running, seen) VALUES (?, ?, ?, ?)
				ON CONFLICT (id) DO UPDATE SET name = excluded.name, running = excluded.running, seen = excluded.seen`, id, n.name, n.running, now.Unix()); err != nil {
				return err
			}
		}
	}
	for i, e := range b.events {
		var since any
		if e.From != nil {
			since = e.From.Unix()
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO events (id, raw, at, since, kind, container, mount, mem_limit, count, bytes, clean)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			e.ID, b.raw[i], e.At.Unix(), since, e.Kind, e.Container, e.Mount, e.Limit, e.Count, e.Bytes, e.Clean); err != nil {
			return err
		}
	}
	if err := saveKnown(ctx, tx, b.known); err != nil {
		return err
	}
	return tx.Commit()
}

// untold are the events of b that nobody heard of yet, by their place.
func (s store) untold(ctx context.Context, b batch) ([]int, error) {
	var out []int
	for i, e := range b.events {
		var told bool
		if err := s.conn.QueryRowContext(ctx, `SELECT told FROM events WHERE id = ? AND raw = ?`, e.ID, b.raw[i]).Scan(&told); err != nil {
			return nil, err
		}
		if !told {
			out = append(out, i)
		}
	}
	return out, nil
}

// heard notes that everybody heard of b, and how far the server was read.
func (s store) heard(ctx context.Context, b batch, k known) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, e := range b.events {
		if _, err := tx.ExecContext(ctx, `UPDATE events SET told = 1 WHERE id = ? AND raw = ?`, e.ID, b.raw[i]); err != nil {
			return err
		}
	}
	if err := saveKnown(ctx, tx, k); err != nil {
		return err
	}
	return tx.Commit()
}

func loadBlock(ctx context.Context, tx *sql.Tx, res resolution, series, at int64, wide bool) ([]point, error) {
	var b []byte
	err := tx.QueryRowContext(ctx, `SELECT points FROM blocks WHERE res = ? AND series = ? AND at = ?`, res.step, series, at).Scan(&b)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return unpack(b, res.slots(), wide), nil
}

func saveBlock(ctx context.Context, tx *sql.Tx, res resolution, series, at int64, points []point, wide bool) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO blocks (res, series, at, points) VALUES (?, ?, ?, ?)
		ON CONFLICT (res, series, at) DO UPDATE SET points = excluded.points`, res.step, series, at, pack(points, wide))
	return err
}

// series gives the numbers of the series in slots, and makes those that are
// new as long as there is room. One without a number is not kept.
func (s store) series(ctx context.Context, tx *sql.Tx, slots []slot) (map[string]int64, error) {
	seen := map[string]int64{}
	for _, x := range slots {
		seen[x.series] = max(seen[x.series], x.at)
	}
	ids := map[string]int64{}
	if err := each(ctx, tx, func(rows *sql.Rows) error {
		var id int64
		var n string
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		ids[n] = id
		return nil
	}, `SELECT id, name FROM series`); err != nil {
		return nil, err
	}
	count := len(ids)
	for _, n := range slices.Sorted(maps.Keys(seen)) {
		if id, ok := ids[n]; ok {
			if _, err := tx.ExecContext(ctx, `UPDATE series SET seen = MAX(seen, ?) WHERE id = ?`, seen[n], id); err != nil {
				return nil, err
			}
			continue
		}
		if count >= mostSeries && n != serverName {
			continue
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO series (name, seen) VALUES (?, ?) RETURNING id`, n, seen[n]).Scan(&id); err != nil {
			return nil, err
		}
		ids[n] = id
		count++
	}
	return ids, nil
}

// prune drops what is too old or too much.
func (s store) prune(ctx context.Context, now time.Time) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now.Unix()
	var ids []int64
	if err := each(ctx, tx, func(rows *sql.Rows) error {
		var id int64
		err := rows.Scan(&id)
		ids = append(ids, id)
		return err
	}, `SELECT id FROM series`); err != nil {
		return err
	}
	do := func(query string, args ...any) {
		if err == nil {
			_, err = tx.ExecContext(ctx, query, args...)
		}
	}
	for _, r := range resolutions {
		for _, id := range ids {
			do(`DELETE FROM blocks WHERE res = ? AND series = ? AND at < ?`, r.step, id, at-r.keep-r.block)
		}
	}
	// When it is full, those that were seen last stay.
	do(`DELETE FROM series WHERE name <> '' AND (seen < ? OR id IN (SELECT id FROM series WHERE name <> '' ORDER BY seen DESC LIMIT -1 OFFSET ?))`, at-hours.keep-hours.block, mostSeries*9/10)
	do(`DELETE FROM blocks WHERE series NOT IN (SELECT id FROM series)`)
	do(`DELETE FROM names WHERE seen < ?`, at-keepNames)
	do(`DELETE FROM disks WHERE hour < ?`, at/3600-keepDisks)
	do(`DELETE FROM events WHERE at < ? OR at < (SELECT at FROM events ORDER BY at DESC LIMIT 1 OFFSET ?)`, at-keepEvents, mostEvents)
	do(`DELETE FROM own WHERE (at < ? OR id IN (SELECT id FROM own ORDER BY id DESC LIMIT -1 OFFSET ?)) AND ended IS NOT NULL`, at-keepEvents, mostOwn)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// empty says whether there is no history left.
func (s store) empty(ctx context.Context) (bool, error) {
	var n int
	err := s.conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM blocks LIMIT 1)`).Scan(&n)
	return n == 0, err
}

// span is a range of the history: n points, step seconds apart.
type span struct {
	name string
	step int64
	n    int
	from resolution
}

// About 300 points each, as wide as a chart: more would not be seen.
var spans = []span{
	{"1h", 15, 240, fine},
	{"24h", 300, 288, minutes},
	{"7d", 1800, 336, minutes},
	{"30d", 7200, 360, hours},
	{"1y", 86400, 365, hours},
}

// Ranges are the names of the ranges.
func Ranges() []string {
	var out []string
	for _, s := range spans {
		out = append(out, s.name)
	}
	return out
}

func spanNamed(n string) (span, bool) {
	i := slices.IndexFunc(spans, func(s span) bool { return s.name == n })
	if i < 0 {
		return span{}, false
	}
	return spans[i], true
}

func (p span) long() time.Duration { return time.Duration(int64(p.n)*p.step) * time.Second }

var errNoSeries = errors.New("there is no history of a container with that name")

// history reads a range of the server ("") or of a container.
func (s store) history(ctx context.Context, series string, p span, now time.Time) (History, error) {
	wide := series == serverName
	end := (now.Unix()/p.step + 1) * p.step
	start := end - int64(p.n)*p.step
	buckets := make([][]point, p.n)
	read := func(res resolution, id int64, put func(at int64, v point)) error {
		return each(ctx, s.conn, func(rows *sql.Rows) error {
			var at int64
			var b []byte
			if err := rows.Scan(&at, &b); err != nil {
				return err
			}
			for i, v := range unpack(b, res.slots(), wide) {
				if t := at + int64(i)*res.step; v.ok && t >= start && t < end {
					put(t, v)
				}
			}
			return nil
		}, `SELECT at, points FROM blocks WHERE res = ? AND series = ? AND at > ? AND at < ? ORDER BY at`, res.step, id, start-res.block, end)
	}
	var id int64
	switch err := s.conn.QueryRowContext(ctx, `SELECT id FROM series WHERE name = ?`, series).Scan(&id); {
	case errors.Is(err, sql.ErrNoRows) && !wide:
		return History{}, errNoSeries
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return History{}, err
	case err == nil:
		if err := read(p.from, id, func(at int64, v point) {
			i := (at - start) / p.step
			buckets[i] = append(buckets[i], v)
		}); err != nil {
			return History{}, err
		}
		if p.from == fine {
			// A probe that starts again forgets the last fine samples: the
			// minute they are in is there all the same.
			if err := read(minutes, id, func(at int64, v point) {
				for t := at; t < at+60; t += p.step {
					if i := (t - start) / p.step; i < int64(p.n) && len(buckets[i]) == 0 {
						buckets[i] = []point{v}
					}
				}
			}); err != nil {
				return History{}, err
			}
		}
	}
	out := History{From: time.Unix(start, 0).UTC(), Step: p.step}
	list := func(m int, unit float64) []*float64 {
		v := make([]*float64, p.n)
		for i, b := range buckets {
			if x := merge(b); x.ok {
				f := float64(x.v[m]) * unit
				if unit < 1 {
					f = float64(x.v[m]) / (1 / unit) // 12.34, not 12.340000000000002
				}
				v[i] = &f
			}
		}
		return v
	}
	out.CPU, out.CPUMax, out.Memory = list(mCPU, 0.01), list(mCPUMax, 0.01), list(mMemory, 1024)
	if wide {
		out.Load, out.Swap, out.Disk = list(mLoad, 0.01), list(mSwap, 1024), list(mDisk, 1024)
		out.Read, out.Write, out.NetIn, out.NetOut = list(mRead, 1), list(mWrite, 1), list(mIn, 1), list(mOut, 1)
	}
	return out, nil
}
