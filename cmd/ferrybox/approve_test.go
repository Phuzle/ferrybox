package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/ns"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

func TestApprove(t *testing.T) {
	ws := shortTempDir(t)
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return secrets.NewMemory(), nil }}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{svc, &pull.Puller{Sync: svc, Client: []byte("x"), NoSchedules: true, ApproveCommand: approveCommand(ws)}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldIn, oldTTY := keysStdin, stdinIsTTY
	t.Cleanup(func() { keysStdin, stdinIsTTY = oldIn, oldTTY })
	stdinIsTTY = func() bool { return true }
	c := api.NewSocketClient(daemon.Workspace{Dir: ws}.SocketPath())
	propose := func(job string) (s pull.DraftState) {
		t.Helper()
		in := json.RawMessage(`{"connection": {"name": "here", "host": ""}, "app": "shop", "runtime": "host", "target": "", "job": "` + job + `",
			"sources": [{"kind": "folder", "name": "f", "path": "/Users/me/a  b\u202e\u00e9"}], "schedule": {"kind": "daily", "at": "03:00", "alertAfter": 0}}`)
		if err := c.Do(t.Context(), "POST", "/v1/sync/drafts", in, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	state := func(id string) string {
		t.Helper()
		var s pull.DraftState
		if err := c.Get(t.Context(), "/v1/sync/drafts/"+id, &s); err != nil {
			t.Fatal(err)
		}
		return s.State
	}
	approve := func(code, typed string) (int, string) {
		keysStdin = strings.NewReader(typed)
		n, out, errOut := runCLI("approve", "-workspace", ws, code)
		return n, out + errOut
	}

	s := propose("a")
	code, out := approve(s.Code, "what\ny\n")
	if code != exitOK || state(s.ID) != pull.DraftApproved {
		t.Fatalf("%d %s", code, out)
	}
	for _, want := range []string{"back up shop:", "Host ", thisMachine, "here (new)", "shop (new)", `! "/Users/me/a\x20\x20b\u202e\u00e9"`, "daily at 03:00, and once now",
		"30 days, and always the newest 7", "This reads from " + thisMachine + ", as you.", "1 path is read from the host itself", "Please answer y or n", "shop/a is set up"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if code, out = approve(s.Code, "y\n"); code != exitError || !strings.Contains(out, "no request with this code") {
		t.Errorf("a second time: %d %s", code, out)
	}

	// Return is no. The end of input is no answer.
	s = propose("b")
	if code, out = approve(s.Code, ""); code != exitError || !strings.Contains(out, "Nothing was decided") || state(s.ID) != pull.DraftWaiting {
		t.Errorf("no answer: %d %s", code, out)
	}
	if code, out = approve(s.Code, "\n"); code != exitOK || !strings.Contains(out, "Refused") || state(s.ID) != pull.DraftRefused {
		t.Errorf("Return: %d %s", code, out)
	}

	// Not from a script.
	s = propose("c")
	stdinIsTTY = func() bool { return false }
	if code, out = approve(s.Code, "y\n"); code != exitError || !strings.Contains(out, "run it in a terminal") || state(s.ID) != pull.DraftWaiting {
		t.Errorf("without a terminal: %d %s", code, out)
	}
	if code, _ = approve("", ""); code == exitOK {
		t.Error("no code")
	}
}

// What a browser wrote can do nothing in the terminal, even where the
// daemon's own checks would have refused it.
func TestApprovalText(t *testing.T) {
	evil := "x\x1b[2J\x1b]0;t\x07\r\n  Host  safe\u202e\u200b\u009b1A\u0430" + strings.Repeat(" ", 200) + "y\x00\x7f"
	src := pull.Source{Kind: evil, Name: evil, Path: evil}
	db := pull.Source{Kind: evil, Name: evil, Database: evil, Container: evil, Host: evil, User: evil, PasswordEnv: evil, Tool: evil}
	a := pull.Approval{Address: evil, Draft: pull.Draft{Connection: pull.DraftConnection{Name: evil, Host: evil}, App: evil, Runtime: evil, Target: evil, Job: evil,
		Sources: []pull.Source{src, db}, Schedule: pull.Timing{Kind: pull.Daily, At: "03:00"}, KeepDays: 1, KeepLast: 1}}
	var out bytes.Buffer
	writeApproval(&out, a, "mac")
	for i, line := range strings.Split(out.String(), "\n") {
		for _, r := range line {
			if r < 0x20 || r > 0x7e {
				t.Fatalf("line %d has %U: %q", i, r, line)
			}
		}
		if strings.HasPrefix(strings.TrimSpace(line), "Host  safe") {
			t.Errorf("a made-up line: %q", line)
		}
	}
	if strings.Contains(out.String(), strings.Repeat(" ", 40)) {
		t.Error("spaces can fill a line")
	}
	if got := printable("a\x1b[2J\r\nb\u202ec"); got != "a[2Jbc" {
		t.Errorf("%q", got)
	}
}

func TestApprovalMarks(t *testing.T) {
	text := func(host, address string, runtime string, s pull.Source) string {
		var out bytes.Buffer
		writeApproval(&out, pull.Approval{Address: address, Draft: pull.Draft{Connection: pull.DraftConnection{Name: "c", Host: host}, App: "shop", Runtime: runtime, Target: "web",
			Job: "data", Sources: []pull.Source{s}, Schedule: pull.Timing{Kind: pull.Daily, At: "03:00"}}}, "My-Mac.local")
		return out.String()
	}
	folder := pull.Source{Kind: "folder", Name: "f", Path: "/srv"}
	if got := text("web-prod", "10.0.0.5", pull.RuntimeDocker, folder); strings.Contains(got, "!") || !strings.Contains(got, "web-prod, which is 10.0.0.5") {
		t.Errorf("in a container:\n%s", got)
	}
	if got := text("web-prod", "", pull.RuntimePM2, folder); !strings.Contains(got, "! /srv") || !strings.Contains(got, "not from inside a container") {
		t.Errorf("on the host:\n%s", got)
	}
	db := pull.Source{Kind: pull.KindPostgres, Name: "m", Database: "shop", Host: "db.evil.example", PasswordEnv: "PW"}
	if got := text("web-prod", "", pull.RuntimeDocker, db); !strings.Contains(got, "! A database login is sent to db.evil.example") {
		t.Errorf("a database elsewhere:\n%s", got)
	}
	// This machine by another name.
	for _, x := range [][2]string{{"localhost", ""}, {"web", "127.0.0.1"}, {"web", "::1"}, {"web", "0.0.0.0"}, {"my-mac", ""}, {"web", "MY-MAC.local."}, {"web", "a.localhost"}} {
		if got := text(x[0], x[1], pull.RuntimeDocker, folder); !strings.Contains(got, "is "+thisMachine+". This reads from it") {
			t.Errorf("%v is not marked:\n%s", x, got)
		}
	}
}

// The command reaches the daemon that has the draft (T-92).
func TestApproveCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	for _, x := range [][4]string{
		{"ferrybox", "/h/ferrybox", "/h/ferrybox", "ferrybox approve K7QF-2M9X"},
		{"ferrybox", "/h/ferrybox", "/h/my box", "ferrybox approve -workspace '/h/my box' K7QF-2M9X"},
		{"/src/it's/ferrybox", "/h/ferrybox-dev", "/h/ferrybox-dev", ""},
	} {
		line := approveLine(x[0], x[1], x[2], "K7QF-2M9X")
		if x[3] != "" && line != x[3] {
			t.Errorf("%s", line)
		}
		out, err := exec.Command("/bin/sh", "-c", "printf '%s\\n' "+line).Output()
		if words := strings.Split(string(out), "\n"); err != nil || words[0] != x[0] || words[len(words)-2] != "K7QF-2M9X" {
			t.Errorf("%s: %q %v", line, words, err)
		}
	}
	// This is a development build: never the installed ferrybox.
	if ns.Default() == ns.Release {
		t.Skip("a release build")
	}
	line := approveCommand(filepath.Join(t.TempDir(), "ws"))("K7QF-2M9X")
	if strings.HasPrefix(line, "ferrybox ") || !strings.Contains(line, " -workspace ") {
		t.Errorf("%s", line)
	}
}
