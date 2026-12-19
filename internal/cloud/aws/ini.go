package aws

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// Marker is the comment ferrybox puts on the line right above a section it
// wrote. A section without it is the user's ("yours"). It names the
// namespace ("# managed by ferrybox-dev" for a development build), so the
// installed ferrybox treats a development build's sections as the user's
// and leaves them alone, and the other way round.
var Marker = "# managed by " + ns.Name()

// Owner says who wrote a section.
type Owner string

const (
	OwnerYours    Owner = "yours"
	OwnerFerrybox Owner = "ferrybox"
)

// FileKind is which of the two AWS files a File is: they name profile
// sections differently.
type FileKind int

const (
	// ConfigKind is ~/.aws/config: [default], [profile x], [sso-session x]...
	ConfigKind FileKind = iota
	// CredentialsKind is ~/.aws/credentials: [x] is profile x.
	CredentialsKind
)

// Setting is one "key = value" line of a section. Nested settings (a key
// with an empty value followed by indented lines, as in "s3 =") keep their
// indented lines in Sub, as written.
type Setting struct {
	Key   string   `json:"key"`
	Value string   `json:"value"`
	Sub   []string `json:"sub,omitempty"`
	Line  int      `json:"line"`
}

// Section is one [header] and its settings.
type Section struct {
	// Header is the text between the brackets with runs of spaces made one,
	// e.g. "profile dev", "sso-session corp", "default".
	Header string
	// Kind is the header's first word ("profile", "sso-session",
	// "services", "default"...); in the credentials file it is "profile".
	Kind string
	// Name is the rest ("dev"); for [default] it is "default".
	Name     string
	Owner    Owner
	Line     int // 1-based line of the header
	Settings []Setting

	marker   int // index of the Marker line, or -1
	header   int // index of the header line
	lastBody int // index of the last setting or continuation line (header if none)
}

// Get returns the value of key (keys compare case-insensitively).
func (s *Section) Get(key string) (string, bool) {
	key = strings.ToLower(key)
	for _, st := range s.Settings {
		if st.Key == key {
			return st.Value, true
		}
	}
	return "", false
}

// File is one AWS ini file, kept as the lines it was read from so that an
// unedited file writes back byte for byte, and an edit changes only the
// lines it touches: comments, order, spacing and keys ferrybox does not know
// all stay.
type File struct {
	Path     string
	Kind     FileKind
	Sections []*Section
	// Warnings are lines the AWS CLI would likely refuse (a setting before
	// any section, a line that is not a setting, a repeated section). They
	// are kept as they are; ferrybox never rewrites them.
	Warnings []string

	lines []string // each with its line ending, if it had one
}

// Parse reads data as an AWS config (kind ConfigKind) or credentials file.
// It does not fail: lines it cannot read become Warnings.
func Parse(path string, kind FileKind, data []byte) *File {
	f := &File{Path: path, Kind: kind}
	f.lines = splitLines(string(data))
	f.index()
	return f
}

// Bytes is the file's text.
func (f *File) Bytes() []byte { return []byte(strings.Join(f.lines, "")) }

// Empty reports whether the file has no text (it may not exist).
func (f *File) Empty() bool { return len(f.lines) == 0 }

// Clone returns a copy to edit; f is unchanged by edits to it.
func (f *File) Clone() *File {
	n := &File{Path: f.Path, Kind: f.Kind, lines: slices.Clone(f.lines)}
	n.index()
	return n
}

// Section returns the section with this header ("profile dev",
// "sso-session corp", "default"), or nil. Spaces in header are normalised
// as in Section.Header. With repeated sections, the first.
func (f *File) Section(header string) *Section {
	header = normHeader(header)
	kind, name := f.splitHeader(header)
	for _, s := range f.Sections {
		if name == "" && s.Header == header || name != "" && s.Kind == kind && s.Name == name {
			return s
		}
	}
	return nil
}

// splitHeader reads a header as the AWS CLI does: in the config file
// [default] is the default profile, and "profile x", "sso-session x" are
// split like a shell line (botocore uses shlex), so [profile "my dev"] is
// profile my dev. A header that does not split into exactly two words has
// no name. In the credentials file the header is the profile name as is.
func (f *File) splitHeader(header string) (kind, name string) {
	switch {
	case f.Kind == CredentialsKind:
		return "profile", header
	case header == "default":
		return "default", "default"
	}
	words, ok := shlexSplit(header)
	if !ok || len(words) == 0 {
		k, _, _ := strings.Cut(header, " ")
		return k, ""
	}
	if len(words) != 2 {
		return words[0], ""
	}
	return words[0], words[1]
}

// shlexSplit splits s into words like Python's shlex.split: spaces
// separate, '…' and "…" quote, a backslash escapes outside single quotes.
// ok is false for an unclosed quote.
func shlexSplit(s string) (words []string, ok bool) {
	var cur strings.Builder
	in, quote, esc := false, rune(0), false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc, in = false, true
		case r == '\\' && quote != '\'':
			esc = true
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 || esc {
		return nil, false
	}
	if in {
		words = append(words, cur.String())
	}
	return words, true
}

// ProfileHeader is the header of profile name's section in this file:
// "default" or "profile name" in the config file, name in credentials.
func (f *File) ProfileHeader(name string) string {
	if f.Kind == CredentialsKind || name == "default" {
		return name
	}
	return "profile " + name
}

// Profile returns profile name's section, or nil. In the config file
// [default] and [profile default] are both the default profile.
func (f *File) Profile(name string) *Section {
	for _, s := range f.Sections {
		if s.Kind == "profile" && s.Name == name || name == "default" && s.Kind == "default" {
			return s
		}
	}
	return nil
}

var (
	keyRE     = regexp.MustCompile(`^[A-Za-z0-9_.\-]+$`)
	errNoEdit = errors.New("aws config: ferrybox does not write that")
)

func checkHeader(header string) error {
	if header == "" || strings.ContainsAny(header, "[]\r\n#;") {
		return fmt.Errorf("%w: section name %q", errNoEdit, header)
	}
	return nil
}

func checkSetting(key, value string) error {
	if !keyRE.MatchString(key) {
		return fmt.Errorf("%w: setting name %q", errNoEdit, key)
	}
	if strings.ContainsAny(value, "\r\n") || strings.TrimSpace(value) != value {
		return fmt.Errorf("%w: value of %s (newline or leading/trailing space)", errNoEdit, key)
	}
	return nil
}

// Set sets key in the section with this header. An existing "key = ..."
// line gets the new value, keeping its spelling and indentation; a new key
// goes after the section's last setting. A missing section is added at the
// end of the file, marked as ferrybox's.
func (f *File) Set(header, key, value string) error {
	header = normHeader(header)
	if err := checkHeader(header); err != nil {
		return err
	}
	if err := checkSetting(key, value); err != nil {
		return err
	}
	s := f.Section(header)
	if s == nil {
		f.AddSection(header)
		s = f.Section(header)
	}
	nl := f.newline()
	for _, st := range s.Settings {
		if st.Key != strings.ToLower(key) {
			continue
		}
		i := st.Line - 1
		if len(st.Sub) > 0 {
			return fmt.Errorf("%w: %s in [%s] has nested settings", errNoEdit, key, header)
		}
		raw := strings.TrimRight(f.lines[i], "\r\n")
		d := strings.IndexAny(raw, "=:")
		rest := raw[d+1:]
		gap := rest[:len(rest)-len(strings.TrimLeft(rest, " \t"))]
		if gap == "" && strings.HasSuffix(raw[:d], " ") {
			gap = " " // "key =" with an empty value: write "key = value"
		}
		f.lines[i] = raw[:d+1] + gap + value + lineEnd(f.lines[i], nl)
		f.index()
		return nil
	}
	lead := ""
	if n := len(s.Settings); n > 0 {
		// Same indent as the section's last setting: a new key, never a
		// continuation of it.
		l := strings.TrimRight(f.lines[s.Settings[n-1].Line-1], "\r\n")
		lead = l[:indentOf(l)]
	}
	f.insert(s.lastBody+1, lead+key+" = "+value+nl)
	return nil
}

// Unset removes key from the section with this header (and its nested
// lines). It reports whether there was one.
func (f *File) Unset(header, key string) bool {
	s := f.Section(header)
	if s == nil {
		return false
	}
	for _, st := range s.Settings {
		if st.Key == strings.ToLower(key) {
			i := st.Line - 1
			f.lines = slices.Delete(f.lines, i, i+1+len(st.Sub))
			f.index()
			return true
		}
	}
	return false
}

// AddSection adds an empty section, marked as ferrybox's, at the end of the
// file, after a blank line. It does nothing if the section exists.
func (f *File) AddSection(header string) error {
	header = normHeader(header)
	if err := checkHeader(header); err != nil {
		return err
	}
	if f.Section(header) != nil {
		return nil
	}
	nl := f.newline()
	if n := len(f.lines); n > 0 {
		if !strings.HasSuffix(f.lines[n-1], "\n") {
			f.lines[n-1] += nl
		}
		if strings.TrimSpace(f.lines[n-1]) != "" {
			f.lines = append(f.lines, nl)
		}
	}
	f.lines = append(f.lines, Marker+nl, "["+header+"]"+nl)
	f.index()
	return nil
}

// RemoveSection removes the section with this header: its Marker line, the
// header, its settings and the blank lines right after them. Comments after
// its last setting stay (they may be about the next section). It reports
// whether there was one. Whose it is, is the caller's question to ask.
func (f *File) RemoveSection(header string) bool {
	s := f.Section(header)
	if s == nil {
		return false
	}
	from, to := s.header, s.lastBody+1
	if s.marker >= 0 {
		from = s.marker
	}
	for to < len(f.lines) && strings.TrimSpace(f.lines[to]) == "" {
		to++
	}
	f.lines = slices.Delete(f.lines, from, to)
	f.index()
	return true
}

func (f *File) insert(at int, line string) {
	if at > 0 && at == len(f.lines) && !strings.HasSuffix(f.lines[at-1], "\n") {
		f.lines[at-1] += f.newline()
	}
	f.lines = slices.Insert(f.lines, at, line)
	f.index()
}

// newline is the file's line ending.
func (f *File) newline() string {
	for _, l := range f.lines {
		if strings.HasSuffix(l, "\r\n") {
			return "\r\n"
		}
		if strings.HasSuffix(l, "\n") {
			return "\n"
		}
	}
	return "\n"
}

func lineEnd(line, nl string) string {
	switch {
	case strings.HasSuffix(line, "\r\n"):
		return "\r\n"
	case strings.HasSuffix(line, "\n"):
		return "\n"
	}
	return ""
}

// index parses f.lines into Sections and Warnings, the way the AWS CLI's
// ini reader (Python configparser) does: # and ; start comments only at the
// start of a line, keys are case-insensitive, "=" or ":" separates, and a
// line continues the setting above it only when it is indented more than
// that setting's line (each space or tab counts one). Blank lines and
// comments do not end a setting.
func (f *File) index() {
	f.Sections, f.Warnings = nil, nil
	var cur *Section
	inSetting := false // the last non-blank, non-comment line was a setting or its continuation
	setIndent := 0     // the indent of that setting's own line
	seen := map[string]bool{}
	var keys map[string]int // the current section's keys -> line
	for i, raw := range f.lines {
		line := strings.TrimRight(raw, "\r\n")
		t := strings.TrimSpace(line)
		indent := indentOf(line)
		switch {
		case t == "":
			continue
		case t[0] == '#' || t[0] == ';':
			continue
		case inSetting && indent > setIndent:
			st := &cur.Settings[len(cur.Settings)-1]
			st.Sub = append(st.Sub, line)
			cur.lastBody = i
			continue
		case t[0] == '[' && strings.Contains(t, "]"):
			header := normHeader(t[1:strings.LastIndex(t, "]")])
			cur = &Section{Header: header, Line: i + 1, header: i, lastBody: i, marker: -1, Owner: OwnerYours}
			inSetting, keys = false, map[string]int{}
			if i > 0 && strings.TrimRight(f.lines[i-1], "\r\n") == Marker {
				cur.marker, cur.Owner = i-1, OwnerFerrybox
			}
			cur.Kind, cur.Name = f.splitHeader(header)
			id := header
			if cur.Name != "" {
				id = cur.Kind + " " + cur.Name // [profile dev] and [profile "dev"] are one profile
			}
			if seen[id] {
				f.Warnings = append(f.Warnings, fmt.Sprintf("%s:%d: [%s] appears more than once; the AWS CLI refuses the file until one is removed", f.Path, i+1, header))
			}
			seen[id] = true
			f.Sections = append(f.Sections, cur)
			continue
		}
		d := strings.IndexAny(t, "=:")
		switch {
		case d <= 0:
			f.Warnings = append(f.Warnings, fmt.Sprintf("%s:%d: not a setting", f.Path, i+1))
			inSetting = false
		case cur == nil:
			f.Warnings = append(f.Warnings, fmt.Sprintf("%s:%d: setting before any [section]", f.Path, i+1))
		default:
			st := Setting{Key: strings.ToLower(strings.TrimSpace(t[:d])), Value: strings.TrimSpace(t[d+1:]), Line: i + 1}
			if first, dup := keys[st.Key]; dup {
				f.Warnings = append(f.Warnings, fmt.Sprintf("%s:%d: %s is already set in [%s] on line %d; the AWS CLI refuses the file until one is removed", f.Path, i+1, st.Key, cur.Header, first))
			} else {
				keys[st.Key] = i + 1
			}
			cur.Settings = append(cur.Settings, st)
			inSetting, setIndent = true, indent
			cur.lastBody = i
		}
	}
}

// indentOf counts a line's leading spaces and tabs, as configparser does
// (one each).
func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

func normHeader(h string) string { return strings.Join(strings.Fields(h), " ") }

// splitLines splits text after each "\n", keeping the endings.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
