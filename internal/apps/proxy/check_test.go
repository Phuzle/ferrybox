package proxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// fakeResolver answers from a map; a name not in it does not exist.
type fakeResolver struct {
	names map[string][]string
	fail  bool
	asked atomic.Int32
}

func (r *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.asked.Add(1)
	if r.fail {
		return nil, &net.DNSError{Err: "timeout", Name: host, IsTimeout: true}
	}
	vs, ok := r.names[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	var out []netip.Addr
	for _, v := range vs {
		out = append(out, netip.MustParseAddr(v))
	}
	return out, nil
}

// fakeHost is ferrybox's Caddy on port 80 and something on 443, reached by a
// dial that sends every address there. It counts every connection.
type fakeHost struct {
	web   *httptest.Server
	tls   net.Listener
	dials atomic.Int32
	no443 bool
}

func newFakeHost(t *testing.T, token string) *fakeHost {
	h := &fakeHost{}
	h.web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == CheckPath {
			w.Write([]byte(token))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(h.web.Close)
	var err error
	if h.tls, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.tls.Close() })
	go func() {
		for {
			c, err := h.tls.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return h
}

func (h *fakeHost) dial(ctx context.Context, network, address string) (net.Conn, error) {
	h.dials.Add(1)
	var d net.Dialer
	if strings.HasSuffix(address, ":443") {
		if h.no443 {
			return nil, errors.New("refused")
		}
		return d.DialContext(ctx, network, h.tls.Addr().String())
	}
	return d.DialContext(ctx, network, h.web.Listener.Addr().String())
}

const hostIP = "203.0.113.10"

func TestCheck(t *testing.T) {
	owner := apps.Owner{ID: "abcdef0123456789", Name: "test"}
	token := CheckToken(owner)
	addrs := []netip.Addr{netip.MustParseAddr(hostIP), netip.MustParseAddr("2001:db8::10")}
	r := &fakeResolver{names: map[string][]string{
		"shop.example.com":  {hostIP},
		"v6.example.com":    {"2001:db8::10"},
		"wrong.example.com": {"198.51.100.7"},
		"half.example.com":  {hostIP, "198.51.100.7"},
	}}
	fh := newFakeHost(t, token)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	c := &Checker{Resolver: r, Dial: fh.dial, Now: func() time.Time { return now }}
	ctx := context.Background()

	dc, err := c.Check(ctx, "Shop.Example.com", addrs, token, false)
	if err != nil || dc.State != CheckOK || !dc.Ports || !dc.Checked.Equal(now) {
		t.Fatalf("ok: %+v %v", dc, err)
	}
	if dc, _ := c.Check(ctx, "v6.example.com", addrs, token, false); dc.State != CheckOK {
		t.Fatalf("v6: %+v", dc)
	}

	before := fh.dials.Load()
	dc, err = c.Check(ctx, "missing.example.com", addrs, token, false)
	if err != nil || dc.State != CheckMissing || dc.Want.Type != "A" || len(dc.Want.Values) != 1 || dc.Want.Values[0] != hostIP || dc.Want.TTL != RecordTTL {
		t.Fatalf("missing: %+v %v", dc, err)
	}
	if a := Advice(dc); !strings.Contains(a, "A missing.example.com "+hostIP) {
		t.Fatalf("advice %q", a)
	}
	for _, name := range []string{"wrong.example.com", "half.example.com"} {
		dc, err = c.Check(ctx, name, addrs, token, false)
		if err != nil || dc.State != CheckWrong || !strings.Contains(strings.Join(dc.Have, " "), "198.51.100.7") {
			t.Fatalf("%s: %+v %v", name, dc, err)
		}
		if a := Advice(dc); !strings.Contains(a, "A "+name+" "+hostIP) || !strings.Contains(a, "198.51.100.7") {
			t.Fatalf("advice %q", a)
		}
	}
	if fh.dials.Load() != before {
		t.Fatal("a domain that does not lead to the host was dialled")
	}

	// Port 80 is someone else's web server: not ours.
	if dc, _ := c.Check(ctx, "shop.example.com", addrs, "0123456789abcdef0123456789abcdef", false); dc.State != CheckNoPorts {
		t.Fatalf("other server: %+v", dc)
	}
	fh.no443 = true
	if dc, _ := c.Check(ctx, "shop.example.com", addrs, token, false); dc.State != CheckNoPorts {
		t.Fatalf("no 443: %+v", dc)
	}
	if dc, _ := c.Check(ctx, "shop.example.com", addrs, token, true); dc.State != CheckOK {
		t.Fatalf("http only: %+v", dc)
	}

	r.fail = true
	if dc, err := c.Check(ctx, "shop.example.com", addrs, token, false); err != nil || dc.State != CheckUnchecked {
		t.Fatalf("dns down: %+v %v", dc, err)
	}
	if _, err := c.Check(ctx, "bad name.com", addrs, token, false); err == nil {
		t.Fatal("bad name checked")
	}
}

// TestWrongDNSAsksNoAuthority: a domain whose record is wrong never gets
// into the site file, so Caddy never has a name to ask an authority for.
// Caddy's own request to an authority is only ever made for a name in its
// config; the fake runner records every file that would reach the host.
func TestWrongDNSAsksNoAuthority(t *testing.T) {
	owner := apps.Owner{ID: "abcdef0123456789", Name: "test"}
	r := &fakeResolver{names: map[string][]string{"shop.example.com": {"198.51.100.7"}}}
	run := &recordRunner{answer: func(script string) (string, int) {
		if script == addressScript {
			return hostIP + "/24\n", 0
		}
		return "fbx ok\n", 0
	}}
	c := &Caddy{Run: run, Owner: func(context.Context) (apps.Owner, error) { return owner, nil },
		Checker: &Checker{Resolver: r, Dial: func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("dialled a host whose record is wrong")
			return nil, nil
		}}}
	host := apps.HostRef{Host: "app-1"}
	dc, err := c.Check(context.Background(), host, "shop.example.com")
	if err != nil || dc.State != CheckWrong {
		t.Fatalf("%+v %v", dc, err)
	}
	site := apps.Site{App: "shop", Environment: "production",
		Domains:   []apps.Domain{{Name: "shop.example.com", Service: "web", DNS: dc}},
		Upstreams: map[string][]string{"web": {"shop_production_web_v1:80"}}}
	name, content, err := c.SiteFile(context.Background(), site)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "shop.example.com {") {
		t.Fatalf("a wrong domain reached the site file:\n%s", content)
	}
	if err := c.Load(context.Background(), host, map[string][]byte{name: content}); err != nil {
		t.Fatal(err)
	}
	for _, in := range run.stdins {
		if strings.Contains(string(in), "shop.example.com {") {
			t.Fatal("a wrong domain was sent to the host")
		}
	}
	// Once the record is right, it goes in.
	r.names["shop.example.com"] = []string{hostIP}
	site.Domains[0].DNS = apps.DomainCheck{State: CheckOK}
	if _, content, _ = c.SiteFile(context.Background(), site); !strings.Contains(string(content), "\nshop.example.com {") {
		t.Fatalf("a good domain is missing:\n%s", content)
	}
}

func TestPublic(t *testing.T) {
	for a, want := range map[string]bool{
		"203.0.113.10": true, "8.8.8.8": true, "2001:4860::1": true,
		"10.0.0.1": false, "192.168.1.1": false, "172.17.0.2": false, "100.100.1.1": false,
		"127.0.0.1": false, "169.254.1.1": false, "fd00::1": false, "fe80::1": false, "::1": false,
	} {
		if got := Public(netip.MustParseAddr(a)); got != want {
			t.Errorf("Public(%s) = %v", a, got)
		}
	}
	got := parseAddresses("203.0.113.10/24\n10.0.0.2/8\n2001:db8::1/64\nfe80::1/64\n198.51.100.3\njunk\n")
	if len(got) != 5 {
		t.Fatalf("%v", got)
	}
}
