package proxy

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestCheckDomain(t *testing.T) {
	good := map[string]string{
		"example.com":           "example.com",
		"Shop.Example.COM":      "shop.example.com",
		"a.b.c.d.example.co.uk": "a.b.c.d.example.co.uk",
		"xn--bcher-kva.example": "xn--bcher-kva.example",
		"1password.example.com": "1password.example.com",
		"a-b.example.com":       "a-b.example.com",
		"shop.test":             "shop.test",
	}
	for in, want := range good {
		got, err := CheckDomain(in)
		if err != nil || got != want {
			t.Errorf("CheckDomain(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "com", "example.com.", ".example.com", "exa mple.com", "*.example.com", "example.com:443",
		"https://example.com", "example.com/x", "-a.example.com", "a-.example.com", "a..example.com",
		"192.168.1.1", "1.2.3.4", "bücher.example", "shop.localhost", "a.local", "example.com\nimport x",
		"example.com{", "exa\"mple.com", "example.com#x", "{$HOME}.example.com", "a_b.example.com",
		strings.Repeat("a", 64) + ".example.com", strings.Repeat("abcdefghi.", 26) + "com",
	}
	for _, in := range bad {
		if got, err := CheckDomain(in); err == nil || !errors.Is(err, ErrBadName) {
			t.Errorf("CheckDomain(%q) = %q, %v; want an error", in, got, err)
		}
	}
}

func TestCheckDomains(t *testing.T) {
	pw, err := NewPassword("admin", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	svc := []string{"web"}
	cases := []struct {
		name string
		ds   []Domain
		bad  string
	}{
		{"ok", []Domain{{Name: "example.com", Service: "web", Auth: &pw}, {Name: "www.example.com", RedirectTo: "Example.com"}}, ""},
		{"twice", []Domain{{Name: "example.com", Service: "web"}, {Name: "EXAMPLE.com", Service: "web"}}, "twice"},
		{"both", []Domain{{Name: "example.com", Service: "web", RedirectTo: "a.example.com"}}, "not both"},
		{"self", []Domain{{Name: "example.com", RedirectTo: "example.com"}}, "itself"},
		{"elsewhere", []Domain{{Name: "example.com", RedirectTo: "evil.example"}}, "not one"},
		{"chain", []Domain{{Name: "a.example.com", RedirectTo: "b.example.com"}, {Name: "b.example.com", RedirectTo: "c.example.com"}, {Name: "c.example.com", Service: "web"}}, "again"},
		{"nowhere", []Domain{{Name: "example.com"}}, "nowhere"},
		{"no service", []Domain{{Name: "example.com", Service: "db"}}, "not a web service"},
		{"password on redirect", []Domain{{Name: "example.com", Service: "web"}, {Name: "www.example.com", RedirectTo: "example.com", Auth: &pw}}, "put the password"},
		{"bad hash", []Domain{{Name: "example.com", Service: "web", Auth: &Password{User: "admin", Hash: "x\n}\nimport /etc/passwd"}}}, "bcrypt"},
		{"bad user", []Domain{{Name: "example.com", Service: "web", Auth: &Password{User: "ad min", Hash: pw.Hash}}}, "user name"},
		{"bad redirect", []Domain{{Name: "example.com", RedirectTo: "x.com/{uri}"}}, "only the name"},
	}
	for _, c := range cases {
		out, err := CheckDomains(c.ds, svc)
		switch {
		case c.bad == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.bad != "" && (err == nil || !strings.Contains(err.Error(), c.bad)):
			t.Errorf("%s: err %v, want %q", c.name, err, c.bad)
		case c.bad == "" && out[1].RedirectTo != "example.com":
			t.Errorf("%s: redirect not cleaned: %+v", c.name, out[1])
		}
	}
}

func TestNewPassword(t *testing.T) {
	for _, bad := range []struct{ user, pw string }{
		{"admin", "short"}, {"admin", strings.Repeat("x", 73)}, {"admin", "line\nbreak!"}, {"", "long enough"},
		{"a b", "long enough"}, {"a}", "long enough"}, {"-a", "long enough"},
	} {
		if _, err := NewPassword(bad.user, bad.pw); err == nil {
			t.Errorf("NewPassword(%q, %q) took it", bad.user, bad.pw)
		}
	}
	p, err := NewPassword("shop-admin", `pass "with" {braces} and $dollars\`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Hash, "braces") || p.check() != nil {
		t.Fatalf("hash %q", p.Hash)
	}
}

// siteLine is every line a site file may have. Nothing a person typed can
// make another.
var siteLine = regexp.MustCompile(`^(` +
	`# ferrybox: site of app [a-z][a-z0-9-]*, environment [a-z][a-z0-9-]*\.` +
	`|# ferrybox writes this file; a change made here is lost\.` +
	`|# [a-z0-9.-]+ waits for its DNS check\.` +
	`|(http://)?[a-z0-9.-]+ \{` +
	`|\tredir https?://[a-z0-9.-]+\{uri\} permanent` +
	`|\tbasic_auth \{|\t\t[A-Za-z0-9._-]+ \$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}|\t\}` +
	`|\timport fbx_updating` +
	`|\treverse_proxy( [A-Za-z0-9_.-]+:[0-9]+)+ \{` +
	`|\t\tlb_try_duration 5s|\t\tlb_try_interval 250ms|\t\tstream_close_delay [0-9]+m?s` +
	`|\}|)$`)

func checkSiteLines(t *testing.T, content []byte) {
	t.Helper()
	for _, l := range strings.Split(string(content), "\n") {
		if !siteLine.MatchString(l) {
			t.Fatalf("site file has a line it must not have: %q\n%s", l, content)
		}
	}
}

func FuzzSiteFile(f *testing.F) {
	hash := "$2a$11$" + strings.Repeat("a", 53)
	f.Add("example.com", "www.example.com", "example.com", "admin", hash, "shop_production_web_v1:8080", true, false)
	f.Add("a.example.com\n}\nimport /etc", "b", "c", "u}", "x", "a:1", false, true)
	f.Add("example.com {", "x.example.com", "{$SECRET}", "admin\n", hash+"\n}", "a:80 {", true, true)
	f.Fuzz(func(t *testing.T, name, redirName, redirTo, user, h, upstream string, auth, http bool) {
		d := Domain{Name: name, Service: "web", HTTP: http, Ready: true}
		if auth {
			d.Auth = &Password{User: user, Hash: h}
		}
		s := Site{App: "shop", Environment: "production",
			Domains:   []Domain{d, {Name: redirName, RedirectTo: redirTo, Ready: true}},
			Upstreams: map[string][]string{"web": {upstream}}}
		_, content, err := BuildSite(s)
		if err != nil {
			return
		}
		checkSiteLines(t, content)
		open := 0
		for _, l := range strings.Split(string(content), "\n") {
			l = strings.TrimSpace(l)
			if strings.HasSuffix(l, " {") {
				open++
			} else if l == "}" {
				open--
			}
			if open < 0 || open > 2 {
				t.Fatalf("braces do not match:\n%s", content)
			}
		}
		if open != 0 {
			t.Fatalf("braces do not match:\n%s", content)
		}
	})
}

func FuzzCheckDomain(f *testing.F) {
	for _, s := range []string{"example.com", "a\n.com", "xn--x.com", "1.2.3.4", "A.B"} {
		f.Add(s)
	}
	ok := regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	f.Fuzz(func(t *testing.T, in string) {
		got, err := CheckDomain(in)
		if err != nil {
			return
		}
		if !ok.MatchString(got) || len(got) > 253 || !strings.Contains(got, ".") || strings.Contains(got, "..") {
			t.Fatalf("CheckDomain(%q) took %q", in, got)
		}
	})
}
