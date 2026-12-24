package drill

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// How often an app is tested by itself.
const (
	Off   = "off"
	Each  = "each" // every new backup
	Week  = "week"
	Month = "month"
)

const (
	// DefaultStartDelay keeps tests out of the way while ferrybox starts.
	DefaultStartDelay = 2 * time.Minute
	// tickEvery is how often the schedules are looked at: a timer would
	// stand still while the machine sleeps.
	tickEvery = 30 * time.Second
	// errorWait is how long after a test that could not be carried out the
	// next is tried.
	errorWait = 6 * time.Hour
	// maxInterrupted tests in a row that ferrybox's end cut off count as
	// one done: the test may be what ended it.
	maxInterrupted = 2
)

// App is an app's schedule, and how its tests went.
type App struct {
	Tenant string `json:"tenant"`
	Often  string `json:"often"`
	// Next is when the next weekly or monthly test is due.
	Next string `json:"next"`
	// Due: it is time, but something else goes first.
	Due  bool  `json:"due"`
	Last *Test `json:"last"`
	Jobs []Job `json:"jobs"`
}

// Job is a job that has backups.
type Job struct {
	Job    string `json:"job"`
	Newest string `json:"newest"`
	Last   *Test  `json:"last"`
}

// item is a job as the scheduler sees it.
type item struct {
	jobRow
	last *Test // the newest that ended
	// at is when a test is due; zero for not before a new backup.
	at time.Time
}

// dueAt says when j is to be tested next, given how the last test went and
// how many in a row were interrupted.
func dueAt(often string, j jobRow, last *Test, interrupted int, now time.Time) time.Time {
	if last == nil {
		return now
	}
	started, ended := parseStamp(last.Started), parseStamp(last.Ended)
	if started.After(now) || ended.After(now) {
		return now // the clock was ahead: do not wait for it
	}
	switch last.State {
	case StateError:
		if last.Code != CodeGone {
			return ended.Add(errorWait)
		}
		if last.manifest != j.manifest || last.Tag != j.tag {
			return now
		}
		return ended.Add(errorWait)
	case StateInterrupted:
		if interrupted < maxInterrupted {
			return now
		}
	}
	switch often {
	case Week:
		return started.AddDate(0, 0, 7)
	case Month:
		return started.AddDate(0, 1, 0)
	}
	if last.manifest != j.manifest || last.Tag != j.tag {
		return now
	}
	return time.Time{}
}

// plan reads the schedules: every app, by name, with its jobs.
func (st *testStore) plan(ctx context.Context, now time.Time) (names []string, often map[string]string, jobs map[string][]item, err error) {
	names, often, err = st.often(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	rows, err := st.jobs(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	newest, err := st.newest(ctx, true)
	if err != nil {
		return nil, nil, nil, err
	}
	jobs = map[string][]item{}
	for _, j := range rows {
		it := item{jobRow: j}
		if t, ok := newest[j.tenant+"/"+j.job]; ok {
			t = t.brief()
			it.last = &t
		}
		if o := often[j.tenant]; o != Off {
			n := 0
			if it.last != nil && it.last.State == StateInterrupted {
				if n, err = st.interrupted(ctx, j.tenant, j.job); err != nil {
					return nil, nil, nil, err
				}
			}
			it.at = dueAt(o, j, it.last, n, now)
		}
		jobs[j.tenant] = append(jobs[j.tenant], it)
	}
	return names, often, jobs, nil
}

// Apps lists every app with its schedule.
func (r *Tester) Apps(ctx context.Context) ([]App, error) {
	st, _, err := r.store()
	if err != nil {
		return nil, err
	}
	now := r.now()
	names, often, jobs, err := st.plan(ctx, now)
	if err != nil {
		return nil, err
	}
	run := r.Running()
	out := []App{}
	for _, n := range names {
		a := App{Tenant: n, Often: often[n], Jobs: []Job{}}
		var next time.Time
		for _, it := range jobs[n] {
			a.Jobs = append(a.Jobs, Job{Job: it.job, Newest: it.tag, Last: it.last})
			if it.last != nil && (a.Last == nil || it.last.ID > a.Last.ID) {
				a.Last = it.last
			}
			if run != nil && run.Tenant == n && run.Job == it.job {
				continue // it is being done
			}
			if !it.at.IsZero() && (next.IsZero() || it.at.Before(next)) {
				next = it.at
			}
		}
		if a.Often != Off && !next.IsZero() {
			a.Due = !next.After(now)
			if a.Often != Each {
				a.Next = stampOf(next)
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// SetOften changes how often tenant is tested.
func (r *Tester) SetOften(ctx context.Context, tenant, often string) (App, error) {
	st, sync, err := r.store()
	if err != nil {
		return App{}, err
	}
	switch often {
	case Off, Each, Week, Month:
	default:
		return App{}, invalid("often is off, each, week or month")
	}
	if _, err := sync.TenantDisabled(ctx, tenant); err != nil {
		return App{}, err
	}
	if err := st.setOften(ctx, tenant, often); err != nil {
		return App{}, err
	}
	r.log.Info("sync: test restore schedule set", "tenant", tenant, "often", often)
	r.emit()
	r.wakeUp()
	apps, err := r.Apps(ctx)
	if err != nil {
		return App{}, err
	}
	for _, a := range apps {
		if a.Tenant == tenant {
			return a, nil
		}
	}
	return App{}, fmt.Errorf("%s: %w", tenant, ErrUnknown)
}

// wakeUp makes the loop look at once.
func (r *Tester) wakeUp() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

func (r *Tester) loop(ctx context.Context) {
	defer r.wg.Done()
	select {
	case <-ctx.Done():
		return
	case <-time.After(r.StartDelay):
	}
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	for {
		if err := r.step(ctx); err != nil && ctx.Err() == nil {
			r.log.Error("sync: test restore schedules", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-r.kick:
		}
	}
}

// step starts the test that has been due the longest, if nothing runs.
func (r *Tester) step(ctx context.Context) error {
	st, _, err := r.store()
	if err != nil {
		return nil // stopping
	}
	if r.Running() != nil {
		return nil
	}
	if on, err := r.backingUp(ctx, st); err != nil || on {
		return err
	}
	now := r.now()
	_, _, jobs, err := st.plan(ctx, now)
	if err != nil {
		return err
	}
	var due []item
	for _, list := range jobs {
		for _, it := range list {
			if !it.at.IsZero() && !it.at.After(now) {
				due = append(due, it)
			}
		}
	}
	id := func(t *Test) int64 {
		if t == nil {
			return 0
		}
		return t.ID
	}
	slices.SortFunc(due, func(a, b item) int {
		return cmp.Or(cmp.Compare(id(a.last), id(b.last)), cmp.Compare(a.tenant, b.tenant), cmp.Compare(a.job, b.job))
	})
	var errs []error
	for _, it := range due {
		t, err := r.StartTest(ctx, it.tenant, it.job, it.tag, Scheduled)
		var run runningError
		var space noSpaceError
		var bad damagedError
		e, refused := store.AsError(err)
		switch {
		case err == nil, errors.As(err, &run), errors.Is(err, errBackup), errors.Is(err, errOff), ctx.Err() != nil:
			return errors.Join(errs...)
		case errors.Is(err, errRemoved), errors.Is(err, ErrUnknown), errors.Is(err, store.ErrTenantUnknown), refused && e.Status == 404:
			continue // going, or gone
		case errors.As(err, &bad):
			// That is what a test is for.
			t.State, t.Result = StateDone, Failed
			t.Summary = sentence(plain(err))
			t.Problems = []Problem{{Path: "", Text: t.Summary}}
		case errors.As(err, &space):
			t.State, t.Code, t.Error = StateError, CodeNoSpace, sentence(plain(err))
			t.Summary = t.Error
		default:
			errs = append(errs, fmt.Errorf("%s/%s: %w", it.tenant, it.job, err))
			t = Test{Tenant: it.tenant, Job: it.job, Tag: it.tag, manifest: it.manifest, Trigger: Scheduled,
				State: StateError, Code: CodeInternal, Error: sentence(plain(err))}
			t.Summary = t.Error
		}
		if err := r.record(ctx, st, t); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	return errors.Join(errs...)
}

// record keeps a scheduled test that ended before it began, so that it is
// seen, and not tried again at once.
func (r *Tester) record(ctx context.Context, st *testStore, t Test) error {
	t.Started = stampOf(r.now())
	t.Ended = t.Started
	t.fill()
	if err := st.begin(ctx, &t); err != nil {
		return err
	}
	if err := st.end(ctx, t, nil); err != nil {
		return err
	}
	r.log.Warn("sync: test restore could not start", "test", t.ID, "tenant", t.Tenant, "job", t.Job, "tag", t.Tag, "state", t.State, "code", t.Code)
	r.tell(ctx, t)
	r.emit()
	if r.OnEnd != nil {
		r.OnEnd(t)
	}
	return nil
}
