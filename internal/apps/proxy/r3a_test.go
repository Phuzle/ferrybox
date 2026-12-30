package proxy

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Third check, group a. Each FAILS while the fault it names is there.

// envRunner runs apps' environment scripts in the local rig.
type envRunner struct{ l *localRunner }

func (e envRunner) Run(ctx context.Context, host, script string, in []byte) (string, error) {
	script = strings.Replace(script, "PATH=/usr/local/sbin:", "PATH="+e.l.bin+":/usr/local/sbin:", 1)
	out, _, err := e.l.Run(ctx, host, script, in)
	return out, err
}

// A load is cut off (".old" stays); then the app shop is deleted. The next
// load of any app brings shop's site file back.
func TestR3aDeleteAfterCutLoad(t *testing.T) {
	c, l := newLoadRig(t)
	l.fake(t, "id", "echo 0\n")
	ctx, host := context.Background(), apps.HostRef{Host: "app-1"}
	if err := c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("shop\n")}); err != nil {
		t.Fatal(err)
	}
	c.Run = crashRunner{l}
	c.Load(ctx, host, map[string][]byte{"blog.production.caddy": []byte("blog\n")})
	c.Run = l
	os.MkdirAll(l.path(apps.ServerRoot+"/apps/shop/production"), 0o700)
	os.WriteFile(l.path(apps.ServerRoot+"/owner"), []byte(`{"id":"0123456789abcdef"}`), 0o600)
	if err := (apps.EnvOp{App: "shop", Environment: "production", Owner: apps.Owner{ID: "0123456789abcdef"}}).Delete(ctx, envRunner{l}, "app-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.path(apps.CaddySites + "/shop.production.caddy")); err == nil {
		t.Fatal("control: delete left the file")
	}
	if err := c.Load(ctx, host, map[string][]byte{"other.production.caddy": []byte("other\n")}); err != nil {
		t.Fatal(err)
	}
	if got := readSites(t, l); got["shop.production.caddy"] != "" {
		t.Fatalf("the deleted app's site is back: %v", got)
	}
}

// After "take it as it is" with nothing running (or a first deployment taken
// back) the record has no current version, and the site file is still on the
// host: removing the domain answers 204 and never tells Caddy.
func TestR3aDomainRemovedWithoutCurrent(t *testing.T) {
	r := newRouteRig(t)
	env, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	if err := r.st.SetCurrent(context.Background(), env, 0); err != nil { // Engine.TakeAs(…, 0)
		t.Fatal(err)
	}
	n := len(r.run.scripts)
	_, out := r.do("DELETE", E+"/domains/shop.example.com", nil)
	code, _ := r.do("DELETE", E+"/domains/shop.example.com?confirm="+out["confirm"].(string), nil)
	for _, s := range r.run.scripts[n:] {
		if s == loadScript {
			return
		}
	}
	t.Fatalf("%d, the record has no domain; Caddy's file on the host still serves it", code)
}
