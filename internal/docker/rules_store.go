package docker

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// RulesDomain is the migration domain of the rules.
const RulesDomain = "docker_rules"

// Times are Unix milliseconds, but for those of Docker, which are compared to
// the nanosecond. Never edit a pushed migration: add a new version (see
// db.Migration).
var rulesMigrations = []db.Migration{
	{Version: 1, Name: "create the rules, their log, and what is protected", SQL: `
		CREATE TABLE docker_rules (
			id       TEXT NOT NULL PRIMARY KEY,
			kind     TEXT NOT NULL,
			is_on    INTEGER NOT NULL,
			settings TEXT NOT NULL, -- JSON, RuleSettings
			state    TEXT NOT NULL, -- JSON, ruleState
			made_at  INTEGER NOT NULL
		) STRICT;
		CREATE TABLE docker_rule_log (
			id     INTEGER NOT NULL PRIMARY KEY,
			rule   TEXT NOT NULL,
			at     INTEGER NOT NULL,
			result TEXT NOT NULL CHECK (result IN ('did', 'skipped', 'failed')),
			text   TEXT NOT NULL
		) STRICT;
		CREATE INDEX docker_rule_log_rule ON docker_rule_log (rule, id);
		CREATE TABLE docker_rule_acted ( -- when a rule last did something to a container
			rule      TEXT NOT NULL,
			container TEXT NOT NULL,
			at        INTEGER NOT NULL,
			PRIMARY KEY (rule, container)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE docker_rule_stopped ( -- what a schedule stopped and will start again
			rule      TEXT NOT NULL,
			container TEXT NOT NULL,
			id        TEXT NOT NULL,    -- Docker's
			period    INTEGER NOT NULL, -- the time of the stop, by the schedule
			asked     INTEGER NOT NULL, -- when Docker was asked to stop it
			finished  INTEGER NOT NULL, -- Docker's FinishedAt in nanoseconds; 0: not heard
			PRIMARY KEY (rule, container)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE docker_protected (
			container TEXT NOT NULL PRIMARY KEY,
			is_on     INTEGER NOT NULL
		) STRICT, WITHOUT ROWID;
		CREATE TABLE docker_outages ( -- times when only the way to Docker was broken
			began INTEGER NOT NULL PRIMARY KEY,
			ended INTEGER -- NULL: not known
		) STRICT`},
}

func init() { db.Register(RulesDomain, rulesMigrations...) }

// RegisterRulesMigrations is RegisterMigrations for the rules.
func RegisterRulesMigrations(r *db.Registry) { r.Register(RulesDomain, rulesMigrations...) }

const (
	keepRuleLog = 200 // lines of each rule
	keepOutages = 30 * 24 * time.Hour
	ruleDBLimit = 10 * time.Second
)

// ruleStore keeps the rules. Its methods wait for the disk: call them without
// Rules.mu where many can come.
type ruleStore struct{ conn *sql.DB }

// ruleState is what a rule has to remember over a restart.
type ruleState struct {
	// Handled is when the rule was turned on or changed, or the last stop of a
	// schedule that needs nothing more: what came before is not looked at.
	Handled time.Time `json:"handled,omitzero"`
	// Tries are the repairs in this outage, Tried the last of them, and Told
	// says that the user knows it gave up.
	Tries int       `json:"tries,omitempty"`
	Tried time.Time `json:"tried,omitzero"`
	Told  bool      `json:"told,omitempty"`
}

// stoppedBox is a container that a schedule stopped.
type stoppedBox struct {
	name, id string
	period   time.Time
	asked    time.Time
	finished int64
}

func (s *ruleStore) exec(query string, args ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), ruleDBLimit)
	defer cancel()
	_, err := s.conn.ExecContext(ctx, query, args...)
	return err
}

func (s *ruleStore) query(row func(scan func(...any) error) error, query string, args ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), ruleDBLimit)
	defer cancel()
	rows, err := s.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// save writes a rule, new or changed.
func (s *ruleStore) save(r *rule) error {
	set, err := json.Marshal(r.set)
	if err != nil {
		return err
	}
	state, err := json.Marshal(r.state)
	if err != nil {
		return err
	}
	return s.exec(`INSERT INTO docker_rules (id, kind, is_on, settings, state, made_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET is_on = excluded.is_on, settings = excluded.settings, state = excluded.state`,
		r.id, string(r.kind), r.on, string(set), string(state), r.made.UnixMilli())
}

// load reads all rules, with what each holds and last did. One that cannot be
// read is left out, and is as if it were off.
func (s *ruleStore) load() (rules map[string]*rule, broken []string, err error) {
	rules = map[string]*rule{}
	err = s.query(func(scan func(...any) error) error {
		r := &rule{}
		var kind, set, state string
		var made int64
		if err := scan(&r.id, &kind, &r.on, &set, &state, &made); err != nil {
			return err
		}
		r.kind, r.made = RuleKind(kind), time.UnixMilli(made)
		if json.Unmarshal([]byte(set), &r.set) != nil || json.Unmarshal([]byte(state), &r.state) != nil || r.set.check(r.kind) != nil {
			broken = append(broken, r.id)
			return nil
		}
		rules[r.id] = r
		return nil
	}, `SELECT id, kind, is_on, settings, state, made_at FROM docker_rules`)
	if err != nil {
		return nil, nil, err
	}
	err = s.query(func(scan func(...any) error) error {
		var id string
		var b stoppedBox
		var period, asked int64
		if err := scan(&id, &b.name, &b.id, &period, &asked, &b.finished); err != nil {
			return err
		}
		b.period, b.asked = time.UnixMilli(period), time.UnixMilli(asked)
		if r := rules[id]; r != nil {
			r.hold(b)
		}
		return nil
	}, `SELECT rule, container, id, period, asked, finished FROM docker_rule_stopped`)
	if err != nil {
		return nil, nil, err
	}
	err = s.query(func(scan func(...any) error) error {
		var id string
		d := Did{}
		var at int64
		if err := scan(&id, &at, &d.Result, &d.Text); err != nil {
			return err
		}
		d.At = time.UnixMilli(at).UTC()
		if r := rules[id]; r != nil {
			r.last = &d
		}
		return nil
	}, `SELECT rule, at, result, text FROM docker_rule_log WHERE id IN (SELECT MAX(id) FROM docker_rule_log WHERE result = 'did' GROUP BY rule)`)
	return rules, broken, err
}

func (s *ruleStore) remove(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ruleDBLimit)
	defer cancel()
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM docker_rules WHERE id = ?`, `DELETE FROM docker_rule_log WHERE rule = ?`,
		`DELETE FROM docker_rule_acted WHERE rule = ?`, `DELETE FROM docker_rule_stopped WHERE rule = ?`} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// addLog writes a line of a rule's log. The same reason for doing nothing, one
// after the other, is one line with the last time.
func (s *ruleStore) addLog(id string, d Did) error {
	if d.Result == ruleSkipped {
		var last int64
		err := s.query(func(scan func(...any) error) error {
			var text, result string
			var row int64
			if err := scan(&row, &result, &text); err != nil {
				return err
			}
			if result == ruleSkipped && text == d.Text {
				last = row
			}
			return nil
		}, `SELECT id, result, text FROM docker_rule_log WHERE rule = ? ORDER BY id DESC LIMIT 1`, id)
		if err != nil {
			return err
		}
		if last != 0 {
			return s.exec(`UPDATE docker_rule_log SET at = ? WHERE id = ?`, d.At.UnixMilli(), last)
		}
	}
	if err := s.exec(`INSERT INTO docker_rule_log (rule, at, result, text) VALUES (?, ?, ?, ?)`, id, d.At.UnixMilli(), d.Result, d.Text); err != nil {
		return err
	}
	return s.exec(`DELETE FROM docker_rule_log WHERE rule = ?1 AND id <= (SELECT id FROM docker_rule_log WHERE rule = ?1 ORDER BY id DESC LIMIT 1 OFFSET ?2)`, id, keepRuleLog)
}

// log reads the last lines of a rule's log, the newest first.
func (s *ruleStore) log(id string) ([]Did, error) {
	out := []Did{}
	err := s.query(func(scan func(...any) error) error {
		var d Did
		var at int64
		if err := scan(&at, &d.Result, &d.Text); err != nil {
			return err
		}
		d.At = time.UnixMilli(at).UTC()
		out = append(out, d)
		return nil
	}, `SELECT at, result, text FROM docker_rule_log WHERE rule = ? ORDER BY id DESC LIMIT ?`, id, keepRuleLog)
	return out, err
}

// actedKey is a rule and a container.
type actedKey struct{ rule, name string }

func (s *ruleStore) acted(k actedKey, at time.Time) error {
	return s.exec(`INSERT INTO docker_rule_acted (rule, container, at) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET at = excluded.at`, k.rule, k.name, at.UnixMilli())
}

func (s *ruleStore) loadActed() (map[actedKey]time.Time, error) {
	out := map[actedKey]time.Time{}
	err := s.query(func(scan func(...any) error) error {
		var k actedKey
		var at int64
		if err := scan(&k.rule, &k.name, &at); err != nil {
			return err
		}
		out[k] = time.UnixMilli(at)
		return nil
	}, `SELECT rule, container, at FROM docker_rule_acted`)
	return out, err
}

func (s *ruleStore) hold(rule string, b stoppedBox) error {
	return s.exec(`INSERT INTO docker_rule_stopped (rule, container, id, period, asked, finished) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET id = excluded.id, period = excluded.period, asked = excluded.asked, finished = excluded.finished`,
		rule, b.name, b.id, b.period.UnixMilli(), b.asked.UnixMilli(), b.finished)
}

func (s *ruleStore) release(rule, name string) error {
	return s.exec(`DELETE FROM docker_rule_stopped WHERE rule = ? AND container = ?`, rule, name)
}

func (s *ruleStore) protect(name string, on bool) error {
	return s.exec(`INSERT INTO docker_protected (container, is_on) VALUES (?, ?) ON CONFLICT DO UPDATE SET is_on = excluded.is_on`, name, on)
}

func (s *ruleStore) loadProtected() (map[string]bool, error) {
	out := map[string]bool{}
	err := s.query(func(scan func(...any) error) error {
		var name string
		var on bool
		if err := scan(&name, &on); err != nil {
			return err
		}
		out[name] = on
		return nil
	}, `SELECT container, is_on FROM docker_protected`)
	return out, err
}

// outageBegan and outageEnded keep when the connection was broken, for the
// dry run of the repair.
func (s *ruleStore) outageBegan(at time.Time) error {
	if err := s.exec(`DELETE FROM docker_outages WHERE began < ?`, at.Add(-keepOutages).UnixMilli()); err != nil {
		return err
	}
	return s.exec(`INSERT INTO docker_outages (began) VALUES (?) ON CONFLICT DO NOTHING`, at.UnixMilli())
}

func (s *ruleStore) outageEnded(began, at time.Time) error {
	return s.exec(`UPDATE docker_outages SET ended = ? WHERE began = ?`, at.UnixMilli(), began.UnixMilli())
}

// outage is a time when Docker could not be reached. The end is zero when
// nobody saw it.
type outage struct{ began, ended time.Time }

func (s *ruleStore) outages(from time.Time) ([]outage, error) {
	var out []outage
	err := s.query(func(scan func(...any) error) error {
		var began int64
		var ended sql.NullInt64
		if err := scan(&began, &ended); err != nil {
			return err
		}
		o := outage{began: time.UnixMilli(began)}
		if ended.Valid {
			o.ended = time.UnixMilli(ended.Int64)
		}
		out = append(out, o)
		return nil
	}, `SELECT began, ended FROM docker_outages WHERE began >= ? ORDER BY began`, from.UnixMilli())
	return out, err
}
