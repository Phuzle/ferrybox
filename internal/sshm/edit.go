package sshm

import (
	"errors"
	"fmt"
	"strings"
)

// Option is one "Keyword args..." line in a Host block.
type Option struct {
	Keyword string   `json:"keyword"`
	Args    []string `json:"args"`
}

// ParseOption reads "Keyword value", "Keyword=value" or
// "Keyword value value" the way ssh -o does.
func ParseOption(s string) (Option, error) {
	e, ok, err := parseLine(s)
	if err != nil {
		return Option{}, fmt.Errorf("option %q: %w", s, err)
	}
	if !ok {
		return Option{}, fmt.Errorf("option %q: empty", s)
	}
	o := Option{Keyword: e.Keyword, Args: e.Args}
	return o, o.validate()
}

// String is the option as it is written in the file.
func (o Option) String() string { return formatOption("", o) }

var (
	// ErrNoHost means the file has no Host block for that name.
	ErrNoHost = errors.New("no such host")
	// ErrChanged means a file changed on disk since it was read: read it
	// again and retry.
	ErrChanged = errors.New("the file changed since ferrybox read it; try again")
)

// fileHeader starts ferrybox's file.
var fileHeader = []string{
	"# Hosts managed by ferrybox (ferrybox hosts, or the dashboard).",
	"# ~/.ssh/config Includes this file. Hand edits are kept.",
}

// defaultIndent indents a new block's lines.
const defaultIndent = "    "

// validName checks a host name ferrybox writes: one concrete alias.
func validName(name string) error {
	switch {
	case name == "":
		return errors.New("a host needs a name")
	case !Concrete(name):
		return fmt.Errorf("host name %q has a wildcard (* ? !); ferrybox writes one host per name", name)
	case strings.HasPrefix(name, "-"):
		return fmt.Errorf("host name %q starts with -", name)
	case strings.ContainsAny(name, " \t\"'\\#,=") || hasControl(name):
		return fmt.Errorf("host name %q has a space, quote, comma, = or # in it", name)
	}
	return nil
}

// noOptionKeys are keywords that are not options of one host.
var noOptionKeys = map[string]bool{"host": true, "match": true, "include": true}

func (o Option) validate() error {
	key := strings.ToLower(o.Keyword)
	if o.Keyword == "" || strings.Trim(key, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
		return fmt.Errorf("%q is not an ssh_config keyword", o.Keyword)
	}
	if noOptionKeys[key] {
		return fmt.Errorf("%s is not a host option", o.Keyword)
	}
	if len(o.Args) == 0 {
		return fmt.Errorf("%s needs a value", o.Keyword)
	}
	for _, a := range o.Args {
		if hasControl(a) {
			return fmt.Errorf("%s: the value %q has a newline or another control character", o.Keyword, a)
		}
	}
	if rawKeys[key] && len(o.Args) != 1 {
		return fmt.Errorf("%s takes the rest of the line as one value", o.Keyword)
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// formatOption writes "<indent>Keyword arg arg", quoting arguments that need
// it. ProxyCommand and the other commands are written as given.
func formatOption(indent string, o Option) string {
	if rawKeys[strings.ToLower(o.Keyword)] {
		return indent + o.Keyword + " " + strings.Join(o.Args, " ")
	}
	return formatEntry(indent, o.Keyword, o.Args)
}

// hostBlock finds name's Host block. A Host line that names other hosts too
// is an error: ferrybox edits one host at a time.
func (f *File) hostBlock(name string) (Block, error) {
	for _, b := range f.Blocks() {
		if b.Kind != HostBlock {
			continue
		}
		for _, a := range b.Args {
			if a != name {
				continue
			}
			if len(b.Args) != 1 {
				return Block{}, fmt.Errorf("%s:%d: the Host line names %s with other hosts (%s); split it by hand first",
					f.Path, b.Header, name, strings.Join(b.Args, " "))
			}
			return b, nil
		}
	}
	return Block{}, fmt.Errorf("%s: %w %q", f.Path, ErrNoHost, name)
}

// HostOptions returns the options in name's Host block, in order.
func (f *File) HostOptions(name string) ([]Option, error) {
	b, err := f.hostBlock(name)
	if err != nil {
		return nil, err
	}
	var opts []Option
	for _, e := range b.Entries {
		opts = append(opts, Option{Keyword: e.Keyword, Args: e.Args})
	}
	return opts, nil
}

// SetHost returns a copy of f with name's Host block changed: every keyword
// in set replaces all of that keyword's lines (several Options with one
// keyword, e.g. IdentityFile, become several lines, in place of the first
// old one), and every keyword in unset is removed. Other lines, comments
// included, stay as they are. A host that is not there yet is added at the
// end. f itself is not changed.
func (f *File) SetHost(name string, set []Option, unset []string) (*File, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	newLines := map[string][]string{} // key -> formatted lines
	var order []string
	for _, o := range set {
		if err := o.validate(); err != nil {
			return nil, err
		}
		key := strings.ToLower(o.Keyword)
		if _, ok := newLines[key]; !ok {
			order = append(order, key)
		}
		newLines[key] = append(newLines[key], formatOption(defaultIndent, o))
	}
	drop := map[string]bool{}
	for _, k := range unset {
		key := strings.ToLower(k)
		if _, ok := newLines[key]; ok {
			return nil, fmt.Errorf("%s is both set and unset", k)
		}
		drop[key] = true
	}

	b, err := f.hostBlock(name)
	if errors.Is(err, ErrNoHost) {
		lines := append([]string(nil), f.Lines...)
		if len(lines) == 0 {
			lines = append(lines, fileHeader...)
		}
		if lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "Host "+name)
		for _, key := range order {
			lines = append(lines, newLines[key]...)
		}
		return Parse(f.Path, joinLines(lines))
	}
	if err != nil {
		return nil, err
	}

	entryAt := map[int]Entry{}
	indent := ""
	for _, e := range b.Entries {
		entryAt[e.Line] = e
		if indent == "" {
			l := f.Lines[e.Line-1]
			indent = l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		}
	}
	if indent == "" {
		indent = defaultIndent
	}
	reindent := func(ls []string) []string {
		out := make([]string, len(ls))
		for i, l := range ls {
			out[i] = indent + strings.TrimPrefix(l, defaultIndent)
		}
		return out
	}
	var body []string
	placed := map[string]bool{}
	for n := b.Header + 1; n <= b.End; n++ {
		e, isEntry := entryAt[n]
		switch {
		case !isEntry:
			body = append(body, f.Lines[n-1])
		case newLines[e.Key] != nil:
			if !placed[e.Key] {
				body = append(body, reindent(newLines[e.Key])...)
				placed[e.Key] = true
			}
		case drop[e.Key]:
		default:
			body = append(body, f.Lines[n-1])
		}
	}
	for _, key := range order {
		if !placed[key] {
			body = append(body, reindent(newLines[key])...)
		}
	}
	lines := append([]string(nil), f.Lines[:b.Header]...)
	lines = append(lines, body...)
	lines = append(lines, f.Lines[b.End:]...)
	return Parse(f.Path, joinLines(lines))
}

// RemoveHost returns a copy of f without name's Host block.
func (f *File) RemoveHost(name string) (*File, error) {
	b, err := f.hostBlock(name)
	if err != nil {
		return nil, err
	}
	start, end := b.Header-1, b.End // 0-based [start, end)
	// Take one blank line with it, so blocks stay one line apart.
	if end < len(f.Lines) && strings.TrimSpace(f.Lines[end]) == "" {
		end++
	} else if start > 0 && strings.TrimSpace(f.Lines[start-1]) == "" {
		start--
	}
	lines := append([]string(nil), f.Lines[:start]...)
	lines = append(lines, f.Lines[end:]...)
	return Parse(f.Path, joinLines(lines))
}

func joinLines(lines []string) []byte {
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// EscapePercent writes s for a keyword ssh expands %-tokens in
// (IdentityAgent, IdentityFile, ControlPath...): % becomes %%.
func EscapePercent(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// AgentOption is the IdentityAgent line that points ssh at the ferrybox
// agent's socket.
func AgentOption(sock string) (Option, error) {
	if hasControl(sock) || strings.Contains(sock, "${") {
		return Option{}, fmt.Errorf("the agent socket path %q cannot be written in ssh_config (a control character or ${); use another workspace", sock)
	}
	return Option{Keyword: "IdentityAgent", Args: []string{EscapePercent(sock)}}, nil
}
