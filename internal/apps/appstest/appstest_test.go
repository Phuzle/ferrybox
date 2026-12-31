package appstest

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

func TestHost(t *testing.T) {
	ctx := context.Background()
	h := NewHost("app-1")
	h.Answer([]string{"docker", "ps"}, "web\n")
	h.Fail([]string{"docker", "ps", "-a"}, 1, "no")
	if out, err := h.Run(ctx, []string{"docker", "ps", "--format", "json"}, nil); err != nil || string(out) != "web\n" {
		t.Errorf("%q %v", out, err)
	}
	var re *apps.RunError
	if _, err := h.Run(ctx, []string{"docker", "ps", "-a"}, nil); !errors.As(err, &re) || re.Code != 1 {
		t.Errorf("longest prefix: %v", err)
	}
	if _, err := h.Run(ctx, []string{"uptime"}, nil); !errors.As(err, &re) || re.Code != 127 {
		t.Errorf("unset: %v", err)
	}
	var buf bytes.Buffer
	if err := h.Stream(ctx, []string{"docker", "ps"}, &buf); err != nil || buf.String() != "web\n" {
		t.Errorf("stream %q %v", buf.String(), err)
	}
	if !h.Ran("docker", "ps", "-a") || h.Ran("rm") || len(h.Calls()) != 4 {
		t.Errorf("calls %v", h.Calls())
	}
	if _, err := h.ReadFile(ctx, apps.OwnerFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read missing: %v", err)
	}
	h.WriteFile(ctx, apps.OwnerFile, []byte(`{"id":"x"}`), 0o644)
	if f, ok := h.File(apps.OwnerFile); !ok || f.Mode != 0o644 {
		t.Errorf("%+v", f)
	}
	h.SetDown(true)
	if _, err := h.Run(ctx, []string{"docker", "ps"}, nil); !errors.Is(err, apps.ErrNoAnswer) {
		t.Errorf("down: %v", err)
	}
}

func TestProxy(t *testing.T) {
	ctx := context.Background()
	var p Proxy
	site := apps.Site{App: "shop", Environment: "production",
		Domains:   []apps.Domain{{Name: "shop.example.com", Service: "web", Password: true}, {Name: "www.example.com", RedirectTo: "shop.example.com"}},
		Upstreams: map[string][]string{"web": {"shop_production_web_v2:8080"}}}
	name, content, err := p.SiteFile(ctx, site)
	if err != nil || name != "shop_production.caddy" || !strings.Contains(string(content), "shop.example.com proxy shop_production_web_v2:8080 password") {
		t.Fatalf("%s %q %v", name, content, err)
	}
	host := apps.HostRef{Host: "app-1"}
	if err := p.Load(ctx, host, map[string][]byte{name: content}); err != nil {
		t.Fatal(err)
	}
	p.Refuse = errors.New("caddy said no")
	if err := p.Load(ctx, host, map[string][]byte{name: []byte("broken")}); err == nil {
		t.Error("refuse")
	}
	if got := p.Sites("app-1")[name]; !bytes.Equal(got, content) || p.Loads() != 1 {
		t.Errorf("a refused load changed the config: %q", got)
	}
	p.Load(ctx, host, map[string][]byte{name: nil})
	if len(p.Sites("app-1")) != 0 {
		t.Error("nil did not remove the site")
	}
	p.Checks = map[string]apps.DomainCheck{"bad.example.com": {State: "missing"}}
	if c, _ := p.Check(ctx, host, "bad.example.com"); c.State != "missing" {
		t.Errorf("%+v", c)
	}
	if c, _ := p.Check(ctx, host, "shop.example.com"); c.State != "ok" || !c.Ports {
		t.Errorf("%+v", c)
	}
}
