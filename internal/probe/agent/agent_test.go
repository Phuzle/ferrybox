package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/judge"
	"github.com/Phuzle/ferrybox/internal/probe/store"
	"github.com/Phuzle/ferrybox/internal/probe/system"
	"github.com/Phuzle/ferrybox/internal/send"
)

const gb = 1 << 30

// server is a made-up one, on the fake clock of synctest.
type server struct {
	t       *testing.T
	mu      sync.Mutex
	o       Options
	private string
	public  string
	skew    time.Duration // how wrong its clock is
	boot    string

	cpu        float64 // percent
	busy       float64
	total      uint64
	used       int64
	containers map[string]system.Container

	sent   []string
	fail   error
	alive  []string
	forgot []string
	peers  map[string]bool
	logs   []string

	stop func() error
}

func (s *server) Facts() system.Facts {
	return system.Facts{OS: "Debian GNU/Linux 13 (trixie)", Kernel: "6.12", BootID: s.boot, Boot: time.Now().Add(-time.Hour)}
}
func (s *server) Started() map[string]int { return nil }

// sleep lets the probe go on. What the test changes is only looked at then.
func (s *server) sleep(d time.Duration) {
	s.mu.Lock()
	s.mu.Unlock()
	time.Sleep(d)
	synctest.Wait()
	s.mu.Lock()
	s.mu.Unlock()
}
func (s *server) Own() (time.Duration, int64) {
	return time.Duration(time.Since(start).Seconds() * float64(time.Millisecond) / 2), 9 << 20
}

var start = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) // synctest's

func (s *server) Read(now time.Time) system.Reading {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := make(map[string]system.Container, len(s.containers))
	for k, v := range s.containers {
		c[k] = v
	}
	r := system.Reading{At: now, Cores: 4, Load: 1, Memory: 8 * gb, Available: 6 * gb, Containers: c,
		Disks: []probe.Disk{{Mount: "/", Size: 100 * gb, Used: s.used}}}
	total := uint64(time.Since(start) / time.Millisecond)
	s.busy += s.cpu / 100 * float64(total-s.total)
	s.total = total
	r.SetTicks(uint64(s.busy+0.5), total)
	return r
}

func newServer(t *testing.T) *server {
	private, err := probe.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	s := &server{t: t, private: private, boot: "one", cpu: 5, used: 50 * gb, containers: map[string]system.Container{}, peers: map[string]bool{}}
	s.public, _ = probe.PublicKey(private)
	dir := t.TempDir()
	for _, d := range []string{"data", "run", "inbox"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	s.o = Options{
		Data: filepath.Join(dir, "data"), Run: filepath.Join(dir, "run"), Inbox: filepath.Join(dir, "inbox", "config"), Health: filepath.Join(dir, "health"),
		Key: private, Version: "1.2.3", Source: s,
		Send: func(ctx context.Context, c send.Channel, m send.Message) error {
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.fail == nil {
				s.sent = append(s.sent, c.ID+": "+m.Host+": "+m.Title+" / "+m.Body)
			}
			return s.fail
		},
		Alive: func(_ context.Context, c send.Channel, name string, after time.Duration, m send.Message) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.alive = append(s.alive, fmt.Sprint(c.ID, " ", name, " ", after, " ", m.Host, " ", m.Body))
			return s.fail
		},
		Forget: func(_ context.Context, c send.Channel, name string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.forgot = append(s.forgot, c.ID+" "+name)
			return nil
		},
		Dial: func(_ context.Context, address string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.peers[address] {
				return nil
			}
			return errors.New("refused")
		},
		Log:   func(f string, v ...any) { s.logs = append(s.logs, fmt.Sprintf(f, v...)) },
		Ready: func(string) {}, Now: func() time.Time {
			s.mu.Lock()
			defer s.mu.Unlock()
			return time.Now().Add(s.skew)
		},
		Elapsed: func() time.Duration { return time.Since(start) },
	}
	return s
}

func (s *server) run() {
	s.t.Helper()
	a, err := New(s.o)
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- a.Run(ctx) }()
	synctest.Wait()
	s.stop = func() error { cancel(); err := <-done; synctest.Wait(); return err }
}

func (s *server) config(change func(c *probe.Config)) probe.Config {
	c := probe.Config{ID: "c1", Protocol: probe.Protocol, Made: time.Now().Add(s.skew), Host: "web-prod",
		Rules:    []probe.Rule{{ID: "r1", Kind: probe.RuleCPU, Value: 90, Minutes: 2, Channels: []string{"hook"}}},
		Channels: []send.Channel{{ID: "hook", Kind: send.Webhook, Secret: "top secret"}}}
	if change != nil {
		change(&c)
	}
	return c
}

func (s *server) put(c probe.Config) {
	s.t.Helper()
	b, err := probe.Seal(s.public, c)
	if err != nil {
		s.t.Fatal(err)
	}
	s.drop(b)
}

func (s *server) drop(b []byte) {
	s.t.Helper()
	os.WriteFile(s.o.Inbox+".new", b, 0o644)
	if err := os.Rename(s.o.Inbox+".new", s.o.Inbox); err != nil {
		s.t.Fatal(err)
	}
}

type got struct {
	head    probe.Head
	minutes []probe.Sample
	fine    []probe.Sample
	events  []probe.Event
	alerts  []probe.Alert
	end     *probe.End
}

func parse(t *testing.T, b []byte) (g got) {
	t.Helper()
	for line := range bytes.Lines(b) {
		var l probe.Line
		if err := json.Unmarshal(line, &l); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		switch {
		case l.Head != nil:
			g.head = *l.Head
		case l.Sample != nil && l.Sample.Step == 60:
			g.minutes = append(g.minutes, *l.Sample)
		case l.Sample != nil:
			g.fine = append(g.fine, *l.Sample)
		case l.Event != nil:
			g.events = append(g.events, *l.Event)
		case l.Alert != nil:
			g.alerts = append(g.alerts, *l.Alert)
		case l.End != nil:
			g.end = l.End
		}
	}
	if g.end == nil {
		t.Fatal("no end")
	}
	return g
}

func (s *server) read(since, fine int64) got {
	s.t.Helper()
	var b bytes.Buffer
	if err := Answer(&b, Ask{Data: s.o.Data, Run: s.o.Run, Version: "9", Since: since, Fine: fine, Now: time.Now().Add(s.skew)}); err != nil {
		s.t.Fatal(err)
	}
	return parse(s.t, b.Bytes())
}

func (g got) kinds() string {
	var out []string
	for _, e := range g.events {
		out = append(out, e.Kind)
	}
	return strings.Join(out, " ")
}

func TestProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		id := "0123456789ab"
		s.containers[id] = system.Container{Inode: 1, Memory: gb, Limit: 2 * gb}
		s.run()

		// From its first second on there is something to read.
		g := s.read(0, 0)
		h := g.head
		if h.Version != "1.2.3" || h.Key != s.public || h.Protocol != probe.Protocol || h.Cores != 4 || h.Memory != 8*gb || h.OS == "" || h.Config != "" ||
			!h.Alive.Equal(start) || !h.Now.Equal(start) || len(h.Disks) != 1 || h.Encrypted || len(g.minutes)+len(g.fine) != 0 || g.kinds() != "start" {
			t.Errorf("%+v", g)
		}

		s.sleep(50 * time.Second)
		if g = s.read(0, 0); len(g.fine) != 3 || len(g.minutes) != 0 {
			t.Errorf("after 50 s: %d and %d", len(g.fine), len(g.minutes))
		}
		s.put(s.config(nil))
		s.sleep(20 * time.Second)
		g = s.read(0, 0)
		if g.head.Config != "c1" || g.head.ConfigError != "" || len(g.fine) != 4 || len(g.minutes) != 1 || g.end.Next != start.Unix()+60 {
			t.Errorf("after 70 s: %+v", g)
		}
		if m := g.minutes[0]; m.CPU != 5 || m.At != start.Unix()+60 || m.Containers[id].Memory != gb || m.Disks[0] != 50*gb || m.CPUMax != 5 {
			t.Errorf("%+v", m)
		}

		s.cpu = 99
		s.sleep(150 * time.Second)
		want := "hook: web-prod: CPU busy for 2 min / Over 90%, now 99%."
		if !slices.Equal(s.sent, []string{want}) {
			t.Errorf("sent %q", s.sent)
		}
		g = s.read(g.end.Next, -1)
		if len(g.alerts) != 1 || len(g.alerts[0].Told) != 1 || g.alerts[0].Told[0].At == nil || g.alerts[0].Ended != nil || len(g.minutes) != 2 || len(g.fine) != 0 || len(g.events) != 0 {
			t.Errorf("%+v", g)
		}
		if g.head.Channels["hook"].Sent == nil {
			t.Errorf("%+v", g.head.Channels)
		}

		// It is started again: nothing is told twice.
		if err := s.stop(); err != nil {
			t.Fatal(err)
		}
		s.run()
		s.sleep(3 * time.Minute)
		if len(s.sent) != 1 {
			t.Errorf("sent %q", s.sent[1:])
		}
		s.cpu = 3
		s.sleep(10 * time.Minute)
		if len(s.sent) != 2 || !strings.Contains(s.sent[1], "CPU is not busy any more") {
			t.Errorf("sent %q", s.sent)
		}
		g = s.read(0, start.Unix())
		if g.kinds() != "start start" || g.events[1].From == nil || !g.events[1].Clean || g.events[0].ID >= g.events[1].ID {
			t.Errorf("%+v", g.events)
		}
		if n := len(g.minutes); n < 15 || n > 17 {
			t.Errorf("%d minutes", n)
		}
		if g.head.Own.CPU < 0.04 || g.head.Own.CPU > 0.06 || g.head.Own.Disk < 9<<20 || g.head.Own.Disk > 11<<20 {
			t.Errorf("%+v", g.head.Own)
		}
		s.stop()

		// Nothing in the files but the sealed Config has the secret.
		filepath.Walk(s.o.Data, func(p string, st os.FileInfo, err error) error {
			if err == nil && st.Mode().IsRegular() {
				if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("top secret")) {
					t.Errorf("a secret in %s", p)
				}
				if runtime.GOOS != "windows" && filepath.Base(p) == configFile && st.Mode().Perm() != 0o600 {
					t.Errorf("%s: %s", p, st.Mode())
				}
			}
			return nil
		})
		for _, l := range s.logs {
			if strings.Contains(l, "secret") {
				t.Errorf("logged: %s", l)
			}
		}
	})
}

func TestCutOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		s.run()
		s.put(s.config(func(c *probe.Config) {
			c.Rules[0] = probe.Rule{ID: "b", Kind: probe.RuleRestart, Channels: []string{"hook"}}
		}))
		s.sleep(10*time.Minute + 20*time.Second)
		// The power goes: what was written until then is all there is.
		kept := map[string][]byte{}
		list, _ := os.ReadDir(s.o.Data)
		for _, f := range list {
			kept[f.Name()], _ = os.ReadFile(filepath.Join(s.o.Data, f.Name()))
		}
		s.stop()
		for name, b := range kept {
			os.WriteFile(filepath.Join(s.o.Data, name), b, 0o600)
		}
		os.Remove(filepath.Join(s.o.Run, nowFile))
		if g := s.read(0, 0); len(g.minutes) != 10 || len(g.fine) != 40 || g.head.Alive.Unix() != start.Unix()+600 {
			t.Errorf("%d minutes, %d fine, alive %s", len(g.minutes), len(g.fine), g.head.Alive)
		}
		s.sleep(2 * time.Hour)
		s.boot = "two"
		s.run()
		s.sleep(time.Minute)
		g := s.read(0, 0)
		if g.kinds() != "start boot" || g.events[1].Clean || g.events[1].From.Unix() != start.Unix()+600 {
			t.Errorf("%+v", g.events)
		}
		if len(s.sent) != 1 || !strings.Contains(s.sent[0], "The server restarted") || !strings.Contains(s.sent[0], "not shut down") {
			t.Errorf("%q", s.sent)
		}
		// Switched off properly this time.
		s.stop()
		s.boot = "three"
		s.run()
		s.sleep(time.Minute)
		g = s.read(0, 0)
		if e := g.events[len(g.events)-1]; e.Kind != probe.EventBoot || !e.Clean {
			t.Errorf("%+v", e)
		}
		s.stop()
	})
}

func TestClockIsSet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		s.skew = 5 * time.Hour
		s.run()
		s.cpu = 99
		s.put(s.config(func(c *probe.Config) { c.Rules[0].Minutes = 10 }))
		s.sleep(5 * time.Minute)
		since := s.read(0, -1).end.Next
		s.skew = 0 // five hours back
		s.sleep(4 * time.Minute)
		if len(s.sent) != 0 {
			t.Errorf("sent %q", s.sent)
		}
		// Who asks from a time that has not come yet gets what is new.
		g := s.read(since, since)
		if len(g.minutes) != 4 || g.minutes[0].CPU != 99 || g.kinds() != "clock" || g.end.Next != start.Unix()+9*60 {
			t.Errorf("%d minutes, %s, %+v", len(g.minutes), g.kinds(), g.end)
		}
		s.skew = 1000 * time.Hour
		s.sleep(90 * time.Second)
		if len(s.sent) != 1 || !strings.Contains(s.sent[0], "CPU busy for 10 min") {
			t.Errorf("sent %q", s.sent)
		}
		for _, m := range s.read(0, 0).fine {
			if m.CPU != 99 {
				t.Errorf("a jump made figures: %+v", m)
			}
		}
		s.stop()
	})
}

func TestInbox(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		s.run()
		wait := func(id, problem string) {
			t.Helper()
			s.sleep(16 * time.Second)
			if h := s.read(0, -1).head; h.Config != id || !strings.Contains(h.ConfigError, problem) || (problem == "") != (h.ConfigError == "") {
				t.Errorf("config %q, error %q", h.Config, h.ConfigError)
			}
		}
		s.put(s.config(nil))
		wait("c1", "")
		first, _ := os.ReadFile(s.o.Inbox)

		s.drop([]byte("hello"))
		wait("c1", "not sealed for this probe")
		s.drop(nil)
		wait("c1", "not sealed for this probe")
		s.drop(first[:len(first)-1])
		wait("c1", "not sealed for this probe")
		s.drop(bytes.Repeat([]byte("x"), probe.MaxSealed+1))
		wait("c1", "cannot be read")
		other, _ := probe.NewKey()
		public, _ := probe.PublicKey(other)
		b, _ := probe.Seal(public, s.config(nil))
		s.drop(b)
		wait("c1", "not sealed for this probe")
		os.Remove(s.o.Inbox)
		os.Mkdir(s.o.Inbox, 0o755)
		wait("c1", "cannot be read")
		os.Remove(s.o.Inbox)
		secret := filepath.Join(t.TempDir(), "secret")
		s.put(s.config(func(c *probe.Config) { c.ID = "linked" }))
		os.Rename(s.o.Inbox, secret)
		if os.Symlink(secret, s.o.Inbox) == nil {
			wait("c1", "cannot be read")
		}
		os.Remove(s.o.Inbox)
		pipe(s.o.Inbox)
		s.sleep(16 * time.Second) // must not hang
		os.Remove(s.o.Inbox)

		s.put(s.config(func(c *probe.Config) { c.ID = "old"; c.Made = start.Add(-time.Hour) }))
		wait("c1", "older")
		// The user's clock was years ahead once.
		s.put(s.config(func(c *probe.Config) { c.ID = "future"; c.Made = start.AddDate(10, 0, 0) }))
		wait("future", "")
		s.put(s.config(func(c *probe.Config) { c.ID = "c2" }))
		wait("c2", "")
		// It is kept without the inbox, and without a second try at what was
		// refused.
		os.Remove(s.o.Inbox)
		s.stop()
		s.run()
		wait("c2", "")
		s.stop()
		// With another key, what is there does not open.
		s.o.Key = other
		s.run()
		wait("", "another key")
		s.stop()
	})
}

func TestTidyConfig(t *testing.T) {
	c := tidyConfig(probe.Config{
		Host:     "a\nb" + strings.Repeat("x", 500),
		Rules:    []probe.Rule{{ID: "a|b"}, {ID: ""}, {ID: "ok", Value: -5, Minutes: -1, Days: 1 << 40}},
		Channels: []send.Channel{{ID: "x\n"}, {ID: "y"}},
		Names:    map[string]string{"short": "a", strings.Repeat("a", 64): "web\x1b[31m\u2028"},
		Peers:    []probe.Peer{{Host: "a"}, {Host: "b", Address: "b:22"}},
	})
	if len(c.Host) > maxText || strings.Contains(c.Host, "\n") || len(c.Rules) != 1 || c.Rules[0].Value != 0 || c.Rules[0].Minutes != 0 || len(c.Channels) != 1 ||
		len(c.Names) != 1 || c.Names["aaaaaaaaaaaa"] != "web[31m" || len(c.Peers) != 1 {
		t.Errorf("%+v", c)
	}
}

func FuzzInbox(f *testing.F) {
	// Sealing is open to all who can write to the inbox, so what matters is
	// what is inside.
	b, _ := json.Marshal(probe.Config{ID: "1", Host: "h", Rules: []probe.Rule{
		{ID: "a", Kind: probe.RuleCPU, Value: 1, Channels: []string{"c"}}, {ID: "d", Kind: probe.RuleDisk, Value: 1, Channels: []string{"c"}},
		{ID: "e", Kind: probe.RuleContainer, Value: 1, Channels: []string{"c"}}, {ID: "f", Kind: probe.RulePeer, Channels: []string{"c"}}},
		Channels: []send.Channel{{ID: "c"}}, Quiet: &probe.Quiet{From: "22:00", To: "7:00", Offsets: []probe.Offset{{}}},
		Snoozes: []probe.Snooze{{Rule: "a", About: "x"}}, Peers: []probe.Peer{{Host: "p", Address: "p:22"}}, Names: map[string]string{"0123456789abcdef": "web"},
		Alive: &probe.Alive{Channel: "c", Name: "n", After: -1}})
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) {
		var c probe.Config
		if json.Unmarshal(b, &c) != nil {
			return
		}
		c = tidyConfig(c)
		now := time.Unix(1.8e9, 0)
		j := judge.New(judge.State{}, nil)
		j.SetConfig(&c, now)
		for i := range 8 {
			now = now.Add(time.Minute)
			in := judge.Input{Now: now, Sample: probe.Sample{CPU: 99, Memory: 7}, Memory: 8, Disks: []probe.Disk{{Mount: "/", Size: 100, Used: 99}},
				Containers: map[string]judge.Seen{}, Peers: map[string]bool{"p": false}}
			if i%2 == 0 {
				in.Containers["0123456789ab"] = judge.Seen{Inode: uint64(i)}
			}
			j.Tick(in)
			for k, m := range j.Due(now) {
				var err error
				if k%2 == 0 {
					err = errors.New("no")
				}
				j.Done(now, m, err, 0)
			}
			j.Changed()
			if _, err := json.Marshal(j.State); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestDiskFull(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder that cannot be written to")
	}
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		os.Chmod(s.o.Data, 0o555)
		s.run()
		s.used = 100 * gb
		s.put(s.config(func(c *probe.Config) {
			c.Rules[0] = probe.Rule{ID: "d", Kind: probe.RuleDisk, Value: 85, Minutes: 5, Channels: []string{"hook"}}
		}))
		s.sleep(10*time.Minute + time.Second)
		if len(s.sent) != 1 || !strings.Contains(s.sent[0], "Disk 100% full / 0 bytes left.") {
			t.Errorf("sent %q", s.sent)
		}
		if g := s.read(0, 0); g.head.Config != "c1" || len(g.fine) != 8 || g.head.Alive.Unix() != start.Unix()+600 {
			t.Errorf("%+v", g)
		}
		os.Chmod(s.o.Data, 0o755)
		s.used = 50 * gb
		s.sleep(10 * time.Minute)
		if g := s.read(0, 0); len(g.minutes) != 20 || len(g.fine) != 80 {
			t.Errorf("%d minutes, %d fine", len(g.minutes), len(g.fine))
		} else if g.kinds() != "start disk_freed" || g.events[1].Bytes != 50*gb || g.events[1].Mount != "/" {
			t.Errorf("%+v", g.events)
		}
		if n := len(s.logs); n > 8 {
			t.Errorf("%d lines in the log: %q", n, s.logs)
		}
		s.stop()
	})
}

func TestAliveAndPeers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		s.run()
		s.peers["db:22"] = true
		s.put(s.config(func(c *probe.Config) {
			c.Rules = []probe.Rule{{ID: "p", Kind: probe.RulePeer, Minutes: 3, Channels: []string{"hook"}}}
			c.Alive = &probe.Alive{Channel: "hook", Name: "w1", After: 180}
			c.Peers = []probe.Peer{{Host: "db-prod", Address: "db:22"}}
		}))
		s.sleep(10*time.Minute + time.Second)
		if len(s.alive) != 10 || !strings.HasPrefix(s.alive[0], "hook w1 3m0s web-prod No sign of life for 3 min") {
			t.Errorf("%q", s.alive)
		}
		s.peers["db:22"] = false
		s.sleep(6 * time.Minute)
		if len(s.sent) != 1 || !strings.Contains(s.sent[0], "db-prod does not answer / web-prod has not reached it for 3 min.") {
			t.Errorf("%q", s.sent)
		}
		s.fail = errors.New("no network")
		s.sleep(75 * time.Second)
		if h := s.read(0, -1).head; h.Channels["hook"].Failed == nil {
			t.Errorf("%+v", h.Channels)
		}
		s.fail = nil
		s.put(s.config(func(c *probe.Config) { c.ID = "c2" }))
		s.sleep(time.Minute)
		if !slices.Equal(s.forgot, []string{"hook w1"}) {
			t.Errorf("%q", s.forgot)
		}
		n := len(s.alive)
		s.sleep(5 * time.Minute)
		if len(s.alive) != n {
			t.Error("still alive")
		}
		s.stop()
	})
}

func TestAnswerInParts(t *testing.T) {
	dir := t.TempDir()
	m, err := store.OpenSeries(filepath.Join(dir, minuteFile), minuteBlocks)
	if err != nil {
		t.Fatal(err)
	}
	const n = 7 * 24 * 60
	for i := range int64(n) {
		p := store.Point{Sample: probe.Sample{At: 60 * (i + 1), Step: 60, CPU: 5, Disks: []int64{gb}, Containers: map[string]probe.Use{}}, Mounts: []string{"/"}}
		for k := range 20 {
			p.Containers[fmt.Sprintf("%012x", k)] = probe.Use{Memory: gb}
		}
		m.Add(p)
		if i%60 == 0 {
			m.Flush()
		}
	}
	m.Close()
	total, since, parts := 0, int64(0), 0
	for {
		var b bytes.Buffer
		if err := Answer(&b, Ask{Data: dir, Since: since, Fine: 0, Gzip: true, Now: time.Unix(60*n, 0)}); err != nil {
			t.Fatal(err)
		}
		z, err := gzip.NewReader(&b)
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(z)
		if err != nil || len(text) > maxAnswer+100 {
			t.Fatal(err, len(text))
		}
		g := parse(t, text)
		if len(g.minutes) == 0 || g.minutes[0].At != since+60 {
			t.Fatalf("a hole after %d", since)
		}
		total, since, parts = total+len(g.minutes), g.end.Next, parts+1
		if !g.end.More {
			break
		}
	}
	if total != n || parts < 2 {
		t.Errorf("%d of %d in %d parts", total, n, parts)
	}
	// Without anything there is still an answer.
	var b bytes.Buffer
	if err := Answer(&b, Ask{Data: filepath.Join(dir, "none"), Version: "9", Fine: 0, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if g := parse(t, b.Bytes()); g.head.Version != "9" || !g.head.Alive.IsZero() {
		t.Errorf("%+v", g)
	}
}

func TestPace(t *testing.T) {
	disk := []probe.Disk{{Mount: "/", Size: 1000 * gb}}
	run := func(days int, used func(hour int) int64) (judge.Pace, int) {
		f := newFills(nil)
		freed := 0
		for h := range days * 24 {
			for q := range 4 {
				disk[0].Used = used(h)
				freed += len(f.add(int64(h*3600+q*900), disk))
			}
		}
		f.known = nil
		return f.pace()["/"], freed
	}
	near := func(p judge.Pace, want float64) {
		t.Helper()
		if !p.Known || p.PerDay < want*gb-gb/10 || p.PerDay > want*gb+gb/10 {
			t.Errorf("%.2f GB a day, want %.2f", p.PerDay/gb, want)
		}
	}
	steady := func(h int) int64 { return int64(h) * 5 * gb / 24 }
	p, _ := run(6, steady)
	near(p, 5)
	if p, _ := run(1, steady); p.Known {
		t.Error("known after a day")
	}
	// A large file copied once is no pace.
	p, _ = run(6, func(h int) int64 {
		if h > 100 {
			return 200 * gb
		}
		return 0
	})
	near(p, 0)
	// Nor is what is cleaned up every night.
	p, freed := run(7, func(h int) int64 { return int64(h%24)*4*gb + 100*gb })
	if p.PerDay > 3*gb || freed != 6 {
		t.Errorf("%.2f GB a day, freed %d times", p.PerDay/gb, freed)
	}
	// It grew, and has stopped.
	p, _ = run(7, func(h int) int64 { return steady(min(h, 5*24)) })
	near(p, 0)
}

func TestTestMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		s.run()
		n := 0
		ask := func(at time.Time) {
			n++
			s.put(s.config(func(c *probe.Config) {
				c.ID, c.Test = fmt.Sprint("c", n), &probe.Test{At: at, Channel: "hook"}
				c.Rules = []probe.Rule{{ID: "r", Kind: probe.RuleCPU, Value: 90, Minutes: 1, Channels: []string{"hook"}}}
			}))
		}
		state := func() (probe.Head, probe.ChannelState) {
			h := s.read(0, -1).head
			return h, h.Channels["hook"]
		}
		want := func(what string, tests int) {
			t.Helper()
			got := 0
			for _, m := range s.sent {
				if m == "hook: web-prod: This is a test / Alerts from this server arrive here." {
					got++
				}
			}
			if got != tests {
				t.Fatalf("%s: %d tests, want %d: %q", what, got, tests, s.sent)
			}
		}
		s.sleep(time.Second)
		at := time.Now()
		ask(at)
		s.sleep(17 * time.Second)
		want("asked", 1)
		if h, c := state(); !h.Tests || h.Config != "c1" || c.Sent == nil || c.Sent.Before(at.Truncate(time.Second)) || c.Failed != nil {
			t.Errorf("%+v", h)
		}

		// The same again, in new settings, and after a restart, and after a
		// crash that lost nothing but the end.
		ask(at)
		s.sleep(time.Minute)
		want("the same", 1)
		s.stop()
		s.run()
		s.sleep(time.Minute)
		want("started again", 1)
		os.Remove(filepath.Join(s.o.Data, configFile)) // it is taken from the inbox anew
		s.stop()
		s.run()
		s.sleep(time.Minute)
		if h, _ := state(); h.Config != "c2" {
			t.Errorf("%+v", h)
		}
		want("taken again", 1)
		ask(time.Now().Add(-11 * time.Minute))
		s.sleep(time.Minute)
		want("too old", 1)

		// The channel fails for a while already. The test has its own result,
		// and until it is there no older one is shown for it.
		s.fail = errors.New("nobody answers")
		s.cpu = 99
		s.sleep(3 * time.Minute)
		_, before := state()
		if before.Failed == nil || before.Error == "" {
			t.Fatalf("%+v", before)
		}
		s.cpu = 5
		s.sleep(20*time.Minute + 5*time.Second)
		at = time.Now()
		s.fail = errors.New("the webhook is gone")
		ask(at)
		for end := at.Add(40 * time.Second); ; s.sleep(500 * time.Millisecond) {
			h, c := state()
			if h.Config == fmt.Sprint("c", n) && c.Error != "" {
				if c.Failed == nil || c.Failed.Before(at.Truncate(time.Second)) || c.Error != "the webhook is gone" {
					t.Errorf("%+v", c)
				}
				break
			}
			if time.Now().After(end) {
				t.Fatalf("not said in time: %+v", h)
			}
		}
		want("failed", 1)
		s.sleep(5 * time.Minute)
		want("not tried again", 1)

		// The power goes while it is on its way: rather none than two.
		s.fail = nil
		s.sleep(20 * time.Minute)
		s.sent = nil
		ask(time.Now())
		var kept map[string][]byte
		for kept == nil {
			s.sleep(100 * time.Millisecond)
			if h, _ := state(); h.Config == fmt.Sprint("c", n) {
				kept = map[string][]byte{}
				list, _ := os.ReadDir(s.o.Data)
				for _, f := range list {
					kept[f.Name()], _ = os.ReadFile(filepath.Join(s.o.Data, f.Name()))
				}
			}
		}
		s.stop()
		for name, b := range kept {
			os.WriteFile(filepath.Join(s.o.Data, name), b, 0o600)
		}
		s.sent = nil
		s.run()
		s.sleep(time.Minute)
		want("cut off", 0)
		s.stop()
	})
}
