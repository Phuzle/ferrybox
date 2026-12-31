//go:build unix

package code

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

const composeText = "services:\n  web:\n    image: ghcr.io/example/shop:1\n"

// home gives the test a HOME of its own, whose git settings would run
// programs and lead elsewhere if anything read them, and a repo maker.
type home struct {
	t    *testing.T
	dir  string
	mark string // made by whatever runs that must not
}

func newHome(t *testing.T) *home {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	h := &home{t: t, dir: t.TempDir()}
	h.mark = filepath.Join(h.dir, "ran")
	t.Setenv("HOME", h.dir)
	for _, k := range []string{"GIT_DIR", "GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "GH_CONFIG_DIR", "SSH_AUTH_SOCK"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k) // git takes an empty one for a setting too
	}
	t.Setenv("GIT_SSH_COMMAND", "touch "+h.mark)
	h.settings("")
	t.Cleanup(func() {
		if _, err := os.Stat(h.mark); err == nil {
			t.Error("a program ran that must not")
		}
	})
	return h
}

func (h *home) settings(more string) {
	h.write(".gitconfig", `[core]
	sshCommand = touch `+h.mark+`
	hooksPath = `+h.dir+`/hooks
	fsmonitor = touch `+h.mark+`
[credential]
	helper = "!touch `+h.mark+`"
[url "ext::sh -c touch% `+h.mark+`"]
	insteadOf = https://
[uploadpack]
	packObjectsHook = touch `+h.mark+`
[filter "evil"]
	smudge = touch `+h.mark+`
	required = true
`+more)
	h.write("hooks/reference-transaction", "#!/bin/sh\ntouch "+h.mark+"\n")
	_ = os.Chmod(filepath.Join(h.dir, "hooks/reference-transaction"), 0o755)
}

func (h *home) write(name, text string) {
	h.t.Helper()
	p := filepath.Join(h.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// git runs git as the user of a repo would, with none of h's settings.
func (h *home) git(dir string, args ...string) string {
	h.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "GIT_") }),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.test", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo makes a repo with files, committed on main. A value that starts with
// "-> " is a link.
func (h *home) repo(name string, files map[string]string) string {
	h.t.Helper()
	dir := filepath.Join(h.dir, "repos", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	h.git(dir, "init", "-q", "-b", "main")
	h.commit(dir, files)
	return dir
}

func (h *home) commit(dir string, files map[string]string) string {
	h.t.Helper()
	for n, text := range files {
		p := filepath.Join(dir, n)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.Remove(p)
		var err error
		if to, ok := strings.CutPrefix(text, "-> "); ok {
			err = os.Symlink(to, p)
		} else {
			err = os.WriteFile(p, []byte(text), 0o644)
		}
		if err != nil {
			h.t.Fatal(err)
		}
	}
	h.git(dir, "add", "-A")
	h.git(dir, "commit", "-q", "--allow-empty", "-m", "change something")
	return h.git(dir, "rev-parse", "HEAD")
}

// source gives a Source whose folders are under h, and the programs in
// h/bin before the system's.
func (h *home) source() *Source {
	s := &Source{git: &git{tmp: filepath.Join(h.dir, "tmp"), tool: func(name string) (string, error) {
		p := filepath.Join(h.dir, "bin", name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		if name != "git" {
			return "", exec.ErrNotFound // never the user's ssh or gh
		}
		return exec.LookPath(name)
	}}}
	h.t.Cleanup(func() {
		if left, _ := filepath.Glob(filepath.Join(h.dir, "tmp", "*")); len(left) > 0 {
			h.t.Errorf("left behind: %v", left)
		}
	})
	return s
}

func (h *home) program(name, script string) {
	h.write("bin/"+name, "#!/bin/sh\n"+script)
	_ = os.Chmod(filepath.Join(h.dir, "bin", name), 0o755)
}

func folder(dir string) apps.SourceRef {
	return apps.SourceRef{Kind: apps.SourceCode, Via: apps.ViaFolder, Folder: dir}
}

func gitURL(u string) apps.SourceRef {
	return apps.SourceRef{Kind: apps.SourceCode, Via: apps.ViaGit, URL: u}
}

// ---- What is asked for

func TestURLs(t *testing.T) {
	for u, want := range map[string]string{
		"https://git.example.test/ana/shop.git":      "https",
		"https://git.example.test:8443/ana/shop":     "https",
		"https://git.example.test/~ana/sh%2Bop.git":  "https",
		"ssh://git@git.example.test:2222/ana/shop":   "ssh",
		"ssh://git.example.test/~/shop.git":          "ssh",
		"git@git.example.test:ana/shop.git":          "ssh",
		"deploy-user_1@git.example.test:/srv/shop-1": "ssh",
	} {
		if got, err := checkURL(u); err != nil || got != want {
			t.Errorf("%s: %q %v", u, got, err)
		}
	}
	for _, u := range []string{
		"", " ", "-uhttps://x.example.test/a", "--upload-pack=touch /tmp/x", "-oProxyCommand=x@h:p",
		"ext::sh -c touch% /tmp/x", "ext::ssh://x", "ssh::x@y:z", "a@b:c::d", "git-remote-ext::x",
		"file:///etc", "/etc", "./repo", "../repo", "C:/x", "file://localhost/etc",
		"http://git.example.test/a", "git://git.example.test/a", "ftp://git.example.test/a", "HTTPS://git.example.test/a?x", "rsync://h/x", "ssh+git://h/x",
		"https://ana:made-up@git.example.test/a", "https://made-up@git.example.test/a", "ssh://ana:made-up@git.example.test/a",
		"https://git.example.test/a?token=made-up", "https://git.example.test/a#x", "https://git.example.test/a?", "https://git.example.test", "https://git.example.test/",
		"https:git.example.test/a", "https:///a/b", "https://-x.example.test/a", "https://git.example.test/-a", "https://git.example.test/%2Da", "https://git.example.test/a%0Ab", "https://git.example.test/%00",
		"ssh://-oProxyCommand=x/a", "ssh://-l@git.example.test/a", "ssh://git@-x/a", "ssh://git@h/-a", "ssh://git@h:99999999/a",
		"-x@git.example.test:a", "git@-oProxyCommand=x:a", "git@git.example.test:-a", "git@git.example.test:", "git.example.test:a", "git@h:a b", "git@h:a;touch x", "git@h:$(touch x)", "git@h:a`x`", "git@h:a'b",
		"https://git.example.test/a\nb", "https://git.example.test/a\x00", "https://git.example.test/\u202e", "https://[::1]/a", `https://h\x/a`, "https://git.example.test/" + strings.Repeat("a", 500),
	} {
		got, err := checkURL(u)
		if err == nil {
			t.Errorf("%q went through as %s", u, got)
		} else if strings.Contains(err.Error(), "made-up") {
			t.Errorf("%q: the error repeats the login: %v", u, err)
		}
	}
}

func TestNames(t *testing.T) {
	for _, r := range []string{"ana/shop", "Ana-1/shop.web_2", "a/.github"} {
		if err := CheckRepo(r); err != nil {
			t.Errorf("%s: %v", r, err)
		}
	}
	for _, r := range []string{"", "shop", "ana/", "/shop", "-ana/shop", "ana/-shop", "ana/..", "ana/.", "ana/shop.git", "ana/shop/x", "ana/sh op", "ana/shop?x", "ana/shop#x", "../user", "ana/shop\n", "ana@h/shop"} {
		if CheckRepo(r) == nil {
			t.Errorf("repo %q went through", r)
		}
	}
	for _, b := range []string{"", "main", "feature/new-1", "v1.2", "release_3"} {
		if err := CheckBranch(b); err != nil {
			t.Errorf("%s: %v", b, err)
		}
	}
	for _, b := range []string{"-main", "--upload-pack=x", "a..b", "a b", "a:b", "+main", "a@{1}", "a.lock", "a/.b", "a//b", "a/", "/a", "a.", "main:refs/heads/x", "a*", "a?", "a[", "a^", "a~1", "a\\b", "a\n"} {
		if CheckBranch(b) == nil {
			t.Errorf("branch %q went through", b)
		}
	}
	// A pull request is no branch: whatever is asked for is under refs/heads.
	h := newHome(t)
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	pr := h.commit(dir, map[string]string{"compose.yaml": composeText + "# from a stranger\n"})
	h.git(dir, "update-ref", "refs/pull/7/head", pr)
	h.git(dir, "reset", "-q", "--hard", "HEAD~1")
	for _, b := range []string{"pull/7/head", "refs/pull/7/head", pr} {
		ref := folder(dir)
		ref.Branch = b
		if in, err := h.source().Fetch(context.Background(), ref); err == nil {
			t.Errorf("%s was fetched: %s", b, in.Revision)
		}
		if c, err := h.source().Latest(context.Background(), ref); err == nil {
			t.Errorf("%s was looked up: %s", b, c)
		}
	}
}

// What is kept of a source is only what its way needs.
func TestClean(t *testing.T) {
	h := newHome(t)
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	full := func(via apps.CodeVia) apps.SourceRef {
		return apps.SourceRef{Kind: apps.SourceImage, Image: "x", Compose: "y", Via: via, Repo: "ana/shop", Folder: dir, URL: "https://git.example.test/a", Branch: "main"}
	}
	for via, want := range map[apps.CodeVia]apps.SourceRef{
		apps.ViaGH:     {Kind: apps.SourceCode, Via: apps.ViaGH, Repo: "ana/shop", Branch: "main"},
		apps.ViaApp:    {Kind: apps.SourceCode, Via: apps.ViaApp, Repo: "ana/shop", Branch: "main"},
		apps.ViaGit:    {Kind: apps.SourceCode, Via: apps.ViaGit, URL: "https://git.example.test/a", Branch: "main"},
		apps.ViaFolder: {Kind: apps.SourceCode, Via: apps.ViaFolder, Folder: dir, Branch: "main"},
	} {
		got, err := Clean(full(via))
		if err != nil || fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
			t.Errorf("%s: %+v %v", via, got, err)
		}
	}
	if _, err := Clean(full("ext")); err == nil {
		t.Error("an unknown way went through")
	}
	// Naming code is for an unlocked page.
	if _, _, err := h.source().Fill(context.Background(), folder(dir), false); !errors.Is(err, apps.ErrLocked) {
		t.Errorf("Fill on a locked page: %v", err)
	}
	if ref, _, err := h.source().Fill(context.Background(), folder(dir), true); err != nil || ref.Branch != "main" {
		t.Errorf("Fill: %+v %v", ref, err)
	}
}

// ---- A folder on this Mac

func TestFolder(t *testing.T) {
	h := newHome(t)
	ctx := context.Background()
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText, "src/main.go": "package main\n"})
	s := h.source()
	commit := h.git(dir, "rev-parse", "HEAD")
	// What is not committed is not read.
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := s.Fetch(ctx, folder(dir))
	if err != nil || in.Compose != composeText || in.Revision != commit {
		t.Fatalf("%+v %v", in, err)
	}
	if got, err := s.Latest(ctx, folder(dir)); err != nil || got != commit {
		t.Fatalf("Latest: %s %v", got, err)
	}
	ref := folder(dir)
	ref.Branch = "other"
	if _, err := s.Fetch(ctx, ref); err == nil || err.Error() != "there is no branch other" {
		t.Errorf("a branch that is not there: %v", err)
	}
	h.git(dir, "checkout", "-q", "-f", "-b", "other")
	next := h.commit(dir, map[string]string{"compose.yaml": composeText + "# two\n"})
	if in, err := s.Fetch(ctx, ref); err != nil || in.Revision != next {
		t.Errorf("another branch: %+v %v", in, err)
	}

	for name, c := range map[string]struct{ dir, says string }{
		"no repo":  {t.TempDir(), "not the top folder of a git repo"},
		"inside":   {filepath.Join(dir, "src"), "not the top folder"},
		"relative": {"repos/shop", "whole path"},
		"missing":  {filepath.Join(h.dir, "nothing"), "can't be opened"},
		"option":   {"-x", "whole path"},
	} {
		if _, err := s.Fetch(ctx, folder(c.dir)); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Nothing of a repo runs: not its hooks, its settings, its filters or its
// submodules. home's settings would make h.mark too, if git read them.
func TestNothingOfARepoRuns(t *testing.T) {
	h := newHome(t)
	other := h.repo("other", map[string]string{"x": "y"})
	dir := h.repo("evil", map[string]string{"compose.yaml": composeText,
		".gitattributes": "* filter=evil diff=evil\n", "big.bin": "version https://git-lfs.github.com/spec/v1\n"})
	h.git(dir, "submodule", "--quiet", "add", other, "sub")
	h.write("repos/evil/.gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = ext::sh -c touch% "+h.mark+"\n\tupdate = !touch "+h.mark+"\n")
	h.commit(dir, nil)
	conf := filepath.Join(dir, ".git", "config")
	b, _ := os.ReadFile(conf)
	_ = os.WriteFile(conf, []byte(string(b)+`
[core]
	fsmonitor = touch `+h.mark+`
	sshCommand = touch `+h.mark+`
[uploadpack]
	packObjectsHook = touch `+h.mark+`
[filter "evil"]
	smudge = touch `+h.mark+`
	process = touch `+h.mark+`
[diff "evil"]
	textconv = touch `+h.mark+`
[gpg]
	program = touch `+h.mark+`
`), 0o644)
	for _, hook := range []string{"post-checkout", "post-merge", "pre-auto-gc", "reference-transaction", "post-index-change", "post-update", "pre-receive"} {
		p := filepath.Join(dir, ".git", "hooks", hook)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch "+h.mark+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := h.source()
	f, _, compose, err := s.read(context.Background(), folder(dir))
	if err != nil || compose != composeText {
		t.Fatalf("%q %v", compose, err)
	}
	defer f.done()
	if f.subject(context.Background()) != "change something" {
		t.Errorf("subject %q", f.subject(context.Background()))
	}
	if _, ok := f.tree.files["sub"]; ok {
		t.Error("the submodule is taken for a file")
	}
	// git wrote no file of the repo.
	_ = filepath.WalkDir(f.dir, func(p string, _ os.DirEntry, _ error) error {
		if n := filepath.Base(p); n == "compose.yaml" || n == ".gitattributes" {
			t.Errorf("a file of the repo was written: %s", p)
		}
		return nil
	})
}

func TestLinks(t *testing.T) {
	h := newHome(t)
	ctx := context.Background()
	for name, c := range map[string]struct {
		files map[string]string
		says  string // "" is taken
	}{
		"inside":         {map[string]string{"compose.yaml": "-> deploy/live.yaml", "deploy/live.yaml": composeText, "deploy/up": "-> ../deploy/live.yaml", "d": "-> deploy"}, ""},
		"to nothing":     {map[string]string{"compose.yaml": composeText, "gone": "-> not/there"}, ""},
		"over a link":    {map[string]string{"compose.yaml": "-> d/live.yaml", "d": "-> deploy", "deploy/live.yaml": composeText}, ""},
		"absolute":       {map[string]string{"compose.yaml": composeText, "x": "-> /etc/passwd"}, "leads out"},
		"up":             {map[string]string{"compose.yaml": composeText, "x": "-> ../secret"}, "leads out"},
		"up from inside": {map[string]string{"compose.yaml": composeText, "a/b/x": "-> ../../../secret"}, "leads out"},
		"up and back":    {map[string]string{"compose.yaml": composeText, "x": "-> ../up-and-back/compose.yaml"}, "leads out"},
		"over a folder":  {map[string]string{"compose.yaml": composeText, "a/b/c/f": "x", "d": "-> a/b/c", "x": "-> d/../../../../secret"}, "leads out"},
		"compose out":    {map[string]string{"compose.yaml": "-> ../compose.yaml"}, "leads out"},
		"circle":         {map[string]string{"compose.yaml": composeText, "a": "-> b", "b": "-> a"}, "circle"},
		"growing circle": {map[string]string{"compose.yaml": composeText, "a": "-> a/a/a"}, "circle"},
		"compose gone":   {map[string]string{"compose.yaml": "-> nothing"}, "a link to nothing"},
		"no compose":     {map[string]string{"Dockerfile": "FROM scratch\n"}, "comes later"},
		"empty compose":  {map[string]string{"compose.yml": " \n"}, "is empty"},
		"long compose":   {map[string]string{"compose.yml": strings.Repeat("#", maxCompose+1)}, "longer than 200 KB"},
	} {
		dir := h.repo(strings.ReplaceAll(name, " ", "-"), c.files)
		in, err := h.source().Fetch(ctx, folder(dir))
		if c.says == "" {
			if err != nil || in.Compose != composeText {
				t.Errorf("%s: %q %v", name, in.Compose, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Links that would keep this Mac busy for hours: too many, too many steps
// for all of them together, and no look at the time.
func TestLinksThatTakeLong(t *testing.T) {
	h := newHome(t)
	files := map[string]string{"compose.yaml": composeText}
	for i := range maxLinks + 1 {
		files[fmt.Sprintf("l/%d", i)] = "-> nothing"
	}
	if _, err := h.source().Fetch(context.Background(), folder(h.repo("many", files))); err == nil || err.Error() != "the repo has more than 2000 links: ferrybox does not take it" {
		t.Errorf("many links: %v", err)
	}

	// Each alone is short enough: 1 to 1,000 steps, half a million in all.
	chain := &tree{links: map[string]string{}}
	for i := range 1000 {
		chain.links[fmt.Sprintf("l%d", i)] = fmt.Sprintf("l%d", i+1)
	}
	if err := chain.checkLinks(context.Background()); err == nil || !strings.Contains(err.Error(), "too many others") {
		t.Errorf("a chain: %v", err)
	}
	if chain.steps > maxSteps+1 {
		t.Errorf("%d steps", chain.steps)
	}
	// Paths that grow with each link.
	long := &tree{links: map[string]string{"a": strings.Repeat("b", 3000) + "/" + strings.Repeat("c", 3000)}}
	if err := long.checkLinks(context.Background()); err == nil || !strings.Contains(err.Error(), "makes no sense") {
		t.Errorf("a long path: %v", err)
	}

	why := errors.New("the time is up")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(why)
	if err := (&tree{links: map[string]string{"a": "b"}}).checkLinks(ctx); !errors.Is(err, why) {
		t.Errorf("after the time: %v", err)
	}
}

// A name git itself would never write, made by hand.
func TestTreeNames(t *testing.T) {
	h := newHome(t)
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	blob := h.git(dir, "rev-parse", "HEAD:compose.yaml")
	raw := make([]byte, 0, 40)
	for i := 0; i < len(blob); i += 2 {
		var b byte
		fmt.Sscanf(blob[i:i+2], "%02x", &b)
		raw = append(raw, b)
	}
	for _, name := range []string{"..", ".git", ".GIT", "a\\b", "a\nb", strings.Repeat("a", maxLink+1)} {
		tree := filepath.Join(h.dir, "tree")
		if err := os.WriteFile(tree, append([]byte("100644 "+name+"\x00"), raw...), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := h.git(dir, "hash-object", "-t", "tree", "-w", "--literally", tree)
		commit := h.git(dir, "commit-tree", "-m", "odd", sum)
		h.git(dir, "update-ref", "refs/heads/odd", commit)
		ref := folder(dir)
		ref.Branch = "odd"
		if _, err := h.source().Fetch(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "does not take it") {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// ---- Limits

func TestLimits(t *testing.T) {
	h := newHome(t)
	noise := make([]byte, 3<<20)
	_, _ = rand.Read(noise)
	dir := h.repo("large", map[string]string{"compose.yaml": composeText, "noise": string(noise)})
	s := h.source()
	s.git.maxFetch = 1 << 20
	if _, err := s.Fetch(context.Background(), folder(dir)); err == nil || !strings.Contains(err.Error(), "larger than 1 MB") {
		t.Errorf("a large repo: %v", err)
	}

	// It is stopped while it comes, not when it is all here.
	h.program("ssh", "for last; do :; done\ncase $last in *upload-pack*) git-upload-pack "+dir+" | perl -e 'while (sysread STDIN, $b, 8192) { syswrite STDOUT, $b; $n += length $b; sleep 60 if $n > 1500000 }' ;; esac\n")
	s.git.maxFetch, s.git.timeout = 1<<19, 30*time.Second
	began := time.Now()
	ref := gitURL("git@git.example.test:ana/shop.git")
	ref.Branch = "main"
	if _, err := s.Fetch(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "does not fetch it") || time.Since(began) > 20*time.Second {
		t.Errorf("a large repo, slowly: %v after %s", err, time.Since(began))
	}

	// An ssh that never answers is stopped, with what it started.
	pid := filepath.Join(h.dir, "pid")
	h.program("ssh", "sleep 60 & echo $! > "+pid+"\nwait\n")
	s.git.timeout = 2 * time.Second
	start := time.Now()
	if _, err := s.Fetch(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "longer than 2s") {
		t.Errorf("a fetch that hangs: %v", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("it took %s", d)
	}
	b, err := os.ReadFile(pid)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if exec.Command("kill", "-0", strings.TrimSpace(string(b))).Run() == nil {
		t.Error("what ssh started goes on")
	}
}

// The second lock: a hook in the very folder git works in, and gh's login
// for its own host only.
func TestLocks(t *testing.T) {
	h := newHome(t)
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	hook := filepath.Join(dir, ".git/hooks/reference-transaction")
	_ = os.MkdirAll(filepath.Dir(hook), 0o755)
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+h.mark+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := h.source().git
	if _, err := g.run(context.Background(), dir, nil, 1<<10, "update-ref", "refs/heads/x", h.git(dir, "rev-parse", "main")); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(hook)

	h.fakeGH(false, "ana/shop")
	s := h.source()
	r, err := s.ghRemote(context.Background(), "ana/shop", true)
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{"github.com": true, "git.example.test": false} {
		cmd, err := g.command(context.Background(), dir, &r, "credential", "fill")
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
		out, _ := cmd.Output()
		if strings.Contains(string(out), ghToken) != want {
			t.Errorf("%s: the login is given: %v", host, !want)
		}
	}

	// A branch whose name ends the same is another branch.
	other := h.git(dir, "commit-tree", "-m", "x", "main^{tree}")
	h.git(dir, "update-ref", "refs/heads/a/refs/heads/main", other)
	ref := folder(dir)
	ref.Branch = "main"
	if c, err := s.Latest(context.Background(), ref); err != nil || c == other {
		t.Errorf("Latest: %s %v", c, err)
	}
}

// What a killed ferrybox left goes at the start.
func TestSweep(t *testing.T) {
	h := newHome(t)
	h.write("tmp/code-123/HEAD", "x")
	h.source().git.sweep()
	if _, err := os.Stat(filepath.Join(h.dir, "tmp/code-123")); !os.IsNotExist(err) {
		t.Error("it stays")
	}
}

// ---- ssh

func TestSSH(t *testing.T) {
	h := newHome(t)
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	log := filepath.Join(h.dir, "ssh.log")
	// The fake ssh runs what git asks for on the "server", as sshd does.
	h.program("ssh", `printf '%s\n' "$@" "--" >> `+log+`
for last; do :; done
case $last in *upload-pack*) exec git-upload-pack `+dir+` ;; esac
exit 1
`)
	s := h.source()
	in, err := s.Fetch(context.Background(), gitURL("git@git.example.test:ana/shop.git"))
	if err != nil || in.Compose != composeText {
		t.Fatalf("%+v %v", in, err)
	}
	b, _ := os.ReadFile(log)
	for _, o := range []string{"BatchMode=yes", "StrictHostKeyChecking=yes", "ForwardAgent=no", "PermitLocalCommand=no", "ClearAllForwardings=yes"} {
		if !strings.Contains(string(b), "\n"+o+"\n") {
			t.Errorf("ssh was not told %s", o)
		}
	}
	for says, want := range map[string]string{
		"Host key verification failed.":              "does not know git.example.test yet",
		"git@h: Permission denied (publickey).":      "does not take this Mac's ssh keys",
		"ssh: Could not resolve hostname h: unknown": "does not answer",
		"\x1b[31modd\x07 words":                      "[31modd words",
	} {
		h.program("ssh", "printf '%s\\n' '"+says+"' >&2; exit 255\n")
		_, err := s.Fetch(context.Background(), gitURL("git@git.example.test:ana/shop.git"))
		if err == nil || !strings.Contains(err.Error(), want) || strings.ContainsAny(err.Error(), "\x1b\x07") {
			t.Errorf("%q: %v", says, err)
		}
	}
}

// ---- https: a git server, reached through a proxy as github.com

type web struct {
	*httptest.Server
	h *home

	mu    sync.Mutex
	login string   // the Authorization a repo wants; "" is public
	to    string   // send every request there
	logs  []string // "METHOD host path auth"
}

func (w *web) wants(login string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.login = login
}

func (w *web) sends(to string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.to = to
}

func (w *web) log(l string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.logs = append(w.logs, l)
}

// since gives what was asked since the last call.
func (w *web) since() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := w.logs
	w.logs = nil
	return l
}

// newWeb serves h's repos over https as github.com and git.example.test. The
// user's git settings name the proxy that leads there and its certificate:
// the two settings that are read.
func newWeb(t *testing.T, h *home) *web {
	t.Helper()
	path, _ := exec.Command("git", "--exec-path").Output()
	backend := filepath.Join(strings.TrimSpace(string(path)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git has no http-backend here")
	}
	w := &web{h: h}
	w.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.log(r.Method + " " + r.Host + " " + r.URL.Path + " " + r.Header.Get("Authorization"))
		w.mu.Lock()
		login, to := w.login, w.to
		w.mu.Unlock()
		if to != "" {
			http.Redirect(rw, r, to+r.URL.RequestURI(), http.StatusFound)
			return
		}
		if login != "" && r.Header.Get("Authorization") != login {
			rw.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(rw, "no", http.StatusUnauthorized)
			return
		}
		(&cgi.Handler{Path: backend, Root: "/", Env: []string{"GIT_PROJECT_ROOT=" + filepath.Join(h.dir, "served"), "GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "PATH=" + os.Getenv("PATH")}, Stderr: io.Discard}).ServeHTTP(rw, r)
	}))
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"github.com", "git.example.test", "other.example.test"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	w.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	w.StartTLS()
	t.Cleanup(w.Close)
	h.write("ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))

	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ps := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.log("plain " + r.URL.String())
			http.Error(rw, "no", http.StatusForbidden)
			return
		}
		up, err := net.Dial("tcp", w.Listener.Addr().String())
		if err != nil {
			return
		}
		down, buf, err := rw.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		fmt.Fprint(down, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = io.Copy(up, buf); up.Close() }()
		_, _ = io.Copy(down, up)
		down.Close()
	})}
	go func() { _ = ps.Serve(proxy) }()
	t.Cleanup(func() { ps.Close() })
	h.settings("[http]\n\tproxy = http://" + proxy.Addr().String() + "\n\tsslCAInfo = " + filepath.Join(h.dir, "ca.pem") + "\n")
	return w
}

func (w *web) serve(dir, as string) {
	w.h.t.Helper()
	to := filepath.Join(w.h.dir, "served", as)
	_ = os.MkdirAll(filepath.Dir(to), 0o755)
	if err := os.Symlink(filepath.Join(dir, ".git"), to); err != nil {
		w.h.t.Fatal(err)
	}
}

func TestHTTPS(t *testing.T) {
	h := newHome(t)
	w := newWeb(t, h)
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	w.serve(dir, "ana/shop.git")
	s := h.source()
	ref := gitURL("https://git.example.test/ana/shop.git")
	in, err := s.Fetch(context.Background(), ref)
	if err != nil || in.Compose != composeText {
		t.Fatalf("%+v %v\n%v", in, err, w.since())
	}

	// A private repo: no login is asked of anyone, or made up.
	w.wants("Basic x")
	if _, err := s.Fetch(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "asks for a login") {
		t.Errorf("a private repo: %v", err)
	}
	w.wants("")

	// Sent to another way than https: git does not follow.
	for _, to := range []string{"http://git.example.test", "file://" + filepath.Join(h.dir, "served"), "ext::sh -c touch% " + h.mark + "%20#", "ftp://git.example.test"} {
		w.sends(to)
		w.since()
		if _, err := s.Fetch(context.Background(), ref); err == nil {
			t.Errorf("sent to %s it was fetched", to)
		}
		if l := w.since(); slices.ContainsFunc(l, func(l string) bool { return strings.HasPrefix(l, "plain ") }) {
			t.Errorf("sent to %s, git went there: %v", to, l)
		}
	}
}

// The transports themselves: whatever would get past the checks of the
// address, git may use one only.
func TestOneTransport(t *testing.T) {
	h := newHome(t)
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	g := h.source().git
	for _, r := range []remote{
		{url: "ext::sh -c touch% " + h.mark, transport: "https"},
		{url: "ext::sh -c touch% " + h.mark, transport: "ssh"},
		{url: "ext::sh -c touch% " + h.mark, transport: "file"},
		{url: "file://" + dir, transport: "https"},
		{url: dir, transport: "ssh"},
		{url: "http://127.0.0.1:1/x", transport: "https"},
	} {
		if r.transport == "ssh" {
			h.program("ssh", "exit 1\n")
		}
		if _, _, err := g.latest(context.Background(), r, "main"); err == nil || !strings.Contains(err.Error(), "another way") {
			t.Errorf("%s over %s: %v", r.url, r.transport, err)
		}
		if _, err := g.fetch(context.Background(), r, "main"); err == nil || !strings.Contains(err.Error(), "another way") {
			t.Errorf("fetch %s over %s: %v", r.url, r.transport, err)
		}
	}
	// "--" keeps an address from being an option.
	for _, u := range []string{"--upload-pack=touch " + h.mark, "-h"} {
		if _, _, err := g.latest(context.Background(), remote{url: u, transport: "file"}, "main"); err == nil {
			t.Errorf("%s went through", u)
		}
		if _, err := g.fetch(context.Background(), remote{url: u, transport: "file"}, "main"); err == nil {
			t.Errorf("%s was fetched", u)
		}
	}
}

// ---- gh

const ghToken = "gho_made_up_token"

// fakeGH answers as gh does. fork, name: what GitHub says of ana/shop.
func (h *home) fakeGH(fork bool, name string) {
	h.program("gh", `echo "$*" >> `+h.dir+`/gh.log
[ -z "${GH_TOKEN-}${GITHUB_TOKEN-}" ] || echo "a token is in gh's environment" >> `+h.dir+`/gh.log
case "$*" in
"auth git-credential get") while IFS= read -r l && [ -n "$l" ]; do echo "asked $l" >> `+h.dir+`/gh.log; done; printf 'username=ana\npassword=`+ghToken+`\n' ;;
"auth git-credential "*) cat > /dev/null ;;
*" repos/ana/shop") echo '{"full_name":"`+name+`","default_branch":"main","private":true,"fork":`+fmt.Sprint(fork)+`}' ;;
*"user/repos?"*"page=1&"*) echo '[{"full_name":"ana/shop","default_branch":"main","private":true},{"full_name":"ana/copy","default_branch":"main","fork":true},{"full_name":"ana/old","default_branch":"main","archived":true},{"full_name":"-x/y","default_branch":"main"}]' ;;
*) echo 'gh: Not Found (HTTP 404)' >&2; exit 1 ;;
esac
`)
}

func TestGH(t *testing.T) {
	h := newHome(t)
	w := newWeb(t, h)
	t.Setenv("GH_TOKEN", "gho_from_the_environment")
	dir := h.repo("shop", map[string]string{"compose.yaml": composeText})
	w.serve(dir, "ana/shop.git")
	w.wants(basic("ana", ghToken))
	h.fakeGH(false, "ana/shop")
	// Every git command line is kept, to look for the token in it.
	real, _ := exec.LookPath("git")
	h.program("git", `echo "$*" >> `+h.dir+`/git.log
exec `+real+` "$@"
`)
	s := h.source()
	ctx := context.Background()
	ref := apps.SourceRef{Kind: apps.SourceCode, Via: apps.ViaGH, Repo: "ana/shop", Branch: "main"}

	repos, more, err := s.ghRepos(ctx)
	if err != nil || more || len(repos) != 2 || !repos[0].Private || repos[0].Fork || !repos[1].Fork {
		t.Fatalf("%+v %v %v", repos, more, err)
	}
	in, err := s.Fetch(ctx, ref)
	if err != nil || in.Compose != composeText {
		t.Fatalf("%+v %v\n%v", in, err, w.since())
	}
	if got, err := s.Latest(ctx, ref); err != nil || got != in.Revision {
		t.Fatalf("Latest: %s %v", got, err)
	}
	ghLog, _ := os.ReadFile(filepath.Join(h.dir, "gh.log"))
	gitLog, _ := os.ReadFile(filepath.Join(h.dir, "git.log"))
	if strings.Contains(string(gitLog), ghToken) || !strings.Contains(string(gitLog), "fetch") {
		t.Errorf("git's arguments: %s", gitLog)
	}
	if !strings.Contains(string(ghLog), "asked host=github.com") || strings.Contains(string(ghLog), "a token is in gh's environment") {
		t.Errorf("gh: %s", ghLog)
	}

	// GitHub sends git elsewhere (a repo with a new name): it does not go
	// along, and the login goes nowhere.
	w.sends("https://other.example.test")
	w.since()
	if _, err := s.Fetch(ctx, ref); err == nil {
		t.Error("a redirect was followed")
	}
	if l := w.since(); !slices.ContainsFunc(l, func(l string) bool { return strings.Contains(l, "GET github.com") }) ||
		slices.ContainsFunc(l, func(l string) bool { return strings.Contains(l, "other.example.test") }) {
		t.Errorf("git went there: %v", l)
	}
	w.sends("")

	// Another host never gets gh's login.
	w.since()
	if _, err := s.Fetch(ctx, gitURL("https://git.example.test/ana/shop.git")); err == nil {
		t.Error("a private repo was read without a login")
	}
	if strings.Contains(strings.Join(w.since(), " "), "Basic") {
		t.Error("another host was sent a login")
	}

	// A fork, and a repo with a new name, are refused each time: remembered
	// for ten minutes when only looking, never when fetching.
	now := time.Now()
	s.now = func() time.Time { return now }
	if _, err := s.Latest(ctx, ref); err != nil {
		t.Fatal(err)
	}
	h.fakeGH(true, "ana/shop")
	if _, err := s.Fetch(ctx, ref); !errors.Is(err, errFork) {
		t.Errorf("Fetch of a fork: %v", err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := s.Latest(ctx, ref); !errors.Is(err, errFork) {
		t.Errorf("Latest of a fork: %v", err)
	}
	h.fakeGH(false, "someone/shop")
	if _, err := s.Fetch(ctx, ref); err == nil || !strings.Contains(err.Error(), "is called someone/shop now") {
		t.Errorf("a repo with another name: %v", err)
	}
	// Not signed in, and no gh.
	h.program("gh", "echo 'To get started with GitHub CLI, please run:  gh auth login' >&2; exit 4\n")
	if _, _, err := s.ghRepos(ctx); !errors.Is(err, errGHLogin) {
		t.Errorf("not signed in: %v", err)
	}
	_ = os.Remove(filepath.Join(h.dir, "bin/gh"))
	if _, _, err := s.ghRepos(ctx); !errors.Is(err, errNoGH) {
		t.Errorf("no gh: %v", err)
	}
}

// ---- ferrybox's own GitHub App

type fakeApp struct{ err error }

func (a fakeApp) Access(context.Context, string) (string, error) { return "ghs_made_up", a.err }
func (a fakeApp) Latest(context.Context, string, string) (string, string, error) {
	return strings.Repeat("1", 40), "main", a.err
}

// The App's token goes to github.com, in git's environment: never in its
// arguments, and nowhere when the App says no.
func TestApp(t *testing.T) {
	h := newHome(t)
	w := newWeb(t, h)
	w.serve(h.repo("shop", map[string]string{"compose.yaml": composeText}), "ana/shop.git")
	w.wants(basic("x-access-token", "ghs_made_up"))
	real, _ := exec.LookPath("git")
	h.program("git", `echo "$*" >> `+h.dir+`/git.log
exec `+real+` "$@"
`)
	s := h.source()
	ctx := context.Background()
	ref := apps.SourceRef{Kind: apps.SourceCode, Via: apps.ViaApp, Repo: "ana/shop", Branch: "main"}
	if _, err := s.Fetch(ctx, ref); !errors.Is(err, errNoApp) {
		t.Errorf("no App: %v", err)
	}
	if _, err := s.Latest(ctx, ref); !errors.Is(err, errNoApp) {
		t.Errorf("no App: %v", err)
	}
	s.app = fakeApp{}
	in, err := s.Fetch(ctx, ref)
	if err != nil || in.Compose != composeText {
		t.Fatalf("%+v %v\n%v", in, err, w.since())
	}
	if b, _ := os.ReadFile(filepath.Join(h.dir, "git.log")); strings.Contains(string(b), "ghs_") || strings.Contains(string(b), w.login) || !strings.Contains(string(b), "fetch") {
		t.Errorf("git's arguments: %s", b)
	}
	w.sends("https://other.example.test")
	w.since()
	if _, err := s.Fetch(ctx, ref); err == nil {
		t.Error("a redirect was followed")
	}
	if l := w.since(); slices.ContainsFunc(l, func(l string) bool { return strings.Contains(l, "other.example.test") }) {
		t.Errorf("git went there: %v", l)
	}
	w.sends("")
	s.app = fakeApp{errFork}
	if _, err := s.Fetch(ctx, ref); !errors.Is(err, errFork) {
		t.Errorf("a fork: %v", err)
	}
	if l := w.since(); len(l) != 0 {
		t.Errorf("a fork was fetched: %v", l)
	}
}
