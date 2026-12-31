package docker

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// Domain is the package's migration domain in the metadata database.
const Domain = "docker"

// The history is kept three times, coarser and for longer. Detail comes in
// all the time, so it is written in the order it comes (minute, then series),
// which touches two or three pages of the file a minute; the others are made
// of it once an hour, in the order they are read. The points are packed into
// one value per row: as rows of their own they would take three times the
// space.
//
// There is no row for a time that was not measured. Never edit a pushed
// migration: add a new version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create the usage history", SQL: `
		CREATE TABLE docker_series (
			id   INTEGER NOT NULL PRIMARY KEY,
			name TEXT NOT NULL UNIQUE, -- of the container; '' is the machine
			seen INTEGER NOT NULL      -- the last hour with a reading
		) STRICT;
		CREATE TABLE docker_detail ( -- 6 points, 10 seconds each
			minute INTEGER NOT NULL,
			series INTEGER NOT NULL,
			points BLOB NOT NULL,
			PRIMARY KEY (minute, series)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE docker_minutes ( -- 60 points, a minute each
			id     INTEGER NOT NULL PRIMARY KEY,
			series INTEGER NOT NULL,
			hour   INTEGER NOT NULL,
			points BLOB NOT NULL,
			UNIQUE (series, hour)
		) STRICT;
		CREATE INDEX docker_minutes_hour ON docker_minutes (hour);
		CREATE TABLE docker_hours (
			series  INTEGER NOT NULL,
			hour    INTEGER NOT NULL,
			cpu     INTEGER NOT NULL,
			cpu_max INTEGER NOT NULL,
			mem     INTEGER NOT NULL,
			mem_max INTEGER NOT NULL,
			net_in  INTEGER NOT NULL,
			net_out INTEGER NOT NULL,
			PRIMARY KEY (series, hour)
		) STRICT, WITHOUT ROWID;
		CREATE INDEX docker_hours_hour ON docker_hours (hour)`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the docker migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

// What is kept, and for how long.
const (
	slotLength     = 10 * time.Second
	slotsPerMinute = int(time.Minute / slotLength)

	keepDetail  = 24 * 60            // minutes
	keepMinutes = 30 * 24            // hours
	keepHours   = 366 * 24           // hours
	keepPending = 30 * time.Minute   // of what cannot be written
	peakHours   = 30 * 24            // Container.MemPeak looks back this far
	pruneRows   = 500                // at most, of each table, a minute
	machineName = ""                 // no container has it
	cpuUnit     = 0.01               // percent
	memUnit     = int64(1024)        // bytes
	maxRate     = float64(1 << 40)   // bytes a second; more is a mistake
	maxCPU      = float64(100 << 10) // percent: a thousand cores
)

// sample is one reading, as it comes.
type sample struct {
	cpu     float64
	memory  int64
	in, out float64
}

// point is a time of the history, in its units: 0.01 percent, kB and bytes a
// second. The zero point is one that nobody measured.
type point struct {
	ok            bool
	cpu, cpuMax   int64
	mem, memMax   int64
	netIn, netOut int64
}

func newPoint(s sample) point {
	p := point{ok: true,
		cpu:   int64(math.Round(min(max(s.cpu, 0), maxCPU) / cpuUnit)),
		mem:   max(s.memory, 0) / memUnit,
		netIn: int64(min(max(s.in, 0), maxRate)), netOut: int64(min(max(s.out, 0), maxRate))}
	p.cpuMax, p.memMax = p.cpu, p.mem
	return p
}

// merge is the average of what was measured, and the highest of it.
func merge(points []point) point {
	var out point
	n := int64(0)
	for _, p := range points {
		if !p.ok {
			continue
		}
		n++
		out.cpu += p.cpu
		out.mem += p.mem
		out.netIn += p.netIn
		out.netOut += p.netOut
		out.cpuMax = max(out.cpuMax, p.cpuMax)
		out.memMax = max(out.memMax, p.memMax)
	}
	if n == 0 {
		return point{}
	}
	half := n / 2
	out.ok = true
	out.cpu, out.mem = (out.cpu+half)/n, (out.mem+half)/n
	out.netIn, out.netOut = (out.netIn+half)/n, (out.netOut+half)/n
	return out
}

// pack writes points small: numbers of as many bytes as they need, and of
// the memory only how much it changed. peaks are left out of the detail,
// where they are the point itself.
func pack(points []point, peaks bool) []byte {
	b := make([]byte, 0, 10*len(points))
	mem := int64(0)
	for _, p := range points {
		if !p.ok {
			b = append(b, 0)
			continue
		}
		b = binary.AppendUvarint(b, uint64(p.cpu)+1)
		b = binary.AppendVarint(b, p.mem-mem)
		b = binary.AppendUvarint(b, uint64(p.netIn))
		b = binary.AppendUvarint(b, uint64(p.netOut))
		if peaks {
			b = binary.AppendUvarint(b, uint64(p.cpuMax-p.cpu))
			b = binary.AppendUvarint(b, uint64(p.memMax-p.mem))
		}
		mem = p.mem
	}
	return b
}

// unpack reads n points. What is damaged is as not measured.
func unpack(b []byte, n int, peaks bool) []point {
	out := make([]point, n)
	bad := false
	u := func() int64 {
		v, w := binary.Uvarint(b)
		if w <= 0 || v > math.MaxInt64 {
			bad, b = true, nil
			return 0
		}
		b = b[w:]
		return int64(v)
	}
	mem := int64(0)
	for i := range out {
		cpu := u()
		if bad {
			break
		}
		if cpu == 0 {
			continue
		}
		d, w := binary.Varint(b)
		if w <= 0 {
			break
		}
		b = b[w:]
		mem += d
		p := point{ok: true, cpu: cpu - 1, mem: mem, netIn: u(), netOut: u()}
		p.cpuMax, p.memMax = p.cpu, p.mem
		if peaks {
			p.cpuMax += u()
			p.memMax += u()
		}
		if bad {
			break
		}
		out[i] = p
	}
	return out
}

// store keeps the history. What comes in waits in memory, and is written once
// a minute in one transaction.
type store struct {
	conn *sql.DB
	now  func() time.Time

	mu      sync.Mutex
	pending map[int64]map[string]*[slotsPerMinute]point // by minute and name

	// writeMu is held while writing; it guards the rest.
	writeMu sync.Mutex
	// rolled is the first hour whose detail is not yet in the coarser
	// tables; 0 before it was looked up.
	rolled int64
	ids    map[string]int64
}

func newStore(conn *sql.DB, now func() time.Time) *store {
	return &store{conn: conn, now: now, pending: map[int64]map[string]*[slotsPerMinute]point{}, ids: map[string]int64{}}
}

// add takes a reading. It never waits for the disk.
func (s *store) add(name string, at time.Time, v sample) {
	minute, slot := at.Unix()/60, int(at.Unix()%60)/int(slotLength.Seconds())
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.pending[minute]
	if m == nil {
		m = map[string]*[slotsPerMinute]point{}
		s.pending[minute] = m
	}
	if m[name] == nil {
		m[name] = &[slotsPerMinute]point{}
	}
	if p := &m[name][slot]; p.ok {
		*p = merge([]point{*p, newPoint(v)})
	} else {
		*p = newPoint(v)
	}
}

// addSpan is add for a reading that is the average since the one at from: it
// holds for the time between them too. A server that nobody looks at is read
// once a minute, and its chart would else be mostly holes. from can be zero,
// and a longer time is one in which nobody measured.
func (s *store) addSpan(name string, from, at time.Time, v sample) {
	slot := func(t time.Time) int64 { return t.Unix() / int64(slotLength/time.Second) }
	if gap := at.Sub(from); !from.IsZero() && gap > 0 && gap <= slowRound+2*slotLength {
		for n := slot(from) + 1; n < slot(at); n++ {
			s.add(name, time.Unix(n*int64(slotLength/time.Second), 0), v)
		}
	}
	s.add(name, at, v)
}

// flush writes the minutes that are over (all of them with final), makes the
// coarser history of one hour if one is over, and drops some of what is old.
func (s *store) flush(ctx context.Context, final bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	minute := s.now().Unix() / 60
	batch := map[int64]map[string]*[slotsPerMinute]point{}
	s.mu.Lock()
	for m, series := range s.pending {
		if m < minute || final {
			batch[m] = series
		}
	}
	s.mu.Unlock()

	err := s.write(ctx, minute, batch)
	if err != nil {
		s.ids = map[string]int64{} // some may not have been committed
		s.rolled = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for m := range batch {
		if err == nil || m < minute-int64(keepPending/time.Minute) {
			delete(s.pending, m)
		}
	}
	return err
}

func (s *store) write(ctx context.Context, minute int64, batch map[int64]map[string]*[slotsPerMinute]point) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	insert, err := tx.PrepareContext(ctx, `INSERT INTO docker_detail (minute, series, points) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for m, series := range batch {
		for name, slots := range series {
			id, err := s.id(ctx, tx, name, m/60)
			if err != nil {
				return err
			}
			res, err := insert.ExecContext(ctx, m, id, pack(slots[:], false))
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				continue
			}
			// ferrybox started again within this minute, or the clock went back.
			if err := fill(ctx, tx, m, id, slots[:]); err != nil {
				return err
			}
		}
	}
	hour := minute / 60
	if err := s.roll(ctx, tx, hour); err != nil {
		return err
	}
	if err := s.prune(ctx, tx, minute); err != nil {
		return err
	}
	return tx.Commit()
}

// fill adds slots to a minute that is there.
func fill(ctx context.Context, tx *sql.Tx, minute, id int64, slots []point) error {
	var b []byte
	if err := tx.QueryRowContext(ctx, `SELECT points FROM docker_detail WHERE minute = ? AND series = ?`, minute, id).Scan(&b); err != nil {
		return err
	}
	both := unpack(b, slotsPerMinute, false)
	for i, p := range slots {
		if p.ok {
			both[i] = p
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE docker_detail SET points = ? WHERE minute = ? AND series = ?`, pack(both, false), minute, id)
	return err
}

func (s *store) id(ctx context.Context, tx *sql.Tx, name string, hour int64) (int64, error) {
	if id, ok := s.ids[name]; ok {
		return id, nil
	}
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO docker_series (name, seen) VALUES (?, ?)
		ON CONFLICT (name) DO UPDATE SET seen = MAX(seen, excluded.seen) RETURNING id`, name, hour).Scan(&id)
	if err == nil {
		s.ids[name] = id
	}
	return id, err
}

// roll makes the minutes and the hour of the oldest hour that is over and was
// not done yet. One at a time: after days off there can be a day of them.
func (s *store) roll(ctx context.Context, tx *sql.Tx, hour int64) error {
	if s.rolled == 0 {
		var last sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(hour) FROM docker_hours WHERE hour < ?`, hour).Scan(&last); err != nil {
			return err
		}
		s.rolled = 1
		if last.Valid {
			s.rolled = last.Int64 + 1
		}
	}
	if s.rolled >= hour {
		return nil
	}
	var first sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MIN(minute) FROM docker_detail WHERE minute >= ? AND minute < ?`, s.rolled*60, hour*60).Scan(&first); err != nil {
		return err
	}
	if !first.Valid {
		s.rolled = hour
		return nil
	}
	at := first.Int64 / 60
	rows, err := tx.QueryContext(ctx, `SELECT series, minute, points FROM docker_detail WHERE minute >= ? AND minute < ?`, at*60, (at+1)*60)
	if err != nil {
		return err
	}
	type hourOf struct {
		minutes [60]point
		slots   []point
	}
	all := map[int64]*hourOf{}
	for rows.Next() {
		var id, m int64
		var b []byte
		if err := rows.Scan(&id, &m, &b); err != nil {
			rows.Close()
			return err
		}
		h := all[id]
		if h == nil {
			h = &hourOf{}
			all[id] = h
		}
		slots := unpack(b, slotsPerMinute, false)
		h.minutes[m%60] = merge(slots)
		h.slots = append(h.slots, slots...)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for id, h := range all {
		p := merge(h.slots)
		if !p.ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO docker_minutes (series, hour, points) VALUES (?, ?, ?)`, id, at, pack(h.minutes[:], true)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO docker_hours (series, hour, cpu, cpu_max, mem, mem_max, net_in, net_out)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, at, p.cpu, p.cpuMax, p.mem, p.memMax, p.netIn, p.netOut); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE docker_series SET seen = MAX(seen, ?) WHERE id = ?`, at, id); err != nil {
			return err
		}
	}
	s.rolled = at + 1
	return nil
}

// prune drops what is too old, a little at a time, and never detail that is
// not in the coarser tables yet.
func (s *store) prune(ctx context.Context, tx *sql.Tx, minute int64) error {
	hour := minute / 60
	for _, q := range []struct {
		sql string
		arg int64
	}{
		{`DELETE FROM docker_detail WHERE (minute, series) IN (SELECT minute, series FROM docker_detail WHERE minute < ? ORDER BY minute LIMIT ?)`,
			min(minute-keepDetail, s.rolled*60)},
		{`DELETE FROM docker_minutes WHERE id IN (SELECT id FROM docker_minutes WHERE hour < ? ORDER BY hour LIMIT ?)`, hour - keepMinutes},
		{`DELETE FROM docker_hours WHERE (series, hour) IN (SELECT series, hour FROM docker_hours WHERE hour < ? ORDER BY hour LIMIT ?)`, hour - keepHours},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.arg, pruneRows); err != nil {
			return err
		}
	}
	if minute%60 != 0 {
		return nil
	}
	// A day later than its last hour, so that no row is left without a name.
	res, err := tx.ExecContext(ctx, `DELETE FROM docker_series WHERE seen < ?`, hour-keepHours-24)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.ids = map[string]int64{}
	}
	return nil
}

// peaks is the most memory each series took in the last 30 days.
func (s *store) peaks(ctx context.Context) (map[string]int64, error) {
	now := s.now().Unix() / 3600
	out := map[string]int64{}
	rows, err := s.conn.QueryContext(ctx, `SELECT s.name, (SELECT MAX(mem_max) FROM docker_hours WHERE series = s.id AND hour >= ?1)
		FROM docker_series s WHERE s.seen >= ?1`, now-peakHours)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var most sql.NullInt64
		if err := rows.Scan(&name, &most); err != nil {
			return nil, err
		}
		out[name] = most.Int64 * memUnit
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// And what is not in the hours yet.
	last := now - 1
	detail, err := s.conn.QueryContext(ctx, `SELECT s.name, d.points FROM docker_detail d JOIN docker_series s ON s.id = d.series WHERE d.minute >= ?`, last*60)
	if err != nil {
		return nil, err
	}
	defer detail.Close()
	for detail.Next() {
		var name string
		var b []byte
		if err := detail.Scan(&name, &b); err != nil {
			return nil, err
		}
		out[name] = max(out[name], merge(unpack(b, slotsPerMinute, false)).memMax*memUnit)
	}
	return out, detail.Err()
}

// lastReading is when Docker was last measured: to 10 seconds, or the hour if
// that is long ago. It is zero if it never was.
func lastReading(ctx context.Context, conn *sql.DB) (time.Time, error) {
	rows, err := conn.QueryContext(ctx, `SELECT minute, points FROM docker_detail WHERE minute = (SELECT MAX(minute) FROM docker_detail)`)
	if err != nil {
		return time.Time{}, err
	}
	defer rows.Close()
	last := int64(0)
	for rows.Next() {
		var minute int64
		var b []byte
		if err := rows.Scan(&minute, &b); err != nil {
			return time.Time{}, err
		}
		for i, p := range unpack(b, slotsPerMinute, false) {
			if p.ok {
				last = max(last, minute*60+int64(i)*int64(slotLength/time.Second))
			}
		}
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, err
	}
	if last == 0 {
		var hour sql.NullInt64
		if err := conn.QueryRowContext(ctx, `SELECT MAX(seen) FROM docker_series`).Scan(&hour); err != nil || !hour.Valid {
			return time.Time{}, err
		}
		last = hour.Int64 * 3600
	}
	return time.Unix(last, 0).UTC(), nil
}

// size is how much of the database the history takes. It reads all of it.
func (s *store) size(ctx context.Context) (int64, error) {
	var sum int64
	rows, err := s.conn.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE tbl_name IN ('docker_series', 'docker_detail', 'docker_minutes', 'docker_hours') AND rootpage > 0`)
	if err != nil {
		return 0, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return 0, err
		}
		names = append(names, n)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	for _, n := range names {
		var b sql.NullInt64
		if err := s.conn.QueryRowContext(ctx, `SELECT pgsize FROM dbstat WHERE name = ? AND aggregate = TRUE`, n).Scan(&b); err != nil {
			return 0, err
		}
		sum += b.Int64
	}
	return sum, nil
}
