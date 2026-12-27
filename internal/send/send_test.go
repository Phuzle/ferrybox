package send

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hpke"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/send/sendtest"
)

// nasty is a name as somebody on a server could choose it.
const nasty = "<!channel> @everyone <https://evil.example|click> [x](https://evil.example) *b* & `c`\u202e"

type got struct {
	path   string
	header http.Header
	body   []byte
}

// service answers every call with status and answer, and keeps them.
func service(t *testing.T, status int, answer string, header ...string) (string, *[]got) {
	t.Helper()
	var calls []got
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, got{r.URL.RequestURI(), r.Header, b})
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(s.Close)
	return s.URL, &calls
}

func message() Message {
	return Message{ID: "a1 begin", Tone: Bad, Urgent: true, Host: "backup-1", Title: "Disk 93% full", Body: "17 GB left.\nFull in about 3 days.", At: time.Now(), Key: "a1"}
}

func TestSlack(t *testing.T) {
	url, calls := service(t, 200, "ok")
	m := message()
	m.Title = nasty
	if err := Send(t.Context(), Channel{Kind: Slack, URL: url + "/services/T/B/secret"}, m); err != nil {
		t.Fatal(err)
	}
	body := string((*calls)[0].body)
	var v map[string]any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<!channel>", "<https", "://evil", "\u202e", "*b*"} {
		if strings.Contains(body, bad) {
			t.Errorf("Slack got %q in %s", bad, body)
		}
	}
	for _, want := range []string{"&lt;!channel&gt;", `"verbatim":true`, "17 GB left.", "backup-1", `"unfurl_links":false`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in %s", want, body)
		}
	}
}

func TestDiscord(t *testing.T) {
	url, calls := service(t, 200, "{}")
	m := message()
	m.Title = nasty
	if err := Send(t.Context(), Channel{Kind: Discord, URL: url + "/api/webhooks/1/secret?thread_id=5"}, m); err != nil {
		t.Fatal(err)
	}
	c := (*calls)[0]
	var v struct {
		Mentions struct{ Parse []string } `json:"allowed_mentions"`
		Embeds   []struct{ Title, Description string }
	}
	if err := json.Unmarshal(c.body, &v); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.path, "wait=true") || !strings.Contains(c.path, "thread_id=5") || v.Mentions.Parse == nil || len(v.Mentions.Parse) != 0 {
		t.Errorf("%s %+v", c.path, v)
	}
	if title := v.Embeds[0].Title; strings.Contains(title, "](") || strings.Contains(title, "://") || !strings.Contains(title, `\@everyone`) {
		t.Errorf("title %q", title)
	}
}

func TestNtfy(t *testing.T) {
	url, calls := service(t, 200, "{}")
	c := Channel{Kind: Ntfy, URL: url + "/sub/a-long-name", Secret: "tk_secret"}
	begin, end := message(), message()
	end.ID, end.Tone, end.Title = "a1 end", OK, "Disk has room again"
	for _, m := range []Message{begin, end} {
		if err := Send(t.Context(), c, m); err != nil {
			t.Fatal(err)
		}
	}
	var a, b struct {
		Topic, Title, Message string
		Priority              int
		Sequence              string `json:"sequence_id"`
	}
	_ = json.Unmarshal((*calls)[0].body, &a)
	_ = json.Unmarshal((*calls)[1].body, &b)
	if (*calls)[0].path != "/sub/" || (*calls)[0].header.Get("Authorization") != "Bearer tk_secret" || a.Topic != "a-long-name" || a.Priority != 5 {
		t.Errorf("%+v %+v", (*calls)[0], a)
	}
	if a.Sequence == "" || a.Sequence != b.Sequence || b.Priority != 3 {
		t.Errorf("%+v %+v", a, b)
	}
}

func TestWebhook(t *testing.T) {
	url, calls := service(t, 204, "")
	c := Channel{Kind: Webhook, URL: url + "/alerts", Secret: "a secret of enough length"}
	if err := Send(t.Context(), c, message()); err != nil {
		t.Fatal(err)
	}
	g := (*calls)[0]
	var at int64
	var sum string
	if _, err := fmt.Sscanf(g.header.Get(SignatureHeader), "t=%d,v1=%s", &at, &sum); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(time.Unix(at, 0)); d > time.Minute || Sign(c.Secret, time.Unix(at, 0), g.body) != g.header.Get(SignatureHeader) {
		t.Errorf("signature %q", g.header.Get(SignatureHeader))
	}
	if Sign("another", time.Unix(at, 0), g.body) == g.header.Get(SignatureHeader) {
		t.Error("the secret does not matter")
	}
	var call Call
	if err := json.Unmarshal(g.body, &call); err != nil || call.Host != "backup-1" || call.Key != "a1" || !call.Urgent {
		t.Errorf("%+v %v", call, err)
	}
	// The example of the guide.
	if s := Sign("0123456789abcdef", time.Unix(1767225600, 0), []byte(`{"id":"1"}`)); s != "t=1767225600,v1=54ef2ce91e2e4fd53b0b40b072dae96bc3111edeac3c4a3fd5735b97a94353c0" {
		t.Errorf("the example of the guide is %s", s)
	}
}

func TestRefusals(t *testing.T) {
	const secret = "very-secret"
	for _, c := range []struct {
		kind   string
		status int
		answer string
		never  bool
		text   string
		header []string
		after  time.Duration
	}{
		{Slack, 404, "no_service", true, "removed or switched off", nil, 0},
		{Slack, 500, "", false, "Slack answers 500", nil, 0},
		{Slack, 429, "", false, "no more messages for now", []string{"Retry-After", "30"}, 30 * time.Second},
		{Discord, 404, "{}", true, "was removed", nil, 0},
		{Discord, 429, `{"retry_after": 1.5}`, false, "", nil, 1500 * time.Millisecond},
		{Ntfy, 403, "", true, "token", nil, 0},
		{Webhook, 404, "", false, "answers 404", nil, 0},
		{Webhook, 410, "", true, "answers 410", nil, 0},
		{Webhook, 302, "", true, "address has changed", []string{"Location", "http://127.0.0.2/x"}, 0},
		{Webhook, 503, "", false, "not available", []string{"Retry-After", "999999999"}, pauseMost},
	} {
		url, calls := service(t, c.status, c.answer, c.header...)
		err := Send(t.Context(), Channel{Kind: c.kind, URL: url + "/webhooks/" + secret, Secret: secret + secret}, message())
		if err == nil || errors.Is(err, ErrNever) != c.never || !strings.Contains(err.Error(), c.text) || RetryAfter(err) != c.after {
			t.Errorf("%s %d: %v, never %v, after %v", c.kind, c.status, err, errors.Is(err, ErrNever), RetryAfter(err))
		}
		if err != nil && (strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), url)) {
			t.Errorf("%s %d says a secret: %v", c.kind, c.status, err)
		}
		if len(*calls) != 1 {
			t.Errorf("%s %d: %d calls", c.kind, c.status, len(*calls))
		}
	}
}

func TestUnreached(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + l.Addr().String() + "/secret"
	l.Close()
	err = Send(t.Context(), Channel{Kind: Slack, URL: closed}, message())
	if err == nil || errors.Is(err, ErrNever) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("%v", err)
	}
	tlsServer := httptest.NewUnstartedServer(http.NotFoundHandler())
	tlsServer.Config.ErrorLog = nil
	tlsServer.StartTLS()
	defer tlsServer.Close()
	if err := Send(t.Context(), Channel{Kind: Slack, URL: tlsServer.URL + "/secret"}, message()); err == nil || err.Error() != "Its certificate is not valid" {
		t.Errorf("%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Send(ctx, Channel{Kind: Slack, URL: closed}, message()); err == nil {
		t.Error("sent after it was stopped")
	}
	if err := Send(t.Context(), Channel{Kind: "pigeon"}, message()); !errors.Is(err, ErrNever) {
		t.Errorf("%v", err)
	}
}

func TestCheck(t *testing.T) {
	mail := &Mail{Server: "smtp.example.com:587", User: "u", From: "Me <me@example.com>", To: "you@example.com, two@example.com"}
	for _, c := range []struct {
		c  Channel
		ok bool
	}{
		{Channel{Kind: Slack, URL: "https://hooks.slack.com/services/T/B/x"}, true},
		{Channel{Kind: Slack, URL: "http://hooks.slack.com/services/T/B/x"}, false},
		{Channel{Kind: Slack, URL: "https://example.com/services/T/B/x"}, false},
		{Channel{Kind: Slack, URL: "https://hooks.slack.com"}, false},
		{Channel{Kind: Slack, URL: "http://mattermost.lan/hooks/x"}, true},
		{Channel{Kind: Discord, URL: "https://discord.com/api/webhooks/1/x"}, true},
		{Channel{Kind: Discord, URL: "https://discord.com/channels/1/2"}, false},
		{Channel{Kind: Ntfy, URL: "https://ntfy.sh/a-long-name"}, true},
		{Channel{Kind: Ntfy, URL: "https://ntfy.sh/"}, false},
		{Channel{Kind: Ntfy, URL: "http://ntfy.example.com/x"}, false},
		{Channel{Kind: Ntfy, URL: "http://100.100.1.2:8080/x"}, true},
		{Channel{Kind: Webhook, URL: "https://example.com/a", Secret: "0123456789abcdef"}, true},
		{Channel{Kind: Webhook, URL: "https://example.com/a", Secret: "short"}, false},
		{Channel{Kind: Webhook, URL: "https://u:p@example.com/a", Secret: "0123456789abcdef"}, false},
		{Channel{Kind: Webhook, URL: "http://8.8.8.8/a", Secret: "0123456789abcdef"}, false},
		{Channel{Kind: Email, Mail: mail, Secret: "p"}, true},
		{Channel{Kind: Email, Mail: mail}, false},
		{Channel{Kind: Email, Mail: &Mail{Server: "smtp.example.com:25", From: "a@b.c", To: "a@b.c"}}, false},
		{Channel{Kind: Email, Mail: &Mail{Server: "smtp.example.com:465", From: "a@b.c", To: "nobody"}}, false},
		{Channel{Kind: Relay, URL: "https://relay.phuzle.com"}, false},
		{Channel{Kind: "pigeon"}, false},
	} {
		if why := Check(c.c); (why == "") != c.ok {
			t.Errorf("%s %s: %q", c.c.Kind, c.c.URL, why)
		}
	}
}

func TestText(t *testing.T) {
	if s := line("a\r\nb\x00\u202ec", 10); s != "a bc" {
		t.Errorf("%q", s)
	}
	if s := cut("äöüß", 4); s != "äöüß" {
		t.Errorf("%q", s)
	}
	if s := cut("äöüßx", 4); s != "äöü…" {
		t.Errorf("%q", s)
	}
	m := message()
	m.At = time.Now().Add(-20 * time.Minute)
	if s := m.from(); s != "backup-1, 20 min ago" {
		t.Errorf("%q", s)
	}
}

// ---- email

// certificate is one for 127.0.0.1 and localhost.
func certificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, DNSNames: []string{"localhost"}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(c)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

type mailServer struct {
	address string
	// auth is the way it offers; "" for no STARTTLS at all. password is right.
	auth, password string
	letters        chan string
	plain          chan string // what came before TLS
}

func startMail(t *testing.T, auth string) *mailServer {
	t.Helper()
	cert, pool := certificate(t)
	mailRoots = pool
	t.Cleanup(func() { mailRoots = nil })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s := &mailServer{address: l.Addr().String(), auth: auth, password: "right", letters: make(chan string, 4), plain: make(chan string, 100)}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c, &tls.Config{Certificates: []tls.Certificate{cert}})
		}
	}()
	return s
}

func (s *mailServer) serve(c net.Conn, conf *tls.Config) {
	defer c.Close()
	r, secure := bufio.NewReader(c), false
	say := func(text string) { _, _ = io.WriteString(c, text+"\r\n") }
	read := func() (string, bool) {
		l, err := r.ReadString('\n')
		return strings.TrimRight(l, "\r\n"), err == nil
	}
	decoded := func() string {
		l, _ := read()
		b, _ := base64.StdEncoding.DecodeString(l)
		return string(b)
	}
	say("220 test ESMTP")
	for {
		l, ok := read()
		if !ok {
			return
		}
		if !secure {
			s.plain <- l
		}
		verb, _, _ := strings.Cut(strings.ToUpper(l), " ")
		switch verb {
		case "EHLO":
			switch {
			case secure:
				say("250-test\r\n250 AUTH " + s.auth)
			case s.auth == "":
				say("250 test")
			default:
				say("250-test\r\n250 STARTTLS")
			}
		case "STARTTLS":
			say("220 go on")
			t := tls.Server(c, conf)
			if t.Handshake() != nil {
				return
			}
			c, r, secure = t, bufio.NewReader(t), true
		case "AUTH":
			password := ""
			if way, rest, _ := strings.Cut(l[5:], " "); way == "PLAIN" {
				b, _ := base64.StdEncoding.DecodeString(rest)
				password = string(b[strings.LastIndexByte(string(b), 0)+1:])
			} else {
				say("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
				decoded()
				say("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
				password = decoded()
			}
			if password != s.password {
				say("535 5.7.8 me@example.com is refused")
				continue
			}
			say("235 ok")
		case "RCPT":
			if strings.Contains(l, "nobody") {
				say("550 nobody@example.com is unknown")
				continue
			}
			say("250 ok")
		case "DATA":
			say("354 go on")
			var b strings.Builder
			for {
				l, ok := read()
				if !ok || l == "." {
					break
				}
				b.WriteString(l + "\n")
			}
			s.letters <- b.String()
			say("250 taken")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func TestMail(t *testing.T) {
	for _, auth := range []string{"PLAIN LOGIN", "LOGIN"} {
		s := startMail(t, auth)
		c := Channel{Kind: Email, Secret: "right", Mail: &Mail{Server: s.address, User: "me@example.com", From: "me@example.com", To: "Two <two@example.com>, one@example.com"}}
		m := message()
		m.Title = "Bcc: everybody\r\nBcc: evil@example.com grün"
		if err := Send(t.Context(), c, m); err != nil {
			t.Fatalf("%s: %v", auth, err)
		}
		l := <-s.letters
		head, body, _ := strings.Cut(l, "\n\n")
		if strings.Contains(head, "\nBcc:") || !strings.Contains(head, "Subject: =?utf-8?q?") || !strings.Contains(head, "Auto-Submitted: auto-generated") || !strings.Contains(head, "References: <") {
			t.Errorf("head:\n%s", head)
		}
		if !strings.Contains(body, "17 GB left.") {
			t.Errorf("body:\n%s", body)
		}
		c.Secret = "wrong"
		if err := Send(t.Context(), c, message()); !errors.Is(err, ErrNever) || strings.Contains(err.Error(), "example.com") {
			t.Errorf("%v", err)
		}
		c.Secret, c.Mail.To = "right", "nobody@example.com"
		if err := Send(t.Context(), c, message()); !errors.Is(err, ErrNever) || strings.Contains(err.Error(), "nobody@") {
			t.Errorf("%v", err)
		}
		close(s.plain)
		for l := range s.plain {
			if !strings.HasPrefix(l, "EHLO") && l != "STARTTLS" {
				t.Errorf("without TLS: %q", l)
			}
		}
	}
}

func TestMailWithoutTLS(t *testing.T) {
	s := startMail(t, "")
	c := Channel{Kind: Email, Secret: "right", Mail: &Mail{Server: s.address, User: "u", From: "me@example.com", To: "one@example.com"}}
	if err := Send(t.Context(), c, message()); !errors.Is(err, ErrNever) || !strings.Contains(err.Error(), "no encryption") {
		t.Errorf("%v", err)
	}
	s = startMail(t, "PLAIN")
	mailRoots = x509.NewCertPool() // nobody it trusts
	c.Mail.Server = s.address
	if err := Send(t.Context(), c, message()); err == nil || err.Error() != "Its certificate is not valid" {
		t.Errorf("%v", err)
	}
}

// ---- Relay

// TestRelayVector opens a message that another program encrypted, from
// Relay's packages/core/vectors, and checks its phone's keys.
func TestRelayVector(t *testing.T) {
	p := phone{Device: "08Basgk8siBbUvccVOLI1A", ID: "5AMJmM_VrRcjwWn5VqoLnrhhm1mSvWEsKvQo68efjfA", Key: "vFpkzwpY3AzO8zprX4wB-v0_N87rwKOKctC-Xg9ewk0",
		Bound: "sdHJ60iHte-N5H7rv2TQAA_g7AIgeLJZ4BfIeaoARIwzU6sVywxvPwIibR5YOW5zFxcygYf3BbXkoV94lAJoCw"}
	if !p.real() {
		t.Error("the keys of the test phone are not taken")
	}
	other := p
	other.Key = "zb8aYFaewczpWw9KQ0hcfkttHfoa7iRZS0kA9Cdmn0A"
	if other.real() {
		t.Error("a key that the phone did not sign is taken")
	}
	raw, _ := b64.DecodeString("XUdq9tMHUNK7jfJO7Hh8jr4Dq3q6BcLgVkUwrhayH0o")
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := hpke.NewDHKEMPrivateKey(priv)
	enc, _ := b64.DecodeString("zb8aYFaewczpWw9KQ0hcfkttHfoa7iRZS0kA9Cdmn0A")
	ct, _ := b64.DecodeString("79YHnBRvChX6mYNZsvFfDvJ8a_rOemBenaVef19IjH7A3rDenD7C8AvTR5ftONQ_sgjHuxQJ1anpPMV_kDDor7pLOrvlofKaWptXfQyHf2Oi1--jedSaOgw45BzycKpjI59TypmyvCzq6KElY9rZHTQX0LiPJhJPgNGKBtzW_RVaohaj9q-UpSVZGe03xRm84jxb70q7alZm0BhkG44")
	info := []byte("relay/v1\x00" + p.Device + "\x0001J9ZV0000TESTVECTOR00001\x000190c3a2-0000-7000-8000-000000000001")
	r, err := hpke.NewRecipient(enc, key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), info)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := r.Open(nil, ct)
	if err != nil || !strings.Contains(string(plain), "Deploy failed") {
		t.Fatalf("%s %v", plain, err)
	}
	// What this package makes opens the same way.
	e, err := p.seal("01J9ZV0000TESTVECTOR00001", "0190c3a2-0000-7000-8000-000000000001", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	enc, _ = b64.DecodeString(e.Enc)
	ct, _ = b64.DecodeString(e.Text)
	if r, err = hpke.NewRecipient(enc, key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), info); err != nil {
		t.Fatal(err)
	}
	if plain, err = r.Open(nil, ct); err != nil || string(plain) != "hello" {
		t.Fatalf("%s %v", plain, err)
	}
}

func TestULID(t *testing.T) {
	at := time.UnixMilli(1469918176385)
	a, b := ulid(at, "x"), ulid(at, "x")
	if a != b || !strings.HasPrefix(a, "01ARYZ6S41") || len(a) != 26 || ulid(at, "y") == a || ulid(at, "") == ulid(at, "") {
		t.Errorf("%s %s", a, b)
	}
}

func relayFor(t *testing.T, phones ...*sendtest.Phone) (*sendtest.Relay, Channel, string) {
	t.Helper()
	r := sendtest.NewRelay("acme")
	t.Cleanup(r.Close)
	topic := r.AddTopic("alerts", phones...)
	key := r.AddKey(sendtest.Key{Name: "backup-1", Topics: []string{"alerts"}})
	return r, Channel{ID: "relay", Kind: Relay, URL: r.URL, Secret: key, Relay: &RelayTopic{Topic: topic}}, topic
}

func TestRelay(t *testing.T) {
	r, c, topic := relayFor(t, sendtest.NewPhone("one"), sendtest.NewPhone("two"))
	m := message()
	m.Body = strings.Repeat("ü", 1500) // over what fits
	for range 2 {                      // the second is another try
		if err := Send(t.Context(), c, m); err != nil {
			t.Fatal(err)
		}
	}
	got, bad := r.Got()
	if len(got) != 2 || len(bad) != 0 {
		t.Fatalf("%d messages, not opened: %v", len(got), bad)
	}
	if g := got[0]; g.Title != "backup-1: Disk 93% full" || g.Priority != "urgent" || g.At == 0 || g.Collapse == "" || g.Group != "backup-1" {
		t.Errorf("%+v", g)
	}
	r.SetPhones(topic)
	if err := Send(t.Context(), c, m); err == nil || errors.Is(err, ErrNever) || !strings.Contains(err.Error(), "No phone") {
		t.Errorf("%v", err)
	}
	c.Secret = "rly_wrong"
	if err := Send(t.Context(), c, m); !errors.Is(err, ErrNever) || strings.Contains(err.Error(), "wrong") {
		t.Errorf("%v", err)
	}
}

func TestRelayManyAndNewPhones(t *testing.T) {
	var phones []*sendtest.Phone
	for i := range 70 {
		phones = append(phones, sendtest.NewPhone(fmt.Sprint(i)))
	}
	r, c, topic := relayFor(t, phones...)
	// One more is paired between the question for the keys and the message.
	joined := false
	r.Fail(func(method, path string) (int, string, string) {
		if method == "POST" && !joined {
			joined = true
			r.SetPhones(topic, append(slices.Clone(phones), sendtest.NewPhone("late"))...)
		}
		return 0, "", ""
	})
	if err := Send(t.Context(), c, message()); err != nil {
		t.Fatal(err)
	}
	got, bad := r.Got()
	times := map[string]int{}
	for _, g := range got {
		times[g.Phone]++
	}
	if len(times) != 71 || len(got) != 71 || len(bad) != 0 || times["late"] != 1 {
		t.Errorf("%d phones, %d messages, %v", len(times), len(got), bad)
	}
}

func TestAlive(t *testing.T) {
	one, two := sendtest.NewPhone("one"), sendtest.NewPhone("two")
	r, c, topic := relayFor(t, one)
	m := Message{Tone: Bad, Urgent: true, Host: "backup-1", Title: "backup-1 is silent", Body: "It does not check in.", Key: "silent"}
	alive := func() {
		t.Helper()
		if err := Alive(t.Context(), c, "backup-1", 5*time.Minute, m); err != nil {
			t.Fatal(err)
		}
	}
	count := func(what string) (n int) {
		for _, c := range r.Calls() {
			if strings.HasPrefix(c, what) {
				n++
			}
		}
		return n
	}
	alive()
	for range 5 {
		r.Pass(time.Minute)
		alive()
	}
	if got, _ := r.Got(); len(got) != 0 || count("PUT") != 1 {
		t.Fatalf("%d messages, %d PUT", len(got), count("PUT"))
	}
	r.SetPhones(topic, one, two) // both are to hear of it
	alive()
	if count("PUT") != 2 {
		t.Fatalf("%d PUT after a phone joined", count("PUT"))
	}
	r.Pass(6 * time.Minute)
	got, bad := r.Got()
	if len(got) != 2 || len(bad) != 0 || got[0].At != 0 || got[0].Watch != "backup-1" || got[0].Title != "backup-1 is silent" {
		t.Fatalf("%+v %v", got, bad)
	}
	if fired, err := Fired(t.Context(), c); err != nil || fired["backup-1"].IsZero() {
		t.Errorf("%v %v", fired, err)
	}
	alive() // it is back
	if got, _ = r.Got(); len(got) != 4 || got[2].Title != "backup-1: It is back" || got[2].Priority != "low" {
		t.Fatalf("%+v", got)
	}
	alive()
	if fired, _ := Fired(t.Context(), c); len(fired) != 0 {
		t.Error("still silent")
	}
	r.Pass(6 * time.Minute) // and it works again
	if got, _ = r.Got(); len(got) != 6 {
		t.Fatalf("%d messages", len(got))
	}
	// A probe that was started anew does not know the watch, but learns that
	// it was sent.
	watches.Lock()
	clear(watches.m)
	watches.Unlock()
	alive()
	if got, _ = r.Got(); len(got) != 8 {
		t.Fatalf("%d messages", len(got))
	}
	for range 2 {
		if err := Forget(t.Context(), c, "backup-1"); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.Watches()) != 0 {
		t.Error("the watch is still there")
	}
	alive() // somebody else removed it: it is made again
	if len(r.Watches()) != 1 {
		t.Error("no watch")
	}
}

func TestAliveRefused(t *testing.T) {
	r, c, _ := relayFor(t, sendtest.NewPhone("one"))
	r.WatchMost = 0
	err := Alive(t.Context(), c, "a", 5*time.Minute, Message{Title: "a is silent"})
	if !errors.Is(err, ErrNever) || !strings.Contains(err.Error(), "no room") {
		t.Errorf("%v", err)
	}
	if err := Alive(t.Context(), Channel{Kind: Slack}, "a", 5*time.Minute, Message{}); !errors.Is(err, ErrNever) {
		t.Errorf("%v", err)
	}
	r.Fail(func(string, string) (int, string, string) { return 503, "maintenance", "60" })
	if err := Alive(t.Context(), c, "a", 5*time.Minute, Message{}); errors.Is(err, ErrNever) || RetryAfter(err) != time.Minute {
		t.Errorf("%v", err)
	}
}
