package serversetup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Errors that say who is wrong.
var (
	ErrNotFound = errors.New("not found")
	errBad      = errors.New("bad request")
	errConflict = errors.New("not now")
	errTooMany  = errors.New("one at a time")
)

// Kinds of notify.Change: a look was made, a run began or ended, a step moved
// on. ChangeRuns goes with each of them, for whoever shows it all.
const (
	ChangeLook = "setup.look"
	ChangeRun  = "setup.run"
	ChangeStep = "setup.step"
	ChangeRuns = "setup.runs"
)

func (s *Service) changed(kind string) {
	if s.Changes != nil {
		s.Changes.Changed(notify.Change{Kind: kind})
		s.Changes.Changed(notify.Change{Kind: ChangeRuns})
	}
}

var randReader = rand.Reader

// lookTime is how long a look may take, with the user's answers.
const lookTime = 8 * time.Minute

// Service is the daemon service behind server setups.
type Service struct {
	// Plugins are the setup steps in the order they run; nil means those
	// that ferrybox comes with.
	Plugins []Plugin
	// OpenStore opens the secret store; nil means keys.OpenStore.
	OpenStore func(dir string) (store.Store, error)
	// Askpass holds ssh's questions for the user.
	Askpass *sshm.Askpass
	// Remote is how servers are reached (tests set SSH and Args).
	Remote keys.Remote
	// Paths is where the ssh configuration is (default: the user's home).
	Paths sshm.Paths
	// AgentSocket is the ferrybox agent that hosts are pointed at (default:
	// the workspace's).
	AgentSocket string
	Now         func() time.Time
	// History and Notify, when set, are told when a setup ends; Changes hears
	// of every look, run and step (the Change* kinds).
	History history.Recorder
	Notify  notify.Poster
	Changes notify.Changer

	catalog catalog
	m       *keys.Manager
	repo    *repo
	logs    logs
	log     *slog.Logger
	ctx     context.Context // ends when the daemon stops
	stop    context.CancelFunc
	wg      sync.WaitGroup
	config  sync.Mutex // one change to ferrybox's ssh config at a time

	mu     sync.Mutex
	works  map[string]*work // by run
	last   map[string]Run   // ended since the daemon started
	looks  map[string]bool  // hosts being looked at
	tokens confirm.Tokens

	// For tests: hook runs at the engine's points, hurry divides its pauses,
	// guardSeconds shortens the server's wait, maxLog the logs, and dial and
	// prove stand in for ssh.
	hook         func(point string) error
	hurry        int
	guardSeconds int
	maxLog       int64
	dial         func(ctx context.Context, w *work, proved bool) (server, error)
	prove        func(ctx context.Context, w *work) error
	enterHook    func(w *work) error // instead of the host entry's change
}

var (
	_ daemon.Service  = (*Service)(nil)
	_ daemon.Router   = (*Service)(nil)
	_ activity.Source = (*Service)(nil)
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "server-setup" }

// Start implements daemon.Service. It goes on with the setups that were
// running when ferrybox stopped a short while ago: their servers may be in
// the middle of a step.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	fail := func(err error) (func(context.Context) error, error) { return nil, fmt.Errorf("server setup: %w", err) }
	open := s.OpenStore
	if open == nil {
		open = keys.OpenStore
	}
	st, err := open(h.Workspace().Dir)
	if err != nil {
		return fail(err)
	}
	if s.m, err = keys.OpenManager(st, h.DB().DB); err != nil {
		return fail(err)
	}
	if s.Paths.Home == "" {
		if s.Paths.Home, err = os.UserHomeDir(); err != nil {
			return fail(err)
		}
	}
	if s.AgentSocket == "" {
		s.AgentSocket = h.Workspace().AgentSocketPath()
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.maxLog == 0 {
		s.maxLog = maxRunLog
	}
	if s.dial == nil {
		s.dial = s.dialSSH
	}
	if s.prove == nil {
		s.prove = s.proveSSH
	}
	if s.catalog = s.Plugins; s.catalog == nil {
		s.catalog = Builtin()
	}
	s.repo = &repo{db: h.DB().DB, now: s.Now, guard: s.guardTime()}
	s.logs = logs{filepath.Join(h.Workspace().Dir, "setup")}
	s.log = h.Logger().With("service", s.Name())
	s.works, s.last, s.looks = map[string]*work{}, map[string]Run{}, map[string]bool{}
	s.ctx, s.stop = context.WithCancel(context.WithoutCancel(ctx))
	running, err := s.repo.running(ctx)
	if err != nil {
		s.stop()
		return fail(err)
	}
	for _, run := range running {
		if err := s.attach(ctx, run); err != nil {
			s.stop()
			s.wg.Wait()
			return fail(err)
		}
	}
	return func(stopCtx context.Context) error {
		// A guarded step loses its ssh here: its server puts everything back.
		s.stop()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}, nil
}

// attach goes on with a run that a ferrybox before this one left, or says
// why not.
func (s *Service) attach(ctx context.Context, run Run) error {
	key, why := s.sameAsBefore(ctx, run)
	if why == "" && s.Now().Sub(run.heard) > restartedFor {
		why = "ferrybox was stopped for too long to go on by itself"
	}
	if why == "" {
		s.begin(run, key, false)
		return nil
	}
	t := s.Now().UTC()
	run.State, run.Ended, run.Error = RunInterrupted, &t, "ferrybox was stopped in the middle of it, and "+strings.TrimPrefix(why, "ferrybox was stopped ")
	if strings.HasPrefix(why, "ferrybox was stopped ") {
		run.Error = why + "; resume it, and ferrybox looks at how far the server got"
	}
	return s.repo.save(ctx, &run) // its step stays running, as it may be
}

// sameAsBefore says why a run cannot go on as the user said yes to it, "" if
// it can.
func (s *Service) sameAsBefore(ctx context.Context, run Run) (keys.Key, string) {
	b := run.basis
	for _, st := range b.Steps {
		if p, ok := s.catalog.get(st.ID); !ok || p.Hash != st.Hash || p.Version != st.Version {
			return keys.Key{}, fmt.Sprintf("the scripts of %s are not the ones you said yes to any more (ferrybox was updated); make a new plan", st.ID)
		}
	}
	if s.catalog.scriptsHash(b.Steps) != b.Scripts {
		return keys.Key{}, "ferrybox's scripts are not the ones you said yes to any more (it was updated); make a new plan"
	}
	if _, err := s.host(b.Host); err != nil {
		return keys.Key{}, b.Host + " is not in the ssh configuration any more"
	}
	if !run.entered { // from then on the entry is the run's own work
		w, err := s.way(ctx, b.Host)
		if err != nil {
			return keys.Key{}, cleanError(err)
		}
		if w.address != b.Address {
			return keys.Key{}, b.Host + " is another server in the ssh configuration now; make a new plan"
		}
	}
	if b.Key == "" {
		return keys.Key{}, ""
	}
	k, err := s.m.Resolve(b.Key)
	if err != nil {
		return keys.Key{}, "the key of this setup is gone from ferrybox; make a new plan"
	}
	if why := s.usable(k); why != "" {
		return keys.Key{}, why
	}
	return k, ""
}

// begin works on run in the background, on a copy: the caller's goes out in
// an answer meanwhile.
func (s *Service) begin(run Run, key keys.Key, resumed bool) {
	run.Steps = slices.Clone(run.Steps)
	for i := range run.Steps {
		run.Steps[i].Facts = maps.Clone(run.Steps[i].Facts)
	}
	w := &work{s: s, run: run, key: key, resumed: resumed, attached: !resumed && slices.ContainsFunc(run.Steps, func(st Step) bool { return st.State != StepWaiting }),
		hard: s.ctx, noted: map[string]bool{}, asks: map[*sshm.AskpassRun]bool{}}
	w.ctx, w.cancel = context.WithCancel(s.ctx)
	if run.cancel {
		w.cancel()
	}
	s.mu.Lock()
	s.works[run.ID] = w
	delete(s.last, run.ID)
	s.mu.Unlock()
	s.changed(ChangeRun)
	s.wg.Go(func() {
		defer w.cancel()
		w.all()
		s.mu.Lock()
		delete(s.works, run.ID)
		s.mu.Unlock()
	})
}

// host is a host of the ssh configuration.
func (s *Service) host(name string) (sshm.Host, error) {
	c, err := sshm.Load(s.Paths)
	if err != nil {
		return sshm.Host{}, err
	}
	h, ok := c.Host(name, sshm.LocalUser())
	if !ok || strings.HasPrefix(name, "-") {
		return sshm.Host{}, fmt.Errorf("%w: no host %q in the ssh configuration", ErrNotFound, cleanLine(name, 80))
	}
	return h, nil
}

// Look logs in to a host and reads what there is to know. It changes nothing.
func (s *Service) Look(ctx context.Context, host string) (Look, error) {
	if _, err := s.host(host); err != nil {
		return Look{}, err
	}
	w, err := s.way(ctx, host)
	if err != nil {
		return Look{}, err
	}
	if id, err := s.repo.active(ctx, host, w.address); err != nil {
		return Look{}, err
	} else if id != "" {
		return Look{}, fmt.Errorf("%w: a setup of this server is running", errConflict)
	}
	s.mu.Lock()
	if s.looks[host] || len(s.looks) >= 8 {
		s.mu.Unlock()
		return Look{}, fmt.Errorf("%w: ferrybox is looking already", errTooMany)
	}
	s.looks[host] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.looks, host)
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, lookTime)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	remote, _ := s.asking(s.remote(), host, "a look at the server")
	ses, err := openSession(ctx, remote, host)
	if err != nil {
		return Look{}, fmt.Errorf("ferrybox could not look at %s: %s", host, cleanError(err))
	}
	defer ses.Close()
	public := ""
	if k, ok := s.currentKey(w); ok {
		if pub, _, err := keys.ParsePublic([]byte(k.PublicKey)); err == nil {
			public = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
		}
	}
	l, err := s.catalog.probe(ctx, ses, public, s.Now())
	if err != nil {
		return Look{}, fmt.Errorf("ferrybox could not look at %s: %s", host, cleanError(err))
	}
	l.kept.Address = w.address
	if err := s.repo.saveLook(ctx, host, l); err != nil {
		return Look{}, err
	}
	s.changed(ChangeLook)
	return l, nil
}

// Of is a host's last look (nil: none, or the host leads somewhere else
// now) and its setups, newest first.
func (s *Service) Of(ctx context.Context, host string) (*Look, []Run, error) {
	if _, err := s.host(host); err != nil {
		return nil, nil, err
	}
	l, err := s.repo.look(ctx, host)
	if err != nil {
		return nil, nil, err
	}
	if l != nil {
		if w, err := s.way(ctx, host); err != nil || w.address != l.kept.Address {
			l = nil
		}
	}
	runs, err := s.repo.ofHost(ctx, host)
	return l, runs, err
}

// Ask is the answer to a start without a good token: what a start would do,
// and the token that allows exactly that, once.
type Ask struct {
	Error   string     `json:"error"`
	Code    string     `json:"code,omitempty"` // confirm_stale: the token sent was not good for this plan
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
	Plan    Plan       `json:"plan"`
}

func startTarget(p Plan) string {
	return fmt.Sprintf("server-setup %q %s %s", p.Host, p.Hash, p.basis.Scripts)
}

// Begin starts a setup. Without a token that is good for exactly the plan
// that req gives now, it starts nothing and returns an Ask.
func (s *Service) Begin(ctx context.Context, host string, req PlanRequest, token string) (Run, *Ask, error) {
	p, err := s.plan(ctx, host, req)
	if err != nil {
		return Run{}, nil, err
	}
	if len(p.Problems) > 0 {
		s.tokens.Take(s.Now(), token, "") // spent all the same
		return Run{}, &Ask{Error: "this setup cannot start: " + p.Problems[0], Plan: p}, nil
	}
	ok, err := s.tokens.Take(s.Now(), token, startTarget(p))
	if !ok {
		t, expires := s.tokens.Issue(s.Now(), startTarget(p))
		a := &Ask{Error: "read the plan and confirm it", Confirm: t, Expires: &expires, Plan: p}
		if err != nil {
			a.Error, a.Code = err.Error(), "confirm_stale"
		}
		return Run{}, a, nil
	}
	key := keys.Key{}
	if p.basis.Key != "" {
		if key, err = s.m.Resolve(p.basis.Key); err != nil {
			return Run{}, nil, err
		}
	}
	b := make([]byte, 6)
	rand.Read(b)
	now := s.Now().UTC()
	run := Run{ID: hex.EncodeToString(b), Host: host, GuardSeconds: p.GuardSeconds, State: RunRunning, Started: now, heard: now, After: p.After, basis: p.basis}
	for _, st := range p.Steps {
		run.Steps = append(run.Steps, Step{ID: st.ID, Name: st.Name, State: StepWaiting, Guarded: st.Guarded, Facts: map[string]string{}})
	}
	if err := s.running(); err != nil {
		return Run{}, nil, err
	}
	if err := s.repo.insert(ctx, run, p.Hash); err != nil {
		return Run{}, nil, err
	}
	s.log.Info("server setup begins", "run", run.ID, "host", host, "steps", len(run.Steps))
	s.begin(run, key, false)
	if old, err := s.repo.prune(ctx, host); err != nil {
		s.log.Warn("server setup: cannot forget old runs", "err", err)
	} else {
		for _, id := range old {
			s.logs.remove(id)
		}
	}
	return run, nil, nil
}

func (s *Service) running() error {
	if s.ctx.Err() != nil {
		return fmt.Errorf("%w: ferrybox is stopping", errConflict)
	}
	return nil
}

// Get is a run as it stands.
func (s *Service) Get(ctx context.Context, id string) (Run, error) {
	if !runPattern.MatchString(id) {
		return Run{}, ErrNotFound
	}
	return s.repo.get(ctx, id)
}

// Resume goes on with a run that ended early: the same plan with the same
// scripts, from the first step that is not done.
func (s *Service) Resume(ctx context.Context, id string) (Run, error) {
	run, err := s.Get(ctx, id)
	if err != nil {
		return Run{}, err
	}
	switch run.State {
	case RunRunning:
		return Run{}, fmt.Errorf("%w: this setup is running", errConflict)
	case RunDone:
		return Run{}, fmt.Errorf("%w: this setup is done", errConflict)
	}
	if newer, err := s.repo.newer(ctx, run); err != nil {
		return Run{}, err
	} else if newer {
		return Run{}, fmt.Errorf("%w: there is a newer setup of %s; resume that one, or make a new plan", errConflict, run.Host)
	}
	key, why := s.sameAsBefore(ctx, run)
	if why != "" {
		return Run{}, fmt.Errorf("%w: %s", errConflict, why)
	}
	if err := s.running(); err != nil {
		return Run{}, err
	}
	if err := s.repo.again(ctx, id); err != nil {
		return Run{}, err
	}
	if run, err = s.repo.get(ctx, id); err != nil {
		return Run{}, err
	}
	s.begin(run, key, true)
	return run, nil
}

// Cancel ends a run after the step it is in: a step that the server is at is
// never stopped halfway.
func (s *Service) Cancel(ctx context.Context, id string) (Run, error) {
	run, err := s.Get(ctx, id)
	if err != nil {
		return Run{}, err
	}
	s.mu.Lock()
	w := s.works[id]
	s.mu.Unlock()
	if run.State != RunRunning || w == nil {
		return Run{}, fmt.Errorf("%w: this setup is not running", errConflict)
	}
	if err := w.change(func(r *Run) { r.cancel, r.Stopping = true, true }); err != nil {
		return Run{}, err
	}
	w.cancel()
	return w.view(), nil
}

// Log is a part of a step's log from byte after on. done: there is no more to
// come.
func (s *Service) Log(ctx context.Context, id, step string, after int64) (text string, next int64, done bool, err error) {
	run, err := s.Get(ctx, id) // before the log: what a step wrote is there before its end is
	if err != nil {
		return "", 0, false, err
	}
	i := slices.IndexFunc(run.Steps, func(st Step) bool { return st.ID == step })
	if i < 0 {
		return "", 0, false, fmt.Errorf("%w: this setup has no step %q", ErrNotFound, cleanLine(step, 60))
	}
	if text, next, err = s.logs.read(id, step, after); err != nil {
		return "", 0, false, err
	}
	st := run.Steps[i].State
	ended := run.State != RunRunning || st != StepWaiting && st != StepRunning && st != StepUnknown
	return text, next, ended && next >= s.logs.size(id, step), nil
}

func pageOf(run Run) string {
	return "/ssh/hosts/" + url.PathEscape(run.Host) + "/setup?run=" + run.ID
}

// ended tells the rest of ferrybox how a run ended.
func (s *Service) ended(run Run) {
	s.mu.Lock()
	s.last[run.ID] = run
	for id, r := range s.last {
		if r.Ended == nil || s.Now().Sub(*r.Ended) > time.Hour {
			delete(s.last, id)
		}
	}
	s.mu.Unlock()
	done := 0
	for _, st := range run.Steps {
		if st.over() {
			done++
		}
	}
	line := history.Event{Kind: history.Change, Object: run.Host, Detail: fmt.Sprintf("%d of %d steps done", done, len(run.Steps)), Link: pageOf(run)}
	note := notify.Event{Kind: notify.SetupFailed, Severity: notify.Error, Body: run.Error, Link: pageOf(run), Key: "server-setup:" + run.Host}
	switch run.State {
	case RunDone:
		line.Result, line.Text = history.OK, "Server set up"
		note.Kind, note.Severity, note.Title, note.Body = notify.SetupDone, notify.Success, run.Host+" is set up", line.Detail
		if len(run.Steps) > 0 && slices.ContainsFunc(run.Steps, func(st Step) bool { return st.Facts["login_url"] != "" }) {
			note.Body += ". One step waits for you to log in"
		}
	case RunCancelled:
		line.Result, line.Text = history.Info, "Server setup cancelled"
		note.Kind = ""
	case RunUnknown:
		line.Result, line.Text = history.Failed, "Server setup ended in an unknown state"
		note.Title = "The setup of " + run.Host + " needs a look"
	case RunInterrupted:
		line.Result, line.Text = history.Failed, "Server setup interrupted"
		note.Title = "The setup of " + run.Host + " was interrupted"
	default:
		line.Result, line.Text = history.Failed, "Server setup failed"
		note.Title = "The setup of " + run.Host + " failed"
	}
	if s.History != nil {
		s.History.Record(line)
	}
	if s.Notify != nil && note.Kind != "" {
		if err := s.Notify.Post(context.WithoutCancel(s.ctx), note); err != nil {
			s.log.Warn("server setup: cannot notify", "err", err)
		}
	}
}

const activityID = "server-setup:"

// Activity implements activity.Source.
func (s *Service) Activity() []activity.Item {
	s.mu.Lock()
	works := make([]*work, 0, len(s.works))
	for _, w := range s.works {
		works = append(works, w)
	}
	var items []activity.Item
	for _, r := range s.last {
		if s.works[r.ID] == nil {
			items = append(items, itemOf(r, false))
		}
	}
	s.mu.Unlock()
	for _, w := range works {
		w.mu.Lock()
		waits := false
		for ask := range w.asks {
			waits = waits || ask.Waiting()
		}
		w.mu.Unlock()
		items = append(items, itemOf(w.view(), waits))
	}
	return items
}

func itemOf(r Run, waits bool) activity.Item {
	it := activity.Item{ID: activityID + r.ID, Kind: activity.KindServerSetup, Ref: r.Host, Title: "Setting up " + r.Host,
		Started: r.Started, Updated: r.heard, Link: pageOf(r), Actions: []string{}, State: activity.Running}
	if r.Ended != nil && r.State != RunRunning {
		it.Updated = *r.Ended
	}
	for i, st := range r.Steps {
		if r.State == RunRunning && !st.over() {
			it.Detail = fmt.Sprintf("%s (%d of %d)", st.Name, i+1, len(r.Steps))
			break
		}
	}
	switch r.State {
	case RunRunning:
		if waits {
			it.State, it.Detail = activity.Waiting, "ssh has a question for you"
		}
		if r.Stopping {
			it.Detail = "ends after this step: " + it.Detail
		} else {
			it.Actions = []string{activity.Cancel}
		}
	case RunDone:
		it.State, it.Title = activity.Done, r.Host+" is set up"
	case RunCancelled:
		it.State = activity.Stopped
	default:
		it.State, it.Detail = activity.Failed, cleanLine(r.Error, 200)
	}
	return it
}

// Act implements activity.Source.
func (s *Service) Act(ctx context.Context, id, action string) error {
	run, ok := strings.CutPrefix(id, activityID)
	if !ok {
		return activity.ErrUnknown
	}
	if action != activity.Cancel {
		return activity.ErrAction
	}
	_, err := s.Cancel(ctx, run)
	switch {
	case errors.Is(err, ErrNotFound):
		return activity.ErrUnknown
	case errors.Is(err, errConflict):
		return activity.ErrAction
	}
	return err
}
