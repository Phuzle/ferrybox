package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealDocker tries it all on a real Docker, only when asked:
//
//	FERRYBOX_DOCKER_TEST=/path/to/docker.sock go test -run TestRealDocker -v ./internal/docker
//
// It touches only containers that it makes, ferrybox-ctl-test-…, and removes
// them. It needs busybox, and downloads another small one of it.
func TestRealDocker(t *testing.T) {
	sock := os.Getenv("FERRYBOX_DOCKER_TEST")
	if sock == "" {
		t.Skip("FERRYBOX_DOCKER_TEST is not set")
	}
	oldWatch, oldStep := watchRun, watchStep
	watchRun, watchStep, afterForce = 2*time.Second, 200*time.Millisecond, 700*time.Millisecond
	t.Cleanup(func() { watchRun, watchStep = oldWatch, oldStep })
	g := newCtlRig(t)
	g.cl = NewClient(sock)
	t.Cleanup(g.cl.Close)
	b := make([]byte, 4)
	rand.Read(b)
	prefix := "ferrybox-ctl-test-" + hex.EncodeToString(b)
	ctx := context.Background()
	name := func(n string) string {
		n = prefix + "-" + n
		t.Cleanup(func() {
			if err := g.cl.Do(ctx, http.MethodDelete, "/containers/"+n, url.Values{"force": {"1"}, "v": {"1"}}, nil, nil); err != nil && !IsNotFound(err) {
				t.Errorf("%s is left behind: %v", n, err)
			}
		})
		return n
	}
	run := func(q RunRequest) Run {
		t.Helper()
		q.Memory, q.Temporary = 64<<20, true
		var r Run
		g.ask(g.page, "POST", runPath, jsonOf(q), 202, &r)
		for range 600 {
			g.ask(g.page, "GET", "/v1/docker/runs/"+r.ID, "", 200, &r)
			if r.Ended != nil {
				t.Logf("%s: %s %s %s %v", q.Command, r.State, r.Code, r.Error, r.Notes)
				return r
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("the run does not end")
		return r
	}

	var im Images
	g.ask(g.page, "GET", "/v1/docker/images", "", 200, &im)
	if len(im.Images) == 0 {
		t.Error("no images")
	}

	// One that stays, holds 20 MB and answers on a port.
	web := name("web")
	r := run(RunRequest{Image: "busybox", Name: web, Ports: []Port{{Container: 80}}, Env: map[string]string{"WORD": "hunter2"}, CPUs: 0.5,
		Command: []string{"sh", "-c", `trap 'exit 0' TERM; echo "word $WORD"; echo oops >&2; x=$(head -c 20000000 /dev/zero | tr '\0' a); mkdir /w; echo hello > /w/index.html; httpd -p 80 -h /w; echo ready; while :; do sleep 1; done`}})
	if r.State != RunRunning || r.Ports[0].Host < 8080 {
		t.Fatalf("%+v", r)
	}
	var body string
	for range 50 { // Colima takes a moment to open the port here
		if res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", r.Ports[0].Host)); err == nil {
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			body = string(b)
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	same(t, "over the port", body, "hello\n")
	g.refused(g.page, "POST", runPath, jsonOf(RunRequest{Image: "busybox", Ports: []Port{{Host: r.Ports[0].Host, Container: 80}}}), 409, "port_taken")
	g.refused(g.page, "POST", runPath, jsonOf(RunRequest{Image: "busybox", Name: web}), 409, "name_taken")

	ch, stop := logEvents(t, g.page, boxes+web+"/logs/stream")
	t.Log(nextEvent(t, ch))
	lines := nextEvent(t, ch)
	for !strings.Contains(lines, "ready") {
		lines += nextEvent(t, ch)
	}
	if strings.Contains(lines, "hunter2") || !strings.Contains(lines, `"stderr","text":"oops"`) {
		t.Error(lines)
	}
	stop()

	var l Limited
	no := g.refused(g.page, "PATCH", boxes+web+"/limits", `{"memory":8388608}`, 409, "below_use")
	t.Log(no.Error)
	for _, body := range []string{`{"memory":50331648,"cpus":0.25}`, `{"memory":67108864}`, `{"memory":0,"cpus":0}`, `{"memory":67108864,"cpus":0.5}`} {
		g.ask(g.page, "PATCH", boxes+web+"/limits", body, 200, &l)
		var raw struct {
			HostConfig struct{ Memory, MemorySwap, NanoCpus int64 }
		}
		if err := g.cl.Get(ctx, "/containers/"+web+"/json", nil, &raw); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %+v, Docker has %+v", body, l, raw)
	}
	if l.MemLimit != 64<<20 || l.CPULimit != 0.5 || l.State != StateRunning {
		t.Errorf("%+v", l)
	}
	g.ask(g.page, "PATCH", boxes+web+"/limits", `{"memory":8388608,"force":true}`, 200, &l)
	t.Logf("below its use: %+v", l)

	var a Acted
	for _, v := range []string{"restart", "stop", "start", "stop"} {
		began := time.Now()
		g.ask(g.page, "POST", boxes+web+"/"+v, "", 200, &a)
		t.Logf("%s: %s after %s", v, a.State, time.Since(began).Round(10*time.Millisecond))
	}
	if a.State != StateStopped {
		t.Errorf("%+v", a)
	}
	var c ConfirmRemove
	g.ask(g.page, "DELETE", boxes+web, "", 409, &c)
	g.ask(g.page, "DELETE", boxes+web+"?confirm="+c.Confirm, "", 204, nil)

	// One that ends at once, one that cannot start, one with a folder that
	// the virtual machine does not see.
	r = run(RunRequest{Image: "busybox", Name: name("ends"), Command: []string{"sh", "-c", "echo bad luck; exit 3"}})
	if r.State != RunEnded || *r.Exit != 3 || len(r.Log) != 1 || r.Log[0].Text != "bad luck" {
		t.Errorf("%+v", r)
	}
	broken := name("broken")
	r = run(RunRequest{Image: "busybox", Name: broken, Command: []string{"/no/such/program"}})
	if r.State != RunFailed || r.Container != "" {
		t.Errorf("%+v", r)
	}
	g.refused(g.cli, "GET", boxes+broken+"/logs", "", 404, "not_found")
	g.unlocked = true
	r = run(RunRequest{Image: "busybox", Name: name("folder"), Mounts: []RunMount{{Folder: g.Home + "/project", Target: "/x"}}, Command: []string{"true"}})
	t.Logf("a folder in %s: %+v", g.Home, r)

	// A download, and one that cannot be.
	const small = "busybox:1.36.1-musl"
	here, err := imageHere(ctx, g.cl, small)
	if err != nil {
		t.Fatal(err)
	}
	if !here {
		t.Cleanup(func() {
			if err := g.cl.Do(ctx, http.MethodDelete, "/images/"+small, nil, nil, nil); err != nil && !IsNotFound(err) {
				t.Errorf("%s is left behind: %v", small, err)
			}
		})
	}
	r = run(RunRequest{Image: small, Name: name("pulled"), Command: []string{"echo", "hi"}})
	if r.State != RunEnded || r.Error != "" {
		t.Errorf("%+v", r)
	}
	if !here {
		t.Logf("downloaded: %+v", *r.Pull)
	}
	r = run(RunRequest{Image: "busybox:no-such-tag-ferrybox", Name: name("none")})
	if r.Code != "image_unknown" {
		t.Errorf("%+v", r)
	}
	r = run(RunRequest{Image: "localhost:1/private/app:1", Name: name("offline")})
	t.Logf("no registry: %+v", r)
}
