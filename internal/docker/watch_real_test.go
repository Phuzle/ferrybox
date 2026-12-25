package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// realHost is a daemon.Host with a database.
type realHost struct {
	ctlHost
	db *db.DB
}

func (h realHost) DB() *db.DB { return h.db }

// TestWatchReal is the whole way on the same real Colima: a container runs,
// the connection dies, the watcher tells that from a stopped Docker, and a
// repair over the API brings it back with the container untouched.
func TestWatchReal(t *testing.T) {
	profile := os.Getenv("FERRYBOX_COLIMA_TEST_PROFILE")
	if !strings.HasPrefix(profile, "fbtest") {
		t.Skip("set FERRYBOX_COLIMA_TEST_PROFILE to a Colima profile that may be broken; its name starts with fbtest")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	// A folder with this one profile, so that no other is looked at. Short, as
	// a socket's path may not be long.
	only, err := os.MkdirTemp("/tmp", "fbw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(only) })
	lima := filepath.Join(home, ".colima/_lima/colima-"+profile)
	if err := errors.Join(os.Mkdir(filepath.Join(only, "_lima"), 0o700), os.Symlink(lima, filepath.Join(only, "_lima/colima-"+profile)),
		os.Symlink(filepath.Join(home, ".colima", profile), filepath.Join(only, profile))); err != nil {
		t.Fatal(err)
	}
	sys := thisSystem()
	sys.getenv = func(k string) string { return map[string]string{"COLIMA_HOME": only}[k] }
	sys.socket = "/nowhere/docker.sock"

	r := db.NewRegistry()
	RegisterMigrations(r)
	watchDB, err := db.OpenFile(t.Context(), filepath.Join(t.TempDir(), "t.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { watchDB.Close() })
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	h := realHost{ctlHost{dir: t.TempDir(), closing: make(chan struct{}), log: t.Output()}, watchDB}
	s := &Service{sys: sys}
	c := &Control{Engine: s, Reconnect: s.Reconnect, Hide: HideText}
	for _, sv := range []daemon.Service{s, c} {
		stop, err := sv.Start(t.Context(), h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := stop(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	page := api.NewHTTPHandler(ctlBackend{}, append(s.Routes(), c.Routes()...)...)
	ask := func(method, path, body string, out any) int {
		w := httptest.NewRecorder()
		page.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil && w.Code != http.StatusNoContent {
			t.Fatalf("%s %s: %v in %s", method, path, err, w.Body)
		}
		return w.Code
	}
	until := func(what string, limit time.Duration, ok func() bool) {
		t.Helper()
		start := time.Now()
		for !ok() {
			if time.Since(start) > limit {
				t.Fatalf("%s: not within %s", what, limit)
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Logf("%s after %.1f s", what, time.Since(start).Seconds())
	}
	var st Status
	health := func(h Health) func() bool {
		return func() bool { ask("GET", "/v1/docker", "", &st); return st.Health == h }
	}
	until("healthy", 15*time.Second, health(Healthy))

	const name, port = "ferrybox-watch-test", 18941
	var run Run
	body := fmt.Sprintf(`{"image":"busybox","name":%q,"temporary":true,"ports":[{"host":%d,"container":80}],"command":["sh","-c","mkdir /w; printf hello >/w/index.html; exec httpd -f -h /w"]}`, name, port)
	if code := ask("POST", "/v1/docker/run", body, &run); code != http.StatusAccepted {
		t.Fatalf("run: %d %+v", code, run)
	}
	t.Cleanup(func() {
		cl := NewClient(filepath.Join(home, ".colima", profile, "docker.sock"))
		defer cl.Close()
		if err := cl.Do(context.Background(), http.MethodDelete, "/containers/"+name, url.Values{"force": {"1"}}, nil, nil); err != nil {
			t.Errorf("%s is left behind: %v", name, err)
		}
	})
	until("it runs", time.Minute, func() bool { ask("GET", "/v1/docker/runs/"+run.ID, "", &run); return run.Ended != nil })
	if run.State != RunRunning {
		t.Fatalf("run: %+v", run)
	}
	web := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	serves := func() bool {
		res, err := web.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
		if err != nil {
			return false
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b) == "hello"
	}
	until("its port answers", 20*time.Second, serves)
	var before, after Detail
	until("it is in the list with its usage", 30*time.Second, func() bool {
		return ask("GET", "/v1/docker/containers/"+name, "", &before) == http.StatusOK && before.Usage != nil
	})

	l := NewLima(lima)
	pids, err := l.masters(t.Context())
	if err != nil || len(pids) != 1 {
		t.Fatalf("masters = %v, %v", pids, err)
	}
	if err := killProcess(pids[0]); err != nil {
		t.Fatal(err)
	}
	until("unreachable", 40*time.Second, health(Unreachable))
	if serves() {
		t.Error("the port still answers: nothing was broken")
	}
	log.Info("seen", "why", st.Why, "evidence", st.Evidence)
	var lost Containers
	ask("GET", "/v1/docker/containers", "", &lost)
	if len(lost.Containers) == 0 {
		t.Error("the list is gone with the connection")
	}

	var did Reconnected
	start := time.Now()
	if code := ask("POST", "/v1/docker/reconnect", "", &did); code != http.StatusOK || !did.NewConnection {
		t.Fatalf("reconnect: %d %+v", code, did)
	}
	t.Logf("repaired in %.1f s: %+v", time.Since(start).Seconds(), did)
	until("healthy again", 10*time.Second, health(Healthy))
	until("its port answers again", 10*time.Second, serves)
	until("it is read again", 30*time.Second, func() bool {
		return ask("GET", "/v1/docker/containers/"+name, "", &after) == http.StatusOK && after.Usage != nil && after.Usage.At.After(start)
	})
	if after.ID != before.ID || !after.Since.Equal(before.Since) || after.Restarts != before.Restarts {
		t.Errorf("the container did not go on: %+v, before %+v", after.Container, before.Container)
	}
	var no Refusal
	if code := ask("POST", "/v1/docker/reconnect", "", &no); code != http.StatusConflict || no.Code != "not_needed" {
		t.Errorf("a repair of what works: %d %+v", code, no)
	}
}
