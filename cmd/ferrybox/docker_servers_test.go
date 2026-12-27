package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

func TestDockerServersCLI(t *testing.T) {
	const web1 = `{"at":"web1","name":"web1","kind":"server","status":{"health":"healthy","kind":"server","provider":"server"},"containers":{"running":2,"stopped":1,"problems":0}}`
	c := &cannedDocker{answer: map[string][]string{
		"GET /v1/docker/places":                         {`200 {"places":[{"at":"","name":"This Mac","kind":"local","status":{"health":"stopped","kind":"local"},"containers":{}},` + web1 + `]}`},
		"POST /v1/docker/places":                        {`201 ` + web1, `422 {"error":"The user ana may not use Docker on web2.","code":"no_permission"}`},
		"DELETE /v1/docker/places/web1":                 {"204"},
		"GET /v1/docker/":                               {`200 {"health":"unreachable","kind":"server","provider":"server","why":"web1 cannot be reached","evidence":[],"machine":{"cpus":2,"cpu":10,"memory":4000000000,"memory_used":1000000000,"containers_only":true}}`},
		"GET /v1/docker/containers":                     {`200 {"health":"healthy","containers":[]}`},
		"POST /v1/docker/containers/web/stop":           {`200 {"name":"web","state":"stopped"}`},
		"GET /v1/docker/containers/web/logs/stream":     {"200 event: end\ndata: {\"container\":null}\n\n"},
		"GET /v1/docker/alerts/settings":                {`200 {"kinds":{},"quiet":{},"muted":[]}`},
		"POST /v1/docker/run":                           {`202 {"id":"r1","state":"running","name":"db","ended":"2026-12-26T10:00:00Z","ports":[{"host":5432,"container":5432,"protocol":"tcp"}]}`},
		"GET /v1/docker/compose":                        {`200 {"program":{"ok":true},"projects":[{"name":"notes","containers":2,"services":["pad"],"changed":"2026-12-26T10:00:00Z"}],"others":[{"name":"depot","folder":"/home/ana/depot"}]}`},
		"POST /v1/docker/compose/projects/notes/update": {`202 {"id":"j1","kind":"update","project":"notes","state":"unknown","error":"The connection to Docker on web1 broke in the middle of this.","ended":"2026-12-26T10:00:00Z"}`},
		"POST /v1/docker/compose/projects/depot/update": {`404 {"error":"No project depot was started from here.","code":"not_found"}`},
		"DELETE /v1/docker/compose/projects/notes": {`409 {"code":"confirm_needed","confirm":"tok","project":"notes","containers":["notes-pad-1"],"volumes":[]}`,
			`202 {"id":"j2","kind":"remove","project":"notes","state":"removed","ended":"2026-12-26T10:00:00Z"}`},
		"GET /v1/docker/rules": {`200 {"health":"healthy","rules":[]}`},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldWS, oldPoll, oldTTY := dockerWorkspace, dockerRunPoll, stdinIsTTY
	t.Cleanup(func() { dockerWorkspace, dockerRunPoll, stdinIsTTY, dockerOn = oldWS, oldPoll, oldTTY, "" })
	dockerRunPoll, stdinIsTTY = time.Millisecond, func() bool { return false }

	check := func(args string, wantCode int, say, wantAsked string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := runDocker(append([]string{"-workspace", ws}, strings.Fields(args)...), &out, &errOut)
		if all := out.String() + errOut.String(); code != wantCode || !strings.Contains(all, say) {
			t.Errorf("%s: %d\n%s\nwant %d with %q", args, code, all, wantCode, say)
		}
		if asked := strings.Join(c.took(), "\n"); asked != wantAsked {
			t.Errorf("%s asked:\n%s\nwant\n%s", args, asked, wantAsked)
		}
	}
	check("servers", exitOK, "web1      healthy  2", "GET /v1/docker/places")
	check("--on web1 servers -json", exitOK, `"at": "web1"`, "GET /v1/docker/places")
	check("servers add web1", exitOK, "2 containers run there", `POST /v1/docker/places {"host":"web1"}`)
	check("servers add web2", exitError, "may not use Docker on web2", `POST /v1/docker/places {"host":"web2"}`)
	check("servers remove web1", exitError, "needs -y", "")
	check("servers remove -y web1", exitOK, "forgot web1", "DELETE /v1/docker/places/web1")

	check("status --on web1", exitUnhealthy, "10% by the containers of 2", "GET /v1/docker/?at=web1")
	check("diagnose --on web1", exitUnhealthy, "docker repair --on web1", "GET /v1/docker/?at=web1")
	check("--on web1 containers", exitOK, "", "GET /v1/docker/containers?at=web1")
	check("stop web --on web1", exitOK, "Stopped web", "POST /v1/docker/containers/web/stop?at=web1")
	check("logs -f --on web1 web", exitOK, "", "GET /v1/docker/containers/web/logs/stream?tail=200&at=web1")
	check("rules --on web1", exitOK, "", "GET /v1/docker/rules?at=web1")
	check("--on web1 alerts settings", exitOK, "", "GET /v1/docker/alerts/settings?at=web1")
	check("run --on web1 -v ./x:/x db", exitUsage, "whole path", "")
	check("run --on web1 -v ~/x:/x db", exitUsage, "whole path", "")
	check("run --on web1 -v /srv/x:/x -p 5432:5432 db", exitOK, "Port 5432 of web1", `POST /v1/docker/run?at=web1 {"image":"db","name":"","ports":[{"host":5432,"container":5432,"protocol":"tcp"}],"env":null,"mounts":[{"folder":"/srv/x","target":"/x"}],"memory":0,"cpus":0,"restart":"","temporary":false,"command":[],"network":""}`)
	check("compose --on web1 ls", exitOK, "depot was made elsewhere, in /home/ana/depot. ferrybox does not change it.", "GET /v1/docker/compose?at=web1")
	// What is not known is not done.
	check("compose update --on web1 notes", exitError, "broke in the middle", "POST /v1/docker/compose/projects/notes/update?at=web1")
	check("compose update --on web1 depot", exitError, "No project depot was started from here", "POST /v1/docker/compose/projects/depot/update?at=web1")
	check("compose down -y --on web1 notes", exitOK, "Removed notes on web1", "DELETE /v1/docker/compose/projects/notes?at=web1\nDELETE /v1/docker/compose/projects/notes?confirm=tok&at=web1")
	stdinIsTTY = func() bool { return true }
	oldIn := keysStdin
	keysStdin = strings.NewReader("n\n")
	check("servers remove web1", exitError, "The compose files of notes go too.", "GET /v1/docker/compose?at=web1")
	keysStdin, stdinIsTTY = oldIn, func() bool { return false }
	// The next command is about this computer again.
	check("containers", exitOK, "", "GET /v1/docker/containers")
}
