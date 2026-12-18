package sshm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/db"
)

// Fixes from the T-16 review (T-29).

func TestSSHArgsOverrideConfig(t *testing.T) {
	f := mustParse(t, "web", "D", "1080")
	s := &Forwards{}
	got := strings.Join(s.sshArgsFor(f, true), " ")
	for _, want := range []string{"-o GatewayPorts=no", "-o ForkAfterAuthentication=no", "-o ClearAllForwardings=no",
		"-o ExitOnForwardFailure=yes", "-o ForwardAgent=no", "-o ForwardX11=no", "-o Tunnel=no", "-o BatchMode=yes"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	// An ssh older than 8.7 refuses the option: left out when ssh -G does
	// not know it.
	if got := strings.Join(s.sshArgsFor(f, false), " "); strings.Contains(got, "ForkAfterAuthentication") {
		t.Errorf("old ssh got %q", got)
	}
	// With askpass, no BatchMode (it turns askpass off).
	s.Askpass = &Askpass{}
	if got := strings.Join(s.sshArgsFor(f, true), " "); strings.Contains(got, "BatchMode") {
		t.Errorf("askpass args %q", got)
	}
}

func TestConfigWarning(t *testing.T) {
	if w := configWarning(map[string][]string{"hostname": {"x"}}); w != "" {
		t.Errorf("no forwards: %q", w)
	}
	w := configWarning(map[string][]string{"localforward": {"[127.0.0.1]:5000 [db]:5432"}, "dynamicforward": {"1080"}})
	if !strings.Contains(w, "LocalForward [127.0.0.1]:5000 [db]:5432") || !strings.Contains(w, "DynamicForward 1080") {
		t.Errorf("warning %q", w)
	}
}

func TestPublicForwards(t *testing.T) {
	ctx := context.Background()
	st := NewForwardStore(testDB(t).DB)
	for _, c := range []struct {
		kind, spec string
		exposed    bool
	}{
		{"L", "8080:x:80", false},
		{"L", "localhost:8081:x:80", false},
		{"L", "127.0.0.2:8082:x:80", false},
		{"L", "[::1]:8083:x:80", false},
		{"D", "*:1080", true},
		{"D", "0.0.0.0:1081", true},
		{"L", "[::]:8084:x:80", true},
		{"L", "192.168.1.5:8085:x:80", true},
		{"R", "9000:x:80", false},
		{"R", "*:9001:x:80", true},
	} {
		f := mustParse(t, "web", c.kind, c.spec)
		if f.Exposed() != c.exposed {
			t.Errorf("%s: exposed %v", f, f.Exposed())
		}
		_, err := st.Add(ctx, f)
		if c.exposed != errors.Is(err, ErrNotPublic) {
			t.Errorf("%s without -public: %v", f, err)
		}
		if c.exposed {
			f.Public = true
			if g, err := st.Add(ctx, f); err != nil || !g.Public {
				t.Errorf("%s with -public: %+v %v", f, g, err)
			}
		}
	}
}

// Forwards saved before T-29 with an exposed bind keep running, marked
// public.
func TestMigrationMarksPublic(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ferrybox.db")
	r1 := db.NewRegistry()
	r1.Register(ForwardsDomain, forwardMigrations[:1]...)
	d, err := db.OpenFile(ctx, path, r1)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"0.0.0.0", "", "127.0.0.1", "LOCALHOST", "10.0.0.1", "::1", "127.example.com", "::ffff:127.0.0.1"} {
		d.ExecContext(ctx, `INSERT INTO ssh_forwards (host, kind, bind_addr, bind_port, created_at) VALUES ('web', 'L', ?, 1, 'x')`, b)
	}
	d.Close()
	d, err = db.OpenFile(ctx, path, func() *db.Registry { r := db.NewRegistry(); RegisterForwardMigrations(r); return r }())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	list, err := NewForwardStore(d.DB).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range list {
		got = append(got, fmt.Sprintf("%s=%v", f.BindAddr, f.Public))
	}
	// What the SQL got wrong, loopbackBind decides when read: a name that
	// starts with 127. is exposed, a v4-mapped loopback address is not.
	if strings.Join(got, " ") != "0.0.0.0=true =false 127.0.0.1=false LOCALHOST=false 10.0.0.1=true ::1=false 127.example.com=true ::ffff:127.0.0.1=false" {
		t.Errorf("after migration: %v", got)
	}
}

func TestPublicOverAPI(t *testing.T) {
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_MODE", "ok")
	svc := &Forwards{SSH: os.Args[0], MinBackoff: 50 * time.Millisecond}
	c := forwardsDaemon(t, svc)
	ctx := context.Background()
	var se *api.StatusError
	port := freePort(t)
	err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "D", Spec: fmt.Sprintf("0.0.0.0:%d", port)}, nil)
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest || !strings.Contains(se.Message, "-public") {
		t.Errorf("without public: %v", err)
	}
	var resp AddForwardResponse
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "D", Spec: fmt.Sprintf("0.0.0.0:%d", port), Public: true}, &resp); err != nil || !resp.Forward.Public {
		t.Errorf("with public: %+v %v", resp, err)
	}
}

// Forwards a host's ssh config adds are reported on the forward.
func TestConfigForwardsWarned(t *testing.T) {
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_MODE", "ok")
	t.Setenv("FB_FAKE_SSH_CONFIG", "hostname example.com\nlocalforward [127.0.0.1]:5000 [db]:5432\n")
	svc := &Forwards{SSH: os.Args[0], MinBackoff: 50 * time.Millisecond}
	c := forwardsDaemon(t, svc)
	var resp AddForwardResponse
	if err := c.Do(context.Background(), http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "web", Kind: "R", Spec: "9000:localhost:80"}, &resp); err != nil {
		t.Fatal(err)
	}
	st := waitFor(t, svc, resp.Forward.ID, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	if !strings.Contains(st.Warning, "LocalForward [127.0.0.1]:5000 [db]:5432") {
		t.Errorf("warning %q", st.Warning)
	}
}

// Logins are capped: with MaxStarting 1 and an ssh that never logs in, only
// one ssh runs until the grace period passes.
func TestMaxStarting(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "ssh.log")
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_LOG", logPath)
	t.Setenv("FB_FAKE_SSH_MODE", "silent")
	svc := &Forwards{SSH: os.Args[0], MaxStarting: 1, ConnectGrace: time.Hour}
	c := forwardsDaemon(t, svc)
	for i := range 3 {
		if err := c.Do(context.Background(), http.MethodPost, "/v1/forwards",
			AddForwardRequest{Host: "web", Kind: "R", Spec: fmt.Sprintf("%d:localhost:80", 9000+i)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for countLines(logPath) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(time.Second) // time for more to start, were they allowed
	if n := countLines(logPath); n != 1 {
		t.Errorf("%d ssh logging in at once, want 1", n)
	}
}

func TestNetworkFilter(t *testing.T) {
	for name, want := range map[string]bool{"en0": false, "eth0": false, "wlan0": false, "utun3": true, "awdl0": true,
		"llw0": true, "bridge100": true, "docker0": true, "veth12ab": true, "anpi0": true} {
		if virtualIface(name) != want {
			t.Errorf("%s: virtual %v", name, !want)
		}
	}
	ipn := func(s string) net.Addr {
		ip, n, _ := net.ParseCIDR(s)
		n.IP = ip
		return n
	}
	for in, want := range map[string]string{
		"192.168.1.5/24":                "192.168.1.5",
		"169.254.3.4/16":                "",
		"fe80::1/64":                    "",
		"2001:db8:1:2:a:b:c:d/64":       "2001:db8:1:2::/64",
		"2001:db8:1:2:dead:beef:1:2/64": "2001:db8:1:2::/64", // a temporary address in the same prefix
	} {
		if got := addrKey(ipn(in)); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if s := networkState(); strings.Contains(s, "utun") || strings.Contains(s, "fe80") {
		t.Errorf("network state %q", s)
	}
}
