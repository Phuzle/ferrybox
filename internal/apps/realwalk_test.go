package apps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/backup"
	"github.com/Phuzle/ferrybox/internal/apps/ops"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
	"github.com/Phuzle/ferrybox/internal/apps/templates"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// TestRealWalk is TestWalk on a real host: the test server (a local
// container with systemd, sshd and Docker, as TestRealHelper uses), the
// daemon and its parts over ssh, real images, Caddy, and an HTTP-only
// domain. In the middle of the second deployment the daemon is stopped
// (its context ends, nothing of it says goodbye) and a new one is started
// on the same workspace: it finds the deployment and follows it to live.
//
//	FERRYBOX_APPS_TEST_SERVER=<container> go test -count=1 -v -run TestRealWalk ./internal/apps
//
// It needs the internet (images from Docker Hub). What it leaves on the
// server is its own: it switches the host off at the end.
func TestRealWalk(t *testing.T) {
	name := os.Getenv("FERRYBOX_APPS_TEST_SERVER")
	if name == "" {
		t.Skip("set FERRYBOX_APPS_TEST_SERVER to a running test container")
	}
	r := newRealWalk(t, name)
	r.start()

	// Use this host for apps: the check, then on with its token; the job's
	// steps show on Hosts until it is done.
	var hc proxy.HostCheck
	r.call("POST", "/v1/apps/hosts/walk-1/check", nil, nil, 200, &hc)
	if hc.Refused != "" || hc.Confirm == "" {
		t.Fatalf("host check: %+v", hc)
	}
	var job proxy.Job
	r.call("POST", "/v1/apps/hosts/walk-1/on?confirm="+hc.Confirm, nil, nil, 202, &job)
	r.waitHost(true)

	// New app from the saved template, with an HTTP-only domain.
	newApp := map[string]any{"name": "shop", "host": "walk-1",
		"source":   map[string]any{"kind": "template", "template": "walkshop", "answers": map[string]string{"GREETING": "hello"}},
		"services": []map[string]any{{"name": "web", "kind": "web", "port": 80}, {"name": "db", "kind": "data"}},
		"domains":  []map[string]any{{"name": "shop.walk.test", "service": "web", "http": true}},
	}
	var plan apps.Plan
	r.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	if plan.Refused != "" || plan.Confirm == "" || len(plan.Domains) != 1 {
		t.Fatalf("plan: %+v", plan)
	}
	var dep apps.Deployment
	r.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	r.waitState(dep.ID, apps.StateLive, 5*time.Minute)
	if got := r.site(); !strings.Contains(got, "Name: hello") {
		t.Fatalf("the domain serves %q", got)
	}
	var list apps.AppList
	waitFor(t, "the list's containers", func() bool {
		r.call("GET", "/v1/apps", nil, nil, 200, &list)
		return len(list.Apps) == 1 && hasContainer(list.Apps[0], "web")
	})

	// A variable changed, deployed, and the daemon stopped in the middle.
	const E = "/v1/apps/shop/environments/production"
	var vars struct {
		Revision int `json:"revision"`
	}
	r.call("GET", E+"/variables", nil, nil, 200, &vars)
	r.call("PUT", E+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": "GREETING", "value": "bye"}}}, nil, 200, &vars)
	r.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	if plan.Confirm == "" || plan.To == nil || plan.To.Number != 2 {
		t.Fatalf("plan of v2: %+v", plan)
	}
	r.call("POST", E+"/deployments?confirm="+plan.Confirm, nil, nil, 202, &dep)
	r.waitUntil("v2 to be under way", time.Minute, func() bool {
		var d apps.Deployment
		r.call("GET", fmt.Sprintf("/v1/apps/deployments/%d", dep.ID), nil, nil, 200, &d)
		return d.State != apps.StateWaiting && d.State != ""
	})
	var mid apps.Deployment
	r.call("GET", fmt.Sprintf("/v1/apps/deployments/%d", dep.ID), nil, nil, 200, &mid)
	t.Logf("daemon stopped with v2 at %s", mid.State)
	r.kill()
	r.start()
	r.waitState(dep.ID, apps.StateLive, 5*time.Minute)
	if got := r.site(); !strings.Contains(got, "Name: bye") {
		t.Fatalf("after the restart the domain serves %q", got)
	}

	// Logs, resources, restart.
	if body := r.stream(E + "/logs?service=web"); !strings.Contains(body, "data:") {
		t.Errorf("logs: %q", body)
	}
	var res struct {
		Containers []struct {
			Name   string `json:"name"`
			Memory int64  `json:"memory"`
		} `json:"containers"`
	}
	r.call("GET", E+"/resources", nil, nil, 200, &res)
	if len(res.Containers) < 2 || res.Containers[0].Memory == 0 {
		t.Errorf("resources: %+v", res)
	}
	var restarted ops.Restarted
	r.call("POST", E+"/services/web/restart", nil, nil, 200, &restarted)
	if restarted.Restarted != 1 {
		t.Errorf("restart: %+v", restarted)
	}
	r.waitUntil("the site after the restart", time.Minute, func() bool { return strings.Contains(r.site(), "Name: bye") })

	// Restore a dump beside the database in use.
	var ask apps.ErrorAnswer
	r.call("POST", E+"/databases/db/restore?snapshot=s1", nil, nil, 409, &ask)
	if ask.Code != "confirm_needed" || ask.Confirm == "" {
		t.Fatalf("restore ask: %+v", ask)
	}
	var rs struct {
		ID     int64  `json:"id"`
		State  string `json:"state"`
		Error  string `json:"error"`
		Tables []struct {
			Name   string `json:"name"`
			Backup int64  `json:"backup"`
		} `json:"tables"`
	}
	r.call("POST", E+"/databases/db/restore?snapshot=s1&confirm="+ask.Confirm, nil, nil, 202, &rs)
	r.waitUntil("the restore", 2*time.Minute, func() bool {
		r.call("GET", fmt.Sprintf("%s/databases/db/restore/%d", E, rs.ID), nil, nil, 200, &rs)
		return rs.State != "loading"
	})
	if rs.State != "ready" {
		t.Fatalf("restore: %+v", rs)
	}
	t.Logf("restore ready: %+v", rs.Tables)

	// Delete, then the host off.
	r.call("DELETE", "/v1/apps/shop", nil, nil, 409, &ask)
	r.call("DELETE", "/v1/apps/shop?confirm="+ask.Confirm, nil, nil, 204, nil)
	if left := strings.TrimSpace(r.exec("docker ps -aq --filter label=" + apps.LabelApp + "=shop")); left != "" {
		t.Errorf("containers left: %s", left)
	}
	r.call("DELETE", "/v1/apps/hosts/walk-1", nil, nil, 409, &ask)
	r.call("DELETE", "/v1/apps/hosts/walk-1?confirm="+ask.Confirm, nil, nil, 202, &job)
	r.waitHost(false)
}

type realWalk struct {
	t      *testing.T
	name   string
	ws     string
	remote keys.Remote
	sec    store.Store

	dbh    *db.DB
	h      http.Handler
	cancel context.CancelFunc
	stops  []func(context.Context) error
	// dead are the killed daemon's stops: its engine runs on (its context
	// is WithoutCancel, as serve gives it) until the test ends, writing
	// into a closed database, as a killed process would not.
	dead []func(context.Context) error
}

func newRealWalk(t *testing.T, name string) *realWalk {
	r := &realWalk{t: t, name: name, ws: t.TempDir(), sec: store.NewMemory()}
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "walk-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, _ := os.ReadFile(key + ".pub")
	r.exec("mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%s\\n' '" + strings.TrimSpace(string(pub)) + "' >> /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys")
	out, err := exec.Command("docker", "port", name, "22/tcp").Output()
	if err != nil {
		t.Fatalf("docker port: %v", err)
	}
	_, port, _ := strings.Cut(strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]), ":")
	f := strings.Fields(r.exec("cat /etc/ssh/ssh_host_ed25519_key.pub"))
	if err := os.WriteFile(filepath.Join(dir, "known_hosts"), []byte("[127.0.0.1]:"+port+" "+f[0]+" "+f[1]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The host is called walk-1, as an ssh configuration would name it.
	r.remote = keys.Remote{Args: []string{"-F", "/dev/null", "-o", "HostName=127.0.0.1", "-o", "User=root", "-p", port, "-i", key,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes", "-o", "UserKnownHostsFile=" + filepath.Join(dir, "known_hosts"),
		"-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "ConnectTimeout=5"}}
	writeRealTemplate(t, filepath.Join(r.ws, "templates", "walkshop"))
	t.Cleanup(func() {
		if r.cancel != nil {
			r.cancel()
			for i := len(r.stops) - 1; i >= 0; i-- {
				_ = r.stops[i](context.Background())
			}
		}
		for _, stop := range r.dead {
			_ = stop(context.Background())
		}
		if r.dbh != nil {
			r.dbh.Close()
		}
	})
	return r
}

// start starts the daemon and its parts on the workspace, as serve does.
func (r *realWalk) start() {
	t := r.t
	dbh, err := db.Open(context.Background(), r.ws)
	if err != nil {
		t.Fatal(err)
	}
	r.dbh = dbh
	// Unlocked as the walk says it, or as the screens do (their check
	// script sends the terminal key, TestRealWalkFinal).
	isUnlocked := func(q *http.Request) bool {
		return q.Header.Get("X-Walk-Unlocked") == "yes" || q.Header.Get("Ferrybox-Terminal-Key") == "walk-key"
	}
	remote := r.remote
	d := &apps.Daemon{OpenSecrets: func(string) (store.Store, error) { return r.sec, nil }, Remote: &remote, Unlocked: isUnlocked}
	dump := []byte(pgDump)
	parts := []daemon.Service{
		d,
		&proxy.Service{Apps: d, Unlocked: isUnlocked, SSHHosts: func() []string { return []string{"walk-1"} },
			Run: proxy.SSH{Remote: remote, Wait: 5 * time.Minute}, Resolver: fakeResolver{}, Internal: true, CertEvery: -1},
		&templates.Service{Apps: d},
		&ops.Service{Apps: d, Unlocked: isUnlocked},
		&backup.Service{Apps: d.Store, Link: func(host string) (apps.HostLink, error) { return d.HostLink(host), nil },
			Snapshots: func(_ context.Context, _ backup.Data, tag string) (backup.Opener, error) {
				if tag != "s1" {
					return nil, backup.ErrNotFound
				}
				return func(context.Context) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(dump)), nil }, nil
			}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.stops = cancel, nil
	var routes []api.Route
	for _, p := range parts {
		stop, err := p.Start(ctx, walkHost{ws: r.ws, d: dbh})
		if err != nil {
			t.Fatalf("%s: %v", p.Name(), err)
		}
		if stop != nil {
			r.stops = append(r.stops, stop)
		}
		routes = append(routes, p.(daemon.Router).Routes()...)
	}
	r.h = api.NewHTTPHandler(backendStub{}, routes...)
}

// kill ends the daemon as a killed process would: its context ends, no
// stop runs, its database handle goes.
func (r *realWalk) kill() {
	r.cancel()
	r.dead = append(r.dead, r.stops...)
	r.cancel, r.stops = nil, nil
	r.dbh.Close()
	r.dbh = nil
	time.Sleep(time.Second)
}

func (r *realWalk) call(method, path string, body any, headers map[string]string, want int, out any) {
	r.t.Helper()
	var in io.Reader = http.NoBody
	if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	q := httptest.NewRequest(method, path, in)
	for k, v := range headers {
		q.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, q)
	if rec.Code != want {
		r.t.Fatalf("%s %s: %d %s (want %d)", method, path, rec.Code, rec.Body, want)
	}
	if rec.Code >= 400 {
		var e apps.ErrorAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Code == "" || !isSentence(e.Error) {
			r.t.Errorf("%s %s: error answer %s", method, path, rec.Body)
		}
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			r.t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body)
		}
	}
}

func (r *realWalk) stream(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil).WithContext(ctx))
	return rec.Body.String()
}

func (r *realWalk) waitUntil(what string, d time.Duration, ok func() bool) {
	r.t.Helper()
	end := time.Now().Add(d)
	for !ok() {
		if time.Now().After(end) {
			r.t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(time.Second)
	}
}

func (r *realWalk) waitState(id int64, want apps.State, d time.Duration) {
	r.t.Helper()
	var dep apps.Deployment
	r.waitUntil(fmt.Sprintf("deployment %d", id), d, func() bool {
		r.call("GET", fmt.Sprintf("/v1/apps/deployments/%d", id), nil, nil, 200, &dep)
		return apps.IsEnd(dep.State)
	})
	if dep.State != want {
		var part apps.LogPartAnswer
		r.call("GET", fmt.Sprintf("/v1/apps/deployments/%d/log?offset=0", id), nil, nil, 200, &part)
		r.t.Fatalf("deployment %d: %s %s %s\n%s", id, dep.State, dep.Code, dep.Error, part.Text)
	}
}

func (r *realWalk) waitHost(on bool) {
	r.t.Helper()
	var rows struct {
		Hosts []proxy.HostRow `json:"hosts"`
	}
	r.waitUntil(fmt.Sprintf("the host on=%v", on), 5*time.Minute, func() bool {
		r.call("GET", "/v1/apps/hosts", nil, nil, 200, &rows)
		for _, h := range rows.Hosts {
			if h.Host.Host == "walk-1" && h.Job != nil && h.Job.State == proxy.JobFailed {
				r.t.Fatalf("host job failed: %+v", h.Job)
			}
			if h.Host.Host == "walk-1" && h.On == on && (h.Job == nil || h.Job.State == proxy.JobDone) {
				return true
			}
		}
		return false
	})
}

// site asks Caddy on the host for the domain, over plain HTTP.
func (r *realWalk) site() string { return r.siteOf("shop.walk.test") }

func (r *realWalk) siteOf(domain string) string {
	out, _ := exec.Command("docker", "exec", r.name, "curl", "-s", "-m", "5", "-H", "Host: "+domain, "http://127.0.0.1/").CombinedOutput()
	return string(out)
}

func (r *realWalk) exec(script string) string {
	r.t.Helper()
	out, err := exec.Command("docker", "exec", r.name, "sh", "-c", script).CombinedOutput()
	if err != nil {
		r.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

// writeRealTemplate: whoami says its name (the GREETING variable), and a
// Postgres with a made-up password.
func writeRealTemplate(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	compose := `{
  "services": {
    "web": {
      "image": "${IMAGE}",
      "environment": {"WHOAMI_NAME": "${GREETING}"}
    },
    "db": {
      "image": "postgres:17-alpine",
      "environment": {"POSTGRES_USER": "app", "POSTGRES_PASSWORD": "${DB_PASSWORD}", "POSTGRES_DB": "app"},
      "volumes": [{"type": "volume", "source": "db-data", "target": "/var/lib/postgresql/data"}],
      "healthcheck": {"test": ["CMD", "pg_isready", "-U", "app", "-d", "app"], "interval": "2s", "retries": 30}
    }
  },
  "volumes": {"db-data": {}}
}`
	spec := `{
  "title": "Walk shop", "what": "whoami and its database.", "icon": "layers", "saved": true,
  "services": {"web": {"kind": "web", "port": 80}, "db": {"kind": "data"}},
  "questions": [
    {"name": "IMAGE", "label": "Image", "type": "image", "default": "traefik/whoami:v1.10.3"},
    {"name": "GREETING", "label": "Greeting", "default": "hello"},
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
