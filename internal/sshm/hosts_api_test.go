package sshm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

type hostsEnv struct {
	t    *testing.T
	p    Paths
	e    *HostEditor
	srv  *httptest.Server
	key  keys.Key
	sock string
	now  time.Time
}

func newHostsEnv(t *testing.T) *hostsEnv {
	t.Helper()
	p := tempHome(t)
	m := keys.NewManager(store.NewMemory(), keys.NewMemRepo(), p.Home)
	k, err := m.New(context.Background(), keys.NewRequest{Name: "vps-key"})
	if err != nil {
		t.Fatal(err)
	}
	he := &hostsEnv{t: t, p: p, key: k, sock: filepath.Join(p.Home, "ws", "agent.sock"),
		now: time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)}
	he.e = &HostEditor{Paths: p, Keys: m, AgentSocket: he.sock, Now: func() time.Time { return he.now }}
	stop, err := he.e.Start(context.Background(), fakeHost{log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(context.Background()) })
	// With HealthChecker's routes too: the patterns must not clash.
	hc := &HealthChecker{Watcher: &Watcher{Paths: p}}
	he.srv = httptest.NewServer(api.NewHTTPHandler(statusBackend{}, append(hc.Routes(), he.e.Routes()...)...))
	t.Cleanup(he.srv.Close)
	return he
}

func (he *hostsEnv) do(method, path string, body any) (int, []byte) {
	he.t.Helper()
	var r io.Reader
	if s, ok := body.(string); ok {
		r = strings.NewReader(s)
	} else if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, he.srv.URL+path, r)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		he.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (he *hostsEnv) want(code int, method, path string, body any) []byte {
	he.t.Helper()
	got, b := he.do(method, path, body)
	if got != code {
		he.t.Fatalf("%s %s: %d %s, want %d", method, path, got, b, code)
	}
	return b
}

// sshGLinked runs ssh -G on a copy of ~/.ssh/config whose Include line names
// ferrybox's file by its full path: ssh expands ~ from the password database,
// not $HOME, so the real line would read the real home's file.
func (he *hostsEnv) sshGLinked(host string) map[string][]string {
	he.t.Helper()
	b, err := os.ReadFile(he.p.UserConfig())
	if err != nil {
		he.t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), IncludeLine+"\n") {
		he.t.Fatalf("~/.ssh/config does not start with the Include line:\n%s", b)
	}
	cfg := filepath.Join(he.p.Home, ".ssh", "config.resolved")
	text := strings.Replace(string(b), IncludeLine, "Include "+he.p.FerryboxConfig(), 1)
	if err := os.WriteFile(cfg, []byte(text), 0o600); err != nil {
		he.t.Fatal(err)
	}
	return sshG(he.t, cfg, host)
}

func TestHostsAPIAddLinkAndSSHResolves(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	he := newHostsEnv(t)
	orig := "Host mine\n  HostName mine.example\n"
	write(t, he.p.UserConfig(), orig)

	b := he.want(http.StatusCreated, "POST", "/v1/hosts", HostRequest{Name: "vps", Address: "203.0.113.7", User: "deploy", Port: 2222, Key: "vps-key"})
	var added HostResponse
	if err := json.Unmarshal(b, &added); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(keys.PublicDir(he.p.Home), he.key.ID+".pub")
	if h := added.Host; h.Name != "vps" || h.Source != FromFerrybox || h.HostName != "203.0.113.7" || h.User != "deploy" || h.Port != 2222 ||
		len(h.IdentityFiles) != 1 || h.IdentityFiles[0] != pub {
		t.Errorf("added %+v", h)
	}
	if added.Link.Linked {
		t.Errorf("linked before the Include: %+v", added.Link)
	}
	if got, _ := os.ReadFile(pub); !strings.HasPrefix(string(got), strings.Fields(he.key.PublicKey)[0]) {
		t.Errorf("%s holds %q", pub, got)
	}

	// ssh reads ferrybox's file as written.
	g := sshG(t, he.p.FerryboxConfig(), "vps")
	for key, want := range map[string]string{"hostname": "203.0.113.7", "user": "deploy", "port": "2222",
		"identityfile": pub, "identitiesonly": "yes", "identityagent": he.sock} {
		if got := strings.Join(g[key], ","); got != want {
			t.Errorf("ssh -G vps (ferrybox file): %s = %q, want %q", key, got, want)
		}
	}

	// The Include: GET reports it missing; the first POST only asks.
	var inc IncludeResponse
	json.Unmarshal(he.want(http.StatusOK, "GET", "/v1/ssh/include", nil), &inc)
	if inc.Link.Linked || inc.Line != IncludeLine || inc.File != he.p.UserConfig() {
		t.Errorf("GET include %+v", inc)
	}
	var ask IncludeConfirm
	json.Unmarshal(he.want(http.StatusConflict, "POST", "/v1/ssh/include", nil), &ask)
	if ask.Confirm == "" || ask.Line != IncludeLine {
		t.Fatalf("confirm %+v", ask)
	}
	if got, _ := os.ReadFile(he.p.UserConfig()); string(got) != orig {
		t.Fatalf("changed before confirming: %q", got)
	}
	he.want(http.StatusConflict, "POST", "/v1/ssh/include?confirm=wrong", nil)
	json.Unmarshal(he.want(http.StatusOK, "POST", "/v1/ssh/include?confirm="+ask.Confirm, nil), &inc)
	if !inc.Changed || !inc.Link.Linked || inc.Backup == "" {
		t.Errorf("POST include %+v", inc)
	}
	if got, _ := os.ReadFile(inc.Backup); string(got) != orig {
		t.Errorf("backup holds %q", got)
	}
	if got, _ := os.ReadFile(he.p.UserConfig()); string(got) != IncludeLine+"\n"+orig {
		t.Errorf("~/.ssh/config is %q", got)
	}

	// `ssh vps` now resolves to the new host, and the user's own still works.
	g = he.sshGLinked("vps")
	for key, want := range map[string]string{"hostname": "203.0.113.7", "user": "deploy", "port": "2222",
		"identityfile": pub, "identitiesonly": "yes", "identityagent": he.sock} {
		if got := strings.Join(g[key], ","); got != want {
			t.Errorf("ssh -G vps: %s = %q, want %q", key, got, want)
		}
	}
	if got := strings.Join(he.sshGLinked("mine")["hostname"], ","); got != "mine.example" {
		t.Errorf("ssh -G mine: hostname %q", got)
	}

	// Linked already: no token, no second backup.
	inc = IncludeResponse{}
	json.Unmarshal(he.want(http.StatusOK, "POST", "/v1/ssh/include", nil), &inc)
	if inc.Changed || inc.Backup != "" {
		t.Errorf("second POST include %+v", inc)
	}
}

func TestHostsAPIIncludeToken(t *testing.T) {
	he := newHostsEnv(t)
	var ask IncludeConfirm
	json.Unmarshal(he.want(http.StatusConflict, "POST", "/v1/ssh/include", nil), &ask)
	he.now = he.now.Add(ConfirmFor)
	he.want(http.StatusConflict, "POST", "/v1/ssh/include?confirm="+ask.Confirm, nil) // expired
	if _, err := os.Stat(he.p.UserConfig()); err == nil {
		t.Fatal("an expired token wrote ~/.ssh/config")
	}
	json.Unmarshal(he.want(http.StatusConflict, "POST", "/v1/ssh/include", nil), &ask)
	he.want(http.StatusConflict, "POST", "/v1/ssh/include?confirm="+ask.Confirm+"x", nil)
	if _, err := os.Stat(he.p.UserConfig()); err == nil {
		t.Fatal("wrote without a good token")
	}
	// A wrong guess does not burn the real token.
	he.want(http.StatusOK, "POST", "/v1/ssh/include?confirm="+ask.Confirm, nil)
}

func TestHostsAPIIncludeTokenOneUse(t *testing.T) {
	he := newHostsEnv(t)
	var ask IncludeConfirm
	json.Unmarshal(he.want(http.StatusConflict, "POST", "/v1/ssh/include", nil), &ask)
	var inc IncludeResponse
	json.Unmarshal(he.want(http.StatusOK, "POST", "/v1/ssh/include?confirm="+ask.Confirm, nil), &inc)
	if !inc.Changed || inc.Backup != "" { // no file before: nothing to back up
		t.Errorf("POST include %+v", inc)
	}
	if got, _ := os.ReadFile(he.p.UserConfig()); string(got) != IncludeLine+"\n" {
		t.Errorf("new ~/.ssh/config %q", got)
	}
	// Unlink by hand, then the old token must not work again.
	os.WriteFile(he.p.UserConfig(), nil, 0o600)
	he.want(http.StatusConflict, "POST", "/v1/ssh/include?confirm="+ask.Confirm, nil)
	if got, _ := os.ReadFile(he.p.UserConfig()); len(got) != 0 {
		t.Errorf("a used token wrote again: %q", got)
	}
}

func TestHostsAPIIncludeInsideBlock(t *testing.T) {
	he := newHostsEnv(t)
	write(t, he.p.UserConfig(), "Host a\n  Include "+he.p.FerryboxConfig()+"\n")
	write(t, he.p.FerryboxConfig(), "")
	b := he.want(http.StatusConflict, "POST", "/v1/ssh/include", nil)
	if !strings.Contains(string(b), "inside a Host block") {
		t.Errorf("POST include %s", b)
	}
}

func TestHostsAPIRemoveInclude(t *testing.T) {
	he := newHostsEnv(t)
	orig := "Host mine\n  HostName mine.example\n"
	write(t, he.p.UserConfig(), orig)
	remove := func() (ask IncludeConfirm) {
		t.Helper()
		json.Unmarshal(he.want(http.StatusConflict, "DELETE", "/v1/ssh/include", nil), &ask)
		return ask
	}
	// Not linked: nothing to do.
	var inc IncludeResponse
	json.Unmarshal(he.want(http.StatusOK, "DELETE", "/v1/ssh/include", nil), &inc)
	if inc.Changed || inc.Link.Linked {
		t.Errorf("DELETE without a line: %+v", inc)
	}

	var add IncludeConfirm
	json.Unmarshal(he.want(http.StatusConflict, "POST", "/v1/ssh/include", nil), &add)
	he.want(http.StatusOK, "POST", "/v1/ssh/include?confirm="+add.Confirm, nil)
	linked, _ := os.ReadFile(he.p.UserConfig())
	ask := remove()
	if ask.Confirm == "" || ask.Line != IncludeLine || ask.File != he.p.UserConfig() {
		t.Fatalf("ask %+v", ask)
	}
	if got, _ := os.ReadFile(he.p.UserConfig()); string(got) != string(linked) {
		t.Fatal("the question changed ~/.ssh/config")
	}
	he.now = he.now.Add(ConfirmFor)
	he.want(http.StatusConflict, "DELETE", "/v1/ssh/include?confirm="+ask.Confirm, nil) // expired

	// The user edited the file meanwhile: only the line goes.
	edited := string(linked) + "Host later\n  HostName later.example\n"
	write(t, he.p.UserConfig(), edited)
	json.Unmarshal(he.want(http.StatusOK, "DELETE", "/v1/ssh/include?confirm="+remove().Confirm, nil), &inc)
	if !inc.Changed || inc.Link.Linked || inc.Backup == "" {
		t.Errorf("DELETE %+v", inc)
	}
	if got, _ := os.ReadFile(he.p.UserConfig()); string(got) != orig+"Host later\n  HostName later.example\n" {
		t.Errorf("after: %q", got)
	}
	if got, _ := os.ReadFile(inc.Backup); string(got) != edited {
		t.Errorf("backup: %q", got)
	}

	// A line the user wrote, inside a block, is theirs to remove.
	mine := "Host a\n  Include " + he.p.FerryboxConfig() + "\n"
	write(t, he.p.UserConfig(), mine)
	write(t, he.p.FerryboxConfig(), "")
	if b := he.want(http.StatusConflict, "DELETE", "/v1/ssh/include", nil); strings.Contains(string(b), "confirm\":") {
		t.Errorf("a token for a line that is not ferrybox's: %s", b)
	}
}

func TestHostsAPIEditRemove(t *testing.T) {
	he := newHostsEnv(t)
	write(t, he.p.UserConfig(), "Host mine\n  HostName mine.example\n")
	he.want(http.StatusCreated, "POST", "/v1/hosts", HostRequest{Name: "vps", Address: "vps.example", User: "deploy", Port: 2222, Key: he.key.ID})
	// Another option on the host, as `hosts edit -o` would add: PUT keeps it.
	c, _ := Load(he.p)
	nf, err := c.Ferrybox.SetHost("vps", []Option{{Keyword: "ServerAliveInterval", Args: []string{"30"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SaveFerrybox(nf); err != nil {
		t.Fatal(err)
	}

	var got HostResponse
	json.Unmarshal(he.want(http.StatusOK, "PUT", "/v1/hosts/vps", HostRequest{Address: "10.0.0.9"}), &got)
	if h := got.Host; h.HostName != "10.0.0.9" || h.User != LocalUser() || h.Port != 22 || len(h.IdentityFiles) != 0 {
		t.Errorf("after PUT %+v", h)
	}
	text, _ := os.ReadFile(he.p.FerryboxConfig())
	for _, gone := range []string{"User", "Port", "IdentityFile", "IdentitiesOnly"} {
		if strings.Contains(string(text), "  "+gone+" ") {
			t.Errorf("PUT left %s:\n%s", gone, text)
		}
	}
	for _, kept := range []string{"ServerAliveInterval 30", "IdentityAgent", "HostName 10.0.0.9"} {
		if !strings.Contains(string(text), kept) {
			t.Errorf("PUT lost %q:\n%s", kept, text)
		}
	}

	// The user's own hosts are not ferrybox's to change.
	he.want(http.StatusForbidden, "PUT", "/v1/hosts/mine", HostRequest{Address: "x.example"})
	he.want(http.StatusForbidden, "DELETE", "/v1/hosts/mine", nil)
	he.want(http.StatusNotFound, "PUT", "/v1/hosts/nope", HostRequest{Address: "x.example"})
	he.want(http.StatusNotFound, "DELETE", "/v1/hosts/nope", nil)
	he.want(http.StatusBadRequest, "PUT", "/v1/hosts/vps", HostRequest{Name: "other", Address: "x.example"})
	he.want(http.StatusBadRequest, "PUT", "/v1/hosts/vps", HostRequest{Address: "x.example;id"})
	he.want(http.StatusBadRequest, "PUT", "/v1/hosts/vps", HostRequest{Address: "x.example", User: "a|b"})
	if b, _ := os.ReadFile(he.p.UserConfig()); string(b) != "Host mine\n  HostName mine.example\n" {
		t.Errorf("~/.ssh/config changed: %q", b)
	}

	// DELETE asks first; the token is for vps only, and one use. It says when
	// ferrybox has its monitoring program there.
	var ask RemoveConfirm
	he.e.Monitored = func(host string) bool { return host == "vps" }
	json.Unmarshal(he.want(http.StatusConflict, "DELETE", "/v1/hosts/vps", nil), &ask)
	if ask.Confirm == "" || ask.Host.Name != "vps" || ask.Host.Source != FromFerrybox || !ask.Monitored {
		t.Fatalf("DELETE ask %+v", ask)
	}
	if c, _ = Load(he.p); !hasHost(c, "vps") {
		t.Fatal("the first DELETE removed vps")
	}
	he.want(http.StatusConflict, "DELETE", "/v1/hosts/vps?confirm=wrong", nil)
	he.want(http.StatusNoContent, "DELETE", "/v1/hosts/vps?confirm="+ask.Confirm, nil)
	c, _ = Load(he.p)
	if _, found := c.Host("vps", LocalUser()); found {
		t.Error("vps still there")
	}
	he.want(http.StatusNotFound, "DELETE", "/v1/hosts/vps?confirm="+ask.Confirm, nil)
}

func hasHost(c *Config, name string) bool {
	_, found := c.Host(name, LocalUser())
	return found
}

// A token confirms one change to one target: not another host, not the
// Include line, and not twice.
func TestHostsAPIConfirmBound(t *testing.T) {
	he := newHostsEnv(t)
	for _, n := range []string{"a", "b"} {
		he.want(http.StatusCreated, "POST", "/v1/hosts", HostRequest{Name: n, Address: n + ".example"})
	}
	var askA RemoveConfirm
	json.Unmarshal(he.want(http.StatusConflict, "DELETE", "/v1/hosts/a", nil), &askA)
	// Spent on the wrong host: b stays, and the token is gone.
	he.want(http.StatusConflict, "DELETE", "/v1/hosts/b?confirm="+askA.Confirm, nil)
	he.want(http.StatusConflict, "DELETE", "/v1/hosts/a?confirm="+askA.Confirm, nil)
	c, _ := Load(he.p)
	if !hasHost(c, "a") || !hasHost(c, "b") {
		t.Fatal("a token for another host removed one")
	}

	// A host's token does not add the Include line, nor the other way round.
	json.Unmarshal(he.want(http.StatusConflict, "DELETE", "/v1/hosts/a", nil), &askA)
	he.want(http.StatusConflict, "POST", "/v1/ssh/include?confirm="+askA.Confirm, nil)
	if _, err := os.Stat(he.p.UserConfig()); err == nil {
		t.Fatal("a DELETE token wrote ~/.ssh/config")
	}
	var askInc IncludeConfirm
	json.Unmarshal(he.want(http.StatusConflict, "POST", "/v1/ssh/include", nil), &askInc)
	he.want(http.StatusConflict, "DELETE", "/v1/hosts/a?confirm="+askInc.Confirm, nil)
	if c, _ = Load(he.p); !hasHost(c, "a") {
		t.Fatal("an Include token removed a host")
	}

	// Expired.
	json.Unmarshal(he.want(http.StatusConflict, "DELETE", "/v1/hosts/a", nil), &askA)
	he.now = he.now.Add(ConfirmFor)
	he.want(http.StatusConflict, "DELETE", "/v1/hosts/a?confirm="+askA.Confirm, nil)

	// Capped: past maxConfirms the oldest goes, the newest still works.
	json.Unmarshal(he.want(http.StatusConflict, "DELETE", "/v1/hosts/a", nil), &askA)
	var last RemoveConfirm
	for i := 0; i < maxConfirms; i++ {
		he.now = he.now.Add(time.Second)
		json.Unmarshal(he.want(http.StatusConflict, "DELETE", "/v1/hosts/b", nil), &last)
	}
	if n := he.e.confirms.len(); n != maxConfirms {
		t.Errorf("%d tokens kept, want %d", n, maxConfirms)
	}
	he.want(http.StatusConflict, "DELETE", "/v1/hosts/a?confirm="+askA.Confirm, nil)
	he.want(http.StatusNoContent, "DELETE", "/v1/hosts/b?confirm="+last.Confirm, nil)
	if c, _ = Load(he.p); !hasHost(c, "a") || hasHost(c, "b") {
		t.Error("after the cap: want a kept and b removed")
	}
}

func TestHostsAPIAddRefuses(t *testing.T) {
	he := newHostsEnv(t)
	write(t, he.p.UserConfig(), "Host mine\n  HostName mine.example\n")
	he.want(http.StatusCreated, "POST", "/v1/hosts", HostRequest{Name: "vps", Address: "vps.example"})
	he.want(http.StatusCreated, "POST", "/v1/hosts", HostRequest{Name: "Db_1.prod-eu", Address: "2001:db8::7", User: "ec2-user.x@corp+1"})
	before, _ := os.ReadFile(he.p.FerryboxConfig())

	for _, tc := range []struct {
		code int
		body any
	}{
		{http.StatusConflict, HostRequest{Name: "vps", Address: "other.example"}},
		{http.StatusConflict, HostRequest{Name: "mine", Address: "other.example"}},
		{http.StatusBadRequest, HostRequest{Address: "a.example"}},
		{http.StatusBadRequest, HostRequest{Name: "web*", Address: "a.example"}},
		{http.StatusBadRequest, HostRequest{Name: "-oProxyCommand=x", Address: "a.example"}},
		{http.StatusBadRequest, HostRequest{Name: "web"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example\n  ProxyCommand x"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example ProxyCommand"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "-oProxyCommand=x"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "%h"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", User: "a b"}},
		// Nothing a shell or ssh's %/${} expansion reads: ssh puts %n, %h and
		// %r into ProxyCommand and LocalCommand lines of the user's config.
		{http.StatusBadRequest, HostRequest{Name: "a;id", Address: "a.example"}},
		{http.StatusBadRequest, HostRequest{Name: "a%n", Address: "a.example"}},
		{http.StatusBadRequest, HostRequest{Name: "a$(id)", Address: "a.example"}},
		{http.StatusBadRequest, HostRequest{Name: ".web", Address: "a.example"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example;id"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "${HOME}"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example`id`"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "fe80::1%en0"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", User: "x;id"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", User: "${USER}"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", User: "%r"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", User: "-oProxyCommand=x"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", User: "x\nProxyCommand y"}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", Port: 70000}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", Port: -1}},
		{http.StatusBadRequest, HostRequest{Name: "web", Address: "a.example", Key: "no-such-key"}},
		{http.StatusBadRequest, `{"name":"web","address":"a.example","proxy_command":"x"}`},
		{http.StatusBadRequest, `not json`},
		{http.StatusRequestEntityTooLarge, `{"name":"` + strings.Repeat("a", maxHostBody) + `"}`},
	} {
		got, b := he.do("POST", "/v1/hosts", tc.body)
		if got != tc.code {
			t.Errorf("POST %v: %d %s, want %d", tc.body, got, b, tc.code)
		}
	}
	if after, _ := os.ReadFile(he.p.FerryboxConfig()); !bytes.Equal(before, after) {
		t.Errorf("a refused request changed ferrybox's file:\n%s", after)
	}
}

// A key with only its public half cannot log in through ferrybox.
func TestHostsAPIPublicOnlyKey(t *testing.T) {
	he := newHostsEnv(t)
	k := he.key
	k.ID, k.Name, k.Location = "0123456789ab", "pub-only", keys.PublicOnly
	if err := he.e.Keys.Repo.Add(k); err != nil {
		t.Fatal(err)
	}
	got, b := he.do("POST", "/v1/hosts", HostRequest{Name: "web", Address: "a.example", Key: "pub-only"})
	if got != http.StatusBadRequest {
		t.Errorf("public-only key: %d %s", got, b)
	}
}

var _ daemon.Router = (*HostEditor)(nil)
