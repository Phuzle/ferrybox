package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// What can be done to a virtual machine.
const (
	ColimaStart   = "start"
	ColimaStop    = "stop"
	ColimaRestart = "restart"
)

// Steps of a ColimaJob.
const (
	StepLook       = "looking"
	StepSave       = "saving"
	StepStop       = "stopping"
	StepStart      = "starting"
	StepContainers = "containers"
	StepCheck      = "checking"
)

// States of a ColimaJob.
const (
	ColimaRunning     = "running"
	ColimaDone        = "done"
	ColimaTrouble     = "trouble"     // the machine is as it should be, but something is missing: see error
	ColimaFailed      = "failed"      // it could not go on: see error
	ColimaInterrupted = "interrupted" // ferrybox ended in the middle: see error
)

// States of a step and of a container.
const (
	stepWaiting = "waiting"
	stepRunning = "running"
	stepDone    = "done"
	stepFailed  = "failed"

	BoxRuns     = "runs"
	BoxStopped  = "stopped"
	BoxStarting = "starting"
	BoxFailed   = "failed"
	BoxGone     = "gone"
)

// ColimaStep is one step of a job.
type ColimaStep struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// ColimaJobContainer is a container that ran before, and how it is now.
type ColimaJobContainer struct {
	ColimaContainer
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
}

// ColimaJob is the body of GET /v1/docker/colima/jobs/{id}.
type ColimaJob struct {
	ID         string               `json:"id"`
	Profile    string               `json:"profile"`
	Action     string               `json:"action"`
	State      string               `json:"state"`
	Steps      []ColimaStep         `json:"steps"`
	Containers []ColimaJobContainer `json:"containers"`
	// From and To are the settings, when they change.
	From *ColimaSettings `json:"from,omitempty"`
	To   *ColimaSettings `json:"to,omitempty"`
	// Backup is the file with the settings of before.
	Backup  string     `json:"backup,omitempty"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended"`
	Error   string     `json:"error,omitempty"`
}

// colimaRecord is a job as it is on the disk. It is written before anything
// stops, so that a ferrybox that starts later knows what ran.
type colimaRecord struct {
	ColimaJob
	By string `json:"by"`
	// Stopping: `colima stop` was asked for, so that something can be off.
	Stopping bool `json:"stopping"`
	// PID is of `colima stop`, and Label the job that starts Colima.
	PID   int    `json:"pid,omitempty"`
	Label string `json:"label,omitempty"`
	// Forgotten: the user does not want to hear of what is missing any more.
	Forgotten bool `json:"forgotten,omitempty"`
	machine   string
}

// colimaWait is how long things may take. Tests make it short.
type colimaWait struct {
	poll        time.Duration // between two looks
	settle      time.Duration // between the end of the machine and its start
	stop, start time.Duration
	docker      time.Duration // for Docker to answer once the machine runs
	back        time.Duration // for Docker to start its containers by itself
	healthy     time.Duration // for a container that others need
	stays       time.Duration // before it is looked whether containers still run
	left        time.Duration // for what a ferrybox that ended left running
}

var colimaWaits = colimaWait{poll: 500 * time.Millisecond, settle: 3 * time.Second, stop: 6 * time.Minute, start: 10 * time.Minute,
	docker: time.Minute, back: 30 * time.Second, healthy: time.Minute, stays: 3 * time.Second, left: 5 * time.Minute}

// view is a copy that does not change any more. Callers hold mu.
func (r *colimaRecord) view() ColimaJob {
	out := r.ColimaJob
	out.Steps, out.Containers = slices.Clone(r.Steps), slices.Clone(r.Containers)
	return out
}

func (r *colimaRecord) over() bool { return r.Ended != nil }

// missing are the containers that ran and do not any more, but for those that
// Docker removed. Callers hold mu.
func (r *colimaRecord) missing() []int {
	var out []int
	if r.Forgotten || !r.Stopping {
		return nil
	}
	for i, c := range r.Containers {
		if c.State != BoxRuns && c.State != BoxGone && c.Back != BackGone {
			out = append(out, i)
		}
	}
	return out
}

// open says whether a job that ended still needs a look: it did not go well,
// and the machine, which is up since then, is not as it was to be. Callers
// hold mu.
func (r *colimaRecord) open(up bool, since time.Time) bool {
	switch {
	case r.Forgotten || r.State == ColimaDone:
		return false
	case len(r.missing()) > 0:
		return true
	case !up:
		return r.Action != ColimaStop
	case r.State == ColimaTrouble && r.To == nil:
		return false // all of them run by now
	}
	return !since.After(*r.Ended)
}

func (r *colimaRecord) names(at []int) []string {
	out := []string{}
	for _, i := range at {
		out = append(out, r.Containers[i].Name)
	}
	slices.Sort(out)
	return out
}

// what is the job in words: "Colima", with its profile.
func (j *ColimaJob) object() string {
	if j.Profile == defaultProfile {
		return "Colima"
	}
	return "Colima (" + j.Profile + ")"
}

func (j *ColimaJob) going() string {
	return j.object() + " is being " + map[string]string{ColimaStart: "started", ColimaStop: "stopped", ColimaRestart: "restarted"}[j.Action]
}

// newJob makes a record. containers are those that run now.
func (x *Colima) newJob(p place, action, by string, steps []string, containers []ColimaContainer) *colimaRecord {
	id := make([]byte, 8)
	rand.Read(id)
	r := &colimaRecord{By: by, machine: filepath.Base(p.lima), ColimaJob: ColimaJob{ID: hex.EncodeToString(id), Profile: p.profile, Action: action,
		State: ColimaRunning, Containers: []ColimaJobContainer{}, Started: x.now().UTC()}}
	for _, s := range steps {
		r.Steps = append(r.Steps, ColimaStep{ID: s, State: stepWaiting})
	}
	for _, c := range containers {
		r.Containers = append(r.Containers, ColimaJobContainer{ColimaContainer: c, State: BoxRuns})
	}
	return r
}

// save writes the record to the disk.
func (x *Colima) save(r *colimaRecord) error {
	x.saving.Lock()
	defer x.saving.Unlock()
	x.mu.Lock()
	b, err := json.MarshalIndent(r, "", "  ")
	x.mu.Unlock()
	if err != nil {
		return err
	}
	return writeSurely(filepath.Join(x.dir, r.machine+".json"), b, 0o600)
}

// change changes the record, and writes it.
func (x *Colima) change(r *colimaRecord, do func()) error {
	x.mu.Lock()
	do()
	x.mu.Unlock()
	err := x.save(r)
	if err != nil {
		x.log.Error("docker: the state of the Colima job cannot be written", "err", err)
	}
	return err
}

// step ends the step that goes on, and begins id.
func (x *Colima) step(r *colimaRecord, id string) error {
	return x.change(r, func() {
		for i, s := range r.Steps {
			switch {
			case s.ID == id:
				r.Steps[i].State = stepRunning
			case s.State == stepRunning:
				r.Steps[i].State = stepDone
			}
		}
	})
}

func (r *colimaRecord) has(step string) bool {
	return slices.ContainsFunc(r.Steps, func(s ColimaStep) bool { return s.ID == step })
}

// errCut says that ferrybox ends: the record stays as it is, and the next
// start finds it.
var errCut = errors.New("ferrybox is stopping")

// work does a job, and calls leave once it is over.
func (x *Colima) work(r *colimaRecord, p place, leave func()) {
	defer leave()
	err := x.do(r, p)
	if errors.Is(err, errCut) || x.ctx.Err() != nil {
		x.log.Warn("docker: ferrybox stops in the middle of a job of Colima. The next start looks at it", "job", r.ID)
		return
	}
	x.finish(r, p, err)
}

func (x *Colima) do(r *colimaRecord, p place) error {
	if r.has(StepSave) {
		if err := x.step(r, StepSave); err != nil {
			return fmt.Errorf("nothing was changed: ferrybox cannot write to its own folder: %w", err)
		}
		backup, err := x.saveSettings(p, *r.To)
		if err != nil {
			return fmt.Errorf("nothing was stopped, and the settings are as before: %w", err)
		}
		_ = x.change(r, func() { r.Backup = backup })
	}
	if r.has(StepStop) {
		if err := x.stopMachine(r, p); err != nil {
			return err
		}
	}
	if r.has(StepStart) {
		if r.has(StepStop) && !pauseFor(x.ctx, x.wait.settle) {
			return errCut
		}
		if err := x.startMachine(r, p); err != nil {
			return err
		}
	}
	if !r.has(StepContainers) {
		return nil
	}
	cl := NewClient(p.socket)
	defer cl.Close()
	if err := x.startContainers(r, cl); err != nil {
		return err
	}
	return x.check(r, p, cl)
}

// stopMachine runs `colima stop`, never with force.
func (x *Colima) stopMachine(r *colimaRecord, p place) error {
	s := x.sys()
	program := s.colimaProgram()
	if program == "" {
		return errors.New("nothing was stopped: the colima program is not there any more")
	}
	err := x.change(r, func() {
		r.Stopping = true
		for i := range r.Containers {
			r.Containers[i].State = BoxStopped
		}
	})
	if err == nil {
		err = x.step(r, StepStop)
	}
	if err != nil {
		_ = x.change(r, func() { r.Stopping = false })
		return fmt.Errorf("nothing was stopped: ferrybox cannot write down what runs now: %w", err)
	}
	log := filepath.Join(x.dir, r.machine+"-stop.log")
	var env []string
	for _, e := range s.colimaEnv(p) {
		env = append(env, e[0]+"="+e[1])
	}
	ctx, cancel := context.WithTimeout(x.ctx, x.wait.stop)
	defer cancel()
	err = s.detach(ctx, detached{name: program, args: []string{"stop", "--profile=" + p.profile}, env: env, log: log,
		started: func(pid int) { _ = x.change(r, func() { r.PID = pid }) }})
	if x.ctx.Err() != nil {
		return errCut
	}
	if errors.Is(err, errStillRuns) {
		return fmt.Errorf("Colima did not stop within %s. ferrybox leaves it alone: it can still end", longText(x.wait.stop))
	}
	// Its exit code is no proof, neither way.
	for end := time.Now().Add(20 * x.wait.poll); ; {
		up, _, _ := s.vmUp(x.ctx, p)
		if !up {
			return nil
		}
		if time.Now().After(end) {
			break
		}
		if !pauseFor(x.ctx, x.wait.poll) {
			return errCut
		}
	}
	said := lastError([]string{log}, nil)
	if said == "" && err != nil {
		said = err.Error()
	}
	return x.said("the virtual machine did not stop", said)
}

func (x *Colima) said(what, said string) error {
	if said == "" {
		return errors.New(what)
	}
	return fmt.Errorf("%s. Colima says: %s", what, x.Control.words(said))
}

// startMachine has launchd start Colima, and waits until Docker answers.
func (x *Colima) startMachine(r *colimaRecord, p place) error {
	s := x.sys()
	_ = x.step(r, StepStart)
	ctx, cancel := context.WithTimeout(x.ctx, x.wait.start)
	defer cancel()
	up, _, _ := s.vmUp(ctx, p)
	if !up {
		st := x.starterFor(p, s.loginJobs(ctx, p))
		_ = x.change(r, func() { r.Label = st.label })
		// Someone just signed in, or runs it by hand: let that end first.
		for {
			is, err := s.launchState(ctx, st.label)
			if err != nil || !is.running {
				break
			}
			if !pauseFor(ctx, x.wait.poll) {
				break
			}
		}
		if x.ctx.Err() != nil {
			return errCut
		}
		if up, _, _ = s.vmUp(ctx, p); !up {
			sizes := logSizes(st.logs)
			if st.own {
				sizes = nil
			}
			before, err := x.kick(ctx, p, st)
			if x.ctx.Err() != nil {
				return errCut
			}
			if err != nil {
				return fmt.Errorf("the virtual machine is off: %w", err)
			}
			if err := x.awaitStart(ctx, p, st, before, sizes); err != nil {
				return err
			}
		}
	}
	limit := x.wait.docker
	if up {
		limit = max(limit, startTime) // it is still on its way
	}
	ctx, cancel = context.WithTimeout(x.ctx, limit)
	defer cancel()
	var err error
	for {
		if err = answers(ctx, p.socket); err == nil {
			wake(x.Engine.looks)
			return nil
		}
		if !pauseFor(ctx, x.wait.poll) {
			break
		}
	}
	if x.ctx.Err() != nil {
		return errCut
	}
	return errors.New("the virtual machine runs, but Docker does not answer here. `ferrybox docker repair` can help, or `ferrybox docker diagnose`")
}

// awaitStart waits for the job of launchd's that starts Colima.
func (x *Colima) awaitStart(ctx context.Context, p place, st starter, before launchState, sizes map[string]int64) error {
	s := x.sys()
	for {
		if !pauseFor(ctx, x.wait.poll) {
			if x.ctx.Err() != nil {
				return errCut
			}
			return fmt.Errorf("Colima did not start within %s. ferrybox leaves it alone: it can still come up", longText(x.wait.start))
		}
		is, err := s.launchState(ctx, st.label)
		switch {
		case err != nil: // asked again
		case is.running:
			if st.stays && answers(ctx, p.socket) == nil {
				return nil
			}
		case is.runs > before.runs:
			if up, _, _ := s.vmUp(ctx, p); up && is.exit == 0 {
				return nil
			}
			if ctx.Err() != nil {
				continue
			}
			return x.said("the virtual machine did not start", lastError(st.logs, sizes))
		}
	}
}

// look reads how a container is now. The error is Docker's.
func (x *Colima) look(cl *Client, id string) (colimaBox, error) {
	ctx, cancel := context.WithTimeout(x.ctx, askFor)
	defer cancel()
	var b colimaBox
	err := readColimaBox(ctx, cl, id, &b)
	return b, err
}

// startContainers starts what ran before and does not yet, what others need
// first.
func (x *Colima) startContainers(r *colimaRecord, cl *Client) error {
	_ = x.step(r, StepContainers)
	byDocker := time.Now().Add(x.wait.back)
	set := func(i int, state, why string) {
		x.mu.Lock()
		defer x.mu.Unlock()
		r.Containers[i].State, r.Containers[i].Why = state, why
	}
	x.mu.Lock()
	list := slices.Clone(r.Containers)
	x.mu.Unlock()
	needed := map[string]bool{}
	for _, c := range list {
		for _, n := range c.Needs {
			needed[n] = true
		}
	}
	one := func(i int) {
		c := list[i]
		if c.Back == BackGone {
			set(i, BoxGone, "Docker removed it when it stopped (--rm).")
			return
		}
		set(i, BoxStarting, "")
		for {
			b, err := x.look(cl, c.ID)
			switch {
			case IsNotFound(err):
				set(i, BoxFailed, "It is not there any more.")
				return
			case err != nil:
				set(i, BoxFailed, x.Control.explain(err).Refusal.Error)
				return
			}
			if b.up() {
				break
			}
			if c.Back == BackDocker && time.Now().Before(byDocker) && pauseFor(x.ctx, x.wait.poll) {
				continue
			}
			if err := startBox(x.ctx, cl, c.ID); err != nil {
				set(i, BoxFailed, x.Control.explain(err).Refusal.Error)
				return
			}
			break
		}
		if needed[c.Name] {
			x.healthy(cl, c.ID)
		}
		set(i, BoxRuns, "")
	}
	for _, wave := range colimaWaves(list) {
		each(len(wave), func(n int) { one(wave[n]) })
		if x.ctx.Err() != nil {
			return errCut
		}
		_ = x.save(r)
	}
	for i, c := range list {
		if c.Paused && c.Back != BackGone && r.stateOf(x, i) == BoxRuns {
			ctx, cancel := context.WithTimeout(x.ctx, askFor)
			if err := cl.Do(ctx, http.MethodPost, "/containers/"+c.ID+"/pause", nil, nil, nil); err != nil && !IsConflict(err) {
				x.log.Warn("docker: a container could not be paused again", "container", c.Name, "err", x.Control.explain(err).Refusal.Error)
			}
			cancel()
		}
	}
	return nil
}

func (r *colimaRecord) stateOf(x *Colima, i int) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return r.Containers[i].State
}

// healthy waits for a container that others need, if it has a health check.
func (x *Colima) healthy(cl *Client, id string) {
	for end := time.Now().Add(x.wait.healthy); time.Now().Before(end); {
		b, err := x.look(cl, id)
		if err != nil || b.State.Health == nil || b.State.Health.Status != "starting" && b.State.Health.Status != "unhealthy" {
			return
		}
		if !pauseFor(x.ctx, x.wait.poll) {
			return
		}
	}
}

// errMissing: the machine is as it should be, but not all that was in it.
type errMissing struct{ text string }

func (e *errMissing) Error() string { return e.text }

// check looks whether all that ran runs, and whether the settings are in use.
func (x *Colima) check(r *colimaRecord, p place, cl *Client) error {
	_ = x.step(r, StepCheck)
	if len(r.Containers) > 0 && !pauseFor(x.ctx, x.wait.stays) {
		return errCut // one can end right after its start
	}
	x.lookAll(r, cl)
	if x.ctx.Err() != nil {
		return errCut
	}
	var wrong []string
	if r.To != nil {
		is, err := readColima(p.running())
		switch {
		case err != nil:
			wrong = append(wrong, "ferrybox could not see whether the new settings are in use")
		case is != *r.To:
			if is.Disk != r.To.Disk {
				wrong = append(wrong, fmt.Sprintf("the disk has %d GB and not %d: Colima could not change it", is.Disk, r.To.Disk))
			}
			if is.CPUs != r.To.CPUs || is.Memory != r.To.Memory {
				wrong = append(wrong, fmt.Sprintf("Colima runs with %s and %s GB of memory, and not with the new settings", coresText(float64(is.CPUs)), gigs(is.Memory)))
			}
		}
	}
	x.mu.Lock()
	names := r.names(r.missing())
	x.mu.Unlock()
	if len(names) > 0 {
		wrong = append(wrong, doNot(names))
	}
	if len(wrong) > 0 {
		return &errMissing{strings.Join(wrong, "; ")}
	}
	return nil
}

func doNot(names []string) string { return "not running any more: " + namesText(names) }

// lookAll sets how each container of a record is now, where Docker says it.
func (x *Colima) lookAll(r *colimaRecord, cl *Client) {
	x.mu.Lock()
	list := slices.Clone(r.Containers)
	x.mu.Unlock()
	each(len(list), func(i int) {
		b, err := x.look(cl, list[i].ID)
		state, why := list[i].State, list[i].Why
		switch {
		case IsNotFound(err) && list[i].Back == BackGone:
			state, why = BoxGone, "Docker removed it when it stopped (--rm)."
		case IsNotFound(err):
			state, why = BoxFailed, "It is not there any more."
		case err != nil:
		case b.State.Status == "restarting":
			state, why = BoxFailed, "It ends again and again right after its start."
		case b.up():
			state, why = BoxRuns, ""
		default:
			state = BoxStopped
			if list[i].State != BoxFailed || why == "" {
				why = "It ended with exit code " + strconv.Itoa(b.State.ExitCode) + "."
			}
		}
		x.mu.Lock()
		r.Containers[i].State, r.Containers[i].Why = state, why
		x.mu.Unlock()
	})
}

// finish ends a job: its state, the timeline, and a message when it is not as
// it should be.
func (x *Colima) finish(r *colimaRecord, p place, err error) {
	var missing *errMissing
	state := ColimaDone
	switch {
	case errors.As(err, &missing):
		state = ColimaTrouble
	case err != nil:
		state = ColimaFailed
		// A stop that failed can have left everything as it was.
		if r.Stopping {
			cl := NewClient(p.socket)
			if answers(x.ctx, p.socket) == nil {
				x.lookAll(r, cl)
			}
			cl.Close()
		}
	}
	x.end(r, state, err)
}

func (x *Colima) end(r *colimaRecord, state string, err error) {
	now := x.now().UTC()
	_ = x.change(r, func() {
		r.State, r.Ended = state, &now
		if err != nil {
			r.Error = sentence(x.Control.words(err.Error()))
		}
		for i, s := range r.Steps {
			if s.State == stepRunning {
				r.Steps[i].State = stepDone
				if state == ColimaFailed || state == ColimaInterrupted {
					r.Steps[i].State = stepFailed
				}
			}
		}
	})
	if x.Engine.looks != nil {
		wake(x.Engine.looks)
		x.Engine.Refresh()
	}
	x.mu.Lock()
	j, by := r.view(), r.By
	x.mu.Unlock()
	x.tell(j, by)
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	if !strings.HasPrefix(s, "ferrybox") {
		s = strings.ToUpper(s[:1]) + s[1:]
	}
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// tell writes a job that ended to the timeline, and tells the user of one
// that did not go well.
func (x *Colima) tell(j ColimaJob, by string) {
	done := map[string]string{ColimaStart: "Started ", ColimaStop: "Stopped ", ColimaRestart: "Restarted "}[j.Action] + j.object()
	bad := "Could not " + j.Action + " " + j.object()
	e := history.Event{Kind: history.Docker, Object: "Docker", Result: history.OK, Text: done + " " + by, Link: colimaPage}
	var what []string
	if j.To != nil {
		what = append(what, j.To.text())
	}
	if n := len(j.Containers); n > 0 {
		what = append(what, countText(n, "container"))
	}
	e.Detail = strings.Join(what, ", ")
	title := ""
	switch j.State {
	case ColimaTrouble:
		title = done + ", but not all is as before"
		e.Result, e.Text, e.Detail = history.Failed, title+", "+by, j.Error
	case ColimaFailed:
		title = bad
		e.Result, e.Text, e.Detail = history.Failed, bad+" "+by, j.Error
	case ColimaInterrupted:
		title = "ferrybox ended while " + j.going()
		e.Result, e.Text, e.Detail = history.Failed, title, j.Error
	}
	x.log.Log(context.Background(), map[bool]slog.Level{true: slog.LevelInfo, false: slog.LevelWarn}[title == ""], "docker: "+e.Text, "job", j.ID, "err", j.Error)
	if x.Control.History != nil {
		x.Control.History.Record(e)
	}
	if title == "" || x.Notify == nil {
		return
	}
	err := x.Notify.Post(context.WithoutCancel(x.ctx), notify.Event{Kind: notify.DockerAlert, Severity: notify.Error, Title: title, Body: j.Error, Link: colimaPage, Key: "docker-colima:" + j.Profile})
	if err != nil {
		x.log.Warn("docker: a message about Colima could not be sent", "err", err)
	}
}

// tellSaved writes new settings to the timeline.
func (x *Colima) tellSaved(p place, s ColimaSaved, by string) {
	what := (&ColimaJob{Profile: p.profile}).object()
	x.log.Info("docker: changed the settings of "+what, "from", s.From.text(), "to", s.To.text())
	if x.Control.History != nil {
		x.Control.History.Record(history.Event{Kind: history.Docker, Object: "Docker", Result: history.OK, Text: "Changed the settings of " + what + " " + by,
			Detail: s.To.text() + ", was " + s.From.text(), Link: colimaPage})
	}
}

const colimaPage = "/docker/colima"

func countText(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// silentLooks is how often in a row the machine must run without an answer of
// Docker's before that is believed.
const silentLooks = 3

// recover ends a job that a ferrybox that was killed left behind: it waits
// until nothing moves any more, looks what runs, and says what is missing. It
// starts nothing: the user may have done something about it since.
func (x *Colima) recover(r *colimaRecord) {
	s := x.sys()
	ctx, cancel := context.WithTimeout(x.ctx, x.wait.left)
	defer cancel()
	at := slices.IndexFunc(x.profiles(), func(p place) bool { return filepath.Base(p.lima) == r.machine })
	if at < 0 {
		x.end(r, ColimaInterrupted, fmt.Errorf("ferrybox ended in the middle of it, and the profile %s is not there any more", r.Profile))
		return
	}
	p := x.profiles()[at]
	up, here := false, false
	for silent := 0; ; {
		moving := r.PID > 1 && !r.done(StepStop) && s.isColima(ctx, r.PID)
		if r.Label != "" && !moving {
			is, err := s.launchState(ctx, r.Label)
			// A job in the foreground goes on with its machine.
			moving = err == nil && is.running && answers(ctx, p.socket) != nil
		}
		var since time.Time
		up, since, _ = s.vmUp(ctx, p)
		here = up && answers(ctx, p.socket) == nil
		// It can have gone off just before Docker was asked.
		if silent++; !up || here {
			silent = 0
		}
		if !moving && (!up || here || silent >= silentLooks && x.now().Sub(since) > startTime) || !pauseFor(ctx, x.wait.poll) {
			break
		}
	}
	if x.ctx.Err() != nil {
		return // and once more
	}
	if here {
		cl := NewClient(p.socket)
		defer cl.Close()
		if r.Stopping && len(r.Containers) > 0 {
			// Docker may still be starting its own.
			for end := time.Now().Add(x.wait.back); ; {
				x.lookAll(r, cl)
				x.mu.Lock()
				waits := slices.ContainsFunc(r.Containers, func(c ColimaJobContainer) bool { return c.Back == BackDocker && c.State != BoxRuns })
				x.mu.Unlock()
				if !waits || time.Now().After(end) || !pauseFor(x.ctx, x.wait.poll) {
					break
				}
			}
		}
		if x.ctx.Err() != nil {
			return
		}
	}
	x.mu.Lock()
	names := r.names(r.missing())
	x.mu.Unlock()
	const cutOff = "ferrybox ended in the middle of it. "
	text := cutOff
	switch {
	case !r.Stopping && r.Action != ColimaStart:
		text += "Nothing was stopped"
	case !up:
		text += "The virtual machine is off"
		if r.Action == ColimaStop {
			text += ", as you wanted"
		} else if len(names) > 0 {
			text += ". Start it to have " + namesText(names) + " run again"
		}
	case !here:
		text += "The virtual machine runs, but Docker does not answer here"
	case len(names) > 0:
		text += "The virtual machine runs. " + sentence(doNot(names))
	default:
		text += "The virtual machine runs, and so does all that ran before"
	}
	x.end(r, ColimaInterrupted, errors.New(text))
}

func (r *colimaRecord) done(step string) bool {
	return slices.Contains(r.Steps, ColimaStep{step, stepDone})
}

// isColima says whether pid is still the colima that ferrybox started.
func (s *system) isColima(ctx context.Context, pid int) bool {
	if !s.alive(pid) {
		return false
	}
	comm, err := s.run(ctx, "ps", "-o", "comm=", "-p", strconv.Itoa(pid))
	return err == nil && strings.Contains(strings.ToLower(string(comm)), "colima")
}

// Activity implements activity.Source.
func (x *Colima) Activity() []activity.Item {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := []activity.Item{}
	for _, r := range x.jobs {
		it := activity.Item{ID: colimaActivity + r.ID, Kind: activity.KindDockerColima, Ref: r.ID,
			Title: map[string]string{ColimaStart: "Start ", ColimaStop: "Stop ", ColimaRestart: "Restart "}[r.Action] + r.object(),
			State: activity.Running, Started: r.Started, Updated: r.Started, Link: colimaPage, Actions: []string{}}
		at := slices.IndexFunc(r.Steps, func(s ColimaStep) bool { return s.State == stepRunning })
		if at >= 0 {
			it.Detail = fmt.Sprintf("Step %d of %d: %s", at+1, len(r.Steps), stepText[r.Steps[at].ID])
		}
		if r.over() {
			it.Updated, it.State, it.Detail = *r.Ended, activity.Failed, r.Error
			if r.State == ColimaDone {
				it.State, it.Detail = activity.Done, ""
			}
		}
		out = append(out, it)
	}
	return out
}

const colimaActivity = activity.KindDockerColima + ":"

// stepText are the steps in the words of Activity and the command line.
var stepText = map[string]string{
	StepLook: "looking at what runs", StepSave: "saving the settings", StepStop: "stopping the virtual machine", StepStart: "starting the virtual machine",
	StepContainers: "starting containers", StepCheck: "checking that all is back",
}

// Act implements activity.Source. Such a job cannot be cancelled: half of it
// is worse than all of it.
func (x *Colima) Act(_ context.Context, id, action string) error {
	job, ok := strings.CutPrefix(id, colimaActivity)
	if _, err := x.job(job); !ok || err != nil {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	return fmt.Errorf("%w: %s", activity.ErrAction, action)
}

// readRecord reads what the last job of a machine left.
func readRecord(file string) (*colimaRecord, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	r := &colimaRecord{machine: strings.TrimSuffix(filepath.Base(file), ".json")}
	if err := json.Unmarshal(b, r); err != nil {
		return nil, err
	}
	if r.ID == "" || r.Profile == "" {
		return nil, errors.New("it is not whole")
	}
	if r.Containers == nil {
		r.Containers = []ColimaJobContainer{}
	}
	return r, nil
}
