package dns

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/db"
)

// MigrationDomain is part 11's own migration domain (apps-api section 4).
const MigrationDomain = "dns"

// Migrations are the domain's migrations, for a test registry.
func Migrations() []db.Migration {
	return []db.Migration{{
		Version: 1,
		Name:    "providers, records and changes",
		SQL: `
CREATE TABLE dns_providers (
  id INTEGER PRIMARY KEY AUTOINCREMENT, -- never used twice: the token's secret id has it
  kind TEXT NOT NULL,                   -- cloudflare, route53
  name TEXT NOT NULL UNIQUE,
  profile TEXT NOT NULL DEFAULT '',     -- the AWS profile
  created_at TEXT NOT NULL
) STRICT;

-- What ferrybox made (rule 3), as it was when ferrybox last wrote it.
CREATE TABLE dns_records (
  provider_id INTEGER NOT NULL REFERENCES dns_providers (id) ON DELETE CASCADE,
  zone_id TEXT NOT NULL,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  sum TEXT NOT NULL,
  made_at TEXT NOT NULL,
  PRIMARY KEY (provider_id, zone_id, name, type)
) STRICT;

CREATE TABLE dns_changes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  provider_id INTEGER NOT NULL REFERENCES dns_providers (id) ON DELETE CASCADE,
  zone_id TEXT NOT NULL,
  zone TEXT NOT NULL,                   -- its name
  name TEXT NOT NULL,
  was TEXT,                             -- JSON stored; NULL: nothing was there
  want TEXT,                            -- JSON stored; NULL: delete
  now TEXT,                             -- JSON stored: what was there after it
  state TEXT NOT NULL,
  error TEXT NOT NULL DEFAULT '',
  undo_of INTEGER NOT NULL DEFAULT 0,
  made_at TEXT NOT NULL,                -- and sent
  ended_at TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX dns_changes_name ON dns_changes (provider_id, zone_id, name);
`,
	}}
}

func init() { db.Register(MigrationDomain, Migrations()...) }

func (s *Service) db() *sql.DB { return s.Apps.Store().DB }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func readTime(v string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return nil
	}
	return &t
}

// Provider is one Cloudflare token or AWS profile.
type Provider struct {
	ID      int64     `json:"id"`
	Kind    string    `json:"kind"`
	Name    string    `json:"name"`
	Profile string    `json:"profile,omitempty"`
	Created time.Time `json:"created"`
}

func (s *Service) providers(ctx context.Context) ([]Provider, error) {
	rows, err := s.db().QueryContext(ctx, `SELECT id, kind, name, profile, created_at FROM dns_providers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("dns: %w", err)
	}
	defer rows.Close()
	out := []Provider{}
	for rows.Next() {
		var p Provider
		var created string
		if err := rows.Scan(&p.ID, &p.Kind, &p.Name, &p.Profile, &created); err != nil {
			return nil, fmt.Errorf("dns: %w", err)
		}
		if t := readTime(created); t != nil {
			p.Created = *t
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) providerByID(ctx context.Context, id int64) (Provider, error) {
	list, err := s.providers(ctx)
	if err != nil {
		return Provider{}, err
	}
	for _, p := range list {
		if p.ID == id {
			return p, nil
		}
	}
	return Provider{}, fmt.Errorf("%w: DNS provider %d", apps.ErrNotFound, id)
}

// markOurs marks the records that ferrybox made and nobody changed since.
func (s *Service) markOurs(ctx context.Context, provider int64, zone string, list []apps.Record) error {
	rows, err := s.db().QueryContext(ctx, `SELECT name, type, sum FROM dns_records WHERE provider_id = ? AND zone_id = ?`, provider, zone)
	if err != nil {
		return fmt.Errorf("dns: %w", err)
	}
	defer rows.Close()
	ours := map[[2]string]string{}
	for rows.Next() {
		var name, typ, sum string
		if err := rows.Scan(&name, &typ, &sum); err != nil {
			return fmt.Errorf("dns: %w", err)
		}
		ours[[2]string{name, typ}] = sum
	}
	for i, r := range list {
		sum, ok := ours[[2]string{r.Name, r.Type}]
		list[i].Ours = ok && sum == r.Sum
	}
	return rows.Err()
}

// States of a change.
const (
	StateWriting = "writing"  // being sent
	StateDone    = "done"     // what is there is what was wanted
	StateNotDone = "not_done" // refused, or never arrived
	StateUnknown = "unknown"  // sent, and ferrybox can't tell yet
	StateOther   = "other"    // something else is there: someone changed it at the same time
)

// Change is one change of a record, done or not.
type Change struct {
	ID       int64        `json:"id"`
	Zone     string       `json:"zone"` // its key
	ZoneName string       `json:"zone_name"`
	Name     string       `json:"name"`
	Type     string       `json:"type"`
	Was      *apps.Record `json:"was,omitempty"`
	Want     *apps.Record `json:"want,omitempty"`
	Now      *apps.Record `json:"now,omitempty"`
	State    string       `json:"state"`
	Error    string       `json:"error,omitempty"`
	UndoOf   int64        `json:"undo_of,omitempty"`
	UndoneBy int64        `json:"undone_by,omitempty"`
	CanUndo  bool         `json:"can_undo"`
	Made     time.Time    `json:"made"`
	Ended    *time.Time   `json:"ended,omitempty"`

	provider int64
	zoneID   string
}

// stored is a record in the database: with what the provider said.
type stored struct {
	apps.Record
	Raw json.RawMessage `json:"raw,omitempty"`
}

func pack(r *apps.Record) any {
	if r == nil {
		return nil
	}
	b, _ := json.Marshal(stored{*r, r.Raw})
	return string(b)
}

func unpack(v sql.NullString) (*apps.Record, error) {
	if !v.Valid {
		return nil, nil
	}
	var st stored
	if err := json.Unmarshal([]byte(v.String), &st); err != nil {
		return nil, fmt.Errorf("dns: a stored record can't be read: %w", err)
	}
	st.Record.Raw = st.Raw
	return &st.Record, nil
}

func (s *Service) addChange(ctx context.Context, c Change) (Change, error) {
	res, err := s.db().ExecContext(ctx, `INSERT INTO dns_changes (provider_id, zone_id, zone, name, was, want, state, undo_of, made_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.provider, c.zoneID, c.ZoneName, c.Name, pack(c.Was), pack(c.Want), c.State, c.UndoOf, stamp(c.Made))
	if err != nil {
		return c, fmt.Errorf("dns: %w", err)
	}
	c.ID, err = res.LastInsertId()
	return c, err
}

// endChange keeps how a change went and, when it was done, what is ours now.
func (s *Service) endChange(ctx context.Context, c Change) error {
	tx, err := s.db().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("dns: %w", err)
	}
	defer tx.Rollback()
	ended := ""
	if c.Ended != nil {
		ended = stamp(*c.Ended)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE dns_changes SET state = ?, error = ?, now = ?, ended_at = ? WHERE id = ?`, c.State, c.Error, pack(c.Now), ended, c.ID); err != nil {
		return fmt.Errorf("dns: %w", err)
	}
	if c.State == StateDone {
		// Made by ferrybox where nothing was, or ours before; a way back
		// gives a record back as whose it was.
		ours := c.Want != nil && (c.Was == nil && c.UndoOf == 0 || c.Was != nil && c.Was.Ours || c.UndoOf != 0 && c.Want.Ours)
		if _, err := tx.ExecContext(ctx, `DELETE FROM dns_records WHERE provider_id = ? AND zone_id = ? AND name = ? AND type IN (?, ?)`,
			c.provider, c.zoneID, c.Name, typeOf(c.Was), typeOf(c.Want)); err != nil {
			return fmt.Errorf("dns: %w", err)
		}
		if ours && c.Now != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO dns_records (provider_id, zone_id, name, type, sum, made_at) VALUES (?, ?, ?, ?, ?, ?)`,
				c.provider, c.zoneID, c.Now.Name, c.Now.Type, c.Now.Sum, stamp(s.now())); err != nil {
				return fmt.Errorf("dns: %w", err)
			}
		}
	}
	return tx.Commit()
}

func typeOf(r *apps.Record) string {
	if r == nil {
		return ""
	}
	return r.Type
}

const changeColumns = `SELECT c.id, c.provider_id, c.zone_id, c.zone, c.name, c.was, c.want, c.now, c.state, c.error, c.undo_of, c.made_at, c.ended_at,
  COALESCE((SELECT MAX(u.id) FROM dns_changes u WHERE u.undo_of = c.id AND u.state = 'done'), 0) FROM dns_changes c`

func (s *Service) changes(ctx context.Context, where string, args ...any) ([]Change, error) {
	rows, err := s.db().QueryContext(ctx, changeColumns+" "+where, args...)
	if err != nil {
		return nil, fmt.Errorf("dns: %w", err)
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		var c Change
		var was, want, now sql.NullString
		var made, ended string
		if err := rows.Scan(&c.ID, &c.provider, &c.zoneID, &c.ZoneName, &c.Name, &was, &want, &now, &c.State, &c.Error, &c.UndoOf, &made, &ended, &c.UndoneBy); err != nil {
			return nil, fmt.Errorf("dns: %w", err)
		}
		for _, x := range []struct {
			to   **apps.Record
			from sql.NullString
		}{{&c.Was, was}, {&c.Want, want}, {&c.Now, now}} {
			if *x.to, err = unpack(x.from); err != nil {
				return nil, err
			}
		}
		if t := readTime(made); t != nil {
			c.Made = *t
		}
		c.Ended = readTime(ended)
		out = append(out, c.fill())
	}
	return out, rows.Err()
}

// fill sets what is made of the other fields.
func (c Change) fill() Change {
	c.Zone = zoneKey(c.provider, c.zoneID)
	if c.Type = typeOf(c.Want); c.Type == "" {
		c.Type = typeOf(c.Was)
	}
	c.CanUndo = c.State == StateDone && c.UndoneBy == 0
	return c
}

func (s *Service) change(ctx context.Context, id int64) (Change, error) {
	list, err := s.changes(ctx, `WHERE c.id = ?`, id)
	if err != nil {
		return Change{}, err
	}
	if len(list) == 0 {
		return Change{}, fmt.Errorf("%w: change %d", apps.ErrNotFound, id)
	}
	return list[0], nil
}

// ErrUnsettled: an earlier change of the name has no known end.
var ErrUnsettled = errors.New("ferrybox does not know yet how an earlier change of this name ended; look at that one first")

// settled refuses a change while another of the same name, of any type, has
// no known end: it could still arrive.
func (s *Service) settled(ctx context.Context, provider int64, zone, name string) error {
	var id int64
	err := s.db().QueryRowContext(ctx, `SELECT id FROM dns_changes WHERE provider_id = ? AND zone_id = ? AND name = ? AND state IN (?, ?) LIMIT 1`,
		provider, zone, name, StateWriting, StateUnknown).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("dns: %w", err)
	}
	return fmt.Errorf("%w (change %d)", ErrUnsettled, id)
}
