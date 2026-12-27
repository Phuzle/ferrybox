package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/history"
)

// What a job does.
const (
	ComposeUp     = "up"     // a new project
	ComposeEdit   = "edit"   // its files were changed
	ComposeUpdate = "update" // newer images
	ComposeStart  = "start"  // it was all removed, or stopped
	ComposeRemove = "remove"
)

// States of a ComposeJob; the last six are the end.
const (
	ComposePulling   = "pulling"
	ComposeStarting  = "starting"
	ComposeWatching  = "watching" // all are started; do they stay, and get healthy?
	ComposeRemoving  = "removing"
	ComposeRunning   = "running"
	ComposeTrouble   = "trouble" // something was made, and not all of it works
	ComposeFailed    = "failed"
	ComposeCancelled = "cancelled"
	ComposeRemoved   = "removed"
	// ComposeUnknown: Docker stopped answering in the middle of it, and nobody
	// knows how far it came. It is never told as done.
	ComposeUnknown = "unknown"
)

// States of a service in a job.
const (
	SvcWaiting  = "waiting"
	SvcStarting = "starting"
	SvcChecking = "checking" // it runs, and its health check has not said yes yet
	SvcRunning  = "running"
	SvcDone     = "done" // it ran and ended with 0
	SvcFailed   = "failed"
	SvcUnknown  = "unknown" // Docker stopped answering
)

const composeKept = 20 // jobs that ended

// healthWait is how long a new project may take to become healthy before the
// job ends without waiting. Tests make it shorter.
var (
	healthWait  = 3 * time.Minute
	composeStep = 400 * time.Millisecond
)

// ComposeJob is a project on its way: the body of GET
// /v1/docker/compose/jobs/{id}.
type ComposeJob struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`
	Project string     `json:"project"`
	State   string     `json:"state"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended"`
	// Cancellable: until everything is started.
	Cancellable bool `json:"cancellable"`
	// Images are those that are downloaded.
	Images   []ComposeImage  `json:"images"`
	Services []ComposeResult `json:"services"`
	// Made is what was not there before.
	Made ComposeMade `json:"made"`
	// Error says what went wrong, and Code what a page can do about it.
	Error string   `json:"error,omitempty"`
	Code  string   `json:"code,omitempty"`
	Notes []string `json:"notes"`
	// Waits says that nothing is heard of Docker now, while that is so.
	Waits string `json:"waits,omitempty"`
}

// ComposeImage is an image on its way.
type ComposeImage struct {
	Image string `json:"image"`
	State string `json:"state"` // waiting, pulling, done, failed
	Pull
	Error string `json:"error,omitempty"`
}

// ComposeResult is how a service does.
type ComposeResult struct {
	Name       string   `json:"name"`
	Image      string   `json:"image"`
	State      string   `json:"state"`
	Containers []string `json:"containers"`
	Exit       *int     `json:"exit"`
	// Error is why it does not run, and Log the end of what it said.
	Error string    `json:"error,omitempty"`
	Log   []LogLine `json:"log"`
}

// ComposeMade is what a job made that was not there before.
type ComposeMade struct {
	Containers []string `json:"containers"`
	Volumes    []string `json:"volumes"`
	Networks   []string `json:"networks"`
}

// composeJob is a ComposeJob and what is needed to do it. Its ComposeJob is
// guarded by Compose.mu; view copies it.
type composeJob struct {
	ComposeJob
	by        string
	cancel    context.CancelFunc
	cancelled bool
	layers    map[string]map[string]*ComposeImage // by image and layer
	// secret and every hide values (composeCheck.hiding), and quiet is Error
	// without any, for the log and the activity.
	secret, every func(string) string
	quiet         string
}

func (j *composeJob) view() ComposeJob {
	out := j.ComposeJob
	out.Images, out.Services, out.Notes = append([]ComposeImage{}, out.Images...), append([]ComposeResult{}, out.Services...), append([]string{}, out.Notes...)
	out.Made = ComposeMade{append([]string{}, out.Made.Containers...), append([]string{}, out.Made.Volumes...), append([]string{}, out.Made.Networks...)}
	return out
}

// going is the job that goes on. Callers hold mu.
func (x *Compose) going() *composeJob {
	if n := len(x.jobs); n > 0 && x.jobs[n-1].Ended == nil {
		return x.jobs[n-1]
	}
	return nil
}

func (x *Compose) set(j *composeJob, change func(*ComposeJob)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	change(&j.ComposeJob)
}

// begin starts a job. do ends it with finish.
func (x *Compose) begin(j *composeJob, do func(ctx context.Context)) (ComposeJob, error) {
	id := make([]byte, 8)
	rand.Read(id)
	if j.secret == nil {
		j.secret, j.every = hider(nil), hider(nil)
	}
	j.ID, j.Started, j.Notes = hex.EncodeToString(id), x.Control.Now().UTC(), []string{}
	if j.Images == nil {
		j.Images = []ComposeImage{}
	}
	if j.Services == nil {
		j.Services = []ComposeResult{}
	}
	j.Made = ComposeMade{Containers: []string{}, Volumes: []string{}, Networks: []string{}}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.stopped {
		return ComposeJob{}, ctlRefuse(http.StatusServiceUnavailable, "stopping", "ferrybox is stopping.")
	}
	if o := x.going(); o != nil {
		return ComposeJob{}, ctlRefuse(http.StatusConflict, "busy", "ferrybox is busy with the project %s. Wait until that is done.", o.Project)
	}
	leave, err := x.Control.turns.join("the project " + j.Project + " is being started, changed or removed")
	if err != nil {
		return ComposeJob{}, err
	}
	x.jobs = append(x.jobs, j)
	if n := len(x.jobs) - composeKept; n > 0 {
		x.jobs = slices.Delete(x.jobs, 0, n)
	}
	ctx, cancel := context.WithCancel(x.ctx)
	j.cancel = cancel
	x.wg.Add(1)
	go func() {
		defer x.wg.Done()
		defer leave()
		defer cancel()
		do(ctx)
	}()
	return j.view(), nil
}

var errNoComposeJob = ctlRefuse(http.StatusNotFound, "not_found", "ferrybox does not know this job. It forgets them when it starts again.")

func (x *Compose) job(id string) (ComposeJob, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, j := range x.jobs {
		if j.ID == id {
			return j.view(), nil
		}
	}
	return ComposeJob{}, errNoComposeJob
}

func (x *Compose) cancel(id string) (ComposeJob, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, j := range x.jobs {
		if j.ID != id {
			continue
		}
		if !j.Cancellable {
			return ComposeJob{}, ctlRefuse(http.StatusConflict, "too_late", "This cannot be cancelled any more.")
		}
		j.cancelled, j.Cancellable = true, false
		j.cancel()
		return j.view(), nil
	}
	return ComposeJob{}, errNoComposeJob
}

// up starts a checked project.
func (x *Compose) up(k *composeCheck, by string) (ComposeJob, error) {
	kind := ComposeUp
	if k.req.Edit {
		kind = ComposeEdit
	}
	return x.start(kind, k, by)
}

// again does a project that ferrybox has once more: with newer images, or
// only so that all of it runs.
func (x *Compose) again(ctx context.Context, name, kind, by string) (ComposeJob, error) {
	s, err := x.load(name)
	if err != nil {
		return ComposeJob{}, err
	}
	// Folders and open ports were allowed when it was started.
	k, err := x.check(ctx, s.request(), true)
	if err != nil {
		return ComposeJob{}, err
	}
	if !k.plan.OK {
		os.RemoveAll(k.dir)
		return ComposeJob{}, k.whyNot()
	}
	return x.start(kind, k, by)
}

// whyNot is a plan that is not OK as one error.
func (k *composeCheck) whyNot() error {
	p := k.plan
	for _, list := range [][]ComposeProblem{p.Errors, p.Refused} {
		if len(list) > 0 {
			text := list[0].Text
			if list[0].Line > 0 {
				text = fmt.Sprintf("Line %d: %s", list[0].Line, text)
			}
			if n := len(p.Errors) + len(p.Refused) - 1; n > 0 {
				text += fmt.Sprintf(" And %d more.", n)
			}
			e := ctlRefuse(http.StatusUnprocessableEntity, "not_ok", "%s", text)
			e.Port, e.FreePort = list[0].Port, list[0].FreePort
			return e
		}
	}
	if len(p.Missing) > 0 {
		return ctlRefuse(http.StatusUnprocessableEntity, "not_ok", "%s", p.Missing[0].Text)
	}
	for _, v := range p.Vars {
		if v.Required && !v.Set {
			return ctlRefuse(http.StatusUnprocessableEntity, "not_ok", "The variable %s has no value.", v.Name)
		}
	}
	if p.Locked {
		return errRunLocked(k.x.Server)
	}
	return ctlRefuse(http.StatusUnprocessableEntity, "not_ok", "There is nothing to start.")
}

func (x *Compose) start(kind string, k *composeCheck, by string) (ComposeJob, error) {
	j := &composeJob{by: by, layers: map[string]map[string]*ComposeImage{}}
	j.secret, j.every = k.hiding()
	j.Kind, j.Project, j.State, j.Cancellable = kind, k.plan.Name, ComposeStarting, true
	pull := kind == ComposeUpdate
	for _, s := range k.plan.Services {
		if s.On {
			j.Services = append(j.Services, ComposeResult{Name: s.Name, Image: s.Image, State: SvcWaiting, Containers: []string{}, Log: []LogLine{}})
			pull = pull || !s.Here
		}
	}
	if pull {
		j.State = ComposePulling
		for _, i := range k.images {
			here := slices.ContainsFunc(k.plan.Services, func(s ComposeService) bool { return s.Image == i && s.Here })
			if !here || kind == ComposeUpdate {
				j.Images = append(j.Images, ComposeImage{Image: i, State: SvcWaiting})
			}
		}
	}
	job, err := x.begin(j, func(ctx context.Context) {
		defer os.RemoveAll(k.dir)
		x.apply(ctx, j, k, pull)
	})
	if err != nil {
		os.RemoveAll(k.dir)
	}
	return job, err
}

// apply downloads what is needed, starts everything and looks how it does.
func (x *Compose) apply(ctx context.Context, j *composeJob, k *composeCheck, pull bool) {
	base := context.WithoutCancel(ctx)
	name := k.plan.Name
	// Before anything is changed: what is there, and whether it is ours.
	var before composeBefore
	first := func() error {
		err := x.surely(j, k.cl, func() (err error) { before, err = x.snapshot(base, k.cl, name); return err })
		if err == nil {
			err = x.ours(name, before)
		}
		return err
	}
	if err := first(); err != nil {
		x.finish(j, ComposeFailed, err)
		return
	}
	run := composeRun{dir: k.dir, name: name, profiles: k.profilesOn(), ports: k.ports, slow: true}
	stopped := ctlRefuse(http.StatusServiceUnavailable, "stopping", "ferrybox was stopped before this was done.")
	if pull {
		if err := x.pull(ctx, j, k, run); err != nil {
			switch {
			case x.wasCancelled(j):
				x.finish(j, ComposeCancelled, nil)
			case x.ctx.Err() != nil:
				x.finish(j, ComposeFailed, stopped)
			default:
				x.finish(j, ComposeFailed, err)
			}
			return
		}
		if err := first(); err != nil { // that took a while
			x.finish(j, ComposeFailed, err)
			return
		}
	}
	x.set(j, func(j *ComposeJob) { j.State = ComposeStarting })

	run.dir = x.home(name)
	fresh := !x.has(name)
	changed, err := k.place()
	if err != nil {
		x.Control.log.Error("docker: writing a project's files", "project", name, "err", err)
		x.finish(j, ComposeFailed, ctlRefuse(http.StatusInternalServerError, "internal", "The project's files could not be written. ferrybox's log says why."))
		return
	}
	// docker compose does not see that a file a container reads has changed.
	var again []string
	for _, f := range changed {
		for _, s := range k.binds[f] {
			if !slices.Contains(again, s) && slices.ContainsFunc(before.boxes, func(b composeBox) bool { return b.service() == s }) {
				again = append(again, s)
			}
		}
	}
	err = x.whileWatching(base, j, k, func() error {
		if len(again) > 0 {
			run.args = append([]string{"--progress", "json", "up", "--detach", "--no-build", "--pull", "never", "--no-deps", "--force-recreate"}, again...)
			if _, err := x.runCompose(ctx, k.socket(), run); err != nil {
				return err
			}
		}
		run.each = func(line string) {
			// It asks before it makes a volume anew, and takes silence for a no.
			if strings.Contains(line, "doesn't match configuration in compose file") {
				x.note(j, "A volume is not made as the file says now. It stays as it is, with what is in it.")
			}
		}
		run.args = []string{"--progress", "json", "up", "--detach", "--no-build", "--pull", "never", "--remove-orphans"}
		_, err := x.runCompose(ctx, k.socket(), run)
		return err
	})
	x.set(j, func(j *ComposeJob) { j.Cancellable = false })
	x.Control.Engine.Refresh()
	cancelled := x.wasCancelled(j)
	var blind error // nobody said how it does
	if err == nil && !cancelled {
		x.dropOff(base, j, k)
		x.set(j, func(j *ComposeJob) { j.State = ComposeWatching })
		blind = x.settle(base, j, k)
	} else {
		blind = x.surely(j, k.cl, func() error { return x.look(base, j, k) })
	}
	var after composeBefore
	if blind == nil {
		blind = x.surely(j, k.cl, func() (err error) { after, err = x.snapshot(base, k.cl, name); return err })
	}
	if blind != nil {
		what := "in the middle of this, so ferrybox does not know how far it came. Look at " + name + " when it answers again."
		if err == nil && !cancelled {
			what = "right after " + name + " was started, so ferrybox does not know whether it works. Look at it when it answers again."
		}
		x.unknown(j, blind, what)
		return
	}
	made := after.minus(before)
	x.set(j, func(j *ComposeJob) { j.Made = made })
	if fresh && err != nil && len(after.boxes) == 0 && len(made.Volumes)+len(made.Networks) == 0 {
		os.RemoveAll(x.home(name)) // nothing was made: nothing is left
	}
	if k.req.Edit && err == nil && !cancelled {
		x.tellNew(j, before, after)
	}
	if j.Kind == ComposeUp && len(after.boxes) == 0 && err != nil && !cancelled {
		x.finish(j, ComposeFailed, x.explainUp(err))
		return
	}
	switch {
	case cancelled:
		x.finish(j, ComposeCancelled, nil)
	case err != nil && x.ctx.Err() != nil:
		x.finish(j, ComposeTrouble, stopped)
	default:
		x.end(j, k, err)
	}
}

func (x *Compose) wasCancelled(j *composeJob) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return j.cancelled
}

func (x *Compose) note(j *composeJob, text string) {
	x.set(j, func(j *ComposeJob) {
		if !slices.Contains(j.Notes, text) {
			j.Notes = append(j.Notes, text)
		}
	})
}

// end says how a project does whose services were looked at. err is why
// docker compose gave up.
func (x *Compose) end(j *composeJob, k *composeCheck, err error) {
	x.mu.Lock()
	var bad []string
	for _, s := range j.Services {
		if s.State == SvcFailed {
			bad = append(bad, s.Name)
		}
	}
	x.mu.Unlock()
	switch {
	case len(bad) > 0:
		x.finish(j, ComposeTrouble, ctlRefuse(http.StatusOK, "trouble", "Not everything of %s works: %s.", k.plan.Name, strings.Join(bad, ", ")))
	case err != nil:
		x.finish(j, ComposeTrouble, x.explainUp(err))
	default:
		x.finish(j, ComposeRunning, nil)
	}
}

// explainUp has better words for what docker compose says when it gives up.
func (x *Compose) explainUp(err error) error {
	var no *composeError
	if !errors.As(err, &no) {
		return err
	}
	said := strings.TrimPrefix(no.said, "Error response from daemon: ")
	if low := strings.ToLower(said); strings.Contains(low, "connect to the docker daemon") || strings.Contains(low, "connect to the docker api") || strings.Contains(low, "error during connect") {
		return ctlRefuse(http.StatusServiceUnavailable, "unavailable", "%s.", x.gone(nil))
	}
	better := x.Control.explainRun(&APIError{Message: said}, &runPlan{})
	var mine *ctlError
	if errors.As(better, &mine) {
		return mine
	}
	return composeSaid{ctlRefuse(http.StatusBadGateway, "docker", "docker compose says: %s", said)}
}

// composeBefore is what a project has in Docker at one time.
type composeBefore struct {
	boxes             []composeBox
	volumes, networks []string
}

func (x *Compose) snapshot(ctx context.Context, cl *Client, name string) (composeBefore, error) {
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	see, err := x.sees(ctx, cl)
	if err != nil {
		return composeBefore{}, err
	}
	s := composeBefore{boxes: see.of(name)}
	s.volumes, s.networks, err = x.labelled(ctx, cl, name)
	return s, err
}

func (s composeBefore) minus(old composeBefore) ComposeMade {
	m := ComposeMade{Containers: []string{}, Volumes: []string{}, Networks: []string{}}
	for _, b := range s.boxes {
		if !slices.ContainsFunc(old.boxes, func(o composeBox) bool { return o.name() == b.name() }) {
			m.Containers = append(m.Containers, b.name())
		}
	}
	for _, v := range s.volumes {
		if !slices.Contains(old.volumes, v) {
			m.Volumes = append(m.Volumes, v)
		}
	}
	for _, n := range s.networks {
		if !slices.Contains(old.networks, n) {
			m.Networks = append(m.Networks, n)
		}
	}
	slices.Sort(m.Containers)
	return m
}

// tellNew says what an update or an edit made anew.
func (x *Compose) tellNew(j *composeJob, before, after composeBefore) {
	var images, anew []string
	add := func(list *[]string, s string) {
		if s != "" && !slices.Contains(*list, s) {
			*list = append(*list, s)
		}
	}
	for _, b := range after.boxes {
		for _, o := range before.boxes {
			if o.name() != b.name() || o.ID == b.ID {
				continue
			}
			if add(&anew, b.service()); o.ImageID != b.ImageID {
				add(&images, b.service())
			}
		}
	}
	slices.Sort(anew)
	slices.Sort(images)
	switch {
	case j.Kind == ComposeUpdate && len(images) > 0:
		x.note(j, "Newer images: "+strings.Join(images, ", ")+".")
	case j.Kind == ComposeUpdate:
		x.note(j, "There were no newer images.")
	case j.Kind == ComposeEdit && len(anew) > 0:
		x.note(j, "Made anew: "+strings.Join(anew, ", ")+".")
	case j.Kind == ComposeEdit && len(after.minus(before).Containers) == 0:
		x.note(j, "No container had to be made anew.")
	}
}

// place writes the files of a check into the project's folder, and says which
// of them changed. One that did not is not touched: a container can have it.
func (k *composeCheck) place() (changed []string, err error) {
	x, now := k.x, k.x.Control.Now().UTC()
	home := x.home(k.plan.Name)
	about := composeNotes{Made: now, Changed: now, Profiles: k.req.Profiles, OpenPorts: k.req.OpenPorts, Services: slices.Sorted(maps.Keys(k.on)), Files: []string{}}
	old, err := x.notes(k.plan.Name)
	had := err == nil
	if had {
		about.Made, about.Changed = old.Made, old.Changed
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	files := maps.Clone(k.files)
	if k.ports {
		b, err := os.ReadFile(filepath.Join(k.dir, composePorts))
		if err != nil {
			return nil, err
		}
		files[composePorts] = string(b)
	} else if err := os.Remove(filepath.Join(home, composePorts)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		did, err := writeWhole(filepath.Join(home, filepath.FromSlash(name)), []byte(files[name]))
		if err != nil {
			return nil, err
		}
		if did {
			changed = append(changed, name)
		}
		if name != composeFile && name != composeDotenv && name != composePorts {
			about.Files = append(about.Files, name)
		}
	}
	for _, name := range old.Files {
		if _, still := files[name]; !still {
			_ = os.Remove(filepath.Join(home, filepath.FromSlash(name)))
			changed = append(changed, name)
		}
	}
	if len(changed) > 0 || !slices.Equal(old.Profiles, about.Profiles) {
		about.Changed = now
	}
	b, err := json.MarshalIndent(about, "", "  ")
	if err != nil {
		return nil, err
	}
	_, err = writeWhole(filepath.Join(home, composeAbout), append(b, '\n'))
	return changed, err
}

// writeWhole writes a file all or not at all, and not when it says that
// already.
func writeWhole(file string, b []byte) (bool, error) {
	if was, err := os.ReadFile(file); err == nil && bytes.Equal(was, b) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return false, err
	}
	t, err := os.CreateTemp(filepath.Dir(file), ".new-*") // 0600
	if err != nil {
		return false, err
	}
	_, err = t.Write(b)
	if e := t.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(t.Name(), file)
	}
	if err != nil {
		os.Remove(t.Name())
	}
	return err == nil, err
}

// pull downloads the images. An update goes on without those that it cannot
// get, when they are here: they can be made on this computer.
func (x *Compose) pull(ctx context.Context, j *composeJob, k *composeCheck, run composeRun) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silent := time.AfterFunc(pullIdle, cancel)
	defer silent.Stop()
	update := j.Kind == ComposeUpdate
	run.args = []string{"--progress", "json", "pull"}
	if update {
		run.args = append(run.args, "--ignore-pull-failures")
	} else {
		run.args = append(run.args, "--policy", "missing")
	}
	image := map[string]string{}
	for _, s := range k.plan.Services {
		image[s.Name] = s.Image
	}
	run.each = func(line string) {
		silent.Reset(pullIdle)
		if e, ok := readEvent(line); ok {
			x.heardPull(j, e, image)
		}
	}
	_, err := x.runCompose(ctx, k.socket(), run)
	if err != nil && ctx.Err() != nil {
		if x.ctx.Err() == nil && !x.wasCancelled(j) {
			return ctlRefuse(http.StatusGatewayTimeout, "timeout", "The download stood still, so it was given up.")
		}
		return err
	}
	x.mu.Lock()
	var bad []ComposeImage
	for i := range j.Images {
		one := &j.Images[i]
		if one.State != SvcFailed && err == nil {
			one.State, one.Done, one.LayersDone = SvcDone, one.Total, one.Layers
		}
		if one.State == SvcFailed {
			bad = append(bad, *one)
		}
	}
	all := len(j.Images)
	x.mu.Unlock()
	if len(bad) == 0 {
		if err != nil {
			return x.explainUp(err)
		}
		return nil
	}
	why := x.said(x.Control.explainPull(&APIError{Status: http.StatusInternalServerError, Message: bad[0].Error}, bad[0].Image))
	if !update || len(bad) == all {
		return why
	}
	for _, b := range bad {
		here, err := imageHere(ctx, k.cl, b.Image)
		if err != nil {
			return err
		}
		if !here {
			return x.said(x.Control.explainPull(&APIError{Status: http.StatusInternalServerError, Message: b.Error}, b.Image))
		}
		x.note(j, b.Image+" could not be downloaded, so the one that is here stays.")
	}
	return nil
}

func (x *Compose) heardPull(j *composeJob, e composeEvent, ofService map[string]string) {
	named := func(id string) string {
		id = strings.TrimPrefix(id, "Image ")
		if i, ok := ofService[id]; ok {
			return i
		}
		return id
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	image := named(e.ID)
	if e.Parent != "" {
		image = named(e.Parent)
	}
	at := slices.IndexFunc(j.Images, func(i ComposeImage) bool { return i.Image == image })
	if at < 0 {
		return
	}
	one := &j.Images[at]
	if e.Parent == "" {
		switch {
		case e.Status == "Error":
			one.State, one.Error = SvcFailed, x.Control.words(j.secret(e.Details))
		case e.Status == "Done":
			one.State, one.Done, one.LayersDone = SvcDone, one.Total, one.Layers
		case e.Status == "Working":
			one.State = ComposePulling
		}
		return
	}
	layers := j.layers[image]
	if layers == nil {
		layers = map[string]*ComposeImage{}
		j.layers[image] = layers
	}
	l := layers[e.ID]
	if l == nil {
		l = &ComposeImage{}
		layers[e.ID] = l
	}
	switch e.Text {
	case "Downloading":
		l.Done, l.Total = max(l.Done, e.Current), max(l.Total, e.Total)
	case "Download complete", "Pull complete", "Already exists":
		l.Done, l.State = l.Total, SvcDone
	}
	one.Pull = Pull{Layers: len(layers)}
	for _, l := range layers {
		one.Done, one.Total = one.Done+min(l.Done, max(l.Total, l.Done)), one.Total+max(l.Total, l.Done)
		if l.State == SvcDone {
			one.LayersDone++
		}
	}
}

// whileWatching keeps the services' states fresh while do runs.
func (x *Compose) whileWatching(ctx context.Context, j *composeJob, k *composeCheck, do func() error) error {
	done := make(chan error, 1)
	go func() { done <- do() }()
	tick := time.NewTicker(composeStep)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			x.waits(j, nil)
			return err
		case <-tick.C:
			_, err := x.states(ctx, j, k)
			if err != nil && !lost(err) {
				err = nil
			}
			x.waits(j, err)
		}
	}
}

// states reads how each service does into the job. It gives the containers.
func (x *Compose) states(ctx context.Context, j *composeJob, k *composeCheck) ([]composeBox, error) {
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	see, err := x.sees(ctx, k.cl)
	if err != nil {
		return nil, err
	}
	boxes := see.of(k.plan.Name)
	x.mu.Lock()
	defer x.mu.Unlock()
	for i := range j.Services {
		s := &j.Services[i]
		s.Containers, s.Exit = []string{}, nil
		state := ""
		for _, b := range boxes {
			if b.service() != s.Name {
				continue
			}
			s.Containers = append(s.Containers, b.name())
			now, exit := b.does()
			if exit != nil && (s.Exit == nil || *exit != 0) {
				s.Exit = exit
			}
			if state == "" || svcWorse[now] > svcWorse[state] {
				state = now
			}
		}
		slices.Sort(s.Containers)
		if state == "" {
			state = SvcWaiting
		}
		s.State = state
	}
	return boxes, nil
}

// svcWorse: of several containers, the one that is the least far counts.
var svcWorse = map[string]int{SvcDone: 0, SvcRunning: 1, SvcChecking: 2, SvcStarting: 3, SvcWaiting: 4, SvcFailed: 5}

func (b composeBox) does() (state string, exit *int) {
	switch b.State {
	case "running", "paused":
		switch {
		case strings.Contains(b.Status, "(unhealthy)"):
			return SvcFailed, nil
		case strings.Contains(b.Status, "health: starting"):
			return SvcChecking, nil
		}
		return SvcRunning, nil
	case "restarting":
		return SvcStarting, nil
	case "exited", "dead":
		code := vmRow{Status: b.Status}.exit()
		if code == nil || *code != 0 {
			return SvcFailed, code
		}
		return SvcDone, code
	}
	return SvcWaiting, nil
}

// settle waits until each service runs, is healthy where it can say so, or
// has ended. An error is that this is not known.
func (x *Compose) settle(ctx context.Context, j *composeJob, k *composeCheck) error {
	began := time.Now()
	for {
		var boxes []composeBox
		if err := x.surely(j, k.cl, func() (err error) { boxes, err = x.states(ctx, j, k); return err }); err != nil {
			return err
		}
		waits := slices.ContainsFunc(boxes, func(b composeBox) bool { s, _ := b.does(); return s == SvcChecking })
		long := time.Since(began)
		if long > watchRun && (!waits || long > healthWait) || x.ctx.Err() != nil {
			if waits {
				x.note(j, "Some of it still starts: its health checks have not said yes so far.")
			}
			return x.surely(j, k.cl, func() error { return x.look(ctx, j, k) })
		}
		select {
		case <-time.After(composeStep):
		case <-x.ctx.Done():
		}
	}
}

// look reads the states once more, and says of each service that does not
// work why, with the end of its log.
func (x *Compose) look(ctx context.Context, j *composeJob, k *composeCheck) error {
	boxes, err := x.states(ctx, j, k)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*askFor)
	defer cancel()
	for _, b := range boxes {
		state, exit := b.does()
		if state == SvcDone || state == SvcWaiting {
			continue
		}
		var more struct {
			RestartCount int
			State        struct {
				OOMKilled bool
				Error     string
				ExitCode  int
			}
		}
		if err := k.cl.Get(ctx, "/containers/"+b.ID+"/json", nil, &more); lost(err) {
			return err
		} else if err != nil {
			continue
		}
		why := ""
		switch {
		case more.State.OOMKilled && state != SvcRunning:
			why = "It used more memory than its limit allows, so it was ended."
		case b.State == "restarting" || more.RestartCount > 0 && state != SvcChecking:
			code := more.State.ExitCode
			why = "It ends again and again, and Docker starts it each time."
			if b.State == "restarting" {
				exit = &code
				why = fmt.Sprintf("It ends with exit code %d again and again, and Docker starts it each time.", code)
			}
		case state == SvcFailed && exit != nil:
			why = fmt.Sprintf("It ended with exit code %d.", *exit)
		case state == SvcFailed && b.State == "running":
			why = "It runs, but its health check says no."
		case state == SvcFailed:
			why = "It ended."
		default:
			continue
		}
		var log []LogLine
		if box, err := ctlInspect(ctx, k.cl, b.ID); err == nil {
			if logs, err := x.Control.lastLines(ctx, k.cl, box, logsQuery{tail: runLogLines}); err == nil {
				log = logs.Lines
				for i := range log {
					log[i].Text = j.secret(log[i].Text)
				}
			}
		}
		x.set(j, func(j *ComposeJob) {
			for i := range j.Services {
				if s := &j.Services[i]; s.Name == b.service() {
					s.State, s.Error = SvcFailed, why
					if s.Exit = exit; log != nil {
						s.Log = log
					}
				}
			}
		})
	}
	// What was never started: because of what it waits for.
	x.set(j, func(j *ComposeJob) {
		bad := map[string]bool{}
		for _, s := range j.Services {
			bad[s.Name] = s.State == SvcFailed || s.State == SvcWaiting
		}
		for i := range j.Services {
			s := &j.Services[i]
			if s.State != SvcWaiting || len(s.Containers) == 0 {
				continue
			}
			for _, need := range k.needsOf(s.Name) {
				if bad[need] {
					s.Error = "It was not started, as it waits for " + need + "."
					break
				}
			}
		}
	})
	return nil
}

func (k *composeCheck) needsOf(service string) []string {
	for _, s := range k.plan.Services {
		if s.Name == service {
			return s.Needs
		}
	}
	return nil
}

// dropOff removes the containers of services that are not on any more: a
// profile was switched off.
func (x *Compose) dropOff(ctx context.Context, j *composeJob, k *composeCheck) {
	now, err := x.snapshot(ctx, k.cl, k.plan.Name)
	if err != nil {
		return
	}
	if x.ours(k.plan.Name, now) != nil {
		return
	}
	off := slices.DeleteFunc(now.boxes, func(b composeBox) bool { return k.on[b.service()] != nil || k.all[b.service()] == nil })
	if len(off) == 0 {
		return
	}
	if err := x.removeBoxes(ctx, k.cl, off); err != nil {
		x.note(j, "Not everything that is switched off could be removed: "+x.Control.explain(err).Refusal.Error)
	}
}

// removeBoxes stops and removes containers, those that others need last. With
// them go the volumes without a name that were made for them.
func (x *Compose) removeBoxes(ctx context.Context, cl *Client, boxes []composeBox) error {
	left := slices.Clone(boxes)
	for len(left) > 0 {
		needed := map[string]bool{}
		for _, b := range left {
			for need := range strings.SplitSeq(b.Labels[labelNeeds], ",") {
				if need, _, _ = strings.Cut(need, ":"); need != b.service() {
					needed[need] = true
				}
			}
		}
		var now, later []composeBox
		for _, b := range left {
			if needed[b.service()] {
				later = append(later, b)
			} else {
				now = append(now, b)
			}
		}
		if len(now) == 0 { // a circle, by hand
			now, later = later, nil
		}
		errs := make([]error, len(now))
		var wg sync.WaitGroup
		for i, b := range now {
			wg.Go(func() { errs[i] = removeBox(ctx, cl, b.ID) })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			for _, e := range errs {
				if e != nil {
					return e
				}
			}
		}
		left = later
	}
	return nil
}

func removeBox(ctx context.Context, cl *Client, id string) error {
	ask, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	b, err := ctlInspect(ask, cl, id)
	if IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	slow, cancel := context.WithTimeout(ctx, stopGrace(b)+askFor)
	defer cancel()
	if err := cl.Do(slow, http.MethodPost, "/containers/"+id+"/stop", nil, nil, nil); err != nil && !IsNotFound(err) {
		return err
	}
	// Force is for one that Docker started again in between.
	err = cl.Do(slow, http.MethodDelete, "/containers/"+id, url.Values{"v": {"1"}, "force": {"1"}}, nil, nil)
	if IsNotFound(err) || err != nil && strings.Contains(err.Error(), "already in progress") {
		return nil
	}
	return err
}

// ConfirmComposeRemove is the 409 body of a removal that was not confirmed.
type ConfirmComposeRemove struct {
	Error      string                `json:"error"`
	Code       string                `json:"code"` // confirm_needed
	Confirm    string                `json:"confirm"`
	Expires    time.Time             `json:"expires"`
	Project    string                `json:"project"`
	Containers []string              `json:"containers"`
	Networks   []string              `json:"networks"`
	Volumes    []ComposeRemoveVolume `json:"volumes"`
}

// ComposeRemoveVolume is a volume of the project. Only one that is asked for
// Goes.
type ComposeRemoveVolume struct {
	Name string `json:"name"`
	Goes bool   `json:"goes"`
}

// remove takes a project away: its containers, networks and files here, and
// those of its volumes that were named. Without the token for exactly that, it
// says what would go.
func (x *Compose) remove(ctx context.Context, name string, volumes []string, token, by string) (*ConfirmComposeRemove, ComposeJob, error) {
	none := ComposeJob{}
	if _, err := x.notes(name); err != nil {
		return nil, none, err
	}
	cl, err := x.Control.client()
	if err != nil {
		return nil, none, err
	}
	now, err := x.snapshot(ctx, cl, name)
	if err != nil {
		return nil, none, err
	}
	if x.ours(name, now) != nil {
		now = composeBefore{} // somebody else's project of that name
	}
	ask := &ConfirmComposeRemove{Code: "confirm_needed", Project: name, Containers: []string{}, Networks: orEmpty(now.networks), Volumes: []ComposeRemoveVolume{}}
	target := fmt.Sprintf("compose remove %q", name)
	for _, b := range now.boxes {
		ask.Containers = append(ask.Containers, b.name())
		target += fmt.Sprintf(" %q", b.ID)
	}
	slices.Sort(ask.Containers)
	for _, v := range now.volumes {
		goes := slices.Contains(volumes, v)
		ask.Volumes = append(ask.Volumes, ComposeRemoveVolume{v, goes})
		target += fmt.Sprintf(" %q %v", v, goes)
	}
	for _, v := range volumes {
		if !slices.Contains(now.volumes, v) {
			return nil, none, ctlRefuse(http.StatusNotFound, "not_found", "%s has no volume %s.", name, v)
		}
	}
	ok, err := x.tokens.Take(x.Control.Now(), token, target)
	if err != nil {
		return nil, none, err
	}
	if !ok {
		ask.Confirm, ask.Expires = x.tokens.Issue(x.Control.Now(), target)
		ask.Error = fmt.Sprintf("This removes the project %s: its containers, its networks and its files in ferrybox. Send the request again with ?confirm=<token>.", name)
		return ask, none, nil
	}
	j := &composeJob{by: by}
	j.Kind, j.Project, j.State = ComposeRemove, name, ComposeRemoving
	job, err := x.begin(j, func(ctx context.Context) {
		base := context.WithoutCancel(ctx)
		err := x.surely(j, cl, func() error { return x.takeAway(base, cl, name, now, volumes) })
		switch {
		case lost(err):
			x.unknown(j, err, "in the middle of this, so ferrybox does not know what of "+name+" is gone. Remove it once more when it answers again.")
			return
		case err != nil:
			x.finish(j, ComposeFailed, err)
			return
		}
		x.finish(j, ComposeRemoved, nil)
	})
	return nil, job, err
}

func (x *Compose) takeAway(ctx context.Context, cl *Client, name string, now composeBefore, volumes []string) error {
	if err := x.removeBoxes(ctx, cl, now.boxes); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*askFor)
	defer cancel()
	for _, n := range now.networks {
		if err := cl.Do(ctx, http.MethodDelete, "/networks/"+url.PathEscape(n), nil, nil, nil); lost(err) {
			return err
		} else if err != nil && !IsNotFound(err) {
			return ctlRefuse(http.StatusConflict, "in_use", "The containers are gone, but the network %s is still in use: %s", n, x.Control.words(err.Error()))
		}
	}
	for _, v := range volumes {
		if err := cl.Do(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(v), nil, nil, nil); lost(err) {
			return err
		} else if err != nil && !IsNotFound(err) {
			return ctlRefuse(http.StatusConflict, "in_use", "The containers are gone, but the volume %s could not be removed: %s", v, x.Control.words(err.Error()))
		}
	}
	if err := os.RemoveAll(x.home(name)); err != nil {
		x.Control.log.Error("docker: removing a project's files", "project", name, "err", err)
		return ctlRefuse(http.StatusInternalServerError, "internal", "All of it is gone but its files in ferrybox. ferrybox's log says why.")
	}
	return nil
}

func projectLink(name string) string { return "/docker/containers?project=" + url.QueryEscape(name) }

// finish ends a job, and writes the timeline.
func (x *Compose) finish(j *composeJob, state string, why error) {
	now := x.Control.Now().UTC()
	x.mu.Lock()
	j.State, j.Ended, j.Cancellable, j.Waits = state, &now, false, ""
	if why != nil {
		e := x.Control.explain(why)
		j.Error, j.Code, j.quiet = e.Refusal.Error, e.Code, e.Refusal.Error
		if said := (composeSaid{}); errors.As(why, &said) {
			j.Error, j.quiet = x.Control.words(j.secret(j.Error)), x.Control.words(j.every(j.Error))
		}
	}
	quiet := j.quiet
	v := j.view()
	x.mu.Unlock()
	x.Control.Engine.Refresh()

	doing := map[string]string{ComposeUp: "starting", ComposeEdit: "changing", ComposeUpdate: "updating", ComposeStart: "starting", ComposeRemove: "removing"}[v.Kind]
	did := map[string][3]string{ComposeUp: {"Started the project from a compose file", "Could not start the project from a compose file", "Cancelled starting the project"},
		ComposeEdit: {"Changed the project's compose file", "Could not change the project", "Cancelled changing the project"}, ComposeUpdate: {"Updated the project", "Could not update the project", "Cancelled updating the project"},
		ComposeStart: {"Started the project", "Could not start the project", "Cancelled starting the project"}, ComposeRemove: {"Removed the project", "Could not remove the project"}}[v.Kind]
	e := history.Event{Kind: history.Docker, Object: v.Project, Result: history.OK, Text: did[0], Link: projectLink(v.Project)}
	switch state {
	case ComposeFailed:
		e.Result, e.Text = history.Failed, did[1]
	case ComposeTrouble:
		e.Result, e.Text = history.Failed, did[0]+", and not all of it works,"
	case ComposeUnknown:
		e.Result, e.Text = history.Failed, "Docker stopped answering while "+doing+" the project"
	case ComposeCancelled:
		e.Result, e.Text = history.Info, did[2]
	}
	e.Text += " " + j.by
	level, args := slog.LevelInfo, []any{"project", v.Project, "state", state}
	if quiet != "" {
		level, args = slog.LevelWarn, append(args, "err", quiet)
	}
	x.Control.log.Log(context.Background(), level, "docker: compose "+v.Kind+" ended", args...)
	if x.Control.History != nil {
		x.Control.History.Record(e)
	}
}

const composeActivity = activity.KindDockerCompose + ":"

// Activity implements activity.Source.
func (x *Compose) Activity() []activity.Item {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := []activity.Item{}
	for _, j := range x.jobs {
		title := map[string]string{ComposeUp: "Start ", ComposeEdit: "Change ", ComposeUpdate: "Update ", ComposeStart: "Start ", ComposeRemove: "Remove "}[j.Kind] + j.Project
		it := activity.Item{ID: composeActivity + j.ID, Kind: activity.KindDockerCompose, Ref: j.ID, Title: title,
			State: activity.Running, Started: j.Started, Updated: j.Started, Link: projectLink(j.Project) + "&job=" + j.ID, Actions: []string{}}
		if j.Cancellable {
			it.Actions = append(it.Actions, activity.Cancel)
		}
		if j.Ended != nil {
			it.Updated = *j.Ended
		}
		switch j.State {
		case ComposePulling:
			it.Detail = "Downloading"
			var done, total int64
			for _, i := range j.Images {
				done, total = done+i.Done, total+i.Total
			}
			if total > 0 {
				it.Detail = fmt.Sprintf("Downloading, %s of %s", bytesText(done), bytesText(total))
			}
		case ComposeStarting, ComposeWatching:
			up := 0
			for _, s := range j.Services {
				if s.State == SvcRunning || s.State == SvcDone {
					up++
				}
			}
			it.Detail = fmt.Sprintf("Starting, %d of %d ready", up, len(j.Services))
		case ComposeRemoving:
			it.Detail = "Stopping and removing it"
		case ComposeRunning:
			it.State, it.Detail = activity.Done, "It runs"
		case ComposeRemoved:
			it.State, it.Link = activity.Done, "/docker/containers"
		case ComposeCancelled:
			it.State = activity.Stopped
			if n := len(j.Made.Containers); n > 0 {
				it.Detail = "What was made by then is still there"
			}
		case ComposeTrouble, ComposeFailed, ComposeUnknown:
			it.State, it.Detail = activity.Failed, j.quiet
		}
		if j.Waits != "" {
			it.Detail = j.Waits
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source.
func (x *Compose) Act(_ context.Context, id, action string) error {
	job, ok := strings.CutPrefix(id, composeActivity)
	if !ok {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	if action != activity.Cancel {
		return fmt.Errorf("%w: %s", activity.ErrAction, action)
	}
	switch _, err := x.cancel(job); err {
	case nil:
		return nil
	case error(errNoComposeJob):
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	default:
		return fmt.Errorf("%w: %v", activity.ErrAction, err)
	}
}
