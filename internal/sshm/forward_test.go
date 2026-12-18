package sshm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

// The test binary doubles as a fake ssh: with FB_FAKE_SSH set it reads the
// arguments the supervisor gives ssh and acts on FB_FAKE_SSH_MODE.
func TestMain(m *testing.M) {
	if os.Getenv("FB_FAKE_ASKPASS_HELPER") == "1" { // run by the fake ssh as SSH_ASKPASS
		os.Exit(RunAskpassHelper(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
	}
	if os.Getenv("FB_FAKE_SSH") != "" {
		os.Exit(fakeForwardSSH(os.Args[1:]))
	}
	if code, ok := fakeSSMMain(); ok { // forward_ssm_test.go
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// fakeForwardSSH: mode "ok" logs in, binds the local port of -L/-D (answering
// "fake <spec>" to each connection) and waits to be killed; "fail" fails
// like a host key mismatch. Every start is appended to FB_FAKE_SSH_LOG.
func fakeForwardSSH(args []string) int {
	if slices.Contains(args, "-G") { // ssh -G: the host's config
		fmt.Print(os.Getenv("FB_FAKE_SSH_CONFIG"))
		fmt.Println("forkafterauthentication no")
		return 0
	}
	if p := os.Getenv("FB_FAKE_SSH_LOG"); p != "" {
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	var kind, spec, host string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-L", "-R", "-D":
			kind, spec = args[i][1:], args[i+1]
			i++
		case "--":
			host = args[i+1]
			i = len(args)
		}
	}
	switch os.Getenv("FB_FAKE_SSH_MODE") {
	case "silent": // never logs in (a slow handshake)
		select {}
	case "drop": // logs in, then the connection drops after a moment
		fmt.Fprintf(os.Stderr, "Authenticated to %s ([127.0.0.1]:22) using \"publickey\".\n", host)
		time.Sleep(150 * time.Millisecond)
		fmt.Fprintln(os.Stderr, "Connection to "+host+" closed by remote host.")
		return 255
	case "stubborn": // ignores SIGTERM
		signal.Ignore(syscall.SIGTERM)
	case "askpass": // asks for a password with SSH_ASKPASS; "pw" logs in
		helper := exec.Command(os.Getenv("SSH_ASKPASS"), "me@"+host+".example.net's password: ")
		helper.Env = append(os.Environ(), "FB_FAKE_ASKPASS_HELPER=1")
		out, err := helper.Output()
		if err != nil || strings.TrimSpace(string(out)) != "pw" {
			fmt.Fprintln(os.Stderr, "me@"+host+": Permission denied (password).")
			return 255
		}
	}
	if os.Getenv("FB_FAKE_SSH_MODE") == "fail" {
		fmt.Fprintln(os.Stderr, "debug1: noise")
		fmt.Fprintln(os.Stderr, "Host key verification failed.")
		return 255
	}
	fmt.Fprintf(os.Stderr, "Authenticated to %s ([127.0.0.1]:22) using \"publickey\".\n", host)
	if kind == "L" || kind == "D" {
		f, err := ParseForward(host, kind, spec)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 255
		}
		ln, err := net.Listen("tcp", f.listenAddrs()[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "bind [%s]: Address already in use\nchannel_setup_fwd_listener_tcpip: cannot listen to port: %d\nCould not request local forwarding.\n", f.listenAddrs()[0], f.BindPort)
			return 255
		}
		for {
			c, err := ln.Accept()
			if err != nil {
				return 0
			}
			fmt.Fprintf(c, "fake %s\n", spec)
			c.Close()
		}
	}
	select {}
}

func TestParseForward(t *testing.T) {
	ok := []struct {
		kind, spec string
		want       Forward
		back       string
	}{
		{"L", "8080:localhost:80", Forward{Kind: "L", BindPort: 8080, TargetHost: "localhost", TargetPort: 80}, ""},
		{"-L", "127.0.0.1:5432:db.internal:5432", Forward{Kind: "L", BindAddr: "127.0.0.1", BindPort: 5432, TargetHost: "db.internal", TargetPort: 5432}, ""},
		{"l", "[::1]:8080:[fe80::1]:80", Forward{Kind: "L", BindAddr: "::1", BindPort: 8080, TargetHost: "fe80::1", TargetPort: 80}, ""},
		{"R", "0:localhost:3000", Forward{Kind: "R", BindPort: 0, TargetHost: "localhost", TargetPort: 3000}, ""},
		{"R", "*:9000:127.0.0.1:9000", Forward{Kind: "R", BindAddr: "*", BindPort: 9000, TargetHost: "127.0.0.1", TargetPort: 9000}, ""},
		{"D", "1080", Forward{Kind: "D", BindPort: 1080}, ""},
		{"D", "0.0.0.0:1080", Forward{Kind: "D", BindAddr: "0.0.0.0", BindPort: 1080}, ""},
	}
	for _, c := range ok {
		f, err := ParseForward("web", c.kind, c.spec)
		c.want.Host, c.want.Enabled = "web", true
		if err != nil || f != c.want {
			t.Errorf("%s %s: %+v, %v", c.kind, c.spec, f, err)
			continue
		}
		back, err := ParseForward("web", f.Kind, f.Spec())
		if err != nil || back != f {
			t.Errorf("%s does not read back: %+v %v", f.Spec(), back, err)
		}
	}
	bad := []struct{ host, kind, spec string }{
		{"web", "X", "8080:a:80"},
		{"web", "L", "8080"},
		{"web", "L", "8080:a"},
		{"web", "L", "0:a:80"},
		{"web", "L", "70000:a:80"},
		{"web", "L", "8080:a:0"},
		{"web", "L", "+80:a:80"},
		{"web", "L", "8080:/tmp/sock:80"},
		{"web", "L", "8080:-oProxyCommand=x:80"},
		{"web", "L", "8080:a b:80"},
		{"web", "L", "[::1:8080:a:80"},
		{"web", "D", "1080:a:80"},
		{"web", "D", "x:1:2"},
		{"-oProxyCommand=x", "L", "8080:a:80"},
		{"we b", "L", "8080:a:80"},
		{"web*", "L", "8080:a:80"},
		{"", "L", "8080:a:80"},
	}
	for _, c := range bad {
		if f, err := ParseForward(c.host, c.kind, c.spec); err == nil {
			t.Errorf("%q %s %q was accepted: %+v", c.host, c.kind, c.spec, f)
		}
	}
}

func testDB(t *testing.T) *db.DB {
	t.Helper()
	r := db.NewRegistry()
	RegisterForwardMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "ferrybox.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func mustParse(t *testing.T, host, kind, spec string) Forward {
	t.Helper()
	f, err := ParseForward(host, kind, spec)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func public(f Forward) Forward { f.Public = true; return f }

func TestForwardStore(t *testing.T) {
	ctx := context.Background()
	st := NewForwardStore(testDB(t).DB)
	a, err := st.Add(ctx, mustParse(t, "web", "L", "8080:localhost:80"))
	if err != nil || a.ID == 0 || a.Created == "" {
		t.Fatalf("add: %+v %v", a, err)
	}
	conflicts := []Forward{
		mustParse(t, "db", "L", "8080:localhost:5432"),                 // same loopback port, another host
		mustParse(t, "db", "D", "127.0.0.1:8080"),                      // a -D on it
		public(mustParse(t, "db", "L", "0.0.0.0:8080:localhost:5432")), // every interface includes loopback
	}
	for _, f := range conflicts {
		if _, err := st.Add(ctx, f); !errors.Is(err, ErrForwardConflict) {
			t.Errorf("%s: %v, want a conflict", f, err)
		}
	}
	fine := []Forward{
		mustParse(t, "web", "L", "8081:localhost:80"),
		mustParse(t, "web", "R", "8080:localhost:80"),          // a remote port is not a local one
		mustParse(t, "db", "R", "8080:localhost:80"),           // another server
		public(mustParse(t, "web", "L", "10.9.9.9:8080:a:80")), // a specific non-loopback address
	}
	for _, f := range fine {
		if _, err := st.Add(ctx, f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if _, err := st.Add(ctx, mustParse(t, "web", "R", "8080:localhost:3000")); !errors.Is(err, ErrForwardConflict) {
		t.Errorf("a second -R 8080 on web: %v", err)
	}
	if _, err := st.Add(ctx, Forward{Host: "web", Kind: "L", BindPort: 1, TargetHost: "-x", TargetPort: 1}); err == nil {
		t.Errorf("an option-like target was saved")
	}
	f, err := st.SetEnabled(ctx, a.ID, false)
	if err != nil || f.Enabled {
		t.Fatalf("off: %+v %v", f, err)
	}
	if err := st.Remove(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Remove(ctx, a.ID); !errors.Is(err, ErrForwardUnknown) {
		t.Errorf("second remove: %v", err)
	}
	if _, err := st.SetEnabled(ctx, 999, true); !errors.Is(err, ErrForwardUnknown) {
		t.Errorf("unknown id: %v", err)
	}
	list, _ := st.List(ctx)
	if len(list) != 4 {
		t.Errorf("%d saved, want 4", len(list))
	}
}

func TestSSHArgs(t *testing.T) {
	s := &Forwards{Args: []string{"-F", "/x"}}
	got := strings.Join(s.sshArgs(mustParse(t, "web", "L", "8080:localhost:80")), " ")
	for _, want := range []string{"-F /x -N -T", "-o ExitOnForwardFailure=yes", "-o BatchMode=yes", "-o ControlPath=none", "-L 8080:localhost:80 -- web"} {
		if !strings.Contains(got, want) {
			t.Errorf("ssh args %q lack %q", got, want)
		}
	}
	if !strings.HasSuffix(got, "-- web") {
		t.Errorf("the host must come last, after --: %q", got)
	}
}

// freePort returns a loopback port that is free right now.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// forwardsDaemon starts a daemon running svc and returns a socket client.
func forwardsDaemon(t *testing.T, svc *Forwards) *api.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ws := daemon.Workspace{Dir: dir}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: ws, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Shutdown(context.Background()) })
	return api.NewSocketClient(ws.SocketPath())
}

// waitFor polls the status of forward id until cond holds.
func waitFor(t *testing.T, svc *Forwards, id int64, what string, cond func(ForwardStatus) bool) ForwardStatus {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last ForwardStatus
	for time.Now().Before(deadline) {
		list, err := svc.Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range list {
			if f.ID == id {
				last = f
				if cond(f) {
					return f
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("forward %d never got %s; last %+v", id, what, last)
	return last
}

func dialRead(t *testing.T, port int) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	line, _ := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(line)
}

func countLines(path string) int {
	b, _ := os.ReadFile(path)
	return strings.Count(string(b), "\n")
}

func TestForwardsSupervisor(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "ssh.log")
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_LOG", logPath)
	t.Setenv("FB_FAKE_SSH_MODE", "ok")
	var network atomic.Value
	network.Store("wifi-1")
	notes := &fakeNotifier{}
	svc := &Forwards{SSH: os.Args[0], MinBackoff: 50 * time.Millisecond, MaxBackoff: 400 * time.Millisecond,
		NetInterval: 20 * time.Millisecond, Network: func() string { return network.Load().(string) }, Notify: notes}
	// Restarts on purpose (network change, off, remove) and a busy port
	// are not drops.
	defer func() {
		if k := notes.kinds(); len(k) != 0 {
			t.Errorf("notifications without a drop: %v", k)
		}
	}()
	c := forwardsDaemon(t, svc)
	ctx := context.Background()

	// Add over the socket: it starts and serves the port.
	port := freePort(t)
	var added AddForwardResponse
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "L", Spec: fmt.Sprintf("%d:localhost:80", port)}, &added); err != nil {
		t.Fatal(err)
	}
	id := added.Forward.ID
	st := waitFor(t, svc, id, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	if st.Since == "" || st.Retries != 0 {
		t.Errorf("connected status %+v", st)
	}
	var got string
	for range 50 { // the fake binds just after logging in
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			c.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got = dialRead(t, port); got != fmt.Sprintf("fake %d:localhost:80", port) {
		t.Errorf("through the forward: %q", got)
	}

	// A network change restarts it at once, without counting a retry.
	starts := countLines(logPath)
	network.Store("wifi-2")
	waitFor(t, svc, id, "a restart", func(f ForwardStatus) bool {
		return countLines(logPath) > starts && f.State == StateConnected
	})
	if st := waitFor(t, svc, id, "connected", func(f ForwardStatus) bool { return f.State == StateConnected }); st.Retries != 0 {
		t.Errorf("a network restart counted as a retry: %+v", st)
	}

	// Off stops ssh and frees the port; on starts it again.
	var f ForwardStatus
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/off", id), nil, &f); err != nil || f.State != StateOff {
		t.Fatalf("off: %+v %v", f, err)
	}
	waitPortFree(t, port)
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/on", id), nil, &f); err != nil {
		t.Fatal(err)
	}
	waitFor(t, svc, id, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })

	// A port another program holds: reported, retried, and taken once free.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	bport := busy.Addr().(*net.TCPAddr).Port
	var add2 AddForwardResponse
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "db", Kind: "D", Spec: fmt.Sprint(bport)}, &add2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(add2.Warning, "in use") {
		t.Errorf("no warning for a busy port: %+v", add2)
	}
	st = waitFor(t, svc, add2.Forward.ID, "port-in-use twice", func(f ForwardStatus) bool { return f.State == StatePortInUse && f.Retries >= 2 })
	if !strings.Contains(st.LastError, "in use by another program") {
		t.Errorf("last error %q", st.LastError)
	}
	busy.Close()
	waitFor(t, svc, add2.Forward.ID, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })

	// A saved forward on the same port is refused with 409.
	err = c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "other", Kind: "L", Spec: fmt.Sprintf("%d:x:1", port)}, nil)
	var se *api.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusConflict {
		t.Errorf("duplicate port: %v", err)
	}
	err = c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "L", Spec: "nope"}, nil)
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Errorf("bad spec: %v", err)
	}

	// Remove stops it.
	if err := c.Do(ctx, http.MethodDelete, fmt.Sprintf("/v1/forwards/%d", id), nil, nil); err != nil {
		t.Fatal(err)
	}
	waitPortFree(t, port)
	if err := c.Do(ctx, http.MethodDelete, fmt.Sprintf("/v1/forwards/%d", id), nil, nil); !errors.As(err, &se) || se.Code != http.StatusNotFound {
		t.Errorf("second delete: %v", err)
	}
	var list ForwardsResponse
	if err := c.Do(ctx, http.MethodGet, "/v1/forwards", nil, &list); err != nil || len(list.Forwards) != 1 {
		t.Errorf("list: %+v %v", list, err)
	}
}

func waitPortFree(t *testing.T, port int) {
	t.Helper()
	for range 250 {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			ln.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("port %d was not freed", port)
}

// A connected forward that drops posts ForwardDropped, and ForwardBack when
// it connects again: one of each per drop.
func TestForwardsNotifyDrops(t *testing.T) {
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_MODE", "drop")
	notes := &fakeNotifier{}
	svc := &Forwards{SSH: os.Args[0], MinBackoff: 20 * time.Millisecond, MaxBackoff: 40 * time.Millisecond, Notify: notes}
	c := forwardsDaemon(t, svc)
	var added AddForwardResponse
	if err := c.Do(context.Background(), http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "R", Spec: "9000:localhost:80"}, &added); err != nil {
		t.Fatal(err)
	}
	eventually(t, "two drops", func() bool { return len(notes.kinds()) >= 3 })
	k := notes.kinds()
	for i, kind := range k {
		want := notify.ForwardDropped
		if i%2 == 1 {
			want = notify.ForwardBack
		}
		if kind != want {
			t.Fatalf("kinds %v: not drop, back, drop…", k)
		}
	}
	notes.mu.Lock()
	e := notes.events[0]
	notes.mu.Unlock()
	if e.Key != fmt.Sprintf("forward:%d", added.Forward.ID) || !strings.Contains(e.Title, "web") || !strings.Contains(e.Body, "closed by remote host") {
		t.Errorf("drop event %+v", e)
	}
}

func TestForwardsBackoff(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "ssh.log")
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_LOG", logPath)
	t.Setenv("FB_FAKE_SSH_MODE", "fail")
	svc := &Forwards{SSH: os.Args[0], MinBackoff: 100 * time.Millisecond, MaxBackoff: 400 * time.Millisecond}
	c := forwardsDaemon(t, svc)
	var added AddForwardResponse
	if err := c.Do(context.Background(), http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "R", Spec: "9000:localhost:80"}, &added); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	st := waitFor(t, svc, added.Forward.ID, "4 retries", func(f ForwardStatus) bool { return f.Retries >= 4 })
	if st.State != StateRetrying || !strings.Contains(st.LastError, "Host key verification failed.") || strings.Contains(st.LastError, "debug1") {
		t.Errorf("status %+v", st)
	}
	if st.NextTry == "" || st.LastErrorAt == "" {
		t.Errorf("no next try or error time: %+v", st)
	}
	// Waits of at least 50+100+200 ms (half of each backoff) came between.
	if d := time.Since(start); d < 350*time.Millisecond {
		t.Errorf("4 retries in %v: no backoff", d)
	}
}

func TestForwardsSocketOnly(t *testing.T) {
	svc := &Forwards{SSH: "/nonexistent/ssh"}
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	// Even a signed-in dashboard does not get it.
	hc := webtest.SignIn(t, d.DB().DB, d.HTTPAddr())
	resp, err := hc.Get("http://" + d.HTTPAddr() + "/v1/forwards")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /v1/forwards over HTTP: %d, want 404", resp.StatusCode)
	}
	var list ForwardsResponse
	if err := api.NewSocketClient(d.SocketPath()).Do(context.Background(), http.MethodGet, "/v1/forwards", nil, &list); err != nil {
		t.Errorf("over the socket: %v", err)
	}
}
