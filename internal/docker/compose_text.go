package docker

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// What can be told from the text of a compose file and of a .env file, before
// and beside docker compose, which reads them for real.

// ComposeProblem is something that is in the way, or worth knowing. Line is
// where in File, 0 when that is not known.
type ComposeProblem struct {
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Service string `json:"service,omitempty"`
	Text    string `json:"text"`
	// Code is that of a Refusal: refused, port_taken, name_taken, no_folder…
	Code     string `json:"code,omitempty"`
	Port     int    `json:"port,omitempty"`
	FreePort int    `json:"free_port,omitempty"`
}

// docker compose follows some words of a file to other files of this computer
// the moment it reads it, and shows what is in them. So the text is looked at
// first, and for that YAML's other ways to write a word are undone. This is
// strict: a file that is refused here for no reason can be written in another
// way, and a file of this computer that is shown is out.
var (
	yamlHex    = regexp.MustCompile(`\\(?:x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|U[0-9A-Fa-f]{8})`)
	yamlFold   = regexp.MustCompile(`\\[ \t]*\n[ \t]*`)
	yamlTag    = regexp.MustCompile(`(?m)(?:^|[\s\[{,:?-])!(?:<|[^\s!]*!?[^\s]*%|![bB]inary)|^%TAG`)
	yamlOddKey = regexp.MustCompile(`(?m)(?:^|[\s\[{,-])\?(?:\s|$)|\*[^\s,\]}]+[ \t]*:`)
	followWord = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.$-])(include|extends|label_file)(?:$|[^A-Za-z0-9_.-])`)
	followKey  = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.$-])["']?(include|extends|label_file)["']?[ \t]*:`)
	// The ways to extend a service of the same file.
	extendsOwn = regexp.MustCompile(`["']?extends["']?[ \t]*:[ \t]*(?:` +
		`["']?[A-Za-z0-9][\w.-]*["']?[ \t]*(?:[,}\n]|#[^\n]*\n|$)|` +
		`\{[ \t]*["']?service["']?[ \t]*:[ \t]*["']?[A-Za-z0-9][\w.-]*["']?[ \t]*\}|` +
		`(?:#[^\n]*)?\n([ \t]+)service[ \t]*:[ \t]*["']?[A-Za-z0-9][\w.-]*["']?[ \t]*(?:#[^\n]*)?(?:\n|$))`)
)

const composeOneFile = "ferrybox reads this one file only. In a terminal, docker compose config makes one file of all of them."

// composeFollows finds what would make docker compose read other files.
func composeFollows(text string) *ComposeProblem {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return &ComposeProblem{File: composeFile, Text: "This is not a text file."}
	}
	// What YAML takes for the end of a line.
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n").Replace(strings.TrimPrefix(text, "\ufeff"))
	flat := yamlHex.ReplaceAllStringFunc(text, func(s string) string {
		n, err := strconv.ParseUint(s[2:], 16, 32)
		if err != nil || n < ' ' || n == '"' || n == '\'' || n == '\\' || n > utf8.MaxRune {
			return "_"
		}
		return string(rune(n))
	})
	flat = yamlFold.ReplaceAllString(flat, "")
	at := func(i int) int { return 1 + strings.Count(flat[:i], "\n") }
	bad := func(i int, format string, a ...any) *ComposeProblem {
		return &ComposeProblem{File: composeFile, Line: at(i), Text: fmt.Sprintf(format, a...), Code: "refused"}
	}
	if m := yamlTag.FindStringIndex(flat); m != nil {
		return bad(m[1]-1, "ferrybox does not read YAML with tags of this kind.")
	}
	if m := followWord.FindStringSubmatchIndex(flat); m != nil && yamlOddKey.MatchString(flat) {
		return bad(m[2], "The word %s is here, in a file that writes keys in an unusual way (? or *name:). Write its keys as plain words.", flat[m[2]:m[3]])
	}
	for _, m := range followKey.FindAllStringSubmatchIndex(flat, -1) {
		switch word := flat[m[2]:m[3]]; word {
		case "include":
			return bad(m[2], "include brings in other files. %s", composeOneFile)
		case "label_file":
			return bad(m[2], "label_file reads labels from another file. Write them under labels instead.")
		default:
			from := m[2]
			if from > 0 && strings.ContainsRune(`"'`, rune(flat[from-1])) {
				from--
			}
			own := extendsOwn.FindStringSubmatchIndex(flat[from:])
			if own == nil || own[0] != 0 {
				return bad(m[2], "extends brings in another file. %s To extend a service of this file, write extends: and its name.", composeOneFile)
			}
			if own[2] >= 0 { // on lines of its own: nothing else may be beside service
				indent := own[3] - own[2]
				for line := range strings.Lines(flat[from+own[1]:]) {
					rest := strings.TrimLeft(line, " \t")
					if rest == "" || rest == "\n" || rest[0] == '#' {
						continue
					}
					if len(line)-len(rest) >= indent {
						return bad(m[2], "extends brings in another file. %s To extend a service of this file, write extends: and its name.", composeOneFile)
					}
					break
				}
			}
		}
	}
	return nil
}

// lineOf is the line of a key in a compose file, given by the keys on the way
// to it: as deep as it can be followed, 0 when not even the first is found.
// It follows files that have a key on each line, as people write them.
func lineOf(text string, path ...string) int {
	found, depth, inside := 0, 0, -1
	for i, line := range strings.Split(text, "\n") {
		rest := strings.TrimLeft(line, " ")
		if rest == "" || rest[0] == '#' {
			continue
		}
		indent := len(line) - len(rest)
		if indent <= inside {
			return found // past the end of what the last key holds
		}
		key, _, ok := strings.Cut(rest, ":")
		if !ok || strings.Trim(key, `"' `) != path[depth] || strings.HasPrefix(rest, "- ") {
			continue
		}
		if depth == 0 && indent != 0 {
			continue
		}
		found, inside = i+1, indent
		if depth++; depth == len(path) {
			break
		}
	}
	return found
}

// lineWith is the first line from start on that has word in it.
func lineWith(text, word string, start int) int {
	for i, line := range strings.Split(text, "\n") {
		if i+1 >= start && strings.Contains(line, word) {
			return i + 1
		}
	}
	return start
}

// misfit is the first line that is moved in to where nothing above it starts,
// 0 when every line fits.
func misfit(text string) int {
	open := []int{}
	block := -1 // how far the line is moved in whose text goes on below it
	for i, line := range strings.Split(text, "\n") {
		rest := strings.TrimLeft(line, " ")
		if strings.TrimSpace(rest) == "" || rest[0] == '#' {
			continue
		}
		indent := len(line) - len(rest)
		if block >= 0 && indent > block {
			continue
		}
		block = -1
		for len(open) > 0 && open[len(open)-1] > indent {
			open = open[:len(open)-1]
			if len(open) == 0 || open[len(open)-1] < indent {
				return i + 1
			}
		}
		if len(open) == 0 || open[len(open)-1] < indent {
			open = append(open, indent)
		}
		if blockText.MatchString(rest) {
			block = indent
		}
		// "- a: 1" starts a list and, further in, what its item holds.
		for strings.HasPrefix(rest, "- ") {
			item := strings.TrimLeft(rest[1:], " ")
			indent += len(rest) - len(item)
			rest = item
			open = append(open, indent)
		}
	}
	return 0
}

var (
	blockText  = regexp.MustCompile(`(?:^|[:\-] +)[|>][-+0-9]*\s*(?:#.*)?$`)
	saysLine   = regexp.MustCompile(`\bline (\d+)(?:, column \d+)?`)
	schemaPath = regexp.MustCompile(`\b((?:services|volumes|networks|configs|secrets)(?:\.[\w-]+)+)`)
	saysOf     = regexp.MustCompile(`(?:service|interpolating) "?([\w.-]+)"?`)
	noSchema   = regexp.MustCompile(`^([\w.-]+) false schema$`)
	extraKey   = regexp.MustCompile(`additional propert(?:y|ies) '([^']+)'`)
)

// composeSays makes a problem of what docker compose printed about file, whose
// text is given. dir is the folder it was in: a name that says nothing.
func composeSays(said, dir, file, text string) ComposeProblem {
	p := ComposeProblem{File: file}
	said = strings.TrimSpace(said)
	said = strings.TrimPrefix(said, "failed to parse ")
	said = strings.TrimPrefix(said, "validating ")
	for _, d := range []string{dir, realPath(dir)} {
		for _, f := range []string{composeFile, composePorts} {
			said = strings.ReplaceAll(said, d+"/"+f+": ", "")
		}
		said = strings.ReplaceAll(said, d+"/", "")
	}
	// The last number is the most exact: "line 1: line 4: …".
	if all := saysLine.FindAllStringSubmatch(said, -1); all != nil {
		p.Line, _ = strconv.Atoi(all[len(all)-1][1])
		if i := strings.LastIndex(said, all[len(all)-1][0]); i >= 0 {
			// "mapping key "image" already defined at line 3" is about line 4.
			if len(all) > 1 && strings.HasSuffix(strings.TrimSpace(said[:i]), "at") {
				p.Line, _ = strconv.Atoi(all[len(all)-2][1])
				i = strings.LastIndex(said[:i], all[len(all)-2][0]) + len(all[len(all)-2][0]) - len(all[len(all)-1][0])
			}
			said = strings.TrimLeft(said[i+len(all[len(all)-1][0]):], ": ")
		}
	} else if m := schemaPath.FindStringSubmatch(said); m != nil {
		keys := strings.Split(m[1], ".")
		p.Line = lineOf(text, keys...)
		if keys[0] == "services" && len(keys) > 1 {
			p.Service = keys[1]
		}
		if x := extraKey.FindStringSubmatch(said); x != nil {
			p.Line = lineOf(text, append(keys, x[1])...)
		}
	} else if m := saysOf.FindStringSubmatch(said); m != nil {
		p.Service, p.Line = m[1], lineOf(text, "services", m[1])
	}
	// Versions of docker compose differ in the line they give for this one: the
	// line, the one before it, or where the block starts.
	if strings.Contains(said, "did not find expected") {
		if n := misfit(text); n > 0 {
			p.Line = n
		}
	}
	said = strings.TrimSuffix(said, ": invalid compose project")
	said = strings.TrimPrefix(said, "yaml: ")
	if m := noSchema.FindStringSubmatch(said); m != nil {
		said = fmt.Sprintf("%s is not something a compose file has", m[1])
	}
	switch {
	case said == "empty compose file":
		said = "The file is empty"
	case strings.Contains(said, "did not find expected"), strings.Contains(said, "mapping values are not allowed"), strings.Contains(said, "block sequence entries are not allowed"):
		said = "This line does not fit the ones around it: look at how far it is moved in (" + said + ")"
	case strings.Contains(said, "cannot start any token"):
		said = "There is a character here that cannot be. YAML moves lines in with spaces, never with tabs"
	case strings.Contains(said, "cannot construct"):
		said = "This is not a compose file: it needs services: with a service under it"
	}
	p.Text = strings.TrimSuffix(strings.Join(strings.Fields(said), " "), ".") + "."
	return p
}

// dotenvLine is a value in a .env file, which ends on the line it starts on or,
// in quotes, later.
var dotenvLine = regexp.MustCompile(`^(\s*(?:export\s+)?([A-Za-z_][\w.-]*)\s*[=:]\s*)(.*)$`)

// dotenvValue writes a value so that docker compose reads the same one back.
func dotenvValue(v string) string {
	if !strings.ContainsAny(v, "'\n\r") {
		return "'" + v + "'"
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "\n", `\n`, "\r", `\r`).Replace(v) + `"`
}

// withValues adds values to a .env file. One that has a line already is
// written there.
func withValues(text string, values map[string]string) string {
	if len(values) == 0 {
		return text
	}
	left := map[string]string{}
	for n, v := range values {
		left[n] = v
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	for i, l := range lines {
		m := dotenvLine.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if v, ok := left[m[2]]; ok && strings.TrimSpace(m[3]) == "" {
			lines[i] = m[1] + dotenvValue(v)
			delete(left, m[2])
		}
	}
	names := make([]string, 0, len(left))
	for n := range left {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		lines = append(lines, n+"="+dotenvValue(left[n]))
	}
	return strings.Join(lines, "\n") + "\n"
}

// A piece of a file is what one line of the shown text stands for.
type piece struct {
	real  string // one line, or more
	shown string
}

var (
	// A variable by its name alone is no secret: ${PASSWORD}, ${PASSWORD:?say it}.
	onlyRef  = regexp.MustCompile(`["']?\$(?:\{[A-Za-z_]\w*(?::?\?[^}"']*)?\}|[A-Za-z_]\w*)["']?`)
	refToken = regexp.MustCompile(`&;(\d+);&`)
	imageKey = regexp.MustCompile(`^\s*(?:-\s+)?["']?image["']?\s*:`)
	pemBegin = "-----BEGIN "
	pemEnd   = "-----END "
)

// pieces takes a file apart, with what looks secret taken out. env: it is a
// .env file; else it is any other, such as a compose file.
func pieces(text string, env bool) []piece {
	lines := strings.Split(text, "\n")
	var out []piece
	for i := 0; i < len(lines); i++ {
		p := piece{real: lines[i]}
		if strings.Contains(p.real, pemBegin) && !strings.Contains(p.real[strings.Index(p.real, pemBegin):], pemEnd) {
			from := p.real[:strings.Index(p.real, pemBegin)]
			for i+1 < len(lines) {
				i++
				p.real += "\n" + lines[i]
				if strings.Contains(lines[i], pemEnd) {
					break
				}
			}
			p.shown = from + Hidden
			out = append(out, p)
			continue
		}
		if env {
			if m := dotenvLine.FindStringSubmatch(p.real); m != nil && !strings.HasPrefix(strings.TrimSpace(p.real), "#") {
				value := m[3]
				if q := value; q != "" && (q[0] == '"' || q[0] == '\'') && !closes(q[1:], q[0]) {
					for j := i + 1; j < len(lines); j++ {
						if closes(lines[j], q[0]) {
							p.real += "\n" + strings.Join(lines[i+1:j+1], "\n")
							value = p.real[len(m[1]):]
							i = j
							break
						}
					}
				}
				p.shown = p.real
				bare := strings.Trim(value, `"' `)
				if bare != "" && onlyRef.FindString(value) != strings.TrimSpace(value) && (SecretName(m[2]) || HideText(value) != value) {
					p.shown = m[1] + Hidden
				}
				out = append(out, p)
				continue
			}
		}
		p.shown = hideLine(p.real)
		out = append(out, p)
	}
	return out
}

// closes says whether the quote q ends in s.
func closes(s string, q byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && q == '"' {
			i++
		} else if s[i] == q {
			return true
		}
	}
	return false
}

func hideLine(line string) string {
	if imageKey.MatchString(line) {
		return urlRE.ReplaceAllString(line, "${1}"+Hidden+"@")
	}
	var refs []string
	s := onlyRef.ReplaceAllStringFunc(line, func(r string) string {
		refs = append(refs, r)
		return fmt.Sprintf("&;%d;&", len(refs)-1)
	})
	return refToken.ReplaceAllStringFunc(HideText(s), func(t string) string {
		n, _ := strconv.Atoi(refToken.FindStringSubmatch(t)[1])
		if n >= len(refs) {
			return t
		}
		return refs[n]
	})
}

// shownText is a file with what looks secret taken out, and how many lines
// have something taken out.
func shownText(text string, env bool) (string, int) {
	all := pieces(text, env)
	lines, hidden := make([]string, len(all)), 0
	for i, p := range all {
		if lines[i] = p.shown; p.shown != p.real {
			hidden++
		}
	}
	return strings.Join(lines, "\n"), hidden
}

// keepHidden is the other way: a changed text of which some lines were never
// shown whole. Those that still are as they were shown become what they were.
// It gives the line where that cannot be told, else 0.
func keepHidden(changed, was string, env bool) (string, int) {
	if !strings.Contains(changed, Hidden) {
		return changed, 0
	}
	left := map[string][]string{} // what a shown line stood for, in order
	for _, p := range pieces(was, env) {
		if strings.Contains(p.shown, Hidden) {
			left[p.shown] = append(left[p.shown], p.real)
		}
	}
	lines := strings.Split(changed, "\n")
	for i, l := range lines {
		if !strings.Contains(l, Hidden) {
			continue
		}
		real := left[strings.TrimSuffix(l, "\r")]
		if len(real) == 0 {
			return "", i + 1
		}
		lines[i] = real[0]
		if len(real) > 1 {
			left[l] = real[1:]
		}
	}
	return strings.Join(lines, "\n"), 0
}
