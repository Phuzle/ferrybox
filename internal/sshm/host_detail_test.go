package sshm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
)

const (
	knownWeb   = "web.example.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	knownOther = "other.example.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	knownPort  = "[web.example.com]:2222 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
)

func TestHostKnownHosts(t *testing.T) {
	p := tempHome(t)
	write(t, p.UserConfig(), "Host web\n  HostName web.example.com\n  ProxyCommand nc %h %p\n")
	user := filepath.Join(p.Home, ".ssh", "known_hosts")
	write(t, user, knownOther+"\n"+knownWeb+"\n"+knownPort+"\n")
	hc := startChecker(t, p, nil)
	var asked string
	hc.Settings = func(_ context.Context, host string) (map[string]string, error) {
		asked = host
		return map[string]string{
			"hostname":             "web.example.com",
			"port":                 "22",
			"proxycommand":         "nc %h %p",
			"userknownhostsfile":   "~/.ssh/known_hosts ~/.ssh/known_hosts2",
			"globalknownhostsfile": "none",
		}, nil
	}
	waitHealth(t, hc, "web", func(h Health) bool { return h.Error != "" })

	srv := httptest.NewServer(api.NewHTTPHandler(statusBackend{}, hc.Routes()...))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/v1/hosts/web/known-hosts")
	if err != nil {
		t.Fatal(err)
	}
	var got HostKnownHosts
	json.NewDecoder(resp.Body).Decode(&got)
	resp.Body.Close()
	if resp.StatusCode != 200 || asked != "web" {
		t.Fatalf("GET known-hosts: %d, asked ssh -G about %q", resp.StatusCode, asked)
	}
	if got.Name != "web.example.com" || got.Port != 22 || !got.Proxied || len(got.Files) != 2 || got.Files[0] != user {
		t.Errorf("target: %+v", got)
	}
	// Only the entry for port 22: not other.example.com, nor [web]:2222.
	if len(got.Entries) != 1 || got.Entries[0].Line != 2 || got.Entries[0].Type != "ssh-ed25519" || got.Entries[0].Fingerprint == "" {
		t.Errorf("entries: %+v", got.Entries)
	}

	resp, _ = http.Get(srv.URL + "/v1/hosts/nope/known-hosts")
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("unknown host: %d", resp.StatusCode)
	}
}

func TestHostProxyCommand(t *testing.T) {
	p := tempHome(t)
	write(t, p.UserConfig(), "Host piped\n  ProxyCommand ssh -W %h:%p bastion\nHost plain\n  HostName 192.0.2.1\n  ProxyCommand none\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	piped, _ := c.Host("piped", "me")
	plain, _ := c.Host("plain", "me")
	if piped.ProxyCommand != "ssh -W %h:%p bastion" || plain.ProxyCommand != "" {
		t.Errorf("ProxyCommand: %q, %q", piped.ProxyCommand, plain.ProxyCommand)
	}
}

// One login check per host at a time, and at most maxLoginChecks.
func TestLoginCheckLimits(t *testing.T) {
	hc := &HealthChecker{}
	if !hc.startLogin("a") || hc.startLogin("a") {
		t.Fatal("a second check of the same host started")
	}
	for _, n := range []string{"b", "c", "d"} {
		if !hc.startLogin(n) {
			t.Fatalf("check of %s refused", n)
		}
	}
	if hc.startLogin("e") {
		t.Error("more than maxLoginChecks ran")
	}
	hc.endLogin("a", HandshakeResult{Result: "auth_failed"})
	if !hc.startLogin("e") {
		t.Error("a finished check still counts")
	}
	if lc := hc.loginOf("a"); lc == nil || lc.Result != "auth_failed" || lc.CheckedAt.IsZero() {
		t.Errorf("loginOf: %+v", lc)
	}
	if hc.loginOf("zz") != nil {
		t.Error("a host never checked has a login check")
	}
}
