package proxy

import (
	"strings"
	"testing"
	"time"
)

func TestBuildSite(t *testing.T) {
	pw, err := NewPassword("admin", "long enough")
	if err != nil {
		t.Fatal(err)
	}
	s := Site{
		App: "shop", Environment: "production",
		Domains: []Domain{
			{Name: "shop.example.com", Service: "web", Ready: true, Auth: &pw},
			{Name: "www.shop.example.com", RedirectTo: "shop.example.com", Ready: true},
			{Name: "api.example.com", Service: "api", Ready: true},
			{Name: "later.example.com", Service: "web"},
			{Name: "intern.example.com", Service: "web", HTTP: true},
			{Name: "old.example.com", RedirectTo: "intern.example.com", HTTP: true},
		},
		Upstreams: map[string][]string{"web": {"shop_production_web_v8:3000", "shop_production_web_v7:3000"}, "api": {"shop_production_api_v7:8080"}},
		Updating:  []string{"api"},
		Drain:     45 * time.Second,
	}
	name, b, err := BuildSite(s)
	if err != nil {
		t.Fatal(err)
	}
	if name != "shop.production.caddy" {
		t.Fatal(name)
	}
	got := string(b)
	for _, want := range []string{
		"\nshop.example.com {\n\tbasic_auth {\n\t\tadmin " + pw.Hash + "\n\t}\n\treverse_proxy shop_production_web_v7:3000 shop_production_web_v8:3000 {\n\t\tlb_try_duration 5s\n\t\tlb_try_interval 250ms\n\t\tstream_close_delay 45s\n\t}\n}\n",
		"\nwww.shop.example.com {\n\tredir https://shop.example.com{uri} permanent\n}\n",
		"\napi.example.com {\n\timport fbx_updating\n}\n",
		"\n# later.example.com waits for its DNS check.\n",
		"\nhttp://intern.example.com {\n\treverse_proxy",
		"\nhttp://old.example.com {\n\tredir http://intern.example.com{uri} permanent\n}\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("site file lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "later.example.com {") || strings.Contains(got, "flush_interval") {
		t.Errorf("site file:\n%s", got)
	}
	checkSiteLines(t, b)
	// The same input gives the same bytes, whatever the map order.
	for range 20 {
		if _, b2, _ := BuildSite(s); string(b2) != got {
			t.Fatal("not stable")
		}
	}
}

func TestBuildSiteRefuses(t *testing.T) {
	for _, s := range []Site{
		{App: "Shop", Environment: "production"},
		{App: "shop", Environment: "prod_eu"},
		{App: "shop", Environment: "production", Upstreams: map[string][]string{"web": {"a b:80"}}},
		{App: "shop", Environment: "production", Upstreams: map[string][]string{"web": {"a:99999"}}},
		{App: "shop", Environment: "production", Upstreams: map[string][]string{"web": {"a:80\n}"}}},
		{App: "shop", Environment: "production", Domains: []Domain{{Name: "example.com", Service: "web"}}},
	} {
		if _, _, err := BuildSite(s); err == nil {
			t.Errorf("BuildSite(%+v) took it", s)
		}
	}
}

func TestCaddyfile(t *testing.T) {
	if _, err := Caddyfile(Options{CheckToken: "x\n}"}); err == nil {
		t.Fatal("bad token taken")
	}
	b, err := Caddyfile(Options{Internal: true, CheckToken: strings.Repeat("ab", 16)})
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{"admin unix//run/caddy/admin.sock", "local_certs", "import sites/*.caddy", "Retry-After 10", "HTML 503", CheckPath, "(fbx_updating)"} {
		if !strings.Contains(got, want) {
			t.Errorf("Caddyfile lacks %q", want)
		}
	}
	b, _ = Caddyfile(Options{CheckToken: strings.Repeat("ab", 16)})
	if strings.Contains(string(b), "local_certs") {
		t.Error("local_certs without Internal")
	}
}
