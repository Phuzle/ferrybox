package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// docs/site is read in the dashboard's guide panel and on the public docs
// site, which take plain Markdown only. These tests keep it to that, and to
// what ferrybox has: its commands, flags and dashboard pages.

const siteDir = "../../docs/site"

// sitePages are the pages others link to by name, with the anchors that must
// stay.
var sitePages = map[string][]string{
	"index":            nil,
	"install":          nil,
	"quick-start":      nil,
	"keys/overview":    nil,
	"keys/install":     {"remove"},
	"keys/rotation":    nil,
	"ssh/hosts":        nil,
	"ssh/tunnels":      nil,
	"ssh/server-setup": nil,
	"ssh/monitoring":   nil,
	"aws/sign-in":      nil,
	"aws/databases":    nil,
	"aws/clusters":     nil,
	"sync/overview":    {"words"},
	"sync/connections": nil,
	"sync/runs":        nil,
	"sync/restore":     {"restores-and-checks"},
	"sync/checks":      {"integrity", "test-restores"},
	"sync/storage":     nil,
	"sync/client":      nil,
	"sync/databases":   nil,
	"apps/overview":    {"first-app", "the-apps-page"},
	"apps/deployments": nil,
	"apps/domains":     nil,
	"apps/code":        {"code"},
	"apps/hosts":       {"use-this-host-for-apps"},
	"apps/backups":     {"restore-with-a-button"},
	"alerts":           {"where-alerts-go", "connect-relay", "what-a-server-gets", "webhooks", "rules", "quiet-hours"},
	"docker":           nil,
	"dashboard":        {"https", "timeline", "activity", "settings", "keyboard-shortcuts"},
	"docker-dashboard": {"containers", "one-container", "colima"},
	"docker-compose":   {},
	"docker-alerts":    {}, "docker-rules": {}, "docker-cleanup": {}, "docker-servers": nil,
	"undo":            {"table"},
	"security":        nil,
	"troubleshooting": nil,
	"cli":             nil,
}

type sitePage struct {
	slug    string
	head    map[string]string // the front matter
	text    string            // the page without front matter and code
	code    []string          // code spans, and the lines of code blocks
	anchors map[string]bool
}

type siteLink struct {
	image bool
	to    string
}

var (
	siteFence   = regexp.MustCompile("^( *)```(.*)$")
	siteHeading = regexp.MustCompile(`^(#{1,6}) +(.+)$`)
	siteSpan    = regexp.MustCompile("`[^`\n]+`")
	siteLinks   = regexp.MustCompile(`(!?)\[[^\]]*\]\(([^)\s]+)\)`)
	siteCallout = regexp.MustCompile(`^> \[!(TIP|NOTE|WARNING)\]$`)
	siteCommand = regexp.MustCompile(`(?:^|[\s(|&;"])(?:ferrybox|fbx) (.+)`)
	siteFlag    = regexp.MustCompile(`^--?[a-zA-Z][a-zA-Z0-9-]*$`)
	siteRoute   = regexp.MustCompile(`path: "(/[^"]*)"`)
)

// siteAnchor is the anchor GitHub gives a heading.
func siteAnchor(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.NewReplacer("`", "", "*", "").Replace(heading)) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-', r == '_', unicode.IsLetter(r), unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseSitePage reads a page, and reports what is not plain Markdown as the
// readers of docs/site know it.
func parseSitePage(slug, src string) (p sitePage, problems []string) {
	p = sitePage{slug: slug, head: map[string]string{}, anchors: map[string]bool{}}
	bad := func(line int, format string, args ...any) {
		problems = append(problems, fmt.Sprintf("line %d: ", line)+fmt.Sprintf(format, args...))
	}
	lines := strings.Split(src, "\n")
	body := 0
	if lines[0] == "---" {
		if end := slices.Index(lines[1:], "---"); end >= 0 {
			for _, l := range lines[1 : end+1] {
				k, v, _ := strings.Cut(l, ": ")
				p.head[k] = v
			}
			body = end + 2
		}
	}
	for _, k := range []string{"title", "description"} {
		if v := p.head[k]; v == "" || strings.Contains(v, ": ") {
			bad(1, "front matter has no plain %s: %q", k, v)
		}
	}
	fence := ""
	inFence := false
	var text []string
	for i := body; i < len(lines); i++ {
		l, n := lines[i], i+1
		if m := siteFence.FindStringSubmatch(l); m != nil {
			if !inFence && m[2] == "" {
				bad(n, "a code block without a language")
			}
			fence, inFence = m[1], !inFence
			continue
		}
		if inFence {
			p.code = append(p.code, strings.TrimPrefix(l, fence))
			continue
		}
		if m := siteHeading.FindStringSubmatch(l); m != nil {
			if m[1] != "##" && m[1] != "###" {
				bad(n, "headings are ## and ###: %s", l)
			}
			a := siteAnchor(m[2])
			if p.anchors[a] {
				bad(n, "two headings with the anchor #%s", a)
			}
			p.anchors[a] = true
		}
		for _, s := range siteSpan.FindAllString(l, -1) {
			p.code = append(p.code, strings.Trim(s, "`"))
		}
		plain := siteSpan.ReplaceAllString(l, "`x`")
		switch {
		case strings.ContainsAny(plain, "<{}"):
			bad(n, "HTML, JSX or an expression: %s", l)
		case strings.HasPrefix(plain, "import ") || strings.HasPrefix(plain, "export "):
			bad(n, "an import or export: %s", l)
		case strings.HasPrefix(plain, "> [!") && !siteCallout.MatchString(plain):
			bad(n, "callouts are TIP, NOTE and WARNING: %s", l)
		case strings.HasPrefix(plain, "|") && strings.Count(strings.ReplaceAll(plain, `\|`, ""), "|") > 4:
			bad(n, "a table with more than 3 columns: %s", l)
		case strings.Contains(plain, "`") && strings.Count(plain, "`")%2 == 1:
			bad(n, "a code span that does not end: %s", l)
		}
		text = append(text, plain)
	}
	if inFence {
		bad(len(lines), "a code block that does not end")
	}
	p.text = strings.Join(text, "\n")
	if strings.ContainsAny(src, "\u2014\u2013") {
		bad(1, "a long dash")
	}
	return p, problems
}

func (p sitePage) links() []siteLink {
	var out []siteLink
	for _, m := range siteLinks.FindAllStringSubmatch(p.text, -1) {
		out = append(out, siteLink{image: m[1] == "!", to: m[2]})
	}
	return out
}

func sitePagesOnDisk(t *testing.T) map[string]sitePage {
	t.Helper()
	pages := map[string]sitePage{}
	err := filepath.WalkDir(siteDir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(siteDir, file)
		if err != nil {
			return err
		}
		slug, isPage := strings.CutSuffix(filepath.ToSlash(rel), ".md")
		if !isPage {
			isIndex := path.Base(slug) == "meta.json" || slug == "app.json" || slug == "redirects.json"
			if !isIndex && !slices.Contains([]string{".svg", ".png", ".jpg", ".webp"}, path.Ext(slug)) {
				t.Errorf("docs/site has only pages, images, meta.json, app.json and redirects.json: %s", rel)
			}
			return nil
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		p, problems := parseSitePage(slug, string(data))
		for _, s := range problems {
			t.Errorf("%s.md: %s", slug, s)
		}
		pages[slug] = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return pages
}

func TestSitePages(t *testing.T) {
	pages := sitePagesOnDisk(t)
	for slug, anchors := range sitePages {
		p, ok := pages[slug]
		if !ok {
			t.Errorf("docs/site/%s.md is gone, and others link to it", slug)
			continue
		}
		for _, a := range anchors {
			if !p.anchors[a] {
				t.Errorf("%s.md has no heading for #%s, and others link to it", slug, a)
			}
		}
	}
	for slug := range pages {
		if _, ok := sitePages[slug]; !ok {
			t.Errorf("%s.md is not in sitePages: add it there", slug)
		}
	}
}

// The public docs order their side panel by meta.json, and leave out what it
// does not name.
func TestSiteIndex(t *testing.T) {
	pages := sitePagesOnDisk(t)
	named := map[string]bool{}
	var read func(dir string)
	read = func(dir string) {
		var meta struct {
			Title string   `json:"title"`
			Root  bool     `json:"root"`
			Pages []string `json:"pages"`
		}
		siteJSON(t, path.Join(dir, "meta.json"), &meta)
		if meta.Title == "" || meta.Root != (dir == "") {
			t.Errorf("%s: a title is missing, or root is wrong: only the top one has it", path.Join(dir, "meta.json"))
		}
		for _, name := range meta.Pages {
			at := path.Join(dir, name)
			if _, ok := pages[at]; ok {
				named[at] = true
			} else if st, err := os.Stat(filepath.Join(siteDir, filepath.FromSlash(at))); err == nil && st.IsDir() {
				read(at)
			} else {
				t.Errorf("%s names %s, which is not there", path.Join(dir, "meta.json"), name)
			}
		}
	}
	read("")
	for slug := range pages {
		if !named[slug] {
			t.Errorf("%s.md is in no meta.json: the public docs would not list it", slug)
		}
	}
	var app map[string]string
	siteJSON(t, "app.json", &app)
	for _, k := range []string{"name", "tagline", "status", "github", "license"} {
		if app[k] == "" {
			t.Errorf("app.json has no %s", k)
		}
		delete(app, k)
	}
	if len(app) > 0 { // the version comes from the release's tag
		t.Errorf("app.json has more than the public docs take: %v", app)
	}
}

func siteJSON(t *testing.T, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(siteDir, filepath.FromSlash(name)))
	if err == nil {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		t.Fatalf("docs/site/%s: %v", name, err)
	}
}

func TestSiteLinks(t *testing.T) {
	pages := sitePagesOnDisk(t)
	nav, err := os.ReadFile("../../web/src/lib/nav.ts")
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]bool{}
	for _, m := range siteRoute.FindAllStringSubmatch(string(nav), -1) {
		routes[m[1]] = true
	}
	if !routes["/sync/connections"] {
		t.Fatal("no routes found in web/src/lib/nav.ts")
	}
	routes["/sync/new"] = true // a page that no list in nav.ts has
	for slug, p := range pages {
		for _, l := range p.links() {
			if route, ok := strings.CutPrefix(l.to, "dashboard:"); ok {
				if !routes[route] {
					t.Errorf("%s.md: the dashboard has no page %s", slug, route)
				}
				continue
			}
			if strings.HasPrefix(l.to, "https://") || strings.HasPrefix(l.to, "http://127.0.0.1:") {
				continue
			}
			to, anchor, _ := strings.Cut(l.to, "#")
			at := path.Join(path.Dir(slug), to)
			if l.image {
				// Only what is in docs/site gets into the dashboard.
				if _, err := os.Stat(filepath.Join(siteDir, filepath.FromSlash(at))); err != nil || !filepath.IsLocal(at) {
					t.Errorf("%s.md: no image in docs/site: %s", slug, l.to)
				}
				continue
			}
			target := p
			if to != "" {
				name, isPage := strings.CutSuffix(at, ".md")
				var ok bool
				if target, ok = pages[name]; !ok || !isPage {
					t.Errorf("%s.md: a link to a page that is not there: %s", slug, l.to)
					continue
				}
			}
			if anchor != "" && !target.anchors[anchor] {
				t.Errorf("%s.md: no heading for %s", slug, l.to)
			}
		}
	}
}

// siteCommandProblem checks the words after "ferrybox" in a page against the
// commands and flags there are.
func siteCommandProblem(root *compNode, line string) string {
	node := root
	words := siteWords(line)
	for i, w := range words {
		if flag := strings.SplitN(w, "=", 2)[0]; siteFlag.MatchString(flag) {
			name := strings.TrimLeft(flag, "-")
			if name != "h" && !slices.ContainsFunc(node.flags, func(f compFlag) bool { return f.name == name }) {
				return fmt.Sprintf("%s has no flag -%s", node.path, name)
			}
			continue
		}
		next := slices.IndexFunc(node.subs, func(n *compNode) bool { return n.name == w })
		if next >= 0 && !strings.HasPrefix(strings.Join(words[:i], " "), "-") {
			node = node.subs[next]
			continue
		}
		if node == root || (len(node.subs) > 0 && len(node.args) == 0 && i > 0 && words[i-1] == node.name) {
			return fmt.Sprintf("%s has no command %s", node.path, w)
		}
	}
	return ""
}

// siteWords splits a command as far as its end: a comment, a pipe or a
// redirect. What is in quotes is one word.
func siteWords(line string) []string {
	var out []string
	var word strings.Builder
	quote := rune(0)
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
		}
		word.Reset()
	}
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\\':
			flush()
		case (r == '#' && word.Len() == 0) || strings.ContainsRune("|&;<>)", r):
			flush()
			return out
		default:
			word.WriteRune(r)
		}
	}
	flush()
	return out
}

func TestSiteCommands(t *testing.T) {
	tree := completionTree()
	found := 0
	for slug, p := range sitePagesOnDisk(t) {
		// A command that goes on on the next line is one line here.
		code := strings.Split(strings.ReplaceAll(strings.Join(p.code, "\n"), "\\\n", " "), "\n")
		for _, line := range code {
			before, _, _ := strings.Cut(line, " #")
			if strings.HasPrefix(strings.TrimSpace(before), "brew ") || strings.HasPrefix(before, "docker run") {
				continue
			}
			m := siteCommand.FindStringSubmatch(before)
			if m == nil {
				continue
			}
			found++
			if s := siteCommandProblem(tree, strings.TrimPrefix(m[1], "ferrybox ")); s != "" {
				t.Errorf("%s.md: %s\n\t%s", slug, s, line)
			}
		}
	}
	if found < 100 {
		t.Errorf("only %d commands found in docs/site: the test does not see them", found)
	}
}

// The checks above find what they are for.
func TestSiteChecks(t *testing.T) {
	const head = "---\ntitle: T\ndescription: D.\n---\n"
	for src, want := range map[string]string{
		"# no front matter\n":             "front matter",
		head + "# Title\n":                "headings are",
		head + "a <b>word</b>\n":          "HTML",
		head + "a {value}\n":              "HTML",
		head + "import x from 'y'\n":      "import",
		head + "> [!CAUTION]\n":           "callouts",
		head + "| a | b | c | d |\n":      "more than 3",
		head + "```\nx\n```\n":            "without a language",
		head + "```bash\nx\n":             "does not end",
		head + "## A\n\n## A\n":           "two headings",
		head + "one \u2014 two\n":         "long dash",
		head + "`<a>` and `{b}` | text\n": "",
	} {
		_, problems := parseSitePage("t", src)
		if got := strings.Join(problems, "; "); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%q: got %q, want %q", src, got, want)
		}
	}
	tree := completionTree()
	for line, want := range map[string]string{
		"keys new -t ed25519-sk yubi":    "",
		"keys new -type ed25519-sk":      "no flag -type",
		"keys make laptop":               "no command make",
		"key ls":                         "no command key",
		"hosts login vps -run 'cd /srv'": "",
		"aws db url -docker p db # x":    "",
		"setup --remove-https":           "",
		"sync conections ls":             "no command conections",
	} {
		if got := siteCommandProblem(tree, line); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("ferrybox %s: got %q, want %q", line, got, want)
		}
	}
}
