package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
)

const (
	// MaxTasks caps restores and verifies running at once.
	MaxTasks = 4
	// keepTasks is how long a finished task is kept; maxTasksKept caps them.
	keepTasks    = time.Hour
	maxTasksKept = 50
	// maxProblems caps the problems a Task lists; ProblemCount has them all.
	maxProblems = 200
	// taskEvery is how often progress sends a change event.
	taskEvery = time.Second
)

// Task kinds and states.
const (
	TaskRestore = "restore"
	TaskVerify  = "verify"

	TaskRunning   = "running"
	TaskDone      = "done"
	TaskFailed    = "failed"
	TaskCancelled = "cancelled"
)

// Task is a restore to a folder on this machine, or a verify, started from
// the dashboard. Tasks are kept in memory only.
type Task struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Tenant string `json:"tenant"`
	Job    string `json:"job"`
	Tag    string `json:"tag"`
	// Path is what is restored of the snapshot ("" = all of it), and To
	// the folder it goes to.
	Path       string     `json:"path,omitempty"`
	To         string     `json:"to,omitempty"`
	Started    time.Time  `json:"started"`
	Ended      *time.Time `json:"ended,omitempty"`
	DoneBytes  int64      `json:"doneBytes"`
	TotalBytes int64      `json:"totalBytes"`
	// Error says why it failed: it stopped, or it ended with problems
	// (then Result is set too).
	Error        string          `json:"error,omitempty"`
	ProblemCount int             `json:"problemCount"`
	Result       *restore.Result `json:"result,omitempty"`
}

// task is a Task and how to stop it. manager.taskMu guards it.
type task struct {
	Task
	cancel context.CancelFunc
}

// taskLink is the dashboard page of a task's snapshot; "" until the Sync
// screens exist (T-82).
func taskLink(Task) string { return "" }

// HoldTenant keeps a tenant from being removed until release is called: a
// pull of it runs. It fails when the tenant is being removed right now.
func (m *manager) HoldTenant(name string) (release func(), err error) {
	m.taskMu.Lock()
	defer m.taskMu.Unlock()
	if m.removing[name] {
		return nil, refuse(http.StatusConflict, "in_use", "%s is being removed", name)
	}
	if m.held == nil {
		m.held = map[string]int{}
	}
	m.held[name]++
	return sync.OnceFunc(func() {
		m.taskMu.Lock()
		defer m.taskMu.Unlock()
		if m.held[name]--; m.held[name] == 0 {
			delete(m.held, name)
		}
	}), nil
}

// beginRemove claims a tenant for removal, or says why it cannot go now.
// Until end, nothing new starts on it.
func (m *manager) beginRemove(name string) (end func(), err error) {
	m.taskMu.Lock()
	defer m.taskMu.Unlock()
	if err := m.removableLocked(name); err != nil {
		return nil, err
	}
	if m.removing == nil {
		m.removing = map[string]bool{}
	}
	m.removing[name] = true
	return func() {
		m.taskMu.Lock()
		defer m.taskMu.Unlock()
		delete(m.removing, name)
	}, nil
}

func (m *manager) removable(name string) error {
	m.taskMu.Lock()
	defer m.taskMu.Unlock()
	return m.removableLocked(name)
}

func (m *manager) removableLocked(name string) error {
	switch {
	case m.held[name] > 0:
		return refuse(http.StatusConflict, "in_use", "a backup of %s is running: cancel it first", name)
	case m.inUseLocked(name, "", ""):
		return refuse(http.StatusConflict, "in_use", "a restore or verify of %s is running: cancel it first", name)
	case m.removing[name]:
		return refuse(http.StatusConflict, "in_use", "%s is being removed", name)
	}
	return nil
}

// inUse says whether a running task reads a snapshot of tenant (and, when
// given, of job and tag).
func (m *manager) inUse(tenant, job, tag string) bool {
	m.taskMu.Lock()
	defer m.taskMu.Unlock()
	return m.inUseLocked(tenant, job, tag)
}

func (m *manager) inUseLocked(tenant, job, tag string) bool {
	for _, t := range m.tasks {
		if t.State == TaskRunning && t.Tenant == tenant && (job == "" || t.Job == job) && (tag == "" || t.Tag == tag) {
			return true
		}
	}
	return false
}

var errTooManyTasks = refuse(http.StatusTooManyRequests, "too_many_tasks",
	"%d restores and verifies are running already: wait for one or cancel it", MaxTasks)

// startTask runs work in the background as t. A verify of a
// snapshot that is being verified is that task.
func (s *Service) startTask(t Task, src *source, work func(context.Context) (*restore.Result, error)) (Task, error) {
	s.mu.Lock()
	bg, wg, log := s.bg, s.wg, s.log
	s.mu.Unlock()
	if bg.Err() != nil {
		return Task{}, errNotRunning
	}
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	if s.removing[t.Tenant] {
		return Task{}, refuse(http.StatusConflict, "in_use", "%s is being removed", t.Tenant)
	}
	s.dropOldTasks(time.Now())
	running := 0
	for _, o := range s.tasks {
		if o.State != TaskRunning {
			continue
		}
		if t.Kind == TaskVerify && o.Kind == TaskVerify && o.Tenant == t.Tenant && o.Job == t.Job && o.Tag == t.Tag {
			return o.Task, nil
		}
		running++
	}
	if running >= MaxTasks {
		return Task{}, errTooManyTasks
	}
	id := make([]byte, 8)
	rand.Read(id)
	t.ID, t.State, t.Started = hex.EncodeToString(id), TaskRunning, time.Now().UTC()
	ctx, cancel := context.WithCancel(bg)
	tk := &task{Task: t, cancel: cancel}
	s.tasks[t.ID] = tk
	src.read = func(n int) { s.progress(tk, int64(n)) }
	log.Info("sync: task started", "task", t.ID, "kind", t.Kind, "snapshot", taskSnapshot(t), "path", t.Path, "to", t.To)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		res, err := work(ctx)
		done := s.endTask(tk, res, err)
		log.Info("sync: task ended", "task", done.ID, "kind", done.Kind, "snapshot", taskSnapshot(done),
			"state", done.State, "problems", done.ProblemCount, "err", done.Error)
		s.emit(ChangeTasks)
	}()
	s.emit(ChangeTasks)
	return t, nil
}

func taskSnapshot(t Task) string { return t.Tenant + "/" + t.Job + "@" + t.Tag }

// progress adds n content bytes to t, and tells the dashboard now and then.
func (s *Service) progress(t *task, n int64) {
	s.taskMu.Lock()
	t.DoneBytes += n
	now := time.Now()
	tell := now.Sub(s.taskEvent) >= taskEvery
	if tell {
		s.taskEvent = now
	}
	s.taskMu.Unlock()
	if tell {
		s.emit(ChangeTasks)
	}
}

func (s *Service) endTask(t *task, res *restore.Result, err error) Task {
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	now := time.Now().UTC()
	t.Ended = &now
	if res != nil {
		t.ProblemCount = len(res.Problems)
		if t.ProblemCount > maxProblems {
			res.Problems = slices.Clone(res.Problems[:maxProblems])
		}
		t.Result = res
	}
	switch {
	case errors.Is(err, context.Canceled):
		t.State = TaskCancelled
	case err != nil:
		t.State, t.Error = TaskFailed, err.Error()
	case t.ProblemCount > 0 && t.Kind == TaskVerify:
		t.State, t.Error = TaskFailed, fmt.Sprintf("%d of %d blobs are damaged", t.ProblemCount, res.Blobs)
	case t.ProblemCount > 0:
		t.State, t.Error = TaskFailed, fmt.Sprintf("%d entries were not restored", t.ProblemCount)
	default:
		t.State = TaskDone
	}
	return t.Task
}

// dropOldTasks forgets finished tasks past keepTasks, and the oldest past
// maxTasksKept. taskMu is held.
func (m *manager) dropOldTasks(now time.Time) {
	var ended []*task
	for id, t := range m.tasks {
		if t.Ended == nil {
			continue
		}
		if now.Sub(*t.Ended) > keepTasks {
			delete(m.tasks, id)
			continue
		}
		ended = append(ended, t)
	}
	slices.SortFunc(ended, func(a, b *task) int { return b.Ended.Compare(*a.Ended) })
	for _, t := range ended[min(len(ended), maxTasksKept):] {
		delete(m.tasks, t.ID)
	}
}

// Tasks lists the running and recent tasks, newest first.
func (m *manager) Tasks() []Task {
	m.taskMu.Lock()
	defer m.taskMu.Unlock()
	m.dropOldTasks(time.Now())
	out := make([]Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		out = append(out, t.Task)
	}
	slices.SortFunc(out, func(a, b Task) int {
		if c := b.Started.Compare(a.Started); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *Service) serveTasks(c *call) error {
	return c.json(http.StatusOK, map[string]any{"tasks": s.Tasks()})
}

func (s *Service) serveTask(c *call) error {
	id := c.r.PathValue("id")
	for _, t := range s.Tasks() {
		if t.ID == id {
			return c.json(http.StatusOK, map[string]any{"task": t})
		}
	}
	return refuse(http.StatusNotFound, "task_unknown", "no such task (finished ones are kept for an hour)")
}

// serveVerify reads every blob of a snapshot, and marks the damaged ones as
// a scrub does.
func (s *Service) serveVerify(c *call) error {
	ref, err := s.row(c)
	if err != nil {
		return err
	}
	snap, src, err := s.open(c, ref)
	if err != nil {
		// If it is the manifest's blob, the lists should say so.
		c.st.RecheckBlob(c.ctx(), ref.tenant, ref.Manifest)
		return err
	}
	var total int64
	seen := map[string]bool{}
	for _, e := range snap.Manifest.Entries {
		for _, b := range e.Blobs {
			if !seen[b.Digest] {
				seen[b.Digest] = true
				total += b.Size
			}
		}
	}
	t, err := s.startTask(Task{Kind: TaskVerify, Tenant: ref.tenant, Job: ref.job, Tag: ref.Tag, TotalBytes: total}, src,
		func(ctx context.Context) (*restore.Result, error) {
			res, err := snap.Verify(ctx)
			if err != nil {
				return res, err
			}
			for _, p := range res.Problems {
				if _, err := c.st.RecheckBlob(ctx, ref.tenant, p.Blob); err != nil {
					return res, err
				}
			}
			return res, nil
		})
	if err != nil {
		return err
	}
	return c.json(http.StatusAccepted, map[string]any{"task": t})
}

// serveRestore restores a snapshot, or what is at one path in it, into a
// new folder on this machine.
func (s *Service) serveRestore(c *call) error {
	var req struct {
		To   string `json:"to"`
		Path string `json:"path"`
	}
	if err := c.decode(&req); err != nil {
		return err
	}
	ref, snap, src, err := s.find(c)
	if err != nil {
		return err
	}
	if snap, err = snap.Sub(req.Path); err != nil {
		return err
	}
	to, err := s.destination(req.To)
	if err != nil {
		return err
	}
	files, dirs, symlinks, bytes := count(snap)
	target := fmt.Sprintf("restore %q %q %q %q %q %q", ref.tenant, ref.job, ref.Tag, ref.Manifest, req.Path, to)
	ok, err := s.confirmed(c, target, fmt.Sprintf("This restores %s into the new folder %s.", ref, to),
		func(n ConfirmNeeded) any {
			return struct {
				ConfirmNeeded
				Snapshot SnapshotView `json:"snapshot"`
				To       string       `json:"to"`
				Path     string       `json:"path"`
				Files    int          `json:"files"`
				Dirs     int          `json:"dirs"`
				Symlinks int          `json:"symlinks"`
				Bytes    int64        `json:"bytes"`
			}{n, ref.SnapshotView, to, req.Path, files, dirs, symlinks, bytes}
		})
	if err != nil || !ok {
		return err
	}
	if err := makeDestination(to); err != nil {
		return err
	}
	t, err := s.startTask(Task{Kind: TaskRestore, Tenant: ref.tenant, Job: ref.job, Tag: ref.Tag, Path: req.Path, To: to, TotalBytes: bytes},
		src, func(ctx context.Context) (*restore.Result, error) { return snap.ToDir(ctx, to, restore.Options{}) })
	if err != nil {
		os.Remove(to) // the folder just made; it stays if anything is in it
		return err
	}
	return c.json(http.StatusAccepted, map[string]any{"task": t})
}

func badDestination(format string, a ...any) error {
	return refuse(http.StatusBadRequest, "destination_invalid", format, a...)
}

func destinationExists(p string) error {
	return refuse(http.StatusConflict, "destination_exists",
		"%s already exists: a restore goes into a new folder, so that nothing is overwritten", p)
}

// destination checks where a restore should go and returns it with the
// links in its parent resolved, so what the user confirms is where the
// files land. It must not exist, its parent must, and it must not be in
// ferrybox's own workspace.
func (s *Service) destination(to string) (string, error) {
	if rest, ok := strings.CutPrefix(to, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		to = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(to) || strings.ContainsRune(to, 0) {
		return "", badDestination("give the full path of a new folder, such as ~/Downloads/restored")
	}
	to = filepath.Clean(to)
	if filepath.Dir(to) == to {
		return "", destinationExists(to)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(to))
	if err != nil {
		return "", badDestination("the folder %s cannot be used: %v", filepath.Dir(to), errors.Unwrap(err))
	}
	if fi, err := os.Stat(parent); err != nil || !fi.IsDir() {
		return "", badDestination("%s is not a folder", parent)
	}
	ws, err := os.Stat(s.workspace)
	if err != nil {
		return "", err
	}
	for d := parent; ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil && os.SameFile(fi, ws) {
			return "", badDestination("%s is inside ferrybox's own workspace", to)
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	to = filepath.Join(parent, filepath.Base(to))
	if _, err := os.Lstat(to); err == nil {
		return "", destinationExists(to)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", badDestination("%v", err)
	}
	return to, nil
}

// makeDestination makes the restore's folder. Mkdir fails on anything that
// is there, a symlink included, so the folder is always a new one.
func makeDestination(to string) error {
	err := os.Mkdir(to, 0o700)
	switch {
	case errors.Is(err, fs.ErrExist):
		return destinationExists(to)
	case err != nil:
		return badDestination("%v", err)
	}
	return nil
}

var _ activity.Source = (*Service)(nil)

// activityKinds maps a task's kind to its activity kind.
var activityKinds = map[string]string{TaskRestore: activity.KindSyncRestore, TaskVerify: activity.KindSyncVerify}

// activityStates maps a task's state to its activity state.
var activityStates = map[string]activity.State{TaskRunning: activity.Running, TaskDone: activity.Done,
	TaskFailed: activity.Failed, TaskCancelled: activity.Stopped}

// Activity implements activity.Source: the restores and verifies.
func (s *Service) Activity() []activity.Item {
	var out []activity.Item
	for _, t := range s.Tasks() {
		kind := activityKinds[t.Kind]
		it := activity.Item{ID: kind + ":" + t.ID, Kind: kind, Ref: t.ID, State: activityStates[t.State],
			Started: t.Started, Updated: t.Started, Link: taskLink(t)}
		if t.Kind == TaskRestore {
			it.Title = "Restore " + taskSnapshot(t)
		} else {
			it.Title = "Verify " + taskSnapshot(t)
		}
		if t.Ended != nil {
			it.Updated = *t.Ended
		}
		switch t.State {
		case TaskRunning:
			it.Actions = []string{activity.Cancel}
			if t.TotalBytes > 0 {
				it.Detail = fmt.Sprintf("%d %%", min(100, t.DoneBytes*100/t.TotalBytes))
			}
		case TaskFailed:
			it.Detail = t.Error
		case TaskDone:
			if t.Kind == TaskRestore {
				it.Detail = fmt.Sprintf("%d files in %s", t.Result.Files, t.To)
			} else {
				it.Detail = fmt.Sprintf("%d files are intact", t.Result.Files)
			}
		case TaskCancelled:
			if t.To != "" {
				it.Detail = "What was restored before is in " + t.To
			}
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source: Cancel stops a running task.
func (s *Service) Act(_ context.Context, id, action string) error {
	s.taskMu.Lock()
	defer s.taskMu.Unlock()
	for _, t := range s.tasks {
		if activityKinds[t.Kind]+":"+t.ID != id {
			continue
		}
		if action != activity.Cancel || t.State != TaskRunning {
			return fmt.Errorf("%w: %s", activity.ErrAction, action)
		}
		t.cancel()
		return nil
	}
	return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
}
