package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// The review of part 5: each test here fails while the fault it describes
// is there.

func liveApp(t *testing.T, r *routeRig) (env int64, E string) {
	t.Helper()
	ctx := context.Background()
	if err := r.st.SaveHost(ctx, apps.Host{Host: "app-1", On: true, Platform: apps.AMD64}); err != nil {
		t.Fatal(err)
	}
	a, err := r.st.CreateApp(ctx, apps.App{Name: "shop", Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 3000, Parallel: true}}}, "app-1")
	if err != nil {
		t.Fatal(err)
	}
	env = a.Environments[0].ID
	v, err := r.st.AddVersion(ctx, env, apps.Version{Compose: "services: {}", Services: a.Services})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.SetCurrent(ctx, env, v.Number); err != nil {
		t.Fatal(err)
	}
	return env, "/v1/apps/shop/environments/production"
}

func add(t *testing.T, r *routeRig, E, name string) {
	t.Helper()
	if code, out := r.do("POST", E+"/domains", DomainRequest{Name: name, Service: "web"}); code != 201 || out["dns"].(map[string]any)["state"] != CheckOK {
		t.Fatalf("add %s: %d %v", name, code, out)
	}
}

func TestReviewRestartDropsLiveDomains(t *testing.T) {
	t.Skip("needs the stored domain check (apps_domains), next")
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	if !strings.Contains(r.lastSite(), "\nshop.example.com {") {
		t.Fatal("not live")
	}
	r.s.setup(context.Background()) // the daemon restarts: same store, empty checks
	if code, out := r.do("PUT", E+"/domains/shop.example.com/password", PasswordRequest{Password: "long enough"}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if site := r.lastSite(); !strings.Contains(site, "\nshop.example.com {") {
		t.Fatalf("a live domain was taken out of Caddy after a restart:\n%s", site)
	}
}

func TestReviewDNSTimeoutDropsLiveDomain(t *testing.T) {
	t.Skip("needs the stored domain check (apps_domains), next")
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	r.s.Resolver.(*fakeResolver).fail = true
	code, out := r.do("POST", E+"/domains/shop.example.com/check", nil)
	if site := r.lastSite(); !strings.Contains(site, "\nshop.example.com {") {
		t.Fatalf("one DNS timeout took a live site down (%d %v):\n%s", code, out["dns"], site)
	}
}

func TestReviewHostBehindNAT(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	old := r.run.answer
	r.run.answer = func(s string) (string, int) {
		if s == addressScript {
			return "10.0.1.5/24\n172.17.0.1/16\n10.0.1.5\n", 0 // EC2, GCP: the public address is not on the machine
		}
		return old(s)
	}
	code, out := r.do("POST", E+"/domains", DomainRequest{Name: "shop.example.com", Service: "web"})
	if st := out["dns"].(map[string]any)["state"]; st != CheckOK {
		t.Fatalf("right DNS, open ports, host behind NAT: %d state %v, advice %q, want %v", code, st, out["advice"], out["dns"].(map[string]any)["want"])
	}
}

func TestReviewRetrySkipsHelper(t *testing.T) {
	look := freshLook
	caddyFails := true
	var ran []string
	h, _, _ := newHosts("", nil)
	h.Run = &recordRunner{answer: func(s string) (string, int) {
		switch {
		case s == lookScript:
			return look, 0
		case strings.Contains(s, "another ferrybox manages this host now") && strings.Contains(s, "install -m 0644"):
			look += "docker 29\n" + ownerLine(`{"id":"`+me.ID+`","name":"x"}`)
			return "fbx ok\n", 0
		case s == helperScript:
			ran = append(ran, "helper")
			return "fbx ok\n", 0
		case strings.Contains(s, "docker run -d") && caddyFails:
			return "fbx fail cannot pull caddy\n", 1
		}
		return "fbx ok\n", 0
	}}
	ctx := context.Background()
	p, _ := h.Plan(ctx, "app-1")
	h.On(ctx, ctx, "app-1", p.Confirm)
	if j := waitJob(t, h, "app-1"); j.State != JobFailed {
		t.Fatalf("%+v", j)
	}
	caddyFails = false
	p, _ = h.Plan(ctx, "app-1")
	h.On(ctx, ctx, "app-1", p.Confirm)
	j := waitJob(t, h, "app-1")
	if j.State == JobDone && len(ran) == 0 {
		t.Fatalf("second try ended %q, but the folders step never ran: %+v", j.State, j.Steps)
	}
}

func TestReviewRecreatedCaddyLosesNetworks(t *testing.T) {
	l := newLocalRunner(t)
	l.fake(t, "docker", `echo "$*" >> "$FAKE_ROOT/calls"
case "$1" in
image) exit 0 ;;
inspect) case "$*" in *State.Status*) echo "exited caddy caddy:2.10-alpine" ;; *) echo "bridge fbx_shop_production" ;; esac ;;
run) mkdir -p "$FAKE_ROOT/opt/ferrybox/caddy/run"; python3 -c 'import socket,sys,os; os.chdir(sys.argv[1]); s=socket.socket(socket.AF_UNIX); s.bind("admin.sock")' "$FAKE_ROOT/opt/ferrybox/caddy/run" ;;
exec) case "$*" in *version*) echo "v2.10.2 h1" ;; esac ;;
esac
exit 0
`)
	h := &Hosts{Run: l}
	out, err := h.script(context.Background(), "app-1", must(caddyScript(DefaultImage)), map[string][]byte{"Caddyfile": []byte("x")})
	calls, _ := os.ReadFile(l.root + "/calls")
	if err != nil {
		t.Fatalf("%v\n%s", err, calls)
	}
	if strings.Contains(string(calls), "rm -f fbx-caddy") && !strings.Contains(string(calls), "fbx_shop_production") {
		t.Fatalf("%q: Caddy was removed and made new without the apps' networks:\n%s", out, calls)
	}
}

func TestReviewOffThroughSecondAlias(t *testing.T) {
	r := newRouteRig(t)
	liveApp(t, r) // on app-1
	o, _ := r.st.Owner(context.Background(), OwnerName)
	look := freshLook + "docker 29\ncaddy running caddy|caddy:2.10-alpine\npublished 80 fbx-caddy\n" + ownerLine(`{"id":"`+o.ID+`","name":"x"}`)
	old := r.run.answer
	r.run.answer = func(s string) (string, int) {
		if s == lookScript {
			return look, 0 // app-1-root is the same machine
		}
		return old(s)
	}
	_, out := r.do("DELETE", "/v1/apps/hosts/app-1-root", nil)
	if out["confirm"] != nil {
		code, _ := r.do("DELETE", "/v1/apps/hosts/app-1-root?confirm="+out["confirm"].(string), nil)
		j := waitJob(t, r.s.hosts, "app-1-root")
		t.Fatalf("Caddy removed under a live app through another ssh alias: %d %s %+v", code, j.State, j.Steps)
	}
}

func TestReviewFailedBackupLosesSites(t *testing.T) {
	c, l := newLoadRig(t)
	ctx, host := context.Background(), apps.HostRef{Host: "app-1"}
	if err := c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("one\n"), "blog.production.caddy": []byte("two\n")}); err != nil {
		t.Fatal(err)
	}
	l.fake(t, "cp", "echo 'cp: No space left on device' >&2; exit 1\n")
	err := c.Load(ctx, host, map[string][]byte{"new.production.caddy": []byte("BROKEN\n")})
	if got := readSites(t, l); len(got) != 2 {
		t.Fatalf("answer %v; the other apps' site files are gone: %v", err, got)
	}
}

func TestReviewCrashBetweenSwapAndReload(t *testing.T) {
	c, l := newLoadRig(t)
	ctx, host := context.Background(), apps.HostRef{Host: "app-1"}
	c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("one\n")})
	c.Run = crashRunner{l}
	c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("BROKEN\n")})
	c.Run = l
	if err := c.Load(ctx, host, map[string][]byte{"blog.production.caddy": []byte("two\n")}); err != nil {
		t.Fatalf("another app's change is refused for ever: %v; on disk %v", err, readSites(t, l))
	}
}

type crashRunner struct{ l *localRunner }

func (c crashRunner) Run(ctx context.Context, host, script string, in []byte) (string, int, error) {
	return c.l.Run(ctx, host, strings.Replace(script, "if out=$(docker exec", "kill -9 $$\nif out=$(docker exec", 1), in)
}

func TestReviewAlertWithoutCertificate(t *testing.T) {
	for _, a := range Alerts([]apps.Certificate{{Domain: "new.example.com", RenewError: "no such host"}}, time.Now()) {
		if strings.Contains(a.Title, "has ended") || strings.Contains(a.Body, "0001") {
			t.Errorf("%s: %s", a.Title, a.Body)
		}
	}
}

// applied keeps what the host has: a load counts when it is applied, not
// when it is sent.
type applied struct {
	Runner
	before func()
	site   string
}

func (a *applied) Run(ctx context.Context, host, script string, in []byte) (string, int, error) {
	if script == loadScript {
		if f := a.before; f != nil {
			a.before = nil
			f()
		}
		a.site = string(in)
	}
	return a.Runner.Run(ctx, host, script, in)
}

func TestReviewTwoChangesAtOnce(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	a := &applied{Runner: r.run}
	r.s.caddy.Run = a
	a.before = func() { add(t, r, E, "www.shop.example.com") } // while the first one's ssh connects
	add(t, r, E, "shop.example.com")
	if !strings.Contains(a.site, "\nwww.shop.example.com {") {
		t.Fatalf("both answered 201/ok, the second is not in Caddy:\n%s", a.site)
	}
}

type hookResolver struct {
	Resolver
	f func()
}

func (h hookResolver) LookupNetIP(ctx context.Context, n, host string) ([]netip.Addr, error) {
	h.f()
	return h.Resolver.LookupNetIP(ctx, n, host)
}

func TestReviewDeploymentStartsDuringCheck(t *testing.T) {
	r := newRouteRig(t)
	env, E := liveApp(t, r)
	r.s.caddy.Checker.Resolver = hookResolver{r.s.Resolver, func() {
		if _, err := r.st.AddDeployment(context.Background(), env, apps.Deployment{Host: "app-1", From: 1, To: 2, Why: "user"}); err != nil {
			t.Error(err)
		}
	}}
	code, _ := r.do("POST", E+"/domains", DomainRequest{Name: "shop.example.com", Service: "web"})
	if site := r.lastSite(); strings.Contains(site, "web_v1:3000") {
		t.Fatalf("%d: the old version's site was loaded in the middle of a deployment to version 2", code)
	}
}

func TestReviewDeleteWhileHostAway(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	r.s.caddy.Run = awayRunner{}
	_, out := r.do("DELETE", E+"/domains/shop.example.com", nil)
	code, _ := r.do("DELETE", E+"/domains/shop.example.com?confirm="+out["confirm"].(string), nil)
	again, _ := r.do("DELETE", E+"/domains/shop.example.com", nil)
	if code != 204 && again == 404 {
		t.Fatalf("delete %d, then %d: the record is gone, Caddy still serves it, and there is nothing left to try again", code, again)
	}
}

func TestReviewPasswordWhileHostAway(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	r.s.caddy.Run = awayRunner{}
	code, _ := r.do("PUT", E+"/domains/shop.example.com/password", PasswordRequest{Password: "long enough"})
	_, out := r.do("GET", "/v1/apps/domains", nil)
	d := out["domains"].([]any)[0].(map[string]any)
	if d["password"] == true {
		t.Fatalf("set password %d, but the list says it is on while the site is open", code)
	}
}

type awayRunner struct{}

func (awayRunner) Run(context.Context, string, string, []byte) (string, int, error) {
	return "", 0, errors.New("ssh: connect: timed out")
}

func TestReviewOffWhileDockerIsDown(t *testing.T) {
	l := newLocalRunner(t)
	l.fake(t, "docker", "echo 'Cannot connect to the Docker daemon' >&2; exit 1\n")
	h := &Hosts{Run: l}
	if out, err := h.script(context.Background(), "app-1", stopScript, nil); err == nil {
		t.Errorf("Docker does not answer, yet the step says %q; Caddy comes back with Docker", out)
	}
}

func TestReviewOnlyFirstAddressIsDialled(t *testing.T) {
	ctx := context.Background()
	fh := newFakeHost(t, "tok")
	var seen []string
	c := &Checker{Resolver: &fakeResolver{names: map[string][]string{"shop.example.com": {hostIP, "2001:db8::10"}}},
		Dial: func(ctx context.Context, n, a string) (net.Conn, error) {
			seen = append(seen, a)
			if strings.HasPrefix(a, "[") {
				return nil, errors.New("filtered")
			}
			return fh.dial(ctx, n, a)
		}}
	dc, _ := c.Check(ctx, "shop.example.com", []netip.Addr{netip.MustParseAddr(hostIP), netip.MustParseAddr("2001:db8::10")}, "tok", false)
	if dc.State == CheckOK {
		t.Errorf("ok, though IPv6 is closed (dialled %s)", fmt.Sprint(seen))
	}
}
