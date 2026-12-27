package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/send"
)

// relayed is what is kept of a Relay channel. Its key is in the secret store.
type relayed struct {
	Server string    `json:"server"`
	Topic  string    `json:"topic"` // with the organisation: acme-ferrybox
	Key    string    `json:"key"`   // its number, not the key
	Ends   time.Time `json:"ends,omitzero"`
	// Shared: this Relay makes no keys for others.
	Shared bool `json:"shared,omitempty"`
	// Old: there is a key from before it was connected again. It works until
	// every server has its new one.
	Old bool `json:"old,omitempty"`
}

// topicSlug is the topic that ferrybox asks for.
const topicSlug = "ferrybox"

func oldID(channel string) string { return channel + ":old" }

// relay is the Relay channel; nil for none.
func (s *Service) relay() *channel {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.channels {
		if c.Relay != nil {
			return &c
		}
	}
	return nil
}

// watchName is the name of a server's watch at Relay. It has the key's
// number in it: another key may not touch the watch.
func watchName(c *channel, host string) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(host))
	return name[:min(len(name), 47)] + "-" + short(c.Relay.Key+"\n"+host)
}

// ---- connecting

// States of a Connect.
const (
	ConnectWaiting = "waiting"
	ConnectDone    = "done"
	ConnectRefused = "refused"
	ConnectExpired = "expired"
	// ConnectNoPhone: it is connected, and no phone has the topic yet.
	ConnectNoPhone = "no_phone"
)

// Connect is a connecting of Relay, as it goes. The key that comes of it is
// not in it.
type Connect struct {
	ID    string `json:"id"`
	URL   string `json:"url"`  // where the user says yes
	Code  string `json:"code"` // what Relay shows there too
	State string `json:"state"`
	// Error is why it was refused, when it was not the user.
	Error string `json:"error,omitempty"`
}

type connect struct {
	Connect
	device string
	began  time.Time
}

// phoneWait is how long it is looked whether a phone has joined.
const phoneWait = 30 * time.Minute

// connectRelay begins: the user approves in the browser, at Relay.
func (s *Service) connectRelay(ctx context.Context) (Connect, error) {
	host, _ := os.Hostname()
	var a struct {
		Device   string `json:"deviceCode"`
		Code     string `json:"userCode"`
		Page     string `json:"verificationUri"`
		Whole    string `json:"verificationUriComplete"`
		Expires  int    `json:"expiresIn"`
		Interval int    `json:"interval"`
	}
	status, code, header, err := send.RelayCall(ctx, s.Relay, "", http.MethodPost, "/v1/cli/login", map[string]any{
		"client": "ferrybox", "host": clean(host, 60),
		"suggest": s.suggest(),
	}, &a)
	if err == nil && (status < 200 || status > 299) {
		err = send.RelayRefused(status, code, header)
	}
	if err != nil {
		return Connect{}, refuse(502, "relay", "%s.", err)
	}
	page := a.Whole
	if page == "" {
		page = a.Page
	}
	if u, err := url.Parse(page); err != nil || a.Device == "" || u.Host == "" || u.Scheme != "https" && !strings.HasPrefix(s.Relay, "http://") || u.Scheme != "https" && u.Scheme != "http" {
		return Connect{}, refuse(502, "relay", "Relay's answer makes no sense.")
	}
	if a.Expires <= 0 || a.Expires > 3600 {
		a.Expires = 600
	}
	c := &connect{Connect: Connect{ID: newID("c"), URL: page, Code: clean(a.Code, 20), State: ConnectWaiting}, device: a.Device, began: s.now()}
	s.mu.Lock()
	for id, o := range s.connects { // those before are not waited for any more
		if o.State != ConnectWaiting || s.now().Sub(o.began) > time.Hour {
			delete(s.connects, id)
		}
	}
	s.connects[c.ID] = c
	out := c.Connect
	s.mu.Unlock()
	s.wg.Go(func() {
		s.waitForYes(c, time.Duration(max(a.Interval, 1))*time.Second, time.Duration(a.Expires)*time.Second)
	})
	return out, nil
}

// suggest is what Relay's page has filled in; the user can choose otherwise.
// How long the key lasts cannot be suggested. Relay takes no topic that it
// does not have, and only a key for all topics may make one: so the first time
// it is all of them, and just ours when it is known to be there.
func (s *Service) suggest() map[string]any {
	if c := s.relay(); c != nil && strings.HasSuffix(c.Relay.Topic, "-"+topicSlug) {
		return map[string]any{"send": []string{topicSlug}, "createKeys": true}
	}
	return map[string]any{"send": "all", "createTopics": true, "createKeys": true}
}

// relayTime is a time in one of Relay's answers. One that cannot be read must
// not make the answer useless: a new key is in it, and Relay gives it once.
type relayTime struct{ time.Time }

func (t *relayTime) UnmarshalJSON(b []byte) error {
	text := strings.Trim(string(b), `"`)
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05Z07", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05"} {
		if at, err := time.Parse(layout, text); err == nil {
			t.Time = at.UTC()
			return nil
		}
	}
	return nil
}

func (s *Service) connectOf(id string) (Connect, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.connects[id]; c != nil {
		return c.Connect, nil
	}
	return Connect{}, noSuch("connecting")
}

// step is a variable for tests.
var step = func(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// waitForYes asks until the user has decided.
func (s *Service) waitForYes(c *connect, every, most time.Duration) {
	is := func(state, why string) {
		s.mu.Lock()
		c.State, c.Error = state, why
		s.mu.Unlock()
		s.changed()
	}
	for waited := time.Duration(0); ; waited += every {
		if waited > most {
			is(ConnectExpired, "")
			return
		}
		if !step(s.ctx, every) {
			return
		}
		var a struct {
			Status string `json:"status"`
			Token  string `json:"token"`
			Key    struct {
				ID   string    `json:"id"`
				Ends relayTime `json:"expiresAt"`
			} `json:"key"`
		}
		status, code, header, err := send.RelayCall(s.ctx, s.Relay, "", http.MethodPost, "/v1/cli/login/token", map[string]string{"deviceCode": c.device}, &a)
		switch {
		case err != nil || status == http.StatusAccepted || status >= 500:
			continue // not yet, or not now
		case status == http.StatusTooManyRequests:
			every += time.Second
			continue
		case status == http.StatusForbidden:
			is(ConnectRefused, "")
			return
		case status == http.StatusGone:
			is(ConnectExpired, "")
			return
		case status < 200 || status > 299 || a.Token == "":
			is(ConnectRefused, send.RelayRefused(status, code, header).Error()+".")
			return
		}
		r := relayed{Server: s.Relay, Key: a.Key.ID}
		if r.Key == "" {
			r.Key = short(a.Token)
		}
		r.Ends = a.Key.Ends.Time
		phones, err := s.connected(s.ctx, r, a.Token)
		if err != nil {
			s.log.Warn("alerts: Relay is not connected", "err", err)
			// The key is of no use to anybody then.
			_, _, _, _ = send.RelayCall(s.ctx, s.Relay, a.Token, http.MethodDelete, "/v1/trigger/me", nil, nil)
			is(ConnectRefused, sentence(err.Error()))
			return
		}
		if phones > 0 {
			is(ConnectDone, "")
			return
		}
		is(ConnectNoPhone, "")
		for waited := time.Duration(0); waited < phoneWait; waited += 5 * time.Second {
			if !step(s.ctx, 5*time.Second) {
				return
			}
			c := s.relay()
			if c == nil || c.Relay.Key != r.Key {
				return
			}
			if to, n, err := s.phones(s.ctx, *c.Relay, a.Token); err == nil && n > 0 {
				if err := s.change(s.ctx, c.ID, func(c *channel) { c.To = to }); err != nil {
					s.log.Warn("alerts: a channel is not saved", "err", err)
				}
				is(ConnectDone, "")
				return
			}
		}
		return
	}
}

type relayTopic struct {
	Slug    string `json:"slug"`
	Full    string `json:"fullName"`
	Devices int    `json:"devices"`
}

// connected takes a new key into use: it picks the topic, saves the key, and
// has the rules tell there. It says how many phones have the topic.
func (s *Service) connected(ctx context.Context, r relayed, token string) (int, error) {
	call := func(method, path string, in, out any) error {
		status, code, header, err := send.RelayCall(ctx, r.Server, token, method, path, in, out)
		if err == nil && (status < 200 || status > 299) {
			err = send.RelayRefused(status, code, header)
		}
		return err
	}
	var topics struct {
		Data      []relayTopic `json:"data"`
		CanCreate bool         `json:"canCreate"`
	}
	if err := call(http.MethodGet, "/v1/trigger/topics", nil, &topics); err != nil {
		return 0, err
	}
	before := ""
	if c := s.relay(); c != nil {
		before = c.Relay.Topic
	}
	var topic relayTopic
	if i := slices.IndexFunc(topics.Data, func(t relayTopic) bool { return t.Full == before }); i >= 0 {
		topic = topics.Data[i] // the phones have this one
	} else if i := slices.IndexFunc(topics.Data, func(t relayTopic) bool { return t.Slug == topicSlug }); i >= 0 {
		topic = topics.Data[i]
	} else if len(topics.Data) == 1 && !topics.CanCreate {
		topic = topics.Data[0] // the user chose this one
	} else if topics.CanCreate {
		if err := call(http.MethodPost, "/v1/trigger/topics", map[string]string{"slug": topicSlug, "name": "ferrybox"}, &topic); err != nil {
			return 0, err
		}
	} else if i := slices.IndexFunc(topics.Data, func(t relayTopic) bool { return t.Devices > 0 }); i >= 0 {
		topic = topics.Data[i]
	}
	if topic.Full == "" {
		return 0, errors.New("This key has no topic to send to. Connect again, and choose one in the browser")
	}
	r.Topic = topic.Full
	to, phones, err := s.phones(ctx, r, token)
	if err != nil {
		phones, to = topic.Devices, topic.Full
	}
	raw, err := json.Marshal(secrets{Secret: token})
	if err != nil {
		return 0, err
	}

	s.edit.Lock()
	defer s.edit.Unlock()
	c := channel{ID: newID(send.Relay), Kind: send.Relay, Name: "Relay", Made: s.now().UTC()}
	was := s.relay()
	if was != nil {
		c = *was
		if err := s.setAside(ctx, was); err != nil {
			return 0, err
		}
		r.Old = true
	}
	c.To, c.Relay, c.Failed = to, &r, nil
	if err := s.setSecret(secretID(c.ID), raw); err != nil {
		s.log.Warn("alerts: Relay's key is not saved", "err", err)
		return 0, errors.New("ferrybox could not save the key in the secret store")
	}
	if err := s.saveChannel(ctx, c); err != nil {
		return 0, err
	}
	if was == nil {
		if err := s.useInAll(ctx, c.ID); err != nil {
			return 0, err
		}
	}
	s.mu.Lock()
	delete(s.pause, c.ID)
	clear(s.tryAt)
	s.mu.Unlock()
	s.touched()
	return phones, nil
}

// noPhone is a Relay channel's To while no phone has its topic.
const noPhone = "No phone yet"

// phones are the names of the phones that have the topic, for people.
func (s *Service) phones(ctx context.Context, r relayed, token string) (string, int, error) {
	var a struct {
		Data []struct {
			Name     string `json:"name"`
			Nickname string `json:"nickname"`
		} `json:"data"`
	}
	status, code, header, err := send.RelayCall(ctx, r.Server, token, http.MethodGet, "/v1/trigger/topics/"+url.PathEscape(r.Topic)+"/devices", nil, &a)
	if err == nil && (status < 200 || status > 299) {
		err = send.RelayRefused(status, code, header)
	}
	if err != nil {
		return "", 0, err
	}
	var names []string
	for _, d := range a.Data {
		name := d.Nickname
		if name == "" {
			name = d.Name
		}
		names = append(names, clean(name, 40))
	}
	switch n := len(names); {
	case n == 0:
		return noPhone, 0, nil
	case n > 3:
		return strings.Join(names[:2], ", ") + " and " + strconv.Itoa(n-2) + " more", n, nil
	}
	return strings.Join(names, ", "), len(names), nil
}

// setAside keeps the key from before, until every server has a new one. The
// caller holds s.edit.
func (s *Service) setAside(ctx context.Context, c *channel) error {
	raw, err := s.secret(secretID(c.ID))
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return errLocked
	}
	if err := s.setSecret(secretID(oldID(c.ID)), raw); err != nil {
		return err
	}
	rows, err := s.relayRows(ctx, `SELECT channel, host, key, topic FROM alert_keys WHERE channel = ?`, c.ID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if v, err := s.secret(hostSecretID(c.ID, r.host)); err == nil {
			if err := s.setSecret(hostSecretID(oldID(c.ID), r.host), v); err != nil {
				return err
			}
			_ = s.dropSecret(hostSecretID(c.ID, r.host))
		}
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var errs []error
		for _, table := range []string{"alert_keys", "alert_watches"} {
			_, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE channel = ?`, oldID(c.ID))
			_, err2 := tx.ExecContext(ctx, `UPDATE `+table+` SET channel = ? WHERE channel = ?`, oldID(c.ID), c.ID)
			errs = append(errs, err, err2)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO alert_watches (channel, host, name) VALUES (?, '', ?)`, oldID(c.ID), c.Relay.Topic) // the topic of the old ones
		return errors.Join(append(errs, err)...)
	})
}

// ---- each server's key and watch

// relayRow is one of alert_keys or alert_watches.
type relayRow struct{ channel, host, a, b string }

func (s *Service) relayRows(ctx context.Context, query string, args ...any) ([]relayRow, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []relayRow
	for rows.Next() {
		var r relayRow
		if err := rows.Scan(&r.channel, &r.host, &r.a, &r.b); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// serverKey is the Relay key that a server gets: its own, that can do nothing
// but send to the topic. ok is false while there is none yet.
func (s *Service) serverKey(c *channel, host string) (key string, ok bool, err error) {
	if c.Relay.Shared {
		full, err := s.full(c)
		return full.Secret, err == nil, err
	}
	v, err := s.secret(hostSecretID(c.ID, host))
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errLocked
	}
	return string(v), true, nil
}

// asHost is the Relay channel as a server uses it.
func (s *Service) asHost(c *channel, host string) (send.Channel, bool, error) {
	key, ok, err := s.serverKey(c, host)
	return send.Channel{ID: c.ID, Kind: send.Relay, URL: c.Relay.Server, Secret: key, Relay: &send.RelayTopic{Topic: c.Relay.Topic}}, ok, err
}

// upkeep keeps Relay in step: a key for each server, no watch of a server
// that is not monitored any more, and what Relay told by itself.
func (s *Service) upkeep(ctx context.Context, now time.Time) error {
	c := s.relay()
	if c == nil {
		return nil
	}
	list, known := s.servers()
	if !known {
		return nil
	}
	on := map[string]bool{}
	for _, h := range list {
		on[h.Host] = h.On && !h.Old && !h.Left
	}
	errs := []error{s.makeKeys(ctx, c, on, now)}
	if c = s.relay(); c != nil { // it may be shared now
		errs = append(errs, s.dropKeys(ctx, c, on), s.dropWatches(ctx, c, on), s.retire(ctx, c, on), s.hearRelay(ctx, c, now))
	}
	return errors.Join(errs...)
}

// makeKeys has Relay make a key for each server that has none.
func (s *Service) makeKeys(ctx context.Context, c *channel, on map[string]bool, now time.Time) error {
	if c.Relay.Shared {
		return nil
	}
	rows, err := s.relayRows(ctx, `SELECT channel, host, key, topic FROM alert_keys WHERE channel = ?`, c.ID)
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for _, r := range rows {
		has[r.host] = true
	}
	full, err := s.full(c)
	if err != nil {
		return err
	}
	for _, host := range sorted(on) {
		s.mu.Lock()
		wait := now.Before(s.tryAt[c.ID])
		s.mu.Unlock()
		if !on[host] || has[host] || wait {
			continue
		}
		var a struct {
			Token string `json:"token"`
			Key   struct {
				ID string `json:"id"`
			} `json:"key"`
		}
		status, code, header, err := send.RelayCall(ctx, c.Relay.Server, full.Secret, http.MethodPost, "/v1/trigger/keys", map[string]string{"name": "ferrybox: " + clean(host, 50), "topic": c.Relay.Topic}, &a)
		switch {
		case err != nil:
		case status == http.StatusNotFound && code != "topic_not_found", status == http.StatusMethodNotAllowed, status == http.StatusForbidden && code != "api_key_limit" && code != "org_suspended":
			// An older Relay, or a key that may not: all have the same one.
			if err := s.change(ctx, c.ID, func(c *channel) {
				r := *c.Relay
				r.Shared = true
				c.Relay = &r
			}); err != nil {
				return err
			}
			s.touched()
			return nil
		case status < 200 || status > 299 || a.Token == "" || a.Key.ID == "":
			err = send.RelayRefused(status, code, header)
		}
		if err != nil {
			s.mu.Lock()
			s.tryAt[c.ID] = now.Add(max(5*time.Minute, send.RetryAfter(err)))
			s.mu.Unlock()
			// The others work without it, and the page says what is wrong.
			return s.change(ctx, c.ID, func(c *channel) {
				if c.Failed == nil && errors.Is(err, send.ErrNever) {
					c.Failed = &Failure{Since: now.UTC(), Why: err.Error() + ".", Fix: fixOf(c.Kind)}
				}
			})
		}
		// First the secret: without it the key would be of no use.
		if err := s.setSecret(hostSecretID(c.ID, host), []byte(a.Token)); err != nil {
			_, _, _, _ = send.RelayCall(ctx, c.Relay.Server, full.Secret, http.MethodDelete, "/v1/trigger/keys/"+url.PathEscape(a.Key.ID), nil, nil)
			return err
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO alert_keys (channel, host, key, topic) VALUES (?, ?, ?, ?) ON CONFLICT (channel, host) DO UPDATE SET key = excluded.key, topic = excluded.topic`, c.ID, host, a.Key.ID, c.Relay.Topic); err != nil {
			return err
		}
		s.visit(host)
	}
	return nil
}

// dropKeys takes back the keys of servers that are not monitored any more,
// after their watches.
func (s *Service) dropKeys(ctx context.Context, c *channel, on map[string]bool) error {
	rows, err := s.relayRows(ctx, `SELECT channel, host, key, topic FROM alert_keys WHERE channel = ?`, c.ID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if on[r.host] {
			continue
		}
		if err := s.forget(ctx, c, r.host); err != nil {
			return err
		}
		full, err := s.full(c)
		if err != nil {
			return err
		}
		status, code, header, err := send.RelayCall(ctx, c.Relay.Server, full.Secret, http.MethodDelete, "/v1/trigger/keys/"+url.PathEscape(r.a), nil, nil)
		if err == nil && (status < 200 || status > 299) && status != http.StatusNotFound {
			err = send.RelayRefused(status, code, header)
		}
		if err != nil && !errors.Is(err, send.ErrNever) {
			return err
		}
		if err := s.dropSecret(hostSecretID(c.ID, r.host)); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM alert_keys WHERE channel = ? AND host = ?`, c.ID, r.host); err != nil {
			return err
		}
	}
	return nil
}

// forget ends the watch of a server, if there is one.
func (s *Service) forget(ctx context.Context, c *channel, host string) error {
	rows, err := s.relayRows(ctx, `SELECT channel, host, name, '' FROM alert_watches WHERE channel = ? AND host = ?`, c.ID, host)
	if err != nil {
		return err
	}
	for _, r := range rows {
		as, ok, err := s.asHost(c, host)
		if err != nil {
			return err
		}
		if ok {
			if err := send.Forget(ctx, as, r.a); err != nil && !errors.Is(err, send.ErrNever) {
				return err
			}
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM alert_watches WHERE channel = ? AND host = ?`, c.ID, host); err != nil {
			return err
		}
	}
	s.mu.Lock()
	delete(s.silences, host)
	s.mu.Unlock()
	return nil
}

// dropWatches ends the watches that no Config has any more, once the server
// works by its new one: before that it would make them again. And it ends
// those from before Relay was connected again.
func (s *Service) dropWatches(ctx context.Context, c *channel, on map[string]bool) error {
	rows, err := s.relayRows(ctx, `SELECT channel, host, name, '' FROM alert_watches WHERE channel = ?`, c.ID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		s.mu.Lock()
		h := s.heads[r.host]
		over := h != nil && h.built != "" && h.head.Config == h.built && h.alive == ""
		s.mu.Unlock()
		if !on[r.host] || over {
			if err := s.forget(ctx, c, r.host); err != nil {
				return err
			}
		}
	}
	return nil
}

// retire ends the watches of the key from before as each server gets its new
// one, and then the key.
func (s *Service) retire(ctx context.Context, c *channel, on map[string]bool) error {
	if !c.Relay.Old {
		return nil
	}
	rows, err := s.relayRows(ctx, `SELECT channel, host, name, '' FROM alert_watches WHERE channel = ?`, oldID(c.ID))
	if err != nil {
		return err
	}
	topic := c.Relay.Topic
	for _, r := range rows {
		if r.host == "" {
			topic = r.a
		}
	}
	key := ""
	if raw, err := s.secret(secretID(oldID(c.ID))); err == nil {
		var v secrets
		_ = json.Unmarshal(raw, &v)
		key = v.Secret
	}
	left := 0
	for _, host := range sorted(on) {
		if on[host] && !s.taken(host) {
			left++
		}
	}
	for _, r := range rows {
		if r.host == "" || on[r.host] && !s.taken(r.host) {
			continue
		}
		as := send.Channel{ID: c.ID, Kind: send.Relay, URL: c.Relay.Server, Secret: key, Relay: &send.RelayTopic{Topic: topic}}
		if v, err := s.secret(hostSecretID(oldID(c.ID), r.host)); err == nil {
			as.Secret = string(v)
		}
		if err := send.Forget(ctx, as, r.a); err != nil && !errors.Is(err, send.ErrNever) {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM alert_watches WHERE channel = ? AND host = ?`, oldID(c.ID), r.host); err != nil {
			return err
		}
	}
	if left > 0 {
		return nil
	}
	if key != "" {
		if status, _, _, err := send.RelayCall(ctx, c.Relay.Server, key, http.MethodDelete, "/v1/trigger/me", nil, nil); err != nil || status >= 500 {
			return errors.New("Relay's old key is not taken back yet")
		}
	}
	if err := s.dropRelay(ctx, oldID(c.ID)); err != nil {
		return err
	}
	return s.change(ctx, c.ID, func(c *channel) {
		r := *c.Relay
		r.Old = false
		c.Relay = &r
	})
}

// dropRelay forgets the keys and watches of a channel, here.
func (s *Service) dropRelay(ctx context.Context, id string) error {
	rows, err := s.relayRows(ctx, `SELECT channel, host, key, topic FROM alert_keys WHERE channel = ?`, id)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range rows {
		errs = append(errs, s.dropSecret(hostSecretID(id, r.host)))
	}
	if strings.HasSuffix(id, ":old") {
		errs = append(errs, s.dropSecret(secretID(id)))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM alert_keys WHERE channel = ?`, id)
		_, err2 := tx.ExecContext(ctx, `DELETE FROM alert_watches WHERE channel = ?`, id)
		return errors.Join(err, err2)
	})
}

// disconnect forgets a Relay channel here, and gives back what is to be done
// at Relay: end the watches, so that none says that a server is silent, and
// take back the keys. The caller holds s.edit.
func (s *Service) disconnect(ctx context.Context, c *channel) (func(), error) {
	type end struct {
		c    send.Channel
		name string
	}
	var ends []end
	var masters []string
	for _, id := range []string{c.ID, oldID(c.ID)} {
		master := ""
		if raw, err := s.secret(secretID(id)); err == nil {
			var v secrets
			_ = json.Unmarshal(raw, &v)
			master = v.Secret
		}
		if master != "" {
			masters = append(masters, master)
		}
		rows, err := s.relayRows(ctx, `SELECT channel, host, name, '' FROM alert_watches WHERE channel = ? ORDER BY host`, id)
		if err != nil {
			return nil, err
		}
		topic := c.Relay.Topic
		for _, r := range rows {
			if r.host == "" {
				topic = r.a
				continue
			}
			as := send.Channel{Kind: send.Relay, URL: c.Relay.Server, Secret: master, Relay: &send.RelayTopic{Topic: topic}}
			if v, err := s.secret(hostSecretID(id, r.host)); err == nil {
				as.Secret = string(v)
			}
			ends = append(ends, end{as, r.a})
		}
		if err := s.dropRelay(ctx, id); err != nil {
			return nil, refuse(500, "secret_store", "ferrybox could not remove the keys from the secret store, so nothing was removed.")
		}
	}
	server := c.Relay.Server
	return func() {
		s.mu.Lock()
		clear(s.silences)
		s.mu.Unlock()
		s.wg.Go(func() {
			for _, e := range ends {
				if err := send.Forget(s.ctx, e.c, e.name); err != nil {
					s.log.Warn("alerts: a watch at Relay is not ended", "err", err)
				}
			}
			for _, m := range masters {
				if _, _, _, err := send.RelayCall(s.ctx, server, m, http.MethodDelete, "/v1/trigger/me", nil, nil); err != nil {
					s.log.Warn("alerts: Relay's key is not taken back; it is in the list of keys there", "err", err)
				}
			}
		})
	}, nil
}

// hearRelay asks now and then whether Relay told that a server is silent.
func (s *Service) hearRelay(ctx context.Context, c *channel, now time.Time) error {
	s.mu.Lock()
	wait := now.Sub(s.polled) < 5*time.Minute
	if !wait {
		s.polled = now
	}
	s.mu.Unlock()
	if wait {
		return nil
	}
	rows, err := s.relayRows(ctx, `SELECT channel, host, name, '' FROM alert_watches WHERE channel = ?`, c.ID)
	if err != nil || len(rows) == 0 {
		return err
	}
	full, err := s.full(c)
	if err != nil {
		return err
	}
	fired, err := send.Fired(ctx, full)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, r := range rows {
		if at := fired[r.a]; !at.IsZero() {
			s.silences[r.host] = at.UTC()
		} else {
			delete(s.silences, r.host)
		}
	}
	s.mu.Unlock()
	s.kick(0)
	return nil
}

// leaveToRelay takes those out of list that Relay tells by itself: that a
// server is silent, for the watch that its probe keeps.
func (s *Service) leaveToRelay(ctx context.Context, c *channel, full send.Channel, list []row, now time.Time) ([]row, error) {
	var out []row
	var fired map[string]time.Time
	for _, o := range list {
		a, err := s.one(ctx, o.alert)
		if err != nil {
			return nil, err
		}
		if a == nil || a.source != sourceHost || a.kind != "down" || o.what == "end" {
			out = append(out, o)
			continue
		}
		rows, err := s.relayRows(ctx, `SELECT channel, host, name, '' FROM alert_watches WHERE channel = ? AND host = ?`, c.ID, a.host)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			out = append(out, o)
			continue
		}
		if fired == nil {
			if fired, err = send.Fired(ctx, full); err != nil {
				out = append(out, o) // the message itself will say what is wrong
				fired = nil
				continue
			}
		}
		switch at := fired[rows[0].a]; {
		case !at.IsZero():
			s.work.Lock()
			err := errors.Join(s.told(ctx, o.alert, c.ID, o.what, at, "", true), s.unqueue(ctx, o))
			s.work.Unlock()
			if err != nil {
				return nil, err
			}
			s.changed()
		case now.Sub(o.made) < relayWait:
			if _, err := s.db.ExecContext(ctx, `UPDATE alert_out SET due = ? WHERE alert = ? AND channel = ? AND what = ?`, ms(now.Add(time.Minute)), o.alert, o.channel, o.what); err != nil {
				return nil, err
			}
		default:
			// The probe goes on checking in: it is the way there.
			o.m.Body += " Its probe still reaches Relay, so the server runs: only this computer does not get there."
			out = append(out, o)
		}
	}
	return out, nil
}
