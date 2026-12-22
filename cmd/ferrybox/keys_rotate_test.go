package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/keysapi"
	"github.com/Phuzle/ferrybox/internal/keys/rotate"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestKeysRotateUsage(t *testing.T) {
	keysEnv(t)
	mustRun(t, "keys", "new", "k")
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{}, exitUsage, "Usage"},
		{[]string{"k", "other"}, exitUsage, "Usage"},
		{[]string{"-status", "-resume", "k"}, exitUsage, "Usage"},
		{[]string{"-status", "-dry-run", "k"}, exitUsage, "Usage"},
		{[]string{"-to", "x", "-type", "rsa", "k"}, exitUsage, "Usage"},
		{[]string{"k"}, exitError, "needs the daemon"},
	} {
		code, _, errOut := runCLI(append([]string{"keys", "rotate"}, c.args...)...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%v: exit %d (want %d), stderr %q", c.args, code, c.code, errOut)
		}
	}
}

type rotateHost struct {
	ws daemon.Workspace
	d  *db.DB
}

func (h rotateHost) Workspace() daemon.Workspace { return h.ws }
func (h rotateHost) DB() *db.DB                  { return h.d }
func (h rotateHost) Logger() *slog.Logger        { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type rotateBackend struct{}

func (rotateBackend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// The command against a real server and one that does not answer.
func TestKeysRotateEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	home, secrets := keysEnv(t)
	t.Setenv("SSH_AUTH_SOCK", "")
	dir := shortTempDir(t)
	t.Setenv("FERRYBOX_WORKSPACE", dir)
	mustRun(t, "keys", "new", "-file", "laptop") // a file key: its login needs no agent
	pub := strings.TrimSpace(mustRun(t, "keys", "pub", "laptop"))
	srv := sshdtest.Start(t, pub)

	d, err := db.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	m, err := keys.OpenManager(secrets, d.DB)
	if err != nil {
		t.Fatal(err)
	}
	k, err := m.Resolve("laptop")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".ssh", "config")
	write := func(key string) {
		text := fmt.Sprintf("Host web gone\n  HostName 127.0.0.1\n  User root\n  IdentityFile %s\nHost web\n  Port %s\nHost gone\n  Port 1\nHost *\n  UserKnownHostsFile %s\n  GlobalKnownHostsFile /dev/null\n  StrictHostKeyChecking yes\n  IdentitiesOnly yes\n  IdentityAgent none\n",
			key, srv.Port, srv.KnownHosts(t))
		if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(k.Path)

	h := rotateHost{daemon.Workspace{Dir: dir}, d}
	open := func(string) (store.Store, error) { return secrets, nil }
	ask := &sshm.Askpass{OpenStore: open, Notify: &recNotifier{}} // nil is the desktop's real alerter
	svc := &rotate.Service{OpenStore: open, Askpass: ask, Remote: keys.Remote{Args: []string{"-F", config}}, Paths: sshm.Paths{Home: home}}
	ksvc := &keysapi.Service{Manager: m, Askpass: ask}
	var routes []api.Route
	for _, s := range []interface {
		daemon.Service
		daemon.Router
	}{ask, svc, ksvc} {
		stop, err := s.Start(context.Background(), h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stop(context.Background()) })
		routes = append(routes, s.Routes()...)
	}
	l, err := net.Listen("unix", h.ws.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: api.NewHandler(rotateBackend{}, routes...), ConnContext: api.ConnContext}
	go hs.Serve(l)
	t.Cleanup(func() { hs.Close() })

	run := func(code int, args ...string) string {
		t.Helper()
		got, out, errOut := runCLI(append([]string{"keys", "rotate"}, args...)...)
		if got != code {
			t.Fatalf("%v: exit %d, want %d\n%s\n%s", args, got, code, out, errOut)
		}
		return out + errOut
	}
	want := func(out string, words ...string) {
		t.Helper()
		for _, w := range words {
			if !strings.Contains(out, w) {
				t.Errorf("no %q in:\n%s", w, out)
			}
		}
	}
	want(run(exitOK, "-dry-run", "laptop"), "a new ed25519 key", "web", rotate.GroupNeedsEdit, "gone", rotate.GroupOffline, "Nothing was changed")
	setStdin("n\n")
	want(run(exitError, "laptop"), "Nothing was changed")
	want(run(exitError, "-status", "laptop"), "has no rotation")
	if srv.AuthorizedKeys(t) != pub+"\n" {
		t.Error("the server changed before a yes")
	}
	out := run(exitError, "-y", "laptop") // not finished: exit 1
	want(out, "web: needs-edit", "gone: offline", "IdentityFile", "keys rotate -resume laptop")
	if code, _, errOut := runCLI("keys", "rm", "-y", "laptop"); code != exitError || !strings.Contains(errOut, "rotat") {
		t.Errorf("rm during a rotation: %d %s", code, errOut)
	}

	nk, err := m.Resolve("laptop-2")
	if err != nil || nk.Path == "" {
		t.Fatalf("the new key is not a file like the old one: %+v %v", nk, err)
	}
	write(nk.Path)
	want(run(exitError, "-resume", "laptop"), "web: done", "gone: offline")
	setStdin("y\n")
	want(run(exitOK, "-skip", "gone", "laptop"), "nothing changes on it", "finished", "keys rm laptop")
	if srv.AuthorizedKeys(t) != nk.PublicKey+"\n" {
		t.Errorf("authorized_keys:\n%s", srv.AuthorizedKeys(t))
	}
	want(run(exitOK, "-status", "laptop-2"), "laptop to laptop-2: finished, 2 of 2")
	mustRun(t, "keys", "rm", "-y", "laptop")
	want(run(exitOK, "-status", "laptop"), "finished")
	want(run(exitError, "-cancel", "laptop-2"), "is finished")
}
