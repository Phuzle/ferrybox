package apps_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestScreensCalls sends what the screens send (T-116): web/dev/apps-check.ts
// makes the calls of web/src/pages/apps/api.ts, with the screens' own
// bodies, against a walked daemon, and reads its answers with the screens'
// own code (plan steps, the ask-again step). New app, a refused plan, stop
// then start, delete with a volume, delete while the host is away. It needs
// bun and the web packages, as TestDashboardFeatures does.
func TestScreensCalls(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the walk's host runs sh")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	web := filepath.Join("..", "..", "web")
	if _, err := os.Stat(filepath.Join(web, "node_modules", "react")); err != nil {
		t.Skip("the web packages are not installed: run bun install")
	}
	w := newWalk(t)
	mux := http.NewServeMux()
	mux.Handle("/", w.h)
	// The script's way to take the host away.
	mux.HandleFunc("POST /walk/down", func(rw http.ResponseWriter, _ *http.Request) {
		w.host.SetDown(true)
		rw.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	// --no-install: a missing package is an error, never a download.
	cmd := exec.CommandContext(t.Context(), bun, "--no-install", "dev/apps-check.ts")
	cmd.Dir = web
	cmd.Env = append(os.Environ(), "BASE="+srv.URL)
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Errorf("%v", err)
	}
}
