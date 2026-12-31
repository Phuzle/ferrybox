// Package drill tests backups by restoring them: a snapshot goes into a
// private temporary folder, its files are checked, its SQLite databases are
// opened in a process of their own (sqlitecheck) and their rows counted,
// and the folder is deleted. Dumps of other databases are loaded only when the
// Tester has a Loader (a database server of their own); without one they are
// never called tested.
//
// Everything in a backup is hostile here: names are cleaned before they are
// kept, shown or logged, links are never made or followed, and results hold
// names and numbers, never contents.
package drill

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// ChangeTests is the notify.Change sent when a test starts, moves on or
// ends, and when a schedule changes.
const ChangeTests = "sync.tests"

// States of a Test.
const (
	StateRunning     = "running"
	StateDone        = "done"
	StateCancelled   = "cancelled"
	StateInterrupted = "interrupted" // ferrybox stopped
	StateError       = "error"       // it could not be carried out
)

// Results of a Test that is done, and of its parts and databases.
const (
	Passed    = "passed"
	Partial   = "partial" // passed, but not all of it was tested
	OddResult = "odd"     // it opens, but look at it
	Failed    = "failed"
	NotTested = "not_tested"
)

// Triggers of a Test.
const (
	Manual    = "manual"
	Scheduled = "schedule"
)

// Codes of a Test in StateError.
const (
	CodeNoSpace  = "no_space"
	CodeTooSlow  = "too_slow"
	CodeTooBig   = "too_big"
	CodeCrashed  = "crashed"
	CodeGone     = "gone"
	CodeInternal = "internal"
)

// Steps of a Test, and their results.
const (
	StepRestore   = "restore"
	StepFiles     = "files"
	StepDatabases = "databases"
	StepDumps     = "dumps"
	StepDelete    = "delete"

	StepRunning = "running"
	StepOK      = "ok"
	StepOdd     = "odd"
	StepFailed  = "failed"
	StepSkipped = "skipped"
)

// Codes of an Odd.
const (
	OddTableEmpty   = "table_empty"
	OddTableGone    = "table_gone"
	OddDatabaseGone = "database_gone"
	OddNoTables     = "no_tables"
	OddNoFiles      = "no_files"
	OddInUse        = "in_use"
	OddNames        = "names"
	OddQuickCheck   = "quick_check"
	OddTooMany      = "too_many"
)

const (
	// extraFree is left free on top of what backups leave.
	extraFree = 1 << 30
	// pauseEvery is how often a test asks whether a backup runs, and
	// watchEvery how often it looks at the disk.
	pauseEvery = time.Second
	watchEvery = 2 * time.Second
	emitEvery  = time.Second
	// keepEnded is how many ended tests Activity can show.
	keepEnded = 20
	// The folder of the copies, under the workspace's sync folder. macOS
	// leaves *.noindex folders out of Spotlight.
	copiesDir  = "tests.noindex"
	copyPrefix = "test-"
)

// Test is one test restore.
type Test struct {
	ID        int64      `json:"id"`
	Tenant    string     `json:"tenant"`
	Job       string     `json:"job"`
	Tag       string     `json:"tag"`
	Trigger   string     `json:"trigger"`
	State     string     `json:"state"`
	Result    string     `json:"result"`
	Summary   string     `json:"summary"`
	Started   string     `json:"started"`
	Ended     string     `json:"ended,omitempty"`
	Files     int        `json:"files"`
	Bytes     int64      `json:"bytes"`
	Step      int        `json:"step"` // how many have begun
	Steps     []Step     `json:"steps"`
	Parts     []Part     `json:"parts"`
	Odd       []Odd      `json:"odd"`
	Problems  []Problem  `json:"problems"`
	Databases []Database `json:"databases,omitzero"` // nil in lists
	Error     string     `json:"error"`
	Code      string     `json:"code"`
	Progress  *Progress  `json:"progress"`

	manifest string
}

// Step is one step of a Test.
type Step struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Result string `json:"result"`
	Detail string `json:"detail"`
}

// Part is how one source of the backup did.
type Part struct {
	Source string `json:"source"`
	Kind   string `json:"kind"`
	Result string `json:"result"`
	Detail string `json:"detail"`
}

// Odd is something that opens and still looks wrong, or was not tested.
type Odd struct {
	Code     string `json:"code"`
	Database string `json:"database,omitempty"`
	Table    string `json:"table,omitempty"`
	Before   *int64 `json:"before,omitempty"`
	BeforeAt string `json:"beforeAt,omitempty"`
	Text     string `json:"text"`
}

// Problem is something that makes a Test fail.
type Problem struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// Database is one SQLite database of the backup.
type Database struct {
	Path       string  `json:"path"`
	Source     string  `json:"source"`
	Bytes      int64   `json:"bytes"`
	Result     string  `json:"result"`
	Check      string  `json:"check"`
	Detail     string  `json:"detail"`
	TableCount int     `json:"tableCount"`
	Rows       int64   `json:"rows"`
	BeforeAt   string  `json:"beforeAt"`
	Tables     []Table `json:"tables"`
}

// Table is one table with its rows, nil when they were not counted.
type Table struct {
	Name   string `json:"name"`
	Rows   *int64 `json:"rows"`
	Before *int64 `json:"before"`
	Note   string `json:"note,omitempty"`
}

// Progress is how far a running Test is.
type Progress struct {
	DoneBytes  int64 `json:"doneBytes"`
	TotalBytes int64 `json:"totalBytes"`
	Waiting    bool  `json:"waiting"` // for a backup
}

func newSteps() []Step {
	return []Step{
		{ID: StepRestore, Title: "Restore to a private folder"},
		{ID: StepFiles, Title: "Check the files"},
		{ID: StepDatabases, Title: "Open the databases"},
		{ID: StepDumps, Title: "Check the dumps' bytes"},
		{ID: StepDelete, Title: "Delete the copy"},
	}
}

// fill makes lists that are nil empty, for JSON.
func (t *Test) fill() {
	if t.Steps == nil {
		t.Steps = newSteps()
	}
	if t.Parts == nil {
		t.Parts = []Part{}
	}
	if t.Odd == nil {
		t.Odd = []Odd{}
	}
	if t.Problems == nil {
		t.Problems = []Problem{}
	}
	if t.Databases == nil {
		t.Databases = []Database{}
	}
}

// brief is t as lists show it.
func (t Test) brief() Test {
	t.Databases = nil
	return t
}

func (t Test) name() string { return t.Tenant + "/" + t.Job }

// Reasons a test does not start.
var (
	errOff     = errors.New("ferrybox is starting or stopping: try again in a moment")
	errBackup  = errors.New("a backup is running: test it when that is done")
	errRemoved = errors.New("in use")
)

type invalidError struct{ error }

func invalid(format string, a ...any) error { return invalidError{fmt.Errorf(format, a...)} }

// runningError: one test at a time.
type runningError struct{ test Test }

func (e runningError) Error() string {
	if e.test.ID == 0 {
		return "another test is starting: try again in a moment"
	}
	return "a test of " + e.test.name() + " is running: wait for it or cancel it"
}

// damagedError: the snapshot's own list cannot be read.
type damagedError struct{ err error }

func (e damagedError) Error() string {
	return "this backup's list of files cannot be read: " + sqlitecheck.Clean(e.err.Error())
}

// Tester is the daemon service that runs tests. List it after the sync
// service and pull.Puller, whose table of runs it reads.
type Tester struct {
	Sync    *syncapi.Service
	Checker *sqlitecheck.Checker
	Notify  notify.Poster
	Changes notify.Changer
	// Loader, when set, loads each database dump into a database of its
	// own (internal/apps/backup's Sandbox) instead of only checking its
	// bytes.
	Loader DumpLoader
	// OnEnd, when set, hears of every test that ended.
	OnEnd func(Test)
	// MinFree is how much disk space backups leave (pull.DefaultMinFree); a
	// test leaves 1 GiB more. Free says how much is free; nil asks the
	// system.
	MinFree int64
	Free    func(dir string) (int64, error)
	Now     func() time.Time
	// NoSchedules leaves the schedules alone, and StartDelay is how long
	// they wait after ferrybox starts (DefaultStartDelay).
	NoSchedules bool
	StartDelay  time.Duration
	// MaxTime is the longest a test of so many bytes may take, waiting
	// included; nil means maxTime. A test holds up removing its app, and an
	// upgrade.
	MaxTime func(bytes int64) time.Duration

	mu       sync.Mutex
	st       *testStore
	log      *slog.Logger
	dir      string // of the copies
	ctx      context.Context
	wg       sync.WaitGroup
	starting bool
	active   *running
	ended    []Test // newest last, brief
	kick     chan struct{}
}

// running is the test in progress. Tester.mu guards test, lastEmit and
// backup.
type running struct {
	test     *Test
	cancel   context.CancelCauseFunc
	done     chan struct{}
	lastEmit time.Time
	askedAt  time.Time
	backup   bool
}

var (
	_ daemon.Service  = (*Tester)(nil)
	_ daemon.Router   = (*Tester)(nil)
	_ activity.Source = (*Tester)(nil)
)

// Name implements daemon.Service.
func (r *Tester) Name() string { return "sync-tests" }

// Start implements daemon.Service.
func (r *Tester) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if r.MinFree == 0 {
		r.MinFree = pull.DefaultMinFree
	}
	if r.Free == nil {
		r.Free = pull.DiskFree
	}
	if r.StartDelay == 0 {
		r.StartDelay = DefaultStartDelay
	}
	log := h.Logger().With("service", r.Name())
	st := &testStore{db: h.DB().DB}
	dir := filepath.Join(h.Workspace().Dir, "sync", copiesDir)
	if err := sweep(dir); err != nil {
		// Not a reason to go without ferrybox.
		log.Error("sync: copies of old test restores could not be deleted", "err", err)
	}
	if n, err := st.interrupt(ctx, stampOf(r.now()), interruptedText); err != nil {
		return nil, fmt.Errorf("sync tests: %w", err)
	} else if n > 0 {
		log.Warn("a test restore was cut off when ferrybox last stopped")
	}
	rctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	r.mu.Lock()
	r.st, r.log, r.dir, r.ctx, r.kick = st, log, dir, rctx, make(chan struct{}, 1)
	r.mu.Unlock()
	if !r.NoSchedules {
		r.wg.Add(1)
		go r.loop(rctx)
	}
	return func(ctx context.Context) error {
		r.mu.Lock()
		cancel(errStopping)
		r.mu.Unlock()
		done := make(chan struct{})
		go func() { r.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, nil
}

// maxTime is half an hour, and more for a big backup on a slow disk.
func maxTime(bytes int64) time.Duration {
	return min(30*time.Minute+time.Duration(bytes/(10<<20))*time.Second, 12*time.Hour)
}

// sweep deletes the copies that a crash left in dir. It takes only what a
// test names, and only from a real folder.
func sweep(dir string) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), copyPrefix) {
			errs = append(errs, os.RemoveAll(filepath.Join(dir, e.Name())))
		}
	}
	return errors.Join(errs...)
}

func (r *Tester) now() time.Time {
	if r.Now != nil {
		return r.Now().Round(0)
	}
	return time.Now().Round(0)
}

func (r *Tester) store() (*testStore, *store.Store, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st == nil || r.ctx.Err() != nil {
		return nil, nil, errOff
	}
	s := r.Sync.Store()
	if s == nil {
		return nil, nil, errOff
	}
	return r.st, s, nil
}

func (r *Tester) emit() {
	if r.Changes != nil {
		r.Changes.Changed(notify.Change{Kind: ChangeTests})
	}
}

// floor is how much of the disk a test leaves free.
func (r *Tester) floor() int64 { return r.MinFree + extraFree }

func (r *Tester) freeNow() int64 {
	n, err := r.Free(filepath.Dir(r.dir))
	if err != nil {
		return 0
	}
	return n
}

// backingUp says whether a backup runs, pulled or pushed.
func (r *Tester) backingUp(ctx context.Context, st *testStore) (bool, error) {
	if r.Sync.Uploading() {
		return true, nil
	}
	return st.backingUp(ctx)
}

// StartTest starts a test of a snapshot in the background. An empty job is
// the app's only one, an empty tag the newest snapshot.
func (r *Tester) StartTest(ctx context.Context, tenant, job, tag, trigger string) (Test, error) {
	st, sync, err := r.store()
	if err != nil {
		return Test{}, err
	}
	if job == "" {
		if job, err = onlyJob(ctx, st, sync, tenant); err != nil {
			return Test{}, err
		}
	}
	if tag == "" {
		tag = "latest"
	}

	r.mu.Lock()
	switch {
	case r.active != nil:
		t := r.active.view()
		r.mu.Unlock()
		return Test{}, runningError{t.brief()}
	case r.starting:
		r.mu.Unlock()
		return Test{}, runningError{}
	}
	r.starting = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.starting = false
		r.mu.Unlock()
	}()

	if on, err := r.backingUp(ctx, st); err != nil {
		return Test{}, err
	} else if on {
		return Test{}, errBackup
	}
	// Held first: from here on the backup cannot be removed by the user.
	release, err := r.Sync.Hold(tenant, job, "a test restore")
	if err != nil {
		return Test{}, fmt.Errorf("%w: %v", errRemoved, err)
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	row, err := sync.FindSnapshot(ctx, tenant, job, tag)
	if err != nil {
		return Test{}, err
	}
	t := &Test{Tenant: tenant, Job: job, Tag: row.Tag, manifest: row.Manifest, Trigger: trigger, State: StateRunning}
	t.Files, t.Bytes = int(row.Files), row.Bytes
	keys, err := restore.LocalKeys(ctx, sync)
	if err != nil {
		return Test{}, err
	}
	src := &source{Source: restore.Local(sync)}
	snap, err := restore.Open(ctx, src, restore.Ref{Tenant: tenant, Job: job, Tag: row.Tag}, keys)
	if src.machine != nil {
		return Test{}, src.machine
	} else if err != nil {
		return *t, damagedError{err}
	}
	files, bytes, disk := room(snap)
	t.Files, t.Bytes = files, bytes
	if free, err := r.Free(filepath.Dir(r.dir)); err != nil {
		return Test{}, fmt.Errorf("the free disk space is not known: %w", err)
	} else if need := disk + r.floor(); free < need {
		return *t, noSpaceError{need, free}
	}
	counts, err := st.counts(ctx, tenant, job)
	if err != nil {
		return Test{}, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return Test{}, errOff
	}
	t.Started = stampOf(r.now())
	t.Progress = &Progress{TotalBytes: bytes}
	t.fill()
	// None runs, so one that seems to could not be saved when it ended. It
	// must not keep others from starting.
	if n, err := st.interrupt(ctx, t.Started, unsavedText); err != nil {
		return Test{}, err
	} else if n > 0 {
		r.log.Warn("sync: how an earlier test restore ended is not known")
	}
	if err := st.begin(ctx, t); err != nil {
		return Test{}, err
	}
	started = true
	tctx, cancel := context.WithCancelCause(r.ctx)
	a := &running{test: t, cancel: cancel, done: make(chan struct{})}
	r.active = a
	first := a.view()
	w := &work{r: r, t: t, snap: snap, src: src, c: counts}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer close(a.done)
		defer cancel(nil)
		defer release()
		r.carryOut(tctx, st, sync, a, w)
	}()
	return first, nil
}

// onlyJob is the one job of tenant that has backups.
func onlyJob(ctx context.Context, st *testStore, s *store.Store, tenant string) (string, error) {
	if !protocol.ValidName(tenant) {
		return "", invalid("say which app")
	}
	if _, err := s.TenantDisabled(ctx, tenant); err != nil {
		return "", err
	}
	all, err := st.jobs(ctx)
	if err != nil {
		return "", err
	}
	var names []string
	for _, j := range all {
		if j.tenant == tenant {
			names = append(names, j.job)
		}
	}
	switch len(names) {
	case 0:
		return "", fmt.Errorf("%s has no backup yet: %w", tenant, ErrUnknown)
	case 1:
		return names[0], nil
	}
	return "", invalid("%s has several jobs, say which: %s", tenant, strings.Join(names, ", "))
}

// view is the test as it is now, for others to keep. Tester.mu is held.
func (a *running) view() Test {
	t := *a.test
	t.Steps, t.Parts, t.Odd = slices.Clone(t.Steps), slices.Clone(t.Parts), slices.Clone(t.Odd)
	t.Problems, t.Databases = slices.Clone(t.Problems), slices.Clone(t.Databases)
	if t.Progress != nil {
		p := *t.Progress
		p.DoneBytes = min(p.DoneBytes, p.TotalBytes)
		t.Progress = &p
	}
	t.fill()
	return t
}

// edit changes the running test and tells the dashboard.
func (r *Tester) edit(t *Test, f func(*Test)) {
	r.mu.Lock()
	f(t)
	r.mu.Unlock()
	r.emit()
}

// yield lets backups go first: it waits while one runs. It asks only now
// and then, so it can be called for every blob.
func (r *Tester) yield(ctx context.Context, t *Test) error {
	for {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		r.mu.Lock()
		a, st := r.active, r.st
		ask := time.Since(a.askedAt) >= pauseEvery
		if ask {
			a.askedAt = time.Now()
		}
		on := a.backup
		r.mu.Unlock()
		if ask {
			now, err := r.backingUp(ctx, st)
			if err != nil {
				if ctx.Err() != nil {
					return context.Cause(ctx)
				}
				return err
			}
			if now != on {
				r.edit(t, func(t *Test) { a.backup, t.Progress.Waiting = now, now })
			}
			on = now
		}
		if !on {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(pauseEvery):
		}
	}
}

// read counts what was read of the backup.
func (r *Tester) read(a *running, n int) {
	r.mu.Lock()
	a.test.Progress.DoneBytes += int64(n)
	tell := time.Since(a.lastEmit) >= emitEvery
	if tell {
		a.lastEmit = time.Now()
	}
	r.mu.Unlock()
	if tell {
		r.emit()
	}
}

// carryOut runs a test to its end and records it.
func (r *Tester) carryOut(ctx context.Context, st *testStore, sync *store.Store, a *running, w *work) {
	bg := context.WithoutCancel(ctx) // the end is recorded even while stopping
	t := w.t
	r.log.Info("sync: test restore started", "test", t.ID, "tenant", t.Tenant, "job", t.Job, "tag", t.Tag, "trigger", t.Trigger)
	r.emit()
	w.src.wait = func(ctx context.Context) error { return r.yield(ctx, t) }
	w.src.read = func(n int) { r.read(a, n) }

	limit := maxTime
	if r.MaxTime != nil {
		limit = r.MaxTime
	}
	timer := time.AfterFunc(limit(t.Bytes), func() { a.cancel(errTooLong) })
	defer timer.Stop()
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		r.watchDisk(ctx, a)
	}()
	err := r.makeDir(w)
	if err == nil {
		err = w.run(ctx)
	}
	bad := err == nil && len(w.failed) > 0 || damaged(err)
	if bad || err != nil && !errors.Is(err, errCancelled) && !errors.Is(err, errStopping) {
		// Retention may have taken the backup, or a new one its tag.
		row, ferr := sync.FindSnapshot(bg, t.Tenant, t.Job, t.Tag)
		if e, ok := store.AsError(ferr); errors.Is(ferr, store.ErrTenantUnknown) || ok && e.Status == 404 || ferr == nil && row.Manifest != t.manifest {
			err, bad = errGone, false
		}
	}
	if bad {
		// So that the backup's page and the app's health say it too.
		slices.Sort(w.src.bad)
		list := slices.Compact(w.src.bad)
		for _, d := range list[:min(len(list), maxRecheck)] {
			if ctx.Err() != nil {
				break
			}
			if _, err := sync.RecheckBlob(ctx, t.Tenant, d); err != nil {
				r.log.Warn("sync: test restore: a damaged blob could not be marked", "test", t.ID, "digest", d)
			}
		}
	}
	if err == nil && w.stopped != nil && len(w.failed) == 0 {
		err = w.stopped
	}

	r.mu.Lock()
	var counts *counts
	t.Ended, t.Progress = stampOf(r.now()), nil
	switch {
	case err == nil:
		t.State, counts = StateDone, w.c
		w.conclude(t)
	case errors.Is(err, errCancelled):
		t.State, t.Summary = StateCancelled, "Cancelled"
	case errors.Is(err, errStopping):
		t.State, t.Summary = StateInterrupted, interruptedText
	default:
		t.State, t.Code, t.Error = StateError, codeOf(err), sentence(plain(err))
		t.Summary = t.Error
	}
	for i := range t.Steps {
		if t.Steps[i].Result == StepRunning {
			t.Steps[i].Result = StepFailed
			if t.State == StateCancelled || t.State == StateInterrupted {
				t.Steps[i].Result = StepSkipped
			}
		}
	}
	end := a.view()
	r.mu.Unlock()
	a.cancel(nil) // ends the watch
	<-watched

	if err := st.end(bg, end, counts); err != nil {
		r.log.Error("sync: cannot save how a test restore ended", "test", end.ID, "err", err)
	}
	r.log.Info("sync: test restore ended", "test", end.ID, "tenant", end.Tenant, "job", end.Job, "tag", end.Tag,
		"state", end.State, "result", end.Result, "code", end.Code)
	r.tell(bg, end)
	r.mu.Lock()
	r.active = nil
	r.ended = append(r.ended, end.brief())
	if len(r.ended) > keepEnded {
		r.ended = slices.Delete(r.ended, 0, 1)
	}
	r.mu.Unlock()
	r.emit()
	r.wakeUp()
	if r.OnEnd != nil {
		r.OnEnd(end)
	}
}

const (
	interruptedText = "ferrybox stopped while it ran"
	unsavedText     = "Its result could not be saved"
)

// makeDir makes the folder for w's copy, readable by this user only.
func (r *Tester) makeDir(w *work) error {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return err
	}
	// Not through a link, and not where others could look or change it.
	if fi, err := os.Lstat(r.dir); err != nil {
		return err
	} else if !fi.IsDir() {
		return errors.New("the folder for test restores is not a folder")
	}
	if err := os.Chmod(r.dir, 0o700); err != nil {
		return err
	}
	var err error
	w.dir, err = os.MkdirTemp(r.dir, copyPrefix)
	return err
}

// watchDisk stops the test when the disk fills up, whoever fills it, and
// before a backup is refused for it: a test that waits for one keeps its copy.
func (r *Tester) watchDisk(ctx context.Context, a *running) {
	tick := time.NewTicker(watchEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if free, err := r.Free(filepath.Dir(r.dir)); err == nil && free < r.floor() {
				a.cancel(noSpaceError{r.floor(), free})
				return
			}
		}
	}
}

func codeOf(err error) string {
	var space noSpaceError
	switch {
	case errors.As(err, &space), diskFull(err):
		return CodeNoSpace
	case errors.Is(err, sqlitecheck.ErrTooSlow), errors.Is(err, errTooLong):
		return CodeTooSlow
	case errors.Is(err, sqlitecheck.ErrTooBig):
		return CodeTooBig
	case errors.Is(err, sqlitecheck.ErrCrashed):
		return CodeCrashed
	case errors.Is(err, errGone):
		return CodeGone
	}
	return CodeInternal
}

// plain is err in one clean line, without the path of the copy, which means
// nothing to the user once it is deleted.
func plain(err error) error {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		err = fmt.Errorf("%s: %v", pe.Op, pe.Err)
	case errors.As(err, &le):
		err = fmt.Errorf("%s: %v", le.Op, le.Err)
	}
	return errors.New(sqlitecheck.Clean(err.Error()))
}

// tell notifies the user of a test that did not simply pass.
func (r *Tester) tell(ctx context.Context, t Test) {
	if r.Notify == nil {
		return
	}
	e := notify.Event{Kind: notify.SyncTestFailed, Severity: notify.Warning, Body: t.Summary, Link: "/sync/apps/" + t.Tenant,
		Key: "sync-test:" + t.name(), NoAlert: true}
	switch {
	case t.State == StateDone && t.Result == Failed:
		e.Severity, e.NoAlert = notify.Error, false
		e.Title = "Test restore of " + t.name() + " failed"
	case t.State == StateDone && t.Result == OddResult:
		e.Title = "Test restore of " + t.name() + ": something looks odd"
	case t.State == StateError && t.Trigger == Scheduled && t.Code != CodeGone:
		e.Title = "Test restore of " + t.name() + " could not run"
	default:
		return
	}
	if err := r.Notify.Post(ctx, e); err != nil {
		r.log.Error("sync: notification", "err", err)
	}
}

// Cancel stops the test id and waits until it has ended and its copy is
// gone.
func (r *Tester) Cancel(ctx context.Context, id int64) error {
	r.mu.Lock()
	a := r.active
	if a == nil || a.test.ID != id {
		r.mu.Unlock()
		return errNotRunning
	}
	r.mu.Unlock()
	a.cancel(errCancelled)
	select {
	case <-a.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var errNotRunning = errors.New("this test is not running any more")

// Running is the test in progress, or nil.
func (r *Tester) Running() *Test {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		return nil
	}
	t := r.active.view()
	return &t
}

// Test returns one test, as it is now.
func (r *Tester) Test(ctx context.Context, id int64) (Test, error) {
	st, _, err := r.store()
	if err != nil {
		return Test{}, err
	}
	if t := r.Running(); t != nil && t.ID == id {
		return *t, nil
	}
	return st.test(ctx, id)
}

const activityPrefix = "sync-test:"

// Activity implements activity.Source.
func (r *Tester) Activity() []activity.Item {
	r.mu.Lock()
	list := slices.Clone(r.ended)
	if r.active != nil {
		list = append(list, r.active.view())
	}
	r.mu.Unlock()
	out := []activity.Item{}
	for _, t := range list {
		it := activity.Item{ID: activityPrefix + strconv.FormatInt(t.ID, 10), Kind: activity.KindSyncTest, Ref: t.name(),
			Title: "Test restore of " + t.name(), Detail: t.Summary, Started: parseStamp(t.Started), Link: "/sync/apps/" + t.Tenant, Actions: []string{}}
		it.Updated = it.Started
		if t.Ended != "" {
			it.Updated = parseStamp(t.Ended)
		}
		switch {
		case t.State == StateRunning:
			it.State, it.Actions = activity.Running, []string{activity.Cancel}
			if t.Step > 0 {
				it.Detail = t.Steps[t.Step-1].Title
			}
			if t.Progress.Waiting {
				it.Detail = "Waiting for a backup to finish"
			}
		case t.State == StateError, t.Result == Failed:
			it.State = activity.Failed
		case t.State == StateDone:
			it.State = activity.Done
		default:
			it.State = activity.Stopped
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source.
func (r *Tester) Act(ctx context.Context, id, action string) error {
	n, err := strconv.ParseInt(strings.TrimPrefix(id, activityPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(id, activityPrefix) {
		return activity.ErrUnknown
	}
	t, err := r.Test(ctx, n)
	if errors.Is(err, ErrUnknown) {
		return activity.ErrUnknown
	} else if err != nil {
		return err
	}
	if action != activity.Cancel || t.State != StateRunning {
		return activity.ErrAction
	}
	if err := r.Cancel(ctx, n); errors.Is(err, errNotRunning) {
		return activity.ErrAction
	} else {
		return err
	}
}
