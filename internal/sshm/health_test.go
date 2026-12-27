package sshm

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/notify"
)

func TestSplitJump(t *testing.T) {
	for in, want := range map[string][3]string{
		"bastion":                 {"", "bastion", "0"},
		"me@bastion":              {"me", "bastion", "0"},
		"me@bastion:2200":         {"me", "bastion", "2200"},
		"ssh://a@b@[::1]:2222":    {"a@b", "::1", "2222"},
		"[fe80::1]":               {"", "fe80::1", "0"},
		"ssh://jump.example:2022": {"", "jump.example", "2022"},
	} {
		u, h, p := splitJump(in)
		if got := [3]string{u, h, fmt.Sprint(p)}; got != want {
			t.Errorf("splitJump(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPlanChecks(t *testing.T) {
	p := tempHome(t)
	write(t, p.UserConfig(), `Host direct
  HostName 10.0.0.1
  Port 2222
Host bastion
  HostName bastion.example
  Port 2022
Host inner
  HostName 10.1.0.5
  ProxyJump bastion,other
Host inner2
  ProxyJump me@203.0.113.9:2200
Host piped
  ProxyCommand nc %h %p
Host nojump
  HostName 10.0.0.2
  ProxyJump none
Host direct
  HostName shadowed.example
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	got := planChecks(c, "me")
	want := map[string]target{
		"direct":  {addr: "10.0.0.1:2222"},
		"bastion": {addr: "bastion.example:2022"},
		"inner":   {addr: "bastion.example:2022", via: "bastion"},
		"inner2":  {addr: "203.0.113.9:2200", via: "203.0.113.9"},
		"nojump":  {addr: "10.0.0.2:22"},
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: %+v, want %+v", name, got[name], w)
		}
	}
	w := &Watcher{}
	hc := &HealthChecker{Watcher: w}
	if a := hc.Address("direct"); a != "" {
		t.Errorf("before the settings are read: %q", a)
	}
	w.cfg = c
	for host, want := range map[string]string{"direct": "10.0.0.1:2222", "nojump": "10.0.0.2:22", "inner": "", "piped": "", "none": ""} {
		if a := hc.Address(host); a != want {
			t.Errorf("Address(%s) = %q", host, a)
		}
	}
	if got["piped"].addr != "" || got["piped"].reason == "" {
		t.Errorf("piped: %+v", got["piped"])
	}
	if len(got) != 6 {
		t.Errorf("planned %d hosts: %v", len(got), got)
	}
}

type statusBackend struct{}

func (statusBackend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// startChecker runs a Watcher and a HealthChecker on p with dial.
func startChecker(t *testing.T, p Paths, dial func(context.Context, string, string) (net.Conn, error)) *HealthChecker {
	t.Helper()
	host := fakeHost{slog.New(slog.DiscardHandler)}
	w := &Watcher{Paths: p, Interval: 10 * time.Millisecond}
	stopW, err := w.Start(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	hc := &HealthChecker{Watcher: w, Interval: time.Hour, Dial: dial}
	stopH, err := hc.Start(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopH(context.Background()); stopW(context.Background()) })
	return hc
}

func waitHealth(t *testing.T, hc *HealthChecker, name string, ok func(Health) bool) Health {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h := hc.HealthOf(name)
		if ok(h) {
			return h
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never got there: %+v", name, h)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHealthChecker(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "SSH-2.0-fake\r\n")
			c.Close()
		}
	}()
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	closedAddr := closed.Addr().String()
	closed.Close()
	_, upPort, _ := net.SplitHostPort(ln.Addr().String())
	_, downPort, _ := net.SplitHostPort(closedAddr)

	p := tempHome(t)
	write(t, p.UserConfig(), fmt.Sprintf(`Host up
  HostName 127.0.0.1
  Port %s
Host slow
  HostName 127.0.0.2
  Port %s
Host down
  HostName 127.0.0.1
  Port %s
Host behind
  ProxyJump up
Host piped
  ProxyCommand nc %%h %%p
`, upPort, upPort, downPort))
	var d net.Dialer
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if strings.HasPrefix(addr, "127.0.0.2:") {
			time.Sleep(SlowAfter + 100*time.Millisecond)
			addr = strings.Replace(addr, "127.0.0.2", "127.0.0.1", 1)
		}
		return d.DialContext(ctx, network, addr)
	}
	hc := startChecker(t, p, dial)
	done := func(h Health) bool { return h.State != Unknown || h.Jump != nil && h.Jump.State != Unknown }
	if h := waitHealth(t, hc, "up", done); h.State != Up || h.CheckedAt.IsZero() {
		t.Errorf("up: %+v", h)
	}
	if h := waitHealth(t, hc, "slow", done); h.State != Slow || h.LatencyMS < SlowAfter.Milliseconds() {
		t.Errorf("slow: %+v", h)
	}
	if h := waitHealth(t, hc, "down", done); h.State != Down || h.Error == "" {
		t.Errorf("down: %+v", h)
	}
	if h := waitHealth(t, hc, "behind", done); h.State != Unknown || h.Via != "up" || h.Jump.State != Up {
		t.Errorf("behind: %+v", h)
	}
	if h := hc.HealthOf("piped"); h.State != Unknown || !strings.Contains(h.Error, "ProxyCommand") {
		t.Errorf("piped: %+v", h)
	}

	// A config edit is picked up without waiting for the next round.
	write(t, p.UserConfig(), fmt.Sprintf("Host fresh\n  HostName 127.0.0.1\n  Port %s\n", upPort))
	future := time.Now().Add(time.Minute)
	os.Chtimes(p.UserConfig(), future, future)
	waitHealth(t, hc, "fresh", func(h Health) bool { return h.State == Up })

	// The routes: GET on both sides, the handshake on the socket only.
	sock := httptest.NewServer(api.NewHandler(statusBackend{}, hc.Routes()...))
	defer sock.Close()
	web := httptest.NewServer(api.NewHTTPHandler(statusBackend{}, hc.Routes()...))
	defer web.Close()
	for _, base := range []string{sock.URL, web.URL} {
		resp, err := http.Get(base + "/v1/hosts")
		if err != nil {
			t.Fatal(err)
		}
		var body HostsResponse
		json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(body.Hosts) != 1 || body.Hosts[0].Name != "fresh" || body.Hosts[0].Health.State != Up {
			t.Errorf("GET %s/v1/hosts: %d %+v", base, resp.StatusCode, body)
		}
		resp, _ = http.Get(base + "/v1/hosts/nope")
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("GET unknown host: %d", resp.StatusCode)
		}
	}
	// The login check is on both sides since T-68 (the dashboard's "Test
	// connection"), with a fake ssh: never the real one.
	hc.SSH, _ = fakeSSH(t, "", 0)
	resp, _ := http.Post(web.URL+"/v1/hosts/fresh/check", "", nil)
	var lc LoginCheck
	json.NewDecoder(resp.Body).Decode(&lc)
	resp.Body.Close()
	if resp.StatusCode != 200 || lc.Result != "ok" || lc.CheckedAt.IsZero() {
		t.Errorf("POST check over HTTP: %d %+v", resp.StatusCode, lc)
	}
	if got, _ := hc.Hosts(context.Background()); got.Hosts[0].LoginCheck == nil || got.Hosts[0].LoginCheck.Result != "ok" {
		t.Errorf("the last login check is not in the list: %+v", got.Hosts[0])
	}
	resp, _ = http.Post(sock.URL+"/v1/hosts/nope/check", "", nil)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("handshake on an unknown host: %d", resp.StatusCode)
	}
}

func TestHealthCheckerLimitsConcurrency(t *testing.T) {
	p := tempHome(t)
	var b strings.Builder
	for i := range 30 {
		fmt.Fprintf(&b, "Host h%d\n  HostName 192.0.2.%d\n", i, i+1)
	}
	write(t, p.UserConfig(), b.String())
	var now, peak atomic.Int32
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		n := now.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		return nil, &net.OpError{Op: "dial", Err: fmt.Errorf("refused")}
	}
	hc := startChecker(t, p, dial)
	for i := range 30 {
		waitHealth(t, hc, fmt.Sprintf("h%d", i), func(h Health) bool { return h.State == Down })
	}
	if peak.Load() > MaxChecks || peak.Load() < 2 {
		t.Errorf("peak concurrent connects %d, want 2..%d", peak.Load(), MaxChecks)
	}
}

// fakeSSH writes a script that records its arguments and answers like ssh.
func fakeSSH(t *testing.T, stderr string, exit int) (bin, argsFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	bin = filepath.Join(dir, "ssh")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" > %q\nprintf '%%s\\n' %q >&2\nexit %d\n", argsFile, stderr, exit)
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, argsFile
}

func TestHandshake(t *testing.T) {
	for _, tc := range []struct {
		stderr string
		exit   int
		want   string
	}{
		{"", 0, "ok"},
		{"bash: true: command not found", 127, "ok"},
		{"me@web: Permission denied (publickey).", 255, "auth_failed"},
		{"Host key verification failed.", 255, "host_key"},
		{"ssh: connect to host web port 22: Connection refused", 255, "unreachable"},
		{"ssh: Could not resolve hostname web: nodename nor servname provided, or not known", 255, "unreachable"},
		{"kex_exchange_identification: something odd", 255, "error"},
	} {
		bin, argsFile := fakeSSH(t, tc.stderr, tc.exit)
		got := Handshake(context.Background(), bin, "web")
		if got.Result != tc.want || (tc.stderr != "" && got.Message != tc.stderr) {
			t.Errorf("%q exit %d: %+v, want %s", tc.stderr, tc.exit, got, tc.want)
		}
		args, _ := os.ReadFile(argsFile)
		if want := "-o\nBatchMode=yes\n-o\nConnectTimeout=5\n--\nweb\ntrue\n"; string(args) != want {
			t.Errorf("ssh args %q", args)
		}
	}
	bin, argsFile := fakeSSH(t, "", 0)
	if got := Handshake(context.Background(), bin, "-oProxyCommand=evil"); got.Result != "error" {
		t.Errorf("option-like host: %+v", got)
	}
	if _, err := os.Stat(argsFile); err == nil {
		t.Error("ssh ran for an option-like host name")
	}
}

// The probe says hello and goodbye in SSH, and a port that answers
// something else is down.
func TestCheckSaysHello(t *testing.T) {
	// serve answers one connection with reply; with keep, it then reads
	// what the client sends until the client closes.
	serve := func(t *testing.T, reply string, keep bool) (string, chan []byte) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		got := make(chan []byte, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			io.WriteString(c, reply)
			if !keep {
				return
			}
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			b, _ := io.ReadAll(c)
			got <- b
		}()
		return ln.Addr().String(), got
	}
	hc := &HealthChecker{Dial: (&net.Dialer{}).DialContext}

	addr, got := serve(t, "a banner line first\r\nSSH-2.0-OpenSSH_9.9\r\n", true)
	if h := hc.check(context.Background(), addr); h.State != Up || h.Error != "" {
		t.Errorf("ssh server: %+v", h)
	}
	b := <-got
	if !strings.HasPrefix(string(b), "SSH-2.0-ferrybox_health\r\n") {
		t.Fatalf("sent %q", b)
	}
	pkt := b[len(probeVersion):]
	n := int(binary.BigEndian.Uint32(pkt))
	pad := int(pkt[4])
	if len(pkt) != 4+n || (4+n)%8 != 0 || pad < 4 || pkt[5] != 1 || binary.BigEndian.Uint32(pkt[6:]) != 11 ||
		!strings.Contains(string(pkt), "ferrybox health check") {
		t.Errorf("disconnect packet %x", pkt)
	}

	addr, _ = serve(t, "HTTP/1.1 400 Bad Request\r\n\r\n", false)
	if h := hc.check(context.Background(), addr); h.State != Down || !strings.Contains(h.Error, "not as an SSH server") {
		t.Errorf("http server: %+v", h)
	}
}

// Hosts that change in one round are one event per direction: a network
// drop does not use up the alert budget host by host.
func TestHealthCheckerGroupsARound(t *testing.T) {
	var ports []string
	for range 3 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				io.WriteString(c, "SSH-2.0-fake\r\n")
				c.Close()
			}
		}()
		_, p, _ := net.SplitHostPort(ln.Addr().String())
		ports = append(ports, p)
	}
	p := tempHome(t)
	write(t, p.UserConfig(), fmt.Sprintf("Host a\n  HostName 127.0.0.1\n  Port %s\nHost b\n  HostName 127.0.0.1\n  Port %s\nHost c\n  HostName 127.0.0.1\n  Port %s\n",
		ports[0], ports[1], ports[2]))
	var down atomic.Bool
	var d net.Dialer
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if down.Load() {
			return nil, errors.New("network is unreachable")
		}
		return d.DialContext(ctx, network, addr)
	}
	host := fakeHost{slog.New(slog.DiscardHandler)}
	w := &Watcher{Paths: p, Interval: 10 * time.Millisecond}
	stopW, _ := w.Start(context.Background(), host)
	notes := &fakeNotifier{}
	hc := &HealthChecker{Watcher: w, Interval: time.Hour, Dial: dial, Notify: notes}
	stopH, err := hc.Start(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopH(context.Background()); stopW(context.Background()) })
	for _, n := range []string{"a", "b", "c"} {
		waitHealth(t, hc, n, func(h Health) bool { return h.State == Up })
	}
	// A first result that is up dismisses a down row left from before.
	eventually(t, "the first round's dismissals", func() bool { return len(notes.dismissedKeys()) == 3 })
	down.Store(true)
	hc.CheckNow()
	// A row per host (no alert each) and one summary alert (no row).
	eventually(t, "the down events", func() bool { return len(notes.kinds()) == 4 })
	down.Store(false)
	hc.CheckNow()
	eventually(t, "an up event", func() bool { return len(notes.kinds()) == 5 })
	time.Sleep(50 * time.Millisecond)
	notes.mu.Lock()
	ev := slices.Clone(notes.events)
	notes.mu.Unlock()
	if len(ev) != 5 {
		t.Fatalf("events %+v", ev)
	}
	for i, n := range []string{"a", "b", "c"} {
		if e := ev[i]; e.Kind != notify.HostDown || e.Title != "ferrybox: "+n+" is down" || !e.NoAlert || e.NoRow ||
			e.Key != "host:127.0.0.1:"+ports[i] {
			t.Errorf("row %d: %+v", i, e)
		}
	}
	group := "hosts:127.0.0.1:" + ports[0] + ",127.0.0.1:" + ports[1] + ",127.0.0.1:" + ports[2]
	if e := ev[3]; e.Kind != notify.HostDown || e.Title != "ferrybox: 3 hosts down" || e.Body != "a; b; c did not answer." || !e.NoRow || e.Key != group {
		t.Errorf("summary %+v", e)
	}
	if e := ev[4]; e.Kind != notify.HostUp || e.Title != "ferrybox: 3 hosts back up" || e.Key != "up:"+group[len("hosts:"):] {
		t.Errorf("up %+v", e)
	}
	if got := notes.dismissedKeys(); len(got) != 6 {
		t.Errorf("dismissed %q, want the 3 hosts' rows (twice: first round and back up)", got)
	}
}

// A host going down and coming back is posted; its first result is not.
func TestHealthCheckerNotifies(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "SSH-2.0-fake\r\n")
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	p := tempHome(t)
	write(t, p.UserConfig(), fmt.Sprintf("Host vps vps-alias\n  HostName 127.0.0.1\n  Port %s\nHost inner\n  ProxyJump vps\n", port))
	var down atomic.Bool
	var d net.Dialer
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if down.Load() {
			return nil, errors.New("connection refused")
		}
		return d.DialContext(ctx, network, addr)
	}
	host := fakeHost{slog.New(slog.DiscardHandler)}
	w := &Watcher{Paths: p, Interval: 10 * time.Millisecond}
	stopW, err := w.Start(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	notes := &fakeNotifier{}
	hc := &HealthChecker{Watcher: w, Interval: time.Hour, Dial: dial, Notify: notes}
	stopH, err := hc.Start(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopH(context.Background()); stopW(context.Background()) })

	waitHealth(t, hc, "vps", func(h Health) bool { return h.State == Up })
	eventually(t, "the first round's dismissal", func() bool { return len(notes.dismissedKeys()) == 1 })
	hc.CheckNow() // up again: no news
	time.Sleep(100 * time.Millisecond)
	down.Store(true)
	hc.CheckNow()
	waitHealth(t, hc, "vps", func(h Health) bool { return h.State == Down })
	eventually(t, "a down event", func() bool { return len(notes.kinds()) == 1 })
	down.Store(false)
	hc.CheckNow()
	waitHealth(t, hc, "vps", func(h Health) bool { return h.State == Up })
	eventually(t, "an up event", func() bool { return len(notes.kinds()) == 2 })

	notes.mu.Lock()
	ev := slices.Clone(notes.events)
	notes.mu.Unlock()
	addr := "127.0.0.1:" + port
	if ev[0].Kind != notify.HostDown || ev[0].Title != "ferrybox: vps, vps-alias is down" || ev[0].Key != "host:"+addr ||
		!strings.Contains(ev[0].Body, "connection refused") || ev[0].Severity != notify.Error {
		t.Errorf("down event %+v", ev[0])
	}
	if ev[1].Kind != notify.HostUp || ev[1].Key != "up:"+addr || !strings.Contains(ev[1].Title, "back up") {
		t.Errorf("up event %+v", ev[1])
	}
	if got := notes.dismissedKeys(); !slices.Equal(got, []string{"host:" + addr, "host:" + addr}) {
		t.Errorf("dismissed %q: a stale down row goes on the first round, the new one when the host is back", got)
	}
}
