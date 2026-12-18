package sshm

import (
	"errors"
	"fmt"
	"strings"
)

// File is one ssh_config file, kept line for line so ferrybox can edit its
// own file (and add one line to the user's) without disturbing anything else.
type File struct {
	Path string
	// Lines are the file's lines without their line endings.
	Lines []string
	// Entries are the lines that hold a keyword, in order.
	Entries []Entry
}

// Entry is one "Keyword args..." line.
type Entry struct {
	Line    int    // 1-based
	Key     string // keyword, lower case ("hostname")
	Keyword string // keyword as written ("HostName")
	Args    []string
	// Raw is the text after the keyword (and "="), for keywords that take
	// the rest of the line as is: ProxyCommand, LocalCommand, RemoteCommand,
	// KnownHostsCommand.
	Raw string
}

// rawKeys take the rest of the line, unsplit.
var rawKeys = map[string]bool{"proxycommand": true, "localcommand": true, "remotecommand": true, "knownhostscommand": true}

// Block is a Host or Match section, or the global lines before the first.
type Block struct {
	Kind BlockKind
	// Args are the Host patterns or the Match criteria, as written.
	Args []string
	// Header is the Host/Match entry's line (0 for Global). Entries are the
	// block's other lines.
	Header  int
	Entries []Entry
	// End is the block's last entry line (Header if it has none).
	End int
}

type BlockKind int

const (
	Global BlockKind = iota
	HostBlock
	MatchBlock
)

// ParseError is a line ssh would refuse to read.
type ParseError struct {
	Path string
	Line int
	Msg  string
}

func (e *ParseError) Error() string { return fmt.Sprintf("%s:%d: %s", e.Path, e.Line, e.Msg) }

// Parse reads one file's text. It does not follow Includes (see Load).
func Parse(path string, data []byte) (*File, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	f := &File{Path: path}
	if text != "" {
		f.Lines = strings.Split(text, "\n")
	}
	for i, line := range f.Lines {
		e, ok, err := parseLine(line)
		if err != nil {
			return nil, &ParseError{Path: path, Line: i + 1, Msg: err.Error()}
		}
		if ok {
			e.Line = i + 1
			f.Entries = append(f.Entries, e)
		}
	}
	return f, nil
}

// parseLine splits a line the way OpenSSH's readconf does: a keyword, an
// optional "=", then arguments split on whitespace, with "double" or 'single'
// quotes and backslash escapes, and a word starting with # ending the line.
func parseLine(line string) (Entry, bool, error) {
	s := strings.TrimLeft(line, " \t")
	if s == "" || s[0] == '#' {
		return Entry{}, false, nil
	}
	i := strings.IndexAny(s, " \t=")
	if i < 0 {
		i = len(s)
	}
	kw := s[:i]
	rest := strings.TrimLeft(s[i:], " \t")
	if strings.HasPrefix(rest, "=") {
		rest = rest[1:]
	}
	key := strings.ToLower(kw)
	e := Entry{Key: key, Keyword: kw, Raw: strings.TrimRight(rest, " \t")}
	if rawKeys[key] {
		e.Args = []string{e.Raw}
		return e, true, nil
	}
	args, err := splitArgs(rest)
	if err != nil {
		return Entry{}, false, err
	}
	e.Args = args
	return e, true, nil
}

func splitArgs(s string) ([]string, error) {
	var args []string
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" || s[0] == '#' {
			return args, nil
		}
		var b strings.Builder
		var quote byte
		i := 0
	word:
		for ; i < len(s); i++ {
			c := s[i]
			switch {
			case c == '\\' && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '"' || s[i+1] == '\'' || (quote == 0 && s[i+1] == ' ')):
				b.WriteByte(s[i+1])
				i++
			case quote != 0 && c == quote:
				quote = 0
			case quote != 0:
				b.WriteByte(c)
			case c == '"' || c == '\'':
				quote = c
			case c == ' ' || c == '\t':
				break word
			default:
				b.WriteByte(c)
			}
		}
		if quote != 0 {
			return nil, errors.New("unterminated quote")
		}
		args = append(args, b.String())
		s = s[i:]
	}
}

// Blocks returns the file's sections in order. The first is always Global
// (possibly empty).
func (f *File) Blocks() []Block {
	blocks := []Block{{Kind: Global}}
	for _, e := range f.Entries {
		switch e.Key {
		case "host", "match":
			kind := HostBlock
			if e.Key == "match" {
				kind = MatchBlock
			}
			blocks = append(blocks, Block{Kind: kind, Args: e.Args, Header: e.Line, End: e.Line})
		default:
			b := &blocks[len(blocks)-1]
			b.Entries = append(b.Entries, e)
			b.End = e.Line
		}
	}
	return blocks
}

// Bytes returns the file's text.
func (f *File) Bytes() []byte {
	if len(f.Lines) == 0 {
		return nil
	}
	return []byte(strings.Join(f.Lines, "\n") + "\n")
}

// quoteArg quotes a value for an ssh_config line when it needs it.
func quoteArg(v string) string {
	if v != "" && !strings.ContainsAny(v, " \t\"'\\#") {
		return v
	}
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`
}

// formatEntry writes "  Keyword arg arg".
func formatEntry(indent, keyword string, args []string) string {
	parts := []string{keyword}
	for _, a := range args {
		parts = append(parts, quoteArg(a))
	}
	return indent + strings.Join(parts, " ")
}
