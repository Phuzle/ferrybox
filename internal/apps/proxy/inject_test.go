package proxy

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

func must(s string, err error) string {
	if err != nil {
		panic(err)
	}
	return s
}

// pwns are values that would run a command, or add Caddy config, if they
// reached a script or a site file as they are.
var pwns = []string{
	"x$(touch /tmp/pwn)", "x`touch /tmp/pwn`", "x;touch /tmp/pwn", "x'\"; touch /tmp/pwn; '", "x\ntouch /tmp/pwn",
	"x|touch /tmp/pwn", "x&&touch /tmp/pwn", "x}\nimport /etc/passwd\n{", "x {$HOME}", "-x", "x y",
}

// TestNoInjection: every name, domain, value and path that goes into a root
// script or a Caddy file is checked again where the script or file is made,
// and refused before anything runs.
func TestNoInjection(t *testing.T) {
	ctx := context.Background()
	run := &recordRunner{answer: func(script string) (string, int) {
		if script == lookScript {
			return freshLook, 0
		}
		return "fbx ok\n", 0
	}}
	pw := Password{User: "admin", Hash: "$2a$11$" + strings.Repeat("a", 53)}
	for _, x := range pwns {
		bad := func(what string, err error) {
			t.Helper()
			if err == nil {
				t.Errorf("%s took %q", what, x)
			}
		}
		_, err := CheckDomain(x + ".example.com")
		bad("CheckDomain", err)
		// "-x" is harmful only at the start: "example.com-x" and
		// "caddy:2-x" are plain names.
		suffix := x != "-x"
		if _, err = CheckDomain("shop.example.com" + x); suffix {
			bad("CheckDomain", err)
		}
		_, _, err = BuildSite(Site{App: x, Environment: "production"})
		bad("BuildSite app", err)
		_, _, err = BuildSite(Site{App: "shop", Environment: x})
		bad("BuildSite environment", err)
		_, _, err = BuildSite(Site{App: "shop", Environment: "production", Upstreams: map[string][]string{"web": {x + ":80"}}})
		bad("BuildSite upstream", err)
		_, _, err = BuildSite(Site{App: "shop", Environment: "production", Domains: []Domain{{Name: "example.com", RedirectTo: x}}})
		bad("BuildSite redirect", err)
		_, _, err = BuildSite(Site{App: "shop", Environment: "production", Upstreams: map[string][]string{"web": {"a:80"}},
			Domains: []Domain{{Name: "example.com", Service: "web", Ready: true, Auth: &Password{User: x, Hash: pw.Hash}}}})
		bad("BuildSite user", err)
		_, _, err = BuildSite(Site{App: "shop", Environment: "production", Upstreams: map[string][]string{"web": {"a:80"}},
			Domains: []Domain{{Name: "example.com", Service: "web", Ready: true, Auth: &Password{User: "admin", Hash: pw.Hash + x}}}})
		bad("BuildSite hash", err)
		_, err = NewPassword(x, "long enough")
		bad("NewPassword", err)
		_, err = SiteName(x, "production")
		bad("SiteName", err)

		c := &Caddy{Run: run}
		bad("Load file name", c.Load(ctx, apps.HostRef{Host: "app-1"}, map[string][]byte{x + ".production.caddy": []byte("x")}))
		bad("Join", c.Join(ctx, apps.HostRef{Host: "app-1"}, "fbx_"+x+"_production"))
		_, err = Caddyfile(Options{CheckToken: x})
		bad("Caddyfile token", err)

		_, err = ownerScript(x)
		bad("ownerScript", err)
		_, err = forgetScript(x)
		bad("forgetScript", err)
		_, err = caddyScript(x)
		bad("caddyScript", err)
		if _, err = caddyScript("caddy:2" + x); suffix {
			bad("caddyScript tag", err)
		}

		h := &Hosts{Run: run, Tokens: &confirm.Tokens{}, Owner: func(context.Context) (apps.Owner, error) { return apps.Owner{ID: x, Name: "x"}, nil }}
		_, err = h.Plan(ctx, "app-1")
		bad("Plan owner", err)
		h.Owner = func(context.Context) (apps.Owner, error) { return me, nil }
		h.Image = "caddy:2" + x
		if _, err = h.Plan(ctx, "app-1"); suffix {
			bad("Plan image", err)
		}
		h.Image = ""
		_, err = h.Plan(ctx, x)
		bad("Plan host", err)
		_, _, err = h.Off(ctx, ctx, x, "")
		bad("Off host", err)
	}
	for _, s := range run.scripts {
		if strings.Contains(s, "pwn") || strings.Contains(s, "/etc/passwd") {
			t.Fatalf("a bad value reached a script:\n%s", s)
		}
	}
	for _, in := range run.stdins {
		if strings.Contains(string(in), "pwn") {
			t.Fatal("a bad value reached a host's input")
		}
	}
}

// TestQuotedOnTheHost runs the scripts that carry values on a local copy of
// the host with values that pass the checks, and with the quoting alone
// between a hostile value and the shell: nothing runs.
func TestQuotedOnTheHost(t *testing.T) {
	l := newLocalRunner(t)
	l.fake(t, "docker", "exit 0\n")
	h := &Hosts{Run: l}
	ctx := context.Background()
	os.MkdirAll(l.path(apps.ServerRoot), 0o755)
	os.WriteFile(l.path(apps.OwnerFile), []byte(`{"id":"`+me.ID+`"}`), 0o644)
	// The needle and the image are single words for sh, whatever they hold.
	for _, x := range []string{"x$(touch \"$FAKE_ROOT/pwn\")", "x`touch \"$FAKE_ROOT/pwn\"`", "x'; touch \"$FAKE_ROOT/pwn\"; '"} {
		h.script(ctx, "app-1", scriptHead+"grep -qF "+remotesh.Quote(`"id":"`+x+`"`)+" "+apps.OwnerFile+"; say ok", nil)
		h.script(ctx, "app-1", scriptHead+"img="+remotesh.Quote(x)+"; docker image inspect \"$img\"; say ok", nil)
	}
	if _, err := os.Stat(l.path("/pwn")); err == nil {
		t.Fatal("a quoted value ran a command")
	}
	if _, err := h.script(ctx, "app-1", must(forgetScript(me.ID)), nil); err != nil {
		t.Fatal(err)
	}
}
