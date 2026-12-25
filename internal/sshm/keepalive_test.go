package sshm

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestKeepAliveRoutes(t *testing.T) {
	he := newHostsEnv(t)
	put := func(code int, body string) KeepAliveView {
		t.Helper()
		var v KeepAliveView
		json.Unmarshal(he.want(code, "PUT", "/v1/ssh/keepalive", body), &v)
		return v
	}
	state := func(on, off, own string) {
		t.Helper()
		var v KeepAliveView
		json.Unmarshal(he.want(200, "GET", "/v1/ssh/keepalive", nil), &v)
		if got := strings.Join(v.On, " "); got != on {
			t.Errorf("on: %q, want %q", got, on)
		}
		if got := strings.Join(v.Off, " "); got != off {
			t.Errorf("off: %q, want %q", got, off)
		}
		if got := strings.Join(v.Own, " "); got != own {
			t.Errorf("own: %q, want %q", got, own)
		}
		if !slices.Equal(v.Lines, []string{"ServerAliveInterval 60", "ServerAliveCountMax 3"}) || v.File != he.p.FerryboxConfig() {
			t.Errorf("what it writes: %+v", v)
		}
	}
	state("", "", "")
	put(409, `{"on":true}`)

	for _, n := range []string{"web", "db", "slow"} {
		he.want(201, "POST", "/v1/hosts", HostRequest{Name: n, Address: n + ".example.com"})
	}
	// One host has values the user wrote, and one is on already.
	c, err := Load(he.p)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := c.Ferrybox.SetHost("slow", []Option{{Keyword: "ServerAliveInterval", Args: []string{"15"}}}, nil)
	f, _ = f.SetKeepAlive("db", true)
	if err := c.SaveFerrybox(f); err != nil {
		t.Fatal(err)
	}
	mixed, _ := os.ReadFile(he.p.FerryboxConfig())
	state("db", "web", "slow")

	v := put(200, `{"on":true}`)
	if !slices.Equal(v.Changed, []string{"web"}) || v.Backup == "" {
		t.Errorf("on: %+v", v)
	}
	if b, err := os.ReadFile(v.Backup); err != nil || string(b) != string(mixed) {
		t.Errorf("backup %v:\n%s", err, b)
	}
	state("web db", "", "slow")
	if b, _ := os.ReadFile(he.p.FerryboxConfig()); !strings.Contains(string(b), "ServerAliveInterval 15") {
		t.Errorf("the user's own values are gone:\n%s", b)
	}
	// Nothing to do: no write, no backup.
	if v := put(200, `{"on":true}`); len(v.Changed) != 0 || v.Backup != "" {
		t.Errorf("on again: %+v", v)
	}
	// Taking it back changes only the hosts it changed.
	if v := put(200, `{"on":false,"hosts":["web"]}`); !slices.Equal(v.Changed, []string{"web"}) {
		t.Errorf("undo: %+v", v)
	}
	state("db", "web", "slow")
	put(200, `{"on":false}`)
	state("", "web db", "slow")

	put(400, `{}`)
	put(400, `{"on":"yes"}`)
	put(400, `{"on":true,"interval":5}`)
	put(404, `{"on":true,"hosts":["nope"]}`)
	os.WriteFile(he.p.UserConfig(), []byte("Host theirs\n  HostName 10.0.0.9\n"), 0o600)
	put(403, `{"on":true,"hosts":["theirs"]}`)
}
