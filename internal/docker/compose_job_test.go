package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
)

func init() { composeStep = 5 * time.Millisecond }

// composeFake is a docker compose that knows one project, shop with web and
// job, and makes its containers in the fake Docker.
type composeFake struct {
	g    *composeRig
	mu   sync.Mutex
	ran  []string
	pull func(ctx context.Context, each func(string)) error
	up   func(ctx context.Context) error
	// have are the containers: service, state, status.
	have [][3]string
	// folder is where they are from; "": ferrybox's.
	folder *string
	gone   bool // Docker does not answer
	env    string
}

func fakeCompose(t *testing.T) *composeFake { return fakeComposeOn(t, "") }

func fakeComposeOn(t *testing.T, server string) *composeFake {
	g := newComposeRig(t, server)
	f := &composeFake{g: g}
	g.x.find = func(context.Context, string) (composeProgram, error) {
		return composeProgram{path: os.Args[0], version: "5.0.0"}, nil
	}
	g.x.runs = f.run
	list := func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.gone {
			panic(http.ErrAbortHandler)
		}
		out := []map[string]any{}
		folder := g.x.home("shop")
		if f.folder != nil {
			folder = *f.folder
		}
		for i, h := range f.have {
			out = append(out, map[string]any{"Id": strings.Repeat(fmt.Sprint(i+1), 64), "Names": []string{"/shop-" + h[0] + "-1"}, "State": h[1], "Status": h[2],
				"Labels": map[string]string{labelProject: "shop", labelService: h[0], labelFolder: folder}})
		}
		json.NewEncoder(w).Encode(out)
	}
	g.docker.over["GET /containers/json"] = list
	g.docker.over["GET /_ping"] = func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.gone {
			panic(http.ErrAbortHandler)
		}
		io.WriteString(w, "OK")
	}
	g.docker.over["GET /volumes"] = func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"Volumes":null}`) }
	g.docker.over["GET /networks"] = func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `[]`) }
	for i := range 2 {
		id := strings.Repeat(fmt.Sprint(i+1), 64)
		g.docker.box[id] = &ctlFakeBox{id: id, name: "x", image: "app:1", status: "running", started: "2026-12-26T10:00:00Z", finished: never}
	}
	return f
}

func (f *composeFake) run(ctx context.Context, r composeRun) ([]byte, error) {
	line := strings.Join(r.args, " ")
	f.mu.Lock()
	f.ran = append(f.ran, line)
	f.mu.Unlock()
	switch {
	case strings.Contains(line, "--variables"):
		return []byte("{}"), nil
	case strings.Contains(line, "--environment"):
		return []byte("PATH=/bin\n" + f.env), nil
	case strings.Contains(line, "--services"):
		return []byte("web\njob\n"), nil
	case strings.Contains(line, "config") && strings.Contains(line, "json"):
		return []byte(`{"name":"shop","services":{"web":{"image":"new:1","depends_on":{"job":{"condition":"service_completed_successfully","required":true}}},"job":{"image":"app:1"}}}`), nil
	case strings.Contains(line, " pull"):
		return nil, f.pull(ctx, r.each)
	case strings.Contains(line, " up "):
		if f.up != nil {
			return nil, f.up(ctx)
		}
	}
	return nil, nil
}

func (f *composeFake) set(have ...[3]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.have = have
}

func (f *composeFake) begin() ComposeJob {
	f.g.t.Helper()
	q := ComposeRequest{File: "services: {}", Env: f.env}
	p := f.g.check(f.g.page, q)
	var j ComposeJob
	f.g.ask(f.g.page, "POST", "/v1/docker/compose/up?confirm="+p.Confirm, jsonOf(q), 202, &j)
	return j
}

func (f *composeFake) end(id string) ComposeJob {
	f.g.t.Helper()
	for range 1000 {
		var j ComposeJob
		f.g.ask(f.g.page, "GET", "/v1/docker/compose/jobs/"+id, "", 200, &j)
		if j.Ended != nil {
			f.g.x.wg.Wait() // the timeline is written right after that
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.g.t.Fatal("the job does not end")
	return ComposeJob{}
}

func TestComposeJob(t *testing.T) {
	f := fakeCompose(t)
	g := f.g
	half := make(chan struct{})
	f.pull = func(_ context.Context, each func(string)) error {
		for _, e := range []string{`{"id":"Image new:1","status":"Working","text":"Pulling"}`,
			`{"id":"a","parent_id":"Image new:1","status":"Working","text":"Downloading","current":50,"total":200}`,
			`{"id":"b","parent_id":"Image new:1","status":"Done","text":"Already exists"}`, `not json`, `{"id":"Image other","status":"Error"}`} {
			each(e)
		}
		<-half
		return nil
	}
	f.up = func(context.Context) error {
		f.set([3]string{"job", "exited", "Exited (0) 1 second ago"}, [3]string{"web", "running", "Up 1 second (health: starting)"})
		time.AfterFunc(30*time.Millisecond, func() {
			f.set([3]string{"job", "exited", "Exited (0) 1 second ago"}, [3]string{"web", "running", "Up 2 seconds (healthy)"})
		})
		return nil
	}
	j := f.begin()
	for range 200 {
		if g.ask(g.page, "GET", "/v1/docker/compose/jobs/"+j.ID, "", 200, &j); len(j.Images) > 0 && j.Images[0].Layers == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	same(t, "the download", j.Images, []ComposeImage{{Image: "new:1", State: ComposePulling, Pull: Pull{Done: 50, Total: 200, LayersDone: 1, Layers: 2}}})
	it := g.x.Activity()[0]
	if it.State != activity.Running || it.Detail != "Downloading, 50 B of 200 B" || !slices.Equal(it.Actions, []string{activity.Cancel}) || it.Title != "Start shop" {
		t.Errorf("%+v", it)
	}
	// One at a time.
	other := ComposeRequest{File: "services: {}"}
	p := g.check(g.page, other)
	g.refused(g.page, "POST", "/v1/docker/compose/up?confirm="+p.Confirm, jsonOf(other), 409, "busy")
	close(half)
	j = f.end(j.ID)
	if j.State != ComposeRunning || j.Services[0].State != SvcDone || j.Services[1].State != SvcRunning || j.Images[0].Done != 200 {
		t.Errorf("%+v", j)
	}
	same(t, "made", j.Made.Containers, []string{"shop-job-1", "shop-web-1"})
	same(t, "the timeline", g.history.Take(), []string{"docker ok shop: Started the project from a compose file from the dashboard"})
	for file, mode := range map[string]os.FileMode{"": 0o700, composeFile: 0o600, composeDotenv: 0o600, composeAbout: 0o600} {
		if fi, err := os.Stat(filepath.Join(g.x.home("shop"), file)); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", file, fi, err)
		}
	}
	var list ComposeList
	g.ask(g.page, "GET", "/v1/docker/compose", "", 200, &list)
	if len(list.Projects) != 1 || list.Projects[0].Containers != 2 || !slices.Equal(list.Projects[0].Services, []string{"job", "web"}) || !list.Program.OK || len(list.Others) != 0 {
		t.Errorf("%+v", list)
	}
}

func TestComposeJobFails(t *testing.T) {
	f := fakeCompose(t)
	f.pull = func(_ context.Context, each func(string)) error {
		each(`{"id":"Image new:1","status":"Error","text":"Error","details":"docker.io/new:1: not found hunter2"}`)
		return &composeError{said: "not found"}
	}
	j := f.end(f.begin().ID)
	if j.State != ComposeFailed || j.Code != "image_unknown" || j.Images[0].State != SvcFailed || strings.Contains(j.Images[0].Error, "hunter2") {
		t.Errorf("%+v", j)
	}
	// docker compose makes nothing: nothing is kept.
	f.pull = func(context.Context, func(string)) error { return nil }
	f.up = func(context.Context) error {
		return &composeError{said: "Error response from daemon: driver failed: port is already allocated"}
	}
	j = f.end(f.begin().ID)
	if j.State != ComposeFailed || j.Code != "port_taken" || f.g.x.has("shop") {
		t.Errorf("%+v", j)
	}
	// Half of it is there: that is said, and it stays to be looked at.
	f.up = func(context.Context) error {
		f.set([3]string{"job", "exited", "Exited (3) 1 second ago"}, [3]string{"web", "created", "Created"})
		return &composeError{said: `service "job" didn't complete successfully: exit 3`}
	}
	f.g.docker.box[strings.Repeat("1", 64)].log = []byte{1, 0, 0, 0, 0, 0, 0, 30, '2', '0', '2', '6', '-', '1', '2', '-', '2', '6', 'T', '1', '0', ':', '0', '0', ':', '0', '0', 'Z', ' ', 'h', 'u', 'n', 't', 'e', 'r', '2', ' ', '\n'}
	j = f.end(f.begin().ID)
	if j.State != ComposeTrouble || *j.Services[0].Exit != 3 || j.Services[0].Error != "It ended with exit code 3." || j.Services[1].Error != "It was not started, as it waits for job." || !f.g.x.has("shop") {
		t.Errorf("%+v", j)
	}
	if strings.Contains(fmt.Sprint(j.Services[0].Log), "hunter2") {
		t.Errorf("%v", j.Services[0].Log)
	}
	if it := f.g.x.Activity()[2]; it.State != activity.Failed || !strings.Contains(it.Detail, "job") {
		t.Errorf("%+v", it)
	}
}

func TestComposeJobCancelled(t *testing.T) {
	f := fakeCompose(t)
	f.pull = func(ctx context.Context, _ func(string)) error { <-ctx.Done(); return ctx.Err() }
	id := f.begin().ID
	if err := f.g.x.Act(t.Context(), composeActivity+id, activity.Cancel); err != nil {
		t.Fatal(err)
	}
	if j := f.end(id); j.State != ComposeCancelled || j.Error != "" || f.g.x.has("shop") {
		t.Errorf("%+v", j)
	}
	f.g.refused(f.g.page, "POST", "/v1/docker/compose/jobs/"+id+"/cancel", "", 409, "too_late")
	f.g.refused(f.g.page, "POST", "/v1/docker/compose/jobs/nope/cancel", "", 404, "not_found")
}

func TestComposeUpNeedsTheCheck(t *testing.T) {
	f := fakeCompose(t)
	q := ComposeRequest{File: "services: {}"}
	p := f.g.check(f.g.page, q)
	f.g.refused(f.g.page, "POST", "/v1/docker/compose/up", jsonOf(q), 409, "confirm_needed")
	other := q
	other.Env = "A=1"
	f.g.refused(f.g.page, "POST", "/v1/docker/compose/up?confirm="+p.Confirm, jsonOf(other), 409, "confirm_stale")
	f.g.refused(f.g.page, "GET", "/v1/docker/compose/projects/shop", "", 404, "not_found")
	f.g.refused(f.g.page, "GET", "/v1/docker/compose/projects/..%2Fx", "", 400, "bad_request")
	f.g.refused(f.g.page, "POST", "/v1/docker/compose/projects/shop/update", "", 404, "not_found")
	if n := len(f.g.x.jobs); n != 0 {
		t.Errorf("%d jobs", n)
	}
	// Without the program, and without Docker.
	f.g.x.find = func(context.Context, string) (composeProgram, error) {
		return composeProgram{}, ctlRefuse(http.StatusFailedDependency, "no_compose", "It is not here.")
	}
	f.g.x.found = composeProgram{}
	f.g.refused(f.g.page, "POST", "/v1/docker/compose/check", jsonOf(q), 424, "no_compose")
	var list ComposeList
	f.g.ask(f.g.page, "GET", "/v1/docker/compose", "", 200, &list)
	if list.Program.OK || list.Program.Why == "" {
		t.Errorf("%+v", list)
	}
	f.g.cl = nil
	f.g.st = Status{Health: Stopped, Why: "It is off."}
	f.g.refused(f.g.page, "POST", "/v1/docker/compose/check", jsonOf(q), 503, "unavailable")
}

func TestComposeRemoveOrder(t *testing.T) {
	g := newComposeRig(t, "")
	ids := map[string]string{"db": strings.Repeat("1", 64), "job": strings.Repeat("2", 64), "web": strings.Repeat("3", 64)}
	needs := map[string]string{"job": "db:service_healthy:false", "web": "job:service_completed_successfully:false,db:service_started:true"}
	var boxes []composeBox
	for _, s := range []string{"db", "job", "web"} {
		g.docker.box[ids[s]] = &ctlFakeBox{id: ids[s], name: s, status: "running", started: "2026-12-26T10:00:00Z", finished: never}
		boxes = append(boxes, composeBox{ID: ids[s], Labels: map[string]string{labelService: s, labelNeeds: needs[s]}})
	}
	if err := g.x.removeBoxes(t.Context(), g.cl, boxes); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, a := range g.docker.took() {
		if strings.HasPrefix(a, "DELETE") {
			order = append(order, a[len("DELETE /containers/"):len("DELETE /containers/")+1])
		}
	}
	same(t, "the order", order, []string{"3", "2", "1"})
}
