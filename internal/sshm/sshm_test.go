package sshm

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// tempHome makes a fake home folder with .ssh (0700). Tests never read or
// write the real ~/.ssh.
func tempHome(t *testing.T) Paths {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	return Paths{Home: home}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func localUser(t *testing.T) string {
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	return u.Username
}

func TestParseLine(t *testing.T) {
	for line, want := range map[string]Entry{
		"Host web":                           {Key: "host", Keyword: "Host", Args: []string{"web"}},
		"  HostName=10.0.0.1":                {Key: "hostname", Keyword: "HostName", Args: []string{"10.0.0.1"}},
		"User = deploy":                      {Key: "user", Keyword: "User", Args: []string{"deploy"}},
		"\tIdentityFile \"~/my keys/id\"":    {Key: "identityfile", Keyword: "IdentityFile", Args: []string{"~/my keys/id"}},
		"Host a b  c # comment here":         {Key: "host", Keyword: "Host", Args: []string{"a", "b", "c"}},
		`SetEnv FOO="a b" BAR='c"d'`:         {Key: "setenv", Keyword: "SetEnv", Args: []string{"FOO=a b", `BAR=c"d`}},
		`IdentityFile a\ b`:                  {Key: "identityfile", Keyword: "IdentityFile", Args: []string{"a b"}},
		"ProxyCommand ssh -W %h:%p jump # x": {Key: "proxycommand", Keyword: "ProxyCommand", Args: []string{"ssh -W %h:%p jump # x"}},
		"Port 22#notacomment":                {Key: "port", Keyword: "Port", Args: []string{"22#notacomment"}},
	} {
		e, ok, err := parseLine(line)
		if err != nil || !ok {
			t.Errorf("%q: ok=%v err=%v", line, ok, err)
			continue
		}
		e.Raw = ""
		if !reflect.DeepEqual(e, want) {
			t.Errorf("%q:\n got %#v\nwant %#v", line, e, want)
		}
	}
	for _, line := range []string{"", "   ", "# comment", "  # indented comment"} {
		if _, ok, _ := parseLine(line); ok {
			t.Errorf("%q parsed as an entry", line)
		}
	}
	if _, _, err := parseLine(`IdentityFile "unterminated`); err == nil {
		t.Error("unterminated quote accepted")
	}
}

func TestParseKeepsLinesAndBlocks(t *testing.T) {
	src := "# my config\nServerAliveInterval 30\n\nHost web\n  HostName 10.0.0.1\n  # note\n  User a\n\nMatch host *.prod\n  User ops\n"
	f, err := Parse("x", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if string(f.Bytes()) != src {
		t.Errorf("round trip changed the file:\n%s", f.Bytes())
	}
	bs := f.Blocks()
	if len(bs) != 3 || bs[0].Kind != Global || len(bs[0].Entries) != 1 || bs[1].Kind != HostBlock || bs[1].Header != 4 || bs[1].End != 7 || bs[2].Kind != MatchBlock {
		t.Errorf("blocks = %+v", bs)
	}
	if _, err := Parse("bad", []byte("Host a\n  User \"x\n")); err == nil || !strings.Contains(err.Error(), "bad:2:") {
		t.Errorf("parse error = %v", err)
	}
}

func TestGlobMatch(t *testing.T) {
	for _, tc := range []struct {
		pattern, s string
		ok         bool
	}{
		{"*", "anything", true}, {"web?", "web1", true}, {"web?", "web12", false},
		{"*.prod", "api.prod", true}, {"*.prod", "prod", false}, {"a[1]", "a[1]", true},
		{"a*", "a/b", true},
	} {
		if globMatch(tc.pattern, tc.s) != tc.ok {
			t.Errorf("%q ~ %q: want %v", tc.pattern, tc.s, tc.ok)
		}
	}
	if !matchHostLine("api.prod", []string{"*.prod", "!bastion.prod"}) || matchHostLine("bastion.prod", []string{"*.prod", "!bastion.prod"}) {
		t.Error("negation")
	}
	// Host patterns are case-sensitive (TestResolveMatchesSSH checks ssh agrees).
	if matchHostLine("web2", []string{"WEB2"}) || !matchHostLine("WEB2", []string{"WEB2"}) {
		t.Error("Host pattern case")
	}
}

func TestIncludePaths(t *testing.T) {
	p := tempHome(t)
	write(t, filepath.Join(p.Home, ".ssh", "conf.d", "a.conf"), "Host a\n  HostName a.example\n")
	write(t, filepath.Join(p.Home, ".ssh", "conf.d", "b.conf"), "Host b\n  HostName b.example\n")
	write(t, filepath.Join(p.Home, ".ssh", "other"), "Host o\n  HostName o.example\n")
	write(t, p.UserConfig(), "Include conf.d/*.conf\nInclude ~/.ssh/other\nInclude missing-file\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, h := range c.Hosts("me") {
		names = append(names, h.Name+"="+h.HostName)
	}
	if got := strings.Join(names, ","); got != "a=a.example,b=b.example,o=o.example" {
		t.Errorf("hosts = %s", got)
	}
	if _, ok := c.ModTimes[filepath.Join(p.Home, ".ssh", "missing-file")]; !ok {
		t.Error("a missing Include target is not watched")
	}
	if _, ok := c.ModTimes[filepath.Join(p.Home, ".ssh", "conf.d")]; !ok {
		t.Error("a globbed Include folder is not watched")
	}
}

func TestIncludeLoop(t *testing.T) {
	p := tempHome(t)
	write(t, p.UserConfig(), "Include ~/.ssh/config\nHost a\n")
	if _, err := Load(p); err != nil {
		t.Fatalf("self-include: %v", err) // read once, like ssh's depth guard would stop it
	}
}

// sshG runs `ssh -G -F config host` and returns its settings. ssh reads
// only that file (no system config) and writes nothing.
func sshG(t *testing.T, config, host string) map[string][]string {
	t.Helper()
	cmd := exec.Command("ssh", "-G", "-F", config, host)
	cmd.Env = append(os.Environ(), "HOME="+filepath.Dir(filepath.Dir(config)))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("ssh -G %s: %v", host, err)
	}
	m := map[string][]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), " ")
		m[k] = append(m[k], v)
	}
	return m
}

// TestResolveMatchesSSH is the main check: for every host, ferrybox must
// resolve what `ssh -G` does. Includes use absolute paths, because ssh
// expands ~ from the password database, not $HOME.
func TestResolveMatchesSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh not installed")
	}
	p := tempHome(t)
	ssh := filepath.Join(p.Home, ".ssh")
	write(t, filepath.Join(ssh, "inc", "10-db.conf"), `
Host db db-replica
  HostName db.internal
  LocalForward 5432 localhost:5432
  IdentityFile `+ssh+`/id_db
`)
	write(t, filepath.Join(ssh, "inc", "20-tail.conf"), `
Host *
  ServerAliveInterval 60
`)
	write(t, filepath.Join(ssh, "web-extra.conf"), `
  Port 2200
Host other-from-include
  HostName other.example
`)
	write(t, filepath.Join(ssh, "never.conf"), `
Host never
  HostName never.example
`)
	write(t, p.UserConfig(), `# test config
Include `+ssh+`/inc/10-*.conf

Host web WEB2
  HostName %h.example.com
  User = deploy
  IdentityFile "`+ssh+`/id web"
  IdentityFile `+ssh+`/id_web2
  Include `+ssh+`/web-extra.conf
  User ignored-second-value

Host nope
  Include `+ssh+`/never.conf

Host *.prod !bastion.prod
  ProxyJump bastion.prod
  User ops

Match originalhost api.prod
  Port 2022

Match host api.prod.internal
  Port 9999

Host api.prod
  HostName api.prod.internal

Match user ops !originalhost db.prod
  IdentityFile `+ssh+`/id_ops

Match all
  Compression yes

Host bastion.prod
  HostName 203.0.113.10
  User jump

Host lower
  hostname LOWER.example
  USER Someone

Include `+ssh+`/inc/20-*.conf
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	me := localUser(t)
	hosts := []string{"web", "web2", "WEB2", "Web", "API.prod", "db", "db-replica", "api.prod", "db.prod", "bastion.prod", "lower", "other-from-include", "never", "unknown-host"}
	for _, h := range hosts {
		r := c.Resolve(h, me)
		if len(r.Uncertain) > 0 {
			t.Errorf("%s: uncertain %v", h, r.Uncertain)
		}
		g := sshG(t, p.UserConfig(), h)
		check := func(field, ours string) {
			if theirs := strings.Join(g[field], ","); !strings.EqualFold(theirs, ours) {
				t.Errorf("%s: %s = %q, ssh -G says %q", h, field, ours, theirs)
			}
		}
		check("hostname", r.HostName())
		check("user", r.User())
		check("port", strconv.Itoa(r.Port()))
		check("proxyjump", r.ProxyJump())
		if ids := r.IdentityFiles(); len(ids) > 0 {
			check("identityfile", strings.Join(ids, ","))
		}
		if v, ok := r.Get("serveraliveinterval"); ok {
			check("serveraliveinterval", v.String())
		}
		if v, ok := r.Get("compression"); ok {
			check("compression", v.String())
		}
		if n := len(r.All("localforward")); n != len(g["localforward"]) {
			t.Errorf("%s: %d LocalForwards, ssh -G has %d", h, n, len(g["localforward"]))
		}
	}
}

func TestHostsList(t *testing.T) {
	p := tempHome(t)
	write(t, p.FerryboxConfig(), "Host fb1\n  HostName fb1.example\n  User fbuser\nHost shared\n  HostName from-ferrybox\n")
	write(t, p.UserConfig(), "Host *\n  User wildcard\nHost u1 u2 *.x !no\n  HostName u.example\n  Port 2222\nHost shared\n  HostName from-user\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Linked {
		t.Fatal("Linked without the Include line")
	}
	got := map[string]Host{}
	var order []string
	for _, h := range c.Hosts("me") {
		key := h.Name
		if h.Shadowed {
			key += "(shadowed)"
		}
		got[key] = h
		order = append(order, key)
	}
	if s := strings.Join(order, ","); s != "fb1,shared,u1,u2,shared(shadowed)" {
		t.Errorf("order = %s", s)
	}
	// Not linked yet: ferrybox's hosts are resolved as if the Include line
	// were at the top, so its values come first.
	if h := got["fb1"]; h.Source != FromFerrybox || h.HostName != "fb1.example" || h.User != "fbuser" || h.Port != 22 {
		t.Errorf("fb1 = %+v", h)
	}
	if h := got["u1"]; h.Source != FromUser || h.HostName != "u.example" || h.User != "wildcard" || h.Port != 2222 || h.Line != 3 {
		t.Errorf("u1 = %+v", h)
	}
	if h := got["shared"]; h.Source != FromFerrybox || h.HostName != "from-ferrybox" {
		t.Errorf("shared = %+v", h)
	}
	if h, ok := c.Host("u2", "me"); !ok || h.Name != "u2" {
		t.Errorf("Host(u2) = %+v %v", h, ok)
	}
	if _, ok := c.Host("U2", "me"); ok {
		t.Error("Host(U2) found u2; ssh names are case-sensitive")
	}

	// Linked: the user's file Includes ferrybox's at the top.
	write(t, p.UserConfig(), IncludeLine+"\n"+"Host shared\n  HostName from-user\n")
	c, _ = Load(p)
	if !c.Linked {
		t.Fatal("not Linked")
	}
	if h, _ := c.Host("shared", "me"); h.Source != FromFerrybox || h.HostName != "from-ferrybox" {
		t.Errorf("linked shared = %+v", h)
	}
}
