package proxy

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Final check A of round 2, Caddy's side. Each FAILS while its fault is there.

// An app runs without a domain; its first domain comes later. Nothing joins
// Caddy to the app's network: only the helper does, and only in a deployment
// that takes a site file.
func TestFinalBadLaterDomainNoJoin(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	if !strings.Contains(r.lastSite(), "reverse_proxy shop_production_web_v1:3000") {
		t.Fatal(r.lastSite())
	}
	for _, s := range r.run.scripts {
		if strings.Contains(s, "network connect") {
			return
		}
	}
	t.Fatal("201 and check ok, but Caddy was never joined to fbx_shop_production: it can't reach shop_production_web_v1")
}

// Deployment 5 switches; 6 waited and the user stopped it. Only the newest
// deployment is looked at, so domains can change in the middle of 5.
func TestFinalBadPasswordDuringDeployment(t *testing.T) {
	r := newRouteRig(t)
	env, E := liveApp(t, r)
	ctx := context.Background()
	add(t, r, E, "shop.example.com")
	v2, err := r.st.AddVersion(ctx, env, apps.Version{Compose: "services: {}", Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 3000}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 2, State: apps.StateFetching}); err != nil {
		t.Fatal(err)
	}
	atLaunch, err := r.s.deploymentSite(ctx, "shop", "production", v2) // what 5 took to the host
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := r.do("PUT", E+"/domains/shop.example.com/password", PasswordRequest{Password: "long enough"}); code != 409 {
		t.Fatalf("control: %d", code)
	}
	if _, err := r.st.AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 3, State: apps.StateStopped, Code: apps.CodeByUser}); err != nil {
		t.Fatal(err)
	}
	code, out := r.do("PUT", E+"/domains/shop.example.com/password", PasswordRequest{Password: "long enough"})
	if code == 200 && !strings.Contains(string(atLaunch), "basic_auth") {
		t.Fatalf("200, password %v; then deployment 5 puts its site from the launch there, open:\n%s", out["password"], atLaunch)
	}
}

// A password is set; while its load is on the way (ssh), a deployment
// starts and takes the site without it.
func TestFinalBadDeployDuringPassword(t *testing.T) {
	r := newRouteRig(t)
	env, E := liveApp(t, r)
	ctx := context.Background()
	add(t, r, E, "shop.example.com")
	v2, _ := r.st.AddVersion(ctx, env, apps.Version{Compose: "services: {}", Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 3000}}})
	var atLaunch []byte
	a := &applied{Runner: r.run}
	r.s.caddy.Run = a
	a.before = func() {
		if _, err := r.st.AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 2}); err != nil {
			t.Error(err)
		}
		atLaunch, _ = r.s.deploymentSite(ctx, "shop", "production", v2)
	}
	code, out := r.do("PUT", E+"/domains/shop.example.com/password", PasswordRequest{Password: "long enough"})
	if code == 200 && !strings.Contains(string(atLaunch), "basic_auth") {
		t.Fatalf("200, password %v; the deployment's site has none:\n%s", out["password"], atLaunch)
	}
}

// A load is cut off after the swap (the host lost power): .old stays. A
// deployment goes live and the helper, which does not know .old, writes
// v2's site. The next change of ANY app puts the old folder back.
func TestFinalBadCutLoadUndoesHelper(t *testing.T) {
	c, l := newLoadRig(t)
	ctx, host := context.Background(), apps.HostRef{Host: "app-1"}
	if err := c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("shop v1\n")}); err != nil {
		t.Fatal(err)
	}
	c.Run = crashRunner{l}
	c.Load(ctx, host, map[string][]byte{"blog.production.caddy": []byte("blog\n")})
	c.Run = l
	// The helper's own functions, as they are in the script.
	fn := apps.HelperScript[strings.Index(apps.HelperScript, "caddy_reload() {"):strings.Index(apps.HelperScript, "set_current() {")]
	d := t.TempDir()
	os.WriteFile(d+"/site.caddy", []byte("shop v2\n"), 0o600)
	out, status, err := l.Run(ctx, "", "top="+apps.ServerRoot+" d="+d+" app=shop env=production net=n\n"+fn+"caddy_new; echo rc=$?\n", nil)
	if got := readSites(t, l); got["shop.production.caddy"] != "shop v2\n" {
		t.Fatalf("control: %v %s %d %v", got, out, status, err)
	}
	if err := c.Load(ctx, host, map[string][]byte{"other.production.caddy": []byte("other\n")}); err != nil {
		t.Fatal(err)
	}
	if got := readSites(t, l); got["shop.production.caddy"] != "shop v2\n" {
		t.Fatalf("another app's change sent shop back to v1's containers (removed): %v", got)
	}
}
