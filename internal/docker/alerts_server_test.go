package docker

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// newServerRig is an alertRig for a server that nobody looks at: a round a
// minute, and no kernel log to read.
func newServerRig(t *testing.T) (g *alertRig, net *string) {
	t.Helper()
	g = newAlertRig(t)
	online := "a"
	g.server = &server{host: "alpha", network: func() string { return online }}
	g.every = time.Minute
	g.start()
	g.run(time.Minute)
	g.kernel = func() ([]byte, error) { t.Error("the kernel's log was read"); return nil, context.Canceled }
	return g, &online
}

func TestAlertServerConnection(t *testing.T) {
	g, net := newServerRig(t)
	g.box("web")
	g.run(2 * time.Minute)
	g.turn(Unreachable)
	g.run(time.Minute)
	g.said()
	g.run(2 * time.Minute)
	g.said("alert: Docker on alpha can't be reached")
	d := g.one()
	all := fmt.Sprintf("%+v", d)
	if strings.Contains(all, "Colima") || strings.Contains(all, "every 5 seconds") || d.Fix == nil || d.Fix.Do != FixRepair {
		t.Errorf("%s", all)
	}
	has(t, "alert", all, "ssh alpha", "ferrybox goes on trying")

	g.turn(NoPermission)
	g.run(time.Minute)
	if d := g.one(); d.Title != "Docker on alpha does not answer" || d.Fix != nil {
		t.Errorf("%+v", d)
	}
	has(t, "todo", fmt.Sprintf("%+v", g.one().Todo), "usermod -aG docker")
	g.turn(Healthy)
	g.run(2 * time.Minute)
	if d := g.said("recovered: Docker answers again")[0]; !strings.HasPrefix(d.Link, "/docker/alerts/") {
		t.Errorf("%+v", d)
	}
	g.none()

	// This computer is offline: that is no news about the server.
	*net = ""
	g.turn(Unreachable)
	g.run(20 * time.Minute)
	g.said()
	g.none()
	*net = "b"
	g.run(4 * time.Minute)
	g.said("alert: Docker on alpha can't be reached")
}

// TestAlertServerRounds: what is counted in rounds of 10 seconds holds with
// rounds of a minute.
func TestAlertServerRounds(t *testing.T) {
	kinds := func(every time.Duration) string {
		g, _ := newServerRig(t)
		g.every = every
		g.ask("PUT", "/settings", `{"kinds":{"busy":true}}`, 200, nil)
		g.box("web").Usage = &Usage{CPU: 390, Memory: gb / 10}
		g.box("sick").State = StateUnhealthy
		g.box("migrate").State = StateStopped // exit code 0, restart no
		g.box("migrate").Restart = "no"
		g.run(45 * time.Minute)
		var out []string
		for _, a := range g.all().Open {
			out = append(out, string(a.Kind)+" "+a.Container)
		}
		return strings.Join(out, ", ")
	}
	fast, slow := kinds(10*time.Second), kinds(time.Minute)
	if fast != slow || !strings.Contains(slow, "busy web") || !strings.Contains(slow, "health sick") || strings.Contains(slow, "migrate") {
		t.Errorf("every 10 seconds: %s\nevery minute:     %s", fast, slow)
	}
}

func TestAlertServerOOM(t *testing.T) {
	g, _ := newServerRig(t)
	c := g.box("vector")
	c.MemLimit, c.Usage = 256<<20, &Usage{Memory: 250 << 20}
	g.run(2 * time.Minute)
	hit := func() {
		c := g.box("vector")
		g.event(Event{At: g.at, Action: "oom", ID: c.ID, Name: "vector"})
		g.die("vector", 137)
		c.State, c.Restarts = StateRunning, c.Restarts+1
		g.at = g.at.Add(oomGather)
		g.readKernel()
	}
	hit()
	g.run(time.Minute)
	e := g.said("alert: vector hit its memory limit")[0]
	if e.Body != "Its limit is 256 MB. Docker as a whole had memory left." {
		t.Errorf("%q", e.Body)
	}
	first := g.at.Add(-time.Minute - oomGather)
	for range 2 {
		g.run(2 * time.Minute)
		hit()
	}
	last := g.at.Add(-oomGather)
	g.run(time.Minute)
	g.said()
	d := g.one()
	has(t, "body", d.Body, "Its limit is 256 MB", fmt.Sprintf("It happened 3 times since %s, last at %s.", clockText(first), clockText(last)))
	if n := strings.Count(steps(d), "ended for memory again"); n != 2 {
		t.Errorf("%d in %s", n, steps(d))
	}
}

// TestAlertOOMBefore: a container was ended for memory before ferrybox was
// connected.
func TestAlertOOMBefore(t *testing.T) {
	g, _ := newServerRig(t)
	at := g.at
	c := Container{ID: id64(9), Name: "vector", State: StateRunning, Restart: "always", Restarts: 3, MemLimit: 256 << 20, Since: at.Add(-time.Hour), Usage: &Usage{Memory: 1 << 20}}
	for _, ago := range []time.Duration{30 * time.Hour, 3 * time.Hour, 2 * time.Hour, 2*time.Hour - time.Second, time.Hour} {
		g.event(Event{At: at.Add(-ago), Action: "oom", ID: c.ID, Name: c.Name, Past: true})
	}
	g.boxes = append(g.boxes, c)
	// One that stays ended, of which only the container itself still tells.
	dead := Container{ID: id64(8), Name: "job", State: StateStopped, OOMKilled: true, Restart: "no", MemLimit: 64 << 20, Since: at.Add(-5 * time.Hour)}
	code := 137
	dead.Exit = &code
	g.boxes = append(g.boxes, dead)
	g.live = at
	g.run(time.Minute)
	list := g.all().Open
	if len(list) != 2 {
		t.Fatalf("%+v", list)
	}
	for _, a := range list {
		d := g.page(a.ID)
		switch d.Container {
		case "vector":
			has(t, "body", d.Body, "256 MB", fmt.Sprintf("3 times since %s, last at %s", clockText(at.Add(-3*time.Hour)), clockText(at.Add(-time.Hour))))
			has(t, "facts", fmt.Sprint(d.Facts), "Restarts", "3 since")
		case "job":
			has(t, "body", d.Body, "64 MB", "It happened at "+clockText(at.Add(-5*time.Hour)))
		}
		has(t, "title", d.Title, "hit its memory limit")
	}
	g.posts = nil
	// It ends by itself, and is not told again when ferrybox starts anew.
	g.run(20 * time.Minute)
	for _, a := range g.all().Open {
		if a.Container == "vector" {
			t.Errorf("still open: %+v", a)
		}
	}
	g.start()
	g.event(Event{At: at.Add(-time.Hour), Action: "oom", ID: c.ID, Name: c.Name, Past: true})
	g.posts = nil
	g.run(2 * time.Minute)
	g.said()
}

func TestRecall(t *testing.T) {
	f := newFakeEngine()
	at := f.now.Add(-time.Hour)
	f.past = []string{fmt.Sprintf(`{"Type":"container","Action":"oom","Actor":{"ID":"%s","Attributes":{"name":"vector"}},"timeNano":%d}`, id64(1), at.UnixNano())}
	s, c := testService(t, f)
	var got []Event
	s.heard = append(s.heard, func(e Event) { got = append(got, e) })
	s.recall(short(t), c)
	if len(got) != 1 || !got[0].Past || !got[0].At.Equal(at) || got[0].Name != "vector" || got[0].Action != "oom" {
		t.Errorf("%+v", got)
	}
}
