package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// TestDashboardCommands runs the commands that the dashboard's forms give to
// copy (web/dev/pull-commands.ts): a shell splits them, and the command line
// must save what the form said. It needs bun and the web packages, and is
// skipped without them.
func TestDashboardCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	web := filepath.Join("..", "..", "web")
	if _, err := os.Stat(filepath.Join(web, "node_modules", "react")); err != nil {
		t.Skip("the web packages are not installed: run bun install")
	}
	c := exec.CommandContext(t.Context(), bun, "--no-install", "dev/pull-commands.ts")
	c.Dir = web
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var in struct {
		Commands, Undo []string
		What           string
		Logins         []struct {
			Command string
			Refused bool
		}
	}
	if err := json.Unmarshal(out, &in); err != nil {
		t.Fatal(err)
	}

	ws := shortTempDir(t)
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return secrets.NewMemory(), nil }}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{svc, &pull.Puller{Sync: svc, Client: []byte("x"), NoSchedules: true}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	run := func(line string, want int) {
		t.Helper()
		// The shell runs a function in place of ferrybox, in an empty folder.
		sh := exec.CommandContext(t.Context(), "/bin/sh", "-c", "ferrybox() { printf '%s\\0' \"$@\"; }\n"+line)
		sh.Dir = t.TempDir()
		words, err := sh.Output()
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		args := strings.Split(strings.TrimSuffix(string(words), "\x00"), "\x00")
		if len(args) < 2 || args[0] != "sync" {
			t.Fatalf("%s: %q", line, args)
		}
		if code, out, errOut := runCLI(append([]string{"sync", "-workspace", ws}, args[1:]...)...); code != want {
			t.Errorf("%s: %d, want %d\n%s%s", line, code, want, out, errOut)
		}
		if left, _ := os.ReadDir(sh.Dir); len(left) != 0 {
			t.Errorf("%s: made %s", line, left[0].Name())
		}
	}
	for _, line := range in.Commands {
		run(line, exitOK)
	}

	var got struct{ Apps []pull.App }
	if err := api.NewSocketClient(daemon.Workspace{Dir: ws}.SocketPath()).Do(t.Context(), "GET", "/v1/sync/pulls", nil, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Apps) != 1 || len(got.Apps[0].Jobs) != 1 {
		t.Fatalf("%+v", got)
	}
	a, j := got.Apps[0], got.Apps[0].Jobs[0]
	if a.Tenant != "shop" || a.Connection != "here" || a.Runtime != pull.RuntimeHost || a.Node != "/opt/my node/bin/node" {
		t.Errorf("app %+v", a)
	}
	db := func(kind, name, database string) pull.Source {
		return pull.Source{Kind: kind, Name: name, Database: database, Container: "db", Host: "10.0.0.5", Port: 5433, User: "backup", PasswordEnv: "PGPASSWORD"}
	}
	want := []pull.Source{
		{Kind: "folder", Name: "files", Path: in.What},
		{Kind: "folder", Name: "home", Path: "~/uploads"},
		{Kind: "file", Name: "env", Path: "/srv/a=b"},
		{Kind: "sqlite", Name: "db", Path: "/srv/app.db"},
		db("postgres", "main", "shop"), db("mysql", "old", "shop old"), db("mongodb", "events", ""), db("redis", "cache", ""),
	}
	if !reflect.DeepEqual(j.Sources, want) || j.MaxBytes != 200<<30 {
		t.Errorf("job %+v\nwant %+v", j, want)
	}
	if s := j.Schedule; s == nil || s.Kind != pull.Weekly || s.At != "23:30" || s.Weekday != "sun" || s.AlertAfterSeconds != 200*3600 {
		t.Errorf("schedule %+v", s)
	}
	// The form refuses the logins that the daemon does.
	if len(in.Logins) == 0 {
		t.Error("no logins")
	}
	for _, l := range in.Logins {
		want := exitOK
		if l.Refused {
			want = exitError
		}
		run(l.Command, want)
	}
	for _, line := range in.Undo {
		run(line, exitOK)
	}
}
