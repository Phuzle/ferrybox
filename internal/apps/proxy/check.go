package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// The DNS and port check runs before Caddy gets a name. Let's Encrypt
// allows only a few failed tries an hour per name, and each would be a
// visitor-facing error, so a domain goes into the site file only once its
// record leads to the host and Caddy answers on its ports. When it does not,
// the check says exactly which record to add, and nothing asks an authority.

// Check states (apps.DomainCheck.State).
const (
	CheckOK        = "ok"
	CheckMissing   = "missing"    // no A or AAAA record
	CheckWrong     = "wrong"      // a record leads somewhere else
	CheckNoPorts   = "no_ports"   // the record is right, but 80 or 443 do not reach ferrybox's Caddy
	CheckUnchecked = "unchecked"  // not looked at yet, or DNS did not answer
	CheckNoAddress = "no_address" // ferrybox knows no public address of the host
)

// RecordTTL is the TTL of the record ferrybox asks for.
const RecordTTL = 300

// Resolver answers DNS questions. *net.Resolver is one; tests give a fake.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Checker checks domains against a host's addresses.
type Checker struct {
	Resolver Resolver
	// Dial opens a TCP connection, for the port check; nil is a
	// net.Dialer with a 5 s timeout.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	Now  func() time.Time
}

// CheckToken is what an owner's Caddy answers at CheckPath. It is made from
// the owner's id, so the port check can tell this ferrybox's Caddy from
// another's or from another web server, without showing the id.
func CheckToken(o apps.Owner) string {
	s := sha256.Sum256([]byte("ferrybox-check\x00" + o.ID))
	return hex.EncodeToString(s[:16])
}

// Check looks whether domain leads to one of addrs (the host's public
// addresses), and whether ports 80 and 443 there reach the Caddy that
// answers token. http: the domain is plain HTTP, so 443 is not needed.
func (c *Checker) Check(ctx context.Context, domain string, addrs []netip.Addr, token string, http bool) (apps.DomainCheck, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	name, err := CheckDomain(domain)
	if err != nil {
		return apps.DomainCheck{}, err
	}
	dc := apps.DomainCheck{State: CheckUnchecked, Want: want(name, addrs), Checked: now().UTC()}
	if len(addrs) == 0 {
		// No record to show: one without a value would be wrong.
		dc.State = CheckNoAddress
		return dc, nil
	}
	got, err := c.Resolver.LookupNetIP(ctx, "ip", name)
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
		dc.State = CheckMissing
		return dc, nil
	case err != nil:
		return dc, nil // unchecked: DNS did not answer; look again later
	}
	for _, a := range got {
		dc.Have = append(dc.Have, a.Unmap().String())
	}
	slices.Sort(dc.Have)
	dc.Have = slices.Compact(dc.Have)
	if len(dc.Have) == 0 {
		dc.State = CheckMissing
		return dc, nil
	}
	ours := 0
	for _, a := range got {
		if slices.Contains(addrs, a.Unmap()) {
			ours++
		}
	}
	if ours < len(got) {
		// Every address a visitor may get must be the host's: one that is
		// not would fail half the visits and the authority's check.
		dc.State = CheckWrong
		return dc, nil
	}
	// Every address a visitor may get must reach Caddy: an IPv6 address
	// with its ports closed fails every visitor who has IPv6.
	seen := map[netip.Addr]bool{}
	for _, a := range got {
		if a = a.Unmap(); !seen[a] {
			seen[a] = true
			if !c.ports(ctx, a, token, http) {
				dc.Closed = append(dc.Closed, a.String())
			}
		}
	}
	slices.Sort(dc.Closed)
	dc.Ports = len(dc.Closed) == 0
	if dc.Ports {
		dc.State = CheckOK
	} else {
		dc.State = CheckNoPorts
	}
	return dc, nil
}

// want is the record to add: A for the host's IPv4 addresses, else AAAA.
func want(name string, addrs []netip.Addr) apps.Record {
	r := apps.Record{Name: name, Type: "A", TTL: RecordTTL}
	for _, a := range addrs {
		if a.Is4() {
			r.Values = append(r.Values, a.String())
		}
	}
	if len(r.Values) == 0 {
		r.Type = "AAAA"
		for _, a := range addrs {
			r.Values = append(r.Values, a.String())
		}
	}
	slices.Sort(r.Values)
	return r
}

// ports: port 80 answers the owner's token at CheckPath (with the address
// as the Host, so no site's redirect is in the way), and port 443 takes a
// connection.
func (c *Checker) ports(ctx context.Context, a netip.Addr, token string, plainHTTP bool) bool {
	dial := c.Dial
	if dial == nil {
		d := &net.Dialer{Timeout: 5 * time.Second}
		dial = d.DialContext
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addr80 := netip.AddrPortFrom(a, 80).String()
	client := &http.Client{
		Transport: &http.Transport{
			DialContext:       func(ctx context.Context, network, _ string) (net.Conn, error) { return dial(ctx, network, addr80) },
			DisableKeepAlives: true,
			Proxy:             nil,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr80+CheckPath, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != token {
		return false
	}
	if plainHTTP {
		return true
	}
	conn, err := dial(ctx, "tcp", netip.AddrPortFrom(a, 443).String())
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// Advice is what the dashboard says about a check, in plain words.
func Advice(dc apps.DomainCheck) string {
	switch dc.State {
	case CheckOK:
		return "The domain leads to this host."
	case CheckMissing:
		return "Add this record at your DNS provider: " + recordLine(dc.Want) + ". Then look again. ferrybox asks for a certificate only after that."
	case CheckWrong:
		return "The domain leads to " + strings.Join(dc.Have, ", ") + ", not to this host. Change the record to: " + recordLine(dc.Want) +
			". If a proxy (like Cloudflare's orange cloud) is in front, switch it off for this name. ferrybox asks for a certificate only after that."
	case CheckNoAddress:
		return "ferrybox does not know this host's public address (it may be behind NAT, a jump host or a tunnel). Type it on the host's page, then look again."
	case CheckNoPorts:
		closed := dc.Closed
		if len(closed) == 0 {
			closed = dc.Have
		}
		return "The domain leads to this host, but ports 80 and 443 do not reach ferrybox's Caddy at " + strings.Join(closed, ", ") +
			". Open them in the host's firewall and at your provider, or remove the record of that address."
	default:
		return "DNS did not answer. Look again in a moment."
	}
}

func recordLine(r apps.Record) string {
	return r.Type + " " + r.Name + " " + strings.Join(r.Values, " ")
}
