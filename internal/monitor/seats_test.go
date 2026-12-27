package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// beside is another ferrybox, on another computer, that knows the same
// servers.
func (g *rig) beside(version string) *rig {
	g.t.Helper()
	o := newRig(g.t)
	o.dir, o.clock = g.dir, g.clock
	g.hmu.Lock()
	for k, v := range g.hosts {
		o.hosts[k] = v
	}
	g.hmu.Unlock()
	o.restart()
	o.Version = version
	return o
}

func (g *rig) look(host string) (c Check) {
	g.t.Helper()
	if code := ask(g.t, g.page, "GET", "/v1/monitor/"+host+"/check", "", &c); code != 200 {
		g.t.Fatalf("check: %d", code)
	}
	return c
}

func (g *rig) switchOff(host string, everyone bool) Job {
	g.t.Helper()
	if _, err := g.SwitchOff(context.Background(), host, true, false, everyone); err != nil {
		g.t.Fatal(err)
	}
	j := g.jobDone(host)
	if j.State != StepDone {
		g.t.Fatalf("off: %+v", j)
	}
	return j
}

func (v *server) seats(folder string) string {
	list, _ := filepath.Glob(filepath.Join(v.dir, "seats", folder))
	var out []string
	for _, f := range list {
		out = append(out, filepath.Base(f))
	}
	return strings.Join(out, " ")
}

func hasStep(j Job, id string) bool {
	for _, s := range j.Steps {
		if s.ID == id {
			return true
		}
	}
	return false
}

func TestTwoFerryboxesOneServer(t *testing.T) {
	a := newRig(t)
	v := a.server("tea")
	v.state.Head.Seats = true
	v.measure(15, a.now().Add(-time.Minute), a.now(), nil)
	v.save()
	b := a.beside("v0.9.0")
	if a.seat == b.seat || !probe.ValidSeat(a.seat) {
		t.Fatalf("seats %q and %q", a.seat, b.seat)
	}
	was := a.seat
	a.restart()
	if a.seat != was {
		t.Fatal("it has another seat after a restart")
	}
	a.setConfig(&probe.Config{ID: "of-a", Host: "tea"})
	b.setConfig(&probe.Config{ID: "of-b", Host: "tea"})
	if c := a.look("tea"); c.Joins || len(c.Others) != 0 {
		t.Fatalf("%+v", c)
	}
	if j := a.switchOn("tea"); j.State != StepDone || !hasStep(j, stepCopy) {
		t.Fatalf("%+v", j)
	}
	a.collect("tea")

	// The second one adds its rules, and leaves the program alone.
	v.put("installed", "by a")
	if c := b.look("tea"); !c.Joins || len(c.Others) != 1 || c.Others[0].User != "ops" || c.Others[0].Seen == nil {
		t.Fatalf("%+v", c)
	}
	if j := b.switchOn("tea"); j.State != StepDone || hasStep(j, stepCopy) || v.read("installed") != "by a" {
		t.Fatalf("%+v, installed %q", j, v.read("installed"))
	}
	for range 3 {
		a.collect("tea")
		b.collect("tea")
	}
	for id, g := range map[string]*rig{"of-a": a, "of-b": b} {
		if got := v.read("seats/" + g.seat + "/config"); !strings.Contains(got, id) {
			t.Errorf("%s: %q", id, got)
		}
		if h := g.host("tea"); h.State != StateOK || len(h.Others) != 1 || h.Others[0].Old {
			t.Errorf("%s: %+v", id, h)
		}
	}
	if v.read("inbox/config") != "" {
		t.Error("something is where those without a seat leave theirs")
	}

	// One goes, then the other: the program goes with the last.
	if j := a.switchOff("tea", false); !hasStep(j, stepStays) || hasStep(j, stepRemove) {
		t.Errorf("%+v", j)
	}
	if v.read("probe") == "" || v.seats("*") != b.seat {
		t.Fatalf("after the first one left: seats %q", v.seats("*"))
	}
	if h := b.collect("tea"); h.State != StateOK || len(h.Others) != 0 {
		t.Errorf("%+v", h)
	}
	if j := b.switchOff("tea", false); !hasStep(j, stepRemove) || v.read("probe") != "" {
		t.Errorf("after the last one left: %+v", j)
	}

	// For everybody: the other one sees that it is gone.
	a.switchOn("tea")
	b.switchOn("tea")
	if j := b.switchOff("tea", true); hasStep(j, stepStays) || v.read("probe") != "" {
		t.Errorf("%+v", j)
	}
	if h := a.collect("tea"); h.State != StateStopped || h.Code != CodeMissing {
		t.Errorf("%+v", h)
	}
	var no Refusal
	if code := ask(t, a.cli, "DELETE", "/v1/monitor/tea?history=keep&forget=1&everyone=1", "", &no); code != 400 {
		t.Errorf("forget and everyone: %d", code)
	}
}

func TestWhoseProgramStays(t *testing.T) {
	a := newRig(t)
	v := a.server("tea")
	v.state.Head.Seats = true
	v.measure(15, a.now().Add(-time.Minute), a.now(), nil)
	v.save()
	a.switchOn("tea")
	for version, joins := range map[string]bool{"v0.8.0": true, "v0.9.0": true, "v0.10.0": false} {
		b := a.beside(version)
		if c := b.look("tea"); c.Joins != joins {
			t.Errorf("%s: %+v", version, c)
		}
	}
	// One that has stopped is put there anew, but never an older one.
	v.state.Head.Alive = v.state.Head.Now.Add(-2 * deadAfter)
	v.save()
	for version, joins := range map[string]bool{"v0.8.0": true, "v0.9.0": false} {
		b := a.beside(version)
		if c := b.look("tea"); c.Joins != joins {
			t.Errorf("stopped, %s: %+v", version, c)
		}
	}
	v.state.Head.Seats = false
	v.time()
	if c := a.look("tea"); c.Joins {
		t.Error("it joins one without seats")
	}
}

func TestNoSeat(t *testing.T) {
	g := newRig(t)
	v := g.server("tea")
	v.state.Head.Seats = true
	v.measure(15, g.now().Add(-time.Minute), g.now(), nil)
	v.save()
	g.setConfig(&probe.Config{ID: "c1", Host: "tea"})
	g.switchOn("tea")
	g.collect("tea")

	// Somebody put it there anew.
	os.RemoveAll(filepath.Join(v.dir, "seats"))
	h := g.collect("tea")
	if h.State != StateLeft || h.Code != CodeNoSeat || h.Now == nil || !strings.Contains(h.Fix, "hosts monitor tea on") {
		t.Fatalf("%+v", h)
	}
	if j := g.switchOn("tea"); j.State != StepDone {
		t.Fatalf("%+v", j)
	}
	if h := g.collect("tea"); h.State != StateOK || v.seats("*") != g.seat {
		t.Fatalf("%+v", h)
	}

	// Another one updated a probe without seats: our rules still go to where
	// all left theirs, until we have a seat.
	os.RemoveAll(filepath.Join(v.dir, "seats"))
	os.Mkdir(filepath.Join(v.dir, "seats"), 0o700)
	os.Mkdir(filepath.Join(v.dir, "inbox"), 0o700)
	g.setConfig(&probe.Config{ID: "c2", Host: "tea"})
	if h := g.collect("tea"); h.State != StateLeft || h.Code != CodeShared || !strings.Contains(v.read("inbox/config"), "c2") {
		t.Fatalf("%+v", h)
	}
	g.switchOn("tea")
	if h := g.collect("tea"); h.State != StateOK || len(h.Others) != 0 || v.read("inbox/config") != "" || !strings.Contains(v.read("seats/"+g.seat+"/config"), "c2") {
		t.Fatalf("%+v, inbox %q", h, v.read("inbox/config"))
	}
	// Those of an older ferrybox stay, when we come and when we go.
	v.put("inbox/config", "sealed\n{\"id\":\"other\"}")
	g.switchOn("tea")
	if h := g.collect("tea"); len(h.Others) != 1 || !h.Others[0].Old {
		t.Fatalf("%+v", h)
	}
	g.switchOff("tea", false)
	if v.read("inbox/config") == "" || v.read("probe") == "" {
		t.Error("the other one's went too")
	}

	// A disk that is full is no reason to say that we have no place.
	g.switchOn("tea")
	os.Mkdir(filepath.Join(v.dir, "seats", g.seat, "new"), 0o700) // cat cannot write there
	g.setConfig(&probe.Config{ID: "c3", Host: "tea"})
	if h := g.collect("tea"); h.State != StateOK {
		t.Errorf("%+v", h)
	}
}
