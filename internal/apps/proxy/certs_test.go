package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

func certPEM(t *testing.T, issuer string, names []string, notBefore, notAfter time.Time) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: names[0]}, Issuer: pkix.Name{CommonName: issuer},
		DNSNames: names, NotBefore: notBefore, NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestCertificates(t *testing.T) {
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	shop := certPEM(t, "shop.example.com", []string{"shop.example.com"}, now.AddDate(0, -2, 0), now.AddDate(0, 0, 10))
	oldShop := certPEM(t, "shop.example.com", []string{"shop.example.com"}, now.AddDate(0, -5, 0), now.AddDate(0, -2, 0))
	blog := certPEM(t, "blog.example.com", []string{"blog.example.com", "bad name"}, now.AddDate(0, -1, 0), now.AddDate(0, 2, 0))
	chainCA := certPEM(t, "Some CA", []string{"ca.example"}, now, now.AddDate(5, 0, 0))
	log := strings.Join([]string{
		`{"level":"error","ts":1,"logger":"tls.obtain","msg":"could not get certificate from issuer","identifier":"shop.example.com","error":"HTTP 400 urn:ietf:params:acme:error:connection: Timeout during connect"}`,
		`{"level":"error","logger":"tls.renew","msg":"will retry","identifier":"blog.example.com","error":"first"}`,
		`{"level":"info","logger":"tls.renew","msg":"certificate renewed successfully","identifier":"blog.example.com"}`,
		`{"level":"error","logger":"tls.obtain","msg":"could not get certificate from issuer","identifier":"new.example.com","error":"no such host\u001b[31m"}`,
		`{"level":"error","logger":"http.log","msg":"x","identifier":"other.example.com","error":"not tls"}`,
		`not json`,
	}, "\n")
	out := "== acme/shop.example.com/shop.example.com.crt\n" + shop + chainCA +
		"\n== other/shop.example.com/shop.example.com.crt\n" + oldShop +
		"\n== local/blog.example.com/blog.example.com.crt\n" + blog +
		"\nfbx-log\n" + log
	run := &recordRunner{answer: func(string) (string, int) { return out, 0 }}
	c := &Caddy{Run: run}
	certs, err := c.Certificates(context.Background(), apps.HostRef{Host: "app-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(certs) != 3 {
		t.Fatalf("%+v", certs)
	}
	byName := map[string]apps.Certificate{}
	for _, c := range certs {
		byName[c.Domain] = c
	}
	if s := byName["shop.example.com"]; !s.NotAfter.Equal(now.AddDate(0, 0, 10)) || !strings.Contains(s.RenewError, "Timeout during connect") {
		t.Errorf("shop: %+v", s)
	}
	if b := byName["blog.example.com"]; b.RenewError != "" || b.Issuer != "blog.example.com" {
		t.Errorf("blog: %+v", b)
	}
	if n := byName["new.example.com"]; n.RenewError == "" || strings.ContainsRune(n.RenewError, 0x1b) {
		t.Errorf("new: %+v", n)
	}

	alerts := Alerts(certs, now)
	kinds := map[string]bool{}
	for _, a := range alerts {
		kinds[a.Kind+" "+a.Domain] = true
		if a.Key != "cert:"+a.Domain {
			t.Errorf("key %q", a.Key)
		}
	}
	for _, want := range []string{KindRenewFailed + " shop.example.com", KindExpiring + " shop.example.com", KindRenewFailed + " new.example.com"} {
		if !kinds[want] {
			t.Errorf("no alert %q in %+v", want, alerts)
		}
	}
	// A certificate that never came does not "end".
	if kinds[KindExpiring+" new.example.com"] {
		t.Errorf("new expiring: %+v", alerts)
	}
	if kinds[KindExpiring+" blog.example.com"] || kinds[KindRenewFailed+" blog.example.com"] {
		t.Errorf("blog alerted: %+v", alerts)
	}
	// 15 days left: no alert; 13: one.
	c15 := apps.Certificate{Domain: "a.example.com", NotAfter: now.Add(15 * 24 * time.Hour)}
	c13 := apps.Certificate{Domain: "b.example.com", NotAfter: now.Add(13 * 24 * time.Hour)}
	if a := Alerts([]apps.Certificate{c15, c13}, now); len(a) != 1 || a[0].Domain != "b.example.com" || !strings.Contains(a[0].Title, "13 days") {
		t.Errorf("%+v", a)
	}

	// Caddy's own authority: 12 hours. 6 hours left is fine, 1 is not.
	short := func(left time.Duration) apps.Certificate {
		return apps.Certificate{Domain: "c.example.com", NotBefore: now.Add(left - 12*time.Hour), NotAfter: now.Add(left)}
	}
	if a := Alerts([]apps.Certificate{short(6 * time.Hour)}, now); len(a) != 0 {
		t.Errorf("short-lived, renewed in time: %+v", a)
	}
	if a := Alerts([]apps.Certificate{short(time.Hour)}, now); len(a) != 1 {
		t.Errorf("short-lived, late: %+v", a)
	}

	run.answer = func(string) (string, int) { return "", 3 }
	if _, err := c.Certificates(context.Background(), apps.HostRef{Host: "app-1"}); err != ErrNoProxy {
		t.Errorf("err %v", err)
	}
}
