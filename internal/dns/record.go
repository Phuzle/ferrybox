package dns

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Errors of a change, besides apps.ErrExists and apps.ErrChanged.
var (
	// ErrBad: a name, value or TTL that ferrybox does not write.
	ErrBad = errors.New("not allowed")
	// ErrProtected: the zone's own NS records and SOA. No yes changes them
	// here: a mistake takes the whole domain off the internet.
	ErrProtected = errors.New("ferrybox never changes a zone's own name servers (NS) or its SOA")
	// ErrReadOnly: the record could not be written back exactly.
	ErrReadOnly = errors.New("ferrybox only shows this record")
	// ErrSame: the change would change nothing.
	ErrSame = errors.New("the record is like that already")
	// ErrNotOurs: this needs a person's yes.
	ErrNotOurs = errors.New("a person has to say yes to this: by itself ferrybox changes only records it made, and never MX, TXT or NS")
	// ErrToken: the provider refuses the token.
	ErrToken = errors.New("Cloudflare refuses the token")
)

// errMaybe marks a write whose answer never came or says nothing: it may
// have been done.
type errMaybe struct{ err error }

func (e errMaybe) Error() string { return e.err.Error() }
func (e errMaybe) Unwrap() error { return e.err }

// AutoTTL is Cloudflare's "automatic".
const AutoTTL = 1

const (
	minTTL    = 60
	maxTTL    = 86400
	maxValues = 50
	maxText   = 2048
)

// writable are the types ferrybox changes; the others are shown.
var writable = map[string]bool{"A": true, "AAAA": true, "CNAME": true, "TXT": true, "MX": true, "NS": true}

// careful are the types that need a second yes: mail, proof of ownership
// and whole subdomains hang on them.
var careful = map[string]bool{"MX": true, "TXT": true, "NS": true}

var labelRE = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

// cleanHost gives a name in the one form ferrybox uses: lower case, no dot
// at the end.
func cleanHost(name string) (string, error) {
	n := strings.ToLower(strings.TrimSuffix(name, "."))
	if n == "" || len(n) > 253 {
		return "", fmt.Errorf("%w: a name is 1 to 253 characters", ErrBad)
	}
	for _, l := range strings.Split(n, ".") {
		if !labelRE.MatchString(l) {
			return "", fmt.Errorf("%w: %q is not a name ferrybox writes: letters a to z, digits, \"-\", \"_\" and \".\"; other letters as punycode (xn--...)", ErrBad, clip(name, 80))
		}
	}
	return n, nil
}

// cleanName is cleanHost for a record's name, which may begin with "*.".
func cleanName(name string) (string, error) {
	if rest, ok := strings.CutPrefix(name, "*."); ok {
		n, err := cleanHost(rest)
		return "*." + n, err
	}
	return cleanHost(name)
}

// cleanValue gives a value of typ in the form ferrybox shows and compares.
func cleanValue(typ, v string) (string, error) {
	switch typ {
	case "A", "AAAA":
		a, err := netip.ParseAddr(strings.TrimSpace(v))
		if err != nil || a.Is4() != (typ == "A") || a.Is4In6() || a.Zone() != "" {
			return "", fmt.Errorf("%w: %q is not an %s address", ErrBad, clip(v, 80), map[string]string{"A": "IPv4", "AAAA": "IPv6"}[typ])
		}
		return a.String(), nil
	case "CNAME", "NS":
		return cleanHost(strings.TrimSpace(v))
	case "MX":
		f := strings.Fields(v)
		if len(f) != 2 {
			return "", fmt.Errorf("%w: a mail server is a priority and a name, like 10 mail.example.com", ErrBad)
		}
		p, err := strconv.ParseUint(f[0], 10, 16)
		if err != nil {
			return "", fmt.Errorf("%w: the priority of a mail server is 0 to 65535", ErrBad)
		}
		host := f[1]
		if host != "." { // "0 .": takes no mail
			if host, err = cleanHost(host); err != nil {
				return "", err
			}
		}
		return strconv.FormatUint(p, 10) + " " + host, nil
	case "TXT":
		if v == "" || len(v) > maxText || !printable(v) {
			return "", fmt.Errorf("%w: a text is 1 to %d plain characters, without line breaks", ErrBad, maxText)
		}
		return v, nil
	}
	return "", fmt.Errorf("%w: ferrybox does not write %s records", ErrReadOnly, clip(typ, 10))
}

func printable(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e }) < 0
}

// cleanWant checks a record that a request asks for.
func cleanWant(want apps.Record) (apps.Record, error) {
	r := apps.Record{Type: want.Type, TTL: want.TTL, Proxied: want.Proxied}
	var err error
	if r.Name, err = cleanName(want.Name); err != nil {
		return r, err
	}
	if len(want.Values) == 0 || len(want.Values) > maxValues {
		return r, fmt.Errorf("%w: a record has 1 to %d values", ErrBad, maxValues)
	}
	for _, v := range want.Values {
		c, err := cleanValue(want.Type, v)
		if err != nil {
			return r, err
		}
		if slices.Contains(r.Values, c) {
			return r, fmt.Errorf("%w: %s is there twice", ErrBad, clip(c, 80))
		}
		r.Values = append(r.Values, c)
	}
	if r.Type == "CNAME" && len(r.Values) > 1 {
		return r, fmt.Errorf("%w: a CNAME has one value", ErrBad)
	}
	if r.Type == "CNAME" && r.Values[0] == r.Name {
		return r, fmt.Errorf("%w: a CNAME can't lead to itself", ErrBad)
	}
	return r, nil
}

// checkTTL: was is the record that is there now, whose TTL may stay.
func checkTTL(ttl int, was *apps.Record) error {
	if was != nil && was.TTL == ttl || ttl == AutoTTL || ttl >= minTTL && ttl <= maxTTL {
		return nil
	}
	return fmt.Errorf("%w: a TTL is %d to %d seconds", ErrBad, minTTL, maxTTL)
}

// inZone: name is the zone's own or below it.
func inZone(zone, name string) bool { return name == zone || strings.HasSuffix(name, "."+zone) }

// guard refuses what no yes allows, whoever asks: a name outside the zone,
// an SOA, and the zone's own NS. Every way to a write goes through it: the
// plan, and Set and Delete of each provider.
func guard(zone apps.Zone, was, want *apps.Record) error {
	if was == nil && want == nil {
		return fmt.Errorf("%w: say which record", ErrBad)
	}
	for _, r := range []*apps.Record{was, want} {
		if r == nil {
			continue
		}
		name := strings.ToLower(strings.TrimSuffix(r.Name, "."))
		typ := strings.ToUpper(strings.TrimSpace(r.Type))
		if typ == "SOA" || typ == "NS" && name == strings.ToLower(zone.Name) {
			return ErrProtected
		}
		if typ != r.Type || !writable[typ] {
			return fmt.Errorf("%w: ferrybox does not write %s records", ErrReadOnly, clip(r.Type, 10))
		}
		if !inZone(zone.Name, name) {
			return fmt.Errorf("%w: %s is not in %s", ErrBad, clip(r.Name, 80), zone.Name)
		}
	}
	if was != nil && want != nil && was.Name != want.Name {
		return fmt.Errorf("%w: a change keeps the name; make the new one and delete the old one", ErrBad)
	}
	if want != nil && want.Type == "CNAME" && want.Name == zone.Name {
		return fmt.Errorf("%w: a CNAME can't be at the domain's own name; use an A record", ErrBad)
	}
	return nil
}

// at is the record of that name and type. Several (Route 53's routed ones)
// come back as the first, read-only.
func at(records []apps.Record, name, typ string) *apps.Record {
	var found *apps.Record
	for i := range records {
		if records[i].Name != name || records[i].Type != typ {
			continue
		}
		if found != nil {
			if found.ReadOnly == "" {
				found.ReadOnly = "There are several records of this name and type."
			}
			return found
		}
		r := records[i]
		found = &r
	}
	return found
}

// compare looks whether what is there is what the change was planned on:
// apps.ErrExists, apps.ErrChanged or ErrReadOnly when it can't go on. It
// gives the record that is there now (nil when none is expected).
func compare(records []apps.Record, was, want *apps.Record) (*apps.Record, error) {
	var now *apps.Record
	if was != nil {
		now = at(records, was.Name, was.Type)
		if now == nil || !sameAs(*now, *was) {
			return nil, apps.ErrChanged
		}
		if now.ReadOnly != "" {
			return nil, fmt.Errorf("%w: %s", ErrReadOnly, now.ReadOnly)
		}
	}
	if want == nil {
		return now, nil
	}
	if was == nil || was.Type != want.Type {
		if at(records, want.Name, want.Type) != nil {
			return nil, apps.ErrExists
		}
	}
	for _, r := range records {
		if r.Name != want.Name || was != nil && r.Type == was.Type {
			continue
		}
		if r.Type == "CNAME" {
			return nil, fmt.Errorf("%w: %s is a CNAME to %s, and nothing can be beside a CNAME", apps.ErrExists, r.Name, strings.Join(r.Values, " "))
		}
		if want.Type == "CNAME" {
			return nil, fmt.Errorf("%w: %s has a record of type %s, and nothing can be beside a CNAME", apps.ErrExists, r.Name, r.Type)
		}
	}
	return now, nil
}

// sameAs: now is the record was speaks of: by its sum, or without one by
// all its fields.
func sameAs(now, was apps.Record) bool {
	if was.Sum != "" {
		return now.Sum == was.Sum
	}
	return like(now, was)
}

// like: both say the same (name, type, values in any order, TTL, proxy).
func like(a, b apps.Record) bool {
	return a.Name == b.Name && a.Type == b.Type && a.TTL == b.TTL && a.Proxied == b.Proxied && slices.Equal(sorted(a.Values), sorted(b.Values))
}

func sorted(v []string) []string {
	s := slices.Clone(v)
	slices.Sort(s)
	return s
}

// sumOf is the fingerprint of what a provider said.
func sumOf(v any) string {
	b, _ := json.Marshal(v) // maps are written with their keys sorted
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:16])
}

// quoteText writes a TXT value as DNS has it: strings of at most 255
// characters in quotes.
func quoteText(s string) string {
	var parts []string
	for len(s) > 255 {
		parts, s = append(parts, s[:255]), s[255:]
	}
	parts = append(parts, s)
	for i, p := range parts {
		p = strings.ReplaceAll(p, `\`, `\\`)
		parts[i] = `"` + strings.ReplaceAll(p, `"`, `\"`) + `"`
	}
	return strings.Join(parts, " ")
}

// unquoteText reads what quoteText writes, and other ways to write the
// same; ok false when ferrybox can't tell what it says. octal: \ooo is a
// character (Route 53); else such an escape is not read.
func unquoteText(s string, octal bool) (text string, ok bool) {
	var b strings.Builder
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return b.String(), true
		}
		if s[0] != '"' {
			return "", false
		}
		i := 1
		for ; ; i++ {
			if i >= len(s) {
				return "", false
			}
			c := s[i]
			if c == '"' {
				break
			}
			if c != '\\' {
				b.WriteByte(c)
				continue
			}
			if i++; i >= len(s) {
				return "", false
			}
			if s[i] >= '0' && s[i] <= '9' {
				if !octal || i+2 >= len(s) {
					return "", false
				}
				n, err := strconv.ParseUint(s[i:i+3], 8, 8)
				if err != nil {
					return "", false
				}
				b.WriteByte(byte(n))
				i += 2
				continue
			}
			b.WriteByte(s[i])
		}
		s = s[i+1:]
	}
}

func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

// order sorts records as a person reads a zone: its own name first, then by
// name and type.
func order(zone string, rs []apps.Record) {
	slices.SortStableFunc(rs, func(a, b apps.Record) int {
		if (a.Name == zone) != (b.Name == zone) {
			if a.Name == zone {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Type, b.Type)
	})
}
