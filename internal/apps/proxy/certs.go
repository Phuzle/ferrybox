package proxy

import (
	"bufio"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Certificates come from Caddy's own storage on the host (data/caddy/
// certificates/<issuer>/<name>/<name>.crt), read as PEM and parsed here.
// Failed renewals come from Caddy's log: an error of a tls.* logger names
// the domain ("identifier") and says why.

// ExpiringWithin is how early ferrybox warns that a certificate ends.
// Caddy renews 30 days before the end, so 14 days left means renewing has
// failed for two weeks.
const ExpiringWithin = 14 * 24 * time.Hour

// Notification kinds of part 5 (apps-api.md section 2). Part 4 adds them to
// internal/notify.
const (
	KindRenewFailed = "apps.cert.renew_failed"
	KindExpiring    = "apps.cert.expiring"
)

// maxCerts bounds what a host's answer may hold.
const maxCerts = 1000

// parseCerts reads PEM blocks, as the host printed them. Only the first
// certificate of each file counts (the leaf); an issuer's certificate that
// follows it is skipped because its names are not domains of ours. Each
// file is preceded by a line "== <path>".
func parseCerts(out string) []apps.Certificate {
	var certs []apps.Certificate
	rest := []byte(out)
	leaf := true
	for len(certs) < maxCerts {
		i := strings.Index(string(rest), "== ")
		j := strings.Index(string(rest), "-----BEGIN")
		if j < 0 {
			break
		}
		if i >= 0 && i < j {
			leaf = true
			rest = rest[i+3:]
			continue
		}
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" || !leaf {
			continue
		}
		leaf = false
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			continue
		}
		names := c.DNSNames
		if len(names) == 0 && c.Subject.CommonName != "" {
			names = []string{c.Subject.CommonName}
		}
		issuer := c.Issuer.CommonName
		if issuer == "" && len(c.Issuer.Organization) > 0 {
			issuer = c.Issuer.Organization[0]
		}
		for _, n := range names {
			n, err := CheckDomain(n)
			if err != nil {
				continue
			}
			certs = append(certs, apps.Certificate{Domain: n, Issuer: clean(issuer, 120), NotBefore: c.NotBefore.UTC(), NotAfter: c.NotAfter.UTC()})
		}
	}
	// Newest per domain: a renewed certificate replaces the file, but an
	// old issuer's folder may still hold one.
	slices.SortFunc(certs, func(a, b apps.Certificate) int {
		if a.Domain != b.Domain {
			return strings.Compare(a.Domain, b.Domain)
		}
		return b.NotAfter.Compare(a.NotAfter)
	})
	return slices.CompactFunc(certs, func(a, b apps.Certificate) bool { return a.Domain == b.Domain })
}

// renewErrors reads Caddy's JSON log lines and gives the last error per
// domain of its certificate work, and the domains that got one since.
func renewErrors(log string) (failed map[string]string, fixed map[string]bool) {
	failed, fixed = map[string]string{}, map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		var l struct {
			Level      string `json:"level"`
			Logger     string `json:"logger"`
			Msg        string `json:"msg"`
			Identifier string `json:"identifier"`
			Error      string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil || !strings.HasPrefix(l.Logger, "tls") || l.Identifier == "" {
			continue
		}
		d, err := CheckDomain(l.Identifier)
		if err != nil {
			continue
		}
		switch {
		case l.Level == "error":
			why := l.Error
			if why == "" {
				why = l.Msg
			}
			failed[d] = clean(why, 300)
			delete(fixed, d)
		case strings.HasPrefix(l.Msg, "certificate obtained successfully") || strings.HasPrefix(l.Msg, "certificate renewed successfully"):
			delete(failed, d)
			fixed[d] = true
		}
	}
	return failed, fixed
}

// Alert is a notification of part 5, for internal/notify.
type Alert struct {
	Kind   string `json:"kind"`
	Key    string `json:"key"` // cert:<domain>: repeats fold into one
	Domain string `json:"domain"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

// Alerts are the notifications certs call for at now: a failed renewal,
// and a certificate that ends in less than ExpiringWithin.
func Alerts(certs []apps.Certificate, now time.Time) []Alert {
	var out []Alert
	for _, c := range certs {
		key := "cert:" + c.Domain
		if c.NotAfter.IsZero() {
			// The first certificate never came: nothing ends.
			if c.RenewError != "" {
				out = append(out, Alert{Kind: KindRenewFailed, Key: key, Domain: c.Domain,
					Title: "Caddy could not get a certificate for " + c.Domain,
					Body:  "Visitors get a certificate error until it can. Check that the domain leads to the host and that ports 80 and 443 are open. Caddy said: " + c.RenewError})
			}
			continue
		}
		if c.RenewError != "" {
			out = append(out, Alert{Kind: KindRenewFailed, Key: key, Domain: c.Domain,
				Title: "Caddy could not renew the certificate of " + c.Domain,
				Body:  "It ends on " + c.NotAfter.Format("2 January 2006") + ". Caddy said: " + c.RenewError})
		}
		if left := c.NotAfter.Sub(now); left < warnWithin(c) {
			title := "The certificate of " + c.Domain + " ends in " + days(left)
			if left <= 0 {
				title = "The certificate of " + c.Domain + " has ended"
			}
			out = append(out, Alert{Kind: KindExpiring, Key: key, Domain: c.Domain, Title: title,
				Body: "Caddy renews certificates 30 days before they end. Check that the domain still leads to the host and that ports 80 and 443 are open."})
		}
	}
	return out
}

// warnWithin is ExpiringWithin, or a sixth of the certificate's life when
// that is shorter: Caddy renews when a third is left, so a short-lived
// certificate (Caddy's own authority gives 12 hours) warns only when its
// renewal is late too.
func warnWithin(c apps.Certificate) time.Duration {
	if life := c.NotAfter.Sub(c.NotBefore); !c.NotBefore.IsZero() && life > 0 && life/6 < ExpiringWithin {
		return life / 6
	}
	return ExpiringWithin
}

func days(d time.Duration) string {
	n := int(d.Hours() / 24)
	if n == 1 {
		return "1 day"
	}
	if n < 1 {
		return "less than a day"
	}
	return strconv.Itoa(n) + " days"
}

// clean keeps a host's words printable and short.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '\u2028' || r == '\u2029' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return strings.TrimSpace(s)
}
