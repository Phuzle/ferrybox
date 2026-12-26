package send

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Relay takes messages that are encrypted for each phone, and cannot read
// them. Its formats are in its docs/crypto-spec.md (sections 3, 4 and 6) and
// docs/api-spec.md.

const (
	relayPhones = 50   // envelopes in one request
	relayText   = 2048 // bytes of a message before it is encrypted
	relayKeep   = 24 * time.Hour
)

var b64 = base64.RawURLEncoding

type relay struct {
	server, key, topic string
}

func relayOf(c Channel) relay {
	r := relay{server: strings.TrimRight(c.URL, "/"), key: c.Secret}
	if c.Relay != nil {
		r.topic = c.Relay.Topic
	}
	return r
}

// phone is who a message is for.
type phone struct {
	Device string `json:"deviceId"`
	ID     string `json:"idPub"`   // Ed25519: who it is
	Key    string `json:"encPub"`  // X25519: what is encrypted to
	Bound  string `json:"bindSig"` // the first one's word for the second
}

type phones struct {
	Topic string `json:"topicId"`
	// Keyset changes with the phones and their keys.
	Keyset keyset  `json:"keysetVersion"`
	Phones []phone `json:"recipients"`
}

// keyset is opaque: a text, or a number.
type keyset string

func (k *keyset) UnmarshalJSON(b []byte) error {
	*k = keyset(bytes.Trim(b, `"`))
	return nil
}

type envelope struct {
	Device string `json:"deviceId"`
	Enc    string `json:"enc"`
	Text   string `json:"ct"`
}

// relayMessage is what a phone reads.
type relayMessage struct {
	V        int      `json:"v"`
	ID       string   `json:"id"`
	At       int64    `json:"ts,omitempty"`
	Title    string   `json:"title"`
	Body     string   `json:"body,omitempty"`
	Priority string   `json:"priority"`
	Tags     []string `json:"tags,omitempty"`
	Icon     string   `json:"icon,omitempty"`
	Group    string   `json:"group,omitempty"`
}

// real says whether a phone's keys belong to it, so that nobody on the way
// can put in one of their own for it.
func (p phone) real() bool {
	id, err := b64.DecodeString(p.ID)
	sig, err2 := b64.DecodeString(p.Bound)
	if err != nil || err2 != nil || len(id) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	sum := sha256.Sum256(id)
	return p.Device == b64.EncodeToString(sum[:16]) && ed25519.Verify(id, []byte("relay-bind-v1\n"+p.Key+"\n"+p.ID), sig)
}

// seal encrypts text for p.
func (p phone) seal(message, topic string, text []byte) (envelope, error) {
	raw, err := b64.DecodeString(p.Key)
	if err != nil {
		return envelope{}, err
	}
	pub, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return envelope{}, err
	}
	key, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		return envelope{}, err
	}
	// It opens only as this message, for this phone and topic.
	info := []byte("relay/v1\x00" + p.Device + "\x00" + message + "\x00" + topic)
	enc, sender, err := hpke.NewSender(key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), info)
	if err != nil {
		return envelope{}, err
	}
	sealed, err := sender.Seal(nil, text)
	if err != nil {
		return envelope{}, err
	}
	return envelope{p.Device, b64.EncodeToString(enc), b64.EncodeToString(sealed)}, nil
}

func (m Message) priority() string {
	switch {
	case m.Tone == OK:
		return "low"
	case m.Urgent:
		return "urgent"
	case m.Tone == Bad:
		return "high"
	}
	return "default"
}

// text is m as a phone reads it, short enough. Without a time when it is not
// known when it will be sent.
func (m Message) text(id string, timed bool) []byte {
	out := relayMessage{V: 1, ID: id, Title: cut(m.Title, 120), Body: cut(m.Body, 1000), Priority: m.priority(), Group: cut(cmp.Or(m.Host, "ferrybox"), 60)}
	out.Icon = map[string]string{Bad: "error", Warn: "alert", OK: "success"}[m.Tone]
	if m.Host != "" && !strings.Contains(m.Title, m.Host) {
		out.Title = cut(m.Host+": "+m.Title, 120)
	}
	if timed && !m.At.IsZero() {
		out.At = m.At.Unix()
	}
	for {
		b := asJSON(out)
		if len(b) <= relayText || out.Body == "" {
			return b
		}
		out.Body = cut(out.Body, len([]rune(out.Body))*3/4)
	}
}

// RelayCall calls a route of a Relay server. key is "" where none is needed.
// status is that of the answer, code Relay's own word for an error. err is
// only for an answer that did not come.
func RelayCall(ctx context.Context, server, key, method, path string, in, out any) (status int, code string, header http.Header, err error) {
	h := http.Header{}
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return relayCall(ctx, strings.TrimRight(server, "/")+path, h, method, in, out)
}

func relayCall(ctx context.Context, address string, h http.Header, method string, in, out any) (int, string, http.Header, error) {
	var body []byte
	if in != nil {
		body = asJSON(in)
	}
	status, header, answer, err := call(ctx, method, address, h, body, relayMost)
	if err != nil {
		return 0, "", nil, err
	}
	if status < 200 || status > 299 {
		var no struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(answer, &no)
		return status, line(no.Code, 60), header, nil
	}
	if out != nil && json.Unmarshal(answer, out) != nil {
		return 0, "", nil, later("Relay's answer cannot be read")
	}
	return status, "", header, nil
}

func (r relay) call(ctx context.Context, method, path string, in, out any, once string) error {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+r.key)
	if once != "" {
		h.Set("Idempotency-Key", once)
	}
	status, code, header, err := relayCall(ctx, r.server+path, h, method, in, out)
	if err != nil || status >= 200 && status < 300 {
		return err
	}
	return relayRefused(status, code, header)
}

// RelayRefused is a status of RelayCall in words.
func RelayRefused(status int, code string, header http.Header) error {
	return relayRefused(status, code, header)
}

func relayRefused(status int, code string, header http.Header) error {
	why := ""
	switch {
	case status == http.StatusUnauthorized:
		why = "Relay does not accept this key any more. It ended, or was taken back"
	case code == "org_suspended":
		why = "Relay has suspended this organisation"
	case code == "watch_limit":
		why = "Your plan at Relay has no room for one more watched server"
	case code == "api_key_limit":
		why = "Your plan at Relay has no room for one more key"
	case code == "quota_exceeded":
		why = "Relay's limit of messages for today is reached"
	case code == "watch_not_found":
		return &gone{problem{text: "Relay has no such watch"}}
	case status == http.StatusForbidden:
		why = "This key may not do that at Relay"
	case status == http.StatusNotFound:
		why = "The topic is gone at Relay"
	case status == http.StatusConflict:
		why = "Relay has this message already"
	}
	return refused("Relay", status, header, why, true)
}

// gone is a watch that Relay does not have.
type gone struct{ problem }

func (r relay) phones(ctx context.Context) (phones, error) {
	var out phones
	if err := r.call(ctx, http.MethodGet, "/v1/trigger/recipients?topic="+url.QueryEscape(r.topic), nil, &out, ""); err != nil {
		return out, err
	}
	all := len(out.Phones)
	if all == 0 {
		return out, later("No phone is paired with this topic yet")
	}
	out.Phones = slices.DeleteFunc(out.Phones, func(p phone) bool { return !p.real() })
	if len(out.Phones) == 0 {
		return out, later("Relay gave keys that do not belong to your phones, so nothing was sent")
	}
	return out, nil
}

func (p phones) seal(id string, text []byte) []envelope {
	var out []envelope
	for _, one := range p.Phones {
		if e, err := one.seal(id, p.Topic, text); err == nil {
			out = append(out, e)
		}
	}
	return out
}

// send sends m to every phone of the topic, and once more to those that
// joined meanwhile.
func (r relay) send(ctx context.Context, m Message) error {
	to, err := r.phones(ctx)
	if err != nil {
		return err
	}
	taken, tried, again := 0, map[string]bool{}, false
	for n := 0; len(to.Phones) > 0 && n < 6; n++ {
		part := to
		part.Phones = to.Phones[:min(len(to.Phones), relayPhones)]
		to.Phones = to.Phones[len(part.Phones):]
		// The same for each try of the same message: Relay takes it once.
		id := ulid(m.At, m.ID+string(rune('0'+n)))
		in := map[string]any{"topic": r.topic, "messageId": id, "priority": m.priority(), "ttlSeconds": int(relayKeep.Seconds()), "envelopes": part.seal(id, m.text(id, true))}
		if m.Key != "" {
			in["collapseKey"] = token(m.Key)
		}
		var out struct {
			Accepted int      `json:"accepted"`
			Missing  []string `json:"missing"`
		}
		if err := r.call(ctx, http.MethodPost, "/v1/trigger", in, &out, id); err != nil {
			if taken > 0 {
				return nil // some phone has it, and a new try would tell that one twice
			}
			return err
		}
		taken += out.Accepted
		for _, p := range part.Phones {
			tried[p.Device] = true
		}
		if len(to.Phones) > 0 || again || !slices.ContainsFunc(out.Missing, func(d string) bool { return !tried[d] }) {
			continue
		}
		again = true
		if fresh, err := r.phones(ctx); err == nil {
			fresh.Phones = slices.DeleteFunc(fresh.Phones, func(p phone) bool { return tried[p.Device] })
			to = fresh
		}
	}
	if taken == 0 {
		return later("Relay has no phone that takes the message")
	}
	return nil
}

// ---- watches

// watch is what is known of one that this program keeps.
type watch struct {
	about  string // what its message says
	keyset keyset // the phones it is encrypted for
	back   *Message
}

var watches = struct {
	sync.Mutex
	m map[string]*watch
}{m: map[string]*watch{}}

func (r relay) watch(name string) string {
	return "/v1/trigger/topics/" + url.PathEscape(r.topic) + "/watches/" + url.PathEscape(name)
}

func (r relay) known(name string) string {
	return token(r.server + "\n" + r.topic + "\n" + r.key + "\n" + name)
}

// Alive keeps a Relay watch: Relay sends m when nobody called Alive for
// after. It is called once a minute. It makes the watch when there is none,
// encrypts its message anew when the phones changed, and when it was sent,
// tells the phones that the server is back.
func Alive(ctx context.Context, c Channel, name string, after time.Duration, m Message) error {
	if c.Kind != Relay {
		return never("Only Relay tells when a server goes silent")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	m = m.clean()
	r := relayOf(c)
	id := r.known(name)
	about := token(strings.Join([]string{after.String(), m.Host, m.Title, m.Body, m.Tone, m.priority()}, "\n"))
	watches.Lock()
	w := watches.m[id]
	if w == nil {
		w = &watch{}
		watches.m[id] = w
	}
	was := *w
	watches.Unlock()
	keep := func(w watch) {
		watches.Lock()
		defer watches.Unlock()
		if watches.m[id] != nil { // else it was forgotten meanwhile
			*watches.m[id] = w
		}
	}

	var ping struct {
		Keyset keyset    `json:"keysetVersion"`
		Fired  bool      `json:"fired"`
		At     time.Time `json:"firedAt"`
	}
	err := r.call(ctx, http.MethodPost, r.watch(name)+"/ping", nil, &ping, "")
	if _, none := err.(*gone); err != nil && !none {
		return err
	} else if none {
		ping.Keyset = ""
	}
	if ping.Fired {
		was.back = &Message{ID: "back " + name + " " + ping.At.UTC().Format(time.RFC3339), Tone: OK, Host: m.Host, Title: "It is back", At: time.Now(), Key: m.Key,
			Body: "This server checks in again. Before, it was silent for more than " + minutes(after) + "."}
	}
	if err != nil || ping.Fired || ping.Keyset != was.keyset || about != was.about {
		sealed, err := r.put(ctx, name, after, m)
		if err != nil {
			keep(was)
			return err
		}
		was.about, was.keyset = about, sealed
	}
	if was.back != nil {
		if err := r.send(ctx, *was.back); err != nil {
			keep(was) // with the next one
			return err
		}
		was.back = nil
	}
	keep(was)
	return nil
}

func minutes(d time.Duration) string {
	if d == time.Minute {
		return "a minute"
	}
	return strings.TrimSuffix(d.Round(time.Minute).String(), "m0s") + " minutes"
}

// put makes a watch, or puts a new message into it.
func (r relay) put(ctx context.Context, name string, after time.Duration, m Message) (keyset, error) {
	to, err := r.phones(ctx)
	if err != nil {
		return "", err
	}
	to.Phones = to.Phones[:min(len(to.Phones), relayPhones)]
	id := ulid(time.Now(), "")
	in := map[string]any{"silentAfterSeconds": int(min(max(after, 2*time.Minute), 24*time.Hour).Seconds()), "messageId": id, "priority": m.priority(),
		"ttlSeconds": int(relayKeep.Seconds()), "envelopes": to.seal(id, m.text(id, false))}
	// The answer's keyset may be newer than what was encrypted for: then the
	// next ping says so.
	return to.Keyset, r.call(ctx, http.MethodPut, r.watch(name), in, nil, "")
}

// Forget ends a watch, without a message.
func Forget(ctx context.Context, c Channel, name string) error {
	if c.Kind != Relay {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r := relayOf(c)
	watches.Lock()
	delete(watches.m, r.known(name))
	watches.Unlock()
	err := r.call(ctx, http.MethodDelete, r.watch(name), nil, nil, "")
	if _, none := err.(*gone); none {
		return nil
	}
	return err
}

// Fired are the watches of a topic that Relay has told of because nobody
// called Alive, by name, and since when.
func Fired(ctx context.Context, c Channel) (map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r := relayOf(c)
	type item struct {
		Name string     `json:"name"`
		At   *time.Time `json:"firedAt"`
	}
	var out json.RawMessage
	if err := r.call(ctx, http.MethodGet, "/v1/trigger/topics/"+url.PathEscape(r.topic)+"/watches", nil, &out, ""); err != nil {
		return nil, err
	}
	var list []item
	if json.Unmarshal(out, &list) != nil { // Relay's lists are in "data"
		var in struct {
			Data    []item `json:"data"`
			Watches []item `json:"watches"`
		}
		_ = json.Unmarshal(out, &in)
		list = append(in.Data, in.Watches...)
	}
	fired := map[string]time.Time{}
	for _, w := range list {
		if w.At != nil {
			fired[w.Name] = *w.At
		}
	}
	return fired, nil
}

// ulid is a message's number as Relay has them: the time and 80 bits. They
// come from about, or by chance when that is "".
func ulid(at time.Time, about string) string {
	var b [16]byte
	if at.IsZero() || at.Unix() < 0 {
		at = time.Unix(0, 0)
	}
	binary.BigEndian.PutUint64(b[:8], uint64(at.UnixMilli())<<16)
	if about == "" {
		_, _ = rand.Read(b[6:])
	} else {
		sum := sha256.Sum256([]byte("ferrybox message\x00" + about))
		copy(b[6:], sum[:10])
	}
	const letters = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	out := make([]byte, 26)
	hi, lo := binary.BigEndian.Uint64(b[:8]), binary.BigEndian.Uint64(b[8:])
	for i := 25; i >= 0; i-- {
		out[i] = letters[lo&31]
		lo = lo>>5 | hi<<59
		hi >>= 5
	}
	return string(out)
}
