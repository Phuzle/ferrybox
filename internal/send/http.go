package send

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// problem is an error in words for people.
type problem struct {
	text  string
	never bool
	after time.Duration
}

func (p *problem) Error() string        { return p.text }
func (p *problem) Is(target error) bool { return p.never && target == ErrNever }

func never(text string) error { return &problem{text: text, never: true} }
func later(text string) error { return &problem{text: text} }

// RetryAfter is how long the service asked to be left alone, 0 when it did
// not say.
func RetryAfter(err error) time.Duration {
	var p *problem
	if errors.As(err, &p) {
		return p.after
	}
	return 0
}

const (
	answerMost = 8 << 10   // of an answer that is only read for its error
	relayMost  = 512 << 10 // the keys of 100 phones are about 40 KB
	pauseMost  = 24 * time.Hour
)

// client is for every service. HTTP/1.1 only, and few connections: the probe
// has little memory.
var client = &http.Client{
	Timeout: timeout,
	Transport: &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DialContext:            (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
		MaxIdleConns:           2,
		MaxIdleConnsPerHost:    1,
		IdleConnTimeout:        90 * time.Second,
		ReadBufferSize:         4 << 10,
		WriteBufferSize:        4 << 10,
		Protocols:              func() *http.Protocols { p := new(http.Protocols); p.SetHTTP1(true); return p }(),
	},
	// A message and its secret stay with the host they are for.
	CheckRedirect: func(r *http.Request, via []*http.Request) error {
		first := via[0]
		if len(via) > 3 || r.URL.Host != first.URL.Host || r.URL.Scheme != first.URL.Scheme || r.Method != first.Method {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

// call sends one request with a JSON body (nil for none). The answer's body is at most most
// bytes.
func call(ctx context.Context, method, address string, header http.Header, body []byte, most int64) (int, http.Header, []byte, error) {
	var in io.Reader
	if body != nil {
		in = bytes.NewReader(body)
	}
	r, err := http.NewRequestWithContext(ctx, method, address, in)
	if err != nil {
		return 0, nil, nil, never("Its address is not one that can be called")
	}
	for k, v := range header {
		r.Header[k] = v
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("User-Agent", "ferrybox")
	a, err := client.Do(r)
	if err != nil {
		return 0, nil, nil, later(unreached(err))
	}
	defer a.Body.Close()
	out, err := io.ReadAll(io.LimitReader(a.Body, most+1))
	switch {
	case err != nil:
		return 0, nil, nil, later("The connection broke before the answer was there")
	case int64(len(out)) > most && most == relayMost:
		return 0, nil, nil, later("The answer was too large")
	}
	return a.StatusCode, a.Header, out, nil
}

// unreached says why a service could not be reached. The error itself has the
// address, and with it often the secret.
func unreached(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var unknown x509.UnknownAuthorityError
	var name x509.HostnameError
	var timedOut net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "It was stopped"
	case errors.As(err, &dns):
		return "Its address was not found. Is there an internet connection?"
	case errors.As(err, &cert), errors.As(err, &unknown), errors.As(err, &name):
		return "Its certificate is not valid"
	case errors.As(err, &record):
		return "It does not speak TLS"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timedOut) && timedOut.Timeout():
		return "It did not answer in time"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "Nothing answers at its address"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "There is no way to it from here. A firewall, or no network"
	}
	return "The connection broke"
}

// refused is a status that is no success. who is the service, why what it said, if that is known.
func refused(who string, status int, header http.Header, why string, isNever bool) error {
	text := who + " answers " + strconv.Itoa(status)
	if why != "" {
		text = why
	}
	switch {
	case status >= 300 && status < 400:
		return never(who + " says that its address has changed")
	case status == http.StatusTooManyRequests, status == http.StatusServiceUnavailable:
		if why == "" {
			text = who + " wants no more messages for now"
			if status == http.StatusServiceUnavailable {
				text = who + " is not available for now"
			}
		}
		return &problem{text: text, after: pause(header.Get("Retry-After"))}
	case status >= 500, status == http.StatusRequestTimeout, status == http.StatusTooEarly:
		return later(text)
	}
	return &problem{text: text, never: isNever}
}

// pause reads a Retry-After: seconds (Discord's have fractions), or a date.
func pause(v string) time.Duration {
	v = strings.TrimSpace(v)
	d := time.Duration(0)
	if s, err := strconv.ParseFloat(v, 64); err == nil {
		d = time.Duration(min(max(s, 0), pauseMost.Seconds()) * float64(time.Second))
	} else if at, err := http.ParseTime(v); err == nil {
		d = time.Until(at)
	}
	return min(max(d, 0), pauseMost)
}

// Check says what is wrong with a channel before it is saved: "" for nothing.
func Check(c Channel) string {
	address := func(what string, hosts ...string) string {
		u, err := url.Parse(c.URL)
		switch {
		case c.URL == "":
			return "Put in the address of " + what + "."
		case err != nil, u.Host == "", u.User != nil, u.Fragment != "", strings.ContainsAny(c.URL, " \t\r\n"), len(c.URL) > 2000:
			return "That is not an address like https://example.com/…"
		case near(u.Hostname()) && (u.Scheme == "http" || u.Scheme == "https"):
			return "" // a server of one's own
		case u.Scheme != "https":
			return "The address must begin with https://. Only one in your own network can do without."
		}
		if len(hosts) == 0 {
			return ""
		}
		for _, h := range hosts {
			if strings.EqualFold(u.Hostname(), h) {
				return ""
			}
		}
		return "That is not the address of " + what + ". It begins with https://" + hosts[0] + "/"
	}
	path := func() string { // without its slashes
		u, _ := url.Parse(c.URL)
		return strings.Trim(u.Path, "/")
	}
	if len(c.Secret) > 4096 || strings.ContainsAny(c.Secret, "\r\n\x00") {
		return "The secret must be one line."
	}
	switch c.Kind {
	case Relay:
		if why := address("Relay's server"); why != "" {
			return why
		}
		if c.Secret == "" || c.Relay == nil || c.Relay.Topic == "" {
			return "Relay is not connected."
		}
	case Slack:
		if why := address("a Slack webhook", "hooks.slack.com", "hooks.slack-gov.com"); why != "" {
			return why
		}
		if path() == "" {
			return "The address of a Slack webhook is longer. Copy all of it."
		}
	case Discord:
		if why := address("a Discord webhook", "discord.com", "discordapp.com", "ptb.discord.com", "canary.discord.com"); why != "" {
			return why
		}
		if u, _ := url.Parse(c.URL); !near(u.Hostname()) && !strings.Contains(u.Path, "/webhooks/") {
			return "That is an address of Discord, but not a webhook's."
		}
	case Ntfy:
		if why := address("an ntfy topic"); why != "" {
			return why
		}
		if _, topic, ok := ntfyTopic(c.URL); !ok || !topicName.MatchString(topic) {
			return "The address of an ntfy topic ends with its name, like https://ntfy.sh/a-long-random-name"
		}
	case Webhook:
		if why := address("your program"); why != "" {
			return why
		}
		if len(c.Secret) < 16 {
			return "Put in a secret of 16 characters or more. Calls are signed with it, and your program checks that."
		}
	case Email:
		return checkMail(c)
	default:
		return "There is no such kind of channel."
	}
	return ""
}

// near says whether a host is on this computer or in a private network,
// where servers often have no certificate.
func near(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(host); ip != nil {
		shared := net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)} // Tailscale's, among others
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || shared.Contains(ip)
	}
	for _, end := range []string{".localhost", ".local", ".internal", ".lan", ".home.arpa"} {
		if strings.HasSuffix(host, end) {
			return true
		}
	}
	return host != "" && !strings.Contains(host, ".")
}

func asJSON(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v) // of our own types: it cannot fail
	return bytes.TrimSpace(b.Bytes())
}
