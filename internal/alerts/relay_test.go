package alerts

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
	"github.com/Phuzle/ferrybox/internal/send/sendtest"
)

// withRelay is a service that knows a fake Relay on this computer, and really
// sends to it.
func withRelay(t *testing.T) (*env, *sendtest.Relay) {
	t.Helper()
	old := step
	step = func(ctx context.Context, _ time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Millisecond):
			return true
		}
	}
	t.Cleanup(func() { step = old })
	r := sendtest.NewRelay("acme")
	t.Cleanup(r.Close)
	e := newEnv(t, nil)
	e.Relay = r.URL
	e.Send = send.Send
	return e, r
}

func (e *env) until(id string, want ...string) Connect {
	e.t.Helper()
	for range 1000 {
		c, err := e.connectOf(id)
		if err != nil {
			e.t.Fatal(err)
		}
		if slices.Contains(want, c.State) {
			return c
		}
		time.Sleep(5 * time.Millisecond)
	}
	c, _ := e.connectOf(id)
	e.t.Fatalf("it stays %q, not %q", c.State, want)
	return c
}

func (e *env) connect(r *sendtest.Relay, k sendtest.Key) {
	e.t.Helper()
	c, err := e.connectRelay(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	r.Approve(k)
	e.until(c.ID, ConnectDone, ConnectNoPhone)
}

func (e *env) config(host string) *probe.Config {
	e.t.Helper()
	c, err := e.Config(host)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

// take has a server take its Config, and do with its watch what a probe does.
func (e *env) take(host string) *probe.Config {
	e.t.Helper()
	c := e.config(host)
	e.Heard(host, e.time(), probe.Head{Protocol: 1, Config: c.ID, Tests: true}, nil, nil)
	if c.Alive != nil {
		for _, ch := range c.Channels {
			if ch.ID == c.Alive.Channel {
				m := send.Message{ID: "alive " + host, Tone: send.Bad, Urgent: true, Host: host, Title: "Is silent"}
				if err := send.Alive(e.ctx, ch, c.Alive.Name, time.Duration(c.Alive.After)*time.Second, m); err != nil {
					e.t.Fatal(err)
				}
			}
		}
	}
	return c
}

func texts(r *sendtest.Relay) []string {
	got, bad := r.Got()
	out := append([]string{}, bad...)
	for _, g := range got {
		out = append(out, g.Phone+": "+g.Title)
	}
	return out
}

func working(r *sendtest.Relay) []string {
	var out []string
	gone := map[string]bool{}
	for _, k := range r.Keys() { // a key goes with the one that made it
		if gone[k.ID] = k.Revoked || gone[k.Parent]; !gone[k.ID] {
			out = append(out, k.Name)
		}
	}
	slices.Sort(out)
	return out
}

func master() sendtest.Key {
	return sendtest.Key{Name: "ferrybox", Topics: []string{"*"}, CreateTopics: true, CreateKeys: true}
}

func TestRelayConnect(t *testing.T) {
	e, r := withRelay(t)
	phone := sendtest.NewPhone("Pixel")
	c, err := e.connectRelay(e.ctx)
	if err != nil || c.State != ConnectWaiting || c.Code == "" || !strings.Contains(c.URL, c.Code) {
		t.Fatalf("%+v %v", c, err)
	}
	if s := r.Suggested(); s["createKeys"] != true || s["createTopics"] != true || s["send"] != "all" {
		t.Errorf("suggested %v", s)
	}
	r.Approve(master())
	e.until(c.ID, ConnectNoPhone)
	list, _ := e.channelList(e.ctx)
	if len(list) != 2 || list[1].Kind != send.Relay && list[0].Kind != send.Relay {
		t.Fatalf("%+v", list)
	}
	r.SetPhones("acme-ferrybox", phone)
	e.until(c.ID, ConnectDone)
	id := e.relay().ID
	for _, rule := range e.rules {
		if rule.On && !slices.Contains(rule.Channels, id) {
			t.Errorf("%s does not tell there", rule.ID)
		}
	}
	if res, err := e.tryChannel(e.ctx, id); err != nil || !res.Mac.OK {
		t.Fatalf("%+v %v", res, err)
	}
	if got := texts(r); !slices.Equal(got, []string{"Pixel: This is a test"}) {
		t.Errorf("%q", got)
	}

	// Each server gets a key that can do nothing but send.
	e.servers = []Server{{Host: "web", On: true, Answers: true}, {Host: "db", On: true, Answers: true}, {Host: "off"}}
	if c := e.config("web"); len(c.Channels) != 0 || c.Alive != nil {
		t.Errorf("before it has a key: %+v", c)
	}
	e.turn(time.Second)
	web, db := e.take("web"), e.take("db")
	if len(web.Channels) != 1 || web.Alive == nil || web.Alive.After != 300 || web.Channels[0].Secret == db.Channels[0].Secret {
		t.Fatalf("%+v", web)
	}
	for _, k := range r.Keys()[1:] {
		if k.Parent == "" || k.CreateKeys || k.CreateTopics || len(k.Topics) != 1 {
			t.Errorf("%+v", k)
		}
	}
	if w := r.Watches(); len(w) != 2 {
		t.Errorf("%q", w)
	}
	// None of it is where it could be read.
	e.mu.Lock()
	logs := e.log.String()
	e.mu.Unlock()
	for _, k := range r.Keys() {
		if strings.Contains(logs, k.Token) {
			t.Errorf("the key %s is in the log", k.Name)
		}
	}
	var path string
	_ = e.d.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path)
	for _, end := range []string{"", "-wal"} {
		b, _ := os.ReadFile(filepath.Clean(path) + end)
		for _, k := range r.Keys() {
			if strings.Contains(string(b), k.Token) {
				t.Errorf("the key %s is in the database", k.Name)
			}
		}
	}

	// A server that is not monitored any more: first the watch, then the key.
	e.servers[1].On = false
	e.turn(time.Second)
	if w, k := r.Watches(), working(r); len(w) != 1 || !slices.Equal(k, []string{"ferrybox", "ferrybox: web"}) {
		t.Errorf("%q %q", w, k)
	}
	if ids, _ := e.secrets.List(); len(ids) != 2 {
		t.Errorf("%v", ids)
	}
	// Without the watch of a server, that is ended once the server knows.
	no := false
	_ = e.setSettings(e.ctx, func(s *settings) { s.Silent = no })
	e.config("web")
	e.turn(time.Second)
	if len(r.Watches()) != 1 {
		t.Error("ended before the server took it")
	}
	e.take("web")
	e.turn(time.Second)
	if w := r.Watches(); len(w) != 0 {
		t.Errorf("%q", w)
	}

	// Removed: everything at Relay goes too.
	if err := e.removeChannel(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	for i := 0; len(working(r)) > 0; i++ {
		if i > 400 {
			t.Fatalf("%q are left", working(r))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ids, _ := e.secrets.List(); len(ids) != 0 {
		t.Errorf("%v", ids)
	}
	if got := texts(r); len(got) != 1 {
		t.Errorf("%q", got)
	}
}

func TestRelayRefused(t *testing.T) {
	e, r := withRelay(t)
	for state, want := range map[string]string{"denied": ConnectRefused, "expired": ConnectExpired} {
		c, err := e.connectRelay(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		r.Decide(state)
		e.until(c.ID, want)
	}
	if e.relay() != nil {
		t.Error("connected without a yes")
	}
	// One that may not send anywhere is given back.
	c, _ := e.connectRelay(e.ctx)
	r.Approve(sendtest.Key{Name: "useless"})
	if got := e.until(c.ID, ConnectRefused); got.Error == "" {
		t.Errorf("%+v", got)
	}
	if w := working(r); len(w) != 0 || e.relay() != nil {
		t.Errorf("%q", w)
	}
	r.Close()
	if _, err := e.connectRelay(e.ctx); err == nil {
		t.Error("Relay is not there, and nobody says so")
	}
}

// A key that ends, a server with a long name, and another topic of the user's:
// ours is made, and the next time only that one is asked for.
func TestRelayFirst(t *testing.T) {
	e, r := withRelay(t)
	r.AddTopic("news", sendtest.NewPhone("Pixel"))
	long := strings.Repeat("long-name-", 9)
	e.servers = []Server{{Host: long, On: true, Answers: true}}
	k := master()
	ends := time.Now().Add(90 * 24 * time.Hour).UTC().Truncate(time.Second)
	k.Ends = &ends
	e.connect(r, k)
	if c := e.relay(); c == nil || c.Relay.Topic != "acme-ferrybox" || !c.Relay.Ends.Equal(ends) {
		t.Fatalf("%+v", c)
	}
	e.turn(time.Second)
	if w := working(r); len(w) != 2 || !strings.HasPrefix(w[1], "ferrybox: long-name-") {
		t.Errorf("%q", w)
	}
	if _, err := e.connectRelay(e.ctx); err != nil {
		t.Fatal(err)
	}
	if s := r.Suggested(); fmt.Sprint(s["send"]) != "[ferrybox]" || s["createTopics"] == true {
		t.Errorf("suggested %v", s)
	}
	r.Approve(sendtest.Key{Name: "second", Topics: []string{"ferrybox"}, CreateKeys: true})
}

func TestRelayAgain(t *testing.T) {
	e, r := withRelay(t)
	r.AddTopic("ferrybox", sendtest.NewPhone("Pixel"))
	e.servers = []Server{{Host: "web", On: true, Answers: true}, {Host: "asleep", On: true}}
	e.connect(r, master())
	id := e.relay().ID
	e.turn(time.Second)
	old := e.take("web")
	e.take("asleep")
	again := master()
	again.Name = "second"
	e.connect(r, again)
	if e.relay().ID != id {
		t.Error("it is another channel now")
	}
	e.turn(time.Second)
	now := e.take("web")
	if now.Channels[0].Secret == old.Channels[0].Secret {
		t.Fatal("still the old key")
	}
	e.turn(time.Second)
	// The one that sleeps still has the old key, so that goes on.
	if w := working(r); !slices.Contains(w, "ferrybox") || !slices.Contains(w, "ferrybox: asleep") {
		t.Errorf("%q", w)
	}
	e.take("asleep")
	e.turn(time.Second)
	if w := working(r); !slices.Equal(w, []string{"ferrybox: asleep", "ferrybox: web", "second"}) {
		t.Errorf("%q", w)
	}
	if w := r.Watches(); len(w) != 2 {
		t.Errorf("%q", w)
	}
	if ids, _ := e.secrets.List(); len(ids) != 3 {
		t.Errorf("%v", ids)
	}
	r.Pass(4 * time.Minute)
	if got := texts(r); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestRelayWithoutChildKeys(t *testing.T) {
	e, r := withRelay(t)
	r.Old = true
	r.AddTopic("ferrybox", sendtest.NewPhone("Pixel"))
	e.servers = []Server{{Host: "web", On: true, Answers: true}}
	e.connect(r, master())
	e.turn(time.Second)
	c := e.config("web")
	list, _ := e.channelList(e.ctx)
	i := slices.IndexFunc(list, func(c Channel) bool { return c.Kind == send.Relay })
	if len(c.Channels) != 1 || c.Channels[0].Secret == "" || !list[i].Shared {
		t.Errorf("%+v %+v", c, list[i])
	}
}

// TestSilentAndDown has Relay and this computer both see that a server is
// gone.
func TestSilentAndDown(t *testing.T) {
	down := func(e *env) {
		e.check("web", "down", "db", "up")
		e.pass(5 * time.Minute)
		e.check("web", "down", "db", "up")
	}
	setup := func(t *testing.T) (*env, *sendtest.Relay) {
		e, r := withRelay(t)
		r.AddTopic("ferrybox", sendtest.NewPhone("Pixel"))
		e.servers = []Server{{Host: "web", On: true, Answers: true}}
		e.connect(r, master())
		e.turn(time.Second)
		e.take("web")
		e.check("web", "up", "db", "up")
		return e, r
	}
	t.Run("it is gone", func(t *testing.T) {
		e, r := setup(t)
		r.Pass(6 * time.Minute)
		down(e)
		for range 10 {
			e.turn(time.Minute)
		}
		if got := texts(r); !slices.Equal(got, []string{"Pixel: web: Is silent"}) {
			t.Fatalf("%q", got)
		}
		open := e.open()
		if len(open) != 1 || !slices.ContainsFunc(open[0].Told, func(t Told) bool { return t.Channel == e.relay().ID && t.Error == "" }) {
			t.Errorf("%+v", open)
		}
		// Its probe says itself that it is back.
		e.check("web", "up", "db", "up")
		e.turn(time.Second)
		if got := texts(r); len(got) != 1 {
			t.Errorf("%q", got)
		}
	})
	t.Run("only from here", func(t *testing.T) {
		e, r := setup(t)
		down(e)
		e.turn(time.Second)
		if got := texts(r); len(got) != 0 {
			t.Fatalf("%q", got)
		}
		for range 5 {
			e.turn(time.Minute)
		}
		got, bad := r.Got()
		if len(got) != 1 || len(bad) != 0 || !strings.Contains(got[0].Body, "still reaches Relay") {
			t.Fatalf("%+v %q", got, bad)
		}
		e.check("web", "up", "db", "up")
		e.turn(time.Second)
		if got := texts(r); len(got) != 2 {
			t.Errorf("%q", got)
		}
	})
}

func TestKeyEnds(t *testing.T) {
	e, r := withRelay(t)
	r.AddTopic("ferrybox", sendtest.NewPhone("Pixel"))
	k := master()
	ends := noon.AddDate(5, 0, 0) // the fake Relay goes by the real time
	k.Ends = &ends
	e.connect(r, k)
	e.turn(time.Second)
	list, _ := e.channelList(e.ctx)
	if i := slices.IndexFunc(list, func(c Channel) bool { return c.Kind == send.Relay }); list[i].Ends == nil || !list[i].Ends.Equal(ends) {
		t.Errorf("%+v", list[i])
	}
	if o := e.open(); len(o) != 0 {
		t.Errorf("%+v", o)
	}
	e.clock = ends.AddDate(0, 0, -14).Add(time.Hour)
	e.turn(0)
	e.turn(time.Minute)
	if o := e.open(); len(o) != 1 || !strings.HasPrefix(o[0].ID, "channel:") {
		t.Fatalf("%+v", o)
	}
	if got := texts(r); len(got) != 1 {
		t.Errorf("%q", got)
	}
	for range 5 {
		e.turn(24 * time.Hour)
	}
	if got := texts(r); len(got) != 1 {
		t.Errorf("told again: %q", got)
	}
	// A new key ends it.
	k.Ends = nil
	e.connect(r, k)
	e.turn(time.Second)
	if o := e.open(); len(o) != 0 {
		t.Errorf("%+v", o)
	}
}

func TestTryAsksTheServers(t *testing.T) {
	e := newEnv(t, nil)
	id := e.add(send.Slack)
	e.servers = []Server{{Host: "web", On: true, Answers: true}, {Host: "older", On: true, Answers: true}}
	e.Heard("web", e.time(), probe.Head{Protocol: 1, Tests: true}, nil, nil)
	e.Heard("older", e.time(), probe.Head{Protocol: 1}, nil, nil)
	e.Service.Visit = func(h string) {
		go func() {
			c, err := e.Config(h)
			if err != nil || c.Test == nil || c.Test.Channel != id {
				t.Errorf("%+v %v", c, err)
				return
			}
			sent := c.Test.At.Add(time.Second)
			e.Heard(h, e.time(), probe.Head{Protocol: 1, Tests: true, Config: c.ID, Channels: map[string]probe.ChannelState{id: {Sent: &sent}}}, nil, nil)
		}()
	}
	res, err := e.tryChannel(e.ctx, id)
	if err != nil || !res.Mac.OK || len(res.Hosts) != 1 || !res.Hosts[0].OK || res.Hosts[0].Host != "web" {
		t.Errorf("%+v %v", res, err)
	}
}
