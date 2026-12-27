package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
)

func TestDockerAlertsCLI(t *testing.T) {
	const (
		at       = "/v1/docker/alerts"
		settings = `200 {"kinds":{"oom":true,"busy":false},"quiet":{"on":true,"from":"22:00","to":"08:00","urgent":true},"muted":[{"kind":"logs","container":"api"}]}`
	)
	old := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	ended := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	c := &cannedDocker{answer: map[string][]string{
		"GET " + at: {`200 {"health":"healthy","open":[{"id":7,"kind":"health","title":"db fails its health check","at":"` + old + `","snoozed":{"always":true}}],
			"ended":[{"id":3,"title":"Memory was running low","at":"` + old + `","ended":"` + ended + `"}],"ended_total":12,"waiting":0}`,
			`200 {"health":"healthy","open":[],"ended":[],"ended_total":0,"waiting":0}`, `200 {"health":"unreachable","open":[],"ended":[],"ended_total":0,"waiting":2}`},
		"POST " + at + "/7/snooze": {`200 {"id":7,"title":"db fails its health check","container":"db","snoozed":{"always":true}}`, `400 {"error":"Say how long.","code":"bad_request"}`},
		"POST " + at + "/7/wake":   {`200 {"id":7,"title":"db fails its health check","snoozed":null}`},
		"GET " + at + "/settings":  {settings},
		"PUT " + at + "/settings":  {settings},
		"GET " + at + "/9":         {`404 {"error":"There is no alert with this number.","code":"not_found"}`},
		"GET " + at + "/7":         {`200 {"id":7,"title":"T","body":"B.","at":"` + old + `","steps":[],"facts":[],"killed":[],"growing":[],"possibly":[],"todo":[]}`},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	was := dockerWorkspace
	t.Cleanup(func() { dockerWorkspace = was })
	check := func(args string, wantCode int, want, wantErr, asked string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := runDocker(append([]string{"-workspace", ws, "alerts"}, strings.Fields(args)...), &out, &errOut)
		if code != wantCode || out.String() != want || !strings.Contains(errOut.String(), wantErr) || wantErr == "" && errOut.Len() > 0 {
			t.Errorf("%s: %d\n%s\n%s", args, code, out.String(), errOut.String())
		}
		if got := strings.Join(c.took(), "\n"); got != asked {
			t.Errorf("%s asked %s", args, got)
		}
	}
	check("", exitOK, `ID  SINCE  WHAT                       
7   3h     db fails its health check  never told

Over:
ID  ENDED   LASTED  WHAT
3   2h ago  1h      Memory was running low
11 older ones: -n 12

What to do: ferrybox docker alerts show 7
`, "", "GET "+at+"?ended=10")
	check("-n 0", exitOK, "Nothing is wrong.\n", "", "GET "+at+"?ended=0")
	check("", exitOK, "2 more about containers, from before Docker stopped answering.\n", "", "GET "+at+"?ended=10")
	check("snooze 7 always", exitOK, "db fails its health check: never told again for db.\n", "", "POST "+at+`/7/snooze {"for":"always"}`)
	check("snooze 7 soon", exitError, "", "ferrybox docker alerts snooze: Say how long.", "POST "+at+`/7/snooze {"for":"soon"}`)
	check("snooze 7", exitUsage, "", "Usage: ferrybox docker alerts snooze", "")
	check("wake 7", exitOK, "db fails its health check: no longer snoozed.\n", "", "POST "+at+"/7/wake")
	check("show 9", exitError, "", "ferrybox docker alerts show: There is no alert with this number.", "GET "+at+"/9")
	check("nope", exitUsage, "", `unknown command "nope"`, "")
	check("-json nope", exitUsage, "", `unexpected argument "nope"`, "")
	const shown = `KIND        TOLD  WHAT
connection  no    Docker can't be reached
low-memory  no    Memory is running low
oom         yes   Something was ended for memory
crash-loop  no    A container keeps restarting
health      no    A health check fails
disk        no    Disk space is running low
logs        no    A log is large
busy        no    A container is busy for long
leftovers   no    Test containers are left behind

Quiet hours: 22:00 to 08:00, urgent ones are told anyway
Never told: A log is large, for api
`
	check("settings", exitOK, shown, "", "GET "+at+"/settings")
	check("settings -on oom -off busy,logs -quiet 22:00-08:00 -urgent no", exitOK, shown, "",
		"PUT "+at+`/settings {"kinds":{"busy":false,"logs":false,"oom":true},"quiet":{"from":"22:00","on":true,"to":"08:00","urgent":false}}`)
	check("settings -quiet off", exitOK, shown, "", "PUT "+at+`/settings {"quiet":{"on":false}}`)
	check("settings -quiet night", exitUsage, "", "-quiet takes hours", "")
	check("settings -on a -off a", exitUsage, "", "a cannot be on and off", "")
	check("settings -urgent maybe", exitUsage, "", "yes or no", "")
}

func TestWriteAlert(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.Local)
	at := now.Add(-time.Hour)
	var d docker.AlertDetail
	d.Title, d.Body, d.At = "Docker ran out of memory", "The kernel ended 2 processes to free memory.", at
	d.Kernel = "read"
	d.Steps = []docker.AlertStep{{At: at.Add(-24 * time.Hour), Text: "clickhouse starts to grow"}, {At: at, Text: "No memory left"}}
	d.Killed = []docker.AlertKilled{{Process: "mongod", PID: 12, Container: "mongo-1", Memory: 1 << 30, Gone: true}, {Process: "backup", PID: 3, Memory: 1 << 20}}
	d.Growing = []docker.AlertGrowing{{Container: "clickhouse", From: 1 << 30, To: 6 << 30, Since: at.Add(-3 * time.Hour), Until: at}}
	d.Possibly = []docker.AlertPossibly{{Container: "worker", Seconds: 3, Exit: 1}}
	d.Facts = []docker.AlertFact{{Label: "Limit", Text: "256 MB"}}
	d.Output = &docker.AlertOutput{Title: "Its last words", Text: "one\ntwo"}
	d.Todo = []docker.AlertTodo{{Text: "Limit clickhouse to 7.5 GB", Why: "It has no limit.", Fix: &docker.AlertFix{Do: docker.FixLimits, Container: "clickhouse"}}, {Text: "See", Command: "docker ps"}}
	var out bytes.Buffer
	writeAlert(&out, d, now)
	want := `Docker ran out of memory
The kernel ended 2 processes to free memory.
Since 11:00, 1h ago.

What happened
  2026-06-01 11:00  clickhouse starts to grow
  11:00  No memory left

What the kernel ended (from its own log)
  mongo-1 (removed since)  mongod, process 12  1 GB
  no container             backup, process 3   1 MB

What was growing (measured, not proof)
  clickhouse, from 1 GB to 6 GB in 3h, with no limit

Possibly because of this
  worker ended 3 s later with exit code 1

Limit: 256 MB

Its last words
  one
  two

What to do
  Limit clickhouse to 7.5 GB
    It has no limit.
    $ ferrybox docker limits -m <memory> clickhouse
  See
    $ docker ps
`
	if out.String() != want {
		t.Errorf("%s", out.String())
	}
}
