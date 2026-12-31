package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealCompose starts, changes, updates and removes a project on a real
// Docker, only when asked:
//
//	FERRYBOX_DOCKER_TEST=/path/to/docker.sock go test -run TestRealCompose -v ./internal/docker
//
// The project is its own, ferrybox-test-compose-…, and it removes that by
// name. It downloads a small busybox that nobody else uses, and removes it if
// it was not here.
func TestRealCompose(t *testing.T) {
	sock := os.Getenv("FERRYBOX_DOCKER_TEST")
	if sock == "" {
		t.Skip("FERRYBOX_DOCKER_TEST is not set")
	}
	t.Setenv("DOCKER_CONFIG", t.TempDir()) // no sign-ins, and no Keychain behind them
	oldWatch, oldWait := watchRun, healthWait
	watchRun, healthWait = 3*time.Second, 40*time.Second
	t.Cleanup(func() { watchRun, healthWait = oldWatch, oldWait })
	g := newComposeRig(t, "")
	g.needProgram()
	g.cl = NewClient(sock)
	t.Cleanup(g.cl.Close)
	b := make([]byte, 4)
	rand.Read(b)
	name := "ferrybox-test-compose-" + hex.EncodeToString(b)
	ctx := context.Background()
	const extra = "busybox:1.36.0-musl"
	if here, err := imageHere(ctx, g.cl, extra); err != nil {
		t.Fatal(err)
	} else if !here { // the last to go: the project uses it
		t.Cleanup(func() { _ = g.cl.Do(ctx, http.MethodDelete, "/images/"+extra, nil, nil, nil) })
	}
	t.Cleanup(func() {
		s, err := g.x.snapshot(ctx, g.cl, name)
		if err != nil {
			t.Errorf("%s may be left behind: %v", name, err)
			return
		}
		if err := g.x.takeAway(ctx, g.cl, name, s, s.volumes); err != nil {
			t.Errorf("%s is left behind: %v", name, err)
		}
	})
	follow := func(j ComposeJob) ComposeJob {
		t.Helper()
		id, last := j.ID, ""
		for range 1200 {
			j = ComposeJob{}
			g.ask(g.page, "GET", "/v1/docker/compose/jobs/"+id, "", 200, &j)
			now := j.State
			for _, s := range j.Services {
				now += " " + s.Name + "=" + s.State
			}
			if now != last {
				t.Log(now)
				last = now
			}
			if j.Ended != nil {
				g.x.wg.Wait() // the timeline is written right after that
				t.Logf("%s %s: %s %v, made %v", j.Kind, j.State, j.Error, j.Notes, j.Made)
				return j
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("the job does not end")
		return j
	}
	up := func(q ComposeRequest) ComposeJob {
		t.Helper()
		p := g.check(g.page, q)
		if !p.OK {
			t.Fatalf("%s%s%+v", textsOf(p.Errors), textsOf(p.Refused), p)
		}
		var j ComposeJob
		g.ask(g.page, "POST", "/v1/docker/compose/up?confirm="+p.Confirm, jsonOf(q), 202, &j)
		return j
	}

	file := `services:
  db:
    image: ` + extra + `
    init: true
    command: [sh, -c, "sleep 1; touch /tmp/ok; sleep 600"]
    healthcheck: {test: "test -f /tmp/ok", interval: 1s, retries: 20}
    volumes: ["data:/data"]
    mem_limit: 32m
  migrate:
    image: ` + extra + `
    env_file: api.env
    command: [sh, -c, "echo password=$$DB_PASSWORD; exit $$CODE"]
    depends_on: {db: {condition: service_healthy}}
  web:
    image: ` + extra + `
    init: true
    command: ["sleep", "600"]
    ports: ["${PORT}:80"]
    configs: [{source: hello, target: /hello}]
    depends_on: {migrate: {condition: service_completed_successfully}}
  tools: {image: "` + extra + `", init: true, command: ["sleep", "600"], profiles: [tools]}
volumes: {data: {}}
configs: {hello: {content: "hi ${DB_PASSWORD}"}}
`
	q := ComposeRequest{Name: name, File: file, Env: "DB_PASSWORD=\n", Values: map[string]string{"DB_PASSWORD": "hunter2 'x' $y", "PORT": "0"},
		Files: []ComposeTextFile{{Name: "api.env", Text: "DB_PASSWORD=${DB_PASSWORD}\nCODE=3\n"}}}

	// The one-shot fails, so the last one is never started.
	j := follow(up(q))
	if j.State != ComposeTrouble || j.Services[1].State != SvcFailed || *j.Services[1].Exit != 3 || len(j.Services[1].Log) != 1 || strings.Contains(j.Services[1].Log[0].Text, "hunter2") ||
		j.Services[2].State != SvcWaiting || !strings.Contains(j.Services[2].Error, "migrate") || len(j.Made.Containers) != 3 || len(j.Made.Volumes) != 1 || len(j.Images) != 1 || j.Images[0].State != SvcDone {
		t.Errorf("%+v", j)
	}
	// No other project of that name.
	if p := g.check(g.page, q); p.OK || p.Refused[0].Code != "name_taken" {
		t.Errorf("%+v", p)
	}

	// Edited, with a profile more.
	var one ComposeProject
	w := g.ask(g.page, "GET", "/v1/docker/compose/projects/"+name, "", 200, &one)
	if strings.Contains(w, "hunter2") || one.Hidden == 0 {
		t.Errorf("%s", w)
	}
	g.refused(g.page, "GET", "/v1/docker/compose/projects/"+name+"?show=1", "", 423, "locked")
	edit := ComposeRequest{Name: name, File: one.File, Env: one.Env, Files: []ComposeTextFile{{Name: "api.env", Text: strings.Replace(one.Files[0].Text, "CODE=3", "CODE=0", 1)}},
		Profiles: []string{"tools"}, Edit: true}
	j = follow(up(edit))
	if j.State != ComposeRunning || j.Services[1].State != SvcDone || j.Services[2].State != SvcRunning || j.Services[3].State != SvcRunning {
		t.Errorf("%+v", j)
	}
	saved, err := g.x.load(name)
	if err != nil || !strings.Contains(saved.env, "hunter2") {
		t.Errorf("the hidden value was lost: %v %q", err, saved.env)
	}

	// The profile off again: its container goes.
	edit.Profiles = []string{}
	j = follow(up(edit))
	if s, err := g.x.snapshot(ctx, g.cl, name); err != nil || len(s.boxes) != 3 || j.State != ComposeRunning {
		t.Errorf("%v %+v %+v", err, s, j)
	}

	g.ask(g.page, "POST", "/v1/docker/compose/projects/"+name+"/update", "", 202, &j)
	if j = follow(j); j.State != ComposeRunning || len(j.Notes) == 0 {
		t.Errorf("%+v", j)
	}

	// Something that cannot be downloaded changes nothing.
	bad := edit
	bad.File = strings.Replace(bad.File, extra, "busybox:no-such-version", 1)
	j = follow(up(bad))
	if j.State != ComposeFailed || j.Code != "image_unknown" {
		t.Errorf("%+v", j)
	}
	if now, _ := g.x.load(name); now.file != saved.file {
		t.Errorf("the file was changed: %s", now.file)
	}

	// Gone, but for its volume.
	var ask ConfirmComposeRemove
	g.ask(g.page, "DELETE", "/v1/docker/compose/projects/"+name, "", 409, &ask)
	if len(ask.Containers) != 3 || len(ask.Volumes) != 1 || ask.Volumes[0].Goes {
		t.Errorf("%+v", ask)
	}
	g.refused(g.page, "DELETE", "/v1/docker/compose/projects/"+name+"?volume="+url.QueryEscape(ask.Volumes[0].Name)+"&confirm="+ask.Confirm, "", 409, "confirm_stale")
	g.ask(g.page, "DELETE", "/v1/docker/compose/projects/"+name, "", 409, &ask)
	g.ask(g.page, "DELETE", "/v1/docker/compose/projects/"+name+"?confirm="+ask.Confirm, "", 202, &j)
	if j = follow(j); j.State != ComposeRemoved {
		t.Errorf("%+v", j)
	}
	if s, err := g.x.snapshot(ctx, g.cl, name); err != nil || len(s.boxes)+len(s.networks) != 0 || len(s.volumes) != 1 || g.x.has(name) {
		t.Errorf("%v %+v", err, s)
	}

	// Cancelled while it waits for a health check that never says yes.
	stuck := ComposeRequest{Name: name, File: "services:\n  db: {image: \"" + extra + "\", init: true, command: [\"sleep\", \"600\"], healthcheck: {test: \"false\", interval: 1s, retries: 100}}\n" +
		"  web: {image: \"" + extra + "\", init: true, command: [\"sleep\", \"600\"], depends_on: {db: {condition: service_healthy}}}\n"}
	j = up(stuck)
	time.Sleep(2 * time.Second)
	g.ask(g.page, "POST", "/v1/docker/compose/jobs/"+j.ID+"/cancel", "", 200, nil)
	if j = follow(j); j.State != ComposeCancelled || len(j.Made.Containers) != 2 || !g.x.has(name) {
		t.Errorf("%+v", j)
	}
	t.Log(strings.Join(g.history.Take(), "\n"))
}
