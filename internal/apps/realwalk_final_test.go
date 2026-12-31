package apps_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
)

// TestRealWalkFinal is the round's last walk on the test server (T-122):
//
//   - what the screens send: dev/apps-check.ts, the calls of api.ts with
//     the screens' own bodies, against this daemon on the real host;
//
//   - group a: a Caddy load that was cut off is undone first; a domain added
//     to a running app joins Caddy to its network; a site file that can't be
//     copied fails the deployment (the cp check); Take adopts what runs and
//     loads its site itself; back from a first deployment its site goes; a
//     later way back takes site.back.caddy; delete disconnects Caddy;
//
//   - group b: a swap cut off in the middle is "unknown", then the state the
//     host says.
//
//     FERRYBOX_APPS_TEST_SERVER=<container> go test -count=1 -v -run TestRealWalkFinal ./internal/apps
//
// What it leaves on the server is its own: it switches the host off at the end.
func TestRealWalkFinal(t *testing.T) {
	name := os.Getenv("FERRYBOX_APPS_TEST_SERVER")
	if name == "" {
		t.Skip("set FERRYBOX_APPS_TEST_SERVER to a running test container")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("no bun")
	}
	r := newRealWalk(t, name)
	r.start()
	r.exec("docker pull -q traefik/whoami:v1.10.3 >/dev/null && docker pull -q postgres:17-alpine >/dev/null")

	var hc proxy.HostCheck
	r.call("POST", "/v1/apps/hosts/walk-1/check", nil, nil, 200, &hc)
	var job proxy.Job
	r.call("POST", "/v1/apps/hosts/walk-1/on?confirm="+hc.Confirm, nil, nil, 202, &job)
	r.waitHost(true)

	// ---- What the screens send, on the real host.
	t.Run("screens", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { r.h.ServeHTTP(w, q) }))
		defer srv.Close()
		cmd := exec.CommandContext(t.Context(), bun, "--no-install", "dev/apps-check.ts")
		cmd.Dir = filepath.Join("..", "..", "web")
		cmd.Env = append(os.Environ(), "BASE="+srv.URL, "HOST=walk-1", "TEMPLATE=walkshop", `ANSWERS={"GREETING":"hello"}`, "KEY=walk-key", "DOWN=")
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatalf("the screens' calls: %v", err)
		}
	})

	// ---- An app without a domain; Caddy is not on its network.
	const E = "/v1/apps/shop/environments/production"
	const net = "fbx_shop_production"
	newApp := map[string]any{"name": "shop", "host": "walk-1",
		"source":   map[string]any{"kind": "template", "template": "walkshop", "answers": map[string]string{"GREETING": "hello"}},
		"services": []map[string]any{{"name": "web", "kind": "web", "port": 80}, {"name": "db", "kind": "data"}},
	}
	var plan apps.Plan
	r.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	var dep apps.Deployment
	r.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	r.waitState(dep.ID, apps.StateLive, 5*time.Minute)
	if r.caddyOn(net) {
		t.Log("Caddy is on the network before any domain")
	}

	// ---- A load cut off: .old left with a ghost site beside. The next load
	// (the domain added below) undoes it first.
	r.exec(`cd /opt/ferrybox/caddy && cp -a sites .old && printf 'ghost.walk.test:80 {\n\trespond "ghost"\n}\n' > sites/ghost.caddy`)

	// ---- A domain added to the running app works at once.
	r.call("POST", E+"/domains", map[string]any{"name": "shop.walk.test", "service": "web", "http": true}, unlocked, 201, nil)
	r.waitUntil("the added domain to serve", time.Minute, func() bool { return strings.Contains(r.site(), "Name: hello") })
	if !r.caddyOn(net) {
		t.Errorf("Caddy is not on %s after the domain", net)
	}
	if left := r.exec(`cd /opt/ferrybox/caddy && ls -a; ls sites`); strings.Contains(left, ".old") || strings.Contains(left, "ghost") {
		t.Errorf("the cut load was not undone: %s", left)
	}
	if got := r.siteOf("ghost.walk.test"); strings.Contains(got, "ghost") {
		t.Errorf("the ghost site serves: %q", got)
	}

	// ---- The cp check: the site file can't be put in place, so the
	// deployment does not end live and the site stays on the old version.
	r.exec("mkdir /opt/ferrybox/caddy/sites/shop.production.caddy.new")
	v := r.deploy(E, "two")
	r.waitEnd(v.ID, 5*time.Minute)
	got := r.get(v.ID)
	t.Logf("with a site that can't be copied: %s %s %s", got.State, got.Code, got.Error)
	if got.State == apps.StateLive {
		t.Errorf("live with a site that was never put in place")
	}
	r.exec("rm -rf /opt/ferrybox/caddy/sites/shop.production.caddy.new")
	if got.State == apps.StateBroken {
		// The stand-in for a full disk stayed, so the way back could not
		// put the old site in either. Stop, in a later run, takes
		// site.back.caddy built from the record.
		r.goBack(t, got)
	}
	r.waitUntil("the old site", time.Minute, func() bool { return strings.Contains(r.site(), "Name: hello") })

	// ---- Take adopts what runs, and loads its site itself (the helper's
	// reload was killed too: T-122 second a3). The helper is killed while Caddy hangs,
	// after the new containers started, before the current link moved.
	v3 := r.stalled(E, "three")
	var ask apps.ErrorAnswer
	r.call("POST", fmt.Sprintf("/v1/apps/deployments/%d/take", v3.ID), nil, nil, 409, &ask)
	t.Logf("take says: %s", ask.Error)
	want := fmt.Sprintf("Version %d runs", v3.To)
	if !strings.Contains(ask.Error, want) {
		t.Errorf("take: %q, want %q", ask.Error, want)
	}
	var taken apps.Deployment
	r.call("POST", fmt.Sprintf("/v1/apps/deployments/%d/take?confirm=%s", v3.ID, ask.Confirm), nil, nil, 200, &taken)
	var app apps.App
	r.call("GET", "/v1/apps/shop", nil, nil, 200, &app)
	if app.Environments[0].Current != v3.To {
		t.Errorf("after take the current version is %d, want %d", app.Environments[0].Current, v3.To)
	}
	r.waitUntil("the taken version to serve", time.Minute, func() bool { return strings.Contains(r.site(), "Name: three") })

	// ---- A later way back takes site.back.caddy, built from the record.
	v4 := r.stalled(E, "four")
	r.goBack(t, v4)
	r.waitUntil("version three again", time.Minute, func() bool { return strings.Contains(r.site(), "Name: three") })

	// ---- A swap cut off: the swap script is frozen and its ssh dropped.
	r.cutSwap(t, E)

	// ---- Back from a first deployment (T-122 second a4): a new app with a
	// domain, its first deployment stalled after its site was put in place,
	// then Stop: nothing serves, so its site goes.
	first := map[string]any{"name": "first", "host": "walk-1",
		"source":   map[string]any{"kind": "template", "template": "walkshop", "answers": map[string]string{"GREETING": "first"}},
		"services": []map[string]any{{"name": "web", "kind": "web", "port": 80}, {"name": "db", "kind": "data"}},
		"domains":  []map[string]any{{"name": "first.walk.test", "service": "web", "http": true}},
	}
	f1 := r.stall("first", func() apps.Deployment {
		var p apps.Plan
		r.call("POST", "/v1/apps/check", first, unlocked, 200, &p)
		var d apps.Deployment
		r.call("POST", "/v1/apps?confirm="+p.Confirm, first, unlocked, 202, &d)
		d.To = 1
		return d
	})
	var fb apps.Deployment
	r.call("POST", fmt.Sprintf("/v1/apps/deployments/%d/stop", f1.ID), nil, nil, 200, &fb)
	r.waitUntil("the first deployment's way back", 5*time.Minute, func() bool {
		g := r.get(f1.ID)
		return apps.IsEnd(g.State) && (g.State != f1.State || g.Code != f1.Code)
	})
	g := r.get(f1.ID)
	t.Logf("back from a first deployment: %s %s %s", g.State, g.Code, g.Error)
	if files := r.exec("ls /opt/ferrybox/caddy/sites/"); strings.Contains(files, "first.production.caddy") {
		t.Errorf("the site of a first deployment that went back stays: %s", files)
	}
	if got := r.siteOf("first.walk.test"); strings.Contains(got, "Name:") {
		t.Errorf("first.walk.test still serves: %q", got)
	}
	r.call("DELETE", "/v1/apps/first?volume=db-data", nil, nil, 409, &ask)
	r.call("DELETE", "/v1/apps/first?volume=db-data&confirm="+ask.Confirm, nil, nil, 204, nil)

	// ---- Delete with a cut load's .old that holds the app's site (T-122
	// second a6): the site goes from both, so no later load brings it back.
	r.exec("cd /opt/ferrybox/caddy && cp -a sites .old")

	// ---- Delete: Caddy leaves the network, and the network goes.
	r.call("DELETE", "/v1/apps/shop?volume=db-data", nil, nil, 409, &ask)
	r.call("DELETE", "/v1/apps/shop?volume=db-data&confirm="+ask.Confirm, nil, nil, 204, nil)
	if r.caddyOn(net) {
		t.Errorf("Caddy is still on %s after the delete", net)
	}
	if nets := r.exec("docker network ls --format '{{.Name}}'"); strings.Contains(nets, net) {
		t.Errorf("the network is left: %s", nets)
	}
	if left := r.exec("ls /opt/ferrybox/caddy/sites /opt/ferrybox/caddy/.old 2>/dev/null; true"); strings.Contains(left, "shop.production.caddy") {
		t.Errorf("the deleted app's site is left (sites or .old): %s", left)
	}

	r.call("DELETE", "/v1/apps/hosts/walk-1", nil, nil, 409, &ask)
	r.call("DELETE", "/v1/apps/hosts/walk-1?confirm="+ask.Confirm, nil, nil, 202, &job)
	r.waitHost(false)
}

// goBack stops d (broken, or unknown with helper_gone): a new run of the
// same deployment brings FROM back, with site.back.caddy from the record.
func (r *realWalk) goBack(t *testing.T, d apps.Deployment) {
	t.Helper()
	var back apps.Deployment
	r.call("POST", fmt.Sprintf("/v1/apps/deployments/%d/stop", d.ID), nil, nil, 200, &back)
	r.waitUntil("the way back to end", 5*time.Minute, func() bool {
		g := r.get(d.ID)
		return apps.IsEnd(g.State) && (g.State != d.State || g.Code != d.Code)
	})
	g := r.get(d.ID)
	t.Logf("the way back of deployment %d: %s %s %s", d.ID, g.State, g.Code, g.Error)
	if g.State != apps.StateWentBack {
		t.Errorf("the way back ended %s", g.State)
	}
	if files := r.exec(fmt.Sprintf("ls /opt/ferrybox/apps/shop/production/deployments/%d/ || true", d.ID)); !strings.Contains(files, "site.back.caddy") {
		t.Errorf("no site.back.caddy in the deployment's folder: %s", files)
	}
}

func (r *realWalk) caddyOn(net string) bool {
	out, _ := exec.Command("docker", "exec", r.name, "docker", "inspect", "--format", "{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", apps.CaddyName).CombinedOutput()
	return slices.Contains(strings.Fields(string(out)), net)
}

func (r *realWalk) get(id int64) apps.Deployment {
	var d apps.Deployment
	r.call("GET", fmt.Sprintf("/v1/apps/deployments/%d", id), nil, nil, 200, &d)
	return d
}

func (r *realWalk) waitEnd(id int64, d time.Duration) {
	r.t.Helper()
	r.waitUntil(fmt.Sprintf("deployment %d to end", id), d, func() bool { return apps.IsEnd(r.get(id).State) })
}

// deploy sets GREETING and deploys; it answers the deployment as started.
func (r *realWalk) deploy(E, greeting string) apps.Deployment {
	r.t.Helper()
	var vars struct {
		Revision int `json:"revision"`
	}
	r.call("GET", E+"/variables", nil, nil, 200, &vars)
	r.call("PUT", E+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": "GREETING", "value": greeting}}}, nil, 200, &vars)
	var plan apps.Plan
	r.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	if plan.Confirm == "" || plan.To == nil {
		r.t.Fatalf("plan: %+v", plan)
	}
	var d apps.Deployment
	r.call("POST", E+"/deployments?confirm="+plan.Confirm, nil, nil, 202, &d)
	d.To = plan.To.Number
	return d
}

// stalled deploys greeting with Caddy's process stopped, so the helper
// hangs in its reload after the new containers run; then the helper's unit
// is killed and Caddy goes on. The deployment is unknown (helper_gone).
func (r *realWalk) stalled(E, greeting string) apps.Deployment {
	r.t.Helper()
	return r.stall("shop", func() apps.Deployment { return r.deploy(E, greeting) })
}

// stall runs start with Caddy's process stopped, so the helper hangs in its
// reload once the new containers run; then it kills the helper's unit and
// the reload, so the new site is never loaded by the helper, and lets Caddy
// go on. The deployment is unknown (helper_gone).
func (r *realWalk) stall(app string, start func() apps.Deployment) apps.Deployment {
	r.t.Helper()
	// From the server, not inside Caddy's container: there it is PID 1,
	// which takes no SIGSTOP from its own namespace.
	r.exec("kill -STOP $(docker inspect -f '{{.State.Pid}}' " + apps.CaddyName + ")")
	d := start()
	r.waitUntil("the new version to run", 3*time.Minute, func() bool {
		out := r.exec(fmt.Sprintf("docker ps -q --filter label=%s=%s --filter label=com.phuzle.ferrybox.version=%d", apps.LabelApp, app, d.To))
		return strings.TrimSpace(out) != ""
	})
	time.Sleep(3 * time.Second) // into caddy_new's reload
	r.exec("for u in $(systemctl list-units --plain --no-legend 'ferrybox-app-*' | awk '{print $1}'); do systemctl kill -s KILL \"$u\" || true; done")
	// The reload it started inside Caddy's container goes too.
	r.exec(`for p in $(ps -eo pid=,args= | awk '/caddy reload/ && !/awk/ {print $1}'); do kill -9 "$p"; done; true`)
	r.exec("kill -CONT $(docker inspect -f '{{.State.Pid}}' " + apps.CaddyName + ")")
	r.waitUntil(fmt.Sprintf("deployment %d to be unknown", d.ID), 2*time.Minute, func() bool { return r.get(d.ID).State == apps.StateUnknown })
	got := r.get(d.ID)
	r.t.Logf("stalled deployment %d (version %d): %s %s %s", d.ID, d.To, got.State, got.Code, got.Error)
	return got
}

// cutSwap loads s1 beside the database, starts the swap, freezes the swap
// script when its marker appears, and drops every ssh session of the host.
// The restore must say unknown, and after the script goes on, a state the
// host can tell.
func (r *realWalk) cutSwap(t *testing.T, E string) {
	var ask apps.ErrorAnswer
	r.call("POST", E+"/databases/db/restore?snapshot=s1", nil, nil, 409, &ask)
	var rs struct {
		ID       int64  `json:"id"`
		State    string `json:"state"`
		Progress any    `json:"progress"`
		Error    string `json:"error"`
	}
	r.call("POST", E+"/databases/db/restore?snapshot=s1&confirm="+ask.Confirm, nil, nil, 202, &rs)
	rpath := fmt.Sprintf("%s/databases/db/restore/%d", E, rs.ID)
	r.waitUntil("the restore", 2*time.Minute, func() bool {
		rs.Progress, rs.Error = nil, ""
		r.call("GET", rpath, nil, nil, 200, &rs)
		return rs.State != "loading"
	})
	if rs.State != "ready" {
		t.Fatalf("restore: %+v", rs)
	}
	r.call("POST", rpath+"/swap", nil, nil, 409, &ask)
	// The host's lock is held here first, so the swap writes its marker and
	// waits: a moment to freeze it in, whatever the speed of the host.
	if out, err := exec.Command("docker", "exec", "-d", r.name, "sh", "-c", "echo $$ >/tmp/walk-lock.pid; exec flock -o "+apps.HostLock+" sleep 300").CombinedOutput(); err != nil {
		t.Fatalf("hold the lock: %v %s", err, out)
	}
	r.waitUntil("the lock held", 10*time.Second, func() bool { return strings.TrimSpace(r.exec("cat /tmp/walk-lock.pid 2>/dev/null || true")) != "" })
	var wg sync.WaitGroup
	wg.Go(func() {
		q := httptest.NewRequest("POST", rpath+"/swap?confirm="+ask.Confirm, http.NoBody)
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, q)
		t.Logf("the swap answered %d %s", rec.Code, rec.Body)
	})
	var pid string
	r.waitUntil("the swap's marker", time.Minute, func() bool {
		pid = strings.TrimSpace(r.exec("for f in $(find " + path.Dir(apps.HostLock) + ` -maxdepth 1 -name '.swap-*' ! -name '*.stopped' 2>/dev/null); do cat "$f"; done | head -n 1`))
		return pid != ""
	})
	r.exec("kill -STOP " + pid + " 2>/dev/null || true")
	// Every ssh session of the host drops (the daemon's are the only ones).
	r.exec(`for p in $(ps -eo pid=,args= | awk '/sshd: root/ && !/awk/ {print $1}'); do kill -9 "$p" 2>/dev/null; done; true`)
	// The lock goes; the frozen swap still holds its marker.
	r.exec("p=$(cat /tmp/walk-lock.pid); kill $(ps -o pid= --ppid $p) $p; rm -f /tmp/walk-lock.pid")
	var seen []string
	r.waitUntil("unknown", 2*time.Minute, func() bool {
		rs.Progress, rs.Error = nil, ""
		r.call("GET", rpath, nil, nil, 200, &rs)
		if len(seen) == 0 || seen[len(seen)-1] != rs.State {
			seen = append(seen, rs.State)
		}
		return rs.State == "unknown"
	})
	t.Logf("unknown says: %s", rs.Error)
	r.exec("kill -CONT " + pid + " 2>/dev/null || true")
	r.waitUntil("a state the host can tell", 4*time.Minute, func() bool {
		rs.Progress, rs.Error = nil, ""
		r.call("GET", rpath, nil, nil, 200, &rs)
		if seen[len(seen)-1] != rs.State {
			seen = append(seen, rs.State)
		}
		return rs.State != "unknown"
	})
	wg.Wait()
	b, _ := json.Marshal(rs)
	t.Logf("the cut swap: states %v, last %s", seen, b)
	if rs.State != "swapped" && rs.State != "ready" {
		t.Errorf("after the cut swap: %s", b)
	}
	// The app runs either way.
	r.waitUntil("the site after the swap", time.Minute, func() bool { return strings.Contains(r.site(), "Name: three") })
}
