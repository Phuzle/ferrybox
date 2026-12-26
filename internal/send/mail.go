package send

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

const mostReceivers = 10

// mailRoots are the certificates that mail servers are checked with; nil is
// the system's. Tests have their own.
var mailRoots *x509.CertPool

func checkMail(c Channel) string {
	m := c.Mail
	if m == nil {
		return "Put in the mail server, and who gets the messages."
	}
	host, port, err := net.SplitHostPort(m.Server)
	if n, bad := strconv.Atoi(port); err != nil || host == "" || bad != nil || n < 1 || n > 65535 || strings.ContainsAny(m.Server, " \t\r\n/@") {
		return "The mail server is a name and a port, like smtp.example.com:587."
	}
	if port == "25" {
		return "Port 25 is for servers among each other. Take the one for sending with a login: 465 or 587."
	}
	if from, err := mail.ParseAddress(m.From); err != nil || strings.ContainsAny(from.Address, "\r\n") {
		return "The sender is not a mail address."
	}
	to, err := mail.ParseAddressList(m.To)
	switch {
	case err != nil:
		return "Send to: that is not a mail address."
	case len(to) > mostReceivers:
		return fmt.Sprintf("At most %d addresses can get the messages.", mostReceivers)
	case strings.ContainsAny(m.User, "\r\n\x00"):
		return "The user is one line."
	case m.User == "" != (c.Secret == ""):
		return "A mail account has a user and a password."
	}
	return ""
}

// loginAuth is LOGIN, which some servers have instead of PLAIN. Both give
// away the password, and so are only for a connection with TLS.
type loginAuth struct{ user, password string }

func (a loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS {
		return "", nil, errors.New("no TLS")
	}
	return "LOGIN", nil, nil
}

func (a loginAuth) Next(asked []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch q := strings.ToLower(string(asked)); {
	case strings.HasPrefix(q, "user"):
		return []byte(a.user), nil
	case strings.HasPrefix(q, "pass"):
		return []byte(a.password), nil
	}
	return nil, errors.New("an unknown question")
}

func sendMail(ctx context.Context, c Channel, m Message) error {
	if why := checkMail(c); why != "" {
		return never(strings.TrimSuffix(why, "."))
	}
	host, port, _ := net.SplitHostPort(c.Mail.Server)
	from, _ := mail.ParseAddress(c.Mail.From)
	to, _ := mail.ParseAddressList(c.Mail.To)

	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", c.Mail.Server)
	if err != nil {
		return later(mailText(err, "to connect"))
	}
	defer conn.Close()
	end, _ := ctx.Deadline() // Send has set one
	_ = conn.SetDeadline(end)
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	secure := &tls.Config{ServerName: host, RootCAs: mailRoots, MinVersion: tls.VersionTLS12}
	if port == "465" {
		t := tls.Client(conn, secure)
		if err := t.HandshakeContext(ctx); err != nil {
			return later(mailText(err, "to connect"))
		}
		conn = t
	}
	s, err := smtp.NewClient(conn, host)
	if err != nil {
		return mailProblem(err, "to connect")
	}
	defer s.Close()
	if err := s.Hello("localhost"); err != nil {
		return mailProblem(err, "to connect")
	}
	if port != "465" {
		if ok, _ := s.Extension("STARTTLS"); !ok {
			return never("The mail server offers no encryption, so ferrybox sends nothing through it")
		}
		if err := s.StartTLS(secure); err != nil {
			return mailProblem(err, "to encrypt")
		}
	}
	if c.Mail.User != "" {
		var auth smtp.Auth = smtp.PlainAuth("", c.Mail.User, c.Secret, host)
		if _, ways := s.Extension("AUTH"); !strings.Contains(" "+ways+" ", " PLAIN ") && strings.Contains(" "+ways+" ", " LOGIN ") {
			auth = loginAuth{c.Mail.User, c.Secret}
		}
		if err := s.Auth(auth); err != nil {
			return mailProblem(err, "to log in")
		}
	}
	if err := s.Mail(from.Address); err != nil {
		return mailProblem(err, "the sender")
	}
	for _, a := range to {
		if err := s.Rcpt(a.Address); err != nil {
			return mailProblem(err, "a receiver")
		}
	}
	w, err := s.Data()
	if err != nil {
		return mailProblem(err, "the message")
	}
	if _, err := w.Write(letter(m, from, to, time.Now())); err != nil {
		return mailProblem(err, "the message")
	}
	if err := w.Close(); err != nil {
		return mailProblem(err, "the message")
	}
	_ = s.Quit() // it is taken already
	return nil
}

func letter(m Message, from *mail.Address, to []*mail.Address, now time.Time) []byte {
	var b bytes.Buffer
	put := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	var all []string
	for _, a := range to {
		all = append(all, a.String())
	}
	_, domain, _ := strings.Cut(from.Address, "@")
	at := func(s string) string { return "<" + token(s) + "@" + domain + ">" }
	subject := m.Title
	if m.Host != "" && !strings.Contains(m.Title, m.Host) {
		subject = m.Host + ": " + m.Title
	}
	put("From", from.String())
	put("To", strings.Join(all, ",\r\n "))
	put("Subject", mime.QEncoding.Encode("utf-8", subject))
	put("Date", now.Format(time.RFC1123Z))
	put("Message-ID", at(m.ID))
	if m.Key != "" {
		put("References", at("key "+m.Key)) // mail programs put beginning and end together
	}
	put("Auto-Submitted", "auto-generated")
	if m.Urgent {
		put("Importance", "high")
	}
	put("MIME-Version", "1.0")
	put("Content-Type", "text/plain; charset=utf-8")
	put("Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")
	q := quotedprintable.NewWriter(&b)
	body := m.Title + "\n\n"
	if m.Body != "" {
		body += m.Body + "\n\n"
	}
	_, _ = q.Write([]byte(strings.ReplaceAll(body+"-- \n"+m.from()+"\n", "\n", "\r\n")))
	_ = q.Close()
	return b.Bytes()
}

// mailProblem is what a mail server refused. What it says itself often has
// addresses in it.
func mailProblem(err error, what string) error {
	var said *textproto.Error
	if !errors.As(err, &said) {
		return later(mailText(err, what))
	}
	code := " (" + strconv.Itoa(said.Code) + ")"
	bad := said.Code >= 500
	switch what {
	case "to log in":
		if bad {
			return never("The mail server refuses the user or the password" + code)
		}
	case "the sender":
		if bad {
			return never("The mail server does not send for this sender" + code)
		}
	case "a receiver":
		if bad {
			return never("The mail server does not know a receiver" + code)
		}
	}
	return &problem{text: "The mail server refuses " + what + " for now" + code, never: false}
}

func mailText(err error, what string) string {
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return "The mail server hung up"
	}
	if why := unreached(err); why != "The connection broke" {
		return why
	}
	return "The connection to the mail server broke"
}
