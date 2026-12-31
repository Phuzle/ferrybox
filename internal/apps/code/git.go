package code

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// git runs the system's git as a reader of code nobody has checked: only
// fetches, into a new empty folder each time, with nothing of the user's git
// settings, one transport at a time and no program of the repo's. It never
// writes a repo's files anywhere: they are read out of git's own store.
type git struct {
	// tmp is where the folders are made.
	tmp string
	// tool finds a program (git, ssh, gh).
	tool func(name string) (string, error)
	// The limits; 0 is the default's.
	timeout  time.Duration
	maxFetch int64
	// env is more environment, for tests (a certificate, a log).
	env []string
}

// Limits of a fetch and of what is in it.
const (
	fetchTimeout = 10 * time.Minute
	askTimeout   = 45 * time.Second
	maxFetch     = 500 << 20
	maxTree      = 1 << 30
	maxFiles     = 100_000
	maxCompose   = 200 << 10
)

// remote is where git reads from, checked, and what it may use on the way.
type remote struct {
	url       string // or a path, for file
	transport string // https, ssh or file: the only one git may use
	// config is given to git in its environment, never in its arguments: it
	// may hold a login.
	config [][2]string
	// login: a login goes along, so no redirect is followed.
	login bool
	env   []string
}

var errTooBig = errors.New("it is too big")

// command makes a git command that works in dir (empty, or a repo git made
// there itself).
func (g *git) command(ctx context.Context, dir string, r *remote, args ...string) (*exec.Cmd, error) {
	path, err := g.tool("git")
	if err != nil {
		return nil, errors.New("git is not on this Mac: install it first (xcode-select --install)")
	}
	cmd := exec.CommandContext(ctx, path, args...)
	ownGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	cmd.Dir = dir
	config := [][2]string{
		{"core.hooksPath", "/dev/null"},
		{"core.fsmonitor", "false"},
		{"credential.helper", ""}, // an empty one drops those before it
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
		{"submodule.recurse", "false"},
		{"fetch.recurseSubmodules", "false"},
		{"fetch.unpackLimit", "1"}, // to disk as it comes, where its size is seen
	}
	allow := "none"
	if r != nil {
		allow = r.transport
	}
	// Its own environment, not the daemon's: no GIT_… of the user's goes in.
	env := []string{"PATH=" + filepath.Dir(path) + ":/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C", "LANG=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "SSH_ASKPASS_REQUIRE=never",
		"GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_ALLOW_PROTOCOL=" + allow}
	for _, k := range []string{"HOME", "USER", "LOGNAME", "TMPDIR"} {
		env = append(env, k+"="+os.Getenv(k))
	}
	if r != nil {
		redirects := "initial" // https to https: git allows no other transport
		if r.login {
			redirects = "false"
		}
		config = append(append(config, [2]string{"http.followRedirects", redirects}), r.config...)
		if r.transport == "https" {
			config = append(config, g.network(ctx, path)...)
		}
		if r.transport == "ssh" {
			ssh, err := g.tool("ssh")
			if err != nil {
				return nil, errors.New("ssh is not on this Mac")
			}
			env = append(env, "GIT_SSH_VARIANT=ssh", "GIT_SSH_COMMAND="+remotesh.Quote(ssh)+" -o BatchMode=yes -o StrictHostKeyChecking=yes -o UpdateHostKeys=no"+
				" -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no -o RemoteCommand=none -o RequestTTY=no -o ConnectTimeout=15")
			if a := os.Getenv("SSH_AUTH_SOCK"); a != "" {
				env = append(env, "SSH_AUTH_SOCK="+a) // the user's keys
			}
		}
		env = append(env, r.env...)
	}
	env = append(env, g.env...)
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(config)))
	for i, c := range config {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, c[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, c[1]))
	}
	cmd.Env = env
	return cmd, nil
}

// network gives the two of the user's git settings that say how this network
// is left: its proxy, and the certificates of one that opens https.
func (g *git) network(ctx context.Context, git string) (config [][2]string) {
	for _, key := range []string{"http.proxy", "http.sslCAInfo"} {
		cmd := exec.CommandContext(ctx, git, "config", "--global", "--includes", "--get", key)
		cmd.Dir = "/"
		if out, err := cmd.Output(); err == nil {
			if v := strings.TrimSpace(string(out)); v != "" {
				config = append(config, [2]string{key, v})
			}
		}
	}
	return config
}

// run runs git and gives what it wrote, at most limit bytes of it.
func (g *git) run(ctx context.Context, dir string, r *remote, limit int, args ...string) ([]byte, error) {
	cmd, err := g.command(ctx, dir, r, args...)
	if err != nil {
		return nil, err
	}
	out, errOut := &capped{most: limit}, &capped{most: 64 << 10, quiet: true}
	cmd.Stdout, cmd.Stderr = out, errOut
	if err := cmd.Run(); err != nil {
		if c := context.Cause(ctx); c != nil {
			return nil, c
		}
		if out.over {
			return nil, errTooBig
		}
		return nil, gitError(errOut.String(), r)
	}
	return out.Bytes(), nil
}

// capped keeps the first most bytes; more is an error, or (quiet) left out.
type capped struct {
	bytes.Buffer
	most  int
	quiet bool
	over  bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.most - c.Len(); len(p) > room {
		c.over = true
		if !c.quiet {
			return 0, errTooBig
		}
		c.Buffer.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

// gitError says in words why git failed. git's own words are shown only
// when they are none of those known, without what is not text.
func gitError(stderr string, r *remote) error {
	has := func(s string) bool { return strings.Contains(stderr, s) }
	where := "it"
	if r != nil {
		where = r.name()
	}
	switch {
	case has("Host key verification failed"):
		return fmt.Errorf("this Mac does not know %s yet, or its key has changed: connect to it once in a terminal with ssh, check the key, then try again", where)
	case has("Permission denied (publickey"), has("Permission denied, please try again"):
		return fmt.Errorf("%s does not take this Mac's ssh keys", where)
	case has("could not read Username"), has("could not read Password"), has("Authentication failed"), has("HTTP Basic: Access denied"), has("terminal prompts disabled"):
		return fmt.Errorf("%s asks for a login: over https ferrybox reads public repos only. For a private one use ssh, or GitHub with gh", where)
	case has("couldn't find remote ref"):
		return errNoBranch
	case has("not found"), has("does not exist"), has("does not appear to be a git repository"):
		return fmt.Errorf("there is no such repo at %s, or it is private", where)
	case has("dubious ownership"):
		return errors.New("the folder belongs to another user of this Mac")
	case has("unable to update url base from redirection"), has("redirect"):
		return fmt.Errorf("%s sent ferrybox to another address: write that one", where)
	case has("Could not resolve host"), has("Could not resolve hostname"), has("Connection refused"), has("timed out"), has("Failed to connect"):
		return fmt.Errorf("%s does not answer", where)
	case has("not allowed"):
		return errors.New("the repo leads to another way than https or ssh: ferrybox does not follow it")
	}
	line := ""
	for l := range strings.Lines(stderr) {
		l = strings.TrimSpace(l)
		why, fatal := strings.CutPrefix(l, "fatal: ")
		if line == "" || fatal && !strings.HasPrefix(why, "Could not read from remote") {
			line = why
		}
	}
	if line == "" {
		line = "it said nothing"
	}
	return fmt.Errorf("git could not read it: %s", visible(line))
}

// name is the remote's host, or the folder.
func (r *remote) name() string {
	if r.transport == "file" {
		return r.url
	}
	s := r.url
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	} else {
		s, _, _ = strings.Cut(s, ":")
	}
	s, _, _ = strings.Cut(s, "/")
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

var errNoBranch = errors.New("there is no such branch")

// newFolder makes an own empty folder; done removes it.
func (g *git) newFolder() (dir string, done func(), err error) {
	if err := os.MkdirAll(g.tmp, 0o700); err != nil {
		return "", nil, err
	}
	if dir, err = os.MkdirTemp(g.tmp, "code-"); err != nil { // 0700
		return "", nil, err
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// sweep removes what a killed ferrybox left.
func (g *git) sweep() {
	old, _ := filepath.Glob(filepath.Join(g.tmp, "code-*"))
	for _, d := range old {
		_ = os.RemoveAll(d)
	}
}

// latest asks for the commit branch is at, without fetching it. "" asks for
// the main branch, which it names.
func (g *git) latest(ctx context.Context, r remote, branch string) (commit, name string, err error) {
	dir, done, err := g.newFolder()
	if err != nil {
		return "", "", err
	}
	defer done()
	ctx, cancel := context.WithTimeoutCause(ctx, askTimeout, fmt.Errorf("%s does not answer", r.name()))
	defer cancel()
	if branch == "" {
		out, err := g.run(ctx, dir, &r, 64<<10, "ls-remote", "--symref", "--", r.url, "HEAD")
		if err != nil {
			return "", "", err
		}
		for l := range strings.Lines(string(out)) {
			if rest, ok := strings.CutPrefix(l, "ref: refs/heads/"); ok {
				branch, _, _ = strings.Cut(rest, "\t")
			}
		}
		if branch == "" {
			return "", "", errors.New("it has no main branch: pick a branch")
		}
		if err := CheckBranch(branch); err != nil {
			return "", "", err
		}
	}
	ref := "refs/heads/" + branch
	// git takes the name as a pattern's end: only the ref itself counts.
	out, err := g.run(ctx, dir, &r, 1<<20, "ls-remote", "--heads", "--", r.url, ref)
	if err != nil {
		return "", "", err
	}
	for l := range strings.Lines(string(out)) {
		if sum, name, _ := strings.Cut(strings.TrimRight(l, "\n"), "\t"); name == ref && IsCommit(sum) {
			return sum, branch, nil
		}
	}
	return "", "", errNoBranch
}

// IsCommit says whether s is a commit's whole name.
func IsCommit(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// fetched is one commit of one branch, in a folder of its own.
type fetched struct {
	g      *git
	dir    string
	commit string
	branch string
	tree   *tree
	done   func()
}

// fetch gets branch's newest commit, alone, and checks what is in it. The
// caller calls done.
func (g *git) fetch(ctx context.Context, r remote, branch string) (*fetched, error) {
	if branch == "" {
		_, b, err := g.latest(ctx, r, "")
		if err != nil {
			return nil, err
		}
		branch = b
	}
	dir, done, err := g.newFolder()
	if err != nil {
		return nil, err
	}
	f := &fetched{g: g, dir: dir, branch: branch, done: done}
	if err := f.fetch(ctx, r); err != nil {
		done()
		return nil, err
	}
	return f, nil
}

func (f *fetched) fetch(ctx context.Context, r remote) error {
	g := f.g
	limit, most := g.timeout, g.maxFetch
	if limit == 0 {
		limit = fetchTimeout
	}
	if most == 0 {
		most = maxFetch
	}
	ctx, cancelTime := context.WithTimeoutCause(ctx, limit, fmt.Errorf("fetching it took longer than %s", limit))
	defer cancelTime()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if _, err := g.run(ctx, f.dir, nil, 64<<10, "init", "-q", "--bare", "--template=", "."); err != nil {
		return err
	}
	// git has no limit of its own for what a fetch may bring.
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if folderSize(f.dir) > most {
					cancel(fmt.Errorf("the repo is larger than %d MB: ferrybox does not fetch it", most>>20))
					return
				}
			}
		}
	}()
	const here = "refs/ferrybox/code"
	_, err := g.run(ctx, f.dir, &r, 64<<10, "fetch", "-q", "--depth=1", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance",
		"--no-write-fetch-head", "--", r.url, "+refs/heads/"+f.branch+":"+here)
	if err == nil && folderSize(f.dir) > most {
		err = fmt.Errorf("the repo is larger than %d MB: ferrybox does not take it", most>>20)
	}
	if err != nil {
		cancel(nil)
		<-watched
		return err
	}
	out, err := g.run(ctx, f.dir, nil, 1<<10, "rev-parse", "--verify", "-q", "--end-of-options", here+"^{commit}")
	if err != nil {
		return err
	}
	if f.commit = strings.TrimSpace(string(out)); !IsCommit(f.commit) {
		return errors.New("git gave no commit")
	}
	f.tree, err = f.readTree(ctx)
	return err
}

// folderSize is what the files under dir take.
func folderSize(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if i, err := e.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return n
}

// blob gives a file's content, at most limit bytes.
func (f *fetched) blob(ctx context.Context, sum string, limit int) ([]byte, error) {
	return f.g.run(ctx, f.dir, nil, limit, "cat-file", "blob", sum)
}

// subject is the first line of the commit's message.
func (f *fetched) subject(ctx context.Context) string {
	out, err := f.g.run(ctx, f.dir, nil, 64<<10, "show", "-s", "--no-show-signature", "--format=%s", f.commit)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(visible(string(out)))
}

// isRepo says whether dir is a git repo's top folder, without running git
// there.
func isRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}
