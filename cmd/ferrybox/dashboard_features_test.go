package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	clientjs "github.com/Phuzle/ferrybox/clients/js"
	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/drill"
	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// TestDashboardFeatures runs the dashboard's client for backup requests,
// test restores and history against a daemon that has them all, wired as
// serve does (web/dev/features-check.ts): a backup is asked for, approved in
// the terminal, run and tested, and the timeline knows. Everything is in
// temporary folders on this machine. It needs bun, the web packages and the
// built client, and is skipped without them.
//
// With FERRYBOX_HOLD=127.0.0.1:7498 it then stays up on that address, for
// FERRYBOX_API=http://127.0.0.1:7498 bun run dev, until the test times out.
func TestDashboardFeatures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a Unix socket")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	web := filepath.Join("..", "..", "web")
	if _, err := os.Stat(filepath.Join(web, "node_modules", "react")); err != nil {
		t.Skip("the web packages are not installed: run bun install")
	}
	if clientjs.PullClient() == nil {
		if os.Getenv("FERRYBOX_EXPECT_CLIENT") != "" {
			t.Fatal("the pull client is not built in")
		}
		t.Skip("no pull client: run `bun run --cwd clients/js build` first")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(t.TempDir(), "ferrybox")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	// What is backed up: a database and a file.
	data := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(data, "shop.db"))
	must(err)
	for _, q := range []string{"CREATE TABLE orders (v TEXT)", "INSERT INTO orders VALUES ('a'), ('b')"} {
		_, err := db.Exec(q)
		must(err)
	}
	must(db.Close())
	must(os.WriteFile(filepath.Join(data, "note.txt"), []byte("hello"), 0o600))

	// Two hosts: one that answers, and one that refuses.
	home := t.TempDir()
	must(os.Mkdir(filepath.Join(home, ".ssh"), 0o700))
	must(os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host up-1\n  HostName 192.0.2.1\nHost down-1\n  HostName 192.0.2.2\n"), 0o600))
	sshConfig := &sshm.Watcher{Paths: sshm.Paths{Home: home}}
	health := &sshm.HealthChecker{Watcher: sshConfig, SSH: "/usr/bin/false", Network: func() string { return "test" },
		Settings: func(context.Context, string) (map[string]string, error) { return nil, nil },
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "192.0.2.2") {
				return nil, fmt.Errorf("connection refused")
			}
			c, s := net.Pipe()
			go io.Copy(io.Discard, s)
			go s.Write([]byte("SSH-2.0-test\r\n"))
			return c, nil
		}}

	ws := shortTempDir(t)
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return secrets.NewMemory(), nil }}
	pulls := &pull.Puller{Sync: svc, ApproveCommand: approveCommand(ws)}
	svc.Late, svc.Pulled = pulls.LateJobs, pulls.HasJob
	tests := &drill.Tester{Sync: svc, Checker: &sqlitecheck.Checker{Program: exe, Args: []string{sqlitecheck.Command}},
		Free: func(string) (int64, error) { return 1 << 40, nil }}
	// The changes that make open pages read again. No desktop alerts.
	events := &notify.Service{Alerter: notify.AlertFunc(func(context.Context, string, string) error { return nil })}
	svc.Changes, pulls.Changes, tests.Changes = events, events, events
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0",
		Services: withHistory([]daemon.Service{events, svc, sshConfig, health, pulls, tests, &activity.Registry{Sources: []activity.Source{pulls, tests}}})})
	must(err)
	defer d.Shutdown(context.Background())

	// The script speaks HTTP; the daemon's socket needs no session. /approve
	// is the person at the terminal.
	oldIn, oldTTY := keysStdin, stdinIsTTY
	t.Cleanup(func() { keysStdin, stdinIsTTY = oldIn, oldTTY })
	stdinIsTTY = func() bool { return true }
	socket := daemon.Workspace{Dir: ws}.SocketPath()
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "localhost"})
	proxy.FlushInterval = -1
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	mux := http.NewServeMux()
	mux.Handle("/", proxy)
	mux.HandleFunc("POST /approve", func(w http.ResponseWriter, r *http.Request) {
		keysStdin = strings.NewReader(r.FormValue("answer") + "\n")
		code, out, errOut := runCLI("approve", "-workspace", ws, r.FormValue("code"))
		if code != exitOK {
			w.WriteHeader(http.StatusConflict)
		}
		fmt.Fprint(w, out, errOut)
	})
	mux.HandleFunc("GET /v1/auth/session", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"authenticated": true, "password_set": true}`) // for the pages, with FERRYBOX_HOLD
	})
	srv := httptest.NewUnstartedServer(mux)
	hold := os.Getenv("FERRYBOX_HOLD")
	if hold != "" {
		srv.Listener.Close()
		srv.Listener, err = net.Listen("tcp", hold)
		must(err)
	}
	srv.Start()
	defer srv.Close()

	// --no-install: a missing package is an error, never a download.
	cmd := exec.CommandContext(t.Context(), bun, "--no-install", "dev/features-check.ts")
	cmd.Dir = web
	cmd.Env = append(os.Environ(), "BASE="+srv.URL, "DATA="+data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if hold != "" {
		t.Logf("holding on %s", srv.URL)
		<-t.Context().Done()
	}
}
