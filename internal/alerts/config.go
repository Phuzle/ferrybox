package alerts

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

const (
	// peerRule is the id of the rule that has servers check each other.
	peerRule = "peer"
	// silentLeast is the shortest silence that Relay takes.
	silentLeast = 2 * time.Minute
)

// Config is what a server's probe is to work by: its rules, and the channels
// that those tell in. Its ID says nothing but whether it changed.
func (s *Service) Config(host string) (*probe.Config, error) {
	if !s.started.Load() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	now := s.now()
	c := &probe.Config{Protocol: probe.Protocol, Made: now.UTC(), Host: host, Rules: []probe.Rule{}, Channels: []send.Channel{}}

	s.mu.Lock()
	rules, set, edition := slices.Clone(s.rules), s.set, s.edition
	if s.test != nil && now.Sub(s.test.At) < testKept {
		t := *s.test
		c.Test = &t
	}
	if h := s.heads[host]; h != nil && len(h.names) > 0 {
		c.Names = maps.Clone(h.names)
	}
	s.mu.Unlock()

	use := map[string]bool{}
	for _, r := range rules {
		if r.By != byServer || !r.On || !r.Hosts.has(host) {
			continue
		}
		to := slices.DeleteFunc(slices.Clone(r.Channels), func(id string) bool { return id == Desktop })
		if to == nil {
			to = []string{}
		}
		for _, id := range to {
			use[id] = true
		}
		c.Rules = append(c.Rules, probe.Rule{ID: r.ID, Kind: r.Kind, Value: r.Value, Minutes: r.Minutes, Days: r.Days, Urgent: r.Urgent, Channels: to})
	}
	if set.Peers {
		c.Peers = s.peersOf(host)
	}
	if len(c.Peers) > 0 {
		r := probe.Rule{ID: peerRule, Kind: probe.RulePeer, Minutes: 5, Channels: []string{}}
		for _, d := range s.rulesFor(RuleDown, c.Peers[0].Host) {
			r.Minutes, r.Urgent = max(d.Minutes, 2), r.Urgent || d.Urgent
			for _, id := range d.Channels {
				if id != Desktop && !slices.Contains(r.Channels, id) {
					r.Channels = append(r.Channels, id)
					use[id] = true
				}
			}
		}
		c.Rules = append(c.Rules, r)
	}
	relay := s.relay()
	if relay != nil && set.Silent {
		if down := s.rulesFor(RuleDown, host); len(down) > 0 {
			after := time.Duration(down[0].Minutes) * time.Minute
			for _, r := range down {
				after = min(after, time.Duration(r.Minutes)*time.Minute)
			}
			c.Alive = &probe.Alive{Channel: relay.ID, Name: watchName(relay, host), After: int(max(after, silentLeast).Seconds())}
			use[relay.ID] = true
		}
	}
	if c.Test != nil {
		use[c.Test.Channel] = true
	}
	for _, id := range sorted(use) {
		ch := s.channelOf(id)
		if ch == nil {
			continue
		}
		var full send.Channel
		var err error
		if ch.Relay != nil {
			var ok bool
			if full, ok, err = s.asHost(ch, host); err == nil && !ok {
				// Relay has not made its key yet. The server can do the
				// rest until then.
				s.kick(2)
				if c.Alive != nil {
					c.Alive = nil
				}
				continue
			}
		} else {
			full, err = s.full(ch)
		}
		if err == errNoSecret {
			continue
		}
		if err != nil {
			return nil, err // the one that it has is better than half of one
		}
		c.Channels = append(c.Channels, full)
	}
	// What is named and not there would only confuse the probe.
	has := func(id string) bool {
		return slices.ContainsFunc(c.Channels, func(ch send.Channel) bool { return ch.ID == id })
	}
	for i := range c.Rules {
		c.Rules[i].Channels = slices.DeleteFunc(c.Rules[i].Channels, func(id string) bool { return !has(id) })
	}
	if c.Test != nil && !has(c.Test.Channel) {
		c.Test = nil
	}

	if set.Quiet.On {
		c.Quiet = &probe.Quiet{From: set.Quiet.From, To: set.Quiet.To, Offsets: offsets(time.Local, now)}
	}
	snoozed, err := s.snoozes(ctx, now)
	if err != nil {
		return nil, err
	}
	for k, until := range snoozed {
		if k.host == host && (k.rule == peerRule || slices.ContainsFunc(c.Rules, func(r probe.Rule) bool { return r.ID == k.rule })) {
			c.Snoozes = append(c.Snoozes, probe.Snooze{Rule: k.rule, About: k.about, Until: ptr(until)})
		}
	}
	slices.SortFunc(c.Snoozes, func(a, b probe.Snooze) int {
		if a.Rule != b.Rule {
			return compare(a.Rule, b.Rule)
		}
		return compare(a.About, b.About)
	})
	if c.ID, err = configID(c, set.Salt); err != nil {
		return nil, err
	}

	s.mu.Lock()
	h := s.heads[host]
	if h == nil {
		h = &heard{}
		s.heads[host] = h
	}
	if h.built != c.ID && s.edition == edition {
		h.built, h.builtAt, h.revisited, h.alive = c.ID, now, false, ""
		if c.Alive != nil {
			h.alive = c.Alive.Name
		}
	}
	s.mu.Unlock()
	if c.Alive != nil {
		// From here on there may be a watch, and somebody has to end it.
		if _, err := s.db.ExecContext(ctx, `INSERT INTO alert_watches (channel, host, name) VALUES (?, ?, ?) ON CONFLICT (channel, host) DO UPDATE SET name = excluded.name WHERE name != excluded.name`, c.Alive.Channel, host, c.Alive.Name); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func compare(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// configID is of the contents only. It is on the server for all to read, so
// it is made with a salt: nobody can try passwords with it.
func configID(c *probe.Config, salt []byte) (string, error) {
	k := *c
	k.ID, k.Made = "", time.Time{}
	b, err := json.Marshal(k)
	if err != nil {
		return "", err
	}
	h := hmac.New(sha256.New, salt)
	h.Write(b)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:15]), nil
}

// peersOf is the server that host checks: the next one by name. So each is
// checked by one other.
func (s *Service) peersOf(host string) []probe.Peer {
	list, _ := s.servers()
	if s.Address == nil {
		return nil
	}
	var all []probe.Peer
	for _, h := range list {
		if !h.On {
			continue
		}
		address := s.Address(h.Host)
		if name, _, err := net.SplitHostPort(address); err != nil || name == "" {
			continue
		}
		all = append(all, probe.Peer{Host: h.Host, Address: address})
	}
	slices.SortFunc(all, func(a, b probe.Peer) int { return compare(a.Host, b.Host) })
	i := slices.IndexFunc(all, func(p probe.Peer) bool { return p.Host > host })
	if i < 0 {
		i = 0
	}
	if len(all) == 0 || all[i].Host == host {
		return nil
	}
	return []probe.Peer{all[i]}
}

// Settings is the body of GET and PUT /v1/alerts/settings. What a PUT leaves
// out stays.
type Settings struct {
	Quiet  *Quiet `json:"quiet"`
	Silent *bool  `json:"silent"`
	Peers  *bool  `json:"peers"`
	// Sending says of each monitored server whether it works by the rules and
	// channels as they are now: ok, waiting, or old for a probe that cannot
	// be told, left for one that does not take them. A PUT cannot change it.
	Sending map[string]string `json:"sending,omitempty"`
}

func (s *Service) settingsNow() Settings {
	list, _ := s.servers()
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.set
	out := Settings{Quiet: &set.Quiet, Silent: &set.Silent, Peers: &set.Peers, Sending: map[string]string{}}
	for _, h := range list {
		k := s.heads[h.Host]
		switch {
		case !h.On:
		case h.Left:
			out.Sending[h.Host] = "left"
		case h.Old, k != nil && k.head.Protocol != 0 && k.head.Protocol < probe.Protocol:
			out.Sending[h.Host] = "old"
		case k != nil && k.built != "" && k.head.Config == k.built:
			out.Sending[h.Host] = "ok"
		default:
			out.Sending[h.Host] = "waiting"
		}
	}
	return out
}
