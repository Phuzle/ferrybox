package docker

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeLima is a machine whose ssh is a script of answers.
type fakeLima struct {
	*Lima
	ran    []string // the ssh commands, in short
	killed []int
	master string // "ok", "gone", "stuck"
	ps, ss string
	socket string
}

func newFakeLima(t *testing.T) *fakeLima {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "colima-x")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := &fakeLima{Lima: NewLima(dir), master: "ok", socket: filepath.Join(t.TempDir(), "docker.sock")}
	yaml := "portForwards:\n    - guestPortRange:\n        - 0\n        - 0\n      guestSocket: /var/run/docker.sock\n      hostSocket: " + f.socket +
		"\n      proto: tcp\n    - guestIP: 127.0.0.1\n      hostIP: 127.0.0.1\n"
	for name, text := range map[string]string{filepath.Join(dir, "lima.yaml"): yaml, f.control(): "", f.socket: ""} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.kill = func(pid int) error { f.killed = append(f.killed, pid); return nil }
	f.run = func(_ context.Context, name string, args ...string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case name == "ps":
			return f.ps, nil
		case strings.Contains(line, "ControlPath=none"):
			f.ran = append(f.ran, "guest")
			return f.ss, nil
		case strings.Contains(line, "-fN"):
			f.ran = append(f.ran, "new")
			if _, err := os.Stat(f.control()); err == nil {
				t.Error("the old control socket was left in the way")
			}
			f.master = "ok"
			return "", nil
		}
		what := args[3]
		if i := slices.Index(args, "-L"); i > 0 {
			what += " " + strings.ReplaceAll(args[i+1], f.socket, "SOCK")
		}
		f.ran = append(f.ran, what)
		if f.master != "ok" {
			return "", errors.New("no master")
		}
		return "", nil
	}
	return f
}

// freeAddr is a local address nothing listens on.
func freeAddr(t *testing.T) (string, string) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String(), strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func TestReconnectKeepsAWorkingConnection(t *testing.T) {
	f := newFakeLima(t)
	addr, _ := freeAddr(t)
	f.ss = "LISTEN 0 4096 " + addr + " 0.0.0.0:*\nLISTEN 0 4096 127.0.0.53%lo:53 0.0.0.0:*\nLISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n"
	did, err := f.Reconnect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"guest", "check", "cancel SOCK:/var/run/docker.sock", "forward SOCK:/var/run/docker.sock", "forward " + addr + ":" + addr}
	if !slices.Equal(f.ran, want) {
		t.Errorf("ran %q, want %q", f.ran, want)
	}
	if did.NewConnection || len(f.killed) > 0 || !slices.Equal(did.Ports, []string{addr}) || !slices.Equal(did.Sockets, []string{f.socket}) {
		t.Errorf("did %+v, killed %v", did, f.killed)
	}
	if _, err := os.Stat(f.socket); !errors.Is(err, os.ErrNotExist) {
		t.Error("the dead socket's file was left: ssh cannot make a new one over it")
	}
}

func TestReconnectReplacesAStuckConnection(t *testing.T) {
	f := newFakeLima(t)
	f.master = "stuck"
	f.ps = strings.Join([]string{
		"  401 ssh: " + f.control() + " [mux]",
		"  402 ssh -F " + f.config() + " -o ControlMaster=yes -o ConnectTimeout=8 -fN lima-colima-x",
		// Others': another machine's, and one that only names the file.
		"  403 ssh: " + strings.Replace(f.control(), "colima-x", "colima", 1) + " [mux]",
		"  404 less " + f.control(),
		"  405 ssh -F " + f.config() + " -o ControlMaster=no lima-colima-x sleep 100",
	}, "\n")
	did, err := f.Reconnect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !did.NewConnection || !slices.Equal(f.killed, []int{401, 402}) || !slices.Contains(f.ran, "new") {
		t.Errorf("did %+v, killed %v, ran %q", did, f.killed, f.ran)
	}
}

// Nothing is touched when ssh does not get in: a repair could only make it
// worse.
func TestReconnectNeedsTheMachine(t *testing.T) {
	f := newFakeLima(t)
	f.run = func(context.Context, string, ...string) (string, error) { return "", errors.New("Connection refused") }
	if _, err := f.Reconnect(t.Context()); err == nil || !strings.Contains(err.Error(), "Connection refused") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(f.socket); err != nil {
		t.Error("the socket's file is gone")
	}
}

func TestGuestPorts(t *testing.T) {
	got := guestPorts("LISTEN 0 1 0.0.0.0:80 0.0.0.0:*\nLISTEN 0 1 [::]:80 [::]:*\nLISTEN 0 1 *:81 *:*\nLISTEN 0 1 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 1 172.17.0.1:9 0.0.0.0:*\nLISTEN 0 1 0.0.0.0:22 0.0.0.0:*\nrubbish\n")
	if want := []string{"0.0.0.0:80", "0.0.0.0:81", "127.0.0.1:5432"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestReconnectReal breaks and repairs a real Colima. It needs a profile made
// for it, never the one in use:
//
//	FERRYBOX_COLIMA_TEST_PROFILE=fbtest go test -run ReconnectReal ./internal/docker
func TestReconnectReal(t *testing.T) {
	profile := os.Getenv("FERRYBOX_COLIMA_TEST_PROFILE")
	if profile == "" {
		t.Skip("set FERRYBOX_COLIMA_TEST_PROFILE to a Colima profile that may be broken")
	}
	if !strings.HasPrefix(profile, "fbtest") {
		t.Fatal("the profile's name must start with fbtest: this test breaks it")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	l := NewLima(filepath.Join(home, ".colima/_lima/colima-"+profile))
	c := NewClient(filepath.Join(home, ".colima", profile, "docker.sock"))
	ping := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		c.Close()
		return c.Ping(ctx)
	}
	if err := ping(); err != nil {
		t.Fatalf("before: %v", err)
	}
	for name, do := range map[string]func(pid int) error{
		"killed": killProcess,
		"stuck":  stopProcess,
	} {
		t.Run(name, func(t *testing.T) {
			pids, err := l.masters(t.Context())
			if err != nil || len(pids) != 1 {
				t.Fatalf("masters = %v, %v", pids, err)
			}
			if err := do(pids[0]); err != nil {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)
			if ping() == nil {
				t.Fatal("still answers: nothing was broken")
			}
			start := time.Now()
			did, err := l.Reconnect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%.1f s: %+v", time.Since(start).Seconds(), did)
			if err := ping(); err != nil {
				t.Errorf("after: %v", err)
			}
			if !did.NewConnection || len(did.Lost) > 0 {
				t.Errorf("did %+v", did)
			}
		})
	}
}
