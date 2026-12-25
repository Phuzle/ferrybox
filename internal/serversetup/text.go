package serversetup

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxEscape is the longest terminal sequence cleanLog waits for the end of.
const maxEscape = 1 << 10

// cleanLog makes a piece of a server's log safe to keep and show: terminal
// sequences, control and formatting characters (bidi marks) go, and a line
// that writes over itself becomes lines. What may go on in the next piece is
// left alone unless final: used is how much of raw is done.
func cleanLog(raw []byte, final bool) (text string, used int) {
	var b strings.Builder
	b.Grow(len(raw))
	for used < len(raw) {
		rest := raw[used:]
		switch c := rest[0]; {
		case c == 0x1b:
			n := escapeLen(rest)
			if n == 0 {
				if !final && len(rest) <= maxEscape {
					return b.String(), used
				}
				n = 1
			}
			used += n
		case c == '\r':
			if len(rest) == 1 && !final {
				return b.String(), used
			}
			if len(rest) == 1 || rest[1] != '\n' {
				b.WriteByte('\n')
			}
			used++
		case c < utf8.RuneSelf:
			if c >= 0x20 && c != 0x7f || c == '\n' || c == '\t' {
				b.WriteByte(c)
			}
			used++
		default:
			if !utf8.FullRune(rest) && !final {
				return b.String(), used
			}
			r, n := utf8.DecodeRune(rest)
			if !hidden(r) {
				b.WriteRune(r) // a broken one is U+FFFD
			}
			used += n
		}
	}
	return b.String(), used
}

// escapeLen is the length of the terminal sequence at the start of b, 0 if
// its end is not there.
func escapeLen(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	switch b[1] {
	case '[':
		for i := 2; i < len(b); i++ {
			if b[i] >= 0x40 && b[i] <= 0x7e {
				return i + 1
			}
			if b[i] < 0x20 || b[i] > 0x7e { // not a sequence after all
				return i
			}
		}
		return 0
	case ']', 'P', 'X', '^', '_':
		for i := 2; i < len(b); i++ {
			if b[i] == 0x07 {
				return i + 1
			}
			if b[i] == 0x1b {
				if i+1 == len(b) {
					return 0
				}
				if b[i+1] == '\\' {
					return i + 2
				}
				return i
			}
			if b[i] == '\n' {
				return i
			}
		}
		return 0
	}
	for i := 1; i < len(b); i++ {
		if b[i] >= 0x20 && b[i] <= 0x2f {
			continue
		}
		if b[i] >= 0x30 && b[i] <= 0x7e {
			return i + 1
		}
		return i
	}
	return 0
}

// hidden characters say something else to a terminal or a reader than they
// show.
func hidden(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// cleanLine is s as one line of at most most characters.
func cleanLine(s string, most int) string {
	t, _ := cleanLog([]byte(s), true)
	t = strings.Join(strings.Fields(t), " ")
	if r := []rune(t); len(r) > most {
		t = string(r[:most-3]) + "..."
	}
	return t
}

// cleanError is the text of an error that may quote a server, some lines of
// it.
func cleanError(err error) string {
	t, _ := cleanLog([]byte(strings.TrimPrefix(err.Error(), "keys: ")), true)
	var out []string
	for _, l := range strings.Split(t, "\n") {
		if l = cleanLine(l, 400); l != "" {
			out = append(out, l)
		}
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return strings.Join(out, "\n")
}
