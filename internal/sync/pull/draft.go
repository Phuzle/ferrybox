package pull

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// Drafts: the browser proposes a backup, and `ferrybox approve` makes it.
//
// Whoever is in the dashboard could otherwise have ferrybox copy any file
// that its ssh logins can read. So a draft is text in memory, which nothing
// acts on. What it says is made on the socket only, after the terminal has
// printed the draft that is kept here.

// ChangeDrafts is the notify.Change sent when a draft is made, taken back or
// answered.
const ChangeDrafts = "sync.drafts"

const (
	draftFor        = 15 * time.Minute
	draftKept       = 15 * time.Minute // after it was answered or ended
	maxDrafts       = 3                // waiting at once
	maxDraftsKept   = 20
	maxDraftBytes   = 16 << 10
	maxDraftSources = 20 // more would not be read in a terminal

	// As for PUT …/retention.
	maxKeepDays = 36500
	maxKeepLast = 100_000
)

// States of a draft.
const (
	DraftWaiting  = "waiting"
	DraftApproved = "approved"
	DraftRefused  = "refused"
	// DraftFailed was approved, but could not be made.
	DraftFailed = "failed"
	DraftEnded  = "ended"
)

var errDraftsFull = fmt.Errorf("%d requests wait for an answer already: answer or take back one of them, or wait", maxDrafts)

// conflictError is a draft that does not fit what is set up.
type conflictError struct{ error }

func conflict(format string, a ...any) error { return conflictError{fmt.Errorf(format, a...)} }

// Draft is a backup to set up: a new job, with its app and connection if
// they are new. It has no Node path, which would name a program to run.
type Draft struct {
	Connection DraftConnection `json:"connection"`
	App        string          `json:"app"`
	Runtime    string          `json:"runtime"`
	Target     string          `json:"target"`
	Job        string          `json:"job"`
	Sources    []Source        `json:"sources"`
	MaxBytes   int64           `json:"maxBytes"`
	Schedule   Timing          `json:"schedule"`
	KeepDays   int             `json:"keepDays"`
	KeepLast   int             `json:"keepLast"`
}

type DraftConnection struct {
	Name string `json:"name"`
	Host string `json:"host"` // "" is this machine
}

// DraftState is a draft and what became of it.
type DraftState struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Created string `json:"created"`
	Expires string `json:"expires"`
	// Code and Command are there while it waits.
	Code    string `json:"code,omitempty"`
	Command string `json:"command,omitempty"`
	Error   string `json:"error,omitempty"`
	Draft   Draft  `json:"draft"`
}

// Approval is what the terminal shows of a draft that waits.
type Approval struct {
	Expires string `json:"expires"`
	Draft   Draft  `json:"draft"`
	// Address is what the ssh config says the host stands for.
	Address       string `json:"address,omitempty"`
	NewConnection bool   `json:"newConnection"`
	NewApp        bool   `json:"newApp"`
}

// draft is one that was made. d is never changed.
type draft struct {
	id, code         string
	d                Draft
	created, expires time.Time
	state, err       string
	settled          time.Time
}

// drafts are kept in memory only: a restart ends them.
type drafts struct {
	mu   sync.Mutex
	list []*draft // oldest first
}

// tidy ends drafts whose time is up, and forgets old ones. The caller holds
// mu.
func (l *drafts) tidy(now time.Time) {
	for _, d := range l.list {
		// A clock set back does not make it last longer.
		if d.state == DraftWaiting && (!now.Before(d.expires) || now.Before(d.created)) {
			d.state, d.settled = DraftEnded, now
		}
	}
	l.list = slices.DeleteFunc(l.list, func(d *draft) bool {
		return d.state != DraftWaiting && now.Sub(d.settled) >= draftKept
	})
	for i := 0; len(l.list) > maxDraftsKept && i < len(l.list); {
		if l.list[i].state == DraftWaiting {
			i++
			continue
		}
		l.list = slices.Delete(l.list, i, i+1)
	}
}

// byCode is the waiting draft with a code. The caller holds mu.
func (l *drafts) byCode(now time.Time, code string) (*draft, error) {
	l.tidy(now)
	code = plainCode(code)
	for _, d := range l.list {
		if d.state == DraftWaiting && d.code == code {
			return d, nil
		}
	}
	return nil, fmt.Errorf("no request with this code waits here: it was answered, taken back or has ended, or it is another ferrybox's: %w", ErrUnknown)
}

// Crockford's base 32: no I, L, O or U.
const codeLetters = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// newCode makes a code of 40 random bits, such as K7QF-2M9X.
func newCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = codeLetters[b[i]&31]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

// plainCode is a code as newCode writes it, however it was typed.
func plainCode(s string) string {
	s = strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1").Replace(strings.ToUpper(s))
	if len(s) != 8 {
		return ""
	}
	return s[:4] + "-" + s[4:]
}

// check checks what a draft says by itself, with the rules of the command
// line.
func (d Draft) check() error {
	if !protocol.ValidName(d.App) {
		return invalid("%q is not a valid app name: 1 to 63 of a-z, 0-9 and -, starting with a letter or digit", d.App)
	}
	if err := checkConnection(d.Connection.Name, d.Connection.Host); err != nil {
		return err
	}
	if err := checkApp(d.app()); err != nil {
		return err
	}
	if len(d.Sources) > maxDraftSources {
		return invalid("a request has at most %d sources: use the command line for more", maxDraftSources)
	}
	j := d.job()
	if err := j.checkFields(); err != nil {
		return err
	}
	if err := checkJob(d.app(), d.Sources); err != nil {
		return err
	}
	if d.Schedule.Kind == NoTimes {
		return invalid("say when the job runs")
	}
	if err := d.Schedule.check(); err != nil {
		return err
	}
	if d.KeepDays < 0 || d.KeepDays > maxKeepDays || d.KeepLast < 1 || d.KeepLast > maxKeepLast {
		return invalid("backups are kept for 0 to %d days, and always the newest 1 to %d", maxKeepDays, maxKeepLast)
	}
	return nil
}

func (d Draft) app() App {
	return App{Tenant: d.App, Connection: d.Connection.Name, Runtime: d.Runtime, Target: d.Target}
}

func (d Draft) job() Job { return Job{Job: d.Job, Sources: d.Sources, MaxBytes: d.MaxBytes} }

// fits checks d against what st has: a draft adds, and changes nothing.
func (p *Puller) fits(ctx context.Context, st *pullStore, d Draft) (a Approval, err error) {
	a.Draft = d
	list, err := st.Connections(ctx)
	if err != nil {
		return a, err
	}
	a.NewConnection = true
	known := d.Connection.Host == ""
	for _, c := range list {
		if c.Name == d.Connection.Name {
			if c.Host != d.Connection.Host {
				return a, conflict("there is a connection named %s to another host", c.Name)
			}
			a.NewConnection = false
		}
		known = known || c.Host == d.Connection.Host
	}
	if d.Connection.Host != "" && p.SSHHost != nil {
		addr, ok := p.SSHHost(d.Connection.Host)
		a.Address, known = addr, known || ok
	}
	if !known {
		return a, invalid("%q is not a host in the ssh config: add it to the hosts first", d.Connection.Host)
	}

	var off bool
	switch err := st.db.QueryRowContext(ctx, `SELECT disabled FROM sync_tenants WHERE name = ?`, d.App).Scan(&off); {
	case errors.Is(err, sql.ErrNoRows):
		a.NewApp = true
	case err != nil:
		return a, err
	case off:
		return a, conflict("the app %s is disabled", d.App)
	}
	switch app, err := st.App(ctx, d.App); {
	case errors.Is(err, ErrUnknown):
	case err != nil:
		return a, err
	case app.Connection != d.Connection.Name || app.Runtime != d.Runtime || app.Target != d.Target:
		return a, conflict("the app %s is set up in another way: on %s, %s %s", d.App, app.Connection, app.Runtime, app.Target)
	}
	var has bool
	if err := st.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_pull_jobs WHERE tenant = ?1 AND job = ?2) OR EXISTS (SELECT 1 FROM sync_jobs WHERE tenant = ?1 AND name = ?2)`,
		d.App, d.Job).Scan(&has); err != nil {
		return a, err
	}
	if has {
		return a, conflict("there is a job %s/%s already", d.App, d.Job)
	}
	return a, nil
}

// view is d as the browser sees it.
func (p *Puller) view(d *draft) DraftState {
	s := DraftState{ID: d.id, State: d.state, Created: stampOf(d.created), Expires: stampOf(d.expires), Error: d.err, Draft: d.d}
	if d.state == DraftWaiting {
		s.Code, s.Command = d.code, "ferrybox approve "+d.code
		if p.ApproveCommand != nil {
			s.Command = p.ApproveCommand(d.code)
		}
	}
	return s
}

// propose keeps a new draft.
func (p *Puller) propose(ctx context.Context, st *pullStore, d Draft) (DraftState, error) {
	if err := d.check(); err != nil {
		return DraftState{}, err
	}
	if _, err := p.fits(ctx, st, d); err != nil {
		return DraftState{}, err
	}
	p.drafts.mu.Lock()
	defer p.drafts.mu.Unlock()
	now := p.now()
	p.drafts.tidy(now)
	waiting := 0
	for _, x := range p.drafts.list {
		if x.state == DraftWaiting {
			waiting++
		}
	}
	if waiting >= maxDrafts {
		return DraftState{}, errDraftsFull
	}
	id := make([]byte, 16)
	rand.Read(id)
	x := &draft{id: hex.EncodeToString(id), code: newCode(), d: d, created: now, expires: now.Add(draftFor), state: DraftWaiting}
	p.drafts.list = append(p.drafts.list, x)
	p.emitDrafts()
	return p.view(x), nil
}

func (p *Puller) listDrafts() []DraftState {
	p.drafts.mu.Lock()
	defer p.drafts.mu.Unlock()
	p.drafts.tidy(p.now())
	out := []DraftState{}
	for _, d := range slices.Backward(p.drafts.list) {
		out = append(out, p.view(d))
	}
	return out
}

func (p *Puller) dropDraft(id string) error {
	p.drafts.mu.Lock()
	defer p.drafts.mu.Unlock()
	p.drafts.tidy(p.now())
	n := len(p.drafts.list)
	p.drafts.list = slices.DeleteFunc(p.drafts.list, func(d *draft) bool { return d.id == id })
	if len(p.drafts.list) == n {
		return fmt.Errorf("draft: %w", ErrUnknown)
	}
	p.emitDrafts()
	return nil
}

// approval is the draft with a code, for the terminal to show.
func (p *Puller) approval(ctx context.Context, st *pullStore, code string) (Approval, error) {
	p.drafts.mu.Lock()
	d, err := p.drafts.byCode(p.now(), code)
	p.drafts.mu.Unlock()
	if err != nil {
		return Approval{}, err
	}
	a, err := p.fits(ctx, st, d.d)
	a.Expires = stampOf(d.expires)
	return a, err
}

// answer approves or refuses the draft with a code, and spends the code. The
// lock is held until everything is made, so there is one answer.
func (p *Puller) answer(ctx context.Context, code string, yes bool) error {
	p.drafts.mu.Lock()
	defer p.drafts.mu.Unlock()
	d, err := p.drafts.byCode(p.now(), code)
	if err != nil {
		return err
	}
	d.state = DraftRefused
	if yes {
		// The answer is given: a terminal that goes away does not undo it.
		if err = p.setUp(context.WithoutCancel(ctx), d.d); err != nil {
			d.state, d.err = DraftFailed, err.Error()
		} else {
			d.state = DraftApproved
		}
	}
	d.settled = p.now()
	p.log.Info("sync: a request from the browser was answered", "answer", d.state, "tenant", d.d.App, "job", d.d.Job)
	p.emitDrafts()
	return err
}

// setUp makes everything d says, or nothing, and has its first run start.
func (p *Puller) setUp(ctx context.Context, d Draft) error {
	st, err := p.store()
	if err != nil {
		return err
	}
	all := p.Sync.Store()
	if all == nil {
		return errOff
	}
	if err := d.check(); err != nil {
		return err
	}
	// Before the app's folder is touched; again in the transaction.
	if _, err := p.fits(ctx, st, d); err != nil {
		return err
	}
	p.schedMu.Lock()
	defer p.schedMu.Unlock()
	err = all.SetUpPulled(ctx, d.App, d.Job, d.KeepDays, d.KeepLast, func(tx *sql.Tx) error {
		st := &pullStore{db: tx, now: st.now}
		a, err := p.fits(ctx, st, d)
		if err != nil {
			return err
		}
		if a.NewConnection {
			if err := st.AddConnection(ctx, d.Connection.Name, d.Connection.Host); err != nil {
				return err
			}
		}
		if _, err := st.App(ctx, d.App); errors.Is(err, ErrUnknown) {
			err = st.SetApp(ctx, d.app())
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if err := st.SetJob(ctx, d.App, d.job()); err != nil {
			return err
		}
		if err := st.addPlan(ctx, d.App, d.Job, d.Schedule); err != nil {
			return err
		}
		pl, err := st.plan(ctx, d.App, d.Job)
		if err != nil {
			return err
		}
		// Due at once, whatever its times: that is the first backup.
		now := p.now()
		pl.Timing, pl.since, pl.next = d.Schedule, now, now
		return st.save(ctx, pl)
	})
	if err != nil {
		return err
	}
	p.emitSchedules()
	p.wakeUp()
	return nil
}

func (p *Puller) emitDrafts() {
	if p.Changes != nil {
		p.Changes.Changed(notify.Change{Kind: ChangeDrafts})
	}
}

func checkConnection(name, host string) error {
	if !protocol.ValidName(name) {
		return invalid("%q is not a valid connection name: 1 to 63 of a-z, 0-9 and -, starting with a letter or digit", name)
	}
	if host != "" {
		if err := sshm.ValidHost(host); err != nil {
			return invalid("%w", err)
		}
	}
	return nil
}
