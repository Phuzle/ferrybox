package drill

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	// KeepTests is how many tests of a job are kept.
	KeepTests = 50
	// rememberRows is how long a table that had rows is still expected to be
	// there and to have some.
	rememberRows = 30 * 24 * time.Hour
	// maxGone is how many missing tables of a job are remembered: names come
	// from the backup, and could be new ones each time.
	maxGone = 2000
)

// ErrUnknown: no such app, job, snapshot or test.
var ErrUnknown = errors.New("not found")

type testStore struct{ db *sql.DB }

func stampOf(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func parseStamp(s string) time.Time { t, _ := time.Parse(time.RFC3339, s); return t }

const testColumns = `id, tenant, job, tag, manifest, trigger, state, result, started_at, ended_at, test`

func scanTest(r interface{ Scan(...any) error }) (Test, error) {
	var t Test
	var row Test
	var body string
	if err := r.Scan(&row.ID, &row.Tenant, &row.Job, &row.Tag, &row.manifest, &row.Trigger, &row.State, &row.Result, &row.Started, &row.Ended, &body); err != nil {
		return t, err
	}
	if body != "" {
		if err := json.Unmarshal([]byte(body), &t); err != nil {
			return t, fmt.Errorf("test %d: %w", row.ID, err)
		}
	}
	t.ID, t.Tenant, t.Job, t.Tag, t.manifest, t.Trigger, t.State, t.Result, t.Started, t.Ended = row.ID, row.Tenant, row.Job,
		row.Tag, row.manifest, row.Trigger, row.State, row.Result, row.Started, row.Ended
	t.fill()
	return t, nil
}

func (s *testStore) begin(ctx context.Context, t *Test) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO sync_tests (tenant, job, tag, manifest, trigger, state, started_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.Tenant, t.Job, t.Tag, t.manifest, t.Trigger, t.State, t.Started)
	if err != nil {
		return err
	}
	t.ID, err = res.LastInsertId()
	return err
}

// end records an ended test, with what it counted, and forgets the job's
// oldest ones.
func (s *testStore) end(ctx context.Context, t Test, counts *counts) error {
	body, err := json.Marshal(t)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sync_tests SET state = ?, result = ?, ended_at = ?, test = ? WHERE id = ?`,
		t.State, t.Result, t.Ended, string(body), t.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_tests WHERE tenant = ?1 AND job = ?2 AND id <= coalesce(
		(SELECT id FROM sync_tests WHERE tenant = ?1 AND job = ?2 ORDER BY id DESC LIMIT 1 OFFSET ?3), 0)`, t.Tenant, t.Job, KeepTests); err != nil {
		return err
	}
	if counts != nil {
		if err := counts.save(ctx, tx, t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *testStore) test(ctx context.Context, id int64) (Test, error) {
	t, err := scanTest(s.db.QueryRowContext(ctx, `SELECT `+testColumns+` FROM sync_tests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, fmt.Errorf("test %d: %w", id, ErrUnknown)
	}
	return t, err
}

// tests lists tests, newest first; tenant, job and before (an id) narrow it.
func (s *testStore) tests(ctx context.Context, tenant, job string, before int64, limit int) ([]Test, error) {
	return s.query(ctx, `SELECT `+testColumns+` FROM sync_tests WHERE (?1 = '' OR tenant = ?1) AND (?2 = '' OR job = ?2) AND (?3 = 0 OR id < ?3)
		ORDER BY id DESC LIMIT ?4`, tenant, job, before, limit)
}

// newest is every job's newest test, by "tenant/job"; ended leaves out the
// one that runs.
func (s *testStore) newest(ctx context.Context, ended bool) (map[string]Test, error) {
	list, err := s.query(ctx, `SELECT `+testColumns+` FROM sync_tests WHERE id IN
		(SELECT max(id) FROM sync_tests WHERE NOT ? OR state != 'running' GROUP BY tenant, job)`, ended)
	out := map[string]Test{}
	for _, t := range list {
		out[t.Tenant+"/"+t.Job] = t
	}
	return out, err
}

func (s *testStore) query(ctx context.Context, q string, args ...any) ([]Test, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Test{}
	for rows.Next() {
		t, err := scanTest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// interrupt ends a test that is recorded as running and is not: ferrybox
// stopped, or its end could not be saved.
func (s *testStore) interrupt(ctx context.Context, now, why string) (int, error) {
	list, err := s.query(ctx, `SELECT `+testColumns+` FROM sync_tests WHERE state = 'running'`)
	for _, t := range list {
		if err == nil {
			t.State, t.Ended, t.Summary = StateInterrupted, now, why
			err = s.end(ctx, t, nil)
		}
	}
	return len(list), err
}

// interrupted counts the newest tests of a job that ferrybox's end cut off,
// one after the other.
func (s *testStore) interrupted(ctx context.Context, tenant, job string) (n int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM sync_tests WHERE tenant = ?1 AND job = ?2 AND state = 'interrupted'
		AND id > coalesce((SELECT max(id) FROM sync_tests WHERE tenant = ?1 AND job = ?2 AND state != 'interrupted'), 0)`, tenant, job).Scan(&n)
	return n, err
}

// backingUp says whether a pull runs.
func (s *testStore) backingUp(ctx context.Context) (on bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_runs WHERE state = 'running')`).Scan(&on)
	return on, err
}

func (s *testStore) setOften(ctx context.Context, tenant, often string) error {
	var err error
	if often == Off {
		_, err = s.db.ExecContext(ctx, `DELETE FROM sync_test_schedules WHERE tenant = ?`, tenant)
	} else {
		_, err = s.db.ExecContext(ctx, `INSERT INTO sync_test_schedules (tenant, often) VALUES (?, ?)
			ON CONFLICT (tenant) DO UPDATE SET often = excluded.often`, tenant, often)
	}
	return err
}

// jobRow is a job with its newest snapshot.
type jobRow struct{ tenant, job, tag, manifest string }

// jobs lists every job that has a snapshot, by tenant and job.
func (s *testStore) jobs(ctx context.Context) ([]jobRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, job, tag, manifest FROM (SELECT *, row_number()
		OVER (PARTITION BY tenant, job ORDER BY committed_ns DESC, tag DESC) AS n FROM sync_snapshots) WHERE n = 1 ORDER BY tenant, job`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []jobRow
	for rows.Next() {
		var j jobRow
		if err := rows.Scan(&j.tenant, &j.job, &j.tag, &j.manifest); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// often is every tenant's schedule, Off included, by name.
func (s *testStore) often(ctx context.Context) (names []string, often map[string]string, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.name, coalesce(o.often, 'off') FROM sync_tenants t
		LEFT JOIN sync_test_schedules o ON o.tenant = t.name ORDER BY t.name`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	often = map[string]string{}
	for rows.Next() {
		var n, o string
		if err := rows.Scan(&n, &o); err != nil {
			return nil, nil, err
		}
		names, often[n] = append(names, n), o
	}
	return names, often, rows.Err()
}

// seen is what earlier tests counted in a table.
type seen struct {
	rows    int64
	at      string
	hadRows int64
	hadAt   string
}

// had is the last count above zero and its time, or zeros if there is none
// or, for one before the last count, it is from before limit.
func (v seen) had(limit time.Time) (rows int64, at string) {
	if v.rows > 0 {
		return v.rows, v.at
	}
	if v.hadRows > 0 && parseStamp(v.hadAt).After(limit) {
		return v.hadRows, v.hadAt
	}
	return 0, ""
}

// counts are a job's tables, by database and name: before this test, and in
// it.
type counts struct {
	before map[string]map[string]seen
	now    map[string]map[string]int64
	// kept are databases whose old counts stay: this test could not look.
	kept map[string]bool
	// gone are tables with rows that this backup lacks, by database. They
	// stay remembered, so the next tests miss them too, until rememberRows
	// after rows were last seen in them.
	gone map[string][]string
}

func (s *testStore) counts(ctx context.Context, tenant, job string) (*counts, error) {
	c := &counts{before: map[string]map[string]seen{}, now: map[string]map[string]int64{}, kept: map[string]bool{}, gone: map[string][]string{}}
	rows, err := s.db.QueryContext(ctx, `SELECT database, name, rows, at, had_rows, had_at FROM sync_test_tables WHERE tenant = ? AND job = ?`, tenant, job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d, n string
		var v seen
		if err := rows.Scan(&d, &n, &v.rows, &v.at, &v.hadRows, &v.hadAt); err != nil {
			return nil, err
		}
		if c.before[d] == nil {
			c.before[d] = map[string]seen{}
		}
		c.before[d][n] = v
	}
	return c, rows.Err()
}

// save makes this test's counts the ones the next is compared with.
func (c *counts) save(ctx context.Context, tx *sql.Tx, t Test) error {
	for d := range c.before {
		if c.kept[d] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_test_tables WHERE tenant = ? AND job = ? AND database = ?`, t.Tenant, t.Job, d); err != nil {
			return err
		}
	}
	add := func(d, name string, v seen) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO sync_test_tables (tenant, job, database, name, rows, at, had_rows, had_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			t.Tenant, t.Job, d, name, v.rows, v.at, v.hadRows, v.hadAt)
		return err
	}
	for d, tables := range c.now {
		for name, n := range tables {
			v := seen{rows: n, at: t.Started, hadRows: n, hadAt: t.Started}
			if n == 0 {
				old := c.before[d][name]
				v.hadRows, v.hadAt = old.hadRows, old.hadAt
			}
			if err := add(d, name, v); err != nil {
				return err
			}
		}
	}
	limit, left := parseStamp(t.Started).Add(-rememberRows), maxGone
	for _, d := range slices.Sorted(mapKeys(c.gone)) {
		for _, name := range c.gone[d] {
			if left == 0 {
				return nil
			}
			v := c.before[d][name]
			if !parseStamp(v.hadAt).After(limit) {
				continue
			}
			v.rows, v.at = 0, t.Started // reported now; had says for how long
			if err := add(d, name, v); err != nil {
				return err
			}
			left--
		}
	}
	return nil
}
