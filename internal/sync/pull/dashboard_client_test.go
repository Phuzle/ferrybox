package pull

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

// TestDashboardPulls runs the dashboard's client for pulled backups against
// a real daemon (web/dev/pull-check.ts), so that the two cannot drift
// apart. Only the runs' work is made up. It needs bun and the web packages,
// and is skipped without them.
func TestDashboardPulls(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	web := filepath.Join("..", "..", "..", "web")
	if _, err := os.Stat(filepath.Join(web, "node_modules", "react")); err != nil {
		t.Skip("the web packages are not installed: run bun install")
	}
	c := newClockRig(t)
	for _, name := range []string{"ok", "bad", "held"} {
		c.app("web-1", App{Tenant: name, Runtime: RuntimeHost}, name, Source{Kind: "folder", Name: "f", Path: "/srv"})
	}
	c.with(func() { c.fail["bad"], c.hold["held"] = unreachable, make(chan struct{}) })

	// The script speaks HTTP; the daemon's socket needs no session.
	socket := daemon.Workspace{Dir: c.dir}.SocketPath()
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "localhost"})
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	srv := httptest.NewServer(proxy)
	defer srv.Close()

	// --no-install: a missing package is an error, never a download.
	cmd := exec.CommandContext(t.Context(), bun, "--no-install", "dev/pull-check.ts")
	cmd.Dir = web
	cmd.Env = append(os.Environ(), "BASE="+srv.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
