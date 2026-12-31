package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
)

type fakeRecord struct {
	st      *apps.Store
	mu      sync.Mutex
	changes []string
}

func (f *fakeRecord) Store() *apps.Store { return f.st }
func (f *fakeRecord) Changed(kind string, _ int64) {
	f.mu.Lock()
	f.changes = append(f.changes, kind)
	f.mu.Unlock()
}

type routeRig struct {
	t   *testing.T
	s   *Service
	st  *apps.Store
	mux *http.ServeMux
	run *recordRunner
}

func newRouteRig(t *testing.T) *routeRig {
	st := appstest.Store(t)
	o, err := st.Owner(context.Background(), OwnerName)
	if err != nil {
		t.Fatal(err)
	}
	fh := newFakeHost(t, CheckToken(o))
	run := &recordRunner{answer: func(script string) (string, int) {
		switch script {
		case lookScript:
			return freshLook, 0
		case addressScript:
			return hostIP + "/24\n", 0
		}
		if strings.Contains(script, "docker run -d --name fbx-caddy") {
			return "fbx ok Caddy v2.10.2\n", 0
		}
		return "fbx ok\n", 0
	}}
	s := &Service{Apps: &fakeRecord{st: st}, Run: run, CertEvery: -1, Dial: fh.dial,
		// The ssh HostName of app-1 (and of every name in these tests).
		Addresses: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(hostIP)}, nil
		},
		Resolver: &fakeResolver{names: map[string][]string{"shop.example.com": {hostIP}, "www.shop.example.com": {hostIP}, "wrong.example.com": {"198.51.100.7"}}},
		SSHHosts: func() []string { return []string{"app-1", "-bad"} }}
	s.setup(context.Background())
	s.hosts.Docker = &fakeDockerSetup{}
	mux := http.NewServeMux()
	for _, r := range s.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	return &routeRig{t: t, s: s, st: st, mux: mux, run: run}
}

func (r *routeRig) do(method, path string, body any) (int, map[string]any) {
	r.t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	w := httptest.NewRecorder()
	r.mux.ServeHTTP(w, req)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// lastSite is the last site file sent to the host.
func (r *routeRig) lastSite() string {
	r.run.mu.Lock()
	defer r.run.mu.Unlock()
	for i := len(r.run.scripts) - 1; i >= 0; i-- {
		if r.run.scripts[i] == loadScript {
			return string(r.run.stdins[i])
		}
	}
	return ""
}

func TestRoutes(t *testing.T) {
	r := newRouteRig(t)
	ctx := context.Background()
	var patterns []string
	for _, rt := range r.s.Routes() {
		patterns = append(patterns, rt.Pattern)
	}
	if err := apps.CheckRoutes(patterns); err != nil {
		t.Fatal(err)
	}

	// Hosts: the ssh configuration's, then switched on.
	code, out := r.do("GET", "/v1/apps/hosts", nil)
	if code != 200 || len(out["hosts"].([]any)) != 1 {
		t.Fatalf("%d %v", code, out)
	}
	code, out = r.do("POST", "/v1/apps/hosts/app-1/check", nil)
	if code != 200 || out["confirm"] == nil || len(out["checks"].([]any)) != 5 || len(out["will"].([]any)) != 4 {
		t.Fatalf("check: %d %v", code, out)
	}
	token := out["confirm"].(string)
	if code, out := r.do("POST", "/v1/apps/hosts/app-1/on?confirm=nope", nil); code != 409 || out["code"] != "confirm_needed" || out["confirm"] == nil {
		t.Fatalf("bad token: %d %v", code, out)
	}
	if code, out := r.do("POST", "/v1/apps/hosts/app-1/on?confirm="+token, nil); code != 202 || out["state"] != JobRunning {
		t.Fatalf("on: %d %v", code, out)
	}
	waitJob(t, r.s.hosts, "app-1")
	if h, err := r.st.Host(ctx, "app-1"); err != nil || !h.On || h.Proxy != "v2.10.2" {
		t.Fatalf("host %+v %v", h, err)
	}

	// An app with a live version.
	a, err := r.st.CreateApp(ctx, apps.App{Name: "shop", Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 3000, Parallel: true}}}, "app-1")
	if err != nil {
		t.Fatal(err)
	}
	env := a.Environments[0].ID
	v, err := r.st.AddVersion(ctx, env, apps.Version{Compose: "services: {}", Services: a.Services})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.SetCurrent(ctx, env, v.Number); err != nil {
		t.Fatal(err)
	}
	E := "/v1/apps/shop/environments/production"

	code, out = r.do("POST", E+"/domains", DomainRequest{Name: "Shop.Example.com", Service: "web"})
	if code != 201 || out["name"] != "shop.example.com" || out["dns"].(map[string]any)["state"] != CheckOK {
		t.Fatalf("add: %d %v", code, out)
	}
	if site := r.lastSite(); !strings.Contains(site, "\nshop.example.com {") || !strings.Contains(site, "shop_production_web_v1:3000") {
		t.Fatalf("site:\n%s", site)
	}
	code, out = r.do("POST", E+"/domains", DomainRequest{Name: "wrong.example.com", Service: "web"})
	if code != 201 || out["dns"].(map[string]any)["state"] != CheckWrong || !strings.Contains(out["advice"].(string), "A wrong.example.com "+hostIP) {
		t.Fatalf("wrong: %d %v", code, out)
	}
	if site := r.lastSite(); strings.Contains(site, "wrong.example.com {") {
		t.Fatalf("a wrong domain went to Caddy:\n%s", site)
	}
	if code, _ := r.do("POST", E+"/domains", DomainRequest{Name: "www.shop.example.com", RedirectTo: "shop.example.com"}); code != 201 {
		t.Fatalf("redirect: %d", code)
	}
	for _, bad := range []DomainRequest{
		{Name: "x$(touch /tmp/pwn).example.com", Service: "web"}, {Name: "a.example.com", Service: "db"},
		{Name: "b.example.com", RedirectTo: "elsewhere.example"}, {Name: "c.example.com"},
	} {
		if code, out := r.do("POST", E+"/domains", bad); code != 400 {
			t.Errorf("%+v: %d %v", bad, code, out)
		}
	}
	if code, out := r.do("POST", E+"/domains", DomainRequest{Name: "shop.example.com", Service: "web"}); code != 400 && code != 409 {
		t.Errorf("twice: %d %v", code, out)
	}

	// While a deployment runs, nothing changes.
	d, err := r.st.AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 2, Why: "user"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", E + "/domains", DomainRequest{Name: "new.example.com", Service: "web"}},
		{"PUT", E + "/domains/shop.example.com/password", PasswordRequest{Password: "long enough"}},
		{"DELETE", E + "/domains/wrong.example.com?confirm=x", nil},
	} {
		if code, out := r.do(c.method, c.path, c.body); code != 409 || out["code"] != "deploying" {
			t.Errorf("%s %s while deploying: %d %v", c.method, c.path, code, out)
		}
	}
	d.State = apps.StateLive
	now := time.Now()
	d.Ended = &now
	if err := r.st.SaveDeployment(ctx, d); err != nil {
		t.Fatal(err)
	}

	// A password: hashed into the secret store and the site file, never
	// the password itself.
	// No user given: the app's name, as the screens say (T-116 should 15).
	if code, out := r.do("PUT", E+"/domains/shop.example.com/password", PasswordRequest{Password: "long enough"}); code != 200 || out["password"] != true {
		t.Fatalf("password: %d %v", code, out)
	}
	site := r.lastSite()
	if !strings.Contains(site, "basic_auth") || strings.Contains(site, "long enough") {
		t.Fatalf("site:\n%s", site)
	}
	id, _, _ := r.st.DomainID(ctx, "shop.example.com")
	inst, _ := r.st.Installation(ctx)
	if b, err := r.st.Secrets.Get(apps.AuthSecretID(inst, id)); err != nil || !strings.Contains(string(b), `"hash":"$2a$`) || !strings.Contains(string(b), `"user":"shop"`) || strings.Contains(string(b), "long enough") {
		t.Fatalf("secret %q %v", b, err)
	}
	if code, _ := r.do("PUT", E+"/domains/www.shop.example.com/password", PasswordRequest{Password: "long enough"}); code != 400 {
		t.Fatalf("password on a redirect: %d", code)
	}
	if code, _ := r.do("PUT", E+"/domains/shop.example.com/password", PasswordRequest{}); code != 200 {
		t.Fatal("clear")
	}
	if _, err := r.st.Secrets.Get(apps.AuthSecretID(inst, id)); err == nil {
		t.Fatal("hash still stored")
	}

	code, out = r.do("GET", "/v1/apps/domains", nil)
	if code != 200 || len(out["domains"].([]any)) != 3 {
		t.Fatalf("list: %d %v", code, out)
	}
	if code, out := r.do("POST", E+"/domains/wrong.example.com/check", nil); code != 200 || out["dns"].(map[string]any)["state"] != CheckWrong {
		t.Fatalf("recheck: %d %v", code, out)
	}

	// Removing: a token first; a domain others redirect to stays.
	code, out = r.do("DELETE", E+"/domains/wrong.example.com", nil)
	if code != 409 || out["confirm"] == nil {
		t.Fatalf("delete: %d %v", code, out)
	}
	if code, _ := r.do("DELETE", E+"/domains/wrong.example.com?confirm="+out["confirm"].(string), nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	_, out = r.do("DELETE", E+"/domains/shop.example.com", nil)
	if code, out := r.do("DELETE", E+"/domains/shop.example.com?confirm="+out["confirm"].(string), nil); code != 409 || out["code"] != "in_use" {
		t.Fatalf("in use: %d %v", code, out)
	}

	// Switching off is refused while the app is there.
	if code, out := r.do("DELETE", "/v1/apps/hosts/app-1", nil); code != 409 || !strings.Contains(out["refused"].(string), "app environments") {
		t.Fatalf("off: %d %v", code, out)
	}
	if code, _ := r.do("POST", "/v1/apps/nope/environments/production/domains", DomainRequest{Name: "x.example.com", Service: "web"}); code != 404 {
		t.Fatalf("no app: %d", code)
	}
}

// The plan's check of a new app's domain is kept with it. The first
// deployment asks again only for one that was not good: its record may be
// there by now.
func TestFirstDeploymentUsesPlanCheck(t *testing.T) {
	r := newRouteRig(t)
	ctx := context.Background()
	env, _ := liveApp(t, r)
	if err := r.st.SetCurrent(ctx, env, 0); err != nil {
		t.Fatal(err)
	}
	res := r.s.Resolver.(*fakeResolver)
	plan, err := r.s.planDomains(ctx, "app-1", []apps.Domain{{Name: "shop.example.com", Service: "web"}, {Name: "late.example.com", Service: "web"}}, []string{"web"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range plan {
		if _, err := r.st.AddDomain(ctx, env, d); err != nil {
			t.Fatal(err)
		}
	}
	e, _ := r.st.Environment(ctx, "shop", "production")
	if e.Domains[0].DNS.State != CheckMissing || e.Domains[1].DNS.State != CheckOK {
		t.Fatalf("from the plan: %+v", e.Domains)
	}
	v, err := r.st.Version(ctx, env, 1)
	if err != nil {
		t.Fatal(err)
	}
	res.names["late.example.com"] = []string{hostIP}
	delete(res.names, "shop.example.com") // not asked for again
	site, err := r.s.deploymentSite(ctx, "shop", "production", v)
	if err != nil || !strings.Contains(string(site), "\nshop.example.com {") || !strings.Contains(string(site), "\nlate.example.com {") {
		t.Fatalf("site: %v\n%s", err, site)
	}
}
