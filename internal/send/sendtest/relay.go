// Package sendtest has a Relay server for tests. It checks what the real one
// checks, and its phones open the messages with their own keys. It follows
// Relay's docs/api-spec.md and docs/crypto-spec.md, and for watches and child
// keys the routes that ferrybox asked for.
package sendtest

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var b64 = base64.RawURLEncoding

// Phone is one that is paired with a topic.
type Phone struct {
	Name string
	id   ed25519.PrivateKey
	key  *ecdh.PrivateKey
}

// NewPhone makes a phone with keys of its own.
func NewPhone(name string) *Phone {
	_, id, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := ecdh.X25519().GenerateKey(rand.Reader)
	return &Phone{Name: name, id: id, key: key}
}

func (p *Phone) idPub() []byte { return p.id.Public().(ed25519.PublicKey) }

// Device is its number at Relay.
func (p *Phone) Device() string {
	sum := sha256.Sum256(p.idPub())
	return b64.EncodeToString(sum[:16])
}

func (p *Phone) public() map[string]any {
	id, key := b64.EncodeToString(p.idPub()), b64.EncodeToString(p.key.PublicKey().Bytes())
	return map[string]any{"deviceId": p.Device(), "idPub": id, "encPub": key, "keysetVersion": 1,
		"bindSig": b64.EncodeToString(ed25519.Sign(p.id, []byte("relay-bind-v1\n"+key+"\n"+id)))}
}

// Text is what a phone reads.
type Text struct {
	V        int      `json:"v"`
	ID       string   `json:"id"`
	At       int64    `json:"ts"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Priority string   `json:"priority"`
	Icon     string   `json:"icon"`
	Group    string   `json:"group"`
	Tags     []string `json:"tags"`
}

type envelope struct {
	Device string `json:"deviceId"`
	Enc    string `json:"enc"`
	Text   string `json:"ct"`
}

func (p *Phone) open(e envelope, message, topic string) (Text, error) {
	var t Text
	enc, err := b64.DecodeString(e.Enc)
	if err != nil {
		return t, err
	}
	sealed, err := b64.DecodeString(e.Text)
	if err != nil {
		return t, err
	}
	key, err := hpke.NewDHKEMPrivateKey(p.key)
	if err != nil {
		return t, err
	}
	r, err := hpke.NewRecipient(enc, key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte("relay/v1\x00"+p.Device()+"\x00"+message+"\x00"+topic))
	if err != nil {
		return t, err
	}
	plain, err := r.Open(nil, sealed)
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal(plain, &t); err != nil {
		return t, err
	}
	switch {
	case t.V != 1 || t.ID != message:
		return t, fmt.Errorf("the text is for message %q, not %q", t.ID, message)
	case len(plain) > 2048 || len([]rune(t.Title)) > 120 || len([]rune(t.Body)) > 1000:
		return t, fmt.Errorf("the text is too long: %d bytes", len(plain))
	}
	return t, nil
}

// Got is a message that a phone opened.
type Got struct {
	Text
	Phone    string
	Collapse string
	// Key is the name of the key it was sent with; Watch that of the watch
	// that sent it.
	Key, Watch string
}

// Key is an API key.
type Key struct {
	ID, Name, Token, Parent string
	// Topics are the ones it may send to; "*" is all.
	Topics       []string
	CreateTopics bool
	CreateKeys   bool
	Ends         *time.Time
	Revoked      bool
}

type topic struct {
	id, slug string
	phones   []*Phone
}

type watch struct {
	name, topic, key, message, priority string
	silent                              int
	envelopes                           []envelope
	last                                time.Time
	fired                               *time.Time
}

type login struct {
	code, state, token string
	suggest            map[string]any
}

// Relay is the server. Its fields are set before it is used; its methods can
// be called at any time.
type Relay struct {
	URL string
	// Org is the organisation's short name: topics are <org>-<slug>.
	Org string
	// Old has neither watches nor child keys.
	Old bool
	// WatchMost and KeyMost are the plan's.
	WatchMost, KeyMost int

	srv     *httptest.Server
	mu      sync.Mutex
	now     time.Time // zero: the real one
	topics  []*topic
	keys    []*Key
	used    map[string]string // messages by their number; the value is the once-key
	once    map[string]int    // how many phones took it
	watches []*watch
	logins  map[string]*login
	got     []Got
	bad     []string // what a phone could not open
	calls   []string
	fail    func(method, path string) (status int, code, retry string)
	n       int
}

// NewRelay starts one. Close it.
func NewRelay(org string) *Relay {
	r := &Relay{Org: org, WatchMost: 500, KeyMost: 200, used: map[string]string{}, once: map[string]int{}, logins: map[string]*login{}}
	r.srv = httptest.NewServer(r.routes())
	r.URL = r.srv.URL
	return r
}

func (r *Relay) Close() { r.srv.Close() }

func (r *Relay) time() time.Time {
	if r.now.IsZero() {
		return time.Now()
	}
	return r.now
}

// Fail makes calls fail for which do says a status; nil ends that.
func (r *Relay) Fail(do func(method, path string) (status int, code, retry string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail = do
}

// AddTopic makes a topic, and says its full name.
func (r *Relay) AddTopic(slug string, phones ...*Phone) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	r.topics = append(r.topics, &topic{id: fmt.Sprintf("0190c3a2-0000-7000-8000-%012d", r.n), slug: slug, phones: phones})
	return r.Org + "-" + slug
}

// SetPhones are the ones of a topic from now on.
func (r *Relay) SetPhones(full string, phones ...*Phone) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.topic(full); t != nil {
		t.phones = phones
	}
}

// AddKey makes a key, and says its token.
func (r *Relay) AddKey(k Key) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addKey(&k).Token
}

func (r *Relay) addKey(k *Key) *Key {
	r.n++
	k.ID, k.Token = fmt.Sprintf("key-%d", r.n), "rly_"+rand.Text()
	r.keys = append(r.keys, k)
	return k
}

// Keys are all of them, also those that were taken back.
func (r *Relay) Keys() []Key {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Key
	for _, k := range r.keys {
		out = append(out, *k)
	}
	return out
}

// Got are the messages that the phones opened, and what they could not.
func (r *Relay) Got() ([]Got, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got), slices.Clone(r.bad)
}

// Calls are the requests so far: "POST /v1/trigger".
func (r *Relay) Calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// Watches are the names of those there are.
func (r *Relay) Watches() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, w := range r.watches {
		out = append(out, w.name)
	}
	return out
}

// Pass lets time go by for the watches: those that nobody pinged in time are
// sent.
func (r *Relay) Pass(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.time().Add(d)
	for _, w := range r.watches {
		if w.fired != nil || r.now.Sub(w.last) < time.Duration(w.silent)*time.Second {
			continue
		}
		at := r.now
		w.fired = &at
		if t := r.topic(w.topic); t != nil {
			r.deliver(t, w.message, w.envelopes, Got{Watch: w.name, Key: r.keyName(w.key)})
		}
	}
}

func (r *Relay) keyName(id string) string {
	for _, k := range r.keys {
		if k.ID == id {
			return k.Name
		}
	}
	return ""
}

func (r *Relay) deliver(t *topic, message string, list []envelope, like Got) int {
	taken := 0
	for _, e := range list {
		for _, p := range t.phones {
			if p.Device() != e.Device {
				continue
			}
			taken++
			text, err := p.open(e, message, t.id)
			if err != nil {
				r.bad = append(r.bad, p.Name+": "+err.Error())
				continue
			}
			g := like
			g.Text, g.Phone = text, p.Name
			r.got = append(r.got, g)
		}
	}
	return taken
}

// Suggested is what the last login asked for.
func (r *Relay) Suggested() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logins {
		if l.state == "pending" {
			return l.suggest
		}
	}
	return nil
}

// Approve is the user's yes in the browser, for the login that waits. Relay's
// page has the suggestion filled in, and refuses the yes when it cannot be.
func (r *Relay) Approve(k Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logins {
		if l.state == "pending" {
			some, _ := l.suggest["send"].([]any)
			for _, slug := range some {
				if !slices.ContainsFunc(r.topics, func(t *topic) bool { return t.slug == slug }) {
					panic(fmt.Sprintf("Relay: 400 unknown_topic: %v", slug))
				}
			}
			if l.suggest["createTopics"] == true && l.suggest["send"] != "all" {
				panic("Relay: 400 topics_create_needs_all")
			}
			l.state, l.token = "approved", r.addKey(&k).Token
		}
	}
}

// Decide ends the login that waits: "denied" or "expired".
func (r *Relay) Decide(state string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logins {
		if l.state == "pending" {
			l.state = state
		}
	}
}

func (r *Relay) topic(full string) *topic {
	for _, t := range r.topics {
		if r.Org+"-"+t.slug == full {
			return t
		}
	}
	return nil
}

func (r *Relay) keyset(t *topic) string {
	h := sha256.New()
	for _, p := range t.phones {
		h.Write(p.key.PublicKey().Bytes())
	}
	return b64.EncodeToString(h.Sum(nil)[:9])
}

func (k *Key) allows(t *topic) bool {
	return slices.Contains(k.Topics, "*") || slices.Contains(k.Topics, t.slug)
}

var ulid = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)
var watchName = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)

func (r *Relay) routes() http.Handler {
	mux := http.NewServeMux()
	say := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if v != nil {
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	no := func(w http.ResponseWriter, status int, code string) {
		say(w, status, map[string]string{"error": "refused: " + code, "code": code})
	}
	// on is a route for a key; with a topic in it, for one that may use it.
	on := func(pattern string, h func(w http.ResponseWriter, q *http.Request, k *Key, t *topic, body []byte)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, q *http.Request) {
			body, _ := io.ReadAll(q.Body)
			r.mu.Lock()
			defer r.mu.Unlock()
			token, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
			i := slices.IndexFunc(r.keys, func(k *Key) bool { return k.Token == token })
			if i < 0 || r.dead(r.keys[i]) {
				no(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			k := r.keys[i]
			full := q.PathValue("topic")
			if full == "" {
				full = q.URL.Query().Get("topic")
			}
			if full == "" && pattern == "POST /v1/trigger" {
				var b struct{ Topic string }
				_ = json.Unmarshal(body, &b)
				full = b.Topic
			}
			var t *topic
			if full != "" {
				if t = r.topic(full); t == nil {
					no(w, http.StatusNotFound, "topic_not_found")
					return
				}
				if !k.allows(t) {
					no(w, http.StatusForbidden, "scope_denied")
					return
				}
			}
			h(w, q, k, t, body)
		})
	}

	on("GET /v1/trigger/recipients", func(w http.ResponseWriter, _ *http.Request, _ *Key, t *topic, _ []byte) {
		list := []any{}
		for _, p := range t.phones {
			list = append(list, p.public())
		}
		say(w, 200, map[string]any{"topicId": t.id, "keysetVersion": r.keyset(t), "recipients": list})
	})
	on("POST /v1/trigger", func(w http.ResponseWriter, q *http.Request, k *Key, t *topic, body []byte) {
		var b struct {
			MessageID   string     `json:"messageId"`
			Priority    string     `json:"priority"`
			CollapseKey string     `json:"collapseKey"`
			TTL         int        `json:"ttlSeconds"`
			Envelopes   []envelope `json:"envelopes"`
		}
		if err := strict(body, &b, "topic"); err != nil || !ulid.MatchString(b.MessageID) || len(b.Envelopes) < 1 || len(b.Envelopes) > 50 || len(b.CollapseKey) > 64 ||
			!slices.Contains([]string{"min", "low", "default", "high", "urgent"}, b.Priority) {
			no(w, 400, "validation_failed")
			return
		}
		once := q.Header.Get("Idempotency-Key")
		for id, o := range r.used {
			if o == once && once != "" {
				say(w, 202, map[string]any{"messageId": id, "accepted": r.once[id], "rejected": []any{}, "missing": []any{}, "keysetVersion": r.keyset(t), "duplicate": true})
				return
			}
		}
		if _, was := r.used[b.MessageID]; was {
			no(w, 409, "message_id_used")
			return
		}
		r.used[b.MessageID] = once
		taken := r.deliver(t, b.MessageID, b.Envelopes, Got{Collapse: b.CollapseKey, Key: k.Name})
		r.once[b.MessageID] = taken
		missing := []string{}
		for _, p := range t.phones {
			if !slices.ContainsFunc(b.Envelopes, func(e envelope) bool { return e.Device == p.Device() }) {
				missing = append(missing, p.Device())
			}
		}
		say(w, 202, map[string]any{"messageId": b.MessageID, "accepted": taken, "rejected": []any{}, "missing": missing, "keysetVersion": r.keyset(t)})
	})
	on("GET /v1/trigger/topics", func(w http.ResponseWriter, _ *http.Request, k *Key, _ *topic, _ []byte) {
		list := []any{}
		for _, t := range r.topics {
			if k.allows(t) {
				list = append(list, map[string]any{"id": t.id, "slug": t.slug, "fullName": r.Org + "-" + t.slug, "name": t.slug, "devices": len(t.phones)})
			}
		}
		say(w, 200, map[string]any{"data": list, "canCreate": k.CreateTopics && slices.Contains(k.Topics, "*")})
	})
	on("POST /v1/trigger/topics", func(w http.ResponseWriter, _ *http.Request, k *Key, _ *topic, body []byte) {
		var b struct{ Slug, Name, Description string }
		_ = json.Unmarshal(body, &b)
		if !k.CreateTopics || !slices.Contains(k.Topics, "*") {
			no(w, 403, "scope_denied")
			return
		}
		r.n++
		t := &topic{id: fmt.Sprintf("0190c3a2-0000-7000-8000-%012d", r.n), slug: b.Slug}
		r.topics = append(r.topics, t)
		say(w, 201, map[string]any{"id": t.id, "slug": t.slug, "fullName": r.Org + "-" + t.slug, "name": b.Name, "devices": 0})
	})
	on("GET /v1/trigger/topics/{topic}/devices", func(w http.ResponseWriter, _ *http.Request, _ *Key, t *topic, _ []byte) {
		list := []any{}
		for _, p := range t.phones {
			list = append(list, map[string]any{"id": p.Device(), "name": p.Name, "nickname": nil, "model": "Test"})
		}
		say(w, 200, map[string]any{"data": list, "total": len(list)})
	})
	on("DELETE /v1/trigger/me", func(w http.ResponseWriter, _ *http.Request, k *Key, _ *topic, _ []byte) {
		k.Revoked = true
		say(w, 200, map[string]any{"ok": true})
	})

	// ---- child keys
	on("POST /v1/trigger/keys", func(w http.ResponseWriter, _ *http.Request, k *Key, _ *topic, body []byte) {
		var b struct{ Name, Topic string }
		_ = json.Unmarshal(body, &b)
		t := r.topic(b.Topic)
		switch {
		case r.Old:
			http.NotFound(w, nil)
		case !k.CreateKeys:
			no(w, 403, "scope_denied")
		case b.Name == "" || utf8.RuneCountInString(b.Name) > 60:
			no(w, 400, "validation_failed")
		case t == nil:
			no(w, 404, "topic_not_found")
		case !k.allows(t):
			no(w, 403, "scope_denied")
		case len(slices.DeleteFunc(slices.Clone(r.keys), r.dead)) >= r.KeyMost:
			no(w, 403, "api_key_limit")
		default:
			c := r.addKey(&Key{Name: b.Name, Parent: k.ID, Topics: []string{t.slug}, Ends: k.Ends})
			say(w, 201, map[string]any{"token": c.Token, "key": map[string]any{"id": c.ID, "name": c.Name, "expiresAt": c.Ends}})
		}
	})
	on("DELETE /v1/trigger/keys/{id}", func(w http.ResponseWriter, q *http.Request, k *Key, _ *topic, _ []byte) {
		for _, c := range r.keys {
			if c.ID == q.PathValue("id") && c.Parent == k.ID {
				c.Revoked = true
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		no(w, 404, "key_not_found")
	})

	// ---- watches
	find := func(t *topic, name string) *watch {
		for _, x := range r.watches {
			if x.topic == r.Org+"-"+t.slug && x.name == name {
				return x
			}
		}
		return nil
	}
	mine := func(k *Key, x *watch) bool {
		if x.key == k.ID {
			return true
		}
		for _, c := range r.keys {
			if c.ID == x.key {
				return c.Parent == k.ID
			}
		}
		return false
	}
	on("GET /v1/trigger/topics/{topic}/watches", func(w http.ResponseWriter, _ *http.Request, _ *Key, t *topic, _ []byte) {
		if r.Old {
			http.NotFound(w, nil)
			return
		}
		list := []any{}
		for _, x := range r.watches {
			if x.topic == r.Org+"-"+t.slug {
				list = append(list, map[string]any{"name": x.name, "silentAfterSeconds": x.silent, "lastPingAt": x.last, "firedAt": x.fired})
			}
		}
		say(w, 200, map[string]any{"data": list})
	})
	on("PUT /v1/trigger/topics/{topic}/watches/{name}", func(w http.ResponseWriter, q *http.Request, k *Key, t *topic, body []byte) {
		var b struct {
			Silent    int        `json:"silentAfterSeconds"`
			MessageID string     `json:"messageId"`
			Priority  string     `json:"priority"`
			TTL       int        `json:"ttlSeconds"`
			Envelopes []envelope `json:"envelopes"`
		}
		name := q.PathValue("name")
		x := find(t, name)
		switch err := strict(body, &b); {
		case r.Old:
			http.NotFound(w, nil)
			return
		case err != nil || !watchName.MatchString(name) || b.Silent < 120 || b.Silent > 86400 || !ulid.MatchString(b.MessageID) || len(b.Envelopes) < 1:
			no(w, 400, "validation_failed")
			return
		case x != nil && !mine(k, x):
			no(w, 403, "scope_denied")
			return
		case x == nil && len(r.watches) >= r.WatchMost:
			no(w, 403, "watch_limit")
			return
		}
		if _, was := r.used[b.MessageID]; was {
			no(w, 409, "message_id_used")
			return
		}
		r.used[b.MessageID] = ""
		if x == nil {
			x = &watch{name: name, topic: r.Org + "-" + t.slug, key: k.ID}
			r.watches = append(r.watches, x)
		}
		x.silent, x.message, x.priority, x.envelopes, x.last, x.fired = b.Silent, b.MessageID, b.Priority, b.Envelopes, r.time(), nil
		say(w, 200, map[string]any{"name": name, "silentAfterSeconds": b.Silent, "keysetVersion": r.keyset(t), "rejected": []any{}, "missing": []any{}})
	})
	on("POST /v1/trigger/topics/{topic}/watches/{name}/ping", func(w http.ResponseWriter, q *http.Request, k *Key, t *topic, _ []byte) {
		x := find(t, q.PathValue("name"))
		switch {
		case r.Old:
			http.NotFound(w, nil)
		case x == nil:
			no(w, 404, "watch_not_found")
		case !mine(k, x):
			no(w, 403, "scope_denied")
		default:
			x.last = r.time()
			say(w, 200, map[string]any{"keysetVersion": r.keyset(t), "fired": x.fired != nil, "firedAt": x.fired})
		}
	})
	on("DELETE /v1/trigger/topics/{topic}/watches/{name}", func(w http.ResponseWriter, q *http.Request, k *Key, t *topic, _ []byte) {
		if x := find(t, q.PathValue("name")); x != nil {
			if !mine(k, x) {
				no(w, 403, "scope_denied")
				return
			}
			r.watches = slices.DeleteFunc(r.watches, func(o *watch) bool { return o == x })
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// ---- the login in the browser
	mux.HandleFunc("POST /v1/cli/login", func(w http.ResponseWriter, q *http.Request) {
		var b struct {
			Client  string         `json:"client"`
			Suggest map[string]any `json:"suggest"`
		}
		_ = json.NewDecoder(q.Body).Decode(&b)
		r.mu.Lock()
		defer r.mu.Unlock()
		l := &login{code: "BCDF-GHJK", state: "pending", suggest: b.Suggest}
		device := "device-" + rand.Text()
		r.logins[device] = l
		say(w, 200, map[string]any{"deviceCode": device, "userCode": l.code, "verificationUri": r.URL + "/cli", "verificationUriComplete": r.URL + "/cli?code=" + l.code, "expiresIn": 600, "interval": 3})
	})
	mux.HandleFunc("POST /v1/cli/login/token", func(w http.ResponseWriter, q *http.Request) {
		var b struct {
			Device string `json:"deviceCode"`
		}
		_ = json.NewDecoder(q.Body).Decode(&b)
		r.mu.Lock()
		defer r.mu.Unlock()
		l := r.logins[b.Device]
		switch {
		case l == nil || l.state == "expired":
			no(w, 410, "expired_token")
		case l.state == "pending":
			say(w, 202, map[string]any{"status": "pending"})
		case l.state == "denied":
			no(w, 403, "access_denied")
		default:
			delete(r.logins, b.Device) // once
			i := slices.IndexFunc(r.keys, func(k *Key) bool { return k.Token == l.token })
			k := r.keys[i]
			var ends any // straight from its database: not the form of the others
			if k.Ends != nil {
				ends = k.Ends.UTC().Format("2006-01-02 15:04:05.999999+00")
			}
			say(w, 200, map[string]any{"status": "approved", "token": k.Token, "org": map[string]any{"id": "org", "slug": r.Org, "name": r.Org},
				"key": map[string]any{"id": k.ID, "name": k.Name, "scopes": []string{}, "expiresAt": ends}})
		}
	})

	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.calls = append(r.calls, q.Method+" "+q.URL.Path)
		fail := r.fail
		r.mu.Unlock()
		if fail != nil {
			if status, code, retry := fail(q.Method, q.URL.Path); status != 0 {
				if retry != "" {
					w.Header().Set("Retry-After", retry)
				}
				no(w, status, code)
				return
			}
		}
		mux.ServeHTTP(w, q)
	})
}

// dead says whether a key, or its parent, does not work any more.
func (r *Relay) dead(k *Key) bool {
	if k.Revoked || k.Ends != nil && !r.time().Before(*k.Ends) {
		return true
	}
	for _, p := range r.keys {
		if p.ID == k.Parent && k.Parent != "" {
			return r.dead(p)
		}
	}
	return false
}

// strict reads body, and refuses what the server would not know.
func strict(body []byte, v any, but ...string) error {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(body, &all); err != nil {
		return err
	}
	for _, k := range but {
		delete(all, k)
	}
	rest, _ := json.Marshal(all)
	d := json.NewDecoder(bytes.NewReader(rest))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
