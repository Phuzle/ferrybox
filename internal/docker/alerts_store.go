package docker

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// AlertsDomain is the migration domain of the alerts.
const AlertsDomain = "docker_alerts"

// Never edit a pushed migration: add a new version (see db.Migration).
var alertMigrations = []db.Migration{
	{Version: 1, Name: "create the alerts", SQL: `
		CREATE TABLE docker_alerts (
			id     INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, -- links and notifications name it for ever
			kind   TEXT NOT NULL,
			object TEXT NOT NULL,           -- the container; '' is Docker as a whole
			tone   TEXT NOT NULL,
			urgent INTEGER NOT NULL,
			title  TEXT NOT NULL,
			body   TEXT NOT NULL,
			at     INTEGER NOT NULL,        -- milliseconds, like all times here
			ended  INTEGER,
			told   INTEGER NOT NULL,
			pending INTEGER NOT NULL,       -- to be told, and held back
			snoozed INTEGER NOT NULL,       -- until then; 0 is not
			more   TEXT NOT NULL            -- alertKept as JSON
		) STRICT;
		CREATE UNIQUE INDEX docker_alerts_open ON docker_alerts (kind, object) WHERE ended IS NULL;
		CREATE INDEX docker_alerts_ended ON docker_alerts (ended) WHERE ended IS NOT NULL;
		CREATE TABLE docker_alert_mutes ( -- never told
			kind   TEXT NOT NULL,
			object TEXT NOT NULL,
			PRIMARY KEY (kind, object)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE docker_alert_settings (
			id    INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
			value TEXT NOT NULL -- AlertSettings as JSON, without the mutes
		) STRICT`},
}

func init() { db.Register(AlertsDomain, alertMigrations...) }

// RegisterAlertMigrations is RegisterMigrations for the alerts.
func RegisterAlertMigrations(r *db.Registry) { r.Register(AlertsDomain, alertMigrations...) }

const (
	keepAlerts = 365 * 24 * time.Hour
	mostAlerts = 1000 // that are over
	mostMuted  = 500
	alertWrite = 10 * time.Second
)

func defaultAlertSettings() AlertSettings {
	s := AlertSettings{Kinds: map[string]bool{}, Quiet: &QuietHours{From: "22:00", To: "08:00", Urgent: true}}
	for _, k := range AlertKinds {
		s.Kinds[k.ID] = k.ID != AlertBusy
	}
	return s
}

func sortMuted(s AlertSettings) AlertSettings {
	slices.SortFunc(s.Muted, func(a, b AlertMute) int {
		return cmp.Or(cmp.Compare(a.Container, b.Container), cmp.Compare(a.Kind, b.Kind))
	})
	return s
}

const alertColumns = `id, kind, object, tone, urgent, title, body, at, ended, told, pending, snoozed, more`

func scanAlert(row interface{ Scan(...any) error }) (*alert, error) {
	var a alert
	var at, until int64
	var ended sql.NullInt64
	var more string
	if err := row.Scan(&a.id, &a.key.kind, &a.key.object, &a.tone, &a.urgent, &a.title, &a.body, &at, &ended, &a.told, &a.pending, &until, &more); err != nil {
		return nil, err
	}
	a.at = time.UnixMilli(at).UTC()
	if ended.Valid {
		a.ended = time.UnixMilli(ended.Int64).UTC()
	}
	if until > 0 {
		a.until = time.UnixMilli(until).UTC()
	}
	return &a, json.Unmarshal([]byte(more), &a.more)
}

// lastOOM is the last end for memory of a container that an alert was about.
func (x *Alerts) lastOOM(name string) time.Time {
	var more string
	if x.db.QueryRow(`SELECT more FROM docker_alerts WHERE kind = ? AND object = ? ORDER BY id DESC LIMIT 1`, AlertOOM, name).Scan(&more) != nil {
		return time.Time{}
	}
	var k alertKept
	if json.Unmarshal([]byte(more), &k) != nil {
		return time.Time{}
	}
	return k.Last
}

// load reads what is open, and the settings.
func (x *Alerts) load(ctx context.Context) error {
	x.settings = defaultAlertSettings()
	var value string
	switch err := x.db.QueryRowContext(ctx, `SELECT value FROM docker_alert_settings`).Scan(&value); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	default:
		// Over the defaults, so that a kind that is new has its own.
		if err := json.Unmarshal([]byte(value), &x.settings); err != nil {
			return err
		}
	}
	x.settings.Muted = nil
	var err error
	if x.looked, err = lastReading(ctx, x.db); err != nil {
		return err
	}
	rows, err := x.db.QueryContext(ctx, `SELECT kind, object FROM docker_alert_mutes`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k alertKey
		if err := rows.Scan(&k.kind, &k.object); err != nil {
			return err
		}
		x.muted[k] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	list, err := x.readAlerts(ctx, `WHERE ended IS NULL`)
	for _, a := range list {
		x.open[a.key] = a
	}
	return err
}

func (x *Alerts) readAlerts(ctx context.Context, where string, args ...any) ([]*alert, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT `+alertColumns+` FROM docker_alerts `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*alert
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// keep writes a, new or changed. What cannot be written is still known until
// ferrybox stops.
func (x *Alerts) keep(a *alert) {
	ctx, cancel := context.WithTimeout(context.Background(), alertWrite)
	defer cancel()
	if err := x.write(ctx, a); err != nil {
		x.log.Warn("docker alerts: an alert is not saved", "kind", a.key.kind, "err", err)
	}
}

func (x *Alerts) write(ctx context.Context, a *alert) error {
	slices.SortStableFunc(a.more.Steps, func(a, b AlertStep) int { return a.At.Compare(b.At) })
	more, err := json.Marshal(a.more)
	if err != nil {
		return err
	}
	var ended any
	if !a.open() {
		ended = a.ended.UnixMilli()
	}
	until := int64(0)
	if !a.until.IsZero() {
		until = a.until.UnixMilli()
	}
	args := []any{a.key.kind, a.key.object, a.tone, a.urgent, a.title, a.body, a.at.UnixMilli(), ended, a.told, a.pending, until, string(more)}
	if a.id != 0 {
		_, err = x.db.ExecContext(ctx, `UPDATE docker_alerts SET kind = ?, object = ?, tone = ?, urgent = ?, title = ?, body = ?, at = ?, ended = ?,
			told = ?, pending = ?, snoozed = ?, more = ? WHERE id = ?`, append(args, a.id)...)
	} else {
		var res sql.Result
		if res, err = x.db.ExecContext(ctx, `INSERT INTO docker_alerts (kind, object, tone, urgent, title, body, at, ended, told, pending, snoozed, more)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...); err == nil {
			a.id, err = res.LastInsertId()
		}
	}
	if err != nil || a.open() {
		return err
	}
	_, err = x.db.ExecContext(ctx, `DELETE FROM docker_alerts WHERE ended < ? OR ended IS NOT NULL AND id NOT IN
		(SELECT id FROM docker_alerts WHERE ended IS NOT NULL ORDER BY ended DESC, id DESC LIMIT ?)`, a.ended.Add(-keepAlerts).UnixMilli(), mostAlerts)
	return err
}

// saveSettings writes s, and then takes it over.
func (x *Alerts) saveSettings(ctx context.Context, s AlertSettings) error {
	value, err := json.Marshal(AlertSettings{Kinds: s.Kinds, Quiet: s.Quiet})
	if err != nil {
		return err
	}
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO docker_alert_settings (id, value) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET value = excluded.value`, string(value)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM docker_alert_mutes`); err != nil {
		return err
	}
	muted := map[alertKey]bool{}
	for _, m := range s.Muted {
		k := alertKey{m.Kind, m.Container}
		if muted[k] {
			continue
		}
		muted[k] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO docker_alert_mutes (kind, object) VALUES (?, ?)`, k.kind, k.object); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.settings, x.muted = AlertSettings{Kinds: s.Kinds, Quiet: s.Quiet}, muted
	return nil
}

// until is a series of the history that ends at to, not now.
func (s *store) until(ctx context.Context, name string, to time.Time, p span) (Series, error) {
	then := newStore(s.conn, func() time.Time { return to })
	s.mu.Lock()
	for m, series := range s.pending {
		if slots := series[name]; slots != nil {
			c := *slots
			then.pending[m] = map[string]*[slotsPerMinute]point{name: &c}
		}
	}
	s.mu.Unlock()
	return then.series(ctx, name, p)
}
