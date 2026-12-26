package alerts

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

const mostChannels = 20

// Channel is where alerts go, as others see it. It never has a secret, nor
// an address that is one.
type Channel struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // send's, or desktop
	Name string `json:"name"`
	// To is where it goes, in a few words.
	To     string     `json:"to"`
	Last   *time.Time `json:"last"`
	Failed *Failure   `json:"failed"`
	// Ends is when Relay's key does.
	Ends *time.Time `json:"ends"`
	// Shared: this Relay cannot make a key for each server, so all have the
	// same one.
	Shared bool `json:"shared,omitempty"`
	// NoPhone: no phone has Relay's topic yet, so nobody hears of anything.
	NoPhone bool `json:"no_phone,omitempty"`
	// Mail is there for email, to be changed.
	Mail *send.Mail `json:"mail,omitempty"`
}

// Failure is a channel that takes nothing now.
type Failure struct {
	Since time.Time `json:"since"`
	Why   string    `json:"why"`
	Fix   string    `json:"fix"`
	// Lost counts the messages that nobody got.
	Lost int `json:"lost"`
}

// ChannelInput adds or changes a channel. What a change leaves out stays.
type ChannelInput struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// URL is the webhook's address, or the topic's.
	URL string `json:"url,omitempty"`
	// Secret is what a webhook's calls are signed with, ntfy's token, or the
	// password of the mail account.
	Secret string     `json:"secret,omitempty"`
	Mail   *send.Mail `json:"mail,omitempty"`
}

// channel is one as it is kept: without its secrets.
type channel struct {
	ID     string     `json:"id"`
	Kind   string     `json:"kind"`
	Name   string     `json:"name"`
	To     string     `json:"to"`
	Made   time.Time  `json:"made"`
	Mail   *send.Mail `json:"mail,omitempty"`
	Relay  *relayed   `json:"relay,omitempty"`
	Last   time.Time  `json:"last,omitzero"`
	Failed *Failure   `json:"failed,omitempty"`
}

// secrets are kept in the secret store as JSON. The address is one of them:
// for Slack, Discord and ntfy whoever has it can send, or read.
type secrets struct {
	URL    string `json:"url,omitempty"`
	Secret string `json:"secret,omitempty"`
}

func secretID(channel string) string { return "alert:" + channel }

// hostSecretID is the one of a server's own key.
func hostSecretID(channel, host string) string { return secretID(channel) + ":" + short(host) }

func short(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// channel is the one with this id. The caller holds s.mu.
func (s *Service) channel(id string) *channel {
	if i := slices.IndexFunc(s.channels, func(c channel) bool { return c.ID == id }); i >= 0 {
		c := s.channels[i]
		return &c
	}
	return nil
}

func (s *Service) channelOf(id string) *channel {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.channel(id)
}

// full is a channel with its secrets, as this computer sends to it.
func (s *Service) full(c *channel) (send.Channel, error) {
	raw, err := s.secret(secretID(c.ID))
	if errors.Is(err, store.ErrNotFound) {
		return send.Channel{}, errNoSecret
	}
	if err != nil {
		return send.Channel{}, errLocked
	}
	var v secrets
	if json.Unmarshal(raw, &v) != nil {
		return send.Channel{}, errNoSecret
	}
	out := send.Channel{ID: c.ID, Kind: c.Kind, URL: v.URL, Secret: v.Secret, Mail: c.Mail}
	if c.Relay != nil {
		out.URL, out.Relay = c.Relay.Server, &send.RelayTopic{Topic: c.Relay.Topic}
	}
	return out, nil
}

var (
	errNoSecret = errors.New("Its secret is not in the secret store any more")
	errLocked   = errors.New("ferrybox cannot read the secret store")
)

// saveChannel writes c, new or changed. The caller holds s.edit.
func (s *Service) saveChannel(ctx context.Context, c channel) error {
	if err := put(ctx, s.db, "alert_channels", c.ID, c); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels = slices.Clone(s.channels)
	if i := slices.IndexFunc(s.channels, func(o channel) bool { return o.ID == c.ID }); i >= 0 {
		s.channels[i] = c
	} else {
		s.channels = append(s.channels, c)
	}
	return nil
}

// change does do with the channel as it is now, and writes it.
func (s *Service) change(ctx context.Context, id string, do func(c *channel)) error {
	s.edit.Lock()
	defer s.edit.Unlock()
	c := s.channelOf(id)
	if c == nil {
		return nil // removed meanwhile
	}
	do(c)
	return s.saveChannel(ctx, *c)
}

func newID(kind string) string { return kind + "-" + strings.ToLower(rand.Text()[:8]) }

// whereTo says where a channel goes, without what has to stay secret.
func whereTo(c send.Channel) string {
	host := "its address"
	u, err := url.Parse(c.URL)
	if err == nil && u.Host != "" {
		host = u.Host
	}
	switch c.Kind {
	case send.Slack, send.Discord:
		return "A webhook at " + host
	case send.Ntfy:
		topic := strings.Trim(u.Path, "/")
		topic = topic[strings.LastIndexByte(topic, '/')+1:]
		return host + "/" + topic[:min(len(topic), 3)] + "…"
	case send.Email:
		return c.Mail.To
	}
	return host
}

var kindNames = map[string]string{send.Relay: "Relay", send.Slack: "Slack", send.Discord: "Discord", send.Ntfy: "ntfy", send.Email: "Email", send.Webhook: "Webhook"}

// addChannel makes a channel, or with an id changes that one.
func (s *Service) addChannel(ctx context.Context, id string, in ChannelInput) (Channel, error) {
	s.edit.Lock()
	c := channel{ID: id, Made: s.now().UTC()}
	next := send.Channel{Kind: in.Kind, URL: strings.TrimSpace(in.URL), Secret: in.Secret, Mail: in.Mail}
	err := func() error {
		if id != "" {
			was := s.channelOf(id)
			switch {
			case was == nil:
				return noSuch("channel")
			case in.Kind != "" && in.Kind != was.Kind:
				return bad("A channel stays what it is. Remove it, and add another one.")
			}
			c = *was
			next.Kind = c.Kind
			if c.Kind == send.Relay {
				if in.URL != "" || in.Secret != "" || in.Mail != nil {
					return bad("Relay is connected in the browser. Only its name can be changed here.")
				}
				c.Name = cmp.Or(clean(in.Name, 60), c.Name)
				return s.saveChannel(ctx, c)
			}
			old, err := s.full(was)
			if err != nil && !errors.Is(err, errNoSecret) {
				return refuse(500, "secret_store", "%s.", err)
			}
			next.URL = cmp.Or(next.URL, old.URL)
			if next.Mail == nil {
				next.Mail = old.Mail
			}
			if next.Secret == "" && old.Secret != "" {
				// A secret does not go to another server than the one that it
				// was put in for.
				if serverOf(next) != serverOf(old) {
					return refuse(400, "secret_needed", "The address is another one now, so put in the secret or password again.")
				}
				next.Secret = old.Secret
			}
		} else {
			s.mu.Lock()
			many := len(s.channels)
			s.mu.Unlock()
			switch {
			case in.Kind == send.Relay:
				return refuse(400, "connect", "Relay is connected in the browser, with Connect.")
			case kindNames[in.Kind] == "":
				return bad("There is no kind of channel %q.", clean(in.Kind, 40))
			case many >= mostChannels:
				return bad("ferrybox keeps at most %d channels.", mostChannels)
			}
			c.ID, c.Kind = newID(in.Kind), in.Kind
		}
		if next.Kind != send.Email {
			next.Mail = nil
		}
		if why := send.Check(next); why != "" {
			code := "bad"
			if next.Secret == "" && (next.Kind == send.Webhook || next.Kind == send.Email) {
				code = "secret_needed"
			}
			return refuse(400, code, "%s", why)
		}
		raw, err := json.Marshal(secrets{URL: next.URL, Secret: next.Secret})
		if err != nil {
			return err
		}
		if err := s.setSecret(secretID(c.ID), raw); err != nil {
			s.log.Warn("alerts: a channel's secret is not saved", "err", err)
			return refuse(500, "secret_store", "ferrybox could not save it in the secret store, so nothing was changed.")
		}
		c.Name, c.To, c.Mail, c.Failed = cmp.Or(clean(in.Name, 60), c.Name, kindNames[c.Kind]), clean(whereTo(next), 120), next.Mail, nil
		if err := s.saveChannel(ctx, c); err != nil {
			return err
		}
		if id == "" {
			return s.useFirst(ctx, c.ID)
		}
		return nil
	}()
	s.edit.Unlock()
	if err != nil {
		return Channel{}, err
	}
	s.mu.Lock()
	delete(s.pause, c.ID)
	s.mu.Unlock()
	s.touched()
	return s.shownChannel(ctx, c.ID)
}

// serverOf is where a channel's secret goes.
func serverOf(c send.Channel) string {
	if c.Kind == send.Email {
		if c.Mail == nil {
			return ""
		}
		return strings.ToLower(c.Mail.Server) + " " + c.Mail.User
	}
	u, err := url.Parse(c.URL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// useFirst has all rules tell in the first channel there is: with none in
// them nobody would hear anything. The caller holds s.edit.
func (s *Service) useFirst(ctx context.Context, id string) error {
	s.mu.Lock()
	used := slices.ContainsFunc(s.rules, func(r Rule) bool {
		return slices.ContainsFunc(r.Channels, func(c string) bool { return c != Desktop })
	})
	s.mu.Unlock()
	if used {
		return nil
	}
	return s.useInAll(ctx, id)
}

func (s *Service) useInAll(ctx context.Context, id string) error {
	return s.eachRule(ctx, func(r *Rule) bool {
		if slices.Contains(r.Channels, id) {
			return false
		}
		r.Channels = append(slices.Clone(r.Channels), id)
		return true
	})
}

// eachRule writes the rules that do says it changed. The caller holds s.edit.
func (s *Service) eachRule(ctx context.Context, do func(r *Rule) bool) error {
	s.mu.Lock()
	rules := slices.Clone(s.rules)
	s.mu.Unlock()
	if err := s.inTx(ctx, func(tx *sql.Tx) error {
		for i := range rules {
			if !do(&rules[i]) {
				continue
			}
			if err := put(ctx, tx, "alert_rules", rules[i].ID, rules[i]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.mu.Lock()
	s.rules = rules
	s.mu.Unlock()
	return nil
}

func (s *Service) removeChannel(ctx context.Context, id string) error {
	s.edit.Lock()
	defer s.edit.Unlock()
	c := s.channelOf(id)
	if c == nil {
		return noSuch("channel")
	}
	var after func()
	if c.Relay != nil {
		var err error
		if after, err = s.disconnect(ctx, c); err != nil {
			return err
		}
	}
	if err := s.eachRule(ctx, func(r *Rule) bool {
		n := len(r.Channels)
		r.Channels = slices.DeleteFunc(slices.Clone(r.Channels), func(o string) bool { return o == id })
		return len(r.Channels) != n
	}); err != nil {
		return err
	}
	if err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM alert_channels WHERE id = ?`, id)
		_, err2 := tx.ExecContext(ctx, `DELETE FROM alert_out WHERE channel = ?`, id)
		return errors.Join(err, err2)
	}); err != nil {
		return err
	}
	s.mu.Lock()
	s.channels = slices.DeleteFunc(slices.Clone(s.channels), func(o channel) bool { return o.ID == id })
	s.mu.Unlock()
	if err := s.dropSecret(secretID(id)); err != nil {
		s.log.Warn("alerts: a removed channel's secret is still in the secret store", "channel", id, "err", err)
	}
	if after != nil {
		after()
	}
	s.touched()
	return nil
}

// ---- as others see them

func thisComputer() string {
	if runtime.GOOS == "darwin" {
		return "This Mac"
	}
	return "This computer"
}

func ptr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

func (s *Service) channelList(ctx context.Context) ([]Channel, error) {
	s.mu.Lock()
	list := slices.Clone(s.channels)
	heads := map[string]map[string]probe.ChannelState{}
	for host, h := range s.heads {
		heads[host] = h.head.Channels
	}
	s.mu.Unlock()
	out := []Channel{}
	for _, c := range list {
		v := Channel{ID: c.ID, Kind: c.Kind, Name: c.Name, To: c.To, Mail: c.Mail, NoPhone: c.Kind == send.Relay && c.To == noPhone}
		last, failed := c.Last, c.Failed
		for _, host := range sorted(heads) {
			st, ok := heads[host][c.ID]
			if !ok {
				continue
			}
			if st.Sent != nil && st.Sent.After(last) {
				last = *st.Sent
			}
			if failed == nil && st.Failed != nil {
				failed = &Failure{Since: st.Failed.UTC(), Why: "From " + host + ": " + clean(cmp.Or(st.Error, "nothing arrives"), 200), Fix: fixOf(c.Kind), Lost: st.Lost}
			}
		}
		v.Last, v.Failed = ptr(last), failed
		if c.Relay != nil {
			v.Ends, v.Shared = ptr(c.Relay.Ends), c.Relay.Shared
		}
		out = append(out, v)
	}
	desk := Channel{ID: Desktop, Kind: Desktop, Name: thisComputer(), To: "Notifications"}
	var at sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(at) FROM alert_told WHERE channel = ?`, Desktop).Scan(&at); err != nil {
		return nil, err
	}
	desk.Last = ptr(ofMS(at.Int64))
	return append(out, desk), nil
}

func (s *Service) shownChannel(ctx context.Context, id string) (Channel, error) {
	list, err := s.channelList(ctx)
	if err != nil {
		return Channel{}, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return Channel{}, noSuch("channel")
}

// fixOf says what helps when a channel takes nothing.
func fixOf(kind string) string {
	switch kind {
	case send.Relay:
		return "Connect Relay again."
	case send.Slack:
		return "Make a new webhook in Slack, and put its address in here."
	case send.Discord:
		return "Make a new webhook in Discord, and put its address in here."
	case send.Ntfy:
		return "Check the topic's address and its token."
	case send.Email:
		return "Check the mail server, the account and its password."
	}
	return "Check that your program runs and answers with 200."
}

// ---- a test

// TestResult is the body of POST …/test.
type TestResult struct {
	Mac Tested `json:"mac"`
	// Hosts are the servers that answer and have the channel. One whose probe
	// cannot do it is not in the list.
	Hosts []Tested `json:"hosts"`
}

type Tested struct {
	Host  string `json:"host,omitempty"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

const (
	testWait = 40 * time.Second
	testKept = 10 * time.Minute
)

// tryChannel sends a test from this computer and from each server.
func (s *Service) tryChannel(ctx context.Context, id string) (TestResult, error) {
	out := TestResult{Hosts: []Tested{}}
	now := s.now().UTC()
	if id == Desktop {
		if s.Notify == nil {
			return out, refuse(503, "off", "Notifications are not running.")
		}
		on := s.alerting(ctx)
		if err := s.Notify.Post(ctx, notify.Event{Kind: notify.ServerAlert, Title: "This is a test", Body: "Alerts are shown like this.", Link: "/alerts/channels", NoRow: true, Key: "alert-test:" + now.Format(time.RFC3339Nano)}); err != nil {
			out.Mac.Error = "The notification could not be shown"
		} else if out.Mac.OK = on[notify.ServerAlert]; !out.Mac.OK {
			out.Mac.Error = "Alerts of servers are off in the settings of notifications"
		}
		return out, nil
	}
	c := s.channelOf(id)
	if c == nil {
		return out, noSuch("channel")
	}
	full, err := s.full(c)
	if err == nil {
		err = s.Send(ctx, full, send.Message{ID: "test " + now.Format(time.RFC3339Nano), Tone: send.OK, Title: "This is a test", Body: "Alerts from ferrybox arrive here.", At: now})
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if out.Mac.OK = err == nil; err != nil {
		out.Mac.Error = err.Error() + "."
	}
	if e := s.change(ctx, id, func(c *channel) {
		if err == nil {
			c.Last, c.Failed = s.now().UTC(), nil
		} else if errors.Is(err, send.ErrNever) && c.Failed == nil {
			c.Failed = &Failure{Since: s.now().UTC(), Why: err.Error() + ".", Fix: fixOf(c.Kind)}
		}
	}); e != nil {
		return out, e
	}
	if err == nil {
		s.mu.Lock()
		delete(s.pause, id)
		s.mu.Unlock()
		s.kick(0, 1)
	}
	s.changed()

	// The servers take it with their next Config.
	list, _ := s.servers()
	asked := map[string]bool{}
	s.mu.Lock()
	for _, h := range list {
		if k := s.heads[h.Host]; h.On && h.Answers && !h.Stopped && k != nil && k.head.Tests {
			asked[h.Host] = true
		}
	}
	if len(asked) > 0 {
		s.test = &probe.Test{At: now.Truncate(time.Millisecond), Channel: id}
	}
	s.mu.Unlock()
	for _, host := range sorted(asked) {
		s.visit(host)
	}
	end := time.After(testWait)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for i := 1; len(asked) > 0; i++ {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-end:
			for _, host := range sorted(asked) {
				out.Hosts = append(out.Hosts, Tested{Host: host, Error: "It did not say in time whether it could send."})
			}
			clear(asked)
		case <-tick.C:
			for _, host := range sorted(asked) {
				s.mu.Lock()
				k := s.heads[host]
				st := k.head.Channels[id]
				s.mu.Unlock()
				switch {
				case st.Sent != nil && !st.Sent.Before(now.Truncate(time.Second)):
					out.Hosts = append(out.Hosts, Tested{Host: host, OK: true})
				case st.Failed != nil && !k.at.Before(now) && st.Error != "" && s.taken(host):
					out.Hosts = append(out.Hosts, Tested{Host: host, Error: clean(st.Error, 200)})
				default:
					if i%5 == 0 {
						s.visit(host)
					}
					continue
				}
				delete(asked, host)
			}
		}
	}
	slices.SortFunc(out.Hosts, func(a, b Tested) int { return cmp.Compare(a.Host, b.Host) })
	return out, nil
}

// taken says whether a server works by the Config that was made for it last.
func (s *Service) taken(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.heads[host]
	return h != nil && h.built != "" && h.head.Config == h.built
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// refusal is an error for people, with a status and a code.
type refusal struct {
	status int
	code   string
	text   string
}

func (r *refusal) Error() string { return r.text }

func refuse(status int, code, format string, args ...any) error {
	return &refusal{status, code, fmt.Sprintf(format, args...)}
}
func bad(format string, args ...any) error { return refuse(400, "bad", format, args...) }
func noSuch(what string) error {
	return refuse(404, "not_found", "There is no such %s any more.", what)
}
