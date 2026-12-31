package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
)

// States of a Restore.
const (
	StateLoading    = "loading"
	StateReady      = "ready"   // loaded next to the one in use; look, then swap or throw away
	StateSwapped    = "swapped" // in use; the old one is kept until removed
	StateThrownAway = "thrown_away"
	StateFailed     = "failed"
	// StateUnknown: a swap or the way back whose end ferrybox did not see
	// (the link broke, ferrybox stopped), and the server can't tell yet.
	// Ferrybox asks again until it can, also after a restart; Progress says
	// which of the two it was. No step works on it meanwhile.
	StateUnknown = "unknown"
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
	OldRemoved bool `json:"old_removed,omitempty"`
	// InUseFrom and InUseTo are when it was last put in use and stopped
	// being in use (by going back).
	InUseFrom string `json:"in_use_from,omitempty"`
	InUseTo   string `json:"in_use_to,omitempty"`
	// SupersededBy is a newer restore of the same database swapped in over
	// this one: only the newest swap has a way back.
	SupersededBy int64 `json:"superseded_by,omitempty"`
	// Warning is what went wrong that did not stop it.
	Warning string `json:"warning,omitempty"`
	// NotCopied is what the database in use has that the restored one has
	// not (Engine.NotCopied), as a sentence.
	NotCopied string    `json:"not_copied,omitempty"`
	CanGoBack bool      `json:"can_go_back"`
	Made      time.Time `json:"made"`
	Changed   time.Time `json:"changed"`
}

// Compare is a table in the backup (rows in the restored database) and now
// (rows in the one in use; -1 if it has no such table).
type Compare struct {
	Name   string `json:"name"`
	Backup int64  `json:"backup"`
	Now    int64  `json:"now"`
	// NowAbout: Now is the server's estimate ("about 1,200").
	NowAbout bool `json:"now_about,omitempty"`
	// NowUnknown: the table is there, but its rows are not known (Now is
	// -1, as for no such table).
	NowUnknown bool `json:"now_unknown,omitempty"`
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
	// Owner gives this ferrybox's id for swaps on app hosts (nil: none).
	Owner func() string
	// Gone says whether t's app, environment or host was forgotten (nil:
	// never): a swap that waits to be settled there ends.
	Gone func(ctx context.Context, t Target) bool

	mu   sync.Mutex
	busy map[string]bool
	// settling: databases held by a swap that waits to be settled (no
	// command of it runs; Busy leaves them out), and how to stop each.
	settling map[string]bool
	settlers map[int64]context.CancelFunc
	wg       sync.WaitGroup
	ctx      context.Context
	cancel   context.CancelFunc
}

// engine is the Engine for t's host.
func (m *Manager) engine(t Target) *Engine {
	if t.Host == "" || m.Hosts == nil {
		return m.Engine
	}
	e := &Engine{Run: m.Hosts(t.Host), Margin: m.Engine.Margin}
	if m.Owner != nil {
		e.Owner = m.Owner()
	}
	return e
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
// off left a new database that is not in use. A swap that was cut off went
// on, on the host; what it did is looked at there (settle), in the
// background.
func (m *Manager) Start(ctx context.Context) error {
	m.ctx, m.cancel = context.WithCancel(context.Background())
	if m.Tokens == nil {
		m.Tokens = &confirm.Tokens{}
	}
	now := m.now().Format(time.RFC3339)
	if _, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET state = ?, progress = '',
  error = 'ferrybox stopped while it loaded; throw it away and load it again', changed_at = ? WHERE state = ?`, StateFailed, now, StateLoading); err != nil {
		return err
	}
	rows, err := m.DB.QueryContext(ctx, `SELECT `+restoreCols+` FROM apps_backup_restores WHERE progress IN (?, ?)`, progressSwapping, progressBack)
	if err != nil {
		return err
	}
	var cut []Restore
	for rows.Next() {
		r, err := scanRestore(rows)
		if err != nil {
			rows.Close()
			return err
		}
		cut = append(cut, r)
	}
	rows.Close()
	for _, r := range cut {
		back := r.Progress == progressBack
		in, out := r.Aside, r.Before
		if back {
			in, out = r.Before, r.Aside
		}
		s := &settling{r: r, back: back, in: in, out: out, cause: errors.New("ferrybox stopped during it"), began: m.now()}
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.settleLater(s, 0)
		}()
	}
	return rows.Err()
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
	m.hold(loadKey(id))
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if done != nil {
			defer done()
		}
		defer m.release(loadKey(id))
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
	not, err := m.engine(p.Target).NotCopied(ctx, p.Target)
	if err != nil {
		if m.Log != nil {
			m.Log.Warn("restore: could not read what is not copied", "id", id, "err", err)
		}
		not = "ferrybox could not read whether the database has settings of its own: a restore does not copy those, so look before you swap."
	}
	if _, err := m.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE apps_backup_restores SET not_copied = ? WHERE id = ?`, not, id); err != nil && m.Log != nil {
		m.Log.Error("restore: could not save what is not copied", "id", id, "err", err)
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
		out = append(out, Compare{Name: t.Name, Backup: t.Rows, Now: max(n, -1), NowAbout: now.About && ok && n >= 0, NowUnknown: ok && n < 0})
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

// hold marks key (a restore's "r<id>", a database's dbKey) as being worked
// on; it fails if it already is.
func (m *Manager) hold(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy == nil {
		m.busy = map[string]bool{}
	}
	if m.busy[key] {
		return false
	}
	m.busy[key] = true
	return true
}

func (m *Manager) release(key string) {
	m.mu.Lock()
	delete(m.busy, key)
	m.mu.Unlock()
}

// dbKey names a database, for the lock of its swaps and the newest swap.
func dbKey(t Target) string {
	return t.Host + "\x00" + t.Kind + "\x00" + t.Container + "\x00" + t.Database
}

func loadKey(id int64) string { return fmt.Sprintf("r%d", id) }

const restoreCols = `id, scope, service, snapshot, target, key, aside, before, dump_sum, dump_size, state, progress, tables, size, error, old_removed, swapped_at, back_at, superseded_by, warning, not_copied, created_at, changed_at`

func scanRestore(row interface{ Scan(...any) error }) (Restore, error) {
	var r Restore
	var target, tables, made, changed string
	err := row.Scan(&r.ID, &r.Scope, &r.Service, &r.Snapshot, &target, &r.Key, &r.Aside, &r.Before, &r.DumpSum, &r.DumpSize,
		&r.State, &r.Progress, &tables, &r.Size, &r.Error, &r.OldRemoved, &r.InUseFrom, &r.InUseTo, &r.SupersededBy, &r.Warning, &r.NotCopied, &made, &changed)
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
	r.CanGoBack = r.State == StateSwapped && !r.OldRemoved && r.SupersededBy == 0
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
// for target when confirmed (target "" asks none). It holds the database
// while f runs, on the manager's context: closing the page does not stop
// it, and the answer waits for it unless the request ends first.
func (m *Manager) step(ctx context.Context, id int64, token string, confirmed bool, target func(Restore) string, states []string, f func(context.Context, Restore) error) (Restore, error) {
	r, err := m.Get(ctx, id)
	if err != nil {
		return r, err
	}
	if !slices.Contains(states, r.State) {
		return r, fmt.Errorf("%w: the restore is %s", ErrState, r.State)
	}
	if confirmed {
		if t := target(r); t != "" {
			if token == "" {
				tok, exp := m.Tokens.Issue(m.now(), t)
				return r, &ConfirmNeeded{Token: tok, Expires: exp, Target: t, Warning: confirmText(t)}
			}
			if _, err := m.Tokens.Take(m.now(), token, t); err != nil {
				return r, err
			}
		}
	}
	key := dbKey(r.Target)
	if !m.hold(key) {
		return r, fmt.Errorf("%w: something else is being done with this database", ErrState)
	}
	done := make(chan error, 1)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		// Free before the answer: the next step may come right after it.
		done <- func() error {
			defer m.release(key)
			return f(context.WithoutCancel(m.ctx), r)
		}()
	}()
	select {
	case err = <-done:
	case <-ctx.Done():
		return r, ctx.Err()
	}
	if err != nil {
		return r, err
	}
	return m.Get(ctx, id)
}

// confirmText is what the yes says, for the screens: the target's text
// after its id.
func confirmText(target string) string {
	if _, t, ok := strings.Cut(target, ": "); ok {
		return t
	}
	return ""
}

const quietText = "The app's web, worker and job containers are stopped for the swap and started after it, so the app is away for a short time."

// Swap puts the restored database in use and keeps the old one. It needs a
// yes: without a token the answer is a *ConfirmNeeded.
func (m *Manager) Swap(ctx context.Context, id int64, token string) (Restore, error) {
	return m.step(ctx, id, token, true, func(r Restore) string {
		return fmt.Sprintf("restore %d swap %q in for %q in %q, keep the old one as %q: %s", r.ID, r.Aside, live(r.Target), r.Target.Container, r.Before, quietFor(r.Target))
	}, []string{StateReady}, func(ctx context.Context, r Restore) error {
		m.set(r.ID, StateReady, progressSwapping, "", nil, 0)
		warn, err := m.engine(r.Target).Swap(ctx, r.Target, r.Aside, r.Before, r.Key)
		if err != nil {
			return m.settle(ctx, r, false, r.Aside, r.Before, err)
		}
		m.swappedIn(ctx, r, warn)
		return nil
	})
}

func quietFor(t Target) string {
	if t.App == "" {
		return "stop what writes to it first."
	}
	return quietText
}

// swappedIn records that r is in use now: older swaps of the same database
// have no way back any more.
func (m *Manager) swappedIn(ctx context.Context, r Restore, warn []string) {
	now := m.now().Format(time.RFC3339)
	tj, _ := json.Marshal(r.Target)
	_, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET state = ?, progress = '', error = '', warning = ?, swapped_at = ?, back_at = '', changed_at = ? WHERE id = ?`,
		StateSwapped, strings.Join(warn, "; "), now, now, r.ID)
	if err == nil {
		_, err = m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET superseded_by = ?, changed_at = ? WHERE target = ? AND state = ? AND id <> ? AND superseded_by = 0`,
			r.ID, now, string(tj), StateSwapped, r.ID)
	}
	if err != nil && m.Log != nil {
		m.Log.Error("restore: could not save the swap", "id", r.ID, "err", err)
	}
	m.changed(r.ID)
}

// wentBack records that r is not in use any more: the restore it had
// superseded has its way back again.
func (m *Manager) wentBack(ctx context.Context, r Restore, warn []string) {
	now := m.now().Format(time.RFC3339)
	_, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET state = ?, progress = '', error = '', warning = ?, back_at = ?, changed_at = ? WHERE id = ?`,
		StateReady, strings.Join(warn, "; "), now, now, r.ID)
	if err == nil {
		_, err = m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET superseded_by = 0, changed_at = ? WHERE superseded_by = ?`, now, r.ID)
	}
	if err != nil && m.Log != nil {
		m.Log.Error("restore: could not save going back", "id", r.ID, "err", err)
	}
	m.changed(r.ID)
}

// settling is a swap (back: the way back) of in for out whose end ferrybox
// did not see.
type settling struct {
	r       Restore
	back    bool
	in, out string
	cause   error
	ended   bool      // the swap's command ended on the host with a code
	began   time.Time // when ferrybox began to look
	marked  bool      // the state says unknown
}

// SettleQuick is how long a step waits for the answer of a swap it did not
// see end before it answers "not known yet"; ferrybox goes on asking.
// SettleWindow is how long a swap of a database that is not an app's (no
// host lock to look under) may still start after its link broke: "it did
// not take place" is believed only after it.
var (
	SettleQuick  = 3 * time.Second
	SettleWindow = 2 * time.Minute
)

// settle looks at the server after a swap (back: the way back) of in for
// out ended with cause: what is there says whether it took place, and the
// state follows. Nothing changed on a busy host or a refusal. When it can't
// tell yet (the host is away, the swap waits for the host's lock), the
// state is StateUnknown, and ferrybox asks again in the background.
func (m *Manager) settle(ctx context.Context, r Restore, back bool, in, out string, cause error) error {
	if errors.Is(cause, ErrBusy) || errors.Is(cause, ErrRefused) {
		m.set(r.ID, fromState(back), "", "", nil, 0)
		return cause
	}
	if errors.Is(cause, apps.ErrOtherOwner) { // said before anything ran
		m.set(r.ID, fromState(back), "", "Nothing was changed: "+cause.Error()+".", nil, 0)
		return cause
	}
	var re *RunError
	s := &settling{r: r, back: back, in: in, out: out, cause: cause, began: m.now(),
		ended: errors.As(cause, &re) && re.Code != 255 && re.Code >= 0}
	deadline := time.Now().Add(SettleQuick)
	for wait := 100 * time.Millisecond; ; wait = min(2*wait, time.Second) {
		if done, err := m.look(ctx, s); done {
			return err
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return cause
		case <-m.ctx.Done():
			return cause
		case <-time.After(wait):
		}
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.settleLater(s, time.Second)
	}()
	// The answer is the restore, unknown: the screen shows it so.
	return nil
}

// settleLater asks until it can tell, holding the database; first after
// wait (0: at once).
func (m *Manager) settleLater(s *settling, wait time.Duration) {
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	key := dbKey(s.r.Target)
	m.mu.Lock()
	if m.settlers == nil {
		m.settlers, m.settling = map[int64]context.CancelFunc{}, map[string]bool{}
	}
	m.settlers[s.r.ID] = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.settlers, s.r.ID)
		m.mu.Unlock()
	}()
	for !m.hold(key) { // the step that began it lets go first
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	m.mu.Lock()
	m.settling[key] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.settling, key)
		m.mu.Unlock()
		m.release(key)
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if m.Gone != nil && m.Gone(ctx, s.r.Target) {
			m.set(s.r.ID, StateFailed, "", "The app or its host was forgotten before ferrybox could tell whether the swap took place.", nil, 0)
			return
		}
		if done, _ := m.look(ctx, s); done {
			return
		}
		wait = min(max(2*wait, time.Second), 30*time.Second)
	}
}

// Decide ends an unknown swap with what the user says (took: it took place,
// else not), for a host that does not answer any more. It needs a yes.
func (m *Manager) Decide(ctx context.Context, id int64, took bool, token string) (Restore, error) {
	r, err := m.Get(ctx, id)
	if err != nil {
		return r, err
	}
	if r.State != StateUnknown {
		return r, fmt.Errorf("%w: the restore is %s", ErrState, r.State)
	}
	back := r.Progress == progressBack
	what, said := "the swap", "took place"
	if back {
		what = "going back"
	}
	if !took {
		said = "did not take place"
	}
	target := fmt.Sprintf("restore %d decide %v: ferrybox asks the host once more, and if it does not answer, takes it that %s %s. If that is wrong, the screens show the other database than the one in use.", id, took, what, said)
	if token == "" {
		tok, exp := m.Tokens.Issue(m.now(), target)
		return r, &ConfirmNeeded{Token: tok, Expires: exp, Target: target, Warning: confirmText(target)}
	}
	if _, err := m.Tokens.Take(m.now(), token, target); err != nil {
		return r, err
	}
	m.mu.Lock()
	stop := m.settlers[id]
	m.mu.Unlock()
	if stop != nil {
		stop()
	}
	key := dbKey(r.Target)
	if err := wait(ctx, 10*time.Second, 50*time.Millisecond, func() (bool, error) { return m.hold(key), nil }); err != nil {
		return r, fmt.Errorf("%w: something else is being done with this database", ErrState)
	}
	defer m.release(key)
	if r, err = m.Get(ctx, id); err != nil || r.State != StateUnknown {
		return r, err
	}
	// The host first: if it answers, its answer counts, not the word.
	in, out := r.Aside, r.Before
	if back {
		in, out = r.Before, r.Aside
	}
	s := &settling{r: r, back: back, in: in, out: out, cause: errors.New("its answer was lost"), began: r.Changed}
	asked, cancel := context.WithTimeout(ctx, DecideAsk)
	done, _ := m.look(asked, s)
	cancel()
	if done {
		return m.Get(ctx, id)
	}
	note := []string{"you said " + what + " " + said + "; the host did not answer"}
	if r.Target.App != "" {
		// The host may have restarted with the app stopped for the swap,
		// and nobody started it again.
		note = append(note, AppMayBeStopped)
	}
	switch {
	case took && back:
		m.wentBack(ctx, r, note)
	case took:
		m.swappedIn(ctx, r, note)
	default:
		m.set(r.ID, fromState(back), "", strings.ToUpper(what[:1])+what[1:]+" did not take place, as you said; the host did not answer.", nil, 0)
		if _, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET warning = ? WHERE id = ?`, strings.Join(note[1:], "; "), id); err != nil {
			return r, err
		}
	}
	return m.Get(ctx, id)
}

// DecideAsk is how long Decide waits for the host's own answer.
var DecideAsk = 20 * time.Second

// AppMayBeStopped is said when ferrybox could not see the app started again
// after a swap; the restore screen shows Start beside it.
const AppMayBeStopped = "ferrybox could not see the app started again after the swap: if it is stopped, start it"

func fromState(back bool) string {
	if back {
		return StateSwapped
	}
	return StateReady
}

// look asks once. done: the state is set; err is s.cause when it did not
// take place.
func (m *Manager) look(ctx context.Context, s *settling) (bool, error) {
	r, e := s.r, m.engine(s.r.Target)
	what := "The swap"
	if s.back {
		what = "Going back"
	}
	// Under the host's lock: a swap that waits for it is still to come; one
	// that was cut off gets the app started again.
	known, warn, err := e.afterCut(ctx, r.Target, r.Key)
	var ok bool
	if err == nil && known {
		ok, err = e.Swapped(ctx, r.Target, s.in, s.out, r.Key)
	}
	locked := r.Target.App != "" || r.Target.Environment != ""
	switch {
	case err != nil || !known:
		m.unknown(s, what, err)
		return false, nil
	case ok && s.back:
		m.wentBack(ctx, r, append(warn, "the answer was lost, but going back took place ("+s.cause.Error()+")"))
		return true, nil
	case ok:
		m.swappedIn(ctx, r, append(warn, "the answer was lost, but the swap took place ("+s.cause.Error()+")"))
		return true, nil
	case !s.ended && !locked && m.now().Sub(s.began) < SettleWindow:
		m.unknown(s, what, nil)
		return false, nil
	}
	text := what + " did not take place: " + s.cause.Error()
	if len(warn) > 0 {
		text += " (" + strings.Join(warn, "; ") + ")"
	}
	m.set(r.ID, fromState(s.back), "", text, nil, 0)
	return true, s.cause
}

// unknown marks s as not known yet, once.
func (m *Manager) unknown(s *settling, what string, err error) {
	if s.marked {
		return
	}
	s.marked = true
	progress := progressSwapping
	if s.back {
		progress = progressBack
	}
	why := ""
	if err != nil {
		why = " (" + err.Error() + ")"
	}
	m.set(s.r.ID, StateUnknown, progress, sentence(s.cause.Error())+" Ferrybox does not know yet whether "+strings.ToLower(what[:1])+what[1:]+" took place"+why+"; it asks the host again, and nothing can be done with this restore until then.", nil, 0)
}

// Back is the way back after a swap: the old database is in use again, and
// the restored one is next to it again (with what was written to it since).
// Only the newest swap of a database has one.
func (m *Manager) Back(ctx context.Context, id int64, token string) (Restore, error) {
	if r, err := m.Get(ctx, id); err == nil {
		switch {
		case r.State == StateSwapped && r.SupersededBy != 0:
			return r, fmt.Errorf("%w: restore %d was swapped in after this one; go back on that one first", ErrState, r.SupersededBy)
		case r.State == StateSwapped && r.OldRemoved:
			return r, fmt.Errorf("%w: the old database was removed, so there is no way back", ErrState)
		}
	}
	return m.step(ctx, id, token, true, func(r Restore) string {
		return fmt.Sprintf("restore %d back: %q in for %q in %q, keep the restored one as %q: %s", r.ID, r.Before, live(r.Target), r.Target.Container, r.Aside, quietFor(r.Target))
	}, []string{StateSwapped}, func(ctx context.Context, r Restore) error {
		if r.OldRemoved || r.SupersededBy != 0 {
			return fmt.Errorf("%w: there is no way back from this restore", ErrState)
		}
		m.set(r.ID, StateSwapped, progressBack, "", nil, 0)
		warn, err := m.engine(r.Target).Swap(ctx, r.Target, r.Before, r.Aside, r.Key)
		if err != nil {
			return m.settle(ctx, r, true, r.Before, r.Aside, err)
		}
		m.wentBack(ctx, r, warn)
		return nil
	})
}

// ThrowAway removes the restored database, which is not in use. Once it was
// in use, what was written to it then goes with it, so that needs a yes that
// says when.
func (m *Manager) ThrowAway(ctx context.Context, id int64, token string) (Restore, error) {
	return m.step(ctx, id, token, true, func(r Restore) string {
		if r.InUseFrom == "" {
			return ""
		}
		return fmt.Sprintf("restore %d throw away %q in %q: it was in use from %s to %s, and what was written to it then is lost with it.", r.ID, r.Aside, r.Target.Container, r.InUseFrom, r.InUseTo)
	}, []string{StateReady, StateFailed}, func(ctx context.Context, r Restore) error {
		if r.Error != "" && r.State == StateFailed {
			// A load that failed removed its database already, unless
			// ferrybox stopped in the middle.
			if ok, _ := m.engine(r.Target).driver(r.Target).exists(ctx, r.Aside); !ok {
				m.set(r.ID, StateThrownAway, "", "", nil, 0)
				return nil
			}
		}
		if r.State == StateReady {
			// The host first: a swap the user said did not take place may
			// have, and then the loaded copy is the one in use.
			ok, err := m.engine(r.Target).Swapped(ctx, r.Target, r.Aside, r.Before, r.Key)
			if err != nil {
				return err
			}
			if ok {
				m.swappedIn(ctx, r, []string{"the swap had taken place after all"})
				return fmt.Errorf("%w: the swap took place after all, and the loaded copy is in use; go back from here to get the old data again", ErrState)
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
		return fmt.Sprintf("restore %d remove the old database %q in %q: there is no way back after it.", r.ID, r.Before, r.Target.Container)
	}, []string{StateSwapped}, func(ctx context.Context, r Restore) error {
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

// Busy says what holds a restart into a new version back
// (selfupdate.Busy): restores that load, and swaps (T-116 small item).
func (m *Manager) Busy() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.busy {
		if m.settling[k] {
			continue // waits to be settled: no command of it runs (T-122 second b8)
		}
		if strings.HasPrefix(k, "r") && !strings.Contains(k, "\x00") {
			out = append(out, "an app restore ("+k[1:]+")")
		} else {
			out = append(out, "a database swap on an app host")
		}
	}
	slices.Sort(out)
	return out
}
