package docker

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealShare tries a folder, a port open to others and the log of a
// container with a terminal. Next to FERRYBOX_DOCKER_TEST it needs
// FERRYBOX_DOCKER_TEST_SHARE, a folder that this Docker's machine sees.
func TestRealShare(t *testing.T) {
	sock, share := os.Getenv("FERRYBOX_DOCKER_TEST"), os.Getenv("FERRYBOX_DOCKER_TEST_SHARE")
	if sock == "" || share == "" {
		t.Skip("FERRYBOX_DOCKER_TEST and FERRYBOX_DOCKER_TEST_SHARE are not set")
	}
	old := watchRun
	watchRun = 2 * time.Second
	t.Cleanup(func() { watchRun = old })
	g := newCtlRig(t)
	g.cl = NewClient(sock)
	t.Cleanup(g.cl.Close)
	dir, err := os.MkdirTemp(share, "run")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "in"), []byte("from the mac"), 0o644); err != nil {
		t.Fatal(err)
	}
	const name = "ferrybox-share-test"
	defer g.cl.Do(t.Context(), http.MethodDelete, "/containers/"+name, url.Values{"force": {"1"}}, nil, nil)
	q := RunRequest{Image: "busybox", Name: name, Temporary: true, Mounts: []RunMount{{Folder: dir, Target: "/x"}}, Ports: []Port{{Host: 18942, Container: 80, Open: true, Protocol: "tcp"}},
		Command: []string{"sh", "-c", "cat /x/in; echo from inside >/x/out; exec httpd -f -h /x"}}
	g.refused(g.page, "POST", runPath, jsonOf(q), http.StatusLocked, "locked")
	g.unlocked = true
	var r Run
	g.ask(g.page, "POST", runPath, jsonOf(q), http.StatusAccepted, &r)
	for range 300 {
		if g.ask(g.page, "GET", "/v1/docker/runs/"+r.ID, "", http.StatusOK, &r); r.Ended != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if r.State != RunRunning {
		t.Fatalf("%+v", r)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "out")); string(b) != "from inside\n" {
		t.Errorf("out = %q, %v", b, err)
	}
	var in struct {
		HostConfig struct {
			PortBindings map[string][]struct{ HostIp, HostPort string }
		}
	}
	if err := g.cl.Get(t.Context(), "/containers/"+name+"/json", nil, &in); err != nil {
		t.Fatal(err)
	}
	if p := in.HostConfig.PortBindings["80/tcp"]; len(p) == 0 || p[0].HostPort != "18942" || p[0].HostIp == "127.0.0.1" {
		t.Errorf("ports = %+v", p)
	}
	if res, err := http.Get("http://127.0.0.1:18942/in"); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("its port: %v, %v", res, err)
	} else {
		res.Body.Close()
	}

	const tty = "ferrybox-tty-test"
	defer g.cl.Do(t.Context(), http.MethodDelete, "/containers/"+tty, url.Values{"force": {"1"}}, nil, nil)
	if err := g.cl.Do(t.Context(), http.MethodPost, "/containers/create", url.Values{"name": {tty}},
		map[string]any{"Image": "busybox", "Tty": true, "Cmd": []string{"sh", "-c", "echo one; echo password=letmein99; tty"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := g.cl.Do(t.Context(), http.MethodPost, "/containers/"+tty+"/start", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	g.Hide = HideText
	got := g.ask(g.page, "GET", boxes+tty+"/logs", "", http.StatusOK, nil)
	if !strings.Contains(got, `"one"`) || !strings.Contains(got, "/dev/pts") || strings.Contains(got, "letmein99") || strings.Contains(got, `\r`) {
		t.Errorf("log: %s", got)
	}
	fmt.Fprintln(t.Output(), got)
}
