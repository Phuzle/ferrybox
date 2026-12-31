package dns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// cloudflareAPI is where Cloudflare's API is. Nothing a user or a request
// says changes it: the token goes there and nowhere else.
const cloudflareAPI = "https://api.cloudflare.com/client/v4"

// tokenRE is what a Cloudflare token looks like. It goes in a header.
var tokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]{30,200}$`)

// cfIDRE is one of Cloudflare's ids: it goes in a path.
var cfIDRE = regexp.MustCompile(`^[a-f0-9]{1,32}$`)

var errCFRead = errors.New("Cloudflare's answer can't be read")

// cloudflare is one token's zones. Cloudflare keeps one entry for each
// value; ferrybox groups those of one name and type into a record.
type cloudflare struct {
	base   string // cloudflareAPI; tests have a fake
	client *http.Client
	// token is a func so that nothing that prints a cloudflare, with any verb
	// has it.
	token func() string
}

func newCloudflare(base string, token []byte) *cloudflare {
	tok := string(token)
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	t.DisableKeepAlives = true // one is made for each request to ferrybox
	return &cloudflare{base: base, token: func() string { return tok }, client: &http.Client{Transport: t, Timeout: time.Minute,
		// The token never follows a redirect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *cloudflare) Provider() string { return KindCloudflare }

type cfInfo struct {
	TotalCount *int `json:"total_count"`
}

// do sends one request, once. The error is an errMaybe when the request may
// have been carried out though the answer does not say so.
func (c *cloudflare) do(ctx context.Context, method, path string, body, result any) (cfInfo, error) {
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return cfInfo{}, err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, in)
	if err != nil {
		return cfInfo{}, errors.New("the request to Cloudflare could not be made")
	}
	req.Header.Set("Authorization", "Bearer "+c.token())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ferrybox")
	req.GetBody = nil // net/http can't send it a second time by itself
	resp, err := c.client.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return cfInfo{}, c.clean("Cloudflare can't be reached", err.Error())
		}
		return cfInfo{}, errMaybe{c.clean("Cloudflare did not answer", err.Error())}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return cfInfo{}, errMaybe{c.clean("Cloudflare's answer broke off", err.Error())}
	}
	var out struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Chain   []struct {
				Message string `json:"message"`
			} `json:"error_chain"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
		Info   cfInfo          `json:"result_info"`
	}
	bad := json.Unmarshal(b, &out)
	var said []string
	for _, e := range out.Errors {
		m := e.Message
		for _, x := range e.Chain {
			m += ": " + x.Message
		}
		said = append(said, fmt.Sprintf("%s (%d)", m, e.Code))
	}
	text := strings.Join(said, "; ")
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout:
		return cfInfo{}, errMaybe{c.clean(fmt.Sprintf("Cloudflare answered %d", resp.StatusCode), text)}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return cfInfo{}, fmt.Errorf("%w (is it for this zone, with Zone Read and DNS Edit?): %w", ErrToken, c.clean("Cloudflare says", text))
	case resp.StatusCode >= 300:
		return cfInfo{}, c.clean(fmt.Sprintf("Cloudflare refused it (%d)", resp.StatusCode), text)
	case bad != nil:
		return cfInfo{}, errMaybe{errCFRead}
	case !out.Success:
		return cfInfo{}, c.clean("Cloudflare refused it", text)
	}
	if result != nil {
		if err := json.Unmarshal(out.Result, result); err != nil {
			return cfInfo{}, errMaybe{errCFRead}
		}
	}
	return out.Info, nil
}

// clean makes an error of what Cloudflare (or the network) said, without the
// token, whatever they said.
func (c *cloudflare) clean(what, said string) error {
	if tok := c.token(); tok != "" { // tokenRE: no escaping changes it
		said = strings.ReplaceAll(said, tok, "(hidden)")
	}
	if said = clip(strings.TrimSpace(said), 300); said == "" {
		return errors.New(what)
	}
	return errors.New(what + ": " + said)
}

// pages reads a whole list. A list that changed while it was read (or lost a
// page) is an error: a record missing from it would look free to make.
func (c *cloudflare) pages(ctx context.Context, path string, per int, add func(json.RawMessage) error) error {
	seen, total := 0, 0
	for page := 1; page == 1 || seen < total; page++ {
		var list []json.RawMessage
		info, err := c.do(ctx, http.MethodGet, path+"?per_page="+strconv.Itoa(per)+"&page="+strconv.Itoa(page), nil, &list)
		if err != nil {
			var m errMaybe
			if errors.As(err, &m) {
				return m.err // a read: nothing was done
			}
			return err
		}
		if info.TotalCount == nil {
			return errors.New("Cloudflare did not say how long its list is")
		}
		if page > 1 && *info.TotalCount != total {
			return errors.New("the list at Cloudflare changed while ferrybox read it; try again")
		}
		total = *info.TotalCount
		for _, r := range list {
			if err := add(r); err != nil {
				return err
			}
		}
		seen += len(list)
		if len(list) == 0 {
			break
		}
	}
	if seen != total {
		return errors.New("Cloudflare's list is not complete; try again")
	}
	return nil
}

func (c *cloudflare) Zones(ctx context.Context) ([]apps.Zone, error) {
	var out []apps.Zone
	err := c.pages(ctx, "/zones", 50, func(raw json.RawMessage) error {
		var z struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
			Type   string `json:"type"`
		}
		if err := json.Unmarshal(raw, &z); err != nil || !cfIDRE.MatchString(z.ID) {
			return errCFRead
		}
		zone := apps.Zone{ID: z.ID, Name: strings.ToLower(z.Name), Provider: KindCloudflare}
		switch {
		case z.Status != "active":
			zone.Note = "Not active at Cloudflare yet (" + clip(z.Status, 20) + "): the domain still uses other name servers."
		case z.Type != "" && z.Type != "full":
			zone.Note = "Cloudflare does not serve this zone by itself (" + clip(z.Type, 20) + ")."
		}
		out = append(out, zone)
		return nil
	})
	return out, err
}

// cfEntry is one entry of Cloudflare's.
type cfEntry struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Content  string   `json:"content"`
	TTL      int      `json:"ttl"`
	Proxied  bool     `json:"proxied"`
	Priority *int     `json:"priority"`
	Comment  *string  `json:"comment"`
	Tags     []string `json:"tags"`
	// all is the entry as Cloudflare sent it.
	all map[string]any
}

func (e *cfEntry) UnmarshalJSON(b []byte) error {
	type plain cfEntry
	if err := json.Unmarshal(b, (*plain)(e)); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(&e.all)
}

func (e cfEntry) MarshalJSON() ([]byte, error) { return json.Marshal(e.all) }

// cfKnown are the fields ferrybox writes back; cfAside say nothing about the
// record itself (when it was changed, what it could be).
var (
	cfKnown = []string{"id", "name", "type", "content", "ttl", "proxied", "priority", "comment", "tags"}
	cfAside = []string{"created_on", "modified_on", "comment_modified_on", "tags_modified_on", "proxiable", "meta", "zone_id", "zone_name", "locked"}
)

// zero: a setting that is off says nothing.
func zero(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return v == ""
	case json.Number:
		return v == "0"
	case []any:
		return len(v) == 0
	case map[string]any:
		for _, x := range v {
			if !zero(x) {
				return false
			}
		}
		return true
	}
	return false
}

// value is the entry's value as ferrybox shows it; why says why it can't be
// written back.
func (e *cfEntry) value() (v, why string) {
	content := e.Content
	switch e.Type {
	case "MX":
		if e.Priority == nil {
			return content, "Its priority is missing."
		}
		content = strconv.Itoa(*e.Priority) + " " + content
	case "TXT":
		if strings.HasPrefix(content, `"`) {
			t, ok := unquoteText(content, false)
			if !ok {
				return content, "Its text is written in a way ferrybox does not read."
			}
			content = t
		}
	}
	if !writable[e.Type] {
		return content, "ferrybox only shows " + clip(e.Type, 10) + " records."
	}
	v, err := cleanValue(e.Type, content)
	if err != nil {
		return content, "Its value is written in a way ferrybox does not read."
	}
	for _, k := range sortedKeys(e.all) {
		if !slices.Contains(cfKnown, k) && !slices.Contains(cfAside, k) && !zero(e.all[k]) {
			return v, "It has a setting that ferrybox does not write: " + clip(k, 40) + "."
		}
	}
	return v, ""
}

func (c *cloudflare) Records(ctx context.Context, zone apps.Zone) ([]apps.Record, error) {
	if !cfIDRE.MatchString(zone.ID) {
		return nil, fmt.Errorf("%w: zone id", ErrBad)
	}
	type key struct{ name, typ string }
	groups := map[key][]cfEntry{}
	var keys []key
	err := c.pages(ctx, "/zones/"+zone.ID+"/dns_records", 1000, func(raw json.RawMessage) error {
		var e cfEntry
		if err := json.Unmarshal(raw, &e); err != nil || !cfIDRE.MatchString(e.ID) {
			return errCFRead
		}
		k := key{strings.ToLower(e.Name), e.Type}
		if groups[k] == nil {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]apps.Record, 0, len(keys))
	for _, k := range keys {
		es := groups[k]
		slices.SortFunc(es, func(a, b cfEntry) int { return strings.Compare(a.ID, b.ID) })
		out = append(out, cfRecordOf(zone, k.name, k.typ, es))
	}
	order(zone.Name, out)
	return out, nil
}

func cfRecordOf(zone apps.Zone, name, typ string, es []cfEntry) apps.Record {
	r := apps.Record{Name: name, Type: typ, TTL: es[0].TTL, Proxied: es[0].Proxied, Values: []string{}}
	note := func(why string) {
		if r.ReadOnly == "" {
			r.ReadOnly = why
		}
	}
	if typ == "SOA" || typ == "NS" && name == zone.Name {
		note("The zone's own name servers: ferrybox never changes them.")
	}
	if n, err := cleanName(name); err != nil || n != name {
		note("Its name has characters ferrybox does not write.")
	}
	sums := make([]map[string]any, 0, len(es))
	for i := range es {
		e := &es[i]
		v, why := e.value()
		if why != "" {
			note(why)
		}
		if slices.Contains(r.Values, v) {
			note("It has the same value twice.")
		}
		r.Values = append(r.Values, v)
		if e.TTL != r.TTL || e.Proxied != r.Proxied {
			note("Its values have different settings (TTL or proxy).")
		}
		m := map[string]any{}
		for k, x := range e.all {
			if !slices.Contains(cfAside, k) {
				m[k] = x
			}
		}
		sums = append(sums, m)
	}
	slices.Sort(r.Values)
	r.Sum = sumOf(sums)
	r.Raw, _ = json.Marshal(es)
	return r
}

// fits: Cloudflare takes a TTL of 60 to 86400 or automatic, and a proxied
// record is always automatic.
func (c *cloudflare) fits(want, was *apps.Record) error {
	if want.Proxied {
		if want.Type != "A" && want.Type != "AAAA" && want.Type != "CNAME" {
			return fmt.Errorf("%w: only A, AAAA and CNAME can go through Cloudflare's proxy", ErrBad)
		}
		want.TTL = AutoTTL
	}
	return checkTTL(want.TTL, was)
}

// cfBatch is one POST …/dns_records/batch: Cloudflare does the deletes, then
// the patches, then the posts, all or none.
type cfBatch struct {
	Deletes []cfDelete       `json:"deletes,omitempty"`
	Patches []map[string]any `json:"patches,omitempty"`
	Posts   []map[string]any `json:"posts,omitempty"`
}

type cfDelete struct {
	ID string `json:"id"`
}

// cfContent puts a value in m as Cloudflare takes it, an MX's priority apart.
func cfContent(typ, value string, m map[string]any) {
	switch typ {
	case "TXT":
		value = quoteText(value)
	case "MX":
		p, host, _ := strings.Cut(value, " ")
		n, _ := strconv.Atoi(p)
		m["priority"], value = n, host
	}
	m["content"] = value
}

func cfProxiable(typ string) bool { return typ == "A" || typ == "AAAA" || typ == "CNAME" }

// cfPlan is what turns the entries of now into want. Entries that stay as
// they are are not in it.
func cfPlan(now, want *apps.Record) (cfBatch, error) {
	var b cfBatch
	var have []cfEntry
	if now != nil {
		if err := json.Unmarshal(now.Raw, &have); err != nil {
			return b, errors.New("the record as Cloudflare sent it can't be read")
		}
	}
	if want == nil || now != nil && now.Type != want.Type {
		for _, e := range have {
			b.Deletes = append(b.Deletes, cfDelete{e.ID})
		}
		have = nil
		if want == nil {
			return b, nil
		}
	}
	if want.Raw != nil {
		return cfBack(b, have, want)
	}
	patch := func(e cfEntry, value string) {
		m := map[string]any{}
		if v, _ := e.value(); v != value {
			cfContent(want.Type, value, m)
		}
		if e.TTL != want.TTL {
			m["ttl"] = want.TTL
		}
		if e.Proxied != want.Proxied {
			m["proxied"] = want.Proxied
		}
		if len(m) > 0 {
			m["id"] = e.ID
			b.Patches = append(b.Patches, m)
		}
	}
	// Those whose value stays first; then a value that goes gives its entry
	// to one that comes, so its comment and tags stay.
	var open []string
	for _, v := range want.Values {
		i := slices.IndexFunc(have, func(e cfEntry) bool { x, _ := e.value(); return x == v })
		if i < 0 {
			open = append(open, v)
			continue
		}
		patch(have[i], v)
		have = slices.Delete(have, i, i+1)
	}
	for _, v := range open {
		if len(have) > 0 {
			patch(have[0], v)
			have = have[1:]
			continue
		}
		m := map[string]any{"name": want.Name, "type": want.Type, "ttl": want.TTL}
		cfContent(want.Type, v, m)
		if cfProxiable(want.Type) {
			m["proxied"] = want.Proxied
		}
		b.Posts = append(b.Posts, m)
	}
	for _, e := range have {
		b.Deletes = append(b.Deletes, cfDelete{e.ID})
	}
	return b, nil
}

// cfBack is cfPlan for a way back: want.Raw is what was there, and each entry
// gets exactly that again: by its id while it is there, else as a new one
// with the old comment and tags.
func cfBack(b cfBatch, have []cfEntry, want *apps.Record) (cfBatch, error) {
	var old []cfEntry
	if err := json.Unmarshal(want.Raw, &old); err != nil || len(old) == 0 {
		return b, errors.New("what was there before can't be read")
	}
	for _, o := range old {
		m := map[string]any{"content": o.Content, "ttl": o.TTL}
		if cfProxiable(o.Type) {
			m["proxied"] = o.Proxied
		}
		if o.Priority != nil {
			m["priority"] = *o.Priority
		}
		if i := slices.IndexFunc(have, func(e cfEntry) bool { return e.ID == o.ID }); i >= 0 {
			e := have[i]
			have = slices.Delete(have, i, i+1)
			if e.Content != o.Content || e.TTL != o.TTL || e.Proxied != o.Proxied || !equalPtr(e.Priority, o.Priority) {
				m["id"] = o.ID
				b.Patches = append(b.Patches, m)
			}
			continue
		}
		m["name"], m["type"] = o.Name, o.Type
		if o.Comment != nil && *o.Comment != "" {
			m["comment"] = *o.Comment
		}
		if len(o.Tags) > 0 {
			m["tags"] = o.Tags
		}
		b.Posts = append(b.Posts, m)
	}
	for _, e := range have {
		b.Deletes = append(b.Deletes, cfDelete{e.ID})
	}
	return b, nil
}

func equalPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (c *cloudflare) Set(ctx context.Context, zone apps.Zone, was *apps.Record, want apps.Record) error {
	return c.write(ctx, zone, was, &want)
}

func (c *cloudflare) Delete(ctx context.Context, zone apps.Zone, r apps.Record) error {
	return c.write(ctx, zone, &r, nil)
}

// write reads the zone, compares, and sends one batch. Cloudflare has no
// "only if it is still like this": a change by someone else in the moment
// between the two is seen only when the caller looks again.
func (c *cloudflare) write(ctx context.Context, zone apps.Zone, was, want *apps.Record) error {
	if err := guard(zone, was, want); err != nil {
		return err
	}
	if want != nil && want.Raw == nil {
		if err := c.fits(want, was); err != nil {
			return err
		}
	}
	records, err := c.Records(ctx, zone)
	if err != nil {
		return err
	}
	now, err := compare(records, was, want)
	if err != nil {
		return err
	}
	b, err := cfPlan(now, want)
	if err != nil {
		return err
	}
	if len(b.Deletes)+len(b.Patches)+len(b.Posts) == 0 {
		return ErrSame
	}
	_, err = c.do(ctx, http.MethodPost, "/zones/"+zone.ID+"/dns_records/batch", b, nil)
	return err
}
