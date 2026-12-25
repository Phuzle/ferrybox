package pull

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/notify"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// ChangeSchedules is the notify.Change sent when a schedule or its state
// changes.
const ChangeSchedules = "sync.schedules"

const (
	// tickEvery is how often the schedules are looked at. A timer for the
	// next run would not do: timers stand still while the machine sleeps.
	tickEvery = 20 * time.Second
	// wakeGap between two ticks means that the machine slept.
	wakeGap = 2 * time.Minute
	// lateGrace is how long after a wake or start a job is not called late,
	// unless a backup has been tried since.
	lateGrace = time.Hour
	// maxScheduled scheduled runs go on at once, one for each ssh host.
	maxScheduled = 3
	// maxHold is how long a run in progress puts off calling its job late.
	maxHold = 6 * time.Hour
)

// retryAfter are the waits before a scheduled run is tried again.
var retryAfter = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

// States of a Schedule.
const (
	ScheduleWaiting  = "waiting"
	ScheduleQueued   = "queued" // due, but other backups go first
	ScheduleRunning  = "running"
	ScheduleRetrying = "retrying"
	SchedulePaused   = "paused"
	ScheduleDisabled = "disabled" // the app is
	ScheduleNone     = "none"     // no times
)

// Schedule is when a job runs, and how that goes.
type Schedule struct {
	Tenant string `json:"tenant"`
	Job    string `json:"job"`
	Timing
	Paused bool   `json:"paused"`
	State  string `json:"state"`
	// Next may be in the past while the job is queued.
	Next string `json:"next,omitempty"`
	// RetryAt and Attempt are the next try of a run that failed.
	RetryAt string `json:"retryAt,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	// AlertAfterSeconds is what applies; 0 is never.
	AlertAfterSeconds int64  `json:"alertAfterSeconds"`
	LastGood          string `json:"lastGood,omitempty"`
	Late              bool   `json:"late"`
	LateSince         string `json:"lateSince,omitempty"`
	// Failing: the last scheduled run failed for good, and no backup was
	// made since.
	Failing      bool   `json:"failing"`
	FailingSince string `json:"failingSince,omitempty"`
}

// plan is a schedule's row, with what the other tables say of its job.
type plan struct {
	Schedule
	since, next, retry, late, failing time.Time
	disabled                          bool
	host                              string
	good                              time.Time // newest good backup
	goodRun                           time.Time // newest pull that worked
	running                           time.Time // start of the run in progress
	last                              Run       // the newest that has ended
}

func (p *plan) key() string { return p.Tenant + "/" + p.Job }

// due is when the job is to run next; zero for never.
func (p *plan) due() time.Time {
	if !p.retry.IsZero() && p.retry.Before(p.next) {
		return p.retry
	}
	return p.next
}

// base is what a job's lateness counts from.
func (p *plan) base() time.Time {
	if p.good.After(p.since) {
		return p.good
	}
	return p.since
}

func stampOf(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (p *plan) view(now time.Time) Schedule {
	s := p.Schedule
	s.LastGood = stampOf(p.good)
	s.AlertAfterSeconds = int64(p.lateAfter() / time.Second)
	s.Late, s.LateSince = !p.late.IsZero(), stampOf(p.late)
	s.Failing, s.FailingSince = !p.failing.IsZero(), stampOf(p.failing)
	if !p.Paused {
		s.Next = stampOf(p.next)
	}
	switch {
	case !p.running.IsZero():
		s.State = ScheduleRunning
	case p.Paused:
		s.State = SchedulePaused
	case p.disabled:
		s.State = ScheduleDisabled
	case p.Kind == NoTimes:
		s.State = ScheduleNone
	case !p.due().After(now):
		s.State = ScheduleQueued
	case !p.retry.IsZero():
		s.State = ScheduleRetrying
	default:
		s.State = ScheduleWaiting
	}
	if s.State != ScheduleRetrying {
		s.Attempt = 0
	} else {
		s.RetryAt = stampOf(p.retry)
	}
	return s
}

// plans reads the schedules; tenant and job narrow it when set. Backups
// from later than now were made while the clock was ahead, and do not count.
func (s *pullStore) plans(ctx context.Context, tenant, job string) ([]*plan, error) {
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT s.tenant, s.job, s.kind, s.hours, s.at, s.weekday, s.alert_after, s.paused, s.since, s.next_at, s.retry_at, s.attempt, s.late_at, s.failing_at,
			t.disabled, coalesce(c.host, ''),
			coalesce((SELECT max(committed_ns) FROM sync_snapshots n WHERE n.tenant = s.tenant AND n.job = s.job AND n.committed_ns <= ?3), 0),
			coalesce((SELECT max(ended_at) FROM sync_runs r WHERE r.tenant = s.tenant AND r.job = s.job AND r.state = 'done' AND r.ended_at <= ?4), ''),
			coalesce((SELECT max(started_at) FROM sync_runs r WHERE r.tenant = s.tenant AND r.job = s.job AND r.state = 'running'), ''),
			coalesce(l.state, ''), coalesce(l.ended_at, ''), coalesce(l.error, '')
		FROM sync_schedules s JOIN sync_tenants t ON t.name = s.tenant
			LEFT JOIN sync_pull_apps a ON a.tenant = s.tenant LEFT JOIN sync_connections c ON c.name = a.connection
			LEFT JOIN sync_runs l ON l.id = (SELECT max(id) FROM sync_runs r WHERE r.tenant = s.tenant AND r.job = s.job AND r.state != 'running')
		WHERE (?1 = '' OR s.tenant = ?1) AND (?2 = '' OR s.job = ?2) ORDER BY s.tenant, s.job`, tenant, job, now.UnixNano(), stampOf(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*plan
	for rows.Next() {
		p := &plan{}
		var since, next, retry, late, failing, good, running string
		var ns int64
		if err := rows.Scan(&p.Tenant, &p.Job, &p.Kind, &p.Hours, &p.At, &p.Weekday, &p.AlertAfter, &p.Paused, &since, &next, &retry, &p.Attempt, &late, &failing,
			&p.disabled, &p.host, &ns, &good, &running, &p.last.State, &p.last.Ended, &p.last.Error); err != nil {
			return nil, err
		}
		p.since, p.next, p.retry, p.late, p.failing = parseStamp(since), parseStamp(next), parseStamp(retry), parseStamp(late), parseStamp(failing)
		p.goodRun, p.running = parseStamp(good), parseStamp(running)
		p.good = p.goodRun
		if at := time.Unix(0, ns); ns != 0 && at.After(p.good) {
			p.good = at
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *pullStore) plan(ctx context.Context, tenant, job string) (*plan, error) {
	if tenant != "" && job != "" {
		if list, err := s.plans(ctx, tenant, job); err != nil {
			return nil, err
		} else if len(list) > 0 {
			return list[0], nil
		}
	}
	return nil, fmt.Errorf("schedule of %s/%s: %w", tenant, job, ErrUnknown)
}

// save writes what the scheduler changes of p. It makes no row: the job may
// be gone.
func (s *pullStore) save(ctx context.Context, p *plan) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sync_schedules SET kind = ?, hours = ?, at = ?, weekday = ?, alert_after = ?, paused = ?, since = ?, next_at = ?, retry_at = ?, attempt = ?, late_at = ?, failing_at = ?
		WHERE tenant = ? AND job = ?`,
		p.Kind, p.Hours, p.At, p.Weekday, p.AlertAfter, p.Paused, stampOf(p.since), stampOf(p.next), stampOf(p.retry), p.Attempt, stampOf(p.late), stampOf(p.failing), p.Tenant, p.Job)
	return err
}

// addPlan makes the row of a job that has none. The job must exist: one
// ferrybox pulls, or, without times, one the app pushes.
func (s *pullStore) addPlan(ctx context.Context, tenant, job string, t Timing) error {
	var pulled, any bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_pull_jobs WHERE tenant = ?1 AND job = ?2), EXISTS (SELECT 1 FROM sync_jobs WHERE tenant = ?1 AND name = ?2)`,
		tenant, job).Scan(&pulled, &any); err != nil {
		return err
	}
	if !pulled && !any {
		return fmt.Errorf("job %s/%s: %w", tenant, job, ErrUnknown)
	}
	if !pulled && t.Kind != NoTimes {
		return invalid("%s/%s is sent by its app, so ferrybox cannot start it; it can only watch for late backups", tenant, job)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sync_schedules (tenant, job, kind, alert_after, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, tenant, job, t.Kind, t.AlertAfter, s.stamp())
	return err
}

func (s *pullStore) RemoveSchedule(ctx context.Context, tenant, job string) error {
	return s.remove(ctx, "schedule of "+tenant+"/"+job, `DELETE FROM sync_schedules WHERE tenant = ? AND job = ?`, tenant, job)
}

// now is the wall clock. Without Round(0) two times would be compared by
// the monotonic clock, which stands still while the machine sleeps.
func (p *Puller) now() time.Time {
	if p.Now != nil {
		return p.Now().Round(0)
	}
	return time.Now().Round(0)
}

func (p *Puller) zone() *time.Location {
	if p.Zone != nil {
		return p.Zone
	}
	return localZone("/etc/localtime")
}

// localZone is the machine's time zone as it is now. Go reads file once, so
// time.Local stays the zone in which ferrybox started when the user travels.
func localZone(file string) *time.Location {
	if _, fixed := os.LookupEnv("TZ"); !fixed {
		if data, err := os.ReadFile(file); err == nil {
			if z, err := time.LoadLocationFromTZData("Local", data); err == nil {
				return z
			}
		}
	}
	return time.Local
}

// loop looks at the schedules until ctx ends.
func (p *Puller) loop(ctx context.Context) {
	defer p.wg.Done()
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	for {
		if err := p.step(ctx); err != nil && ctx.Err() == nil {
			p.log.Error("sync: schedules", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-p.kick:
		}
	}
}

// wakeUp makes the loop look at once.
func (p *Puller) wakeUp() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// step starts what is due and tells of what is late.
func (p *Puller) step(ctx context.Context) error {
	st, err := p.store()
	if err != nil {
		return nil // stopping
	}
	p.schedMu.Lock()
	defer p.schedMu.Unlock()
	now := p.now()
	if d := now.Sub(p.lastTick); p.lastTick.IsZero() || d > wakeGap || p.awake.After(now) {
		p.awake = now
	}
	p.lastTick = now
	list, err := st.plans(ctx, "", "")
	if err != nil {
		return err
	}
	slices.SortStableFunc(list, func(a, b *plan) int { return cmp.Compare(a.due().UnixNano(), b.due().UnixNano()) })
	var errs []error
	for _, pl := range list {
		if err := p.look(ctx, st, pl, now); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", pl.key(), err))
		}
	}
	return errors.Join(errs...)
}

// look is step for one job. The caller holds schedMu.
func (p *Puller) look(ctx context.Context, st *pullStore, pl *plan, now time.Time) error {
	// The clock was ahead, and is right again.
	ahead := false
	for _, at := range []*time.Time{&pl.since, &pl.late, &pl.failing} {
		if at.After(now) {
			*at, ahead = now, true
		}
	}
	if ahead {
		if err := p.saved(ctx, st, pl); err != nil {
			return err
		}
	}
	if err := p.recovered(ctx, st, pl); err != nil {
		return err
	}
	if pl.Paused || pl.disabled {
		if pl.late.IsZero() && pl.failing.IsZero() {
			return nil
		}
		pl.late, pl.failing = time.Time{}, time.Time{}
		return p.saved(ctx, st, pl)
	}
	if pl.Kind != NoTimes {
		if err := p.startDue(ctx, st, pl, now); err != nil {
			return err
		}
	}
	after := pl.lateAfter()
	late := after > 0 && now.Sub(pl.base()) >= after
	switch {
	case !late && !pl.late.IsZero(): // the settings changed
		pl.late = time.Time{}
		return p.saved(ctx, st, pl)
	case !late || !pl.late.IsZero():
		return nil
	case !pl.running.IsZero() && now.Sub(pl.running) < maxHold:
		return nil
	case now.Sub(p.awake) < lateGrace && !(pl.last.State == StateFailed && !parseStamp(pl.last.Ended).Before(p.awake)):
		return nil
	}
	pl.late = now
	if err := p.saved(ctx, st, pl); err != nil {
		return err
	}
	body := "There is no good backup yet."
	if !pl.good.IsZero() {
		body = "The last good backup is from " + pl.good.In(p.zone()).Format("2 January 15:04") + "."
	}
	if pl.last.State == StateFailed && pl.last.Error != "" {
		body += " The last try failed: " + clean(pl.last.Error, 200)
	}
	p.post(ctx, pl, notify.SyncBackupLate, notify.Error, "Backup of "+pl.key()+" is late", body)
	return nil
}

// startDue starts pl's run if it is time and there is room.
func (p *Puller) startDue(ctx context.Context, st *pullStore, pl *plan, now time.Time) error {
	// A clock that was ahead, or another time zone, left it too far away.
	if latest := pl.next0(now, p.zone()); pl.next.IsZero() || pl.next.After(latest) {
		pl.next = latest
		if err := p.saved(ctx, st, pl); err != nil {
			return err
		}
	}
	if pl.due().After(now) || !pl.running.IsZero() {
		return nil
	}
	slot := !pl.next.After(now)
	if slot && !pl.goodRun.IsZero() && !pl.goodRun.Before(pl.next) {
		// Run now did it while this was due.
		pl.next, pl.retry, pl.Attempt = pl.Timing.next(pl.next, now, p.zone()), time.Time{}, 0
		return p.saved(ctx, st, pl)
	}
	if !p.room(pl) {
		return nil
	}
	attempt, was := 1, pl.next
	if slot {
		pl.next = pl.Timing.next(pl.next, now, p.zone())
	} else {
		attempt = pl.Attempt
	}
	run, err := p.StartRun(ctx, pl.Tenant, pl.Job, TriggerSchedule, attempt)
	switch {
	case errors.Is(err, ErrRunning), errors.Is(err, ErrInUse), errors.Is(err, errOff), ctx.Err() != nil,
		errors.Is(err, ErrUnknown), errors.Is(err, store.ErrTenantUnknown):
		// It stays due, or is gone. look may still save pl.
		pl.next = was
		return nil
	case err != nil:
		// It cannot start at all. That is a failed run, so that it is seen.
		if run, err = st.refused(ctx, Run{Tenant: pl.Tenant, Job: pl.Job, Trigger: TriggerSchedule, Attempt: attempt, Mode: modeClient}, clean(err.Error(), 500)); err != nil {
			return err
		}
		pl.retry, pl.Attempt = time.Time{}, 0
		if err := p.saved(ctx, st, pl); err != nil {
			return err
		}
		p.emit()
		return p.failed(ctx, st, pl, run, now)
	}
	pl.running, pl.retry, pl.Attempt = now, time.Time{}, 0
	return p.saved(ctx, st, pl)
}

// next0 is the latest the next run can rightly be, seen from now.
func (p *plan) next0(now time.Time, zone *time.Location) time.Time {
	return p.Timing.next(now, now, zone)
}

// room says whether pl's run may start next to those that go on.
func (p *Puller) room(pl *plan) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.active {
		if a.host == pl.host || a.job == pl.key() {
			return false
		}
	}
	return len(p.active) < maxScheduled
}

// ranOut plans what follows the end of a run: another try, or word to the
// user.
func (p *Puller) ranOut(ctx context.Context, st *pullStore, run Run) error {
	p.schedMu.Lock()
	defer p.schedMu.Unlock()
	pl, err := st.plan(ctx, run.Tenant, run.Job)
	if errors.Is(err, ErrUnknown) {
		return nil
	} else if err != nil {
		return err
	}
	now := p.now()
	switch {
	case run.State == StateDone:
		pl.retry, pl.Attempt = time.Time{}, 0
		if err := p.saved(ctx, st, pl); err != nil {
			return err
		}
		return p.recovered(ctx, st, pl)
	case run.Trigger != TriggerSchedule || run.State == StateCancelled || pl.Paused || pl.Kind == NoTimes:
		return p.saved(ctx, st, pl)
	case Retryable(run.Code) && run.Attempt <= len(retryAfter):
		pl.retry, pl.Attempt = now.Add(retryAfter[run.Attempt-1]), run.Attempt+1
		if run.State == StateInterrupted {
			pl.retry = now // as soon as ferrybox runs
		}
		p.log.Info("sync: trying again", "tenant", run.Tenant, "job", run.Job, "attempt", pl.Attempt, "at", stampOf(pl.retry))
		return p.saved(ctx, st, pl)
	}
	return p.failed(ctx, st, pl, run, now)
}

// failed marks pl as failing and tells the user, once until it works again.
func (p *Puller) failed(ctx context.Context, st *pullStore, pl *plan, run Run, now time.Time) error {
	if !pl.failing.IsZero() {
		return p.saved(ctx, st, pl)
	}
	pl.failing = now
	if err := p.saved(ctx, st, pl); err != nil {
		return err
	}
	body := clean(run.Error, 300)
	if run.Attempt > 1 {
		body += fmt.Sprintf(" (tried %d times)", run.Attempt)
	}
	p.post(ctx, pl, notify.SyncBackupFailed, notify.Error, "Backup of "+pl.key()+" failed", body)
	return nil
}

// recovered ends late and failing when there is a newer good backup.
func (p *Puller) recovered(ctx context.Context, st *pullStore, pl *plan) error {
	if pl.late.IsZero() && pl.failing.IsZero() || !pl.good.After(pl.late) || !pl.good.After(pl.failing) {
		return nil
	}
	pl.late, pl.failing = time.Time{}, time.Time{}
	if err := p.saved(ctx, st, pl); err != nil {
		return err
	}
	p.post(ctx, pl, notify.SyncBackupRecovered, notify.Success, "Backup of "+pl.key()+" works again", "A new backup was saved "+pl.good.In(p.zone()).Format("2 January 15:04")+".")
	return nil
}

// saved writes pl and tells the dashboard. Health is part of the apps'
// lists, so those change too.
func (p *Puller) saved(ctx context.Context, st *pullStore, pl *plan) error {
	if err := st.save(ctx, pl); err != nil {
		return err
	}
	p.emitSchedules()
	return nil
}

func (p *Puller) emitSchedules() {
	if p.Changes != nil {
		p.Changes.Changed(notify.Change{Kind: ChangeSchedules})
		p.Changes.Changed(notify.Change{Kind: syncapi.ChangeTenants})
	}
}

func (p *Puller) post(ctx context.Context, pl *plan, kind notify.Kind, sev notify.Severity, title, body string) {
	if p.Notify == nil {
		return
	}
	if err := p.Notify.Post(ctx, notify.Event{Kind: kind, Severity: sev, Title: title, Body: body,
		Link: "/sync/apps/" + pl.Tenant, Key: "sync:" + pl.key()}); err != nil {
		p.log.Error("sync: notification", "err", err)
	}
}

// refused records a run that could not start.
func (s *pullStore) refused(ctx context.Context, r Run, why string) (Run, error) {
	r, err := s.begin(ctx, r)
	if err != nil {
		return r, err
	}
	r.State, r.Code, r.Error, r.Ended = StateFailed, CodeConfig, why, s.stamp()
	if err := s.addLog(ctx, r.ID, "failed: "+why); err != nil {
		return r, err
	}
	return r, s.end(ctx, r)
}

// Schedules lists every schedule by app and job.
func (p *Puller) Schedules(ctx context.Context) ([]Schedule, error) {
	st, err := p.store()
	if err != nil {
		return nil, err
	}
	list, err := st.plans(ctx, "", "")
	out := []Schedule{}
	for _, pl := range list {
		out = append(out, pl.view(p.now()))
	}
	return out, err
}

// Schedule returns one job's.
func (p *Puller) Schedule(ctx context.Context, tenant, job string) (Schedule, error) {
	st, err := p.store()
	if err != nil {
		return Schedule{}, err
	}
	pl, err := st.plan(ctx, tenant, job)
	if err != nil {
		return Schedule{}, err
	}
	return pl.view(p.now()), nil
}

// SetSchedule gives a job new times.
func (p *Puller) SetSchedule(ctx context.Context, tenant, job string, t Timing) (Schedule, error) {
	if !protocol.ValidName(tenant) || !protocol.ValidName(job) {
		return Schedule{}, invalid("%q is not an app and a job", tenant+"/"+job)
	}
	if err := t.check(); err != nil {
		return Schedule{}, err
	}
	return p.change(ctx, tenant, job, func(st *pullStore) error { return st.addPlan(ctx, tenant, job, t) }, func(pl *plan, now time.Time) {
		same := pl.Timing
		same.AlertAfter = t.AlertAfter
		if pl.since.IsZero() {
			pl.since = now
		} else if same == t {
			pl.Timing = t // only the alert changed: the next run stays
			return
		}
		pl.Timing, pl.next, pl.retry, pl.Attempt = t, time.Time{}, time.Time{}, 0
		if t.Kind != NoTimes {
			pl.next = t.first(now, pl.good, p.zone())
		}
	})
}

// Pause stops or resumes a job's runs and its late alerts.
func (p *Puller) Pause(ctx context.Context, tenant, job string, pause bool) (Schedule, error) {
	return p.change(ctx, tenant, job, nil, func(pl *plan, now time.Time) {
		if pl.Paused == pause {
			return
		}
		pl.Paused, pl.retry, pl.Attempt, pl.late, pl.failing = pause, time.Time{}, 0, time.Time{}, time.Time{}
		if !pause {
			pl.since = now
			if pl.Kind != NoTimes {
				pl.next = pl.first(now, pl.good, p.zone())
			}
		}
	})
}

func (p *Puller) change(ctx context.Context, tenant, job string, add func(*pullStore) error, edit func(*plan, time.Time)) (Schedule, error) {
	st, err := p.store()
	if err != nil {
		return Schedule{}, err
	}
	p.schedMu.Lock()
	defer p.schedMu.Unlock()
	if add != nil {
		if err := add(st); err != nil {
			return Schedule{}, err
		}
	}
	pl, err := st.plan(ctx, tenant, job)
	if err != nil {
		return Schedule{}, err
	}
	now := p.now()
	edit(pl, now)
	if err := p.saved(ctx, st, pl); err != nil {
		return Schedule{}, err
	}
	p.wakeUp()
	return pl.view(now), nil
}

// HasJob says whether ferrybox pulls tenant's job (syncapi.Service.Pulled).
func (p *Puller) HasJob(ctx context.Context, tenant, job string) (bool, error) {
	st, err := p.store()
	if err != nil {
		return false, nil // not running: none is
	}
	return st.HasJob(ctx, tenant, job)
}

// LateJobs is the late jobs as "app/job" (syncapi.Service.Late).
func (p *Puller) LateJobs(ctx context.Context) (map[string]bool, error) {
	st, err := p.store()
	if err != nil {
		return nil, nil // not running: nothing is known to be late
	}
	rows, err := st.db.QueryContext(ctx, `SELECT tenant || '/' || job FROM sync_schedules WHERE late_at != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}
