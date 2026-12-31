package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
)

// A path of the file is one of the server, or it is refused: docker compose
// itself would make it one of this computer.
func TestComposeOnServer(t *testing.T) {
	g := newComposeRig(t, "harbor")
	g.needProgram()
	g.unlocked = true
	file := func(mount string) ComposeRequest {
		return ComposeRequest{Name: "notes", File: "services:\n  pad:\n    image: app:1\n    volumes: [\"" + mount + "\"]\n", Env: "WHERE=/srv/notes\nNEAR=./notes\n", Files: []ComposeTextFile{{Name: "a.conf"}}}
	}
	for mount, want := range map[string]string{
		"/srv/notes/data:/d": "", "${WHERE}/data:/d": "",
		"./site:/site": "/srv/notes/site", "../up:/up": "/srv/notes/up", "~/h:/h": "/srv/notes/h", ".:/all": "/srv/notes", "${NEAR}/x:/x": "/srv/notes/notes/x",
		"./a.conf:/a.conf": "/srv/notes/a.conf", "./compose.yaml:/x": "/srv/notes/compose.yaml",
		"/etc:/etc": "a folder of the system", "/:/disk": "the whole disk", "/home/ana/.ssh:/k": ".ssh", "/var/run/docker.sock:/s": "Docker's socket",
	} {
		p := g.check(g.page, file(mount))
		b, _ := json.Marshal(append(p.Refused, ComposeProblem{Text: fmt.Sprint(p.Missing)}))
		if want == "" {
			if !p.OK || p.Services[0].Mounts[0].Source != "/srv/notes/data" || !strings.Contains(textsOf(p.Warnings), "/srv/notes/data on harbor") {
				t.Errorf("%s: %+v", mount, p)
			}
			continue
		}
		if p.OK || len(p.Refused)+len(p.Missing) != 1 || !strings.Contains(string(b), want) || !strings.Contains(string(b), "harbor") {
			t.Errorf("%s: %s, want %q", mount, b, want)
		}
		if strings.Contains(string(b), g.x.root()) || len(p.Missing) > 0 && p.Missing[0].CanAdd {
			t.Errorf("%s: %s", mount, b)
		}
	}
	// The server's own folder is a matter of the password, too.
	g.unlocked = false
	if p := g.check(g.page, file("/srv/notes/data:/d")); p.OK || !p.Locked {
		t.Errorf("%+v", p)
	}
	g.refused(g.page, "POST", "/v1/docker/compose/up", jsonOf(file("/srv/notes/data:/d")), 423, "locked")
	g.unlocked = true
	// Files of configs, and volumes that are folders.
	q := file("data:/d")
	q.File += "    configs: [c, d]\nvolumes: {data: {driver_opts: {type: none, o: bind, device: ./here}}}\nconfigs: {c: {file: ./a.conf}, d: {file: /srv/notes/d.conf}}\n"
	p := g.check(g.page, q)
	if len(p.Missing) != 1 || p.Missing[0].Path != "a.conf" || p.Missing[0].For != "file" || len(p.Refused) != 1 || !strings.Contains(p.Refused[0].Text, "whole path") {
		t.Errorf("%+v", p)
	}
	q.File = strings.NewReplacer("./here", "/srv/notes/vol", "./a.conf", "/srv/notes/a.conf").Replace(q.File)
	if p := g.check(g.page, q); !p.OK || !strings.Contains(textsOf(p.Warnings), "the folder /srv/notes/vol on harbor") {
		t.Errorf("%+v", p)
	}
	// env_file is read here, by docker compose.
	q = file("data:/d")
	q.File += "    env_file: /srv/notes/pad.env\nvolumes: {data: {}}\n"
	if p := g.check(g.page, q); len(p.Refused) != 1 || !strings.Contains(p.Refused[0].Text, "is read here") {
		t.Errorf("%+v", p)
	}
	// Ports are the server's: what another program there has is not known.
	q = file("data:/d")
	q.File += "    ports: [\"8080:80\"]\nvolumes: {data: {}}\n"
	g.docker.over["GET /containers/json"] = func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"Id":"1","Names":["/front"],"Ports":[{"PublicPort":8080,"Type":"tcp"}]}]`)
	}
	if p := g.check(g.page, q); len(p.Refused) != 1 || p.Refused[0].Text != "Port 8080 of harbor is used by the container front." || p.Refused[0].FreePort != 0 {
		t.Errorf("%+v", p)
	}
}

// A project that ferrybox did not start is only shown: its file can take the
// versions of its images from what only its own script sets.
func TestComposeForeign(t *testing.T) {
	for _, server := range []string{"", "harbor"} {
		for name, folder := range map[string]string{"a folder": "/home/ana/shop", "no label": "", "the same folder on another computer": "home"} {
			t.Run(server+" "+name, func(t *testing.T) {
				f := fakeComposeOn(t, server)
				g := f.g
				if folder == "home" {
					folder = g.x.home("shop")
				}
				f.folder = &folder
				f.set([3]string{"web", "running", "Up 2 days"}, [3]string{"job", "exited", "Exited (0) 2 days ago"})
				g.unlocked = true
				for _, h := range []http.Handler{g.page, g.cli} {
					for _, q := range []ComposeRequest{{File: "services: {}"}, {Name: "shop", File: "services: {}"}} {
						p := g.check(h, q)
						if p.OK || p.Confirm != "" || len(p.Refused) != 1 || p.Refused[0].Code != "name_taken" || !strings.Contains(p.Refused[0].Text, "made elsewhere") {
							t.Errorf("%+v", p)
						}
						g.refused(h, "POST", "/v1/docker/compose/up", jsonOf(q), 422, "not_ok")
						q.Edit, q.Name = true, "shop"
						g.refused(h, "POST", "/v1/docker/compose/check", jsonOf(q), 404, "not_found")
						g.refused(h, "POST", "/v1/docker/compose/up", jsonOf(q), 404, "not_found")
					}
					at := "/v1/docker/compose/projects/shop"
					g.refused(h, "GET", at, "", 404, "not_found")
					g.refused(h, "POST", at+"/update", "", 404, "not_found")
					g.refused(h, "POST", at+"/start", "", 404, "not_found")
					g.refused(h, "DELETE", at, "", 404, "not_found")
				}
				var list ComposeList
				g.ask(g.page, "GET", "/v1/docker/compose", "", 200, &list)
				if len(list.Projects) != 0 || len(list.Others) != 1 || list.Others[0].Name != "shop" || list.Others[0].Folder != folder {
					t.Errorf("%+v", list)
				}
				f.untouched()
			})
		}
	}
}

// untouched: nothing was started, and nothing in Docker changed.
func (f *composeFake) untouched() {
	f.g.t.Helper()
	if did := f.g.docker.took(); len(did) != 0 {
		f.g.t.Errorf("Docker was asked for %q", did)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.ran {
		if !strings.Contains(r, "config") && !strings.Contains(r, " pull") {
			f.g.t.Errorf("docker compose %s", r)
		}
	}
	f.ran = nil
}

// The same when ferrybox has a file of that name, or it came in between.
func TestComposeForeignLater(t *testing.T) {
	f := fakeCompose(t)
	g := f.g
	there := "/home/ana/shop"
	f.pull = func(context.Context, func(string)) error {
		f.mu.Lock()
		f.folder = &there
		f.mu.Unlock()
		f.set([3]string{"web", "running", "Up 1 second"})
		return nil
	}
	j := f.end(f.begin().ID)
	if j.State != ComposeFailed || j.Code != "name_taken" || g.x.has("shop") {
		t.Errorf("%+v", j)
	}
	f.untouched()

	f.set()
	f.folder = nil
	f.pull = func(context.Context, func(string)) error { return nil }
	f.up = func(context.Context) error {
		f.set([3]string{"job", "exited", "Exited (0) 1 second ago"}, [3]string{"web", "running", "Up 1 second"})
		return nil
	}
	if j := f.end(f.begin().ID); j.State != ComposeRunning {
		t.Fatalf("%+v", j)
	}
	f.ran = nil
	g.docker.took()
	f.folder = &there
	at := "/v1/docker/compose/projects/shop"
	for _, what := range []string{"/update", "/start"} {
		if no := g.refused(g.cli, "POST", at+what, "", 422, "not_ok"); !strings.Contains(no.Error, "made elsewhere, in /home/ana/shop") {
			t.Errorf("%+v", no)
		}
	}
	q := ComposeRequest{Name: "shop", File: "services: {}", Edit: true}
	if p := g.check(g.page, q); p.OK || p.Refused[0].Code != "name_taken" {
		t.Errorf("%+v", p)
	}
	g.refused(g.page, "POST", "/v1/docker/compose/up", jsonOf(q), 422, "not_ok")
	var list ComposeList
	g.ask(g.page, "GET", "/v1/docker/compose", "", 200, &list)
	if len(list.Projects) != 1 || list.Projects[0].Containers != 0 || len(list.Others) != 1 {
		t.Errorf("%+v", list)
	}
	// Removing it takes the file here, and none of those containers.
	var ask ConfirmComposeRemove
	g.ask(g.page, "DELETE", at, "", 409, &ask)
	if len(ask.Containers) != 0 {
		t.Errorf("%+v", ask)
	}
	g.ask(g.page, "DELETE", at+"?confirm="+ask.Confirm, "", 202, &j)
	if j = f.end(j.ID); j.State != ComposeRemoved || g.x.has("shop") {
		t.Errorf("%+v", j)
	}
	f.untouched()
}

func (f *composeFake) silent(gone bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gone = gone
}

// A connection that breaks in the middle: what is not known is not told as
// done.
func TestComposeLost(t *testing.T) {
	old := lostWait
	lostWait = 60 * time.Millisecond
	t.Cleanup(func() { lostWait = old })
	works := [][3]string{{"job", "exited", "Exited (0) 1 second ago"}, {"web", "running", "Up 1 second"}}
	for what, up := range map[string]func(f *composeFake) error{
		"while it starts": func(f *composeFake) error {
			return &composeError{said: "error during connect: EOF"}
		},
		"right after": func(f *composeFake) error { f.set(works...); return nil },
	} {
		f := fakeComposeOn(t, "harbor")
		f.pull = func(context.Context, func(string)) error { return nil }
		f.up = func(context.Context) error {
			err := up(f)
			f.silent(true)
			return err
		}
		j := f.end(f.begin().ID)
		if j.State != ComposeUnknown || j.Code != "unknown" || !strings.HasPrefix(j.Error, "The connection to Docker on harbor broke ") || j.Waits != "" || !f.g.x.has("shop") {
			t.Errorf("%s: %+v", what, j)
		}
		for _, s := range j.Services {
			if s.State != SvcUnknown {
				t.Errorf("%s: %+v", what, s)
			}
		}
		if it := f.g.x.Activity()[0]; it.State != activity.Failed || it.Detail != j.Error {
			t.Errorf("%s: %+v", what, it)
		}
		if h := f.g.history.Take(); len(h) != 1 || h[0] != "docker failed shop: Docker stopped answering while starting the project from the dashboard" {
			t.Errorf("%s: %q", what, h)
		}
	}

	// Broken before anything was started: then nothing was.
	f := fakeComposeOn(t, "harbor")
	f.pull = func(context.Context, func(string)) error {
		f.silent(true)
		return &composeError{said: "Cannot connect to the Docker daemon at unix:///x/1.sock. Is the docker daemon running?"}
	}
	if j := f.end(f.begin().ID); j.State != ComposeFailed || j.Error != "The connection to Docker on harbor broke." || f.g.x.has("shop") {
		t.Errorf("%+v", j)
	}

	// It comes back in time, and the job goes on.
	lostWait = 20 * time.Second
	f = fakeComposeOn(t, "harbor")
	f.pull = func(context.Context, func(string)) error { return nil }
	f.up = func(context.Context) error { f.set(works...); f.silent(true); return nil }
	id := f.begin().ID
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if j, _ := f.g.x.job(id); j.Waits == "The connection to Docker on harbor broke. ferrybox tries again." && j.State == ComposeWatching {
			break
		}
		if time.Now().After(end) {
			t.Fatal("it does not say that it waits")
		}
	}
	f.silent(false)
	if j := f.end(id); j.State != ComposeRunning || j.Waits != "" || len(j.Made.Containers) != 2 {
		t.Errorf("%+v", j)
	}

	// A removal: half of it may be gone, so the file stays.
	lostWait = 60 * time.Millisecond
	at := "/v1/docker/compose/projects/shop"
	remove := func() ComposeJob {
		var ask ConfirmComposeRemove
		var j ComposeJob
		f.g.ask(f.g.page, "DELETE", at, "", 409, &ask)
		f.g.ask(f.g.page, "DELETE", at+"?confirm="+ask.Confirm, "", 202, &j)
		return f.end(j.ID)
	}
	first := strings.Repeat("1", 64)
	f.g.docker.over["GET /containers/"+first+"/json"] = func(http.ResponseWriter, *http.Request) {
		f.silent(true)
		panic(http.ErrAbortHandler)
	}
	if j := remove(); j.State != ComposeUnknown || !strings.Contains(j.Error, "Remove it once more") || !f.g.x.has("shop") {
		t.Errorf("%+v", j)
	}
	f.silent(false)
	delete(f.g.docker.over, "GET /containers/"+first+"/json")
	if j := remove(); j.State != ComposeRemoved || f.g.x.has("shop") {
		t.Errorf("%+v", j)
	}
}

// No value of the .env file is in the log, the activity or the timeline.
func TestComposeTellsNoValue(t *testing.T) {
	f := fakeCompose(t)
	f.env = "DB_PASSWORD=sesame-7\nTAG=9.4-blue\nPORT=81\nLONG=\"one \\\"two\\\"\"\n"
	f.pull = func(context.Context, func(string)) error { return nil }
	f.up = func(context.Context) error {
		f.set([3]string{"web", "created", "Created"})
		return &composeError{said: `Error response from daemon: invalid reference app:9.4-blue with "sesame-7" and "one \"two\"" on 81, not 8181`}
	}
	j := f.end(f.begin().ID)
	if j.State != ComposeTrouble || strings.Contains(j.Error, "sesame") || !strings.Contains(j.Error, "app:9.4-blue") || !strings.Contains(j.Error, "8181") {
		t.Errorf("%+v", j)
	}
	f.g.mu.Lock()
	all := f.g.log.String()
	f.g.mu.Unlock()
	it, _ := json.Marshal(f.g.x.Activity())
	all += string(it) + strings.Join(f.g.history.Take(), "\n")
	for _, v := range []string{"sesame-7", "9.4-blue", "two", " 81,"} {
		if strings.Contains(all, v) {
			t.Errorf("%s is told:\n%s", v, all)
		}
	}
	if !strings.Contains(all, "not 8181") {
		t.Errorf("too much is gone:\n%s", all)
	}
}

// Each place has projects of its own, which go when the place does.
func TestPlacesCompose(t *testing.T) {
	g := newPlacesRig(t)
	docker := newCtlFakeDocker(t)
	docker.over["GET /volumes"] = func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"Volumes":null}`) }
	docker.over["GET /networks"] = func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[]`) }
	g.server("harbor", engineWith("front"))
	g.server("quay", engineWith("front"))
	g.add("harbor")
	g.add("quay")
	x := g.At("harbor").More[0].(*Compose)
	if x.Server != "harbor" || len(x.ID) != 12 || g.Local().More[0].(*Compose).ID != "" || g.At("quay").More[0].(*Compose).ID == x.ID {
		t.Fatalf("%+v", x)
	}
	x.Control.Engine = harborEngine{x.Control.Engine.(*Service), fakeDocker(t, docker)}
	x.find = func(context.Context, string) (composeProgram, error) {
		return composeProgram{path: os.Args[0], version: "5.0.0"}, nil
	}
	f := &composeFake{g: &composeRig{ctlRig: &ctlRig{t: t}, x: x}}
	hold := make(chan struct{})
	f.pull = func(ctx context.Context, _ func(string)) error {
		select {
		case <-hold:
		case <-ctx.Done():
		}
		return ctx.Err()
	}
	docker.over["GET /containers/json"] = func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.have) == 0 {
			fmt.Fprint(w, `[]`)
			return
		}
		fmt.Fprintf(w, `[{"Id":%q,"Names":["/shop-web-1"],"State":"running","Status":"Up","Labels":{%q:"shop",%q:"web",%q:%q}},{"Id":%q,"Names":["/shop-job-1"],"State":"exited","Status":"Exited (0) 1 second ago","Labels":{%q:"shop",%q:"job",%q:%q}}]`,
			webID, labelProject, labelService, labelFolder, x.home("shop"), jobID, labelProject, labelService, labelFolder, x.home("shop"))
	}
	f.up = func(context.Context) error { f.set([3]string{"web"}); return nil }
	x.runs = f.run
	other := g.At("quay").More[0].(*Compose)
	other.Control.Engine, other.find, other.runs = harborEngine{other.Control.Engine.(*Service), x.Control.Engine.(harborEngine).cl}, x.find, f.run

	var plan ComposePlan
	const q = `{"file":"services: {}"}`
	g.ask("POST", "/v1/docker/compose/check?at=harbor", q, 200, &plan)
	g.ask("POST", "/v1/docker/compose/up?at=quay&confirm="+plan.Confirm, q, 409, nil) // a yes is for one place
	var j ComposeJob
	g.ask("POST", "/v1/docker/compose/up?at=harbor&confirm="+plan.Confirm, q, 202, &j)
	items := g.Activity()
	i := slices.IndexFunc(items, func(i activity.Item) bool { return i.Kind == activity.KindDockerCompose })
	if i < 0 || items[i].Title != "Start shop on harbor" || items[i].Link != "/docker/containers?project=shop&job="+j.ID+"&at=harbor" || items[i].ID != composeActivity+j.ID+"@harbor" {
		t.Fatalf("%+v", items)
	}
	// It goes on, so the server is not taken away in the middle of it.
	var no Refusal
	if g.ask("DELETE", "/v1/docker/places/harbor", "", 409, &no); no.Code != "busy" {
		t.Errorf("%+v", no)
	}
	g.ask("GET", "/v1/docker/compose/jobs/"+j.ID, "", 404, nil) // not one of this computer
	close(hold)
	for end := time.Now().Add(20 * time.Second); j.Ended == nil; time.Sleep(10 * time.Millisecond) {
		j = ComposeJob{}
		g.ask("GET", "/v1/docker/compose/jobs/"+f.last()+"?at=harbor", "", 200, &j)
		if time.Now().After(end) {
			t.Fatal("it does not end")
		}
	}
	x.wg.Wait() // the timeline is written right after that
	if j.State != ComposeRunning {
		t.Fatalf("%+v", j)
	}
	events := g.history.Events()
	if e := events[len(events)-1]; !strings.HasPrefix(e.Text, "Started the project from a compose file ") || !strings.HasSuffix(e.Text, " on harbor") || strings.Count(e.Text+e.Detail, "harbor") != 1 || e.Link != "/docker/containers?project=shop&at=harbor" {
		t.Errorf("%+v", e)
	}
	for at, n := range map[string]int{"harbor": 1, "quay": 0, "": 0} {
		if got := len(g.composeProjects(at)); got != n {
			t.Errorf("%q has %d projects", at, got)
		}
	}
	if fi, err := os.Stat(filepath.Join(g.ws, "docker", "compose", x.ID, "shop", composeFile)); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("%v %v", fi, err)
	}

	ask, err := g.Remove(short(t), "harbor", true, "", "")
	if err != nil || !slices.Equal(ask.Projects, []string{"shop"}) || !strings.Contains(ask.Error, "compose files of shop") {
		t.Fatalf("%+v %v", ask, err)
	}
	docker.took()
	if _, err := g.Remove(short(t), "harbor", true, ask.Confirm, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(x.root()); !os.IsNotExist(err) {
		t.Errorf("the compose files are still there: %v", err)
	}
	if did := docker.took(); len(did) != 0 {
		t.Errorf("the server was changed: %q", did)
	}
}

type harborEngine struct {
	*Service
	cl *Client
}

func (h harborEngine) Client() (*Client, Status) { return h.cl, Status{Health: Healthy} }

func (f *composeFake) last() string {
	f.g.x.mu.Lock()
	defer f.g.x.mu.Unlock()
	return f.g.x.jobs[len(f.g.x.jobs)-1].ID
}
