package proxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// fakeDocker stands in for docker on the host: ferrybox's Caddy exists and
// runs (unless $FAKE_ROOT/stopped is there); "caddy validate" refuses a
// staged site file that holds the word INVALID, and "caddy reload" a live
// one that holds BROKEN (what only shows when Caddy applies it).
const fakeDocker = `case "$1" in
inspect) if [ -f "$FAKE_ROOT/stopped" ]; then echo "caddy false"; else echo "caddy true"; fi ;;
exec)
	case "$*" in
	*validate*)
		dir=$(printf '%s\n' "$*" | sed -n 's|.*--config /etc/caddy/\([^/ ]*\)/Caddyfile.*|\1|p')
		if [ -z "$dir" ] || [ ! -f "$FAKE_ROOT/opt/ferrybox/caddy/$dir/Caddyfile" ]; then echo "Error: no staged Caddyfile"; exit 1; fi
		if grep -l INVALID "$FAKE_ROOT/opt/ferrybox/caddy/$dir"/sites/*.caddy >/dev/null 2>&1; then
			echo 'Error: adapting config using caddyfile: Caddyfile:2: unrecognized directive: INVALID'
			exit 1
		fi
		echo validated >> "$FAKE_ROOT/validates" ;;
	*)
		if grep -l BROKEN "$FAKE_ROOT"/opt/ferrybox/caddy/sites/*.caddy >/dev/null 2>&1; then
			echo '{"level":"info","msg":"using config from file"}'
			echo 'Error: sending configuration to instance: caddy responded with error: HTTP 400: {"error":"loading config: Caddyfile:3 - Error during parsing: unrecognized directive: BROKEN"}'
			exit 1
		fi
		echo reloaded >> "$FAKE_ROOT/reloads" ;;
	esac ;;
esac
`

func newLoadRig(t *testing.T) (*Caddy, *localRunner) {
	l := newLocalRunner(t)
	l.fake(t, "docker", fakeDocker)
	if err := os.MkdirAll(l.path(apps.CaddySites), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.path(apps.CaddyDir+"/Caddyfile"), []byte("import sites/*.caddy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Caddy{Run: l}, l
}

func readSites(t *testing.T, l *localRunner) map[string]string {
	t.Helper()
	out := map[string]string{}
	es, err := os.ReadDir(l.path(apps.CaddySites))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		b, _ := os.ReadFile(filepath.Join(l.path(apps.CaddySites), e.Name()))
		out[e.Name()] = string(b)
		if fi, _ := e.Info(); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", e.Name(), fi.Mode().Perm())
		}
	}
	return out
}

func TestLoad(t *testing.T) {
	c, l := newLoadRig(t)
	ctx := context.Background()
	host := apps.HostRef{Host: "app-1"}

	if err := c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("one\n"), "blog.production.caddy": []byte("two\n")}); err != nil {
		t.Fatal(err)
	}
	if got := readSites(t, l); got["shop.production.caddy"] != "one\n" || got["blog.production.caddy"] != "two\n" {
		t.Fatalf("%v", got)
	}

	// Caddy refuses: the old files are back and the error has Caddy's words.
	err := c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("BROKEN\n"), "new.production.caddy": []byte("three\n"), "blog.production.caddy": nil})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "unrecognized directive: BROKEN") {
		t.Fatalf("err %v", err)
	}
	if got := readSites(t, l); len(got) != 2 || got["shop.production.caddy"] != "one\n" || got["blog.production.caddy"] != "two\n" {
		t.Fatalf("old files not back: %v", got)
	}

	// Caddy's validate refuses before anything is swapped.
	err = c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("INVALID\n"), "blog.production.caddy": nil})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "unrecognized directive: INVALID") {
		t.Fatalf("err %v", err)
	}
	if got := readSites(t, l); len(got) != 2 || got["shop.production.caddy"] != "one\n" {
		t.Fatalf("validate: %v", got)
	}

	// A stopped Caddy is not "refused": nothing changes.
	os.WriteFile(l.root+"/stopped", nil, 0o644)
	if err := c.Load(ctx, host, map[string][]byte{"blog.production.caddy": nil}); !errors.Is(err, ErrStopped) {
		t.Fatalf("stopped: %v", err)
	}
	os.Remove(l.root + "/stopped")

	// A removal.
	if err := c.Load(ctx, host, map[string][]byte{"blog.production.caddy": nil}); err != nil {
		t.Fatal(err)
	}
	if got := readSites(t, l); len(got) != 1 || got["shop.production.caddy"] != "one\n" {
		t.Fatalf("%v", got)
	}
	// Nothing left behind.
	es, _ := os.ReadDir(l.path(apps.CaddyDir))
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".stage") || strings.HasPrefix(e.Name(), ".old") || strings.HasPrefix(e.Name(), ".cut") {
			t.Errorf("left behind: %s", e.Name())
		}
	}

	// Names that are not site files never go.
	for _, bad := range []string{"../owner", "Caddyfile", ".remove", "shop.caddy", "a.b.c.caddy", "shop.production.caddy/x"} {
		if err := c.Load(ctx, host, map[string][]byte{bad: []byte("x")}); err == nil {
			t.Errorf("Load took %q", bad)
		}
	}
}

func TestLoadNoProxy(t *testing.T) {
	l := newLocalRunner(t)
	l.fake(t, "docker", "exit 1\n")
	c := &Caddy{Run: l}
	if err := c.Load(context.Background(), apps.HostRef{Host: "app-1"}, map[string][]byte{"shop.production.caddy": []byte("x")}); !errors.Is(err, ErrNoProxy) {
		t.Fatalf("err %v", err)
	}
	os.MkdirAll(l.path(apps.CaddySites), 0o700)
	if err := c.Load(context.Background(), apps.HostRef{Host: "app-1"}, map[string][]byte{"shop.production.caddy": []byte("x")}); !errors.Is(err, ErrNoProxy) {
		t.Fatalf("a container that is not ours: %v", err)
	}
}

func TestJoin(t *testing.T) {
	run := &recordRunner{answer: func(string) (string, int) { return "", 0 }}
	c := &Caddy{Run: run}
	ctx := context.Background()
	if err := c.Join(ctx, apps.HostRef{Host: "app-1"}, "fbx_shop_production"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run.scripts[0], "docker network connect fbx_shop_production fbx-caddy") {
		t.Fatal(run.scripts[0])
	}
	for _, bad := range []string{"bridge", "fbx_shop;rm", "fbx_Shop_production", "fbx_shop_production x"} {
		if err := c.Leave(ctx, apps.HostRef{Host: "app-1"}, bad); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}

func TestCaddyError(t *testing.T) {
	if got := caddyError(`x` + "\n" + `Error: caddy responded with error: HTTP 400: {"error":"loading config: bad"}`); got != "loading config: bad" {
		t.Fatal(got)
	}
	if got := caddyError("Error: dial unix /run/caddy/admin.sock: connect: no such file"); got != "dial unix /run/caddy/admin.sock: connect: no such file" {
		t.Fatal(got)
	}
}
