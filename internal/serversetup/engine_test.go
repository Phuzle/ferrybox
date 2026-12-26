package serversetup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/notify"
)

var allSteps = []string{"updates", pluginUser, pluginFirewall, pluginSSHD, "swap"}

// setup is a world with a host and a look at it.
func setup(t *testing.T) (*env, *world) {
	t.Helper()
	w := newWorld()
	return setupWith(t, w, w.set), w
}

// realTime is setup with the real clock in the service: the tests' fast one
// would use up a confirm token while a password is hashed.
func realTime(t *testing.T) (*env, *world) {
	t.Helper()
	w := newWorld()
	return setupWith(t, w, func(s *Service) { w.set(s); s.Now = time.Now }), w
}

func setupWith(t *testing.T, w *world, set func(*Service)) *env {
	t.Helper()
	e := newEnv(t, set)
	e.alias("vps", "HostName 192.0.2.1", "User root")
	e.looked("vps", w.look)
	return e
}

// looked saves l as the last look at a host.
func (e *env) looked(host string, l Look) {
	e.t.Helper()
	way, err := e.s.way(context.Background(), host)
	if err != nil {
		e.t.Fatal(err)
	}
	l.At, l.kept.Address = e.s.Now(), way.address
	if err := e.s.repo.saveLook(context.Background(), host, l); err != nil {
		e.t.Fatal(err)
	}
}

// checkEnd checks that what ferrybox says of an ended run is what the server
// is.
func checkEnd(t *testing.T, w *world, run Run) {
	t.Helper()
	for i, st := range run.Steps {
		if !run.basis.Steps[i].Guarded {
			if st.State == StepDone && w.did[st.ID] == 0 {
				t.Errorf("%s is done, but nothing ran", st.ID)
			}
			continue
		}
		kept, open := w.kept(st.ID)
		if st.over() && !kept {
			t.Errorf("%s is %s, but its change was not kept", st.ID, st.State)
		}
		if !st.over() && kept {
			t.Errorf("%s is %s, but its change was kept", st.ID, st.State)
		}
		if open && st.State != StepUnknown {
			t.Errorf("%s is %s, but the server has not decided", st.ID, st.State)
		}
	}
	if run.State == RunDone && slices.ContainsFunc(run.Steps, func(s Step) bool { return !s.over() }) {
		t.Error("done with steps that are not")
	}
	for step, n := range w.did {
		if attempts := run.attempts(step); n > attempts {
			t.Errorf("%s ran %d times in %d tries", step, n, attempts)
		}
	}
}

func (r Run) attempts(step string) int {
	for _, s := range r.Steps {
		if s.ID == step {
			return s.attempt
		}
	}
	return 0
}

// enterless makes the engine skip the host entry, which logs in for real.
func enterless(s *Service) { s.enterHook = func(*work) error { return nil } }

func TestRunDone(t *testing.T) {
	w := newWorld()
	e := newEnv(t, func(s *Service) { w.set(s); enterless(s) })
	e.alias("vps", "HostName 192.0.2.1", "User root")
	e.looked("vps", w.look)
	w.already["swap"] = true
	w.install = func(step string, _ int) (time.Duration, string, int) {
		return time.Second, "\x1b[1mdoing " + step + "\x1b[0m\nFERRYBOX_FACT login_url=https://login.tailscale.com/a/1b2c\nFERRYBOX_FACT evil=1\n", 0
	}
	run := e.wait(e.begin("vps", req(append(allSteps, "tailscale")...)).ID, 20*time.Second)
	if got, want := states(run), "done: updates=done user=done firewall=done sshd=done swap=skipped tailscale=done"; got != want {
		t.Fatalf("%s, %s", got, run.Error)
	}
	checkEnd(t, w, run)
	if got := e.logText(run.ID, pluginSSHD); !strings.Contains(got, "doing sshd\n") || !strings.Contains(got, "a new login as deploy works, so the change stays") || strings.Contains(got, "\x1b") {
		t.Errorf("log: %q", got)
	}
	for _, st := range run.Steps {
		want := 0
		if st.ID == "tailscale" {
			want = 1
		}
		if len(st.Facts) != want {
			t.Errorf("%s: facts %v", st.ID, st.Facts)
		}
	}
	var applied []string
	for _, a := range w.state.Applied {
		applied = append(applied, a.ID)
	}
	if got := strings.Join(applied, " "); got != "updates user firewall sshd tailscale" || w.state.User != "deploy" {
		t.Errorf("setup.json: %s, %q", got, w.state.User)
	}
	if len(e.rec.notes) != 1 || e.rec.notes[0].Kind != notify.SetupDone || len(e.rec.lines) != 1 || !strings.HasPrefix(e.rec.notes[0].Link, "/ssh/hosts/vps/setup?run=") {
		t.Errorf("told: %+v %+v", e.rec.notes, e.rec.lines)
	}
	if notify.Page(e.rec.notes[0]) != e.rec.notes[0].Link {
		t.Errorf("the dashboard does not know %s", e.rec.notes[0].Link)
	}
}

// trace does a whole setup with nothing in its way, and gives the calls it
// makes and the points it passes.
func trace(t *testing.T) (calls, points []spot) {
	w := newWorld()
	var at []string
	e := newEnv(t, func(s *Service) {
		w.set(s)
		enterless(s)
		s.hook = func(p string) error { at = append(at, p); return nil }
	})
	e.alias("vps", "HostName 192.0.2.1", "User root")
	e.looked("vps", w.look)
	if run := e.wait(e.begin("vps", req(allSteps...)).ID, 20*time.Second); run.State != RunDone {
		t.Fatal(states(run), run.Error)
	}
	calls, points = spots(w.calls()), spots(at)
	if len(calls) < 24 || len(points) < 35 {
		t.Fatalf("%d calls, %d points", len(calls), len(points))
	}
	return calls, points
}

// finish resumes a run until it is done.
func (e *env) finish(w *world, run Run) {
	e.t.Helper()
	for range 3 {
		if run.State == RunDone {
			return
		}
		if _, err := e.s.Resume(context.Background(), run.ID); err != nil {
			e.t.Error(err)
			return
		}
		run = e.wait(run.ID, 60*time.Second)
		checkEnd(e.t, w, run)
	}
	if run.State != RunDone {
		e.t.Errorf("a resume ends in %s: %s", states(run), run.Error)
	}
}

// The connection goes at every kind of call to the server, before and after
// the call does its work. Whatever happens, what ferrybox says is what the
// server is, and a resume finishes the setup.
func TestConnectionLostEverywhere(t *testing.T) {
	calls, _ := trace(t)
	for _, before := range []bool{true, false} {
		for _, c := range calls {
			t.Run(fmt.Sprintf("%s %d before=%t", c.what, c.nth, before), func(t *testing.T) {
				t.Parallel()
				w := newWorld()
				w.cutAt, w.before = c, before
				e := newEnv(t, func(s *Service) { w.set(s); enterless(s) })
				e.alias("vps", "HostName 192.0.2.1", "User root")
				e.looked("vps", w.look)
				run := e.wait(e.begin("vps", req(allSteps...)).ID, 60*time.Second)
				checkEnd(t, w, run)
				t.Logf("%s %s", states(run), run.Error)
				e.finish(w, run)
			})
		}
	}
}

// ferrybox is killed at every kind of point of a run, and started again.
func TestKilledEverywhere(t *testing.T) {
	_, points := trace(t)
	for _, p := range points {
		t.Run(fmt.Sprintf("%s %d", p.what, p.nth), func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			var at []string
			killed := false
			hook := func(point string) error {
				if at = append(at, point); p.is(at) && !killed {
					killed = true
					return errHalt
				}
				return nil
			}
			e := newEnv(t, func(s *Service) { w.set(s); enterless(s); s.hook = hook })
			e.alias("vps", "HostName 192.0.2.1", "User root")
			e.looked("vps", w.look)
			id := e.begin("vps", req(allSteps...)).ID
			run := e.wait(id, 40*time.Second)
			if !killed && slices.ContainsFunc(run.Steps, func(s Step) bool { return s.State == StepPutBack }) {
				t.Skip("this machine was too slow for the guard's (shortened) time")
			}
			if !killed || run.State != RunRunning {
				t.Fatalf("not killed: %s %s", states(run), run.Error)
			}
			e.restart()
			run = e.wait(id, 60*time.Second)
			checkEnd(t, w, run)
			t.Logf("%s %s", states(run), run.Error)
			putBack := slices.ContainsFunc(run.Steps, func(s Step) bool { return s.State == StepPutBack })
			if run.State != RunDone && (run.State != RunFailed || !putBack) {
				t.Errorf("%s %s", states(run), run.Error)
			}
			e.finish(w, run)
		})
	}
}

// The user cancels at every kind of point: the step under way comes to its
// end, a guarded one to a known end, and nothing after it begins.
func TestCancelledEverywhere(t *testing.T) {
	_, points := trace(t)
	for _, p := range points {
		t.Run(fmt.Sprintf("%s %d", p.what, p.nth), func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			// Their clock runs 100 times faster than a busy computer may.
			w.wait = 600
			var at []string
			var id string
			ready := make(chan struct{})
			e := newEnv(t, func(s *Service) {
				w.set(s)
				s.guardSeconds = w.wait
				enterless(s)
				s.hook = func(point string) error {
					<-ready
					if at = append(at, point); p.is(at) {
						if _, err := s.Cancel(context.Background(), id); err != nil {
							t.Errorf("cancel: %v", err)
						}
					}
					return nil
				}
			})
			e.alias("vps", "HostName 192.0.2.1", "User root")
			e.looked("vps", w.look)
			id = e.begin("vps", req(allSteps...)).ID
			close(ready)
			run := e.wait(id, 20*time.Second)
			checkEnd(t, w, run)
			t.Logf("%s %s", states(run), run.Error)
			if run.State != RunCancelled && run.State != RunDone {
				t.Errorf("%s %s", states(run), run.Error)
			}
			for _, st := range run.Steps {
				if !st.over() && st.State != StepWaiting {
					t.Errorf("%s", states(run))
				}
			}
			e.finish(w, run)
		})
	}
}

func TestGuardPutsBack(t *testing.T) {
	start := func(t *testing.T, change func(*world)) (*env, *world, Run) {
		w := newWorld()
		change(w)
		e := newEnv(t, func(s *Service) { w.set(s); enterless(s) })
		e.alias("vps", "HostName 192.0.2.1", "User root")
		e.looked("vps", w.look)
		run := e.wait(e.begin("vps", req(allSteps...)).ID, 60*time.Second)
		checkEnd(t, w, run)
		return e, w, run
	}
	t.Run("the new login does not work after the change", func(t *testing.T) {
		_, w, run := start(t, func(w *world) {
			w.install = func(step string, _ int) (time.Duration, string, int) {
				if step == pluginSSHD {
					w.login = false
				}
				return time.Second, "", 0
			}
		})
		if got := states(run); got != "failed: updates=done user=done firewall=done sshd=put_back swap=waiting" {
			t.Error(got)
		}
		if !strings.Contains(run.Error, "the server put everything back: a new login as deploy did not work") {
			t.Error(run.Error)
		}
		if !slices.Contains(w.calls(), "guard put-back sshd") || slices.Contains(w.calls(), "guard keep sshd") {
			t.Error(w.calls())
		}
	})
	t.Run("the new login never works", func(t *testing.T) {
		_, w, run := start(t, func(w *world) { w.login = false })
		if got := states(run); got != "failed: updates=done user=failed firewall=waiting sshd=waiting swap=waiting" {
			t.Error(got, run.Error)
		}
		if len(w.guards) != 0 {
			t.Error("a guarded step ran")
		}
	})
	t.Run("the server is gone for good", func(t *testing.T) {
		gone := false
		e, w, run := start(t, func(w *world) {
			w.down = func() bool { return gone }
			w.install = func(step string, _ int) (time.Duration, string, int) {
				if step == pluginSSHD {
					gone = true
				}
				return time.Second, "", 0
			}
		})
		if got := states(run); got != "unknown: updates=done user=done firewall=done sshd=unknown swap=waiting" {
			t.Fatal(got, run.Error)
		}
		if e.rec.notes[0].Kind != notify.SetupFailed {
			t.Errorf("%+v", e.rec.notes)
		}
		// It is back: a resume sees what the server did, and tries again.
		w.mu.Lock()
		gone = false
		w.install = func(string, int) (time.Duration, string, int) { return time.Second, "", 0 }
		w.mu.Unlock()
		if _, err := e.s.Resume(context.Background(), run.ID); err != nil {
			t.Fatal(err)
		}
		if run = e.wait(run.ID, 30*time.Second); run.State != RunDone {
			t.Error(states(run), run.Error)
		}
		checkEnd(t, w, run)
	})
}

func TestStepFails(t *testing.T) {
	w := newWorld()
	bad := true
	w.install = func(step string, _ int) (time.Duration, string, int) {
		if step == "swap" && bad {
			return time.Second, "no space\n", 1
		}
		return time.Second, "", 0
	}
	e := newEnv(t, func(s *Service) { w.set(s); enterless(s) })
	e.alias("vps", "HostName 192.0.2.1", "User root")
	e.looked("vps", w.look)
	run := e.wait(e.begin("vps", req("updates", "swap", "tailscale")).ID, 20*time.Second)
	if got := states(run); got != "failed: updates=done swap=failed tailscale=waiting" || !strings.Contains(run.Error, "Swap failed: its script ended with an error (1)") {
		t.Fatal(got, run.Error)
	}
	items := e.s.Activity()
	if len(items) != 1 || items[0].State != activity.Failed || items[0].Link != pageOf(run) {
		t.Errorf("activity: %+v", items)
	}
	w.mu.Lock()
	bad = false
	w.mu.Unlock()
	if _, err := e.s.Resume(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	if run = e.wait(run.ID, 20*time.Second); run.State != RunDone || w.did["updates"] != 1 || w.did["swap"] != 2 {
		t.Error(states(run), run.Error, w.did)
	}
	if got := e.logText(run.ID, "swap"); !strings.HasPrefix(got, "no space\nferrybox: trying again\n") {
		t.Errorf("log: %q", got)
	}
	if _, err := e.s.Resume(context.Background(), run.ID); !errors.Is(err, errConflict) {
		t.Errorf("a done run resumes: %v", err)
	}
}

// What the server says makes no sense: the run ends, and never as done.
func TestLyingServer(t *testing.T) {
	for _, what := range []string{"look", "start updates", "follow updates", "guard state firewall", "guard keep firewall", "guard state sshd", "write", "read", "facts user"} {
		t.Run(what, func(t *testing.T) {
			w := newWorld()
			w.lie = func(op string) error {
				if op == what {
					return errGarbage
				}
				return nil
			}
			e := newEnv(t, func(s *Service) { w.set(s); enterless(s) })
			e.alias("vps", "HostName 192.0.2.1", "User root")
			e.looked("vps", w.look)
			run := e.wait(e.begin("vps", req(allSteps...)).ID, 60*time.Second)
			t.Log(states(run), run.Error)
			switch what {
			case "write", "read", "facts user": // records and extras only
				if run.State != RunDone {
					t.Error(states(run), run.Error)
				}
			default:
				if run.State == RunDone || run.State == RunRunning || run.Error == "" {
					t.Error(states(run), run.Error)
				}
			}
			for i, st := range run.Steps {
				if kept, _ := w.kept(st.ID); run.basis.Steps[i].Guarded && st.over() && !kept {
					t.Errorf("%s is %s without the server's word", st.ID, st.State)
				}
			}
		})
	}
}

func TestAnotherServerAnswers(t *testing.T) {
	for name, change := range map[string]func(*Look){
		"machine":  func(l *Look) { l.kept.Machine = "ffffffffffffffff" },
		"system":   func(l *Look) { l.OS.Version = "22.04" },
		"ports":    func(l *Look) { l.SSH.Ports = []int{22, 2222} },
		"firewall": func(l *Look) { l.Firewall = "ufw" },
		"login":    func(l *Look) { l.Root = false },
		"service":  func(l *Look) { l.Listening = append(l.Listening, Listener{8080, "tcp", "node"}) },
	} {
		t.Run(name, func(t *testing.T) {
			e, w := setup(t)
			change(&w.look) // after ferrybox looked
			run := e.wait(e.begin("vps", req("updates")).ID, 20*time.Second)
			if run.State != RunFailed || !strings.Contains(run.Error, "not as it was") || len(w.did) != 0 {
				t.Error(states(run), run.Error, w.did)
			}
		})
	}
}

func TestOneAtATime(t *testing.T) {
	w := newWorld()
	hold := make(chan struct{})
	e := newEnv(t, func(s *Service) { w.set(s); s.hook = func(string) error { <-hold; return nil } })
	e.alias("vps", "HostName 192.0.2.1", "User root")
	e.alias("same", "HostName 192.0.2.1", "User root")
	e.looked("vps", w.look)
	e.looked("same", w.look)
	r := req("updates")
	// Two plans confirmed before either starts: the second start loses.
	_, a, _ := e.s.Begin(context.Background(), "vps", r, "")
	_, b, _ := e.s.Begin(context.Background(), "same", r, "")
	run, _, err := e.s.Begin(context.Background(), "vps", r, a.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	if _, ask, err := e.s.Begin(context.Background(), "same", r, b.Confirm); err == nil && (ask == nil || ask.Confirm != "") {
		t.Errorf("the same server under another name: %+v %v", ask, err)
	}
	if _, err := e.s.Look(context.Background(), "vps"); !errors.Is(err, errConflict) {
		t.Errorf("a look during a setup: %v", err)
	}
	if err := e.s.repo.insert(context.Background(), Run{ID: "aaaaaa", Host: "other", State: RunRunning, basis: run.basis}, ""); !errors.Is(err, errConflict) {
		t.Errorf("the database lets two in: %v", err)
	}
	close(hold)
	if run = e.wait(run.ID, 20*time.Second); run.State != RunDone {
		t.Error(states(run), run.Error)
	}
}

func TestResumeRefused(t *testing.T) {
	failing := func(t *testing.T) (*env, *world, Run) {
		w := newWorld()
		w.install = func(string, int) (time.Duration, string, int) { return time.Second, "", 1 }
		e := newEnv(t, w.set)
		e.alias("vps", "HostName 192.0.2.1", "User root")
		e.looked("vps", w.look)
		return e, w, e.wait(e.begin("vps", req("updates")).ID, 20*time.Second)
	}
	refused := func(t *testing.T, e *env, run Run, why string) {
		t.Helper()
		if _, err := e.s.Resume(context.Background(), run.ID); !errors.Is(err, errConflict) || !strings.Contains(err.Error(), why) {
			t.Errorf("resume: %v", err)
		}
	}
	t.Run("scripts changed", func(t *testing.T) {
		e, w, run := failing(t)
		e.set = func(s *Service) {
			w.set(s)
			s.Plugins[0].Files[1].Text = "exit 3\n"
			s.Plugins[0] = rehash(s.Plugins[0])
		}
		e.restart()
		refused(t, e, run, "not the ones you said yes to")
	})
	t.Run("another server", func(t *testing.T) {
		e, _, run := failing(t)
		e.alias("vps", "HostName 192.0.2.2", "User root")
		refused(t, e, run, "another server")
	})
	t.Run("a newer run", func(t *testing.T) {
		e, _, run := failing(t)
		e.wait(e.begin("vps", req("updates")).ID, 20*time.Second)
		refused(t, e, run, "newer")
	})
	t.Run("scripts changed while it ran", func(t *testing.T) {
		w := newWorld()
		set := func(s *Service) {
			w.set(s)
			s.hook = func(p string) error {
				if p == "after start updates" {
					return errHalt
				}
				return nil
			}
		}
		e := newEnv(t, set)
		e.alias("vps", "HostName 192.0.2.1", "User root")
		e.looked("vps", w.look)
		id := e.begin("vps", req("updates")).ID
		e.wait(id, 20*time.Second)
		e.set = func(s *Service) { w.set(s); s.Plugins[0].Version = "2" }
		e.restart()
		run := e.wait(id, 20*time.Second)
		if run.State != RunInterrupted || run.Steps[0].State != StepRunning {
			t.Error(states(run), run.Error)
		}
	})
	t.Run("stopped for long", func(t *testing.T) {
		e, w := setup(t)
		run := e.wait(e.begin("vps", req("updates")).ID, 20*time.Second)
		old := stamp(w.now().Add(-2 * time.Hour))
		if _, err := e.h.d.Exec(`UPDATE serversetup_runs SET state = 'running', heard_at = ?`, old); err != nil {
			t.Fatal(err)
		}
		e.restart()
		run = e.wait(run.ID, 20*time.Second)
		if run.State != RunInterrupted || !strings.Contains(run.Error, "stopped for too long") {
			t.Error(states(run), run.Error)
		}
	})
}

func TestLogCap(t *testing.T) {
	w := newWorld()
	w.install = func(string, int) (time.Duration, string, int) {
		return time.Second, strings.Repeat("0123456789abcde\n", 40<<10), 0
	}
	e := newEnv(t, func(s *Service) { w.set(s); s.maxLog = 200 << 10 })
	e.alias("vps", "HostName 192.0.2.1", "User root")
	e.looked("vps", w.look)
	run := e.wait(e.begin("vps", req("updates", "swap")).ID, 30*time.Second)
	if run.State != RunDone {
		t.Fatal(states(run), run.Error)
	}
	if n := e.s.logs.total(run.ID); n > 201<<10 {
		t.Errorf("%d bytes kept", n)
	}
	if got := e.logText(run.ID, "updates"); !strings.Contains(got, "the log is too long to keep here") {
		t.Errorf("no word about it: %q", got[len(got)-200:])
	}
}
