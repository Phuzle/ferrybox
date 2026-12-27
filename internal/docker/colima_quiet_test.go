package docker

import (
	"testing"
	"time"
)

func TestTurns(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return at }
	var x turns
	if x.quiet(at) {
		t.Error("quiet before anything")
	}
	leave, err := x.goAlone("it", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.goAlone("another", now); err == nil {
		t.Error("two went alone")
	}
	if at = at.Add(time.Minute); !x.quiet(at) || !x.quiet(at.Add(-2*time.Minute)) {
		t.Error("not quiet while it goes on")
	}
	leave()
	for after, want := range map[time.Duration]bool{-2 * time.Minute: false, -30 * time.Second: true, 0: true, time.Second: false} {
		if x.quiet(at.Add(after)) != want {
			t.Errorf("%s after its end: quiet is %v", after, !want)
		}
	}
	a, err1 := x.join("a")
	b, err2 := x.join("b")
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	a()
	if _, err := x.goAlone("it", now); err == nil {
		t.Error("it went alone beside b")
	}
	b()
	if _, err := x.goAlone("it", now); err != nil {
		t.Error(err)
	}
}

// While ferrybox restarts Colima, all that happens to Docker and to the
// containers is its own doing: no alert. After it, alerts are as before.
func TestAlertsQuiet(t *testing.T) {
	g := newAlertRig(t)
	g.Control = &Control{Engine: g.Engine}
	web := g.box("web")
	loop := func(from, n int) {
		for i := range n {
			web.Restarts = from + i
			one := 1
			g.event(Event{At: g.at, Action: "die", ID: web.ID, Name: "web", Exit: &one})
			g.run(20 * time.Second)
		}
	}
	g.run(time.Minute)

	leave, err := g.Control.turns.goAlone("Colima is being restarted", func() time.Time { return g.at })
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []Health{Unreachable, Fault, Stopped, Fault} {
		g.turn(h)
		g.run(5 * time.Minute)
	}
	g.turn(Healthy)
	loop(1, 8)
	died := 137
	g.event(Event{At: g.at, Action: "oom", ID: web.ID, Name: "web"})
	g.event(Event{At: g.at, Action: "die", ID: web.ID, Name: "web", Exit: &died})
	leave()
	g.run(10 * time.Minute)
	g.said()
	g.none()

	// And they speak again.
	loop(20, 8)
	if len(g.posts) != 1 {
		t.Fatalf("a container that ends again and again: %+v", g.posts)
	}
	g.posts = nil
	g.turn(Fault)
	g.run(10 * time.Minute)
	if len(g.posts) != 1 {
		t.Errorf("Docker does not answer: %+v", g.posts)
	}
}

// A rule does nothing meanwhile, and starts to count anew after it.
func TestRulesQuiet(t *testing.T) {
	x := newRuleRig(t)
	x.box("web", "", "app:1")
	x.used["web"] = sample{memory: 100 << 20}
	id := x.rule(RuleIdle, RuleSettings{Container: "web", Hours: 1})
	x.run(40*time.Minute, 10*time.Second)
	leave, err := x.g.Control.turns.goAlone("Colima is being restarted", func() time.Time { return x.at })
	if err != nil {
		t.Fatal(err)
	}
	x.run(40*time.Minute, 10*time.Second)
	leave()
	x.run(50*time.Minute, 10*time.Second)
	x.wrote()
	x.run(15*time.Minute, 10*time.Second)
	x.wrote("stop web")
	if x.logOf(id) == "" {
		t.Error("the rule wrote nothing")
	}
}
