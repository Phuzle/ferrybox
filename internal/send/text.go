package send

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
)

// line is s as one line of at most most characters.
func line(s string, most int) string {
	return strings.TrimSpace(plain(strings.NewReplacer("\r\n", " ", "\n", " ", "\t", " ").Replace(s), most))
}

// text is line for one that can have several.
func text(s string, most int) string {
	return strings.TrimSpace(plain(strings.ReplaceAll(s, "\r\n", "\n"), most))
}

// plain takes out what is not to be seen, or turns text around, and breaks
// addresses, so that no service makes a link of a container's name.
func plain(s string, most int) string {
	s = strings.ToValidUTF8(s, "?")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == '\u2028', r == '\u2029':
			return -1
		}
		return r
	}, s)
	s = strings.ReplaceAll(s, "://", ":\u200b//")
	return cut(s, most)
}

func cut(s string, most int) string {
	n := 0
	for i := range s {
		if n == most-1 && len([]rune(s[i:])) > 1 {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

// token is a short name for s that says nothing about it.
func token(s string) string {
	h := sha256.Sum256([]byte("ferrybox\x00" + s))
	return hex.EncodeToString(h[:12])
}
