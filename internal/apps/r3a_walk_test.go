package apps_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
	"github.com/Phuzle/ferrybox/internal/apps/backup"
	"github.com/Phuzle/ferrybox/internal/apps/ops"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
	"github.com/Phuzle/ferrybox/internal/apps/templates"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Third check, group a, through the daemon's real routes. Each FAILS while
// the fault it names is there.

// caddyRun answers Caddy's scripts with ok, or not at all while away.
type caddyRun struct {
	mu   sync.Mutex
	away bool
	in   []string
}

func (c *caddyRun) Run(_ context.Context, _, _ string, in []byte) (string, int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.away {
		return "", 0, errors.New("timed out")
	}
	c.in = append(c.in, string(in))
	return "fbx ok\n", 0, nil
}

// hookLink calls hook before each script.
type hookLink struct {
	apps.HostLink
	hook func(script string)
}

func (h hookLink) Run(ctx context.Context, argv []string, in []byte) ([]byte, error) {
	if len(argv) > 2 && argv[0] == "sh" {
		h.hook(argv[2])
	}
	return h.HostLink.Run(ctx, argv, in)
}

func plain(h *appstest.Host) apps.HostLink { return h }

const r3aEnv = "/v1/apps/shop/environments/production"

func r3aNew(w *walk) {
	newApp := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"GREETING": "hello", "API_KEY": "key-123456"}},
		"services": []map[string]any{{"name": "web", "kind": "web", "port": 8080}, {"name": "db", "kind": "data"}},
		"domains":  []map[string]any{{"name": "shop.example.test", "service": "web", "http": true}}}
	var plan apps.Plan
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	var dep apps.Deployment
	w.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)
}

func r3aEnvID(w *walk) int64 {
	id, err := w.d.Store().EnvironmentID(context.Background(), "shop", "production")
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

// Stop on a broken deployment builds the site, lets the environment go and
// only then launches: a password set while the launch is on its way (ssh) is
// answered 200, and the launch puts the site without it over it.
func TestR3aPasswordWhileGoingBack(t *testing.T) {
	c := &caddyRun{}
	var w *walk
	var mu sync.Mutex
	code := 0
	w = newR3aWalk(t, c, func(h *appstest.Host) apps.HostLink {
		return hookLink{h, func(script string) {
			if !strings.Contains(script, "launched-back-") {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if code == 0 {
				code = w.try("PUT", r3aEnv+"/domains/shop.example.test/password", `{"password":"long enough"}`)
			}
		}}
	})
	r3aNew(w)
	ctx := context.Background()
	env := r3aEnvID(w)
	v1, err := w.d.Store().Version(ctx, env, 1)
	if err != nil {
		t.Fatal(err)
	}
	v1.ID, v1.Number, v1.Sum, v1.Compose = 0, 2, "", v1.Compose+"\n"
	if v2, err := w.d.Store().AddVersion(ctx, env, v1); err != nil || v2.Number != 2 {
		t.Fatal(v2.Number, err)
	}
	d, err := w.d.Store().AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 2, State: apps.StateBroken, Code: "back_failed", Steps: []apps.Step{{State: apps.StateSwitching}}})
	if err != nil {
		t.Fatal(err)
	}
	w.stop(d.ID)
	mu.Lock()
	defer mu.Unlock()
	site := w.launchSite(1)
	if code == 200 && !strings.Contains(site, "basic_auth") {
		t.Fatalf("password: %d (the record says on); then the way back puts this site there, open:\n%s", code, site)
	}
	t.Logf("password while going back: %d", code)
}

// A domain whose load failed ("not loaded yet"); the next deployment goes
// back, so the helper puts the old site back, and the mark is taken away.
func TestR3aWentBackClearsNotLoaded(t *testing.T) {
	c := &caddyRun{}
	w := newR3aWalk(t, c, plain)
	r3aNew(w)
	c.mu.Lock()
	c.away = true
	c.mu.Unlock()
	w.try("POST", r3aEnv+"/domains", `{"name":"two.example.test","service":"web","http":true}`)
	var a apps.App
	w.call("GET", "/v1/apps/shop", nil, nil, 200, &a)
	if a.Environments[0].ProxyError == "" || len(a.Environments[0].Domains) != 2 {
		t.Fatalf("control: %+v", a.Environments[0])
	}
	w.failNext()
	w.call("PUT", r3aEnv+"/variables", map[string]any{"revision": 1, "changes": []map[string]any{{"name": "GREETING", "value": "hi"}}}, nil, 200, nil)
	var plan apps.Plan
	var dep apps.Deployment
	w.call("POST", r3aEnv+"/plan", map[string]any{}, nil, 200, &plan)
	w.call("POST", r3aEnv+"/deployments?confirm="+plan.Confirm, nil, nil, 202, &dep)
	w.waitState(dep.ID, apps.StateWentBack)
	a = apps.App{}
	time.Sleep(300 * time.Millisecond) // the end is saved first, the mark after it
	w.call("GET", "/v1/apps/shop", nil, nil, 200, &a)
	t.Logf("current %d, proxy_error %q, deployment %+v", a.Environments[0].Current, a.Environments[0].ProxyError, dep)
	if a.Environments[0].ProxyError == "" {
		t.Fatalf("two.example.test was never loaded (the helper put the site from before the switch back), and nothing says so any more: domains %d, proxy_error %q", len(a.Environments[0].Domains), a.Environments[0].ProxyError)
	}
}

// Stop on a launch whose answer was lost ends it as stopped, though it may
// run on the host: a password is taken, and the helper's site (from the
// launch) then goes over it.
func TestR3aPasswordAfterStopOfLostLaunch(t *testing.T) {
	c := &caddyRun{}
	w := newR3aWalk(t, c, plain)
	r3aNew(w)
	ctx := context.Background()
	env := r3aEnvID(w)
	v1, _ := w.d.Store().Version(ctx, env, 1)
	v1.ID, v1.Number, v1.Sum, v1.Compose = 0, 2, "", v1.Compose+"\n"
	if v2, err := w.d.Store().AddVersion(ctx, env, v1); err != nil || v2.Number != 2 {
		t.Fatal(v2.Number, err)
	}
	d, err := w.d.Store().AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 2, State: apps.StateUnknown, Code: apps.CodeNoAnswer})
	if err != nil {
		t.Fatal(err)
	}
	if code := w.try("PUT", r3aEnv+"/domains/shop.example.test/password", `{"password":"long enough"}`); code != 409 {
		t.Fatalf("control: %d", code)
	}
	var out apps.Deployment
	w.call("POST", fmt.Sprintf("/v1/apps/deployments/%d/stop", d.ID), nil, unlocked, 200, &out)
	code := w.try("PUT", r3aEnv+"/domains/shop.example.test/password", `{"password":"long enough"}`)
	if code == 200 {
		t.Fatalf("after Stop it is %s (%s), and a password is taken: %d; Caddy got a site for version 1: %v", out.State, out.Error, code, strings.Contains(strings.Join(c.in, ""), "web_v1:8080"))
	}
}

// stop asks a deployment to stop. The host counts as busy for a moment after
// the deployment before it ended.
func (w *walk) stop(id int64) {
	w.t.Helper()
	waitFor(w.t, fmt.Sprintf("the stop of deployment %d", id), func() bool {
		code := w.try("POST", fmt.Sprintf("/v1/apps/deployments/%d/stop", id), "")
		if code != 200 && code != 409 {
			w.t.Fatalf("stop: %d", code)
		}
		return code == 200
	})
}

// try is call without a wanted answer.
func (w *walk) try(method, path, body string) int {
	r, _ := http.NewRequest(method, path, strings.NewReader(body))
	r.RequestURI = path
	r.RemoteAddr = "127.0.0.1:1"
	r.Host = "example.com"
	r.Header.Set("X-Walk-Unlocked", "yes")
	rec := newRec()
	w.h.ServeHTTP(rec, r)
	w.t.Logf("%s %s: %d %s", method, path, rec.Code, rec.Body)
	return rec.Code
}

func newR3aWalk(t *testing.T, run proxy.Runner, link func(*appstest.Host) apps.HostLink) *walk {
	t.Helper()
	ws := t.TempDir()
	writeTemplate(t, filepath.Join(ws, "templates", "shopkit"))
	dbh, err := db.Open(context.Background(), ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbh.Close() })
	host := appstest.NewHost("app-1")
	w := &walk{t: t, host: host, fates: map[int64]apps.State{}, dbs: map[string]bool{"app": true, "postgres": true}}
	w.answer()
	reg := fakeRegistry(t)

	// The screens' own calls (TestScreensCalls) send the page's key as a page
	// that typed the password does.
	isUnlocked := func(r *http.Request) bool {
		return r.Header.Get("X-Walk-Unlocked") == "yes" || r.Header.Get("Ferrybox-Terminal-Key") == "walk-key"
	}
	w.d = &apps.Daemon{
		OpenSecrets: func(string) (store.Store, error) { return store.NewMemory(), nil },
		Links:       func(string) apps.HostLink { return link(host) },
		Registry:    reg,
		Unlocked:    isUnlocked,
	}
	dumpBytes := []byte(pgDump)
	parts := []daemon.Service{
		w.d,
		&proxy.Service{Apps: w.d, Unlocked: isUnlocked, Run: run, Resolver: fakeResolver{}, Dial: noDial, CertEvery: -1},
		&templates.Service{Apps: w.d},
		&ops.Service{Apps: w.d, Unlocked: isUnlocked},
		&backup.Service{Apps: w.d.Store, Link: func(string) (apps.HostLink, error) { return host, nil },
			Snapshots: func(_ context.Context, _ backup.Data, tag string) (backup.Opener, error) {
				if tag != "s1" {
					return nil, backup.ErrNotFound
				}
				return func(context.Context) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(dumpBytes)), nil }, nil
			}},
	}
	dh := walkHost{ws: ws, d: dbh}
	ctx, cancel := context.WithCancel(context.Background())
	var routes []api.Route
	var stops []func(context.Context) error
	for _, p := range parts {
		stop, err := p.Start(ctx, dh)
		if err != nil {
			t.Fatalf("%s: %v", p.Name(), err)
		}
		if stop != nil {
			stops = append(stops, stop)
		}
		routes = append(routes, p.(daemon.Router).Routes()...)
	}
	t.Cleanup(func() {
		cancel()
		for i := len(stops) - 1; i >= 0; i-- {
			_ = stops[i](context.Background())
		}
	})
	if err := w.d.Store().SaveHost(context.Background(), apps.Host{Host: "app-1", On: true}); err != nil {
		t.Fatal(err)
	}
	w.h = api.NewHTTPHandler(backendStub{}, routes...)
	return w
}

func newRec() *httptest.ResponseRecorder { return httptest.NewRecorder() }
