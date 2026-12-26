package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

func TestDockerComposeCLI(t *testing.T) {
	const plan = `200 {"name":"shop","ok":true,"confirm":"tok","services":[{"name":"db","image":"db:17","on":true,"ports":[{"host":5432,"container":5432,"protocol":"tcp"}],"memory":268435456},{"name":"tools","image":"t","on":false,"profiles":["tools"]}],"volumes":[{"name":"shop_data"}]}`
	const at = "/v1/docker/compose"
	c := &cannedDocker{answer: map[string][]string{
		"GET " + at: {`200 {"program":{"ok":true},"projects":[],"others":[]}`,
			`200 {"program":{"ok":true},"projects":[{"name":"shop","containers":2,"services":["db","web"],"changed":"2026-12-26T10:00:00Z"}],"others":[{"name":"other","folder":"/srv/other"}]}`},
		"POST " + at + "/check": {`200 {"name":"shop","missing":[{"path":"api.env","for":"env_file","can_add":true,"line":4,"text":"web needs api.env."},{"path":"gone.env","for":"env_file","can_add":true,"line":5,"text":"web needs gone.env."}]}`, plan},
		"POST " + at + "/up":    {`202 {"id":"j1","kind":"up","project":"shop","state":"pulling"}`},
		"GET " + at + "/jobs/j1": {`200 {"id":"j1","kind":"up","project":"shop","state":"pulling","images":[{"done":5,"total":10}]}`,
			`200 {"id":"j1","kind":"up","project":"shop","state":"running","ended":"2026-12-26T10:00:00Z"}`},
		"POST " + at + "/projects/shop/update": {`202 {"id":"j2","kind":"update","project":"shop","state":"starting"}`},
		"GET " + at + "/jobs/j2":               {`200 {"id":"j2","kind":"update","project":"shop","state":"trouble","ended":"2026-12-26T10:00:00Z","error":"Not everything of shop works: db.","services":[{"name":"db","state":"failed","error":"It ended with exit code 1.","log":[{"text":"no password"}]}]}`},
		"DELETE " + at + "/projects/shop": {`409 {"error":"x","code":"confirm_needed","confirm":"tok","project":"shop","containers":["shop-db-1"],"volumes":[{"name":"shop_data"}]}`,
			`202 {"id":"j3","kind":"remove","project":"shop","state":"removing"}`},
		"GET " + at + "/jobs/j3": {`200 {"id":"j3","kind":"remove","project":"shop","state":"removed","ended":"2026-12-26T10:00:00Z"}`},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldWS, oldPoll, oldIn, oldTTY := dockerWorkspace, dockerRunPoll, keysStdin, stdinIsTTY
	t.Cleanup(func() { dockerWorkspace, dockerRunPoll, keysStdin, stdinIsTTY = oldWS, oldPoll, oldIn, oldTTY })
	dockerWorkspace, dockerRunPoll = ws, time.Millisecond
	stdinIsTTY = func() bool { return false }

	run := func(want int, args ...string) (string, string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := runDocker(append([]string{"-workspace", ws, "compose"}, args...), &out, &errOut); code != want {
			t.Errorf("%v: %d, want %d\n%s%s", args, code, want, out.String(), errOut.String())
		}
		return out.String(), errOut.String(), strings.Join(c.took(), "\n")
	}
	has := func(what, text string, parts ...string) {
		t.Helper()
		for _, p := range parts {
			if !strings.Contains(text, p) {
				t.Errorf("%s has no %q:\n%s", what, p, text)
			}
		}
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "docker-compose.yml")
	for name, text := range map[string]string{file: "services: {}\n", filepath.Join(dir, ".env"): "A=1\n", filepath.Join(dir, "api.env"): "B=2\n"} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Without a terminal it asks for -y, and starts nothing.
	_, errOut, asked := run(exitError, "up", file)
	has("the question", errOut, "Values come from "+filepath.Join(dir, ".env"), "5432 -> 5432", "off: its profile is tools", "Volumes: shop_data", "needs -y")
	if strings.Contains(asked, "/up") || strings.Contains(asked, "gone.env") || !strings.Contains(asked, `{"name":"api.env","text":"B=2\n"}`) {
		t.Errorf("asked:\n%s", asked)
	}
	// Known by now, so it is changed.
	out, errOut, asked := run(exitOK, "up", "-y", "--name", "shop", "--profile", "tools", file)
	has("out", out, "shop runs.")
	has("err", errOut, "It becomes:", "Downloading")
	has("asked", asked, "POST "+at+"/up?confirm=tok ", `"edit":true`, `"profiles":["tools"]`, `"env":"A=1\n"`)

	out, _, _ = run(exitOK, "ls")
	has("the list", out, "shop", "db, web", "other was made elsewhere, in /srv/other.")

	_, errOut, _ = run(exitError, "update", "shop")
	has("the update", errOut, "db: It ended with exit code 1.", "| no password", "Not everything of shop works")

	_, errOut, asked = run(exitError, "down", "shop")
	if has("down", errOut, "needs -y"); asked != "" {
		t.Errorf("asked %s", asked)
	}
	stdinIsTTY = func() bool { return true }
	keysStdin = strings.NewReader("y\n")
	out, errOut, asked = run(exitOK, "down", "shop")
	has("down", out+errOut, "The volume shop_data stays.", "Remove the project shop?", "Removed shop")
	has("asked", asked, "confirm=tok")

	run(exitUsage)
	run(exitUsage, "nope")
	run(exitUsage, "up")
	run(exitError, "up", filepath.Join(dir, "nothing.yaml"))
	run(exitError, "up", "--env-file", filepath.Join(dir, "nothing.env"), file)
}
