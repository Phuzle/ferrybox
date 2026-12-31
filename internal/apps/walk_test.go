package apps_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// The walk of T-122: every part in the daemon, its real routes on the
// dashboard's HTTP handler, hosts that are appstest stand-ins (the helper's
// answers are given by hand). Each body is sent and read as
// web/src/pages/apps/api.ts has it.
//
// New app from a template with a domain -> live -> a variable changed ->
// deploy -> logs, resources, restart -> restore -> delete.
func TestWalk(t *testing.T) {
	w := newWalk(t)

	// The templates, a saved one among them.
	var tl struct {
		Templates []struct {
			Name      string `json:"name"`
			Questions []struct {
				Name   string `json:"name"`
				Secret bool   `json:"secret"`
			} `json:"questions"`
		} `json:"templates"`
	}
	w.call("GET", "/v1/apps/templates", nil, nil, 200, &tl)
	found := false
	for _, x := range tl.Templates {
		found = found || x.Name == "shopkit"
	}
	if !found {
		t.Fatalf("no saved template: %+v", tl)
	}

	// New app, step 1: the source only (api.ts NewApp without choices).
	source := map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"GREETING": "hello", "API_KEY": "key-123456"}}
	newApp := map[string]any{"name": "shop", "host": "app-1", "source": source}
	// A secret answer from a page that is not unlocked: 423 with its code.
	var e apps.ErrorAnswer
	w.call("POST", "/v1/apps/check", newApp, nil, 423, &e)
	if e.Code != "locked" || !isSentence(e.Error) {
		t.Fatalf("locked: %+v", e)
	}
	var plan apps.Plan
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	if plan.Refused != "" || plan.To == nil || len(plan.To.Services) != 2 {
		t.Fatalf("plan: %+v", plan)
	}
	// Step 2: kinds, ports and a domain (HTTP only).
	newApp["services"] = []map[string]any{{"name": "web", "kind": "web", "port": 8080}, {"name": "db", "kind": "data"}}
	newApp["domains"] = []map[string]any{{"name": "shop.example.test", "service": "web", "http": true}}
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	if plan.Refused != "" || plan.Confirm == "" || len(plan.Domains) != 1 || plan.Domains[0].Name != "shop.example.test" {
		t.Fatalf("plan with choices: %+v", plan)
	}
	for _, s := range plan.To.Services {
		if s.Name == "web" && (s.Port != 8080 || !s.Parallel) {
			t.Errorf("web as planned: %+v", s)
		}
	}
	// No secret in the plan.
	if b, _ := json.Marshal(plan); bytes.Contains(b, []byte("key-123456")) || bytes.Contains(b, []byte(w.madeUp())) && w.madeUp() != "" {
		t.Errorf("a secret is in the plan: %s", b)
	}
	var dep apps.Deployment
	w.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	if dep.App != "shop" || dep.To != 1 {
		t.Fatalf("deployment: %+v", dep)
	}
	w.waitState(dep.ID, apps.StateLive)

	// Saved as the screens read it: services, domain, answers without secrets.
	var a apps.App
	w.call("GET", "/v1/apps/shop", nil, nil, 200, &a)
	if len(a.Environments) != 1 || len(a.Environments[0].Domains) != 1 || !a.Environments[0].Domains[0].HTTP {
		t.Fatalf("app: %+v", a)
	}
	if a.Source.Answers["API_KEY"] != "" || a.Source.Answers["DB_PASSWORD"] != "" || a.Source.Answers["GREETING"] != "hello" {
		t.Errorf("answers kept: %v", a.Source.Answers)
	}
	// The first launch took Caddy's site to version 1.
	if site := w.launchSite(0); !strings.Contains(site, "shop.example.test") || !strings.Contains(site, fmt.Sprintf(apps.ContainerName, "shop", "production", "web", 1)+":8080") {
		t.Errorf("site of v1: %q", site)
	}
	// The list has the containers (ops.Fill).
	var list apps.AppList
	// The list answers at once; its containers come with a look behind it.
	waitFor(t, "the list's containers", func() bool {
		w.call("GET", "/v1/apps", nil, nil, 200, &list)
		return len(list.Apps) == 1 && list.Apps[0].Environments[0].Seen != nil
	})
	// The domain has the plan's check from the start.
	if d := list.Apps[0].Environments[0].Domains; len(d) != 1 || d[0].DNS.Checked.IsZero() || d[0].DNS.State != plan.Domains[0].DNS.State {
		t.Errorf("the domain's check: %+v, the plan's %+v", d, plan.Domains[0].DNS)
	}
	if !hasContainer(list.Apps[0], "web") {
		t.Errorf("list without containers: %+v", list.Apps)
	}
	// The log of the deployment.
	var part apps.LogPartAnswer
	w.call("GET", fmt.Sprintf("/v1/apps/deployments/%d/log?offset=0", dep.ID), nil, nil, 200, &part)
	if !strings.Contains(part.Text, "live") || !part.Done {
		t.Errorf("log: %+v", part)
	}

	// A variable changed, then deployed.
	const E = "/v1/apps/shop/environments/production"
	var vars struct {
		Revision  int             `json:"revision"`
		Variables []apps.Variable `json:"variables"`
		Next      string          `json:"next"`
	}
	w.call("GET", E+"/variables", nil, nil, 200, &vars)
	for _, v := range vars.Variables {
		if v.Name == "API_KEY" && (!v.Secret || v.Value != "") {
			t.Errorf("API_KEY answers %+v", v)
		}
	}
	w.call("PUT", E+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": "GREETING", "value": "hi"}}}, nil, 200, &vars)
	if vars.Next == "" {
		t.Errorf("no word on when it takes effect: %+v", vars)
	}
	// PATCH A: the title and web's port; the next version takes them.
	w.call("PATCH", "/v1/apps/shop", map[string]any{"title": "The shop", "services": []map[string]any{{"name": "web", "port": 8081, "parallel": false}}}, nil, 200, &a)
	if a.Title != "The shop" || a.Services[serviceIndex(a, "web")].Port != 8081 {
		t.Fatalf("patched: %+v", a)
	}
	w.call("PATCH", "/v1/apps/shop", map[string]any{"services": []map[string]any{{"name": "nope", "port": 1}}}, nil, 400, &e)
	if e.Code != "bad_request" || !isSentence(e.Error) {
		t.Errorf("patch of no service: %+v", e)
	}
	w.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	if plan.Confirm == "" || plan.From != 1 || plan.To.Number != 2 || !hasVariable(plan, "GREETING") {
		t.Fatalf("plan of v2: %+v", plan)
	}
	w.call("POST", E+"/deployments?confirm="+plan.Confirm, nil, nil, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)
	if site := w.launchSite(1); !strings.Contains(site, fmt.Sprintf(apps.ContainerName, "shop", "production", "web", 2)+":8081") {
		t.Errorf("site of v2: %q", site)
	}

	// Logs, resources, restart.
	if body := w.stream(E + "/logs?service=web"); !strings.Contains(body, "hello from web") {
		t.Errorf("logs: %q", body)
	}
	var res struct {
		Containers []struct {
			Name   string  `json:"name"`
			Memory int64   `json:"memory"`
			CPU    float64 `json:"cpu"`
		} `json:"containers"`
	}
	w.call("GET", E+"/resources", nil, nil, 200, &res)
	if len(res.Containers) == 0 || res.Containers[0].Memory == 0 {
		t.Errorf("resources: %+v", res)
	}
	var restarted ops.Restarted
	w.call("POST", E+"/services/web/restart", nil, nil, 200, &restarted)
	w.mu.Lock()
	ids := w.restarted
	w.mu.Unlock()
	if restarted.Restarted != 1 || len(ids) != 1 || ids[0] != strings.Repeat("a", 64) {
		t.Errorf("restart: %+v", restarted)
	}

	// Restore: the first call is the plan with a token, then 202 with a
	// Restore whose id is a number.
	var ask apps.ErrorAnswer
	w.call("POST", E+"/databases/db/restore?snapshot=s1", nil, nil, 409, &ask)
	if ask.Code != "confirm_needed" || ask.Confirm == "" {
		t.Fatalf("restore ask: %+v", ask)
	}
	var r struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
		Error string `json:"error"`
	}
	w.call("POST", E+"/databases/db/restore?snapshot=s1&confirm="+ask.Confirm, nil, nil, 202, &r)
	if r.ID < 1 {
		t.Fatalf("restore: %+v", r)
	}
	waitFor(t, "the restore to be ready", func() bool {
		w.call("GET", fmt.Sprintf("%s/databases/db/restore/%d", E, r.ID), nil, nil, 200, &r)
		return r.State != "loading"
	})
	if r.State != "ready" {
		t.Fatalf("restore: %+v", r)
	}

	// Delete: asked, then done.
	w.call("DELETE", "/v1/apps/shop", nil, nil, 409, &ask)
	if ask.Code != "confirm_needed" {
		t.Fatalf("delete ask: %+v", ask)
	}
	w.call("DELETE", "/v1/apps/shop?confirm="+ask.Confirm, nil, nil, 204, nil)
	w.call("GET", "/v1/apps/shop", nil, nil, 404, &e)
	if e.Code != "not_found" || !isSentence(e.Error) {
		t.Errorf("gone: %+v", e)
	}
}

// Going back: v2 fails its health check, the helper brings v1 back; the
// record keeps v1 live and the next site file points at v1's containers.
func TestWalkWentBack(t *testing.T) {
	w := newWalk(t)
	newApp := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"GREETING": "hello", "API_KEY": "key-123456"}},
		"services": []map[string]any{{"name": "web", "kind": "web", "port": 8080}, {"name": "db", "kind": "data"}},
		"domains":  []map[string]any{{"name": "shop.example.test", "service": "web", "http": true}}}
	var plan apps.Plan
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	var dep apps.Deployment
	w.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)

	w.failNext()
	const E = "/v1/apps/shop/environments/production"
	var vars struct {
		Revision int `json:"revision"`
	}
	w.call("GET", E+"/variables", nil, nil, 200, &vars)
	w.call("PUT", E+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": "GREETING", "value": "hi"}}}, nil, 200, nil)
	w.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	w.call("POST", E+"/deployments?confirm="+plan.Confirm, nil, nil, 202, &dep)
	w.waitState(dep.ID, apps.StateWentBack)
	if site := w.launchSite(1); !strings.Contains(site, "_web_v2:8080") {
		t.Errorf("v2's launch took no site of v2: %q", site)
	}
	var a apps.App
	w.call("GET", "/v1/apps/shop", nil, nil, 200, &a)
	if a.Environments[0].Current != 1 {
		t.Fatalf("current after going back: %d", a.Environments[0].Current)
	}
	// The next deployment's site is built from the record: v3, and the
	// domain is still there.
	w.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	w.call("POST", E+"/deployments?confirm="+plan.Confirm, nil, nil, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)
	if site := w.launchSite(2); !strings.Contains(site, "shop.example.test") || !strings.Contains(site, "_web_v3:8080") {
		t.Errorf("site of v3: %q", site)
	}
}

// ---- the rig

var unlocked = map[string]string{"X-Walk-Unlocked": "yes"}

type walk struct {
	t    *testing.T
	h    http.Handler
	host *appstest.Host
	d    *apps.Daemon

	mu        sync.Mutex
	launches  [][]byte // stdin of each launch
	fates     map[int64]apps.State
	failOne   bool
	live      int      // the version whose containers run
	restarted []string // container ids the restart script got
	made      string
	dbs       map[string]bool
}

func newWalk(t *testing.T) *walk {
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
		Links:       func(string) apps.HostLink { return host },
		Registry:    reg,
		Unlocked:    isUnlocked,
	}
	dumpBytes := []byte(pgDump)
	parts := []daemon.Service{
		w.d,
		&proxy.Service{Apps: w.d, Unlocked: isUnlocked, Run: noRun{}, Resolver: fakeResolver{}, Dial: noDial, CertEvery: -1},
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

func (w *walk) call(method, path string, body any, headers map[string]string, want int, out any) {
	w.t.Helper()
	var in io.Reader = http.NoBody
	if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, in)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	if rec.Code != want {
		w.t.Fatalf("%s %s: %d %s (want %d)", method, path, rec.Code, rec.Body, want)
	}
	if rec.Code >= 400 {
		// Every error: a code, and a sentence.
		var e apps.ErrorAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Code == "" || !isSentence(e.Error) {
			w.t.Errorf("%s %s: error answer %s", method, path, rec.Body)
		}
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			w.t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body)
		}
	}
}

// stream reads an event stream for a moment.
func (w *walk) stream(path string) string {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil).WithContext(ctx))
	return rec.Body.String()
}

func (w *walk) waitState(id int64, want apps.State) {
	w.t.Helper()
	var d apps.Deployment
	waitFor(w.t, fmt.Sprintf("deployment %d %s", id, want), func() bool {
		w.call("GET", fmt.Sprintf("/v1/apps/deployments/%d", id), nil, nil, 200, &d)
		return apps.IsEnd(d.State)
	})
	if d.State != want {
		w.t.Fatalf("deployment %d: %s %s %s", id, d.State, d.Code, d.Error)
	}
}

// launchSite is the site file the i-th launch took to the host.
func (w *walk) launchSite(i int) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if i >= len(w.launches) {
		w.t.Fatalf("launch %d: only %d", i, len(w.launches))
	}
	in := string(w.launches[i])
	if j := strings.Index(in, "http://shop.example.test"); j >= 0 {
		return in[max(0, j-200):min(len(in), j+800)]
	}
	return ""
}

func (w *walk) failNext() {
	w.mu.Lock()
	w.failOne = true
	w.mu.Unlock()
}

func (w *walk) madeUp() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.made
}

var (
	idRE = regexp.MustCompile(`ferrybox-app-(\d+)-([a-z0-9]+)`)
	toRE = regexp.MustCompile(`(?m)^TO='?(\d+)`)
)

// answer sets the stand-in host's answers: the helper's scripts, Docker,
// and psql in the database's container.
func (w *walk) answer() {
	h := w.host
	h.On([]string{"sh", "-c"}, func(argv []string, stdin []byte) ([]byte, error) {
		script := argv[2]
		switch {
		case strings.Contains(script, "docker logs --follow"):
			return []byte("2026-12-29T10:00:00.000000000Z hello from web\n"), nil
		case strings.Contains(script, "MemAvailable"):
			return []byte("disk 10485760\nmem 2097152\narch aarch64\n"), nil
		case strings.Contains(script, "config --no-interpolate"):
			return stdin, nil // the file is written as compose's model already
		case strings.Contains(script, "systemd-run"):
			w.mu.Lock()
			w.launches = append(w.launches, stdin)
			m := idRE.FindStringSubmatch(script)
			var id int64
			fmt.Sscan(m[1], &id)
			w.fates[id] = apps.StateLive
			if w.failOne {
				w.fates[id], w.failOne = apps.StateWentBack, false
			}
			if mm := regexp.MustCompile(`DB_PASSWORD=([A-Za-z0-9]+)`).FindSubmatch(stdin); mm != nil {
				w.made = string(mm[1])
			}
			w.mu.Unlock()
			return []byte("ferrybox:started\n"), nil
		case strings.Contains(script, "ferrybox:units"):
			m := idRE.FindStringSubmatch(script)
			var id int64
			fmt.Sscan(m[1], &id)
			w.mu.Lock()
			fate := w.fates[id]
			to := 0
			for i := range w.launches {
				if t := toRE.FindSubmatch(w.launches[i]); t != nil && i == len(w.launches)-1 {
					fmt.Sscan(string(t[1]), &to)
				}
			}
			if fate == apps.StateLive && to > 0 {
				w.live = to
			}
			w.mu.Unlock()
			hs := apps.HostState{Format: apps.HostStateFormat, App: "shop", Environment: "production", Deployment: id, Run: m[2], State: fate}
			b, _ := json.Marshal(hs)
			log := "pull\nswitching\n" + string(fate) + "\n"
			return []byte("ferrybox:units inactive inactive\nferrybox:state " + string(b) + "\nferrybox:log " + fmt.Sprint(len(log)) + "\n" + log), nil
		case strings.Contains(script, `docker restart "$@"`):
			w.mu.Lock()
			w.restarted = append(w.restarted, argv[5:]...) // after sh -c SCRIPT sh OWNER
			w.mu.Unlock()
			return []byte("ferrybox:ok\n"), nil
		case strings.Contains(script, "flock -w 30 9 || ans busy"), strings.Contains(script, `: > "$d/stop"`):
			return []byte("ferrybox:ok\n"), nil
		}
		return nil, &apps.RunError{Argv: argv[:2], Code: 127, Stderr: "no answer for this script"}
	})
	webID, dbID := strings.Repeat("a", 64), strings.Repeat("b", 64)
	// docker ps with ops' format: one JSON object a line.
	h.On([]string{"docker", "ps"}, func([]string, []byte) ([]byte, error) {
		w.mu.Lock()
		v := w.live
		w.mu.Unlock()
		line := func(id, name, service, version string) string {
			b, _ := json.Marshal(map[string]string{"id": id, "names": name, "state": "running", "status": "Up 2 minutes",
				"app": "shop", "environment": "production", "service": service, "version": version})
			return string(b) + "\n"
		}
		return []byte(line(webID, fmt.Sprintf(apps.ContainerName, "shop", "production", "web", v), "web", fmt.Sprint(v)) +
			line(dbID, fmt.Sprintf(apps.DataContainer, "shop", "production", "db"), "db", "")), nil
	})
	h.On([]string{"docker", "inspect", "--type", "container"}, func(argv []string, _ []byte) ([]byte, error) {
		var out strings.Builder
		for _, a := range argv[6:] {
			fmt.Fprintf(&out, "%s %s\n", a, time.Now().UTC().Format(time.RFC3339Nano))
		}
		return []byte(out.String()), nil
	})
	h.On([]string{"docker", "stats"}, func(argv []string, _ []byte) ([]byte, error) {
		var out strings.Builder
		for _, a := range argv {
			if a == webID || a == dbID {
				fmt.Fprintf(&out, `{"ID":%q,"CPUPerc":"1.50%%","MemUsage":"20MiB / 1GiB"}`+"\n", a)
			}
		}
		return []byte(out.String()), nil
	})
	h.On([]string{"docker", "restart"}, func([]string, []byte) ([]byte, error) { return nil, nil })
	// The image's user (backup's exec user): the official image runs as root.
	h.On([]string{"docker", "inspect", "-f", "{{.Config.User}}"}, func([]string, []byte) ([]byte, error) { return []byte("\n"), nil })
	h.On([]string{"docker", "exec"}, func(argv []string, stdin []byte) ([]byte, error) {
		// docker exec [-i] C sh -c SCRIPT sh OP DB [MORE...]
		i := slices.Index(argv, "-c")
		op := argv[i+3]
		q := string(stdin)
		if op == "sqlas" { // the load role's password comes first
			_, q, _ = strings.Cut(q, "\n")
			op = "sql"
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		switch op {
		case "tool":
			return []byte("psql (PostgreSQL) 17.6\n"), nil
		case "free":
			return []byte("10737418240\n"), nil
		case "load":
			return nil, nil
		case "sql":
			switch {
			case strings.Contains(q, "SHOW server_version"):
				return []byte("17.6\n"), nil
			case strings.Contains(q, "SELECT datname FROM pg_database"):
				out := "app\n"
				for n := range w.dbs {
					if strings.HasPrefix(n, "app_") { // restores made beside it
						out += n + "\n"
					}
				}
				return []byte(out), nil
			case strings.Contains(q, "SELECT 1 FROM pg_database"):
				n := q[strings.Index(q, "'")+1 : strings.LastIndex(q, "'")]
				if w.dbs[n] {
					return []byte("1\n"), nil
				}
				return nil, nil
			case strings.Contains(q, "pg_get_userbyid"):
				return []byte("app\tUTF8\n"), nil
			case strings.HasPrefix(q, "CREATE DATABASE"):
				w.dbs[strings.Trim(strings.Fields(q)[2], `"`)] = true
				return nil, nil
			case strings.Contains(q, "pg_class"):
				return []byte("public.items\t2\t8192\nsize\t7000000\n"), nil
			}
			return nil, nil
		}
		return nil, &apps.RunError{Argv: argv, Code: 1, Stderr: "psql: no answer"}
	})
}

func hasContainer(a apps.App, service string) bool {
	for _, s := range a.Services {
		if s.Name == service && len(s.Containers) > 0 {
			return true
		}
	}
	return false
}

func hasVariable(p apps.Plan, name string) bool {
	for _, v := range p.Variables {
		if v.Name == name {
			return true
		}
	}
	return false
}

func serviceIndex(a apps.App, name string) int {
	for i, s := range a.Services {
		if s.Name == name {
			return i
		}
	}
	return 0
}

func isSentence(s string) bool {
	return s != "" && strings.ToUpper(s[:1]) == s[:1] && strings.ContainsAny(s[len(s)-1:], ".?!")
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type walkHost struct {
	ws string
	d  *db.DB
}

func (h walkHost) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.ws} }
func (h walkHost) DB() *db.DB                  { return h.d }
func (h walkHost) Logger() *slog.Logger        { return slog.New(slog.DiscardHandler) }

type backendStub struct{}

func (backendStub) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// noRun: Caddy's scripts are not needed in the walk (the helper loads the
// site); a check of the host's addresses gets no answer.
type noRun struct{}

func (noRun) Run(context.Context, string, string, []byte) (string, int, error) {
	return "", 0, errors.New("not in the walk")
}

type fakeResolver struct{}

func (fakeResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
}

func noDial(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("no network in tests")
}

// writeTemplate writes a saved template: a web service from a question's
// image and a PostgreSQL, from the fake registry.
func writeTemplate(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	compose := `{
  "services": {
    "web": {
      "image": "${IMAGE}",
      "environment": {"GREETING": "${GREETING}", "API_KEY": "${API_KEY}", "DATABASE_URL": "postgres://app:${DB_PASSWORD}@db:5432/app"},
      "healthcheck": {"test": ["CMD", "true"], "interval": "5s"}
    },
    "db": {
      "image": "registry.example.com/library/postgres:17",
      "environment": {"POSTGRES_USER": "app", "POSTGRES_PASSWORD": "${DB_PASSWORD}", "POSTGRES_DB": "app"},
      "volumes": [{"type": "volume", "source": "db-data", "target": "/var/lib/postgresql/data"}],
      "healthcheck": {"test": ["CMD", "true"], "interval": "5s"}
    }
  },
  "volumes": {"db-data": {}}
}`
	spec := `{
  "title": "Shop kit", "what": "A web app and its database.", "icon": "layers", "saved": true,
  "services": {"web": {"kind": "web", "port": 8080}, "db": {"kind": "data"}},
  "questions": [
    {"name": "IMAGE", "label": "Image", "type": "image", "default": "registry.example.com/example/web:2"},
    {"name": "GREETING", "label": "Greeting", "default": "hello"},
    {"name": "API_KEY", "label": "API key", "secret": true, "default": ""},
    {"name": "DB_PASSWORD", "label": "Database password", "secret": true, "made_up": true}
  ],
  "backup": [{"service": "db", "engine": "postgres"}],
  "about": {}
}`
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "template.json"), []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeRegistry answers any repository on registry.example.com with one
// image for amd64 and arm64.
func fakeRegistry(t *testing.T) *apps.Registry {
	t.Helper()
	blobs := map[string]string{}
	put := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		d := "sha256:" + hex.EncodeToString(sum[:])
		blobs[d] = s
		return d
	}
	const manifest, index = "application/vnd.oci.image.manifest.v1+json", "application/vnd.oci.image.index.v1+json"
	cfgAMD := put(`{"os":"linux","architecture":"amd64","config":{"ExposedPorts":{"8080/tcp":{}}}}`)
	cfgARM := put(`{"os":"linux","architecture":"arm64","config":{"ExposedPorts":{"8080/tcp":{}}}}`)
	mAMD := put(fmt.Sprintf(`{"mediaType":%q,"config":{"digest":%q},"layers":[{"size":100}]}`, manifest, cfgAMD))
	mARM := put(fmt.Sprintf(`{"mediaType":%q,"config":{"digest":%q},"layers":[{"size":90}]}`, manifest, cfgARM))
	idx := put(fmt.Sprintf(`{"mediaType":%q,"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},{"digest":%q,"platform":{"os":"linux","architecture":"arm64","variant":"v8"}}]}`, index, mAMD, mARM))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, rest, ok := strings.Cut(r.URL.Path, "/manifests/")
		if !ok {
			_, rest, ok = strings.Cut(r.URL.Path, "/blobs/")
		}
		if !ok {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		if !strings.HasPrefix(rest, "sha256:") {
			rest = idx
		}
		body, ok := blobs[rest]
		if !ok {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		w.Header().Set("Docker-Content-Digest", rest)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return &apps.Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL}}
}

const pgDump = `--
-- PostgreSQL database dump
--

-- Dumped from database version 17.2 (Debian 17.2-1)
-- Dumped by pg_dump version 17.2 (Debian 17.2-1)

SET statement_timeout = 0;
CREATE TABLE public.items (id integer, name text);
COPY public.items (id, name) FROM stdin;
1	one
2	two
\.

--
-- PostgreSQL database dump complete
--
`
