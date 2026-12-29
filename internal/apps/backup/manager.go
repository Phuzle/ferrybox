package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/confirm"
)

// States of a Restore.
const (
	StateLoading    = "loading"
	StateReady      = "ready"   // loaded next to the one in use; look, then swap or throw away
	StateSwapped    = "swapped" // in use; the old one is kept until removed
	StateThrownAway = "thrown_away"
	StateFailed     = "failed"
)

// Restore is one dump loaded next to a database in use, and what became of
// it. Its JSON is the screens' Restore (apps-api, T-117's shapes).
type Restore struct {
	ID       int64  `json:"id"`
	Scope    string `json:"scope"`
	Service  string `json:"service,omitempty"`
	Snapshot string `json:"snapshot"`
	Target   Target `json:"target"`
	Key      string `json:"key"`
	Names
	DumpSum  string    `json:"dump_sum"`
	DumpSize int64     `json:"dump_size"`
	State    string    `json:"state"`
	Progress string    `json:"progress,omitempty"`
	Tables   []Compare `json:"tables,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Error    string    `json:"error,omitempty"`
	// OldRemoved: after a swap, the user removed the old database, so
	// there is no way back.
	OldRemoved bool      `json:"old_removed,omitempty"`
	CanGoBack  bool      `json:"can_go_back"`
	Made       time.Time `json:"made"`
	Changed    time.Time `json:"changed"`
}

// Compare is a table in the backup (rows in the restored database) and now
// (rows in the one in use; -1 if it has no such table).
type Compare struct {
	Name   string `json:"name"`
	Backup int64  `json:"backup"`
	Now    int64  `json:"now"`
}

// ConfirmNeeded is the answer to a first request: nothing changed, and the
// same request again with Token does it (409 confirm_needed).
type ConfirmNeeded struct {
	Token   string    `json:"confirm"`
	Expires time.Time `json:"expires"`
	Target  string    `json:"-"`
	Plan    *Plan     `json:"plan,omitempty"`
	// Warning is said before the yes (filling from another environment).
	Warning string `json:"warning,omitempty"`
}

func (c *ConfirmNeeded) Error() string { return "confirm_needed" }

// Opener opens the dump; a restore reads it twice (check, then load).
type Opener func(ctx context.Context) (io.ReadCloser, error)

// Manager keeps the restores of one ferrybox and runs them. Loads run in the
// background; swaps while the request waits.
type Manager struct {
	DB *sql.DB
	// Engine does the work on this machine, and holds the margin.
	Engine *Engine
	// Hosts gives the Runner of a host (Target.Host); nil means everything
	// is on this machine.
	Hosts  func(host string) Runner
	Tokens *confirm.Tokens
	Now    func() time.Time
	// OnChange hears of every change of a restore (an event for the
	// screens).
	OnChange func(Restore)
	Log      *slog.Logger

	mu     sync.Mutex
	busy   map[int64]bool
	wg     sync.WaitGroup
	ctx    context.Context
	cancel context.CancelFunc
}

// engine is the Engine for t's host.
func (m *Manager) engine(t Target) *Engine {
	if t.Host == "" || m.Hosts == nil {
		return m.Engine
	}
	return &Engine{Run: m.Hosts(t.Host), Margin: m.Engine.Margin}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

// Progress while a swap or the way back is under way (the state stays).
const (
	progressSwapping = "Swapping"
	progressBack     = "Going back"
)

// Start marks what was under way when ferrybox stopped. A load that was cut
// off left a new database that is not in use; a swap that was cut off is
// looked at by the user, as only they know whether the app was writing.
func (m *Manager) Start(ctx context.Context) error {
	m.ctx, m.cancel = context.WithCancel(context.Background())
	if m.Tokens == nil {
		m.Tokens = &confirm.Tokens{}
	}
	now := m.now().Format(time.RFC3339)
	_, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET state = ?, progress = '',
  error = 'ferrybox stopped while it loaded; throw it away and load it again', changed_at = ? WHERE state = ?`, StateFailed, now, StateLoading)
	if err == nil {
		_, err = m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET progress = '',
  error = 'ferrybox stopped during the swap; look at both databases before you use them', changed_at = ? WHERE progress IN (?, ?)`, now, progressSwapping, progressBack)
	}
	return err
}

// Stop cancels loads under way and waits for them.
func (m *Manager) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}

func loadTarget(p Plan, snapshot string) string {
	return fmt.Sprintf("restore %s %q in %q on %q from %q (sum %s) into new %q", p.Target.Kind, p.Target.Database, p.Target.Container, p.Target.Host, snapshot, p.Dump.Sum, p.Aside)
}

func (m *Manager) prepare(ctx context.Context, t Target, open Opener) (Plan, error) {
	r, err := open(ctx)
	if err != nil {
		return Plan{}, err
	}
	defer r.Close()
	return m.engine(t).Prepare(ctx, t, r)
}

// Begin checks a restore of the dump open gives into a new database next to
// t. Without a token nothing changes and the answer is a *ConfirmNeeded with
// the plan; with the token it gave, the load starts in the background.
func (m *Manager) Begin(ctx context.Context, scope, service, snapshot string, t Target, open Opener, token string) (Restore, error) {
	p, err := m.prepare(ctx, t, open)
	if err != nil {
		return Restore{}, err
	}
	target := loadTarget(p, snapshot)
	if token == "" {
		tok, exp := m.Tokens.Issue(m.now(), target)
		return Restore{}, &ConfirmNeeded{Token: tok, Expires: exp, Target: target, Plan: &p}
	}
	if _, err := m.Tokens.Take(m.now(), token, target); err != nil {
		return Restore{}, err
	}
	return m.start(ctx, scope, service, snapshot, p, open, nil)
}

// start keeps a restore of p and loads it in the background.
// done, if set, runs when the load has ended.
func (m *Manager) start(ctx context.Context, scope, service, snapshot string, p Plan, open Opener, done func()) (Restore, error) {
	t := p.Target
	now := m.now().Format(time.RFC3339)
	tj, _ := json.Marshal(t)
	res, err := m.DB.ExecContext(ctx, `INSERT INTO apps_backup_restores
  (scope, service, snapshot, target, key, aside, before, dump_sum, dump_size, state, progress, created_at, changed_at)
  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		scope, service, snapshot, string(tj), p.Key, p.Aside, p.Before, p.Dump.Sum, p.Dump.Size, StateLoading, "Loading the dump", now, now)
	if err != nil {
		if done != nil {
			done()
		}
		return Restore{}, err
	}
	id, _ := res.LastInsertId()
	m.hold(id)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if done != nil {
			defer done()
		}
		defer m.release(id)
		m.load(id, p, open)
	}()
	return m.Get(ctx, id)
}

func (m *Manager) load(id int64, p Plan, open Opener) {
	ctx := m.ctx
	r, err := open(ctx)
	var l Look
	if err == nil {
		l, err = m.engine(p.Target).Load(ctx, p, r)
		r.Close()
	}
	if err != nil {
		m.set(id, StateFailed, "", err.Error(), nil, 0)
		return
	}
	// The one in use is only read, for the "now" column.
	live, lerr := m.engine(p.Target).Look(ctx, p.Target, "")
	if lerr != nil && m.Log != nil {
		m.Log.Warn("restore: could not look at the database in use", "id", id, "err", lerr)
	}
	m.set(id, StateReady, "", "", compare(l, live), l.Size)
}

func compare(backup, now Look) []Compare {
	have := map[string]int64{}
	for _, t := range now.Tables {
		have[t.Name] = t.Rows
	}
	var out []Compare
	for _, t := range backup.Tables {
		n, ok := have[t.Name]
		if !ok {
			n = -1
		}
		out = append(out, Compare{Name: t.Name, Backup: t.Rows, Now: n})
	}
	return out
}

func (m *Manager) set(id int64, state, progress, errText string, tables []Compare, size int64) {
	q := `UPDATE apps_backup_restores SET state = ?, progress = ?, error = ?, changed_at = ?`
	args := []any{state, progress, errText, m.now().Format(time.RFC3339)}
	if tables != nil {
		tj, _ := json.Marshal(tables)
		q += `, tables = ?, size = ?`
		args = append(args, string(tj), size)
	}
	if _, err := m.DB.ExecContext(context.Background(), q+` WHERE id = ?`, append(args, id)...); err != nil && m.Log != nil {
		m.Log.Error("restore: could not save its state", "id", id, "err", err)
	}
	m.changed(id)
}

func (m *Manager) changed(id int64) {
	if m.OnChange == nil {
		return
	}
	if r, err := m.Get(context.Background(), id); err == nil {
		m.OnChange(r)
	}
}

// hold marks id as being worked on; it fails if it already is.
func (m *Manager) hold(id int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy == nil {
		m.busy = map[int64]bool{}
	}
	if m.busy[id] {
		return false
	}
	m.busy[id] = true
	return true
}

func (m *Manager) release(id int64) {
	m.mu.Lock()
	delete(m.busy, id)
	m.mu.Unlock()
}

const restoreCols = `id, scope, service, snapshot, target, key, aside, before, dump_sum, dump_size, state, progress, tables, size, error, old_removed, created_at, changed_at`

func scanRestore(row interface{ Scan(...any) error }) (Restore, error) {
	var r Restore
	var target, tables, made, changed string
	err := row.Scan(&r.ID, &r.Scope, &r.Service, &r.Snapshot, &target, &r.Key, &r.Aside, &r.Before, &r.DumpSum, &r.DumpSize,
		&r.State, &r.Progress, &tables, &r.Size, &r.Error, &r.OldRemoved, &made, &changed)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	_ = json.Unmarshal([]byte(target), &r.Target)
	_ = json.Unmarshal([]byte(tables), &r.Tables)
	r.Made, _ = time.Parse(time.RFC3339, made)
	r.Changed, _ = time.Parse(time.RFC3339, changed)
	r.CanGoBack = r.State == StateSwapped && !r.OldRemoved
	return r, nil
}

// Get gives one restore.
func (m *Manager) Get(ctx context.Context, id int64) (Restore, error) {
	return scanRestore(m.DB.QueryRowContext(ctx, `SELECT `+restoreCols+` FROM apps_backup_restores WHERE id = ?`, id))
}

// List gives a scope's restores, newest first.
func (m *Manager) List(ctx context.Context, scope string) ([]Restore, error) {
	rows, err := m.DB.QueryContext(ctx, `SELECT `+restoreCols+` FROM apps_backup_restores WHERE scope = ? ORDER BY id DESC LIMIT 50`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Restore
	for rows.Next() {
		r, err := scanRestore(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// step runs f on restore id if it is in one of states, with a confirm token
// for target when confirmed. It holds id while f runs.
func (m *Manager) step(ctx context.Context, id int64, token string, confirmed bool, target func(Restore) string, states []string, f func(Restore) error) (Restore, error) {
	r, err := m.Get(ctx, id)
	if err != nil {
		return r, err
	}
	ok := false
	for _, s := range states {
		ok = ok || r.State == s
	}
	if !ok {
		return r, fmt.Errorf("%w: the restore is %s", ErrState, r.State)
	}
	if confirmed {
		t := target(r)
		if token == "" {
			tok, exp := m.Tokens.Issue(m.now(), t)
			return r, &ConfirmNeeded{Token: tok, Expires: exp, Target: t}
		}
		if _, err := m.Tokens.Take(m.now(), token, t); err != nil {
			return r, err
		}
	}
	if !m.hold(id) {
		return r, fmt.Errorf("%w: something else is being done with it", ErrState)
	}
	defer m.release(id)
	if err := f(r); err != nil {
		return r, err
	}
	return m.Get(ctx, id)
}

// Swap puts the restored database in use and keeps the old one. It needs a
// yes: without a token the answer is a *ConfirmNeeded.
func (m *Manager) Swap(ctx context.Context, id int64, token string) (Restore, error) {
	return m.step(ctx, id, token, true, func(r Restore) string {
		return fmt.Sprintf("restore %d swap %q in for %q in %q, keep the old one as %q", r.ID, r.Aside, live(r.Target), r.Target.Container, r.Before)
	}, []string{StateReady}, func(r Restore) error {
		m.set(r.ID, StateReady, progressSwapping, "", nil, 0)
		if err := m.engine(r.Target).Swap(ctx, r.Target, r.Aside, r.Before, r.Key); err != nil {
			m.set(r.ID, StateReady, "", "The swap failed: "+err.Error(), nil, 0)
			return err
		}
		m.set(r.ID, StateSwapped, "", "", nil, 0)
		return nil
	})
}

// Back is the way back after a swap: the old database is in use again, and
// the restored one is next to it again (with what was written to it since).
func (m *Manager) Back(ctx context.Context, id int64, token string) (Restore, error) {
	return m.step(ctx, id, token, true, func(r Restore) string {
		return fmt.Sprintf("restore %d back: %q in for %q in %q, keep the restored one as %q", r.ID, r.Before, live(r.Target), r.Target.Container, r.Aside)
	}, []string{StateSwapped}, func(r Restore) error {
		if r.OldRemoved {
			return fmt.Errorf("%w: the old database was removed, so there is no way back", ErrState)
		}
		m.set(r.ID, StateSwapped, progressBack, "", nil, 0)
		if err := m.engine(r.Target).Swap(ctx, r.Target, r.Before, r.Aside, r.Key); err != nil {
			m.set(r.ID, StateSwapped, "", "Going back failed: "+err.Error(), nil, 0)
			return err
		}
		m.set(r.ID, StateReady, "", "", nil, 0)
		return nil
	})
}

// ThrowAway removes the restored database, which is not in use. It needs no
// yes: nothing in use changes.
func (m *Manager) ThrowAway(ctx context.Context, id int64) (Restore, error) {
	return m.step(ctx, id, "", false, nil, []string{StateReady, StateFailed}, func(r Restore) error {
		if r.Error != "" && r.State == StateFailed {
			// A load that failed removed its database already, unless
			// ferrybox stopped in the middle.
			if ok, _ := m.engine(r.Target).driver(r.Target).exists(ctx, r.Aside); !ok {
				m.set(r.ID, StateThrownAway, "", "", nil, 0)
				return nil
			}
		}
		if err := m.engine(r.Target).Drop(ctx, r.Target, r.Aside, r.Key); err != nil {
			return err
		}
		m.set(r.ID, StateThrownAway, "", "", nil, 0)
		return nil
	})
}

// RemoveOld removes the old database after a swap. Then there is no way
// back, so it needs a yes.
func (m *Manager) RemoveOld(ctx context.Context, id int64, token string) (Restore, error) {
	return m.step(ctx, id, token, true, func(r Restore) string {
		return fmt.Sprintf("restore %d remove the old database %q in %q", r.ID, r.Before, r.Target.Container)
	}, []string{StateSwapped}, func(r Restore) error {
		if r.OldRemoved {
			return nil
		}
		if err := m.engine(r.Target).Drop(ctx, r.Target, r.Before, r.Key); err != nil {
			return err
		}
		if _, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET old_removed = 1, changed_at = ? WHERE id = ?`, m.now().Format(time.RFC3339), r.ID); err != nil {
			return err
		}
		m.changed(r.ID)
		return nil
	})
}

func live(t Target) string {
	if t.Kind == Redis {
		return t.Container
	}
	return t.Database
}
