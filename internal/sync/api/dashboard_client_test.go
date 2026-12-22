package api_test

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
	"runtime"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/sync/api"
)

// TestDashboardClient runs the dashboard's Sync client against a real
// daemon (web/dev/sync-check.ts), so that the two cannot drift apart. It
// needs bun and the web packages, and is skipped without them.
func TestDashboardClient(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the backup has a file name Windows does not allow")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	web := filepath.Join("..", "..", "..", "web")
	if _, err := os.Stat(filepath.Join(web, "node_modules", "react")); err != nil {
		t.Skip("the web packages are not installed: run bun install")
	}
	d := newDash(t)
	blocked, err := d.svc.StartBlockedTask(api.TaskVerify, "other", "app", "t")
	if err != nil {
		t.Fatal(err)
	}

	// The script speaks HTTP; the daemon's socket needs no session.
	socket := daemon.Workspace{Dir: d.dir}.SocketPath()
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "localhost"})
	proxy.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	srv := httptest.NewServer(proxy)
	defer srv.Close()

	// macOS's temp folder is behind a symlink; a restore answers the real path.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// --no-install: a missing package is an error, never a download.
	c := exec.CommandContext(t.Context(), bun, "--no-install", "dev/sync-check.ts")
	c.Dir = web
	c.Env = append(os.Environ(), "BASE="+srv.URL, "TMP="+tmp, "BLOCKED="+blocked.ID)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
