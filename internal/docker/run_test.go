package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
)

const runPath = "/v1/docker/run"

func jsonOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// ends waits for a run's end.
func (g *ctlRig) ends(id string) Run {
	g.t.Helper()
	r := g.until(id, func(r Run) bool { return r.Ended != nil })
	g.wg.Wait() // the timeline is written right after that
	return r
}

func (g *ctlRig) until(id string, ok func(Run) bool) Run {
	g.t.Helper()
	for range 1000 {
		var r Run
		g.ask(g.page, "GET", "/v1/docker/runs/"+id, "", 200, &r)
		if ok(r) {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	g.t.Fatal("the run does not get there")
	return Run{}
}

// openPort is one that nothing uses.
func openPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestRun(t *testing.T) {
	g := newCtlRig(t)
	port := openPort(t)
	site := filepath.Join(g.Home, "project", "site")
	var r Run
	g.ask(g.cli, "POST", runPath, jsonOf(RunRequest{Image: "app:1", Name: "new", Ports: []Port{{Host: port, Container: 80}, {Host: port, Container: 53, Protocol: "udp", Open: true}},
		Env: map[string]string{"B": "2", "A": "hunter2"}, Mounts: []RunMount{{Folder: site + "/../site", Target: "/site/", ReadOnly: true}, {Volume: "data", Target: "/data"}},
		Memory: 64 << 20, CPUs: 0.5, Restart: "on-failure:3", Temporary: true, Command: []string{"serve", "--all"}, Network: "shop"}), 202, &r)
	if r.State == "" || r.Pull != nil || r.Cancellable {
		t.Errorf("%+v", r)
	}
	r = g.ends(r.ID)
	if r.State != RunRunning || r.Error != "" || r.Name != "new" || r.Container != madeID || len(r.Ports) != 2 {
		t.Errorf("%+v", r)
	}
	same(t, "asked", g.docker.took(), []string{"POST /containers/create?name=new", "POST /containers/" + madeID + "/start"})
	want := fmt.Sprintf(`{"Image":"app:1","Cmd":["serve","--all"],"Env":["A=hunter2","B=2"],"Labels":{"ferrybox.run":"1","ferrybox.temporary":"1"},"ExposedPorts":{"53/udp":{},"80/tcp":{}},`+
		`"HostConfig":{"PortBindings":{"53/udp":[{"HostIp":"0.0.0.0","HostPort":"%d"}],"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"%d"}]},`+
		`"Mounts":[{"Type":"bind","Source":%q,"Target":"/site","ReadOnly":true},{"Type":"volume","Source":"data","Target":"/data","ReadOnly":false}],`+
		`"Memory":67108864,"NanoCpus":500000000,"RestartPolicy":{"Name":"on-failure","MaximumRetryCount":3},"NetworkMode":"shop"}}`, port, port, site)
	same(t, "body", string(g.docker.body["POST /containers/create"]), want)
	same(t, "timeline", g.history.Take(), []string{"docker ok new: Ran a new container from the command line (app:1)"})
	if strings.Contains(g.log.String(), "hunter2") {
		t.Error("a variable is in the log")
	}
	if it := g.Activity()[0]; it.State != activity.Done || it.Link != "/docker/containers/new" {
		t.Errorf("%+v", it)
	}
}

func TestRunRefuses(t *testing.T) {
	g := newCtlRig(t)
	g.unlocked = true
	in := func(p string) string { return filepath.Join(g.Home, p) }
	link := func(name, to string) string {
		if err := os.Symlink(to, in(name)); err != nil {
			t.Fatal(err)
		}
		return in(name)
	}
	sock := g.cl.Socket()
	folders := []string{
		"/", "//", "/..", g.Home, g.Home + "/", g.Home + "/project/..", filepath.Dir(g.Home),
		in(".ssh"), in(".ssh/keys"), in("project/../.ssh"), in("Library"), in("Library/Mail"), in("box"),
		sock, filepath.Dir(sock),
		"/etc", "/usr", "/dev", "/var",
		link("root", "/"), link("home", g.Home), link("keys", in(".ssh")), link("deeper", in("keys")), link("sock", sock), link("sockdir", filepath.Dir(sock)),
		in("project/site") + "/../../.ssh",
	}
	// Up from where the link leads is not up from the link.
	link("project/out", in("Library/Mail"))
	folders = append(folders, in("project/out")+"/..")
	if runtime.GOOS == "darwin" {
		folders = append(folders, in(".SSH"), in("library/mail"), strings.ToUpper(g.Home), "/System/Volumes/Data", "/System/Volumes/Data"+in(".ssh"), "/ETC", "/private/var")
	}
	// Places that are symlinks themselves: what they lead to is as secret.
	if err := os.Mkdir(in("dotfiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(in("dotfiles/aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	link(".aws", in("dotfiles/aws"))
	folders = append(folders, in("dotfiles"), in("dotfiles/aws"), in(".aws"))
	for _, d := range folders {
		body := jsonOf(RunRequest{Image: "app:1", Mounts: []RunMount{{Folder: d, Target: "/x", ReadOnly: true}}})
		g.refused(g.cli, "POST", runPath, body, 403, "refused")
		g.refused(g.page, "POST", runPath, body, 403, "refused")
	}
	os.WriteFile(in("project/file"), nil, 0o600)
	for _, d := range []string{in("nothing"), in("project/file"), "/no/such"} {
		g.refused(g.cli, "POST", runPath, jsonOf(RunRequest{Image: "app:1", Mounts: []RunMount{{Folder: d, Target: "/x"}}}), 400, "no_folder")
	}

	for body, want := range map[string]string{
		`{"image":"app:1","privileged":true}`:                              "refused",
		`{"image":"app:1","Privileged":false}`:                             "refused",
		`{"image":"app:1","pid":"host"}`:                                   "refused",
		`{"image":"app:1","network":"host"}`:                               "refused",
		`{"image":"app:1","network":"HOST"}`:                               "refused",
		`{"image":"app:1","network":"feedface0123"}`:                       "refused", // the host's, by its ID
		`{"image":"app:1","network":"container:web"}`:                      "bad_request",
		`{"image":"app:1","network":"nope"}`:                               "no_network",
		`{"image":"app:1","entrypoint":"sh"}`:                              "bad_request",
		`{"image":"app:1","ports":[{"container":80,"host_ip":"0.0.0.0"}]}`: "bad_request",
		`{"image":"app:1"} {"x":1}`:                                        "bad_request",
		`{}`:                                                               "bad_request",
		`{"image":"../../containers/x"}`:                                   "bad_request",
		`{"image":"app:1?x=y"}`:                                            "bad_request",
		`{"image":"app:1","name":"a/b"}`:                                   "bad_request",
		`{"image":"app:1","name":"web"}`:                                   "name_taken",
		`{"image":"app:1","memory":1}`:                                     "bad_request",
		`{"image":"app:1","cpus":9}`:                                       "bad_request",
		`{"image":"app:1","restart":"maybe"}`:                              "bad_request",
		`{"image":"app:1","env":{"A=B":"c"}}`:                              "bad_request",
		`{"image":"app:1","ports":[{"container":0}]}`:                      "bad_request",
		`{"image":"app:1","ports":[{"container":80,"protocol":"sctp"}]}`:   "bad_request",
		`{"image":"app:1","ports":[{"host":9000,"container":80},{"host":9000,"container":81}]}`:         "bad_request",
		`{"image":"app:1","mounts":[{"volume":"/etc","target":"/x"}]}`:                                  "bad_request",
		`{"image":"app:1","mounts":[{"volume":"../x","target":"/x"}]}`:                                  "bad_request",
		`{"image":"app:1","mounts":[{"folder":"project","target":"/x"}]}`:                               "bad_request",
		`{"image":"app:1","mounts":[{"volume":"a1","folder":"/x","target":"/x"}]}`:                      "bad_request",
		`{"image":"app:1","mounts":[{"volume":"data","target":"x"}]}`:                                   "bad_request",
		`{"image":"app:1","mounts":[{"volume":"data","target":"/x/.."}]}`:                               "bad_request",
		`{"image":"app:1","mounts":[{"volume":"data","target":"/x"},{"volume":"more","target":"/x/"}]}`: "bad_request",
	} {
		code := map[string]int{"refused": 403, "name_taken": 409}[want]
		if code == 0 {
			code = 400
		}
		g.refused(g.cli, "POST", runPath, body, code, want)
	}
	same(t, "asked", g.docker.took(), []string{})
}

func TestRunLocked(t *testing.T) {
	g := newCtlRig(t)
	port := openPort(t)
	folder := jsonOf(RunRequest{Image: "app:1", Mounts: []RunMount{{Folder: filepath.Join(g.Home, "project"), Target: "/x"}}})
	for _, body := range []string{folder,
		jsonOf(RunRequest{Image: "app:1", Ports: []Port{{Host: port, Container: 80, Open: true}}}),
		// A locked page does not learn what is on this computer.
		jsonOf(RunRequest{Image: "app:1", Mounts: []RunMount{{Folder: "/no/such", Target: "/x"}}})} {
		g.refused(g.page, "POST", runPath, body, 423, "locked")
	}
	// A volume that is a folder in disguise is one.
	for name, device := range map[string]string{"fine": filepath.Join(g.Home, "project"), "keys": filepath.Join(g.Home, ".ssh")} {
		g.docker.over["GET /volumes/"+name] = func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"Options":{"type":"none","o":"bind","device":%q}}`, device)
		}
	}
	body := func(v string) string {
		return jsonOf(RunRequest{Image: "app:1", Mounts: []RunMount{{Volume: v, Target: "/x"}}})
	}
	g.refused(g.page, "POST", runPath, body("fine"), 423, "locked")
	g.refused(g.cli, "POST", runPath, body("keys"), 403, "refused")
	same(t, "asked", g.docker.took(), []string{})

	g.unlocked = true
	var r Run
	g.ask(g.page, "POST", runPath, folder, 202, &r)
	g.ends(r.ID)
	g.unlocked = false
	delete(g.docker.box, madeID)
	g.ask(g.page, "POST", runPath, jsonOf(RunRequest{Image: "app:1", Ports: []Port{{Host: port, Container: 80}}}), 202, &r)
	if r := g.ends(r.ID); r.Name != "happy_ferry" {
		t.Errorf("%+v", r)
	}
	g.Unlocked = nil
	g.refused(g.page, "POST", runPath, folder, 423, "locked")
}

func TestRunPorts(t *testing.T) {
	g := newCtlRig(t)
	ask := func(p Port) string { return jsonOf(RunRequest{Image: "app:1", Ports: []Port{p}}) }
	no := g.refused(g.page, "POST", runPath, ask(Port{Host: 18080, Container: 80}), 409, "port_taken")
	if no.Port != 18080 || no.FreePort <= 18080 || !strings.Contains(no.Error, "used by the container web. "+strconv.Itoa(no.FreePort)+" is free") {
		t.Errorf("%+v", no)
	}
	for _, addr := range []string{"127.0.0.1:0", "0.0.0.0:0", "[::1]:0"} {
		if addr == "0.0.0.0:0" && runtime.GOOS == "darwin" && os.Getenv("CI") == "" {
			continue // the firewall would ask whoever sits here
		}
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Log(err) // no IPv6
			continue
		}
		port := l.Addr().(*net.TCPAddr).Port
		no := g.refused(g.page, "POST", runPath, ask(Port{Host: port, Container: 80}), 409, "port_taken")
		if !strings.Contains(no.Error, "another program") || no.FreePort == port {
			t.Errorf("%s: %+v", addr, no)
		}
		l.Close()
	}
	u, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	g.refused(g.page, "POST", runPath, ask(Port{Host: u.LocalAddr().(*net.UDPAddr).Port, Container: 53, Protocol: "udp"}), 409, "port_taken")

	var r Run
	g.ask(g.page, "POST", runPath, ask(Port{Container: 80}), 202, &r)
	if r.Ports[0].Host < 8080 {
		t.Errorf("%+v", r.Ports)
	}
	g.ends(r.ID)
}

// pulls makes the fake download with what script writes.
func (g *ctlRig) pulls(script func(say func(string), r *http.Request)) {
	g.docker.over["POST /images/create"] = func(w http.ResponseWriter, r *http.Request) {
		script(func(line string) {
			io.WriteString(w, line+"\r\n")
			w.(http.Flusher).Flush()
		}, r)
	}
}

func TestRunPull(t *testing.T) {
	g := newCtlRig(t)
	step := make(chan struct{})
	g.pulls(func(say func(string), _ *http.Request) {
		for _, l := range []string{
			`{"status":"Pulling from library/db","id":"17"}`,
			`{"status":"Pulling fs layer","progressDetail":{},"id":"a"}`,
			`{"status":"Already exists","progressDetail":{},"id":"c"}`,
			`{"status":"Downloading","progressDetail":{"current":30,"total":100},"id":"a"}`,
			`{"status":"Downloading","progressDetail":{"current":10,"total":50},"id":"b"}`,
		} {
			say(l)
		}
		<-step
		for _, l := range []string{
			`{"status":"Download complete","progressDetail":{},"id":"a"}`,
			`{"status":"Extracting","progressDetail":{"current":1,"total":100},"id":"a"}`,
			`{"status":"Pull complete","progressDetail":{},"id":"a"}`,
			`{"status":"Pull complete","progressDetail":{},"id":"b"}`,
			`{"status":"Digest: sha256:0"}`,
		} {
			say(l)
		}
		g.docker.mu.Lock()
		g.docker.have["db:17"] = true
		g.docker.mu.Unlock()
	})
	var r Run
	g.ask(g.page, "POST", runPath, `{"image":"db:17","name":"db"}`, 202, &r)
	if r.State != RunPulling || !r.Cancellable {
		t.Errorf("%+v", r)
	}
	r = g.until(r.ID, func(r Run) bool { return r.Pull.Total == 150 })
	same(t, "progress", fmt.Sprint(*r.Pull), "{40 150 1 3}")
	it := g.Activity()[0]
	same(t, "activity", []string{it.ID, string(it.State), it.Title, it.Detail, strings.Join(it.Actions, ",")},
		[]string{"docker-run:" + r.ID, "running", "Run db:17", "Downloading, 40 B of 150 B", "cancel"})
	same(t, "busy", selfupdate.ActivityBusy(g.Control).Busy(), []string{"Run db:17"})
	close(step)
	r = g.ends(r.ID)
	if r.State != RunRunning || *r.Pull != (Pull{150, 150, 3, 3}) {
		t.Errorf("%+v %+v", r, r.Pull)
	}
	same(t, "asked", g.docker.took()[0], "POST /images/create?fromImage=db&tag=17")
	if b := selfupdate.ActivityBusy(g.Control).Busy(); len(b) != 0 {
		t.Errorf("busy: %q", b)
	}
	g.refused(g.page, "POST", "/v1/docker/runs/"+r.ID+"/cancel", "", 409, "too_late")
}

func TestRunPullFails(t *testing.T) {
	for said, code := range map[string]string{
		"pull access denied for db, repository does not exist or may require 'docker login'": "image_login",
		"Head \"https://r.example/v2/\": unauthorized: authentication required":              "image_login",
		"manifest for db:17 not found: manifest unknown":                                     "image_unknown",
		"no matching manifest for linux/arm64/v8 in the manifest list entries":               "image_arch",
		"toomanyrequests: You have reached your pull rate limit":                             "image_rate",
		"dial tcp: lookup r.example: no such host":                                           "image_offline",
		"no space left on device":                                                            "docker",
	} {
		g := newCtlRig(t)
		// Docker answered 200 before it knew.
		g.pulls(func(say func(string), _ *http.Request) {
			say(`{"status":"Pulling fs layer","id":"a"}`)
			say(fmt.Sprintf(`{"errorDetail":{"message":%q},"error":%q}`, said, said))
		})
		var r Run
		g.ask(g.page, "POST", runPath, `{"image":"db:17","name":"db"}`, 202, &r)
		if r = g.ends(r.ID); r.State != RunFailed || r.Code != code || r.Error == "" {
			t.Errorf("%s: %+v", said, r)
		}
		same(t, "asked", g.docker.took(), []string{"POST /images/create?fromImage=db&tag=17"})
		same(t, "timeline", g.history.Take(), []string{"docker failed db: Could not run a new container from the dashboard (db:17)"})
		if it := g.Activity()[0]; it.State != activity.Failed || it.Detail != r.Error {
			t.Errorf("%+v", it)
		}
	}
	// The stream just ends.
	g := newCtlRig(t)
	g.pulls(func(say func(string), _ *http.Request) { say(`{"status":"Pulling fs layer","id":"a"}`) })
	var r Run
	g.ask(g.page, "POST", runPath, `{"image":"db"}`, 202, &r)
	if r = g.ends(r.ID); r.State != RunFailed || !strings.Contains(r.Error, "not there") {
		t.Errorf("%+v", r)
	}
	same(t, "a tag, or Docker takes all", g.docker.took(), []string{"POST /images/create?fromImage=db&tag=latest"})
}

func TestRunCancel(t *testing.T) {
	g := newCtlRig(t)
	gone := make(chan struct{}, 9)
	g.pulls(func(say func(string), r *http.Request) {
		say(`{"status":"Pulling fs layer","id":"a"}`)
		<-r.Context().Done()
		gone <- struct{}{}
	})
	var r Run
	g.ask(g.page, "POST", runPath, `{"image":"db:17"}`, 202, &r)
	g.until(r.ID, func(r Run) bool { return r.Pull.Layers == 1 })
	if err := g.Act(context.Background(), "docker-run:"+r.ID, activity.Cancel); err != nil {
		t.Error(err)
	}
	if r = g.ends(r.ID); r.State != RunCancelled || r.Error != "" {
		t.Errorf("%+v", r)
	}
	<-gone
	if g.docker.box[madeID] != nil {
		t.Error("a container was made")
	}
	same(t, "timeline", g.history.Take(), []string{"docker ok db:17: Cancelled a new container from the dashboard"})

	// No more than a few at once; and ferrybox stopping ends them.
	for range maxRuns {
		g.ask(g.page, "POST", runPath, `{"image":"db:17"}`, 202, &r)
	}
	g.refused(g.page, "POST", runPath, `{"image":"db:17"}`, 429, "too_many")
	if err := g.stop(context.Background()); err != nil {
		t.Error(err)
	}
	if r = g.ends(r.ID); r.State != RunFailed || r.Code != "stopping" {
		t.Errorf("%+v", r)
	}
	g.refused(g.page, "POST", runPath, `{"image":"app:1"}`, 503, "stopping")
}

// What was fine before a long download may not be after it.
func TestRunChecksAgain(t *testing.T) {
	g := newCtlRig(t)
	dir := filepath.Join(g.Home, "project", "site")
	g.pulls(func(func(string), *http.Request) {
		os.Remove(dir)
		os.Symlink(filepath.Join(g.Home, ".ssh"), dir)
		g.docker.mu.Lock()
		g.docker.have["db:17"] = true
		g.docker.mu.Unlock()
	})
	var r Run
	g.ask(g.cli, "POST", runPath, jsonOf(RunRequest{Image: "db:17", Mounts: []RunMount{{Folder: dir, Target: "/x"}}}), 202, &r)
	if r = g.ends(r.ID); r.State != RunFailed || r.Code != "refused" || g.docker.box[madeID] != nil {
		t.Errorf("%+v", r)
	}
}

func TestRunEndsAtOnce(t *testing.T) {
	for _, tt := range []struct {
		status         string
		exit, restarts int
		error          string
		state          activity.State
	}{
		{"exited", 0, 0, "", activity.Done},
		{"exited", 7, 0, "It ended at once, with exit code 7.", activity.Failed},
		{"restarting", 7, 2, "It ended at once, with exit code 7. Docker starts it again and again.", activity.Failed},
		{"running", 0, 2, "It ended at once, and Docker started it again.", activity.Failed},
	} {
		g := newCtlRig(t)
		g.docker.over["POST /containers/"+madeID+"/start"] = func(w http.ResponseWriter, _ *http.Request) {
			b := g.docker.box[madeID]
			b.status, b.exit, b.restarts, b.started = tt.status, tt.exit, tt.restarts, "2026-12-26T11:00:00Z"
			b.log = logFrame(2, at+"no hunter2 here\n")
			w.WriteHeader(204)
		}
		var r Run
		g.ask(g.page, "POST", runPath, `{"image":"app:1","name":"new"}`, 202, &r)
		r = g.ends(r.ID)
		if r.State != RunEnded || r.Error != tt.error || len(r.Log) != 1 || r.Log[0].Text != "no [hidden] here" || r.Container == "" {
			t.Errorf("%+v", r)
		}
		if tt.status != "running" && (r.Exit == nil || *r.Exit != tt.exit) {
			t.Errorf("exit %v", r.Exit)
		}
		if it := g.Activity()[0]; it.State != tt.state {
			t.Errorf("%+v", it)
		}
		// It ran, so it stays.
		if slices.ContainsFunc(g.docker.took(), func(s string) bool { return strings.HasPrefix(s, "DELETE") }) {
			t.Error("it was removed")
		}
	}
}

func TestRunDoesNotStart(t *testing.T) {
	for _, ran := range []bool{false, true} {
		g := newCtlRig(t)
		g.docker.over["POST /containers/"+madeID+"/start"] = func(w http.ResponseWriter, _ *http.Request) {
			if ran {
				g.docker.box[madeID].started = "2026-12-26T11:00:00Z"
			}
			dockerNo(w, 500, "Bind for 127.0.0.1:80 failed: port is already allocated")
		}
		var r Run
		g.ask(g.page, "POST", runPath, `{"image":"app:1","name":"new"}`, 202, &r)
		if r = g.ends(r.ID); r.State != RunFailed || r.Code != "port_taken" || (r.Container != "") != ran {
			t.Errorf("%+v", r)
		}
		want := []string{"POST /containers/create?name=new", "POST /containers/" + madeID + "/start", "DELETE /containers/" + madeID + "?force=0&v=1"}
		if ran {
			want = want[:2]
		}
		same(t, "asked", g.docker.took(), want)
	}
}

func TestExplainRun(t *testing.T) {
	q := &runPlan{RunRequest: RunRequest{Name: "new", Command: []string{"/no/such"}}}
	for said, code := range map[*APIError]string{
		{400, `OCI runtime create failed: exec: "/no/such": stat /no/such: no such file or directory`}: "no_command",
		{409, `Conflict. The container name "/new" is already in use`}:                                 "name_taken",
		{400, `invalid mount config for type "bind": bind source path does not exist: /x`}:             "folder_unseen",
		{500, "ports are not available"}:                                                               "port_taken",
	} {
		if e, ok := (&Control{}).explainRun(said, q).(*ctlError); !ok || e.Code != code {
			t.Errorf("%s: %v", said.Message, e)
		}
	}
}

func TestSplitImage(t *testing.T) {
	digest := "sha256:" + strings.Repeat("0a", 32)
	for in, want := range map[string][2]string{
		"db":                            {"db", "latest"},
		"db:17":                         {"db", "17"},
		"localhost:5000/db":             {"localhost:5000/db", "latest"},
		"ghcr.io/some/app:1.2-x":        {"ghcr.io/some/app", "1.2-x"},
		"db@" + digest:                  {"db", digest},
		"r.example:443/a/b:1@" + digest: {"r.example:443/a/b", digest},
	} {
		if !imageRef.MatchString(in) {
			t.Errorf("%s is not taken", in)
		}
		if a, b := splitImage(in); a != want[0] || b != want[1] {
			t.Errorf("%s: %s %s", in, a, b)
		}
	}
	for _, bad := range []string{"", "-x", "a b", "a//b", "a/../b", "/a", "a?b", "a#b", "a%2f", "a:b:c/d", "a@sha256:12"} {
		if imageRef.MatchString(bad) {
			t.Errorf("%q is taken", bad)
		}
	}
}
