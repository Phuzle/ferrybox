package sshm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

func TestOpenTerminalRoute(t *testing.T) {
	p := tempHome(t)
	ws := daemon.Workspace{Dir: filepath.Join(p.Home, "my ws")}
	os.MkdirAll(ws.Dir, 0o700)
	os.MkdirAll(filepath.Dir(p.UserConfig()), 0o700)
	if err := os.WriteFile(p.UserConfig(), []byte("Host web\n  HostName 192.0.2.1\nHost *.lan\n  User me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var ran [][]string
	var failWith error
	o := &TerminalOpener{Paths: p, OS: "darwin",
		Executable: func() (string, error) { return "/opt/f b/ferrybox", nil },
		Run:        func(_ context.Context, argv []string) error { ran = append(ran, argv); return failWith }}
	if _, err := o.Start(context.Background(), fakeHost{log: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatal(err)
	}
	o.ws = ws
	srv := httptest.NewServer(api.NewHTTPHandler(statusBackend{}, append((&HostEditor{}).Routes(), o.Routes()...)...))
	defer srv.Close()
	post := func(host string, want int) string {
		t.Helper()
		ran = nil
		resp, err := http.Post(srv.URL+"/v1/hosts/"+host+"/open", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b struct {
			OpenResponse
			Error string `json:"error"`
		}
		json.NewDecoder(resp.Body).Decode(&b)
		if resp.StatusCode != want {
			t.Fatalf("%s: %d %+v, want %d", host, resp.StatusCode, b, want)
		}
		return b.Error + b.Command
	}
	set := func(app string) {
		t.Helper()
		c := daemon.DefaultConfig()
		c.Terminal = app
		b, _ := json.Marshal(c)
		if err := os.WriteFile(ws.ConfigPath(), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Terminal opens a script, which a shell reads as the one ssh command.
	post("web", 200)
	script := filepath.Join(p.FerryboxDir(), "launch", "web.command")
	if len(ran) != 1 || !slices.Equal(ran[0], []string{"open", "-a", "Terminal", script}) {
		t.Errorf("Terminal ran %q", ran)
	}
	fi, err := os.Stat(script)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("script: %v %v", fi, err)
	}
	data, _ := os.ReadFile(script)
	out, err := exec.Command("/bin/sh", "-c", strings.Replace(string(data), "\nexec ", "\nprintf '%s\\n' ", 1)).Output()
	want := []string{"/opt/f b/ferrybox", "ssh", "-workspace", ws.Dir, "--", "web"}
	if got := strings.Split(strings.TrimSpace(string(out)), "\n"); err != nil || !slices.Equal(got[max(0, len(got)-len(want)):], want) {
		t.Errorf("the script runs %q (%v)", got, err)
	}

	set("iterm2")
	post("web", 200)
	if len(ran) != 1 || !slices.Equal(ran[0], []string{"open", "-a", "iTerm", script}) {
		t.Errorf("iTerm2 ran %q", ran)
	}
	set("warp")
	post("web", 200)
	if len(ran) != 1 || !strings.HasPrefix(ran[0][1], "warp://launch/") {
		t.Errorf("Warp ran %q", ran)
	}
	set("print")
	if got := post("web", 200); ran != nil || !strings.HasSuffix(got, "-- web") {
		t.Errorf("print: %q, ran %q", got, ran)
	}

	// Only a host that the ssh config names, and never an option.
	set("terminal")
	for _, h := range []string{"nope", "box.lan", "-oProxyCommand=x", "web%20uptime", "web%3Bid"} {
		if post(h, 404); ran != nil {
			t.Errorf("%s ran %q", h, ran)
		}
	}
	failWith = errors.New("Unable to find application named 'Terminal'")
	if got := post("web", 502); !strings.Contains(got, "Unable to find") || !strings.Contains(got, "Settings") {
		t.Errorf("app missing: %q", got)
	}
	o.OS = "linux"
	if post("web", 501); ran != nil {
		t.Errorf("linux ran %q", ran)
	}
}
