package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/setup"
	"github.com/Phuzle/ferrybox/internal/web"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

const testBin = "/usr/local/bin/ferrybox"

// useFakeAlm installs internal/setup's fake alm program, with links, and an
// answer on a terminal ("" is no terminal). It returns the fake's folder.
func useFakeAlm(t *testing.T, answer string, links ...string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FAKE_ALM", dir)
	os.WriteFile(filepath.Join(dir, "links"), []byte(strings.Join(append(links, ""), "\n")), 0o600)
	path, err := filepath.Abs("../../internal/setup/testdata/fake-alm.sh")
	if err != nil {
		t.Fatal(err)
	}
	oldLook, oldRun, oldIn, oldTTY := almLookPath, almRunner, keysStdin, stdinIsTTY
	almLookPath = func() (string, error) { return path, nil }
	almRunner = setup.ExecRunner{}
	keysStdin = strings.NewReader(answer)
	stdinIsTTY = func() bool { return answer != "" }
	t.Cleanup(func() { almLookPath, almRunner, keysStdin, stdinIsTTY = oldLook, oldRun, oldIn, oldTTY })
	return dir
}

func fileText(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func dashboardURL(t *testing.T, ws string) string {
	t.Helper()
	cfg, err := daemon.ReadConfig(filepath.Join(ws, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.DashboardURL
}

// Plain setup runs alm only after a yes.
func TestSetupAsksBeforeAlm(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		args         []string
		linked       bool
		out          string
	}{
		{"yes", "y\n", nil, true, "Linked https://" + httpsHost()},
		{"no", "n\n", nil, false, "Skipped"},
		{"just return", "\n", nil, false, "Skipped"},
		{"no terminal", "", nil, false, "setup --https"},
		{"service only", "y\n", []string{"--service-only"}, false, ""},
		{"dry run", "y\n", []string{"--dry-run"}, false, "Would ask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useFake(t, "darwin", nil)
			alm := useFakeAlm(t, tc.answer)
			ws := shortTempDir(t)
			code, out, errOut := runCLI(append([]string{"setup", "-workspace", ws, "-binary", testBin}, tc.args...)...)
			if code != exitOK || !strings.Contains(out, tc.out) {
				t.Errorf("code %d, stdout %q, stderr %q", code, out, errOut)
			}
			if calls := fileText(filepath.Join(alm, "calls")); (calls != "") != tc.linked {
				t.Errorf("alm calls %q", calls)
			}
			want := ""
			if tc.linked {
				want = "https://" + httpsHost()
			}
			if got := dashboardURL(t, ws); got != want {
				t.Errorf("dashboard_url %q, want %q", got, want)
			}
		})
	}
}

func TestSetupHTTPSAndBack(t *testing.T) {
	f := useFake(t, "darwin", nil)
	other := "app.test port 5173"
	alm := useFakeAlm(t, "", other)
	ws := shortTempDir(t)
	cfgPath := filepath.Join(ws, "config.json")
	os.WriteFile(cfgPath, []byte(`{"http_addr": "127.0.0.1:7555", "terminal": "iterm2"}`), 0o600)

	// Without -y and with nobody to say yes, alm is not run. The question
	// says what the restart does.
	if code, out, _ := runCLI("setup", "--https", "-workspace", ws); code != exitError || !strings.Contains(out, "Nothing was changed") || !strings.Contains(out, "open tunnels close for a moment") {
		t.Errorf("unanswered: %d %q", code, out)
	}
	if code, out, _ := runCLI("setup", "--https", "--dry-run", "-workspace", ws); code != exitOK || !strings.Contains(out, "proxy --source=port :7555 "+httpsHost()) {
		t.Errorf("dry run: %d %q", code, out)
	}
	if calls := fileText(filepath.Join(alm, "calls")); calls != "" {
		t.Fatalf("alm ran without a yes: %q", calls)
	}

	// With the service installed, --https restarts it.
	if code, _, errOut := runCLI("setup", "--service-only", "-workspace", ws, "-binary", testBin); code != exitOK {
		t.Fatal(errOut)
	}
	f.calls, f.replies = nil, map[string]fakeReply{"launchctl print": {out: "\tstate = running\n\tpid = 4242\n"}}
	code, out, errOut := runCLI("setup", "--https", "-y", "-workspace", ws)
	if code != exitOK || !strings.Contains(out, "Restarted the launchd service") || !strings.Contains(out, "https://"+httpsHost()+" (also http://127.0.0.1:7555)") {
		t.Errorf("--https: %d %q %q", code, out, errOut)
	}
	if got := strings.Join(f.calls, "\n"); !strings.Contains(got, "launchctl bootstrap") {
		t.Errorf("service calls:\n%s", got)
	}
	if got := fileText(filepath.Join(alm, "links")); got != other+"\n"+httpsHost()+" port 7555\n" {
		t.Errorf("links %q", got)
	}
	cfg, err := daemon.ReadConfig(cfgPath)
	if err != nil || cfg.DashboardURL != "https://"+httpsHost() || cfg.Terminal != "iterm2" || cfg.HTTPAddr != "127.0.0.1:7555" {
		t.Errorf("config %+v %v", cfg, err)
	}
	if fi, _ := os.Stat(cfgPath); fi.Mode().Perm() != 0o600 {
		t.Errorf("config mode %o", fi.Mode().Perm())
	}
	// Setup again has nothing left to ask.
	if _, out, _ := runCLI("setup", "--dry-run", "-workspace", ws, "-binary", testBin); strings.Contains(out, "Would ask") {
		t.Errorf("asks again: %q", out)
	}

	// One command undoes it.
	code, out, errOut = runCLI("setup", "--remove-https", "-workspace", ws)
	if code != exitOK || !strings.Contains(out, "Removed the alm proxy link") || !strings.Contains(out, "Dashboard: http://127.0.0.1:7555\n") {
		t.Errorf("--remove-https: %d %q %q", code, out, errOut)
	}
	if got := fileText(filepath.Join(alm, "links")); got != other+"\n" {
		t.Errorf("links after removing %q", got)
	}
	if strings.Contains(fileText(cfgPath), "dashboard_url") {
		t.Errorf("config after removing:\n%s", fileText(cfgPath))
	}
	if code, _, errOut := runCLI("setup", "--remove-https", "-workspace", ws); code != exitOK {
		t.Errorf("removing twice: %d %q", code, errOut)
	}
}

func TestSetupHTTPSRefusals(t *testing.T) {
	useFake(t, "darwin", nil)
	// The name is taken: neither command touches that link.
	taken := httpsHost() + " serve ferrybox-dev"
	alm := useFakeAlm(t, "", taken)
	ws := shortTempDir(t)
	code, _, errOut := runCLI("setup", "--https", "-y", "-workspace", ws)
	if code != exitError || !strings.Contains(errOut, "already linked to something else") || !strings.Contains(errOut, "alm proxy rm "+httpsHost()) {
		t.Errorf("taken: %d %q", code, errOut)
	}
	if _, _, errOut := runCLI("setup", "--remove-https", "-workspace", ws); !strings.Contains(errOut, "Left the link alone") {
		t.Errorf("removing another's link: %q", errOut)
	}
	if got := fileText(filepath.Join(alm, "links")); got != taken+"\n" || dashboardURL(t, ws) != "" {
		t.Errorf("links %q, dashboard_url %q", got, dashboardURL(t, ws))
	}

	// alm fails: no link, no setting; plain setup still installs the service.
	alm = useFakeAlm(t, "y\n")
	os.WriteFile(filepath.Join(alm, "fail"), nil, 0o600)
	code, out, errOut := runCLI("setup", "-workspace", ws, "-binary", testBin)
	if code != exitError || !strings.Contains(errOut, "couldn't trust") || !strings.Contains(out, "Loaded the launchd service") {
		t.Errorf("failing alm: %d %q %q", code, out, errOut)
	}
	if got := fileText(filepath.Join(alm, "links")); got != "" || dashboardURL(t, ws) != "" {
		t.Errorf("links %q, dashboard_url %q", got, dashboardURL(t, ws))
	}

	// alm reaches 127.0.0.1 only.
	v6 := shortTempDir(t)
	os.WriteFile(filepath.Join(v6, "config.json"), []byte(`{"http_addr": "[::1]:7555"}`), 0o600)
	if code, _, errOut := runCLI("setup", "--https", "-y", "-workspace", v6); code != exitError || !strings.Contains(errOut, "127.0.0.1") {
		t.Errorf("::1: %d %q", code, errOut)
	}

	// Without alm, --https says how.
	almLookPath = func() (string, error) { return "", os.ErrNotExist }
	code, _, errOut = runCLI("setup", "--https", "-workspace", ws)
	if code != exitError || !strings.Contains(errOut, "install alm") || !strings.Contains(errOut, "X-Forwarded-Proto: https") {
		t.Errorf("no alm: %d %q", code, errOut)
	}
}

// alertLinks records the page each desktop alert opens.
type alertLinks struct{ c chan string }

func (a alertLinks) Alert(context.Context, string, string) error { return nil }
func (a alertLinks) AlertLink(_ context.Context, _, _, url, _ string) error {
	a.c <- url
	return nil
}

// The dashboard works at both addresses: through an HTTPS proxy that does
// what alm proxy does (the Host kept, X-Forwarded-* set by the proxy), and
// directly. Sign-in, live events and an alert's page on each; foreign Hosts
// and Origins refused on each.
func TestDashboardAtBothAddresses(t *testing.T) {
	const host = "ferrybox.localhost"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // the port the config names
	ws := shortTempDir(t)
	os.WriteFile(filepath.Join(ws, "config.json"), []byte(`{"http_addr": "`+addr+`", "dashboard_url": "https://`+host+`"}`), 0o600)
	alerts := alertLinks{make(chan string, 4)}
	events := &notify.Service{Alerter: alerts}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, Version: "t", Services: []daemon.Service{events}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Shutdown(context.Background()) })
	webtest.SignIn(t, d.DB().DB, d.HTTPAddr()) // sets the password

	proxy := httptest.NewTLSServer(&httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.SetURL(&url.URL{Scheme: "http", Host: d.HTTPAddr()})
		pr.SetXForwarded()
		pr.Out.Host = pr.In.Host
	}})
	t.Cleanup(proxy.Close)
	client := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar, Timeout: 20 * time.Second, Transport: &http.Transport{
			// The proxy's test certificate names other hosts; the name goes to it as .localhost names do.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			DialContext: func(ctx context.Context, network, a string) (net.Conn, error) {
				if strings.HasSuffix(a, ":443") {
					a = proxy.Listener.Addr().String()
				}
				return (&net.Dialer{}).DialContext(ctx, network, a)
			},
		}}
		t.Cleanup(c.CloseIdleConnections)
		return c
	}
	call := func(c *http.Client, method, u, body string, hdr map[string]string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, u, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range hdr {
			if k == "Host" {
				req.Host = v
			}
			req.Header.Set(k, v)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	code := func(resp *http.Response) int {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	login := `{"password":"` + webtest.Password + `"}`

	for _, tc := range []struct {
		base, cookie string
		secure       bool
	}{
		{"https://" + host, web.SecureCookieName, true},
		{"http://" + d.HTTPAddr(), web.CookieName, false},
	} {
		c := client()
		if got := code(call(c, "GET", tc.base+"/v1/status", "", nil)); got != 401 {
			t.Errorf("%s without a session: %d", tc.base, got)
		}
		own := map[string]string{"Origin": tc.base, "Sec-Fetch-Site": "same-origin"}
		for name, hdr := range map[string]map[string]string{
			"foreign Origin":           {"Origin": "https://evil.example"},
			"another .localhost name":  {"Origin": "https://evil.localhost"},
			"cross-site":               {"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"},
			"same-site, a sub-name":    {"Origin": "https://x." + host, "Sec-Fetch-Site": "same-site"},
			"foreign Host":             {"Host": "evil.example"},
			"unlisted .localhost Host": {"Host": "other.localhost"},
			"forged X-Forwarded-Host":  {"Host": "evil.example", "X-Forwarded-Host": host},
		} {
			if got := code(call(c, "POST", tc.base+"/v1/auth/login", login, hdr)); got != 403 {
				t.Errorf("%s, %s: %d, want 403", tc.base, name, got)
			}
		}
		// A client cannot talk the direct address into an https cookie, nor
		// the proxied one out of it.
		own["X-Forwarded-Proto"] = map[bool]string{true: "http", false: "https"}[tc.secure]
		resp := call(c, "POST", tc.base+"/v1/auth/login", login, own)
		cs := resp.Cookies()
		if got := code(resp); got != 204 || len(cs) != 1 || cs[0].Name != tc.cookie || cs[0].Secure != tc.secure || !cs[0].HttpOnly || cs[0].SameSite != http.SameSiteStrictMode {
			t.Fatalf("%s sign-in: %d %+v", tc.base, got, cs)
		}
		if got := code(call(c, "GET", tc.base+"/v1/status", "", nil)); got != 200 {
			t.Errorf("%s signed in: %d", tc.base, got)
		}

		// Live events arrive while the response is open.
		stream := call(c, "GET", tc.base+"/v1/notifications/stream", "", nil)
		if stream.StatusCode != 200 {
			t.Fatalf("%s stream: %d", tc.base, stream.StatusCode)
		}
		if err := events.Post(context.Background(), notify.Event{Kind: notify.HostDown, Title: "web is down " + tc.cookie, Link: "/ssh/hosts", Key: tc.cookie}); err != nil {
			t.Fatal(err)
		}
		found := false
		for sc := bufio.NewScanner(stream.Body); !found && sc.Scan(); {
			found = strings.Contains(sc.Text(), "web is down "+tc.cookie)
		}
		stream.Body.Close()
		if !found {
			t.Errorf("%s: no live event", tc.base)
		}
		// The alert opens the HTTPS address; the page is on both.
		select {
		case u := <-alerts.c:
			if u != "https://"+host+"/ssh/hosts" {
				t.Errorf("alert opens %s", u)
			}
			for _, page := range []string{u, tc.base + "/ssh/hosts"} {
				if got := code(call(c, "GET", page, "", nil)); got != 200 {
					t.Errorf("GET %s: %d", page, got)
				}
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: no alert", tc.base)
		}
	}
	_, out, _ := runCLI("status", "-workspace", ws)
	if !strings.Contains(out, "dashboard  https://"+host+" (also http://"+d.HTTPAddr()+")") {
		t.Errorf("status:\n%s", out)
	}
}
