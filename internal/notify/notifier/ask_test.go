package notifier

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAsk(t *testing.T) {
	ws, err := os.MkdirTemp("", "fbx") // short: a socket's path has a limit
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ws)
	exe := For(ws, "ferrybox-dev", "", "").Executable()
	const page = "http://127.0.0.1:7419/alerts/7?x=1"
	if got := ask(exe, page, false); got != "" {
		t.Errorf("no daemon: %q", got)
	}
	l, err := net.Listen("unix", filepath.Join(ws, "ferrybox.sock"))
	if err != nil {
		t.Skip(err)
	}
	var got Ask
	reply := "http://localhost:7419/alerts/7?x=1"
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != ShowRoute {
			http.NotFound(w, r)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
		json.NewEncoder(w).Encode(Tab{URL: reply})
	})}
	go srv.Serve(l)
	defer srv.Close()
	if tab := ask(exe, page, false); tab != reply || got != (Ask{Path: "/alerts/7?x=1"}) {
		t.Errorf("%q, asked %+v", tab, got)
	}
	if tab := ask(exe, "http://127.0.0.1:7419", true); tab != reply || got != (Ask{Path: "/", Stay: true}) {
		t.Errorf("%q, asked %+v", tab, got)
	}
	for _, bad := range []string{"", "https://example.com/", "file:///etc/passwd"} {
		if reply = bad; ask(exe, page, false) != "" {
			t.Errorf("%q is taken for a tab", bad)
		}
	}
	if ask("/usr/local/bin/ferrybox", page, false) != "" || ask(exe, "https://example.com/", false) != "" {
		t.Error("asked for something else")
	}
}

// The scripts are only compiled: nothing is run, and no browser is asked.
func TestBrowserScripts(t *testing.T) {
	if !hasApp {
		t.Skip("macOS only")
	}
	if s := scriptFor("org.mozilla.firefox", "http://127.0.0.1:1/"); s != "" {
		t.Errorf("Firefox cannot be asked: %s", s)
	}
	for id, app := range map[string]string{"com.google.chrome": "/Applications/Google Chrome.app", "com.brave.Browser": "/Applications/Brave Browser.app", "com.apple.Safari": "/Applications/Safari.app"} {
		s := scriptFor(id, "http://127.0.0.1:1/x?a=b")
		if !strings.Contains(s, `"`+id+`"`) || !strings.Contains(s, `"http://127.0.0.1:1/x?a=b"`) {
			t.Fatalf("%s: %s", id, s)
		}
		if _, err := os.Stat(app); err != nil || runtime.GOOS != "darwin" {
			t.Logf("%s is not here", id)
			continue
		}
		if out, err := exec.Command("osacompile", "-o", filepath.Join(t.TempDir(), "x.scpt"), "-e", s).CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s\n%s", id, err, out, s)
		}
	}
}
