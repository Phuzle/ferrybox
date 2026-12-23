package sshm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history"
)

// fakeHistory writes down what it is handed.
type fakeHistory struct {
	mu   sync.Mutex
	seen []string
}

func (f *fakeHistory) add(format string, a ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, fmt.Sprintf(format, a...))
}

func (f *fakeHistory) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := strings.Join(f.seen, "; ")
	f.seen = nil
	return out
}

func (f *fakeHistory) Record(e history.Event) {
	f.add("%s %s: %s (%s)", e.Result, e.Object, e.Text, e.Detail)
}
func (f *fakeHistory) TunnelOpened(id int64, name string) { f.add("open %d", id) }
func (f *fakeHistory) TunnelClosed(id int64, how string)  { f.add("%s %d", how, id) }
func (f *fakeHistory) HostChecks(_ time.Time, checks []history.HostCheck) {
	for _, c := range checks {
		silent := ""
		if c.Silent {
			silent = " silent"
		}
		f.add("%s %s %s%s", c.Host, c.State, c.Reason, silent)
	}
}

func TestHealthRoundsGoToHistory(t *testing.T) {
	p := tempHome(t)
	write(t, p.UserConfig(), "Host a\n  HostName 192.0.2.1\nHost b\n  HostName 192.0.2.2\nHost inner\n  HostName 192.0.2.3\n  ProxyJump a\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	up := func() (net.Conn, error) {
		ours, theirs := net.Pipe()
		go func() {
			go io.Copy(io.Discard, theirs) // a pipe holds nothing: read while writing
			io.WriteString(theirs, "SSH-2.0-fake\r\n")
		}()
		return ours, nil
	}
	silent := func() (net.Conn, error) { return nil, errors.New("no route to host") }
	refused := func() (net.Conn, error) { return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED} }
	refusal := syscall.ECONNREFUSED.Error()
	for _, tc := range []struct {
		name, network string
		a, b          func() (net.Conn, error)
		want          string
	}{
		{"up", "en0", up, up, "a up ; b up "},
		{"one down", "en0", up, silent, "a up ; b down no route to host"},
		{"nothing answers", "en0", silent, silent, "a down no route to host silent; b down no route to host silent"},
		{"a refusal is an answer", "en0", refused, silent, "a down " + refusal + "; b down no route to host"},
		{"offline", "", silent, up, "a unknown ; b up "},
	} {
		hist := &fakeHistory{}
		hc := &HealthChecker{History: hist, Network: func() string { return tc.network }, log: slog.New(slog.DiscardHandler),
			results: map[string]Health{}, Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
				if strings.HasPrefix(addr, "192.0.2.1:") {
					return tc.a()
				}
				return tc.b()
			}}
		hc.round(context.Background(), c)
		if got := hist.take(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestForwardsGoToHistory(t *testing.T) {
	hist := &fakeHistory{}
	s := &Forwards{History: hist}
	r := newRunner(Forward{ID: 7, Host: "web", Kind: "L", BindPort: 8080, TargetHost: "localhost", TargetPort: 80})
	name := forwardTitle(r.f)
	secret := "ssh said: password=hunter2"
	for _, step := range []struct {
		e    HistoryEntry
		want string
	}{
		{HistoryEntry{Event: HistStarting}, ""},
		{HistoryEntry{Event: HistConnected}, "open 7"},
		{HistoryEntry{Event: HistRestarted, Reason: "the network changed"}, "stopped 7"},
		{HistoryEntry{Event: HistConnected}, "open 7"},
		{HistoryEntry{Event: HistDropped, Reason: secret, DurationMs: 61_000}, "dropped 7; failed " + name + ": Tunnel dropped (It was open for 1m1s)"},
		{HistoryEntry{Event: HistFailed, Reason: secret}, "failed " + name + ": Tunnel did not open ()"},
		{HistoryEntry{Event: HistConnected}, "open 7; ok " + name + ": Tunnel is back ()"},
		{HistoryEntry{Event: HistStopped}, "stopped 7"},
	} {
		s.record(r, step.e)
		if got := hist.take(); got != step.want {
			t.Errorf("%s: %q, want %q", step.e.Event, got, step.want)
		}
	}
}

func TestHostChangesGoToTheTimeline(t *testing.T) {
	host := func(name, addr string) Host { return Host{Name: name, HostName: addr, Port: 22} }
	texts := func(before, after []Host) string {
		var out []string
		for _, e := range hostChanges(before, after) {
			out = append(out, e.Object+": "+e.Text)
		}
		return strings.Join(out, "; ")
	}
	a, b := host("a", "192.0.2.1"), host("b", "192.0.2.2")
	moved := a
	moved.Line, moved.File = 12, "config.d/x"
	if got := texts([]Host{a, b}, []Host{b, moved}); got != "" {
		t.Errorf("moved lines: %q", got)
	}
	if got := texts([]Host{a, b}, []Host{host("a", "192.0.2.9"), host("c", "192.0.2.3")}); got != "a: Host changed; b: Host removed; c: Host added" {
		t.Errorf("an edit: %q", got)
	}
	var many []Host
	for i := range 6 {
		many = append(many, host(fmt.Sprint("h", i), "192.0.2.1"))
	}
	if got := texts(nil, many); got != "SSH config: 6 hosts added, changed or removed" {
		t.Errorf("many: %q", got)
	}
}

type historyHost struct {
	fakeHost
	d *db.DB
}

func (h historyHost) DB() *db.DB { return h.d }

// An old host that never answers must not hide that another one goes down.
func TestDeadHostHidesNoOutage(t *testing.T) {
	p := tempHome(t)
	write(t, p.UserConfig(), "Host prod\n  HostName 192.0.2.1\nHost stale\n  HostName 192.0.2.2\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	hist := &history.Service{}
	stop, err := hist.Start(context.Background(), historyHost{fakeHost{slog.New(slog.DiscardHandler)}, d})
	if err != nil {
		t.Fatal(err)
	}
	defer stop(context.Background())
	up := true
	hc := &HealthChecker{History: hist, Network: func() string { return "en0" }, log: slog.New(slog.DiscardHandler),
		results: map[string]Health{}, Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			if !up || strings.HasPrefix(addr, "192.0.2.2:") {
				return nil, errors.New("no route to host")
			}
			ours, theirs := net.Pipe()
			go func() {
				go io.Copy(io.Discard, theirs)
				io.WriteString(theirs, "SSH-2.0-fake\r\n")
			}()
			return ours, nil
		}}
	hc.round(context.Background(), c)
	up = false
	time.Sleep(2 * time.Millisecond) // checks are kept by the millisecond
	hc.round(context.Background(), c)
	eventually(t, "the line that prod went down", func() bool {
		tl, err := hist.Timeline(context.Background(), history.Filter{Limit: 10})
		return err == nil && len(tl.Events) == 1 && tl.Events[0].Object == "prod" && tl.Events[0].Text == "Host went down"
	})
}
