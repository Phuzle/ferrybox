package apps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-122 point 2: each deployment sends the site file for the version going
// live, and going back puts the site that served before in place again.
func TestHelperSiteGoesBack(t *testing.T) {
	fns := helperFuncs(t, "caddy_reload", "caddy_uncut", "caddy_site", "caddy_keep", "caddy_new", "caddy_old")
	stub := "flock() { :; }\ndocker() { echo \"docker $*\" >> \"$top/docker.log\"; }\n"
	for _, c := range []struct {
		name, before, steps, want string // before "" = no site yet; want "" = no site
		reloads                   int
	}{
		{"v2 goes live", "v1", "caddy_new", "v2", 1},
		{"v2 fails after the switch: v1 again", "v1", "caddy_new; caddy_old", "v1", 2},
		{"v2 fails before the switch: v1 untouched", "v1", "caddy_keep; caddy_old", "v1", 1},
		{"first site fails: none again", "", "caddy_new; caddy_old", "", 2},
		{"nothing kept: nothing changed", "v1", "caddy_old", "v1", 0},
		{"a second keep keeps the first", "v1", "caddy_new; caddy_keep; caddy_old", "v1", 2},
	} {
		top := t.TempDir()
		d := filepath.Join(top, "d")
		sites := filepath.Join(top, "caddy", "sites")
		for _, p := range []string{d, sites} {
			if err := os.MkdirAll(p, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		site := filepath.Join(sites, "shop.production.caddy")
		if c.before != "" {
			if err := os.WriteFile(site, []byte(c.before), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(d, "site.caddy"), []byte("v2"), 0o600); err != nil {
			t.Fatal(err)
		}
		runSh(t, "top="+top+" d="+d+" app=shop env=production\n"+stub+fns+c.steps+"\n")
		got, err := os.ReadFile(site)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: site %q left, want none", c.name, got)
			}
		} else if string(got) != c.want {
			t.Errorf("%s: site %q (%v), want %q", c.name, got, err, c.want)
		}
		log, _ := os.ReadFile(filepath.Join(top, "docker.log"))
		if n := strings.Count(string(log), "caddy reload"); n != c.reloads {
			t.Errorf("%s: %d reloads, want %d", c.name, n, c.reloads)
		}
	}
}

// Without a site file (no domains) or without Caddy on the host nothing is
// touched.
func TestHelperSiteNothingToDo(t *testing.T) {
	fns := helperFuncs(t, "caddy_reload", "caddy_uncut", "caddy_site", "caddy_keep", "caddy_new", "caddy_old", "caddy_join")
	top := t.TempDir()
	d := filepath.Join(top, "d")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	out := runSh(t, "top="+top+" d="+d+" app=shop env=production net=fbx-shop-production\n"+
		"docker() { echo \"docker $*\"; }\n"+fns+"caddy_join; caddy_new; caddy_old; echo done\n")
	if strings.TrimSpace(out) != "done" {
		t.Errorf("no site, yet: %s", out)
	}
	if err := os.WriteFile(filepath.Join(d, "site.caddy"), []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A site but no Caddy folder: no reload, no file.
	out = runSh(t, "top="+top+" d="+d+" app=shop env=production\n"+
		"docker() { echo \"docker $*\"; }\n"+fns+"caddy_new; caddy_old; echo done\n")
	if strings.TrimSpace(out) != "done" {
		t.Errorf("no Caddy, yet: %s", out)
	}
}

// Caddy joins the environment's network once, before the switch.
func TestHelperCaddyJoin(t *testing.T) {
	fns := helperFuncs(t, "caddy_join")
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "site.caddy"), []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, nets, want string }{
		{"not joined", "bridge fbx-other", "connect fbx-shop-production fbx-caddy"},
		{"joined", "bridge fbx-shop-production", ""},
	} {
		out := runSh(t, "d="+d+" net=fbx-shop-production NETS='"+c.nets+"'\n"+
			"docker() { case $1 in inspect) [ \"$2\" != --format ] || echo \"$NETS \" ;; network) echo \"$*\" >&2 ;; esac; }\n"+fns+"caddy_join; echo rc=$?\n")
		if !strings.Contains(out, "rc=0") || (c.want == "") != !strings.Contains(out, "connect") || (c.want != "" && !strings.Contains(out, c.want)) {
			t.Errorf("%s: %s", c.name, out)
		}
	}
}
