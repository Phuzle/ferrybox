// Package protocol holds the parts of the ferrybox Sync wire format
// (docs/protocol.md) that two implementations must agree on byte for byte:
// canonical JSON, digests and names, the manifest and signed receipts.
//
// It uses only the standard library.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxSafeInt is the largest integer canonical JSON allows (2^53-1), so that
// JavaScript reads every number exactly.
const MaxSafeInt = 1<<53 - 1

// ErrNotCanonical is returned by CheckCanonical for JSON that is valid but not
// in canonical form.
var ErrNotCanonical = errors.New("json is not canonical")

// Canonical encodes v as canonical JSON (docs/protocol.md, section 4.1).
//
// v may hold map[string]any, []any, string, bool, json.Number and Go
// integers. null, floats, integers beyond ±(2^53-1), invalid UTF-8 and
// non-ASCII object keys are errors.
func Canonical(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := encode(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Marshal encodes any Go value as canonical JSON: through encoding/json, then
// re-encoded by Canonical.
func Marshal(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	g, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return Canonical(g)
}

// CheckCanonical reports whether b is exactly the canonical encoding of the
// JSON value it holds. It returns ErrNotCanonical (wrapped) if b is valid JSON
// in another form, and another error if b cannot be canonical at all.
func CheckCanonical(b []byte) error {
	g, err := decode(b)
	if err != nil {
		return err
	}
	c, err := Canonical(g)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, c) {
		return ErrNotCanonical
	}
	return nil
}

func decode(b []byte) (any, error) {
	if !utf8.Valid(b) {
		return nil, errors.New("json: invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("json: data after the value")
	}
	return v, nil
}

func encode(b *bytes.Buffer, v any) error {
	switch v := v.(type) {
	case nil:
		return errors.New("canonical json: null is not allowed")
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		return encodeString(b, v)
	case json.Number:
		s := string(v)
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return fmt.Errorf("canonical json: %q is not an integer", s)
		}
		return encodeInt(b, n)
	case int:
		return encodeInt(b, int64(v))
	case int64:
		return encodeInt(b, v)
	case uint32:
		return encodeInt(b, int64(v))
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			for i := 0; i < len(k); i++ {
				if k[i] >= 0x80 {
					return fmt.Errorf("canonical json: key %q is not ASCII", k)
				}
			}
			keys = append(keys, k)
		}
		slices.Sort(keys) // bytewise; equal to UTF-16 order for ASCII keys
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := encodeString(b, k); err != nil {
				return err
			}
			b.WriteByte(':')
			if err := encode(b, v[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := encode(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	default:
		return fmt.Errorf("canonical json: unsupported type %T", v)
	}
	return nil
}

func encodeInt(b *bytes.Buffer, n int64) error {
	if n > MaxSafeInt || n < -MaxSafeInt {
		return fmt.Errorf("canonical json: %d is outside ±(2^53-1)", n)
	}
	b.WriteString(strconv.FormatInt(n, 10))
	return nil
}

// encodeString writes s the way ECMAScript JSON.stringify does (RFC 8785):
// the two-character escapes for \b \t \n \f \r " and \, \u00xx (lowercase hex)
// for the other control characters, and every other character as itself.
func encodeString(b *bytes.Buffer, s string) error {
	if !utf8.ValidString(s) {
		return errors.New("canonical json: invalid UTF-8 in a string")
	}
	const hexdigits = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\b':
			b.WriteString(`\b`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\f':
			b.WriteString(`\f`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexdigits[c>>4])
			b.WriteByte(hexdigits[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return nil
}

// isCanonicalTime reports whether s is a UTC RFC 3339 time in the one form
// Go's time.RFC3339Nano produces: no fraction when it is zero, otherwise 1 to 9
// digits without trailing zeros, and a "Z".
func isCanonicalTime(s string) bool {
	t, err := parseTime(s)
	return err == nil && formatTime(t) == s && strings.HasSuffix(s, "Z")
}
