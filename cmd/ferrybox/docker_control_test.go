package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
)

// cannedDocker is the daemon's side with fixed answers: "METHOD /path" to a
// status and a body. It keeps what it was asked.
type cannedDocker struct {
	mu     sync.Mutex
	answer map[string][]string // the last one stays
	asked  []string
}

func (*cannedDocker) Name() string { return "canned" }
func (*cannedDocker) Start(context.Context, daemon.Host) (func(context.Context) error, error) {
	return nil, nil
}

func (c *cannedDocker) Routes() []api.Route {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.EscapedPath()
		c.mu.Lock()
		defer c.mu.Unlock()
		line := r.Method + " " + r.URL.RequestURI()
		if len(b) > 0 {
			line += " " + string(b)
		}
		c.asked = append(c.asked, line)
		list := c.answer[key]
		if len(list) == 0 {
			api.WriteJSON(w, 404, docker.Refusal{Error: "There is no container here.", Code: "not_found"})
			return
		}
		if len(list) > 1 {
			c.answer[key] = list[1:]
		}
		var code int
		var body string
		if n, _ := fmt.Sscanf(list[0], "%d", &code); n == 1 {
			body = strings.TrimSpace(list[0][3:])
		}
		if strings.HasPrefix(body, "event:") {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(code)
		io.WriteString(w, body)
	})
	var out []api.Route
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		for _, p := range []string{"docker", "monitor", "prompts"} {
			out = append(out, api.Route{Pattern: m + " /v1/" + p + "/", Handler: h})
		}
	}
	return out
}

func (c *cannedDocker) took() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.asked
	c.asked = nil
	return out
}

func TestDockerControlCLI(t *testing.T) {
	c := &cannedDocker{answer: map[string][]string{
		"POST /v1/docker/containers/web/stop":    {`200 {"name":"web","state":"stopped"}`},
		"DELETE /v1/docker/containers/web":       {"204"},
		"PATCH /v1/docker/containers/web/limits": {`409 {"error":"web uses 2 GB now, more than 1 GB. Docker may end it at once. Send \"force\": true to do it all the same.","code":"below_use"}`, `200 {"name":"web","state":"running","mem_limit":1073741824,"notes":["Be careful."]}`},
		"GET /v1/docker/containers/web/logs":     {`200 {"name":"web","lines":[{"at":"2026-12-26T10:00:00Z","stream":"stdout","text":"one"},{"stream":"stderr","text":"two","cut":true}]}`},
		"GET /v1/docker/containers/web/logs/stream": {"200 event: start\ndata: {}\n\nevent: lines\ndata: [{\"stream\":\"stdout\",\"text\":\"one\"}]\n\nevent: skipped\ndata: {}\n\nevent: end\ndata: {\"container\":null}\n\n",
			"200 event: end\ndata: {\"container\":null,\"why\":\"The container was removed.\"}\n\n", "200 event: start\ndata: {}\n\n"},
		"POST /v1/docker/reconnect": {`200 {"new_connection":true,"sockets":["/s"],"ports":["127.0.0.1:80"],"lost":["0.0.0.0:81: taken"]}`, `409 {"error":"Docker answers: there is nothing to repair.","code":"not_needed"}`},
		"POST /v1/docker/run":       {`202 {"id":"r1","state":"pulling","image":"db:17","pull":{}}`},
		"GET /v1/docker/runs/r1": {`200 {"id":"r1","state":"pulling","image":"db:17","pull":{"done":5,"total":10}}`, `200 {"id":"r1","state":"watching","image":"db:17"}`,
			`200 {"id":"r1","state":"running","image":"db:17","name":"db","ended":"2026-12-26T10:00:00Z","ports":[{"host":5432,"container":5432,"protocol":"tcp","open":true}]}`},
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

	check := func(args string, wantCode int, wantOut, wantErr string, wantAsked ...string) {
		t.Helper()
		words := strings.Fields(args)
		var out, errOut bytes.Buffer
		code := runDocker(append([]string{"-workspace", ws}, words...), &out, &errOut)
		if code != wantCode || out.String() != wantOut || errOut.String() != wantErr {
			t.Errorf("%s: %d\n%q\n%q\nwant %d\n%q\n%q", args, code, out.String(), errOut.String(), wantCode, wantOut, wantErr)
		}
		if asked := c.took(); strings.Join(asked, "\n") != strings.Join(wantAsked, "\n") {
			t.Errorf("%s asked:\n%s", args, strings.Join(asked, "\n"))
		}
	}
	const at = "/v1/docker/containers/"
	// The others are done too when one is not there.
	check("stop nope web", exitError, "Stopped web. It is stopped now.\n", "ferrybox docker stop: There is no container here.\n", "POST "+at+"nope/stop", "POST "+at+"web/stop")
	check("rm web", exitError, "", "ferrybox docker rm: this cannot be undone, so it needs -y without a terminal\n")
	check("rm -y web", exitOK, "Removed web\n", "", "DELETE "+at+"web")
	stdinIsTTY = func() bool { return true }
	keysStdin = strings.NewReader("\n")
	check("rm web", exitError, "", "Remove web for good? Volumes stay. [y/N] ")
	keysStdin = strings.NewReader("y\n")
	check("rm web", exitOK, "Removed web\n", "Remove web for good? Volumes stay. [y/N] ", "DELETE "+at+"web")

	check("limits web -m 1g", exitError, "", "ferrybox docker limits: web uses 2 GB now, more than 1 GB. Docker may end it at once. Use -force to do it all the same.\n",
		"PATCH "+at+`web/limits {"memory":1073741824,"cpus":null,"force":false}`)
	check("limits -m 1g --cpus 0 -force web", exitOK, "Container  web, running\nMemory     1 GB\nCPU cores  no limit\nBe careful.\n", "",
		"PATCH "+at+`web/limits {"memory":1073741824,"cpus":0,"force":true}`)
	check("limits web", exitUsage, "", "ferrybox docker limits: say what to change, with -m or --cpus\n")

	check("logs -n 5 -since 10m web", exitOK, "one\n", "two …\n", "GET "+at+"web/logs?since=10m&tail=5")
	check("logs -f web", exitOK, "one\n", "ferrybox docker logs: it writes faster than can be shown, so some lines are left out\n", "GET "+at+"web/logs/stream?tail=200")
	check("logs -f web", exitError, "", "ferrybox docker logs: The container was removed.\n", "GET "+at+"web/logs/stream?tail=200")
	check("logs -f web", exitError, "", "ferrybox docker logs: ferrybox ended the stream\n", "GET "+at+"web/logs/stream?tail=200")
	check("logs -f nope", exitError, "", "ferrybox docker logs: There is no container here.\n", "GET "+at+"nope/logs/stream?tail=200")

	check("run -p 0.0.0.0:5432:5432 --name db -e A=b db:17 postgres -c x=1", exitOK, "db runs.\n  localhost:5432 leads to its port 5432/tcp, from other computers too\n",
		"Downloading db:17\nSeeing whether it stays up\n",
		`POST /v1/docker/run {"image":"db:17","name":"db","ports":[{"host":5432,"container":5432,"protocol":"tcp","open":true}],"env":{"A":"b"},"mounts":null,"memory":0,"cpus":0,"restart":"","temporary":false,"command":["postgres","-c","x=1"],"network":""}`,
		"GET /v1/docker/runs/r1", "GET /v1/docker/runs/r1", "GET /v1/docker/runs/r1")
	c.answer["GET /v1/docker/runs/r1"] = []string{`200 {"id":"r1","state":"ended","name":"db","ended":"2026-12-26T10:00:00Z","exit":1,"log":[{"text":"no password"}],"error":"It ended at once, with exit code 1."}`}
	check("run db:17", exitError, "no password\n", "Downloading db:17\nferrybox docker run: It ended at once, with exit code 1.\nThe container db is still there.\n",
		`POST /v1/docker/run {"image":"db:17","name":"","ports":null,"env":null,"mounts":null,"memory":0,"cpus":0,"restart":"","temporary":false,"command":[],"network":""}`, "GET /v1/docker/runs/r1")

	const wait = "Repairing the connection to Docker. This can take half a minute.\n"
	check("repair", exitOK, "Docker answers again. No container was restarted.\nPorts that work again: 127.0.0.1:80\nNot back: 0.0.0.0:81: taken\n", wait, "POST /v1/docker/reconnect")
	check("repair", exitError, "", wait+"ferrybox docker repair: Docker answers: there is nothing to repair.\n", "POST /v1/docker/reconnect")

	var out, errOut bytes.Buffer
	if code := dockerRun([]string{"--privileged", "db:17"}, &out, &errOut); code != exitUsage {
		t.Errorf("privileged: %d", code)
	}
	d.Shutdown(context.Background())
	for _, cmd := range dockerCommands {
		name := cmd.name
		if cmd.summary == "" {
			t.Errorf("%s: %+v", name, cmd)
		}
		args := map[string][]string{"limits": {"-m", "1g", "web"}, "rm": {"-y", "web"}, "logs": {"-f", "web"},
			"status": {}, "diagnose": {}, "containers": {}, "usage": {}, "repair": {}, "alerts": {}, "rules": {}, "cleanup": {}, "servers": {}, "compose": {"ls"}, "colima": {}}[name]
		if args == nil {
			args = []string{"web"}
		}
		errOut.Reset()
		if code := cmd.run(args, &out, &errOut); code != exitError || !strings.Contains(errOut.String(), "ferrybox is not running") {
			t.Errorf("%s without a daemon: %d %q", name, code, errOut.String())
		}
	}
}

func TestDockerRunFlags(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FROM_SHELL", "yes")
	var q docker.RunRequest
	if err := fillRun(&q, []string{"8080:80", "53:53/udp", "80", "127.0.0.1::81", "[::1]:82:82", "0.0.0.0:83:83"},
		[]string{"data:/data", "./site:/site:ro", "/srv/x/../y:/y:rw"}, []string{"A=b=c", "FROM_SHELL", "EMPTY="}, "1.5g", "0.5"); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(q)
	site, _ := json.Marshal(wd + string(filepath.Separator) + "./site")
	want := `{"image":"","name":"","ports":[{"host":8080,"container":80,"protocol":"tcp"},{"host":53,"container":53,"protocol":"udp"},{"container":80,"protocol":"tcp"},{"container":81,"protocol":"tcp"},{"host":82,"container":82,"protocol":"tcp"},{"host":83,"container":83,"protocol":"tcp","open":true}],` +
		`"env":{"A":"b=c","EMPTY":"","FROM_SHELL":"yes"},"mounts":[{"volume":"data","target":"/data"},{"folder":` + string(site) + `,"target":"/site","read_only":true},{"folder":"/srv/x/../y","target":"/y"}],"memory":1610612736,"cpus":0.5,"restart":"","temporary":false,"command":null,"network":""}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	for _, bad := range [][5]string{{"x"}, {"8080:80:"}, {"0:80"}, {"192.0.2.1:80:80"}, {"80-90:80-90"}, {"", "data"}, {"", "/data"}, {"", "a:/b:z"}, {"", "a:/b:ro:x"}, {"", "", "=x"}, {"", "", "NOT_IN_SHELL_X"},
		{"", "", "", "lots"}, {"", "", "", "-1m"}, {"", "", "", "", "many"}, {"", "", "", "", "-1"}} {
		var q docker.RunRequest
		list := func(s string) []string {
			if s == "" {
				return nil
			}
			return []string{s}
		}
		if err := fillRun(&q, list(bad[0]), list(bad[1]), list(bad[2]), bad[3], bad[4]); err == nil {
			t.Errorf("%q was taken as %+v", bad, q)
		}
	}
}
