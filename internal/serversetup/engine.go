package serversetup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/rotate"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

const (
	guardSeconds = 90 // plugins/README.md: the server's own wait
	// guardSlack is what the server may need on top to put everything back.
	guardSlack = 45 * time.Second
	// proofNeeds is how much of the guard's time a proof login must have:
	// the word has to reach the server before the time is up.
	proofNeeds = 20
	// lostFor is how long ferrybox looks for a server that it lost (one
	// that restarts, say) before it leaves the rest to a resume.
	lostFor = 10 * time.Minute
	// restartedFor is how old a run may be for ferrybox to go on with it by
	// itself after it was restarted.
	restartedFor = time.Hour
)

var (
	// errHalt is what a test's hook returns to stop dead, as if the daemon
	// had been killed: nothing more is saved, nothing more is asked.
	errHalt      = errors.New("halted by a test")
	errCancelled = errors.New("cancelled")
)

// endError ends a run in a state, in words for the user.
type endError struct{ state, text string }

func (e *endError) Error() string { return e.text }

func failed(format string, args ...any) error {
	return &endError{RunFailed, fmt.Sprintf(format, args...)}
}

// work is one stretch of work on a run.
type work struct {
	s *Service
	// ctx ends when the user cancels or the daemon stops, hard only when the
	// daemon stops. What must come to its end (a guarded step, a step that
	// the server is in) uses hard.
	ctx, hard context.Context
	cancel    context.CancelFunc
	key       keys.Key
	// resumed: the user asked to go on. attached: ferrybox was restarted.
	resumed, attached bool

	srv server
	// dropped: the login that was open when the step began is gone. A
	// guarded change is never kept then.
	dropped bool
	noted   map[string]bool // in the server's setup.json

	mu     sync.Mutex
	run    Run
	halted bool
	asks   map[*sshm.AskpassRun]bool
	saved  time.Time
}

func (w *work) at(point string) error {
	if w.s.hook == nil {
		return nil
	}
	err := w.s.hook(point)
	if errors.Is(err, errHalt) {
		w.mu.Lock()
		w.halted = true
		w.mu.Unlock()
	}
	return err
}

// change changes the run and saves it.
func (w *work) change(f func(r *Run)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.halted {
		return errHalt
	}
	was, stood := w.run.State, make([]string, len(w.run.Steps))
	for i, st := range w.run.Steps {
		stood[i] = st.State
	}
	f(&w.run)
	if w.run.State != RunRunning {
		w.run.Stopping = false
	}
	w.saved = w.s.Now()
	if err := w.s.repo.save(context.WithoutCancel(w.hard), &w.run); err != nil {
		return fmt.Errorf("ferrybox could not save its place, so it stopped here: %w", err)
	}
	if w.run.State != was {
		w.s.changed(ChangeRun)
	} else {
		for i, st := range w.run.Steps {
			if st.State != stood[i] {
				w.s.changed(ChangeStep)
				break
			}
		}
	}
	return nil
}

func (w *work) view() Run {
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.run
	r.Steps = slices.Clone(r.Steps)
	return r
}

func (w *work) step(i int) Step {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.run.Steps[i]
}

func (w *work) unitOf(i int) unitOf {
	st := w.step(i)
	return unitOf{run: w.run.ID, step: st.ID, attempt: st.attempt}
}

// say adds a line of ferrybox's own to a step's log.
func (w *work) say(i int, format string, args ...any) {
	st := w.step(i)
	text := "ferrybox: " + cleanLine(fmt.Sprintf(format, args...), 600) + "\n"
	n, err := w.s.logs.write(w.run.ID, st.ID, st.kept, text)
	if err != nil {
		w.s.log.Warn("server setup: cannot write the log", "run", w.run.ID, "err", err)
		return
	}
	w.change(func(r *Run) { r.Steps[i].kept = n })
}

func (w *work) end(i int, state, detail string) error {
	w.s.log.Info("server setup", "run", w.run.ID, "host", w.run.Host, "step", w.step(i).ID, "state", state, "detail", detail)
	return w.change(func(r *Run) {
		st := &r.Steps[i]
		st.State, st.Detail = state, detail
		st.Ended = nil
		if state != StepUnknown {
			t := w.s.Now().UTC()
			st.Ended = &t
		}
	})
}

// all does the run and saves how it ended.
func (w *work) all() {
	err := w.steps()
	if w.srv != nil {
		w.srv.Close()
	}
	w.mu.Lock()
	halted := w.halted
	w.mu.Unlock()
	if halted || w.hard.Err() != nil {
		return // as it is: the next start looks at the server
	}
	state, text := RunDone, ""
	var end *endError
	switch {
	case err == nil:
	case errors.Is(err, errCancelled):
		state = RunCancelled
	case errors.As(err, &end):
		state, text = end.state, end.text
	case isLost(err):
		state, text = RunInterrupted, "the connection to the server was lost: "+cleanError(err)
	default:
		state, text = RunFailed, cleanError(err)
	}
	if err := w.change(func(r *Run) {
		t := w.s.Now().UTC()
		r.State, r.Error, r.Ended = state, text, &t
		for i := range r.Steps {
			if r.Steps[i].State == StepRunning && state != RunInterrupted { // nothing saw it to its end
				r.Steps[i].State = StepUnknown
			}
		}
	}); err != nil {
		w.s.log.Error("server setup: cannot save the end", "run", w.run.ID, "err", err)
	}
	w.s.log.Info("server setup ended", "run", w.run.ID, "host", w.run.Host, "state", state, "err", text)
	w.s.ended(w.view())
}

func (w *work) cancelled() bool { return w.ctx.Err() != nil && w.hard.Err() == nil }

// open says whether the server may be in a step, or may have ended it, and
// ferrybox does not know.
func (st Step) open() bool {
	return st.attempt > 0 && (st.State == StepRunning || st.State == StepUnknown)
}

func (w *work) steps() error {
	b := w.run.basis
	fresh := !slices.ContainsFunc(w.run.Steps, func(s Step) bool { return s.attempt > 0 })
	if err := w.first(); err != nil {
		return err
	}
	if err := w.sameServer(fresh); err != nil {
		return err
	}
	for i := range b.Steps {
		if !w.step(i).over() {
			if w.cancelled() && !w.step(i).open() {
				return errCancelled
			}
			if err := w.do(i); err != nil {
				return err
			}
		}
		// Also for a step that was over before a stop.
		if err := w.after(i); err != nil {
			return err
		}
	}
	return nil
}

// first makes the first login of this stretch.
func (w *work) first() error {
	open := slices.ContainsFunc(w.run.Steps, Step.open)
	ctx := w.lookCtx()
	var err error
	if w.srv, err = w.dial(ctx); err == nil {
		return w.mayRoot()
	}
	if w.hard.Err() != nil {
		return err
	}
	if ctx.Err() != nil {
		return errCancelled
	}
	if open || w.attached {
		return w.reconnect(ctx, w.s.Now().Add(lostFor), err)
	}
	return &endError{RunFailed, "ferrybox could not log in, so nothing was changed: " + cleanError(err)}
}

// lookCtx is what the first login and look go by: a guarded step that may be
// under way comes to its end, cancelled or not.
func (w *work) lookCtx() context.Context {
	for i, st := range w.view().Steps {
		if st.open() && w.run.basis.Steps[i].Guarded {
			return w.hard
		}
	}
	return w.ctx
}

func (w *work) mayRoot() error {
	if w.srv.root() {
		return nil
	}
	return failed("this login may not run commands as root there: it needs root, or sudo without a password")
}

// sameServer looks at the server again before anything is changed: the user
// said yes to a plan for the server as it was when ferrybox looked.
func (w *work) sameServer(fresh bool) error {
	ctx := w.lookCtx()
	b := w.run.basis
	l, err := w.srv.probe(ctx, w.s.catalog.paas(b.Steps), w.s.Now())
	if err != nil {
		if ctx.Err() != nil && w.hard.Err() == nil {
			return errCancelled
		}
		return err
	}
	var other []string
	diff := func(what string, same bool) {
		if !same {
			other = append(other, what)
		}
	}
	diff("another machine answers", l.kept.Machine == b.Machine)
	diff("its system", l.OS.ID+" "+l.OS.Version == b.OS)
	if fresh { // later on, the setup itself has changed these
		diff("who logs in", l.Root == b.Root)
		diff("its SSH ports", slices.Equal(l.SSH.Ports, b.Ports))
		diff("its firewall", l.Firewall == b.Firewall)
		for _, st := range b.Steps {
			if p, ok := w.s.catalog.get(st.ID); ok {
				for _, why := range l.paasProblems(p) {
					diff(p.Name+" "+why, false)
				}
			}
		}
		added := func(now, then []string) string {
			return strings.Join(slices.DeleteFunc(now, func(id string) bool { return slices.Contains(then, id) }), ", ")
		}
		if ports := added(ids(l.Listening), b.Listening); ports != "" {
			diff("a service listens on a new port: "+ports, false)
		} else if b.has(pluginFirewall) && l.Steps[pluginFirewall] != "done" {
			// A rule that kept one open is gone.
			var picked []Plugin
			for _, st := range b.Steps {
				if p, ok := w.s.catalog.get(st.ID); ok {
					picked = append(picked, p)
				}
			}
			closed, _ := l.closes(picked)
			ports := added(ids(closed), b.Closes)
			diff("the firewall would close one more port: "+ports, ports == "")
		}
	}
	if len(other) > 0 {
		return failed("the server is not as it was when ferrybox looked at it (%s). Nothing was changed. Look at it again and make a new plan", strings.Join(other, ", "))
	}
	return nil
}

// do takes one step to its end.
func (w *work) do(i int) error {
	b := w.run.basis.Steps[i]
	p, ok := w.s.catalog.get(b.ID)
	if !ok || p.Hash != b.Hash {
		return failed("the scripts of %s changed since you said yes; make a new plan", b.ID)
	}
	again := false
	if w.step(i).open() {
		w.dropped = true // whatever login it began with is gone
		retry, err := w.follow(i, p, true)
		if err != nil || !retry {
			return err
		}
		if w.cancelled() {
			return errCancelled
		}
		again = true
	}
	if p.Guarded {
		// Before anything changes, so that a key or user that does not work
		// is found while nothing can go wrong.
		if err := w.prove(w.ctx); err != nil {
			if w.cancelled() {
				return errCancelled
			}
			if w.hard.Err() != nil {
				return err
			}
			w.end(i, StepFailed, fmt.Sprintf("a new login as %s with only the setup's key did not work, so nothing was changed: %s", w.run.basis.User, cleanError(err)))
			return failed("%s was not started: a new login as %s did not work", p.Name, w.run.basis.User)
		}
	}
	w.dropped = false
	if err := w.change(func(r *Run) {
		st, t := &r.Steps[i], w.s.Now().UTC()
		st.attempt++
		st.State, st.Detail, st.Facts, st.Started, st.Ended = StepRunning, "", map[string]string{}, &t, nil
		st.offset, st.kept = 0, w.s.logs.size(r.ID, st.ID)
	}); err != nil {
		return err
	}
	if again || w.step(i).attempt > 1 {
		w.say(i, "trying again")
	}
	if err := w.at("before start " + b.ID); err != nil {
		return err
	}
	_, err := w.follow(i, p, false)
	return err
}

// follow sees a step to its end and saves that. attach: it was started
// before, by a ferrybox that is gone or a stretch that ended. retry says that
// nothing of the step is left on the server and it can begin again.
func (w *work) follow(i int, p Plugin, attach bool) (retry bool, err error) {
	end, err := w.unit(i, p, attach)
	if err != nil {
		return false, err
	}
	if end == "never" {
		return true, nil
	}
	if p.Guarded {
		state, detail, err := w.guarded(i, end)
		if err != nil {
			return false, err
		}
		if state == StepPutBack && attach && w.resumed {
			w.say(i, "%s", detail)
			return true, nil // what the user asked to try again
		}
		if state != "" {
			if err := w.end(i, state, detail); err != nil {
				return false, err
			}
			if state == StepPutBack {
				return false, failed("%s", detail)
			}
			return false, nil
		}
		// The guard knows nothing of it: the script's own end counts.
	}
	name := p.Name
	switch {
	case end == "end done":
		return false, w.end(i, StepSkipped, "it was done already")
	case end == "end install 0":
		facts, err := w.srv.facts(w.hard, w.unitOf(i))
		if err != nil && isLost(err) {
			// The step is done; only its facts are missing.
			if err := w.reconnect(w.hard, w.s.Now().Add(lostFor), err); err != nil {
				return false, err
			}
			facts, _ = w.srv.facts(w.hard, w.unitOf(i))
		}
		if len(facts) > 0 {
			if err := w.change(func(r *Run) { r.Steps[i].Facts = facts }); err != nil {
				return false, err
			}
		}
		return false, w.end(i, StepDone, "")
	}
	detail := "it stopped without saying how it ended: the server may have restarted, run out of memory, or have a full disk"
	switch {
	case end == "busy":
		detail = "another setup was running on the server"
	case strings.HasPrefix(end, "end check "):
		detail = "ferrybox could not tell whether it is done already (check.sh ended with " + strings.TrimPrefix(end, "end check ") + "); its log says why"
	case strings.HasPrefix(end, "end install "):
		detail = "its script ended with an error (" + strings.TrimPrefix(end, "end install ") + "); the end of its log says why"
	case strings.HasPrefix(end, "no: "):
		detail = strings.TrimPrefix(end, "no: ")
	}
	if err := w.end(i, StepFailed, detail); err != nil {
		return false, err
	}
	return false, failed("%s failed: %s", name, detail)
}

// unit starts a step's unit, unless it was started before, and follows its
// log. It returns the state that the step ended in, "died" for a unit that is
// gone without one, "never" for one that was not started and that the caller
// must begin again, or "no: " and why it could not start.
func (w *work) unit(i int, p Plugin, attach bool) (string, error) {
	begun, garbage, missing, gone := attach, 0, 0, 0
	for {
		if err := w.hard.Err(); err != nil {
			return "", err
		}
		st, u := w.step(i), w.unitOf(i)
		if !begun {
			ans, err := w.srv.start(w.hard, u, p, w.run.basis.Steps[i].Inputs, w.run.basis.login())
			if err := w.at("after start " + st.ID); err != nil {
				return "", err
			}
			switch {
			case isLost(err):
				if err := w.lost(i, p, err); err != nil {
					return "", err
				}
				begun = true // perhaps: the server says
				continue
			case err != nil:
				return "no: ferrybox could not start it: " + cleanError(err), nil
			}
			if why := notStarted(ans); why != "" {
				return "no: " + why, nil
			}
			begun = true
		}
		got, err := w.srv.follow(w.hard, u, st.offset)
		switch {
		case isLost(err):
			if err := w.lost(i, p, err); err != nil {
				return "", err
			}
			continue
		case err != nil:
			if garbage++; garbage >= 5 {
				return "no: " + cleanError(err), nil
			}
			if err := w.pause(w.hard, time.Second); err != nil {
				return "", err
			}
			continue
		}
		garbage = 0
		if !got.there || !got.begun && !got.active {
			// The start did not reach it, or it is only just on its way.
			if missing++; missing < 3 {
				if err := w.pause(w.hard, 2*time.Second); err != nil {
					return "", err
				}
				continue
			}
			if attach {
				return "never", nil
			}
			if missing > 6 {
				return "no: the server did not start it", nil
			}
			begun = false
			if p.Guarded && w.dropped {
				if err := w.prove(w.hard); err != nil {
					return "no: the connection was lost, and a new login did not work: " + cleanError(err), nil
				}
				w.dropped = false // nothing had begun
			}
			continue
		}
		more, err := w.keepLog(i, u, got)
		if err != nil {
			return "", err
		}
		if err := w.at("following " + st.ID); err != nil {
			return "", err
		}
		if more {
			if err := w.pause(w.hard, 100*time.Millisecond); err != nil {
				return "", err
			}
			continue
		}
		if got.ended() {
			return got.state, nil
		}
		if !got.active {
			// Surely gone, not between two answers.
			if gone++; gone >= 3 {
				return "died", nil
			}
			if err := w.pause(w.hard, 2*time.Second); err != nil {
				return "", err
			}
			continue
		}
		gone = 0
		if st.Started != nil && w.s.Now().Sub(*st.Started) > 2*stepLimit {
			return "no: it does not end", nil
		}
		if err := w.pause(w.hard, 100*time.Millisecond); err != nil {
			return "", err
		}
	}
}

func notStarted(a started) string {
	switch a.word {
	case "started":
		return ""
	case "busy":
		return "another setup is running on the server"
	case "full":
		return fmt.Sprintf("the server's disk is nearly full: %d MB are free, and a step needs %d MB. Make room, then resume", a.freeMB, minFreeKB>>10)
	case "nosystemd":
		return "the server does not run systemd, which ferrybox needs for a setup"
	case "noroot":
		return "this login may not run commands as root any more"
	case "nowrite":
		return "the server could not write the step's files to " + remoteDir + " (is its disk full?)"
	}
	return "systemd on the server did not start it"
}

// keepLog takes the next piece of a step's log. more: there is more to get.
func (w *work) keepLog(i int, u unitOf, got part) (more bool, err error) {
	st := w.step(i)
	last := st.offset+int64(len(got.content)) >= got.size
	text, used := cleanLog(got.content, last && (got.ended() || !got.active))
	next := st.offset + int64(used)
	total := w.s.logs.total(w.run.ID)
	most := w.s.maxLog
	switch {
	case total >= most:
		text, next, last = "", got.size, true
	case total+int64(len(text)) > most:
		text = fmt.Sprintf("\nferrybox: the log is too long to keep here; all of it is on the server, in %s/%s/%s.log\n", remoteDir, u.run, u.name())
		text += strings.Repeat(" ", int(max(0, most-total-int64(len(text))))) // full from now on
		next, last = got.size, true
	}
	if next == st.offset && text == "" {
		if s := w.s.Now(); s.Sub(w.saved) > 30*time.Second {
			err = w.change(func(r *Run) { r.heard = s.UTC() })
		}
		// The rest of a sequence that has not arrived yet, or a server that
		// says its log is longer than what it gives.
		return false, err
	}
	kept, err := w.s.logs.write(w.run.ID, st.ID, st.kept, text)
	if err != nil {
		return false, fmt.Errorf("ferrybox could not write the log here: %w", err)
	}
	if err := w.at("wrote log " + st.ID); err != nil {
		return false, err
	}
	return !last, w.change(func(r *Run) {
		r.Steps[i].offset, r.Steps[i].kept, r.heard = next, kept, w.s.Now().UTC()
	})
}

func (w *work) pause(ctx context.Context, d time.Duration) error {
	if w.s.hurry > 0 {
		d /= time.Duration(w.s.hurry)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// lost is a login that ended while the server was in a step.
func (w *work) lost(i int, p Plugin, why error) error {
	w.dropped = true
	if err := w.hard.Err(); err != nil {
		return err
	}
	if p.Guarded {
		return w.lostGuarded(i, why)
	}
	w.say(i, "the connection was lost: %s. The server goes on with the step; looking for it", cleanError(why))
	err := w.reconnect(w.ctx, w.s.Now().Add(lostFor), why)
	if err != nil && w.hard.Err() == nil {
		w.change(func(r *Run) {
			r.Steps[i].Detail = "the server may still be at it, or be done: resume, and ferrybox looks"
		})
	}
	return err
}

// lostGuarded saves that the step's end is not known, and waits the guard
// out: by then the server has kept the change, if it got the word, or put
// everything back.
func (w *work) lostGuarded(i int, why error) error {
	const text = "the connection was lost while the server was at it. Unless it got ferrybox's word, it puts everything back by itself"
	w.say(i, "%s: %s", text, cleanError(why))
	if err := w.end(i, StepUnknown, text); err != nil {
		return err
	}
	// From now, not from when the step began: that is the server's to say.
	until := w.s.Now().Add(w.s.guardTime() + guardSlack + 3*time.Minute)
	err := w.reconnect(w.hard, until, why)
	if err == nil || w.hard.Err() != nil {
		return err
	}
	return &endError{RunUnknown, fmt.Sprintf("ferrybox does not know how %s ended: %s. It waited for longer than the server needs to put everything back, but could not log in: %s",
		w.step(i).Name, text, cleanError(err))}
}

func (s *Service) guardTime() time.Duration {
	if s.guardSeconds > 0 {
		return time.Duration(s.guardSeconds) * time.Second
	}
	return guardSeconds * time.Second
}

// guarded sees a guarded change to its end (plugins/README.md): state is
// done, put_back, or "" when the guard knows nothing about the step.
func (w *work) guarded(i int, end string) (state, detail string, err error) {
	name, user := w.step(i).Name, w.run.basis.User
	until := w.s.Now().Add(guardLimit)
	putBack := "" // why ferrybox did not let the change stay
	cmd, garbage := "state", 0
	for {
		if err := w.at("guard " + cmd + " " + w.step(i).ID); err != nil {
			return "", "", err
		}
		said, err := w.srv.guard(w.hard, w.unitOf(i), cmd)
		if err := w.at("after guard " + cmd + " " + w.step(i).ID); err != nil {
			return "", "", err
		}
		cmd = "state"
		if isLost(err) {
			if err := w.lost(i, Plugin{Guarded: true}, err); err != nil {
				return "", "", err
			}
			continue
		}
		if err != nil {
			garbage++
			if err := w.pause(w.hard, 2*time.Second); err != nil {
				return "", "", err
			}
			if garbage < 10 {
				continue
			}
			return "", "", w.notKnown(i, "the server's answers make no sense")
		}
		garbage = 0
		switch said.state {
		case "none":
			return "", "", nil
		case "kept":
			return StepDone, "", nil
		case "put_back":
			detail := "the server put everything back"
			switch {
			case putBack != "":
				detail += ": " + putBack
			case said.why == "time":
				detail += ": it did not get ferrybox's word in time"
			case said.why == "reboot":
				detail += ": it restarted before it got ferrybox's word"
			case said.why == "failed" || strings.HasPrefix(end, "end install ") && end != "end install 0":
				detail += ": " + name + " could not be finished; its log says why"
			}
			return StepPutBack, detail, nil
		case "waiting":
			if w.dropped {
				putBack = "the connection was lost while the change was being made"
				w.say(i, "%s, so it does not stay", putBack)
				cmd = "put-back"
				continue
			}
			w.say(i, "the change is made. The server undoes it in %d seconds, unless a new login works", min(max(said.left, 0), 600))
			if perr := w.proveWithin(said.left); perr != nil {
				if err := w.hard.Err(); err != nil {
					return "", "", err
				}
				putBack = fmt.Sprintf("a new login as %s did not work after the change: %s", user, cleanError(perr))
				w.say(i, "%s", putBack)
				cmd = "put-back"
				continue
			}
			w.say(i, "a new login as %s works, so the change stays", user)
			cmd = "keep"
			continue
		case "stuck":
			const text = "the server could not put everything back yet and goes on trying. Do not close the logins you have open there"
			if w.step(i).Detail != text {
				w.say(i, text)
				if err := w.end(i, StepUnknown, text); err != nil {
					return "", "", err
				}
			}
		}
		if w.s.Now().After(until) {
			return "", "", w.notKnown(i, "the server says \""+said.state+"\" for too long")
		}
		if err := w.pause(w.hard, 2*time.Second); err != nil {
			return "", "", err
		}
	}
}

func (w *work) notKnown(i int, why string) error {
	if err := w.end(i, StepUnknown, why); err != nil {
		return err
	}
	return &endError{RunUnknown, fmt.Sprintf("ferrybox does not know how %s ended: %s", w.step(i).Name, why)}
}

// proveWithin proves the new login while the guard has left seconds.
func (w *work) proveWithin(left int) error {
	if left < proofNeeds {
		return errors.New("there was not enough time left to try one")
	}
	ctx, cancel := context.WithTimeout(w.hard, time.Duration(min(left, 600)-proofNeeds/2)*time.Second)
	defer cancel()
	return w.prove(ctx)
}

// prove logs in on a new connection, as the setup's user and with only its
// key, and checks that this login can become root.
func (w *work) prove(ctx context.Context) error {
	if err := w.at("prove"); err != nil {
		return err
	}
	if err := w.s.prove(ctx, w); err != nil {
		return err
	}
	if w.run.proved {
		return nil
	}
	return w.change(func(r *Run) { r.proved = true })
}

// after is what ferrybox does itself once step i is over.
func (w *work) after(i int) error {
	b := w.run.basis
	id := b.Steps[i].ID
	if id == pluginUser && !w.run.proved {
		if err := w.prove(w.hard); err != nil {
			if w.hard.Err() != nil {
				return err
			}
			w.end(i, StepFailed, fmt.Sprintf("the user is there, but a new login as %s with only the setup's key did not work: %s", b.User, cleanError(err)))
			return failed("a new login as %s did not work, so the setup stopped before it changed anything about logins", b.User)
		}
		if err := w.s.m.Repo.AddHost(b.Key, b.Host); err != nil {
			w.s.log.Warn("server setup: cannot note the key's host", "err", err)
		}
	}
	if err := w.at("before note " + id); err != nil {
		return err
	}
	w.note()
	last := pluginSSHD
	if !b.has(pluginSSHD) {
		last = pluginUser
	}
	if id != last || w.run.entered || w.run.After.HostEntry == "" {
		return nil
	}
	if err := w.at("before entry"); err != nil {
		return err
	}
	enter := (*work).enter
	if w.s.enterHook != nil {
		enter = w.s.enterHook
	}
	if err := enter(w); err != nil {
		if w.hard.Err() != nil {
			return err
		}
		return failed("%s", cleanError(err))
	}
	return w.change(func(r *Run) { r.entered = true })
}

// note writes what was done to the server's setup.json. It is a record: a
// run does not fail for it.
func (w *work) note() {
	run := w.view()
	var add []Applied
	for i, st := range run.Steps {
		// A step that another try finished is skipped by this one.
		if (st.State == StepDone || st.State == StepSkipped && st.attempt > 1) && !w.noted[st.ID] {
			a := Applied{ID: st.ID, Version: run.basis.Steps[i].Version, At: run.Started}
			if st.Ended != nil {
				a.At = st.Ended.Truncate(time.Second)
			}
			add = append(add, a)
		}
	}
	if len(add) == 0 {
		return
	}
	state, err := w.srv.readState(w.hard)
	if err == nil {
		for _, a := range add {
			state.add(a)
		}
		if run.basis.has(pluginUser) && run.proved {
			state.User = run.basis.User
		}
		err = w.srv.writeState(w.hard, state)
	}
	if err != nil {
		w.s.log.Warn("server setup: cannot write "+stateFile, "host", run.Host, "err", cleanError(err))
		return // the next step's note tries again
	}
	for _, a := range add {
		w.noted[a.ID] = true
	}
}

// reconnect logs in again until it works or until is over. It stops at once
// where waiting cannot help.
func (w *work) reconnect(ctx context.Context, until time.Time, why error) error {
	if w.srv != nil {
		w.srv.Close()
		w.srv = nil
	}
	for wait := 2 * time.Second; ; wait = min(2*wait, 30*time.Second) {
		if err := w.at("reconnect"); err != nil {
			return err
		}
		if err := w.pause(ctx, wait); err != nil {
			if w.cancelled() {
				return errCancelled
			}
			return err
		}
		srv, err := w.dial(ctx)
		if err == nil {
			w.srv = srv
			return w.mayRoot()
		}
		if w.hard.Err() != nil {
			return err
		}
		if w.cancelled() && ctx.Err() != nil {
			return errCancelled
		}
		why = err
		var hk *keys.HostKeyChangedError
		if errors.As(err, &hk) || sshm.Classify(err.Error()) == "host_key" {
			break
		}
		if w.s.Now().After(until) {
			break
		}
	}
	return &endError{RunInterrupted, "ferrybox lost the server and could not log in again: " + cleanError(why)}
}

// dial logs in for the run's commands. Once the new user's login was proved,
// that is the way in: it works before and after root's login is turned off.
func (w *work) dial(ctx context.Context) (server, error) {
	if w.run.proved {
		srv, err := w.s.dial(ctx, w, true)
		if err == nil || sshm.Classify(err.Error()) != "auth_failed" {
			return srv, err
		}
	}
	return w.s.dial(ctx, w, false)
}

// options keep a login to what it is for: one command, on a connection of
// its own, that notices when the other side is gone.
var options = []string{"-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none", "-o", "PermitLocalCommand=no", "-o", "ForwardAgent=no",
	"-o", "ForwardX11=no", "-o", "Tunnel=no", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ConnectTimeout=15",
	"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3"}

func (s *Service) remote(extra ...string) keys.Remote {
	r := s.Remote
	r.Args = append(append(slices.Clone(r.Args), options...), extra...)
	return r
}

// asking sends the questions of one ssh (a password, a new host key) to the
// user.
func (s *Service) asking(remote keys.Remote, host, job string) (keys.Remote, *sshm.AskpassRun) {
	ask := s.Askpass.Prepare(host, job)
	remote.Env = append(slices.Clone(remote.Env), ask.Env()...)
	remote.Started = ask.Started
	remote.Exited = func() { ask.Done(false) }
	return remote, ask
}

func (w *work) asking(remote keys.Remote) (keys.Remote, func()) {
	remote, ask := w.s.asking(remote, w.run.Host, "server setup")
	w.mu.Lock()
	w.asks[ask] = true
	w.mu.Unlock()
	return remote, func() {
		w.mu.Lock()
		delete(w.asks, ask)
		w.mu.Unlock()
	}
}

// dialSSH is Service.dial.
func (s *Service) dialSSH(ctx context.Context, w *work, proved bool) (server, error) {
	remote, closeProof := s.remote(), func() {}
	if proved {
		p, err := rotate.NewProof(ctx, s.m, w.key, w.run.Host, w.run.basis.User, s.Remote)
		if err != nil {
			return nil, err
		}
		remote, closeProof = p.Remote(), p.Close
	}
	remote, forget := w.asking(remote)
	ses, err := openSession(ctx, remote, w.run.Host)
	if err != nil {
		forget()
		closeProof()
		return nil, err
	}
	forget() // it is in: nothing is asked any more
	return &sshServer{session: ses, done: closeProof, guardSeconds: s.guardSeconds}, nil
}

// proveSSH is Service.prove.
func (s *Service) proveSSH(ctx context.Context, w *work) error {
	p, err := rotate.NewProof(ctx, s.m, w.key, w.run.Host, w.run.basis.User, s.Remote)
	if err != nil {
		return err
	}
	defer p.Close()
	remote, forget := w.asking(p.Remote())
	defer forget()
	b := make([]byte, 8)
	rand.Read(b)
	word := "ferrybox-in-" + hex.EncodeToString(b)
	ctx, cancel := context.WithTimeout(ctx, connectWait)
	defer cancel()
	ses, err := remote.Open(ctx, w.run.Host, `if [ "$(id -u)" = 0 ] || sudo -n true </dev/null >/dev/null 2>&1; then echo `+word+` root; else echo `+word+` user; fi`)
	if err != nil {
		return err
	}
	out := readSome(ses.Out, 64<<10)
	ses.Close()
	switch {
	case strings.Contains(out, word+" root"):
		if p.Used() == 0 {
			return keys.ErrUnproved
		}
		return nil
	case strings.Contains(out, word+" user"):
		return fmt.Errorf("%s gets in, but may not use sudo without a password", w.run.basis.User)
	}
	return ses.Failure()
}
