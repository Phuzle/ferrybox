package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/probe"
)

// Domain is the package's migration domain in the metadata database.
const Domain = "alerts"

// Times are Unix milliseconds. Never edit a pushed migration: add a new
// version (see db.Migration).
var migrations = []db.Migration{
	{Version: 1, Name: "create the alerts, their rules and channels", SQL: `
		CREATE TABLE alerts ( -- of servers' probes, hosts, backups and channels; Docker's are in docker_alerts
			id      TEXT NOT NULL PRIMARY KEY, -- begins with its source
			source  TEXT NOT NULL,
			host    TEXT NOT NULL,             -- '' is this computer
			rule    TEXT NOT NULL,             -- the rule's id, which may be gone
			kind    TEXT NOT NULL,
			about   TEXT NOT NULL,             -- a container, a disk, a host or a backup
			tone    TEXT NOT NULL,
			urgent  INTEGER NOT NULL,
			title   TEXT NOT NULL,
			body    TEXT NOT NULL,
			at      INTEGER NOT NULL,
			ended   INTEGER,
			changed INTEGER NOT NULL,          -- by the probe's word
			more    TEXT NOT NULL              -- kept as JSON
		) STRICT, WITHOUT ROWID;
		CREATE INDEX alerts_open ON alerts (source, host) WHERE ended IS NULL;
		CREATE INDEX alerts_ended ON alerts (ended) WHERE ended IS NOT NULL;
		CREATE INDEX alerts_rule ON alerts (rule, at);
		CREATE TABLE alert_same ( -- an alert that is shown as another one
			other TEXT NOT NULL PRIMARY KEY,
			id    TEXT NOT NULL
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_told (
			alert   TEXT NOT NULL,
			channel TEXT NOT NULL,
			what    TEXT NOT NULL,             -- 'begin', 'end', or 'again' and a number after a snooze
			at      INTEGER NOT NULL,
			error   TEXT NOT NULL,             -- it did not arrive
			relay   INTEGER NOT NULL,          -- Relay told it by itself
			PRIMARY KEY (alert, channel, what)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_out ( -- to be sent
			alert   TEXT NOT NULL,
			channel TEXT NOT NULL,
			what    TEXT NOT NULL,
			message TEXT NOT NULL,             -- send.Message as JSON
			urgent  INTEGER NOT NULL,
			made    INTEGER NOT NULL,
			first   INTEGER NOT NULL,          -- the first try; 0 is none
			due     INTEGER NOT NULL,
			tries   INTEGER NOT NULL,
			PRIMARY KEY (alert, channel, what)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_snoozes (
			host  TEXT NOT NULL,
			rule  TEXT NOT NULL,
			about TEXT NOT NULL,
			until INTEGER NOT NULL,            -- 0 is for always
			PRIMARY KEY (host, rule, about)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_rules (
			id    TEXT NOT NULL PRIMARY KEY,
			place INTEGER NOT NULL,
			value TEXT NOT NULL                -- Rule as JSON
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_channels ( -- without their secrets, which are in the secret store
			id    TEXT NOT NULL PRIMARY KEY,
			place INTEGER NOT NULL,
			value TEXT NOT NULL                -- channel as JSON
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_keys ( -- Relay's key for each server; the key itself is in the secret store
			channel TEXT NOT NULL,
			host    TEXT NOT NULL,
			key     TEXT NOT NULL,             -- its number at Relay
			topic   TEXT NOT NULL,
			PRIMARY KEY (channel, host)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_watches (
			channel TEXT NOT NULL,
			host    TEXT NOT NULL,
			name    TEXT NOT NULL,
			PRIMARY KEY (channel, host)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE alert_settings (
			id    INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
			value TEXT NOT NULL                -- settings as JSON
		) STRICT`},
}

func init() { db.Register(Domain, migrations...) }

// RegisterMigrations adds the migrations to r, for tests that open a
// database with their own registry.
func RegisterMigrations(r *db.Registry) { r.Register(Domain, migrations...) }

const (
	keepFor  = 365 * 24 * time.Hour
	keepMost = 5000 // that are over
)

// item is an alert as this package keeps it.
type item struct {
	id, source, host, rule, kind, about string
	tone                                string
	urgent                              bool
	title, body                         string
	at, ended, changed                  time.Time
	more                                kept
}

// kept is what else is kept of an item.
type kept struct {
	Container string `json:"container,omitempty"`
	Mount     string `json:"mount,omitempty"`
	Peer      string `json:"peer,omitempty"`
	// Told is whom the probe told.
	Told  []probe.Told `json:"told,omitempty"`
	Quiet bool         `json:"quiet,omitempty"`
	// Again counts how often it is told anew, after a snooze.
	Again int `json:"again,omitempty"`
	// Unknown: nobody can say now whether it goes on.
	Unknown bool `json:"unknown,omitempty"`
	// Link is the page about it, when that is not its host's.
	Link string `json:"link,omitempty"`
}

func (a *item) open() bool { return a.ended.IsZero() }

const itemColumns = `id, source, host, rule, kind, about, tone, urgent, title, body, at, ended, changed, more`

func ms(t time.Time) int64 { return t.UnixMilli() }
func ofMS(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.UnixMilli(n).UTC()
}

func (s *Service) items(ctx context.Context, where string, args ...any) ([]*item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemColumns+` FROM alerts `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*item
	for rows.Next() {
		var a item
		var at, changed int64
		var ended sql.NullInt64
		var more string
		if err := rows.Scan(&a.id, &a.source, &a.host, &a.rule, &a.kind, &a.about, &a.tone, &a.urgent, &a.title, &a.body, &at, &ended, &changed, &more); err != nil {
			return nil, err
		}
		a.at, a.changed = ofMS(at), ofMS(changed)
		if ended.Valid {
			a.ended = time.UnixMilli(ended.Int64).UTC()
		}
		if err := json.Unmarshal([]byte(more), &a.more); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// one is the item with this id; nil for none.
func (s *Service) one(ctx context.Context, id string) (*item, error) {
	list, err := s.items(ctx, `WHERE id = ?`, id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

// keep writes a, new or changed.
func (s *Service) keep(ctx context.Context, a *item) error {
	more, err := json.Marshal(a.more)
	if err != nil {
		return err
	}
	var ended any
	if !a.open() {
		ended = ms(a.ended)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO alerts (`+itemColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET rule = excluded.rule, kind = excluded.kind, about = excluded.about, tone = excluded.tone, urgent = excluded.urgent,
			title = excluded.title, body = excluded.body, at = excluded.at, ended = excluded.ended, changed = excluded.changed, more = excluded.more`,
		a.id, a.source, a.host, a.rule, a.kind, a.about, a.tone, a.urgent, a.title, a.body, ms(a.at), ended, ms(a.changed), string(more))
	return err
}

// tidy forgets what is old.
func (s *Service) tidy(ctx context.Context, now time.Time) error {
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM alerts WHERE ended < ? OR ended IS NOT NULL AND id NOT IN (SELECT id FROM alerts WHERE ended IS NOT NULL ORDER BY ended DESC LIMIT ?)`, []any{ms(now.Add(-keepFor)), keepMost}},
		// Docker's own are kept there for as long.
		{`DELETE FROM alert_told WHERE at < ? AND alert NOT IN (SELECT id FROM alerts)`, []any{ms(now.Add(-keepFor))}},
		{`DELETE FROM alert_same WHERE id NOT IN (SELECT id FROM alerts)`, nil},
		{`DELETE FROM alert_snoozes WHERE until != 0 AND until < ?`, []any{ms(now)}},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	return nil
}

// same has other shown as id.
func (s *Service) same(ctx context.Context, other, id string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO alert_same (other, id) VALUES (?, ?) ON CONFLICT (other) DO UPDATE SET id = excluded.id`, other, id)
	return err
}

// sames are all of them: what each is shown as.
func (s *Service) sames(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT other, id FROM alert_same`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[a] = b
	}
	return out, rows.Err()
}

// ---- snoozes

type snoozeKey struct{ host, rule, about string }

func (a *item) snoozeKey() snoozeKey { return snoozeKey{a.host, a.rule, a.about} }

// snoozes are those that hold at now. A zero time is for always.
func (s *Service) snoozes(ctx context.Context, now time.Time) (map[snoozeKey]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT host, rule, about, until FROM alert_snoozes WHERE until = 0 OR until > ?`, ms(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[snoozeKey]time.Time{}
	for rows.Next() {
		var k snoozeKey
		var until int64
		if err := rows.Scan(&k.host, &k.rule, &k.about, &until); err != nil {
			return nil, err
		}
		out[k] = ofMS(until)
	}
	return out, rows.Err()
}

// ---- settings

// Quiet are the quiet hours, by this computer's clock. They can go over
// midnight.
type Quiet struct {
	On   bool   `json:"on"`
	From string `json:"from"` // 22:00
	To   string `json:"to"`
}

// settings is what is kept in alert_settings.
type settings struct {
	Quiet Quiet `json:"quiet"`
	// Silent has Relay tell when a server goes silent.
	Silent bool `json:"silent"`
	// Peers has the servers check each other.
	Peers bool `json:"peers"`
	// Salt goes into the Configs' IDs. Those can be read by anybody on a
	// server, and must not say anything about what is in a Config.
	Salt []byte `json:"salt"`
}

// loadSettings reads them; ok is false before the first time.
func (s *Service) loadSettings(ctx context.Context) (ok bool, err error) {
	var value string
	switch err := s.db.QueryRowContext(ctx, `SELECT value FROM alert_settings`).Scan(&value); {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, json.Unmarshal([]byte(value), &s.set)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func saveSettings(ctx context.Context, tx execer, set settings) error {
	value, err := json.Marshal(set)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO alert_settings (id, value) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET value = excluded.value`, string(value))
	return err
}

// placed reads a table of id, place and value, in order.
func placed[T any](ctx context.Context, d *sql.DB, table string) ([]T, error) {
	rows, err := d.QueryContext(ctx, `SELECT value FROM `+table+` ORDER BY place, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var value string
		var v T
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(value), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// put writes one row of such a table; a new one goes to the end.
func put(ctx context.Context, tx execer, table, id string, v any) error {
	value, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO `+table+` (id, place, value) VALUES (?, (SELECT COALESCE(MAX(place), 0) + 1 FROM `+table+`), ?)
		ON CONFLICT (id) DO UPDATE SET value = excluded.value`, id, string(value))
	return err
}

func (s *Service) inTx(ctx context.Context, do func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}
