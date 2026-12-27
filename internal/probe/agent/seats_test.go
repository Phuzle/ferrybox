package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

const (
	seatA = "aaaaaaaaaaaaaaaa"
	seatB = "bbbbbbbbbbbbbbbb"
)

// join makes a seat, as the install script does.
func (s *server) join(id string) {
	s.t.Helper()
	s.o.Seats = filepath.Join(filepath.Dir(s.o.Data), "seats")
	if err := os.MkdirAll(filepath.Join(s.o.Seats, id), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func (s *server) leave(id string) { os.RemoveAll(filepath.Join(s.o.Seats, id)) }

func (s *server) putAt(id string, c probe.Config) {
	s.t.Helper()
	was := s.o.Inbox
	s.o.Inbox = filepath.Join(s.o.Seats, id, probe.SeatFile)
	s.put(c)
	s.o.Inbox = was
}

func (s *server) readAs(id string, since int64) got {
	s.t.Helper()
	var b strings.Builder
	if err := Answer(&b, Ask{Data: s.o.Data, Run: s.o.Run, Seats: s.o.Seats, Seat: id, Version: "x", Since: since, Fine: -1, Now: s.o.Now()}); err != nil {
		s.t.Fatal(err)
	}
	return parse(s.t, []byte(b.String()))
}

// of is a Config with a rule and a channel of who's own. The rule has the
// same name for all, as those that ferrybox brings do.
func (s *server) of(who string, change func(c *probe.Config)) probe.Config {
	return s.config(func(c *probe.Config) {
		c.ID, c.Host = "config-"+who, "host-of-"+who
		c.Rules = []probe.Rule{{ID: "disk", Kind: probe.RuleDisk, Value: 90, Channels: []string{who}}}
		c.Channels = []send.Channel{{ID: who, Kind: send.Webhook, Secret: "secret-" + who}}
		if change != nil {
			change(c)
		}
	})
}

func (s *server) sentTo(who string) (out []string) {
	for _, m := range s.sent {
		if strings.HasPrefix(m, who+": ") {
			out = append(out, m)
		}
	}
	return out
}

func TestSeatsAreApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		s.join(seatA)
		s.run()
		s.putAt(seatA, s.of("a", nil))
		s.sleep(16 * time.Second)
		s.join(seatB) // while it runs
		s.sleep(16 * time.Second)
		if h := s.readAs(seatB, 0).head; !h.Seats || !h.Seat || h.Config != "" || len(h.Others) != 1 || h.Others[0].Seen == nil || h.Others[0].Old {
			t.Errorf("b before its settings: %+v", h)
		}
		s.putAt(seatB, s.of("b", func(c *probe.Config) { c.Rules[0].Value = 70 }))
		s.sleep(16 * time.Second)
		for who, id := range map[string]string{"a": seatA, "b": seatB} {
			if h := s.readAs(id, 0).head; h.Config != "config-"+who || h.ConfigError != "" {
				t.Errorf("%s: %+v", who, h)
			}
		}
		if h := s.readAs("cccccccccccccccc", 0).head; h.Seat || h.Config != "" || len(h.Others) != 2 {
			t.Errorf("a stranger: %+v", h)
		}

		// Only b's rule is over its line.
		s.used = 80 * gb
		s.sleep(3 * time.Minute)
		if a, b := s.sentTo("a"), s.sentTo("b"); len(a) != 0 || len(b) != 1 || !strings.Contains(b[0], "host-of-b") {
			t.Errorf("a %q, b %q", a, b)
		}
		if a, b := s.readAs(seatA, 0), s.readAs(seatB, 0); len(a.alerts) != 0 || len(b.alerts) != 1 || b.head.Channels["b"].Sent == nil || len(a.head.Channels) != 0 {
			t.Errorf("a %+v, b %+v", a.alerts, b.alerts)
		}
		// Then a's too, by the same rule's name: each has an alert of its own.
		s.used = 95 * gb
		s.sleep(3 * time.Minute)
		a, b := s.readAs(seatA, 0), s.readAs(seatB, 0)
		if len(s.sentTo("a")) != 1 || len(s.sentTo("b")) != 1 || len(a.alerts) != 1 || len(b.alerts) != 1 || a.alerts[0].Told[0].Channel != "a" || b.alerts[0].Told[0].Channel != "b" {
			t.Errorf("sent %q\na %+v\nb %+v", s.sent, a.alerts, b.alerts)
		}
		// The events are the same for all, and there once.
		if a.kinds() != b.kinds() || strings.Count(a.kinds(), probe.EventStart) != 1 {
			t.Errorf("a %q, b %q", a.kinds(), b.kinds())
		}
		if len(a.minutes) == 0 || len(a.minutes) != len(b.minutes) {
			t.Error("the figures are not the same for both")
		}

		// It goes on after a restart, and nobody is told twice.
		n := len(s.sent)
		s.stop()
		if h := s.readAs(seatB, 0).head; h.Config != "config-b" || h.Channels["b"].Sent == nil {
			t.Errorf("while it does not run: %+v", h)
		}
		s.run()
		s.sleep(3 * time.Minute)
		if len(s.sent) != n || s.readAs(seatA, 0).head.Config != "config-a" {
			t.Errorf("after a restart: %q", s.sent[n:])
		}

		// b leaves: a hears of the end alone, and nothing of b stays.
		s.leave(seatB)
		s.sleep(16 * time.Second)
		s.used = 50 * gb
		s.sleep(20 * time.Minute)
		if a, b := s.sentTo("a"), s.sentTo("b"); len(a) != 2 || len(b) != 1 {
			t.Errorf("a %q, b %q", a, b)
		}
		if left, _ := filepath.Glob(filepath.Join(s.o.Data, "*"+seatB+"*")); len(left) != 0 {
			t.Errorf("left: %v", left)
		}
		if h := s.readAs(seatA, 0).head; len(h.Others) != 0 {
			t.Errorf("%+v", h.Others)
		}
		s.stop()
	})
}

// One whose channel hangs does not keep the others from being told, and one
// that is gone while a message is on its way harms nobody.
func TestSeatThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		send1 := s.o.Send
		s.o.Send = func(ctx context.Context, c send.Channel, m send.Message) error {
			if strings.HasPrefix(c.ID, "slow") {
				<-ctx.Done()
				return ctx.Err()
			}
			return send1(ctx, c, m)
		}
		s.join(seatA)
		s.join(seatB)
		s.putAt(seatA, s.of("slow", func(c *probe.Config) {
			for i := range 6 {
				id := fmt.Sprint("slow", i)
				c.Channels = append(c.Channels, send.Channel{ID: id, Kind: send.Webhook})
				c.Rules[0].Channels = append(c.Rules[0].Channels, id)
			}
		}))
		s.putAt(seatB, s.of("b", nil))
		s.run()
		s.used = 95 * gb
		s.sleep(2 * time.Minute)
		if len(s.sentTo("b")) != 1 {
			t.Errorf("%q", s.sent)
		}
		s.leave(seatA)
		s.sleep(5 * time.Minute)
		if h := s.readAs(seatB, 0).head; h.Config != "config-b" || len(h.Others) != 0 {
			t.Errorf("%+v", h)
		}
		s.stop()
	})
}

// A probe that had one set of settings, of a ferrybox that has a seat now.
func TestSeatAfterAnUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		s.used = 95 * gb
		s.run()
		s.put(s.of("a", nil))
		s.sleep(3 * time.Minute)
		if len(s.sentTo("a")) != 1 {
			t.Fatalf("%q", s.sent)
		}
		first := s.readAs("", 0).alerts[0]
		s.stop()
		// What install.sh does.
		os.Remove(s.o.Inbox)
		os.Remove(filepath.Join(s.o.Data, configFile))
		s.join(seatA)
		s.run()
		s.sleep(30 * time.Second)
		s.putAt(seatA, s.of("a", nil))
		s.sleep(5 * time.Minute)
		if len(s.sentTo("a")) != 1 {
			t.Errorf("told again: %q", s.sent)
		}
		g := s.readAs(seatA, 0)
		if len(g.alerts) != 1 || g.alerts[0].ID != first.ID || !g.alerts[0].Changed.After(first.Changed) || len(g.head.Others) != 0 {
			t.Errorf("%+v", g.alerts)
		}
		// Another one that comes now has not been told of anything, and neither
		// has one with a channel of the same name.
		for id, who := range map[string]string{seatB: "b", "cccccccccccccccc": "a"} {
			s.join(id)
			s.putAt(id, s.of(who, func(c *probe.Config) { c.Host = "host-at-" + id }))
			s.sleep(3 * time.Minute)
			if !strings.Contains(strings.Join(s.sent, "\n"), "host-at-"+id) {
				t.Errorf("%s was not told: %q", who, s.sent)
			}
			s.leave(id)
			s.sleep(16 * time.Second)
		}
		s.sent = s.sent[:1]
		// An older ferrybox leaves its settings where it always did.
		s.put(s.of("old", nil))
		s.sleep(3 * time.Minute)
		if len(s.sentTo("old")) != 1 || len(s.sentTo("a")) != 1 {
			t.Errorf("%q", s.sent)
		}
		if h := s.readAs(seatA, 0).head; h.Config != "config-a" || len(h.Others) != 1 || !h.Others[0].Old {
			t.Errorf("%+v", h)
		}
		if h := s.readAs("", 0).head; h.Config != "config-old" || h.Seat {
			t.Errorf("%+v", h)
		}
		s.used = 50 * gb
		s.sleep(20 * time.Minute)
		if len(s.sentTo("old")) != 2 || len(s.sentTo("a")) != 2 {
			t.Errorf("%q", s.sent)
		}
		s.stop()
	})
}

func TestSeatsSayGoodbye(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		alive := func(who string) func(c *probe.Config) {
			return func(c *probe.Config) { c.Alive = &probe.Alive{Channel: who, Name: "watch-" + who, After: 180} }
		}
		s.join(seatA)
		s.join(seatB)
		s.putAt(seatA, s.of("a", alive("a")))
		s.putAt(seatB, s.of("b", alive("b")))
		s.run()
		s.sleep(3 * time.Minute)
		count := func(who string) (n int) {
			for _, x := range s.alive {
				if strings.HasPrefix(x, who+" watch-"+who) {
					n++
				}
			}
			return n
		}
		if count("a") < 2 || count("a") != count("b") {
			t.Errorf("%q", s.alive)
		}
		s.leave(seatB)
		s.sleep(16 * time.Second)
		if !slices.Equal(s.forgot, []string{"b watch-b"}) {
			t.Errorf("%q", s.forgot)
		}
		// One that left while the probe did not run.
		s.stop()
		s.leave(seatA)
		s.run()
		s.sleep(16 * time.Second)
		if !slices.Equal(s.forgot, []string{"b watch-b", "a watch-a"}) {
			t.Errorf("%q", s.forgot)
		}
		n := len(s.alive)
		s.sleep(3 * time.Minute)
		if len(s.alive) != n {
			t.Error("still alive")
		}
		s.stop()
	})
}

// What is in the folder and is no seat is left alone, and there is an end to
// their number.
func TestSeatFolders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t)
		for i := range probe.MostSeats + 2 {
			s.join(fmt.Sprintf("%016x", i))
		}
		for _, x := range []string{"..data", "AAAAAAAAAAAAAAAA", "aaaa", "seat"} {
			s.join(x)
		}
		os.WriteFile(filepath.Join(s.o.Seats, seatB), nil, 0o644)
		s.run()
		s.sleep(time.Minute)
		if made, _ := filepath.Glob(filepath.Join(s.o.Data, "seat-*")); len(made) != probe.MostSeats {
			t.Errorf("%v", made)
		}
		if h := s.readAs("../data", 0).head; h.Seat {
			t.Error("that is no seat")
		}
		s.putAt(fmt.Sprintf("%016x", 3), s.of("three", func(c *probe.Config) { c.Test = &probe.Test{At: s.o.Now(), Channel: "three"} }))
		s.sleep(20 * time.Second)
		if len(s.sentTo("three")) != 1 {
			t.Errorf("%q", s.sent)
		}
		// A seat's settings can be as damaged as any.
		os.WriteFile(filepath.Join(s.o.Seats, fmt.Sprintf("%016x", 4), probe.SeatFile), []byte("x"), 0o644)
		s.sleep(16 * time.Second)
		if h := s.readAs(fmt.Sprintf("%016x", 4), 0).head; !strings.Contains(h.ConfigError, "not sealed") {
			t.Errorf("%+v", h)
		}
		if h := s.readAs(fmt.Sprintf("%016x", 3), 0).head; h.ConfigError != "" || h.Config != "config-three" {
			t.Errorf("%+v", h)
		}
		s.stop()
		if err := s.stopError(); err != nil {
			t.Error(err)
		}
	})
}

func (s *server) stopError() error {
	for _, l := range s.logs {
		if strings.HasPrefix(l, "disk: ") || strings.HasPrefix(l, "files") {
			return errors.New(l)
		}
	}
	return nil
}
