// Package send sends a message to a channel: Relay, Slack, Discord, ntfy,
// email or a webhook. ferrybox and ferrybox-probe both use it, so it has no
// imports but the standard library's.
package send

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"time"
)

// timeout is for one message, with all the calls that it takes.
const timeout = 20 * time.Second

// Kinds of channels.
const (
	Relay   = "relay"
	Slack   = "slack"
	Discord = "discord"
	Ntfy    = "ntfy"
	Email   = "email"
	Webhook = "webhook"
)

// Channel is where messages go, with its secrets. It is never logged and
// never leaves ferrybox but sealed to a probe.
type Channel struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// URL: the webhook of Slack and Discord, ntfy's topic, a webhook's
	// address, Relay's server.
	URL string `json:"url,omitempty"`
	// Secret: Relay's key, ntfy's token, what a webhook's calls are signed
	// with, the mail account's password.
	Secret string      `json:"secret,omitempty"`
	Mail   *Mail       `json:"mail,omitempty"`
	Relay  *RelayTopic `json:"relay,omitempty"`
}

type Mail struct {
	Server string `json:"server"` // host:port; 465 is TLS from the start, else STARTTLS, never without
	User   string `json:"user"`
	From   string `json:"from"`
	To     string `json:"to"`
}

type RelayTopic struct {
	Topic string `json:"topic"`
}

// How a message matters.
const (
	Bad  = "bad"
	Warn = "warn"
	OK   = "ok" // over, or a test
)

// Message is what is sent. The texts are data: a sender escapes them for its
// service.
type Message struct {
	ID     string // the same for every try, so that none arrives twice where the service can tell
	Tone   string
	Urgent bool
	Host   string // "" is this computer
	Title  string
	Body   string
	At     time.Time
	Key    string // one per alert: its end replaces its beginning where the service can
}

// clean makes the texts plain: they hold names that anybody on a server can
// choose.
func (m Message) clean() Message {
	m.Host, m.Title, m.Body = line(m.Host, 100), line(m.Title, 200), text(m.Body, 1500)
	return m
}

// late says how old m is when it could not be sent at once.
func (m Message) late() string {
	d := time.Since(m.At)
	switch {
	case m.At.IsZero() || d < 5*time.Minute:
		return ""
	case d < 2*time.Hour:
		return ", " + strconv.Itoa(int(d.Minutes())) + " min ago"
	case d < 48*time.Hour:
		return ", " + strconv.Itoa(int(d.Hours())) + " hours ago"
	}
	return ", " + strconv.Itoa(int(d.Hours()/24)) + " days ago"
}

// from is the small line below a message.
func (m Message) from() string { return cmp.Or(m.Host, "ferrybox") + m.late() }

// ErrNever: trying again cannot help (the webhook is gone, the key ended).
var ErrNever = errors.New("the channel refused it for good")

// Send sends m to c, once. An error's text is for people, and never has the
// channel's secret or address in it. It is ErrNever when another try cannot
// help, and RetryAfter says when the service asked not to be called before.
func Send(ctx context.Context, c Channel, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	m = m.clean()
	switch c.Kind {
	case Relay:
		return relayOf(c).send(ctx, m)
	case Slack:
		return sendSlack(ctx, c, m)
	case Discord:
		return sendDiscord(ctx, c, m)
	case Ntfy:
		return sendNtfy(ctx, c, m)
	case Email:
		return sendMail(ctx, c, m)
	case Webhook:
		return sendWebhook(ctx, c, m)
	}
	return never("ferrybox does not know this kind of channel")
}
