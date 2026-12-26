package alerts

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/judge"
	"github.com/Phuzle/ferrybox/internal/send"
)

// What this side makes and what a probe does with it: a Config goes sealed to
// the probe's own judge, and what that raises comes back.
func TestTheProbeWorksByIt(t *testing.T) {
	e := newEnv(t, nil)
	slack := e.add(send.Slack)
	e.use(slack, RuleDown, probe.RuleDisk)
	e.servers = []Server{{Host: "db", On: true, Answers: true}, {Host: "web", On: true, Answers: true}}
	e.Service.Address = func(host string) string { return host + ".example.com:22" }

	if err := e.setSettings(e.ctx, func(s *settings) { s.Peers = true }); err != nil {
		t.Fatal(err)
	}

	private, err := probe.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := probe.PublicKey(private)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := probe.Seal(public, *e.config("web"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := probe.Open(private, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Peers) != 1 || c.Peers[0].Host != "db" {
		t.Fatalf("%+v", c.Peers)
	}

	now := e.time()
	j := judge.New(judge.State{}, nil)
	j.SetConfig(&c, now)
	in := judge.Input{Memory: 8 << 30, Disks: []probe.Disk{{Mount: "/", Size: 100 << 30, Used: 50 << 30}}, Peers: map[string]bool{"db": true}}
	var told []string
	pass := func(minutes int) (changed []probe.Alert) {
		for range 4 * minutes {
			now = e.pass(15 * time.Second)
			in.Now = now
			j.Tick(in)
			for _, m := range j.Due(now) {
				told = append(told, m.Channel.ID+" "+m.Title)
				j.Done(now, m, nil, 0)
			}
			changed = append(changed, j.Changed()...)
		}
		e.Heard("web", now, probe.Head{Protocol: 1, Config: c.ID, Tests: true, Channels: j.Channels}, changed, nil)
		return changed
	}
	pass(10)
	if len(told) != 0 {
		t.Fatalf("%q", told)
	}

	in.Peers = map[string]bool{"db": false}
	in.Disks[0].Used = 95 << 30
	list := pass(12)
	slices.Sort(told)
	if len(told) != 2 || !strings.HasPrefix(told[0], slack+" Disk ") || told[1] != slack+" db does not answer" {
		t.Errorf("%q", told)
	}
	kinds := map[string]string{}
	for _, a := range list {
		kinds[a.Rule] = a.Kind
	}
	if kinds[peerRule] != probe.RulePeer || kinds["disk"] != probe.RuleDisk {
		t.Errorf("%v", kinds)
	}
	// Both are known here, with where they were told.
	open := map[string]Alert{}
	for _, a := range e.open() {
		open[a.Kind] = a
	}
	if len(open) != 2 {
		t.Errorf("%+v", open)
	}
	rows, err := e.items(e.ctx, `WHERE source = ?`, sourceProbe)
	if err != nil || len(rows) != 2 {
		t.Fatalf("%+v %v", rows, err)
	}
	for _, a := range rows {
		if len(a.more.Told) != 1 || a.more.Told[0].At == nil || a.more.Told[0].Channel != slack {
			t.Errorf("%s: %+v", a.title, a.more.Told)
		}
	}

	told = nil
	in.Peers = map[string]bool{"db": true}
	in.Disks[0].Used = 50 << 30
	pass(30)
	if slices.Sort(told); len(told) != 2 || told[1] != slack+" db answers again" {
		t.Errorf("%q", told)
	}
	if o := e.open(); len(o) != 0 {
		t.Errorf("%+v", o)
	}
}
