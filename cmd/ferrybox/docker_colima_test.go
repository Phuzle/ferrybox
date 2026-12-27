package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

func TestDockerColimaCLI(t *testing.T) {
	const (
		path = "/v1/docker/colima"
		def  = path + "/default"
		ask  = `409 {"error":"This stops 2 containers.","code":"confirm_needed","confirm":"tok","profile":"default","action":"ACTION","containers":[` +
			`{"id":"1","name":"db","project":"shop","back":"docker"},{"id":"2","name":"web","project":"shop","back":"ferrybox"},{"id":"3","name":"tmp","back":"gone"}]MORE}`
		begun = `202 {"id":"j1","profile":"default","action":"restart","state":"running","steps":[{"id":"looking","state":"done"},{"id":"stopping","state":"running"}]}`
		later = `200 {"id":"j1","profile":"default","action":"restart","state":"running","steps":[{"id":"starting","state":"running"}]}`
		done  = `200 {"id":"j1","profile":"default","action":"restart","state":"done","ended":"2026-12-26T10:00:00Z","containers":[{"name":"db","state":"runs"},{"name":"web","state":"runs"},{"name":"tmp","state":"gone"}]}`
		job   = "GET " + path + "/jobs/j1"
	)
	since := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	c := &cannedDocker{answer: map[string][]string{
		"GET " + path: {`200 {"supported":true,"version":"0.10.3","profiles":[{"name":"default","running":true,"since":"` + since + `","settings":{"cpus":2,"memory":6,"disk":60},"in_use":{"cpus":2,"memory":4,"disk":60},"pending":true,` +
			`"starter":{"own":false,"label":"me.colima","file":"/x"},"missing":["web"],"job":{"id":"j0","action":"restart","state":"trouble","ended":"2026-12-26T10:00:00Z","error":"Not running any more: web."},"open":true},` +
			`{"name":"work","settings":{"cpus":1,"memory":2,"disk":20},"starter":{"own":true},"missing":[]}]}`},
		job: {later, done},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldPoll, oldIn, oldTTY := dockerRunPoll, keysStdin, stdinIsTTY
	t.Cleanup(func() { dockerRunPoll, keysStdin, stdinIsTTY = oldPoll, oldIn, oldTTY })
	dockerRunPoll = time.Millisecond
	stdinIsTTY = func() bool { return false }
	check := func(args string, wantCode int, wantOut, wantErr string, wantAsked ...string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := runDocker(append([]string{"-workspace", ws, "colima"}, strings.Fields(args)...), &out, &errOut)
		if code != wantCode || out.String() != wantOut || errOut.String() != wantErr {
			t.Errorf("%s: %d\n%s\n%s\nwant %d\n%s\n%s", args, code, out.String(), errOut.String(), wantCode, wantOut, wantErr)
		}
		if asked := strings.Join(c.took(), "\n"); asked != strings.Join(wantAsked, "\n") {
			t.Errorf("%s asked:\n%s", args, asked)
		}
	}
	question := func(action, more string) string {
		return strings.NewReplacer("ACTION", action, "MORE", more).Replace(ask)
	}
	list := "Colima: running for 2h\n  Processors  2\n  Memory      4 GB, and 6 GB after a restart\n  Disk        60 GB\n  Started by  your own job me.colima\n" +
		"  The last restart: Not running any more: web.\n  Ran before, and not now: web\n  To start them: ferrybox docker colima start\n\n" +
		"Colima (work): off\n  Processors  1\n  Memory      2 GB\n  Disk        20 GB\n"
	check("", exitOK, list, "", "GET "+path)
	check("status", exitOK, list, "", "GET "+path)

	// Nothing stops without a yes.
	for _, a := range []string{"stop", "restart", "set -cpus 3 -restart"} {
		check(a, exitError, "", "ferrybox docker colima "+strings.Fields(a)[0]+": this stops containers, so without a terminal it needs -y\n")
	}
	check("set", exitUsage, "", "ferrybox docker colima set: say what to change, with -cpus, -memory or -disk\n")
	const progress = "Stopping the virtual machine\nStarting the virtual machine. This can take a minute\n"
	const end = "Colima runs, and so do the 2 containers that ran before.\n"
	c.answer["POST "+def+"/restart"] = []string{question("restart", ""), begun}
	check("restart -y", exitOK, end, progress, "POST "+def+"/restart {}", "POST "+def+"/restart?confirm=tok {}", job, job)

	stdinIsTTY = func() bool { return true }
	c.answer["POST "+def+"/stop"] = []string{question("stop", "")}
	keysStdin = iotest.OneByteReader(strings.NewReader("n\n"))
	check("stop", exitError, "", "These containers stop:\n  db   shop  starts again with Colima\n  web  shop  ferrybox starts it again when you start Colima with ferrybox\n  tmp        is removed when it stops (--rm)\nStop Colima? [y/N] ",
		"POST "+def+"/stop {}")
	c.answer["POST "+def+"/restart"] = []string{question("restart", `,"from":{"cpus":2,"memory":4,"disk":60},"to":{"cpus":1,"memory":4,"disk":80}`), begun}
	c.answer[job] = []string{done}
	keysStdin = iotest.OneByteReader(strings.NewReader("y\n"))
	const body = ` {"settings":{"cpus":1,"memory":0,"disk":80}}`
	check("set -cpus 1 -disk 80 -restart", exitOK, end, "New settings: 1 processor, 4 GB of memory, 80 GB of disk.\nNow:          2 processors, 4 GB of memory, 60 GB of disk.\n"+
		"These containers stop:\n  db   shop  starts again by itself\n  web  shop  ferrybox starts it again\n  tmp        is removed when it stops (--rm)\nRestart Colima? [y/N] Stopping the virtual machine\n",
		"POST "+def+"/restart"+body, "POST "+def+"/restart?confirm=tok"+body, job)

	c.answer["PUT "+path+"/work/settings"] = []string{`200 {"from":{"cpus":1,"memory":2,"disk":20},"to":{"cpus":1,"memory":3,"disk":20},"restart":true}`}
	check("set -profile work -memory 3", exitOK, "Saved: 1 processor, 3 GB of memory, 20 GB of disk.\nThey are in use after a restart: ferrybox docker colima restart -profile work\n", "",
		"PUT "+path+`/work/settings {"cpus":0,"memory":3,"disk":0}`)

	c.answer["POST "+def+"/start"] = []string{`202 {"id":"j1","profile":"default","action":"start","state":"running","steps":[{"id":"starting","state":"running"}]}`}
	c.answer[job] = []string{`200 {"id":"j1","profile":"default","action":"start","state":"trouble","ended":"2026-12-26T10:00:00Z","error":"Not running any more: web.","containers":[{"name":"web","state":"failed","why":"Docker says: no."}]}`}
	check("start", exitError, "", "Starting the virtual machine. This can take a minute\nweb: Docker says: no.\nferrybox docker colima start: Not running any more: web.\n", "POST "+def+"/start {}", job)
	c.answer["POST "+def+"/restart"] = []string{`409 {"error":"ferrybox could not see which containers run, so it stops nothing.","code":"not_listed"}`}
	check("restart -y", exitError, "", "ferrybox docker colima restart: ferrybox could not see which containers run, so it stops nothing.\n", "POST "+def+"/restart {}")
}
