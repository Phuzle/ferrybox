package monitor

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/history"
	keystore "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

const (
	uploadFor  = 15 * time.Minute // 3 MB over a poor connection
	installFor = 5 * time.Minute
	firstFor   = 75 * time.Second // the first sample of 15 seconds comes sooner
	firstEvery = 3 * time.Second
	keepJob    = time.Hour
)

// job is a Job that is or was run. s.mu guards it.
type job struct {
	Job
	host    string
	updated time.Time
	cancel  context.CancelFunc
	stopped bool // by the user
	fixed   bool // root works there now: that is not cut off halfway
	done    chan struct{}
}

var stepTexts = map[string]string{
	stepCheck:  "Check the server",
	stepCopy:   "Copy the program and check it",
	stepUser:   "Create its user",
	stepStart:  "Start it, with its limits",
	stepRead:   "Read the first figures",
	stepLast:   "Collect the last figures",
	stepStop:   "Stop the program",
	stepRemove: "Remove it, its user and its files",
	stepStays:  "Take your rules away: others use the program, so it stays",
}

// working says whether something is being switched on a host.
func (s *Service) working(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[host]
	return j != nil && j.State == StepRunning
}

func (s *Service) job(host string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[host]
	if j == nil {
		return Job{}, false
	}
	return j.copy(), true
}

func (j *job) copy() Job {
	out := j.Job
	out.Steps = slices.Clone(j.Steps)
	return out
}

// start begins a job. do gets a context that ends with the job.
func (s *Service) start(host, kind string, steps []string, do func(ctx context.Context, j *job) error) (Job, error) {
	id := make([]byte, 8)
	rand.Read(id)
	now := s.now().UTC()
	j := &job{host: host, updated: now, done: make(chan struct{})}
	j.Job = Job{ID: hex.EncodeToString(id), Kind: kind, State: StepRunning, Began: now}
	for _, x := range steps {
		text := stepTexts[x]
		if kind == JobUpdate && x == stepUser {
			text = "Look after its user and folders"
		}
		j.Steps = append(j.Steps, Step{x, text, StepWaiting})
	}
	s.mu.Lock()
	switch old := s.jobs[host]; {
	case s.stopped:
		s.mu.Unlock()
		return Job{}, refuse(http.StatusServiceUnavailable, "stopping", "ferrybox is stopping.")
	case old != nil && old.State == StepRunning:
		s.mu.Unlock()
		return Job{}, refuse(http.StatusConflict, "busy", "Monitoring of %s is being switched right now.", host)
	}
	s.jobs[host] = j
	s.wg.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(s.ctx)
	s.mu.Lock()
	j.cancel = cancel
	out := j.copy()
	s.mu.Unlock()
	if b := s.box(host); b != nil {
		b.mu.Lock()
		if b.flight != nil {
			b.flight.cancel(errAgain) // it would only be in the way
		}
		b.mu.Unlock()
	}
	s.changed()
	go func() {
		defer s.wg.Done()
		defer cancel()
		err := take(ctx, s.gate(host))
		if err == nil {
			err = do(ctx, j)
			<-s.gate(host)
		}
		s.finish(j, err)
		close(j.done)
		s.poke()
	}()
	return out, nil
}

// reckon changes the steps that are still to come.
func (s *Service) reckon(j *job, steps ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.Steps = slices.DeleteFunc(j.Steps, func(x Step) bool { return x.State == StepWaiting })
	for _, x := range steps {
		j.Steps = append(j.Steps, Step{x, stepTexts[x], StepWaiting})
	}
}

// step begins a step; those before it are done.
func (s *Service) step(j *job, id string) {
	s.mu.Lock()
	i := slices.IndexFunc(j.Steps, func(x Step) bool { return x.ID == id })
	if i < 0 || j.Steps[i].State != StepWaiting {
		s.mu.Unlock()
		return
	}
	for k := range j.Steps[:i] {
		j.Steps[k].State = StepDone
	}
	j.Steps[i].State = StepRunning
	j.updated = s.now().UTC()
	s.mu.Unlock()
	s.changed()
}

func (s *Service) prompt(j *job) func(*Prompt) {
	return func(p *Prompt) {
		s.mu.Lock()
		j.Prompt = p
		j.updated = s.now().UTC()
		s.mu.Unlock()
		s.changed()
	}
}

// finish ends a job, and says so in Activity's history.
func (s *Service) finish(j *job, err error) {
	now := s.now().UTC()
	s.mu.Lock()
	j.Ended, j.updated, j.Prompt, j.State = &now, now, nil, StepDone
	last := StepDone
	if err != nil {
		j.State, last = StepFailed, StepFailed
		j.Error, j.Code = s.said(j, err)
	}
	for i := range j.Steps {
		switch j.Steps[i].State {
		case StepRunning:
			j.Steps[i].State = last
		case StepWaiting:
			if err == nil {
				j.Steps[i].State = StepDone
			}
		}
	}
	kind, host, said, stopped, closing := j.Kind, j.host, j.Error, j.stopped, s.stopped
	s.mu.Unlock()
	s.changed()
	if closing && err != nil {
		return
	}
	e := history.Event{Kind: history.Change, Object: host, Result: history.OK, Link: pageOf(host)}
	e.Text = map[string]string{JobOn: "Switched monitoring on", JobOff: "Switched monitoring off", JobUpdate: "Updated the monitoring program"}[kind]
	if err != nil {
		e.Result, e.Detail = history.Failed, said
		e.Text = map[string]string{JobOn: "Switching monitoring on failed", JobOff: "Switching monitoring off failed", JobUpdate: "Updating the monitoring program failed"}[kind]
		if stopped {
			e.Result = history.Info
		}
		s.log.Warn("monitor: a job failed", "host", host, "kind", kind, "err", said)
	}
	s.record(e)
}

// said is a job's error for people. s.mu is held.
func (s *Service) said(j *job, err error) (text, code string) {
	var r *refusal
	var e *sshError
	var in *installError
	switch {
	case j.stopped:
		return "You stopped it.", "stopped_by_you"
	case s.stopped:
		return "ferrybox was stopped meanwhile.", "stopping"
	case errors.As(err, &r):
		return r.Refusal.Error, r.Code
	case errors.As(err, &in):
		return in.Error(), "failed"
	case errors.Is(err, sshm.ErrDismissed):
		return "It needs your sudo password once, and you did not give it. Nothing was changed.", "no_password"
	case errors.Is(err, sshm.ErrExpired):
		return "Nobody answered the question for the sudo password. Nothing was changed.", "no_password"
	case errors.Is(err, errWrongPassword):
		return "sudo did not take that password. Nothing was changed.", "wrong_password"
	case errors.Is(err, errNotAllowed):
		return "sudo on " + j.host + " does not let this user become root. Nothing was changed.", CodeNoRoot
	case errors.As(err, &e), errors.Is(err, context.DeadlineExceeded), errors.Is(err, errGarbage), errors.Is(err, errCut), errors.Is(err, errTooMuch):
		code, why := sshProblem(j.host, err)
		return why + ".", code
	case errors.Is(err, errMissing):
		return "The program is not there, although it was just put there.", CodeMissing
	}
	return clean(err.Error(), 300), "failed"
}

// installError is a root script that failed: said is what it says for people.
type installError struct {
	host string
	said string
}

func (e *installError) Error() string {
	return "On " + e.host + ": " + strings.TrimSuffix(sshReason(e.said), ".") + "."
}

// SwitchOn puts the probe on a server, or a newer one, or switches the part
// for health checks (nil: as it is). It answers when the job began.
func (s *Service) SwitchOn(ctx context.Context, host string, health *bool) (Job, error) {
	address, err := s.known(host)
	if err != nil {
		return Job{}, err
	}
	if s.Scripts == nil || s.Binary == nil {
		return Job{}, refuse(http.StatusConflict, CodeNoProbe, "This build of ferrybox has no probe in it. Releases have it.")
	}
	b := s.box(host)
	kind := JobOn
	if b != nil && !b.off() {
		kind = JobUpdate
	}
	if n := len(s.all()); b == nil && n >= mostHosts {
		return Job{}, refuse(http.StatusConflict, "too_many", "ferrybox keeps figures of at most %d servers. Remove the history of one that you do not need.", mostHosts)
	}
	return s.start(host, kind, []string{stepCheck, stepCopy, stepUser, stepStart, stepRead}, func(ctx context.Context, j *job) error {
		return s.switchOn(ctx, j, host, address, health)
	})
}

// known gives what host leads to by the ssh settings.
func (s *Service) known(host string) (string, error) {
	if sshm.ValidHost(host) != nil {
		return "", refuse(http.StatusBadRequest, "bad_host", "That is not the name of a host.")
	}
	if s.SSHHosts == nil {
		return "", nil
	}
	hosts, ok := s.SSHHosts()
	if !ok {
		return "", refuse(http.StatusServiceUnavailable, "starting", "ferrybox is still reading your ssh settings. Try again in a moment.")
	}
	address, there := hosts[host]
	if !there {
		return "", refuse(http.StatusNotFound, CodeUnknown, "%s is not in your ssh settings.", host)
	}
	return address, nil
}

func (s *Service) switchOn(ctx context.Context, j *job, host, address string, wantsHealth *bool) error {
	s.step(j, stepCheck)
	l, err := s.lookAt(ctx, host)
	if err != nil {
		return err
	}
	if !l.Can {
		return refuse(http.StatusConflict, l.Code, "%s", l.Reason)
	}
	if other := s.sameServer(host, l); other != "" {
		return refuse(http.StatusConflict, CodeSame, "%s is the same server as %s, which is monitored already.", host, other)
	}
	health := l.Check.Health
	if wantsHealth != nil {
		health = *wantsHealth
	}
	if health && !l.Docker && wantsHealth == nil {
		health = false
	}
	if health && !l.Docker {
		return refuse(http.StatusConflict, "no_docker", "There is no Docker on %s, so there are no health checks to ask for.", host)
	}
	keep := s.keeps(l)
	data, sum, ok := s.binary(l.Arch)
	if !ok && !keep {
		return refuse(http.StatusConflict, CodeNoProbe, "This build of ferrybox has no probe in it for %s.", l.Arch)
	}
	// The password first: then nothing is there if it does not come.
	var password []byte
	if l.Root == "password" {
		if password, err = s.password(ctx, host, l.User, s.prompt(j)); err != nil {
			return err
		}
		defer keystore.Wipe(password)
	}
	in := Install{User: l.User, Health: health, Seat: s.seat, Keep: keep, Shared: s.shares(host, l.head)}
	if keep {
		s.reckon(j, stepUser, stepRead)
		s.mu.Lock()
		j.Steps[1].Text = "Make a place for your rules: the program is there already"
		s.mu.Unlock()
		s.step(j, stepUser)
		if !selfupdate.Same(l.head.Version, s.Version) {
			sum = "" // another one than ours
		}
	} else {
		if b := s.box(host); b != nil && !b.off() && l.head != nil {
			// What it has told since the last visit was told by the rules that
			// it is about to put away.
			if err := s.collect(ctx, b, host); err != nil && ctx.Err() != nil {
				return ctx.Err()
			}
		}
		s.step(j, stepCopy)
		in.SHA256 = sum
		if in.Dir, err = s.upload(ctx, host, data); err != nil {
			return err
		}
		defer s.dropUpload(ctx, host, in.Dir)
	}
	if err := s.root(ctx, j, host, l, password, s.Scripts.Install(in)); err != nil {
		return err
	}
	keystore.Wipe(password)
	b, err := s.adopt(ctx, host, address, sum)
	if err != nil {
		return err
	}
	s.step(j, stepRead)
	return s.first(ctx, b, host)
}

// sameServer is the monitored host that is the server that was looked at.
func (s *Service) sameServer(host string, l seen) string {
	if l.head == nil || l.head.Key == "" {
		return ""
	}
	for _, b := range s.all() {
		b.mu.Lock()
		name, key := b.row.host, ""
		if b.row.off == nil && !b.gone && b.known.Head != nil {
			key = b.known.Head.Key
		}
		b.mu.Unlock()
		if name != host && key == l.head.Key {
			return name
		}
	}
	return ""
}

var uploadDir = regexp.MustCompile(`(?m)^ferrybox-upload (/[A-Za-z0-9._/-]{1,200}/ferrybox-probe\.[A-Za-z0-9]{6,20})$`)

// uploadScript takes the program from its input into a new folder that only
// this user can use. Nothing is left of one that was cut off.
const uploadScript = `size=%d; umask 077
d=$(mktemp -d "${TMPDIR:-/tmp}/ferrybox-probe.XXXXXXXXXX") || exit 1
trap 'rm -rf "$d"; exit 1' HUP INT TERM PIPE
if cat > "$d/` + Upload + `" && [ "$(wc -c < "$d/` + Upload + `")" -eq $size ]; then
	printf '\nferrybox-upload %%s\n' "$d"
else rm -rf "$d"; exit 1; fi
`

// upload takes the program to host, and gives the folder that it is in.
func (s *Service) upload(ctx context.Context, host string, data []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, uploadFor)
	defer cancel()
	out, err := s.ssh().text(ctx, host, fmt.Sprintf(uploadScript, len(data)), bytes.NewReader(data))
	m := uploadDir.FindStringSubmatch(out)
	switch {
	case err != nil:
		var e *sshError
		if errors.As(err, &e) && e.code != 255 && e.code > 0 {
			return "", &installError{host, e.said}
		}
		return "", err
	case m == nil || strings.Contains(m[1], ".."):
		return "", errGarbage
	}
	return m[1], nil
}

// dropUpload removes the folder again, also when the job was stopped.
func (s *Service) dropUpload(ctx context.Context, host, dir string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := s.ssh().text(ctx, host, "rm -rf -- '"+dir+"'", nil); err != nil {
		s.log.Warn("monitor: the uploaded program could not be removed again", "host", host, "folder", dir, "err", err)
	}
}

// root has root run a script, and follows its steps.
func (s *Service) root(ctx context.Context, j *job, host string, l seen, password []byte, script string) error {
	ctx, cancel := context.WithTimeout(ctx, installFor)
	defer cancel()
	r, w := io.Pipe()
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		lines := bufio.NewScanner(r)
		for lines.Scan() {
			if step, ok := s.Scripts.Step(lines.Text()); ok {
				s.step(j, step)
			}
		}
		_, _ = io.Copy(io.Discard, r)
	}()
	fix := func(v bool) { s.mu.Lock(); j.fixed = v; s.mu.Unlock() }
	fix(true)
	defer fix(false)
	out := &limited{most: mostText, also: w}
	err := s.asRoot(ctx, host, l.Root, password, script, out)
	w.Close()
	<-followed
	var e *sshError
	if errors.As(err, &e) && e.code != 255 && e.code > 0 {
		return &installError{host, e.said}
	}
	return err
}

// adopt has a server in the list from now on.
func (s *Service) adopt(ctx context.Context, host, address, sum string) (*box, error) {
	now := s.now().UTC()
	b := s.box(host)
	if b == nil {
		r := row{host: host, file: newFile(), address: address, since: now}
		var err error
		if b, err = s.open(ctx, r); err != nil {
			return nil, err
		}
		if err := s.list.save(ctx, r); err != nil {
			b.db.Close()
			_ = dropFile(b.path)
			return nil, fmt.Errorf("saving: %w", err)
		}
		s.mu.Lock()
		s.boxes[host] = b
		s.mu.Unlock()
	}
	b.mu.Lock()
	r := b.row
	if r.off != nil {
		r.off, r.since = nil, now
	}
	r.address = address
	b.mu.Unlock()
	if err := s.list.save(ctx, r); err != nil {
		return nil, fmt.Errorf("saving: %w", err)
	}
	b.mu.Lock()
	b.row = r
	b.known.Sum = sum
	// The user says that it is this server: no question whether it is the
	// same as before.
	b.known.Address = ""
	b.trouble, b.fails, b.gone, b.next = nil, 0, false, now.Add(watchEvery)
	b.sentID = ""
	k := b.known
	b.mu.Unlock()
	return b, saveKnown(ctx, b.st.conn, k)
}

// first waits for figures that are newer than the start of the probe. The
// install was good when they do not come at once: the visits go on.
func (s *Service) first(ctx context.Context, b *box, host string) error {
	until := time.Now().Add(firstFor)
	for {
		err := s.collect(ctx, b, host)
		b.mu.Lock()
		h, l := b.known.Head, b.known.Last
		b.mu.Unlock()
		if err == nil && h != nil && l != nil && !when(l.At).Before(h.Started.Truncate(time.Second)) {
			return nil
		}
		var stopped *stoppedError
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil && !errors.As(err, &stopped) && !errors.Is(err, errCut):
			return err
		case time.Now().After(until):
			if err == nil {
				return nil // it runs, and its figures will come
			}
			return err
		}
		select {
		case <-time.After(s.pace(firstEvery)):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// pace is a wait, shorter in tests.
func (s *Service) pace(d time.Duration) time.Duration {
	if s.still {
		return d / 100
	}
	return d
}

// SwitchOff ends the monitoring of a server; keep is to keep its history. The
// probe goes too, unless other ferryboxes use it and it is not to go for
// everyone. forget does not ask the server: it is gone for good. It answers
// when the job began.
func (s *Service) SwitchOff(ctx context.Context, host string, keep, forget, everyone bool) (Job, error) {
	b := s.box(host)
	if b == nil {
		return Job{}, refuse(http.StatusNotFound, "not_monitored", "%s is not monitored.", host)
	}
	if b.off() || forget {
		return s.start(host, JobOff, []string{stepRemove}, func(ctx context.Context, j *job) error {
			s.mu.Lock()
			j.Steps[0].Text = "Remove what is kept here"
			if keep {
				j.Steps[0].Text = "End it here"
			}
			s.mu.Unlock()
			s.step(j, stepRemove)
			return s.letGo(ctx, b, host, keep)
		})
	}
	if _, err := s.known(host); err != nil {
		return Job{}, err
	}
	if s.Scripts == nil {
		return Job{}, refuse(http.StatusConflict, CodeNoProbe, "This build of ferrybox has no probe in it, and cannot remove one either. Releases can.")
	}
	return s.start(host, JobOff, []string{stepLast, stepStop, stepRemove}, func(ctx context.Context, j *job) error {
		s.step(j, stepLast)
		l, err := s.lookAt(ctx, host)
		if err != nil {
			return err
		}
		if l.Root == "none" {
			return refuse(http.StatusConflict, CodeNoRoot, "%s may not become root on %s, which is needed once to remove the program.", l.User, host)
		}
		if keep {
			// What it still has is worth a try; it goes away anyway.
			if err := s.collect(ctx, b, host); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.log.Info("monitor: the last figures could not be collected", "host", host, "err", err)
			}
		}
		var password []byte
		if l.Root == "password" {
			if password, err = s.password(ctx, host, l.User, s.prompt(j)); err != nil {
				return err
			}
			defer keystore.Wipe(password)
		}
		script := s.Scripts.Remove()
		if h := l.head; h != nil && h.Seats && !everyone {
			script = s.Scripts.Leave(s.seat, s.shares(host, h))
			if len(h.Others) > 0 {
				s.reckon(j, stepStays)
			}
		}
		if err := s.root(ctx, j, host, l, password, script); err != nil {
			return err
		}
		return s.letGo(ctx, b, host, keep)
	})
}

// letGo ends the monitoring here.
func (s *Service) letGo(ctx context.Context, b *box, host string, keep bool) error {
	if !keep {
		return s.drop(b, host)
	}
	now := s.now().UTC()
	for _, kind := range []string{EventSilent, EventStopped} {
		if o, there, err := b.st.open(ctx, kind); err != nil {
			return err
		} else if there {
			if err := b.st.end(ctx, o, kind, now); err != nil {
				return err
			}
		}
	}
	b.mu.Lock()
	r := b.row
	r.off = &now
	b.mu.Unlock()
	if err := s.list.save(ctx, r); err != nil {
		return fmt.Errorf("saving: %w", err)
	}
	b.mu.Lock()
	b.row, b.trouble, b.next = r, nil, time.Time{}
	b.mu.Unlock()
	return nil
}

// drop removes a server's history, and the server from the list.
func (s *Service) drop(b *box, host string) error {
	if err := s.list.remove(context.WithoutCancel(s.ctx), host); err != nil {
		return fmt.Errorf("removing it from the list: %w", err)
	}
	s.mu.Lock()
	delete(s.boxes, host)
	s.mu.Unlock()
	err := errors.Join(b.db.Close(), dropFile(b.path))
	s.changed()
	if err != nil {
		return fmt.Errorf("removing %s: %w", filepath.Base(b.path), err)
	}
	return nil
}

// Activity implements activity.Source: jobs, also the last one of each host.
func (s *Service) Activity() []activity.Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []activity.Item
	for host, j := range s.jobs {
		if j.Ended != nil && s.now().Sub(*j.Ended) > keepJob {
			continue
		}
		it := activity.Item{ID: "monitor:" + host, Kind: activity.KindMonitor, Ref: host, Started: j.Began, Updated: j.updated, Link: pageOf(host), Actions: []string{}}
		it.Title = map[string]string{JobOn: "Switch monitoring on for ", JobOff: "Switch monitoring off for ", JobUpdate: "Update monitoring on "}[j.Kind] + host
		switch {
		case j.State == StepDone:
			it.State = activity.Done
		case j.stopped:
			it.State, it.Detail = activity.Stopped, j.Error
		case j.State == StepFailed:
			it.State, it.Detail = activity.Failed, j.Error
		default:
			it.State = activity.Running
			if !j.fixed {
				it.Actions = []string{activity.Cancel}
			}
			for _, x := range j.Steps {
				if x.State == StepRunning {
					it.Detail = x.Text
				}
			}
			if j.Prompt != nil {
				it.State, it.Detail = activity.Waiting, j.Prompt.Text
			}
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source.
func (s *Service) Act(_ context.Context, id, action string) error {
	host, ok := strings.CutPrefix(id, "monitor:")
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[host]
	switch {
	case !ok || j == nil:
		return activity.ErrUnknown
	case action != activity.Cancel || j.State != StepRunning || j.cancel == nil || j.fixed:
		return activity.ErrAction
	}
	j.stopped = true
	j.cancel()
	return nil
}
