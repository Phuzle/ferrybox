// Package pull fetches backups from servers: the daemon logs in with ssh,
// runs ferrybox's own client there (sent over the connection, nothing is
// installed), and serves it the push API over the same connection's stdin
// and stdout. See docs/protocol.md, section 7.13.
package pull

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	clientjs "github.com/Phuzle/ferrybox/clients/js"
	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// ChangeRuns is the notify.Change sent when a run starts, moves or ends.
const ChangeRuns = "sync.runs"

// Defaults of a Puller.
const (
	DefaultMinFree      = 5 << 30
	DefaultReadyTimeout = time.Minute
	// DefaultPing is how often a quiet client is pinged; it exits when it
	// hears nothing for DefaultIdle.
	DefaultPing = 15 * time.Second
	DefaultIdle = time.Minute

	// DefaultStall is how long a command of stream mode may send nothing:
	// sqlite3 copies the whole database first.
	DefaultStall = 30 * time.Minute

	modeClient = "client"
	modeStream = "stream" // the daemon read the data itself: sent in full
	// emitEvery is how often a running run's progress sends a change.
	emitEvery = time.Second
	// keepEnded is how many ended runs Activity can show.
	keepEnded = 20
)

// Puller is the daemon service that runs pulls. List it after the sync
// service and Askpass.
type Puller struct {
	Sync *syncapi.Service
	// Askpass brings ssh's questions to the user, for runs the user
	// started; nil means no run may ask.
	Askpass *sshm.Askpass
	Changes notify.Changer
	// SSH is the ssh program ("" means "ssh" on PATH); SSHArgs go before
	// ferrybox's own (tests pass -F <config>).
	SSH     string
	SSHArgs []string
	// Client is the pull client's code; nil means the one in this binary.
	Client []byte
	// MaxLog is the most lines kept of what a run said (MaxLogLines).
	MaxLog int
	// MinFree is how much disk space a run must leave (DefaultMinFree).
	MinFree int64
	// Free says how much of dir's disk is free; nil asks the system.
	Free func(dir string) (int64, error)
	// ReadyTimeout, Ping and Idle: see the defaults.
	ReadyTimeout, Ping, Idle, Stall time.Duration
	// Version is this ferrybox's.
	Version string
	// OnRunEnd, when set, hears of every run that ended.
	OnRunEnd func(Run)
	// SSHHost finds a host of the ssh config and the address it stands
	// for. A draft may name no other hosts, except those of connections.
	SSHHost func(name string) (address string, ok bool)
	// ApproveCommand is what the user runs to approve a draft in this
	// daemon.
	ApproveCommand func(code string) string
	// Notify hears when a job starts failing, is late, or works again.
	Notify notify.Poster
	// History, when set, gets a timeline line for every run that ended.
	History history.Recorder
	// Now and Zone are the schedules' clock (tests); nil means the
	// machine's.
	Now  func() time.Time
	Zone *time.Location
	// NoSchedules leaves the schedules alone (tests).
	NoSchedules bool
	// pull stands in for a run's work (tests).
	pull func(context.Context, *active) error

	mu     sync.Mutex
	st     *pullStore
	log    *slog.Logger
	dir    string
	ctx    context.Context
	wg     sync.WaitGroup
	active map[int64]*active
	ended  []Run // newest last
	kick   chan struct{}

	drafts drafts

	// schedMu is held while a schedule is changed. It is taken before mu.
	schedMu  sync.Mutex
	lastTick time.Time
	awake    time.Time // when the machine last woke, or ferrybox started
}

var (
	_ daemon.Service  = (*Puller)(nil)
	_ daemon.Router   = (*Puller)(nil)
	_ activity.Source = (*Puller)(nil)

	errStopping  = errors.New("ferrybox is stopping")
	errCancelled = errors.New("cancelled")
	errOff       = errors.New("pulls are not running")
)

// active is a run in progress. mu guards the rest.
type active struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
	host   string
	job    string // app/job

	mu       sync.Mutex
	run      Run
	ask      *sshm.AskpassRun
	lines    int
	lastEmit time.Time
	report   *syncapi.PullReport
}

// Name implements daemon.Service.
func (p *Puller) Name() string { return "sync-pull" }

// Start implements daemon.Service.
func (p *Puller) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if p.SSH == "" {
		p.SSH = "ssh"
	}
	if p.Client == nil {
		p.Client = clientjs.PullClient()
	}
	if p.MaxLog == 0 {
		p.MaxLog = MaxLogLines
	}
	if p.MinFree == 0 {
		p.MinFree = DefaultMinFree
	}
	if p.Free == nil {
		p.Free = diskFree
	}
	if p.ReadyTimeout == 0 {
		p.ReadyTimeout = DefaultReadyTimeout
	}
	if p.Ping == 0 {
		p.Ping = DefaultPing
	}
	if p.Idle == 0 {
		p.Idle = DefaultIdle
	}
	if p.Stall == 0 {
		p.Stall = DefaultStall
	}
	st := &pullStore{db: h.DB().DB, now: p.now}
	log := h.Logger().With("service", p.Name())
	cut, err := st.interrupt(ctx)
	if err != nil {
		return nil, fmt.Errorf("sync pulls: %w", err)
	} else if len(cut) > 0 {
		log.Warn("backups were cut off when ferrybox last stopped", "runs", len(cut))
	}
	rctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	p.mu.Lock()
	p.st, p.log, p.ctx, p.active, p.kick = st, log, rctx, map[int64]*active{}, make(chan struct{}, 1)
	p.dir = filepath.Join(h.Workspace().Dir, "sync")
	p.mu.Unlock()
	for _, run := range cut {
		p.record(run)
		if err := p.ranOut(ctx, st, run); err != nil {
			log.Error("sync: schedules", "err", err)
		}
	}
	if !p.NoSchedules {
		p.wg.Add(1)
		go p.loop(rctx)
	}
	return func(ctx context.Context) error {
		p.mu.Lock()
		cancel(errStopping)
		p.mu.Unlock()
		done := make(chan struct{})
		go func() { p.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, nil
}

// DiskFree is how much of dir's disk this user can still use.
func DiskFree(dir string) (int64, error) { return diskFree(dir) }

func (p *Puller) store() (*pullStore, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st == nil || p.ctx.Err() != nil {
		return nil, errOff
	}
	return p.st, nil
}

func (p *Puller) emit() {
	if p.Changes != nil {
		p.Changes.Changed(notify.Change{Kind: ChangeRuns})
	}
}

// StartRun starts a pull of tenant's job in the background and returns its
// run, or ErrRunning. trigger says who asked: only TriggerManual may bring
// the user a question. attempt counts from 1.
func (p *Puller) StartRun(ctx context.Context, tenant, job, trigger string, attempt int) (Run, error) {
	st, err := p.store()
	if err != nil {
		return Run{}, err
	}
	// Held first: from here on the app cannot be removed under the run.
	release, err := p.Sync.Hold(tenant, job, "a backup")
	if err != nil {
		return Run{}, fmt.Errorf("app %s is %w: %v", tenant, ErrInUse, err)
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	app, err := st.App(ctx, tenant)
	if err != nil {
		return Run{}, err
	}
	j, err := st.Job(ctx, tenant, job)
	if err != nil {
		return Run{}, err
	}
	if err := checkJob(app, j.Sources); err != nil {
		return Run{}, err
	}
	keys, err := p.ready(ctx, tenant)
	if err != nil {
		return Run{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return Run{}, errOff
	}
	run, err := st.begin(ctx, Run{Tenant: tenant, Job: job, Trigger: trigger, Attempt: max(attempt, 1), Mode: modeClient})
	if err != nil {
		return Run{}, err
	}
	started = true
	rctx, cancel := context.WithCancelCause(p.ctx)
	a := &active{run: run, cancel: cancel, done: make(chan struct{}), host: app.Host, job: tenant + "/" + job}
	p.active[run.ID] = a
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer close(a.done)
		defer cancel(nil)
		defer release()
		p.work(rctx, st, a, app, j, keys)
	}()
	return run, nil
}

// ready checks that tenant can be pulled at all, and returns the receipt
// keys its client is to trust.
func (p *Puller) ready(ctx context.Context, tenant string) ([]string, error) {
	if len(p.Client) == 0 {
		return nil, invalid("this ferrybox was built without the pull client: run `bun run --cwd clients/js build`, then build it again")
	}
	st := p.Sync.Store()
	if st == nil {
		return nil, errOff
	}
	if off, err := st.TenantDisabled(ctx, tenant); err != nil {
		return nil, err
	} else if off {
		return nil, invalid("app %s is disabled", tenant)
	}
	keys, err := st.ReceiptKeys(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range keys {
		out = append(out, k.Key)
	}
	return out, nil
}

func (p *Puller) work(ctx context.Context, st *pullStore, a *active, app App, j Job, keys []string) {
	bg := context.WithoutCancel(ctx) // the end is recorded even while stopping
	run := a.run
	p.log.Info("sync: pull started", "run", run.ID, "tenant", run.Tenant, "job", run.Job, "connection", app.Connection, "trigger", run.Trigger)
	p.emit()
	say := func(text string, always bool) {
		a.mu.Lock()
		a.lines++
		n := a.lines
		a.mu.Unlock()
		if n == p.MaxLog && !always {
			text = "(more lines are not kept)"
		}
		if n <= p.MaxLog || always {
			if err := st.addLog(bg, run.ID, text); err != nil {
				p.log.Error("sync: run log", "run", run.ID, "err", err)
			}
		}
		p.progress(a, nil)
	}
	where := app.Host
	if where == "" {
		where = "this machine"
	}
	say(fmt.Sprintf("starting on %s (%s)", where, strings.TrimSpace(app.Runtime+" "+app.Target)), true)

	var trusted []ed25519.PublicKey
	for _, k := range keys {
		if pub, err := protocol.ParseKeyID(k); err == nil {
			trusted = append(trusted, pub)
		}
	}
	pull := &syncapi.Pull{
		Tenant: run.Tenant, Job: run.Job, MaxBytes: j.MaxBytes, MinFree: p.MinFree,
		Free: func() (int64, error) { return p.Free(p.dir) },
		OnCommit: func(job, tag string, receipt []byte, own bool) {
			p.progress(a, func() {
				if own {
					a.run.Tag = tag
					if r, err := protocol.VerifyReceipt(receipt, protocol.Expect{Tenant: run.Tenant, Job: job, Tag: tag}, trusted...); err == nil {
						a.run.Files, a.run.Bytes = r.Files, r.Bytes
					}
				} else {
					a.run.Drained++
				}
			})
			if !own {
				say(fmt.Sprintf("snapshot %s/%s@%s from the app's outbox saved", run.Tenant, job, tag), false)
			}
		},
		OnReport:  func(r syncapi.PullReport) { a.mu.Lock(); a.report = &r; a.mu.Unlock() },
		OnStored:  func(n int64) { p.progress(a, func() { a.run.Stored = max(a.run.Stored, n) }) },
		OnRefused: func(what string) { say("refused: "+clean(what, 200), false) },
		OnStop:    func() { a.cancel(errors.New("limit")) },
	}
	h, err := p.Sync.PullHandler(pull)
	if err == nil && p.pull != nil {
		err = p.pull(ctx, a)
	} else if err == nil {
		s := &session{p: p, app: app, handler: h, ask: run.Trigger == TriggerManual && p.Askpass != nil,
			what: "backup " + run.Tenant + "/" + run.Job,
			log:  func(text string) { say(text, false) },
			asking: func(r *sshm.AskpassRun) {
				a.mu.Lock()
				a.ask = r
				a.mu.Unlock()
			},
			onStream: func() { p.progress(a, func() { a.run.Mode = modeStream }) },
			cfg:      clientConfig{Tenant: run.Tenant, Job: run.Job, Sources: j.Sources, ReceiptKeys: keys, IdleSeconds: p.Idle.Seconds()}}
		err = s.run(ctx)
	}

	a.mu.Lock()
	settle(&a.run, a.report, pull.Stopped(), err)
	a.run.Ended = st.stamp()
	run = a.run
	a.mu.Unlock()
	switch run.State {
	case StateDone:
		say(fmt.Sprintf("done: snapshot %s, %d files, %d bytes, %d bytes stored", run.Tag, run.Files, run.Bytes, run.Stored), true)
	default:
		text := run.State
		if run.State != StateCancelled {
			text += ": " + run.Error
		}
		say(text, true)
	}
	if err := st.end(bg, run); err != nil {
		p.log.Error("sync: cannot save how a pull ended", "run", run.ID, "err", err)
	}
	p.log.Info("sync: pull ended", "run", run.ID, "tenant", run.Tenant, "job", run.Job, "state", run.State, "code", run.Code, "tag", run.Tag)
	// While it is still active, so that its schedule starts nothing before.
	if err := p.ranOut(bg, st, run); err != nil {
		p.log.Error("sync: schedules", "run", run.ID, "err", err)
	}
	p.mu.Lock()
	delete(p.active, run.ID)
	p.ended = append(p.ended, run)
	if len(p.ended) > keepEnded {
		p.ended = slices.Delete(p.ended, 0, 1)
	}
	p.mu.Unlock()
	p.emit()
	p.record(run)
	p.wakeUp() // there may be room for another
	if p.OnRunEnd != nil {
		p.OnRunEnd(run)
	}
}

// settle decides how a run ended. What the daemon saw itself counts first:
// once the backup is committed the run is done, whatever happened to the
// connection after.
func settle(r *Run, rep *syncapi.PullReport, limit, err error) {
	if rep != nil {
		r.Warnings = max(rep.WarningCount, 0)
	}
	fail := func(code, msg string) { r.State, r.Code, r.Error = StateFailed, code, msg }
	var known *Error
	var lim *syncapi.PullLimitError
	switch {
	case r.Tag != "":
		r.State = StateDone
	case errors.As(limit, &lim) && lim.Disk:
		fail(CodeDiskFull, lim.Message)
	case limit != nil:
		fail(CodeSizeLimit, limit.Error())
	case errors.Is(err, errCancelled):
		r.State, r.Error = StateCancelled, "cancelled"
	case errors.Is(err, errStopping):
		r.State, r.Code, r.Error = StateInterrupted, CodeInterrupted, "ferrybox stopped during this backup"
	case rep != nil && rep.Error != "":
		fail(CodeClient, clean(rep.Error, 500))
	case errors.As(err, &known):
		fail(known.Code, known.Message)
	case err != nil:
		fail(CodeInternal, clean(err.Error(), 500))
	default:
		fail(CodeClient, "the backup client ended without making a backup")
	}
}

// progress changes a run (change may be nil) and tells the dashboard now
// and then.
func (p *Puller) progress(a *active, change func()) {
	a.mu.Lock()
	if change != nil {
		change()
	}
	now := time.Now()
	tell := now.Sub(a.lastEmit) >= emitEvery
	if tell {
		a.lastEmit = now
	}
	a.mu.Unlock()
	if tell {
		p.emit()
	}
}

// Cancel stops a run and waits until it has ended.
func (p *Puller) Cancel(ctx context.Context, id int64) error {
	p.mu.Lock()
	a := p.active[id]
	p.mu.Unlock()
	if a == nil {
		return fmt.Errorf("no backup with id %d is running: %w", id, ErrUnknown)
	}
	a.cancel(errCancelled)
	select {
	case <-a.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// live puts what only memory knows of a running run into r.
func (p *Puller) live(r *Run) {
	p.mu.Lock()
	a := p.active[r.ID]
	p.mu.Unlock()
	if a != nil {
		*r = a.view()
	}
}

func (a *active) view() Run {
	a.mu.Lock()
	r, ask := a.run, a.ask
	a.mu.Unlock()
	r.Waiting = r.State == StateRunning && ask.Waiting()
	return r
}

// CheckResult says whether an app can be pulled.
type CheckResult struct {
	OK      bool   `json:"ok"`
	Runtime string `json:"runtime,omitempty"`
	// Mode is "stream" when the data will be sent in full on each run.
	Mode    string                `json:"mode,omitempty"`
	Sources []syncapi.PullChecked `json:"sources"`
	Code    string                `json:"code,omitempty"`
	Error   string                `json:"error,omitempty"`
}

// Check logs in to tenant's server, starts the client and looks at the
// sources of all its jobs. It copies nothing.
func (p *Puller) Check(ctx context.Context, tenant string) (CheckResult, error) {
	res := CheckResult{Sources: []syncapi.PullChecked{}}
	st, err := p.store()
	if err != nil {
		return res, err
	}
	app, err := st.App(ctx, tenant)
	if err != nil {
		return res, err
	}
	apps, err := st.Apps(ctx)
	if err != nil {
		return res, err
	}
	srcs := []Source{}
	for _, a := range apps {
		for _, j := range a.Jobs {
			for _, src := range j.Sources {
				if a.Tenant == tenant {
					src.Name = j.Job + "/" + src.Name
					srcs = append(srcs, src)
				}
			}
		}
	}
	keys, err := p.ready(ctx, tenant)
	if err != nil {
		return res, err
	}
	p.mu.Lock()
	if p.ctx.Err() != nil {
		p.mu.Unlock()
		return res, errOff
	}
	p.wg.Add(1)
	bg := p.ctx
	p.mu.Unlock()
	defer p.wg.Done()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(bg, func() { cancel(errStopping) })()

	var mu sync.Mutex
	var rep *syncapi.PullReport
	// MaxBytes 1: a check stores nothing.
	h, err := p.Sync.PullHandler(&syncapi.Pull{Tenant: tenant, MaxBytes: 1,
		OnReport: func(r syncapi.PullReport) { mu.Lock(); rep = &r; mu.Unlock() }})
	if err != nil {
		return res, err
	}
	mode := modeClient
	err = (&session{p: p, app: app, handler: h, ask: p.Askpass != nil, what: "check " + tenant,
		log: func(string) {}, onStream: func() { mode = modeStream },
		cfg: clientConfig{Tenant: tenant, Job: "check", Sources: srcs, ReceiptKeys: keys, IdleSeconds: p.Idle.Seconds(), Check: true}}).run(ctx)
	mu.Lock()
	defer mu.Unlock()
	var known *Error
	switch {
	case rep != nil:
		res.OK, res.Mode = rep.Error == "", mode
		res.Runtime, res.Error = clean(rep.Runtime, 300), clean(rep.Error, 500)
		for _, c := range rep.Sources[:min(len(rep.Sources), len(srcs))] {
			c.Name, c.Detail = clean(c.Name, 200), clean(c.Detail, 500)
			res.OK = res.OK && c.OK
			res.Sources = append(res.Sources, c)
		}
	case errors.As(err, &known):
		res.Code, res.Error = known.Code, known.Message
	case err != nil:
		return res, err
	default:
		res.Code, res.Error = CodeClient, "the backup client ended without an answer"
	}
	return res, nil
}

const activityPrefix = activity.KindSyncPull + ":"

// Activity implements activity.Source.
func (p *Puller) Activity() []activity.Item {
	p.mu.Lock()
	var runs []Run
	var list []*active
	for _, a := range p.active {
		list = append(list, a)
	}
	runs = append(runs, p.ended...)
	p.mu.Unlock()
	for _, a := range list {
		runs = append(runs, a.view())
	}
	out := []activity.Item{}
	for _, r := range runs {
		it := activity.Item{ID: activityPrefix + strconv.FormatInt(r.ID, 10), Kind: activity.KindSyncPull, Ref: r.Tenant + "/" + r.Job,
			Title: "Back up " + r.Tenant + "/" + r.Job, Started: parseStamp(r.Started), Actions: []string{}}
		it.Updated = it.Started
		if r.Ended != "" {
			it.Updated = parseStamp(r.Ended)
		}
		switch r.State {
		case StateRunning:
			it.State, it.Actions = activity.Running, []string{activity.Cancel}
			it.Detail = fmt.Sprintf("%d MiB stored", r.Stored>>20)
			if r.Waiting {
				it.State, it.Detail = activity.Waiting, "Waiting for your answer: ferrybox prompts"
			}
		case StateDone:
			it.State, it.Detail = activity.Done, fmt.Sprintf("Snapshot %s: %d files", r.Tag, r.Files)
			if r.Mode == modeStream {
				it.Detail += ", " + streamNotice
			}
		case StateCancelled:
			it.State, it.Detail, it.Actions = activity.Stopped, "Cancelled", []string{activity.Retry}
		default:
			it.State, it.Detail, it.Actions = activity.Failed, r.Error, []string{activity.Retry}
		}
		out = append(out, it)
	}
	return out
}

func parseStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// Act implements activity.Source.
func (p *Puller) Act(ctx context.Context, id, action string) error {
	n, err := strconv.ParseInt(strings.TrimPrefix(id, activityPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(id, activityPrefix) {
		return activity.ErrUnknown
	}
	st, err := p.store()
	if err != nil {
		return err
	}
	run, err := st.Run(ctx, n)
	if errors.Is(err, ErrUnknown) {
		return activity.ErrUnknown
	} else if err != nil {
		return err
	}
	switch {
	case action == activity.Cancel && run.State == StateRunning:
		return p.Cancel(ctx, n)
	case action == activity.Retry && run.State != StateRunning && run.State != StateDone:
		_, err := p.StartRun(ctx, run.Tenant, run.Job, TriggerManual, 1)
		return err
	}
	return activity.ErrAction
}

// addTenant makes the app if there is none yet.
func (p *Puller) addTenant(ctx context.Context, name string) error {
	st := p.Sync.Store()
	if st == nil {
		return errOff
	}
	if err := st.AddPulledTenant(ctx, name); err != nil && !errors.Is(err, store.ErrTenantExists) {
		if !protocol.ValidName(name) {
			return invalid("%w", err)
		}
		return err
	}
	return nil
}
