package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
)

const colimaJobs = 10 // that ended, so that how can be read

// Colima is the daemon service that starts, stops and restarts the virtual
// machine that Docker runs in on a Mac, and changes its settings. It does so
// only when asked. docs: how a job goes is in colima_job.go, who starts Colima
// in colima_starter.go.
type Colima struct {
	Engine *Service
	// Control keeps other work away while a job goes on (turns).
	Control *Control
	Notify  notify.Poster
	Now     func() time.Time

	dir    string // of its files, in the workspace
	wait   colimaWait
	log    *slog.Logger
	ctx    context.Context // ends when the daemon stops
	stop   context.CancelFunc
	wg     sync.WaitGroup
	tokens confirm.Tokens
	saving sync.Mutex // one record is written after the other

	mu      sync.Mutex
	stopped bool
	limits  ColimaLimits
	version struct{ of, is string }
	plans   []colimaPlan             // what a token was given for, oldest first
	jobs    []*colimaRecord          // oldest first
	last    map[string]*colimaRecord // the last of each machine
	left    []func()                 // to do at the start: jobs that were cut off
}

var (
	_ daemon.Service  = (*Colima)(nil)
	_ daemon.Router   = (*Colima)(nil)
	_ activity.Source = (*Colima)(nil)
)

// colimaPlan is what somebody was asked about.
type colimaPlan struct {
	token      string
	containers []ColimaContainer
	to         *ColimaSettings
}

// colimaFirst reads what the last ferrybox left, before alerts and rules see
// anything.
type colimaFirst struct{ x *Colima }

func (colimaFirst) Name() string { return "docker-colima-state" }

func (f colimaFirst) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	x := f.x
	x.log = h.Logger().With("service", x.Name())
	x.dir = filepath.Join(h.Workspace().Dir, "docker", "colima")
	if x.wait == (colimaWait{}) {
		x.wait = colimaWaits
	}
	x.ctx, x.stop = context.WithCancel(context.WithoutCancel(ctx))
	x.last = map[string]*colimaRecord{}
	files, _ := filepath.Glob(filepath.Join(x.dir, "*.json"))
	var cutOff []*colimaRecord
	for _, file := range files {
		r, err := readRecord(file)
		if err != nil {
			x.log.Error("docker: the state of the last Colima job cannot be read", "file", file, "err", err)
			continue
		}
		x.last[r.machine] = r
		x.jobs = append(x.jobs, r)
		if !r.over() {
			cutOff = append(cutOff, r)
		}
	}
	if len(cutOff) == 0 {
		return nil, nil
	}
	leave, err := x.Control.turns.goAlone("the last job of Colima was cut off, and ferrybox looks what came of it", x.now)
	if err != nil {
		return nil, err // there is nothing yet that could be in the way
	}
	x.left = append(x.left, func() {
		defer leave()
		for _, r := range cutOff {
			x.recover(r)
		}
	})
	return nil, nil
}

// Name implements daemon.Service.
func (x *Colima) Name() string { return "docker-colima" }

func (x *Colima) now() time.Time {
	if x.Now != nil {
		return x.Now()
	}
	return time.Now()
}

func (x *Colima) sys() *system { return x.Engine.sys }

// Start implements daemon.Service, after colimaFirst.
func (x *Colima) Start(context.Context, daemon.Host) (func(context.Context) error, error) {
	for _, do := range x.left {
		x.wg.Go(do)
	}
	x.left = nil
	return func(ctx context.Context) error {
		x.mu.Lock()
		x.stopped = true
		x.mu.Unlock()
		// Colima itself goes on with what it does. The next start of ferrybox
		// finds the job in its file.
		x.stop()
		done := make(chan struct{})
		go func() { x.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("docker: %w", ctx.Err())
		}
	}, nil
}

// profiles are the machines that Docker can run in.
func (x *Colima) profiles() []place {
	var out []place
	for _, home := range x.sys().colimaHomes() {
		for _, p := range colimaPlaces(home) {
			if !slices.ContainsFunc(out, func(o place) bool { return o.profile == p.profile }) {
				out = append(out, p)
			}
		}
	}
	return out
}

// supported says why nothing can be done here, "" when it can.
func (x *Colima) supported() string {
	s := x.sys()
	switch {
	case s.contained():
		return "ferrybox runs in a container, and cannot start or stop Colima from there."
	case s.goos != "darwin":
		return "ferrybox can start and stop Colima only on a Mac. Use the colima command here."
	case s.colimaProgram() == "":
		return "ferrybox did not find the colima program. Install it with `brew install colima`."
	}
	return ""
}

func (x *Colima) place(profile string) (place, error) {
	if why := x.supported(); why != "" {
		return place{}, ctlRefuse(http.StatusConflict, "not_supported", "%s", why)
	}
	all := x.profiles()
	at := slices.IndexFunc(all, func(p place) bool { return p.profile == profile })
	if at < 0 {
		return place{}, ctlRefuse(http.StatusNotFound, "not_found", "Colima has no profile %q with Docker in it. A new one is made with the colima command.", short60(profile))
	}
	return all[at], nil
}

// ColimaStarter is the job that starts a machine.
type ColimaStarter struct {
	// Own: it is ferrybox's. Else it is the user's own job, which ferrybox
	// asks launchd to run and never changes.
	Own   bool   `json:"own"`
	Label string `json:"label"`
	File  string `json:"file,omitempty"`
}

// ColimaProfile is one virtual machine.
type ColimaProfile struct {
	Name    string     `json:"name"`
	Running bool       `json:"running"`
	Since   *time.Time `json:"since,omitempty"`
	// File is Colima's settings file, and Settings what it says. SettingsWhy
	// says why they cannot be changed here.
	File        string          `json:"file"`
	Settings    *ColimaSettings `json:"settings"`
	SettingsWhy string          `json:"settings_why,omitempty"`
	// InUse is what the machine was last started with. Pending: it runs with
	// other settings than the file has.
	InUse   *ColimaSettings `json:"in_use"`
	Pending bool            `json:"pending"`
	Starter ColimaStarter   `json:"starter"`
	// Kept says why it cannot be stopped here: a job starts it again.
	Kept string `json:"kept,omitempty"`
	// Missing are the containers that ran before ferrybox stopped the machine,
	// and do not run now. Start starts them.
	Missing []string   `json:"missing"`
	Job     *ColimaJob `json:"job"`
	// Open: that job did not go well, and it is not settled since. The user
	// can also put it away.
	Open bool `json:"open"`
}

// ColimaList is the body of GET /v1/docker/colima.
type ColimaList struct {
	Supported bool            `json:"supported"`
	Why       string          `json:"why,omitempty"`
	Version   string          `json:"version,omitempty"`
	Limits    ColimaLimits    `json:"limits"`
	Profiles  []ColimaProfile `json:"profiles"`
}

// ColimaRequest is the body of a start, stop or restart.
type ColimaRequest struct {
	// Settings are saved first. A field that is not there stays as it is.
	Settings *ColimaSettings `json:"settings,omitempty"`
}

// ConfirmColima is the 409 body of a stop or restart that was not confirmed
// yet. Confirm is good for exactly this.
type ConfirmColima struct {
	Error      string            `json:"error"`
	Code       string            `json:"code"` // confirm_needed
	Confirm    string            `json:"confirm"`
	Expires    time.Time         `json:"expires"`
	Profile    string            `json:"profile"`
	Action     string            `json:"action"`
	Containers []ColimaContainer `json:"containers"`
	From       *ColimaSettings   `json:"from,omitempty"`
	To         *ColimaSettings   `json:"to,omitempty"`
}

func (x *Colima) list(ctx context.Context) ColimaList {
	out := ColimaList{Why: x.supported(), Profiles: []ColimaProfile{}}
	if out.Why != "" {
		return out
	}
	out.Supported, out.Limits, out.Version = true, x.colimaLimits(ctx), x.programVersion(ctx)
	for _, p := range x.profiles() {
		out.Profiles = append(out.Profiles, x.profile(ctx, p))
	}
	return out
}

func (x *Colima) profile(ctx context.Context, p place) ColimaProfile {
	s := x.sys()
	c := ColimaProfile{Name: p.profile, File: p.config(), Missing: []string{}}
	up, since, _ := s.vmUp(ctx, p)
	if c.Running = up; up {
		since = since.UTC()
		c.Since = &since
	}
	jobs := s.loginJobs(ctx, p)
	have, err := readColima(p.config())
	if err == nil {
		c.Settings = &have
		err = fixedBy(jobs, ColimaSettings{1, 1, 1})
	} else {
		err = badFile(p, err)
	}
	if err != nil {
		c.SettingsWhy = err.Error()
	}
	if used, err := readColima(p.running()); err == nil {
		c.InUse = &used
		c.Pending = up && c.Settings != nil && used != have
	}
	st := x.starterFor(p, jobs)
	c.Starter = ColimaStarter{Own: st.own, Label: st.label}
	if !st.own {
		c.Starter.File = st.file
	}
	if j := keptBy(jobs); j != nil {
		c.Kept = keptText(j)
	}
	r := x.settled(ctx, p, up, since)
	x.mu.Lock()
	defer x.mu.Unlock()
	if r != nil {
		j := r.view()
		c.Job = &j
		if r.over() {
			c.Missing = r.names(r.missing())
			c.Open = r.open(up, since)
		}
	}
	return c
}

// settled is the last job of p. What is missing after it is looked up anew:
// the user can have started some since.
func (x *Colima) settled(ctx context.Context, p place, up bool, since time.Time) *colimaRecord {
	x.mu.Lock()
	r := x.last[filepath.Base(p.lima)]
	var ended time.Time
	look := r != nil && r.over() && len(r.missing()) > 0
	if look {
		ended = *r.Ended
	}
	x.mu.Unlock()
	if !look || !up {
		return r
	}
	if r.Action == ColimaStop && r.State == ColimaDone && since.After(ended) {
		// Someone started it without ferrybox: what runs now is their choice.
		_ = x.change(r, func() { r.Forgotten = true })
		return r
	}
	cl := NewClient(p.socket)
	defer cl.Close()
	if answers(ctx, p.socket) == nil {
		x.lookAll(r, cl)
	}
	return r
}

func (x *Colima) programVersion(ctx context.Context) string {
	s := x.sys()
	file := s.colimaProgram()
	real, err := filepath.EvalSymlinks(file) // Homebrew's has the version in its path
	st, err2 := os.Stat(file)
	if err != nil || err2 != nil {
		return ""
	}
	of := real + " " + st.ModTime().String()
	x.mu.Lock()
	have := x.version
	x.mu.Unlock()
	if have.of == of {
		return have.is
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := s.run(ctx, file, "version")
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(out)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "colima version "); ok {
			have.of, have.is = of, cut(v, 40)
		}
	}
	x.mu.Lock()
	x.version = have
	x.mu.Unlock()
	return have.is
}

func keptText(j *loginJob) string {
	how := "`launchctl bootout` it first"
	if name, ok := strings.CutPrefix(j.label, "homebrew.mxcl."); ok {
		how = "use `brew services stop " + name + "`"
	}
	return "The job " + j.label + " starts Colima again whenever it ends. To stop it, " + how + "."
}

// fixedBy refuses settings that a job at login would set back. In to, those
// that change are not 0.
func fixedBy(jobs []loginJob, to ColimaSettings) error {
	for _, j := range jobs {
		for what, set := range map[string]bool{"processors": to.CPUs != 0, "memory": to.Memory != 0, "disk": to.Disk != 0} {
			if set && slices.Contains(j.fixed, what) {
				return ctlRefuse(http.StatusConflict, "fixed_by_job", "Your job %s starts Colima with its own %s, so a change here would not last. Change it in %s.", j.label, strings.Join(j.fixed, " and "), j.file)
			}
		}
	}
	return nil
}

// newSettings are the settings of p with what is asked for.
func (x *Colima) newSettings(ctx context.Context, p place, q ColimaSettings) (from, to ColimaSettings, err error) {
	from, err = readColima(p.config())
	if err != nil {
		return from, to, badFile(p, err)
	}
	used, _ := readColima(p.running())
	if to, err = x.colimaLimits(ctx).change(q, from, used); err != nil {
		return from, to, err
	}
	diff := ColimaSettings{}
	if to.CPUs != from.CPUs {
		diff.CPUs = 1
	}
	if to.Memory != from.Memory {
		diff.Memory = 1
	}
	if to.Disk != from.Disk {
		diff.Disk = 1
	}
	return from, to, fixedBy(x.sys().loginJobs(ctx, p), diff)
}

// colimaTarget names an action with its settings, for a token.
func colimaTarget(p place, action string, q *ColimaSettings) string {
	b, _ := json.Marshal(q)
	return fmt.Sprintf("colima %q %q %s", p.lima, action, b)
}

// ready says whether p can be stopped now.
func (x *Colima) ready(ctx context.Context, p place, action string) error {
	if up, _, _ := x.sys().vmUp(ctx, p); !up {
		if action == ColimaStop {
			return ctlRefuse(http.StatusConflict, "not_needed", "Colima is off already.")
		}
		return ctlRefuse(http.StatusConflict, "not_running", "Colima is off. Start it instead.")
	}
	if j := keptBy(x.sys().loginJobs(ctx, p)); j != nil {
		return ctlRefuse(http.StatusConflict, "kept_by_job", "%s", keptText(j))
	}
	return nil
}

func (x *Colima) running(ctx context.Context, p place) ([]ColimaContainer, error) {
	list, err := x.sys().colimaRunning(ctx, p)
	if err != nil {
		return nil, ctlRefuse(http.StatusConflict, "not_listed", "ferrybox could not see which containers run, so it stops nothing: %s.", x.Control.words(err.Error()))
	}
	return list, nil
}

// ask answers a stop or restart without a token: what stops, and the token
// for it. It changes nothing.
func (x *Colima) ask(ctx context.Context, p place, action string, q *ColimaSettings) (*ConfirmColima, error) {
	if err := x.ready(ctx, p, action); err != nil {
		return nil, err
	}
	out := &ConfirmColima{Code: "confirm_needed", Profile: p.profile, Action: action}
	if q != nil {
		from, to, err := x.newSettings(ctx, p, *q)
		if err != nil {
			return nil, err
		}
		if from != to {
			out.From, out.To = &from, &to
		}
	}
	list, err := x.running(ctx, p)
	if err != nil {
		return nil, err
	}
	out.Containers = list
	what := "No container runs now."
	if n := len(list); n > 0 {
		what = "This stops " + countText(n, "container") + "."
	}
	out.Error = what + " Send the same again with ?confirm=<token>."
	out.Confirm, out.Expires = x.tokens.Issue(x.now(), colimaTarget(p, action, q))
	x.mu.Lock()
	defer x.mu.Unlock()
	x.plans = append(x.plans, colimaPlan{out.Confirm, list, out.To})
	if n := len(x.plans) - confirm.Max; n > 0 {
		x.plans = slices.Delete(x.plans, 0, n)
	}
	return out, nil
}

var errColimaChanged = ctlRefuse(http.StatusConflict, "changed", "Something changed since you were asked: another container runs now. Nothing was stopped. Look again.")

// confirmed takes a token and begins what it was given for.
func (x *Colima) confirmed(ctx context.Context, p place, action string, q *ColimaSettings, token, by string) (ColimaJob, error) {
	ok, err := x.tokens.Take(x.now(), token, colimaTarget(p, action, q))
	x.mu.Lock()
	at := slices.IndexFunc(x.plans, func(p colimaPlan) bool { return p.token == token })
	var plan colimaPlan
	if at >= 0 {
		plan = x.plans[at]
		x.plans = slices.Delete(x.plans, at, at+1)
	}
	x.mu.Unlock()
	if err != nil || !ok || at < 0 {
		return ColimaJob{}, confirm.ErrStale
	}
	return x.begin(p, action, func() (*colimaRecord, error) {
		// From here on nothing of ferrybox's starts a container.
		if err := x.ready(ctx, p, action); err != nil {
			return nil, err
		}
		list, err := x.running(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, c := range list {
			if !slices.ContainsFunc(plan.containers, func(o ColimaContainer) bool { return o.ID == c.ID && o.Name == c.Name && o.Back == c.Back }) {
				return nil, errColimaChanged
			}
		}
		steps := []string{StepLook}
		var from, to *ColimaSettings
		if plan.to != nil {
			f, t, err := x.newSettings(ctx, p, *q)
			if err != nil {
				return nil, err
			}
			if t != *plan.to {
				return nil, ctlRefuse(http.StatusConflict, "changed", "The settings of Colima changed since you were asked. Nothing was stopped. Look again.")
			}
			from, to, steps = &f, &t, append(steps, StepSave)
		}
		steps = append(steps, StepStop)
		if action == ColimaRestart {
			steps = append(steps, StepStart, StepContainers, StepCheck)
		}
		r := x.newJob(p, action, by, steps, list)
		r.From, r.To, r.Steps[0].State = from, to, stepDone
		return r, nil
	})
}

// start starts a machine that is off, and the containers that ran when
// ferrybox stopped it. On one that runs, it starts what is missing.
func (x *Colima) start(ctx context.Context, p place, q *ColimaSettings, by string) (ColimaJob, error) {
	return x.begin(p, ColimaStart, func() (*colimaRecord, error) {
		up, since, _ := x.sys().vmUp(ctx, p)
		var missing []ColimaContainer
		if last := x.settled(ctx, p, up, since); last != nil {
			x.mu.Lock()
			for _, i := range last.missing() {
				missing = append(missing, last.Containers[i].ColimaContainer)
			}
			x.mu.Unlock()
		}
		steps := []string{}
		var from, to *ColimaSettings
		switch {
		case up && q != nil:
			return nil, ctlRefuse(http.StatusConflict, "running", "Colima runs. New settings need a restart.")
		case up && len(missing) == 0:
			return nil, ctlRefuse(http.StatusConflict, "not_needed", "Colima runs already.")
		case q != nil:
			f, t, err := x.newSettings(ctx, p, *q)
			if err != nil {
				return nil, err
			}
			if f != t {
				from, to, steps = &f, &t, append(steps, StepSave)
			}
		}
		if !up {
			steps = append(steps, StepStart)
		}
		r := x.newJob(p, ColimaStart, by, append(steps, StepContainers, StepCheck), missing)
		r.From, r.To, r.Stopping = from, to, len(missing) > 0
		for i := range r.Containers {
			r.Containers[i].State = BoxStopped
		}
		return r, nil
	})
}

// begin has a job done, with nothing beside it. make makes its record once
// nothing else goes on.
func (x *Colima) begin(p place, action string, makeOne func() (*colimaRecord, error)) (ColimaJob, error) {
	words := (&ColimaJob{Profile: p.profile, Action: action}).going()
	leave, err := x.Control.turns.goAlone(words, x.now)
	if err != nil {
		return ColimaJob{}, err
	}
	r, err := makeOne()
	if err == nil {
		// Before anything stops, it is on the disk what runs.
		if e := x.save(r); e != nil {
			err = ctlRefuse(http.StatusInternalServerError, "not_saved", "Nothing was done: ferrybox could not write to its own folder: %v.", e)
		}
	}
	if err != nil {
		leave()
		return ColimaJob{}, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.stopped {
		leave()
		return ColimaJob{}, errStopping() // the next start says that nothing was stopped
	}
	x.last[r.machine] = r
	x.jobs = append(x.jobs, r)
	if n := len(x.jobs) - colimaJobs; n > 0 {
		x.jobs = slices.Delete(x.jobs, 0, n)
	}
	x.wg.Go(func() { x.work(r, p, leave) })
	return r.view(), nil
}

// ColimaSaved is the body of a change of settings that needs a restart to be
// in use.
type ColimaSaved struct {
	From   ColimaSettings `json:"from"`
	To     ColimaSettings `json:"to"`
	Backup string         `json:"backup,omitempty"`
	// Restart: the machine runs, and goes on with the old ones until then.
	Restart bool `json:"restart"`
}

// set only saves settings.
func (x *Colima) set(ctx context.Context, p place, q ColimaSettings, by string) (ColimaSaved, error) {
	leave, err := x.Control.turns.join("the settings of Colima are being saved")
	if err != nil {
		return ColimaSaved{}, err
	}
	defer leave()
	var out ColimaSaved
	if out.From, out.To, err = x.newSettings(ctx, p, q); err != nil {
		return out, err
	}
	if out.Backup, err = x.saveSettings(p, out.To); err != nil {
		var no *ctlError
		if !errors.As(err, &no) {
			err = ctlRefuse(http.StatusInternalServerError, "not_saved", "The settings of Colima could not be saved: %v.", err)
		}
		return out, err
	}
	up, _, _ := x.sys().vmUp(ctx, p)
	out.Restart = up
	if out.From != out.To {
		x.tellSaved(p, out, by)
	}
	return out, nil
}

// forget drops the list of what is missing, and what went wrong.
func (x *Colima) forget(p place) error {
	x.mu.Lock()
	r := x.last[filepath.Base(p.lima)]
	going := r != nil && !r.over()
	x.mu.Unlock()
	switch {
	case going:
		return ctlRefuse(http.StatusConflict, "busy", "This still goes on. Wait until it is done.")
	case r == nil:
		return nil
	}
	return x.change(r, func() { r.Forgotten = true })
}

func (x *Colima) job(id string) (ColimaJob, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, list := range [][]*colimaRecord{x.jobs, slices.Collect(maps.Values(x.last))} {
		for _, r := range list {
			if r.ID == id {
				return r.view(), nil
			}
		}
	}
	return ColimaJob{}, ctlRefuse(http.StatusNotFound, "not_found", "ferrybox does not know this job of Colima.")
}

// Routes implements daemon.Router: on the socket and, behind the dashboard's
// session, on HTTP.
//
//	GET    /v1/docker/colima                      ColimaList
//	POST   /v1/docker/colima/{profile}/start      ColimaRequest: 202 with a ColimaJob
//	POST   /v1/docker/colima/{profile}/stop       409 with a ConfirmColima, then with
//	POST   /v1/docker/colima/{profile}/restart    ?confirm=<token> 202 with a ColimaJob
//	PUT    /v1/docker/colima/{profile}/settings   ColimaSettings: ColimaSaved
//	DELETE /v1/docker/colima/{profile}/missing    forgets which containers are missing
//	GET    /v1/docker/colima/jobs/{id}            ColimaJob
//
// Errors are a Refusal, as those of Control.
func (x *Colima) Routes() []api.Route {
	on := func(pattern string, status int, h func(http.ResponseWriter, *http.Request) (any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := h(w, r)
			if err != nil {
				x.Control.answer(w, err)
				return
			}
			code := status
			if _, ask := body.(*ConfirmColima); ask {
				code = http.StatusConflict
			}
			api.WriteJSON(w, code, body)
		})}
	}
	out := []api.Route{
		on("GET /v1/docker/colima", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) { return x.list(r.Context()), nil }),
		on("GET /v1/docker/colima/jobs/{id}", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) { return x.job(r.PathValue("id")) }),
		on("PUT /v1/docker/colima/{profile}/settings", http.StatusOK, func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q ColimaSettings
			if err := readControl(w, r, &q); err != nil {
				return nil, err
			}
			p, err := x.place(r.PathValue("profile"))
			if err != nil {
				return nil, err
			}
			return x.set(r.Context(), p, q, asker(r))
		}),
		on("DELETE /v1/docker/colima/{profile}/missing", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			p, err := x.place(r.PathValue("profile"))
			if err != nil {
				return nil, err
			}
			return struct{}{}, x.forget(p)
		}),
	}
	for _, action := range []string{ColimaStart, ColimaStop, ColimaRestart} {
		out = append(out, on("POST /v1/docker/colima/{profile}/"+action, http.StatusAccepted, func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q ColimaRequest
			if err := readControl(w, r, &q); err != nil {
				return nil, err
			}
			p, err := x.place(r.PathValue("profile"))
			if err != nil {
				return nil, err
			}
			token := r.URL.Query().Get("confirm")
			switch {
			case action == ColimaStart:
				return x.start(r.Context(), p, q.Settings, asker(r))
			case action == ColimaStop && q.Settings != nil:
				return nil, ctlBad("A stop takes no settings.")
			case token != "":
				return x.confirmed(r.Context(), p, action, q.Settings, token, asker(r))
			}
			ask, err := x.ask(r.Context(), p, action, q.Settings)
			if err != nil {
				return nil, err
			}
			return ask, nil
		}))
	}
	return out
}
