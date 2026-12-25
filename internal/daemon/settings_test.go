package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

// listener is a service that uses a setting.
type listener struct{ got []Config }

func (l *listener) Name() string { return "listener" }
func (l *listener) Start(context.Context, Host) (func(context.Context) error, error) {
	return nil, nil
}
func (l *listener) SettingsChanged(c Config) { l.got = append(l.got, c) }

func TestSettingsRoutes(t *testing.T) {
	ws := Workspace{Dir: shortTempDir(t)}
	os.WriteFile(ws.ConfigPath(), []byte(`{"http_addr": "127.0.0.1:0", "log_level": "warn", "allowed_hosts": ["mine.localhost"], "dashboard_url": "https://mine.localhost"}`), 0o600)
	l := &listener{}
	d, err := Start(context.Background(), Options{Workspace: ws, Services: []Service{l}, ShortName: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Shutdown(context.Background()) })
	c := webtest.SignIn(t, d.DB().DB, d.HTTPAddr())
	call := func(c *http.Client, method, body string) (int, SettingsView, string) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://"+d.HTTPAddr()+"/v1/settings", strings.NewReader(body))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var v SettingsView
		json.Unmarshal(b, &v)
		return resp.StatusCode, v, string(b)
	}

	other := &http.Client{Transport: &http.Transport{}}
	defer other.CloseIdleConnections()
	for _, m := range []string{"GET", "PATCH"} {
		if code, _, _ := call(other, m, `{"terminal":"warp"}`); code != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", m, code)
		}
	}

	_, v, _ := call(c, "GET", "")
	if v.Terminal != "terminal" || v.HoldFor != "12h" || v.Workspace != ws.Dir || v.HTTPSURL != "https://mine.localhost" || !v.ShortName ||
		v.Address != "http://"+d.HTTPAddr() || len(v.Terminals) != len(Terminals) || v.Problem != "" {
		t.Errorf("settings: %+v", v)
	}

	// What it must refuse, with the file left as it was.
	before, _ := os.ReadFile(ws.ConfigPath())
	for _, body := range []string{`{"http_addr":"0.0.0.0:80"}`, `{"allowed_hosts":["evil.example"]}`, `{"dashboard_url":""}`, `{"push_addr":"0.0.0.0:1"}`,
		`{"terminal":"kitty"}`, `{"hold_for":"1s"}`, `{"hold_for":"soon"}`, `{"terminal":"warp","hold_for":"0h"}`, `[]`, ``} {
		if code, _, _ := call(c, "PATCH", body); code != http.StatusBadRequest {
			t.Errorf("PATCH %s: %d", body, code)
		}
	}
	if after, _ := os.ReadFile(ws.ConfigPath()); !bytes.Equal(before, after) || len(l.got) != 0 {
		t.Errorf("a refused change did something: %d calls\n%s", len(l.got), after)
	}

	code, v, out := call(c, "PATCH", `{"terminal":"ghostty"}`)
	if code != 200 || v.Terminal != "ghostty" || v.HoldFor != "12h" {
		t.Fatalf("terminal: %d %s", code, out)
	}
	if code, v, out = call(c, "PATCH", `{"hold_for":"4h"}`); code != 200 || v.HoldFor != "4h" || v.Terminal != "ghostty" {
		t.Fatalf("hold_for: %d %s", code, out)
	}
	if len(l.got) != 2 || l.got[1].HoldFor != "4h" {
		t.Errorf("the services heard %+v", l.got)
	}
	st, _ := d.Status(context.Background())
	if st.Terminal != "ghostty" || st.HoldFor != "4h" {
		t.Errorf("status: %q %q", st.Terminal, st.HoldFor)
	}
	cfg, err := ReadConfig(ws.ConfigPath())
	if err != nil || cfg.Terminal != "ghostty" || cfg.HoldFor != "4h" || cfg.LogLevel != "warn" || cfg.AllowedHosts[0] != "mine.localhost" || cfg.DashboardURL != "https://mine.localhost" {
		t.Errorf("file: %+v %v", cfg, err)
	}
	if fi, _ := os.Stat(ws.ConfigPath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}

	// An edit made by hand while it runs is kept, and shows.
	os.WriteFile(ws.ConfigPath(), []byte(`{"log_level": "debug", "terminal": "iterm2"}`), 0o600)
	if _, v, _ = call(c, "GET", ""); v.Terminal != "iterm2" {
		t.Errorf("edited by hand: %+v", v)
	}
	call(c, "PATCH", `{"hold_for":"1h"}`)
	if cfg, _ := ReadConfig(ws.ConfigPath()); cfg.LogLevel != "debug" || cfg.Terminal != "iterm2" || cfg.HoldFor != "1h" {
		t.Errorf("after an edit by hand: %+v", cfg)
	}
	// A key ferrybox does not know would stop the next start: it says so, and
	// leaves the file as it is.
	odd := `{"terminal": "warp", "colour": "teal"}`
	os.WriteFile(ws.ConfigPath(), []byte(odd), 0o600)
	if _, v, _ = call(c, "GET", ""); !strings.Contains(v.Problem, "colour") {
		t.Errorf("problem: %+v", v)
	}
	if code, _, out := call(c, "PATCH", `{"terminal":"ghostty"}`); code == 200 || !strings.Contains(out, "colour") {
		t.Errorf("saved over an unknown key: %d %s", code, out)
	}
	if b, _ := os.ReadFile(ws.ConfigPath()); string(b) != odd {
		t.Errorf("file: %s", b)
	}
}

// Changes at once from the dashboard all end up in the file.
func TestSettingsAtOnce(t *testing.T) {
	d := startT(t, shortTempDir(t))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { d.changeSettings(func(c *Config) { c.Terminal = "warp" }) })
		wg.Go(func() { d.changeSettings(func(c *Config) { c.HoldFor = "2h" }) })
		wg.Go(func() { d.Status(context.Background()) })
	}
	wg.Wait()
	if cfg, err := ReadConfig(d.ws.ConfigPath()); err != nil || cfg.Terminal != "warp" || cfg.HoldFor != "2h" {
		t.Errorf("%+v %v", cfg, err)
	}
}

// A save by someone else between reading and writing wins.
func TestEditConfigSeesAnotherSave(t *testing.T) {
	ws := Workspace{Dir: shortTempDir(t)}
	theirs := `{"log_level": "debug"}`
	err := ws.EditConfig(func(c *Config) {
		os.WriteFile(ws.ConfigPath(), []byte(theirs), 0o600)
		c.Terminal = "warp"
	})
	if !errors.Is(err, ErrConfigChanged) {
		t.Errorf("error: %v", err)
	}
	if b, _ := os.ReadFile(ws.ConfigPath()); string(b) != theirs {
		t.Errorf("file: %s", b)
	}
}
