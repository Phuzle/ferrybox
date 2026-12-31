package proxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

// A load that fails marks the environment "not loaded yet"; loading again
// clears it, and the record keeps what Caddy has not dropped.
func TestNotLoadedThenLoadAgain(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	r.s.caddy.Run = awayRunner{}
	_, out := r.do("DELETE", E+"/domains/shop.example.com", nil)
	if code, _ := r.do("DELETE", E+"/domains/shop.example.com?confirm="+out["confirm"].(string), nil); code != 502 {
		t.Fatalf("delete while away: %d", code)
	}
	_, out = r.do("GET", "/v1/apps/domains", nil)
	d := out["domains"].([]any)[0].(map[string]any)
	if d["name"] != "shop.example.com" || !strings.Contains(d["not_loaded"].(string), "timed out") {
		t.Fatalf("%v", d)
	}
	if code, _ := r.do("POST", E+"/domains/load", nil); code != 502 {
		t.Fatalf("load while away: %d", code)
	}
	r.s.caddy.Run = r.run
	if code, out := r.do("POST", E+"/domains/load", nil); code != 200 || out["loaded"] != true {
		t.Fatalf("load: %d %v", code, out)
	}
	_, out = r.do("GET", "/v1/apps/domains", nil)
	if d := out["domains"].([]any)[0].(map[string]any); d["not_loaded"] != nil {
		t.Fatalf("still marked: %v", d)
	}
	if !strings.Contains(r.lastSite(), "\nshop.example.com {") {
		t.Fatal("the record's site was not loaded")
	}
}

// A host whose public address nobody sees: no record without a value, a
// typed address kept on the host, then the check passes.
func TestNoAddressThenTyped(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	r.s.caddy.Addresses = nil
	typed := ""
	old := r.run.answer
	r.run.answer = func(s string) (string, int) {
		switch {
		case s == addressScript:
			return "10.0.1.5/24\n" + typed, 0
		case strings.Contains(s, AddressFile+".tmp"):
			typed = hostIP + "\n"
			return "fbx ok the address is kept\n", 0
		}
		return old(s)
	}
	code, out := r.do("POST", E+"/domains", DomainRequest{Name: "shop.example.com", Service: "web"})
	dns := out["dns"].(map[string]any)
	if code != 201 || dns["state"] != CheckNoAddress || len(dns["want"].(map[string]any)["values"].([]any)) != 0 || !strings.Contains(out["advice"].(string), "Type it") {
		t.Fatalf("%d %v", code, out)
	}
	for _, bad := range []string{"10.0.0.1", "x$(touch /tmp/pwn)", "192.168.1.1", "not an address"} {
		if code, _ := r.do("PUT", "/v1/apps/hosts/app-1/address", AddressRequest{Address: bad}); code != 400 {
			t.Errorf("%q: %d", bad, code)
		}
	}
	if code, out := r.do("PUT", "/v1/apps/hosts/app-1/address", AddressRequest{Address: hostIP}); code != 200 {
		t.Fatalf("typed: %d %v", code, out)
	}
	if code, out := r.do("POST", E+"/domains/shop.example.com/check", nil); code != 200 || out["dns"].(map[string]any)["state"] != CheckOK {
		t.Fatalf("after typing: %d %v", code, out)
	}
	if !strings.Contains(r.lastSite(), "\nshop.example.com {") {
		t.Fatal("not loaded once ok")
	}
}

func TestSSHAddresses(t *testing.T) {
	res := &fakeResolver{names: map[string][]string{"app-1.example.com": {hostIP}}}
	f := SSHAddresses(func(h string) (string, string, string) {
		switch h {
		case "byname":
			return "app-1.example.com", "none", ""
		case "byip":
			return "198.51.100.9", "", ""
		case "jumped":
			return "10.0.0.5", "bastion", ""
		case "ssm":
			return "i-0123", "", "aws ssm start-session --target %h"
		}
		return "nowhere.example.com", "", ""
	}, res)
	ctx := context.Background()
	for host, want := range map[string]string{"byname": hostIP, "byip": "198.51.100.9", "jumped": "", "ssm": "", "other": ""} {
		as, err := f(ctx, host)
		got := ""
		if len(as) > 0 {
			got = as[0].String()
		}
		if err != nil || got != want {
			t.Errorf("%s: %v %v, want %q", host, as, err, want)
		}
	}
}

func TestAddressFileScript(t *testing.T) {
	s, err := addressFileScript("fd00::1") // unique local: not public
	if err == nil {
		t.Fatalf("took a private address: %s", s)
	}
	if s, err = addressFileScript("::ffff:" + hostIP); err != nil || !strings.Contains(s, " "+hostIP+" ") || strings.Contains(s, "ffff") {
		t.Fatalf("%v %s", err, s)
	}
	if s, err := addressFileScript(""); err != nil || !strings.Contains(s, "rm -f "+AddressFile) {
		t.Fatalf("%v %s", err, s)
	}
}

func TestUserImportRefused(t *testing.T) {
	for _, u := range []string{"import", "Import"} {
		if _, err := NewPassword(u, "long enough"); !errors.Is(err, ErrBadName) {
			t.Errorf("%q: %v", u, err)
		}
	}
}

// A closed address is named, in the check and in the advice.
func TestClosedAddressNamed(t *testing.T) {
	fh := newFakeHost(t, "tok")
	c := &Checker{Resolver: &fakeResolver{names: map[string][]string{"shop.example.com": {hostIP, "2001:db8::10"}}},
		Dial: func(ctx context.Context, n, a string) (net.Conn, error) {
			if strings.HasPrefix(a, "[") {
				return nil, errors.New("filtered")
			}
			return fh.dial(ctx, n, a)
		}}
	dc, _ := c.Check(context.Background(), "shop.example.com", []netip.Addr{netip.MustParseAddr(hostIP), netip.MustParseAddr("2001:db8::10")}, "tok", false)
	if dc.State != CheckNoPorts || len(dc.Closed) != 1 || dc.Closed[0] != "2001:db8::10" || !strings.Contains(Advice(dc), "at 2001:db8::10.") {
		t.Fatalf("%+v %q", dc, Advice(dc))
	}
}

// A domain once served stays in the site file when a later check fails;
// one never served stays out.
func TestServedStays(t *testing.T) {
	r := newRouteRig(t)
	_, E := liveApp(t, r)
	add(t, r, E, "shop.example.com")
	if code, out := r.do("POST", E+"/domains", DomainRequest{Name: "wrong.example.com", Service: "web"}); code != 201 {
		t.Fatalf("%d %v", code, out)
	}
	r.s.Resolver.(*fakeResolver).fail = true
	for _, n := range []string{"shop.example.com", "wrong.example.com"} {
		if code, out := r.do("POST", E+"/domains/"+n+"/check", nil); code != 200 || out["dns"].(map[string]any)["state"] != CheckUnchecked {
			t.Fatalf("%s: %d %v", n, code, out)
		}
	}
	if code, _ := r.do("POST", E+"/domains/load", nil); code != 200 {
		t.Fatal(code)
	}
	site := r.lastSite()
	if !strings.Contains(site, "\nshop.example.com {") || strings.Contains(site, "\nwrong.example.com {") {
		t.Fatalf("site:\n%s", site)
	}
	// The check is in the record: a list after a restart shows it.
	r.s.setup(context.Background())
	_, out := r.do("GET", "/v1/apps/domains", nil)
	for _, d := range out["domains"].([]any) {
		if dns := d.(map[string]any)["dns"].(map[string]any); dns["state"] != CheckUnchecked {
			t.Fatalf("%v", d)
		}
	}
}
