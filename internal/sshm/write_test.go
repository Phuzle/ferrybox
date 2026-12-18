package sshm

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

func mustSet(t *testing.T, f *File, name string, set []Option, unset ...string) *File {
	t.Helper()
	n, err := f.SetHost(name, set, unset)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func opt(kw string, args ...string) Option { return Option{Keyword: kw, Args: args} }

func TestSetHost(t *testing.T) {
	f := &File{Path: "/x/config"}
	f = mustSet(t, f, "web", []Option{opt("HostName", "web.example"), opt("User", "deploy"),
		opt("IdentityFile", "~/.ssh/a key"), opt("IdentityAgent", "/ws/agent.sock")})
	f = mustSet(t, f, "db", []Option{opt("HostName", "db.example"), opt("Port", "2222")})
	want := strings.Join(append(append([]string{}, fileHeader...),
		"",
		"Host web",
		"    HostName web.example",
		"    User deploy",
		`    IdentityFile "~/.ssh/a key"`,
		"    IdentityAgent /ws/agent.sock",
		"",
		"Host db",
		"    HostName db.example",
		"    Port 2222",
		""), "\n")
	if got := string(f.Bytes()); got != want {
		t.Fatalf("new file:\n%s\nwant:\n%s", got, want)
	}

	// A hand edit (a comment, tabs) survives an edit of other keys.
	f, _ = Parse(f.Path, []byte(strings.Replace(string(f.Bytes()), "    User deploy\n", "    # the deploy user\n    User deploy\n", 1)))
	f = mustSet(t, f, "web", []Option{opt("User", "root"), opt("IdentityFile", "~/.ssh/one"), opt("IdentityFile", "~/.ssh/two"),
		opt("ForwardAgent", "no")}, "IdentityAgent")
	want = strings.Join(append(append([]string{}, fileHeader...),
		"",
		"Host web",
		"    HostName web.example",
		"    # the deploy user",
		"    User root",
		"    IdentityFile ~/.ssh/one",
		"    IdentityFile ~/.ssh/two",
		"    ForwardAgent no",
		"",
		"Host db",
		"    HostName db.example",
		"    Port 2222",
		""), "\n")
	if got := string(f.Bytes()); got != want {
		t.Fatalf("edited file:\n%s\nwant:\n%s", got, want)
	}

	opts, err := f.HostOptions("db")
	if err != nil || !reflect.DeepEqual(opts, []Option{opt("HostName", "db.example"), opt("Port", "2222")}) {
		t.Errorf("HostOptions(db) = %v, %v", opts, err)
	}

	f, err = f.RemoveHost("web")
	if err != nil {
		t.Fatal(err)
	}
	want = strings.Join(append(append([]string{}, fileHeader...), "", "Host db", "    HostName db.example", "    Port 2222", ""), "\n")
	if got := string(f.Bytes()); got != want {
		t.Fatalf("after rm:\n%s\nwant:\n%s", got, want)
	}
	if _, err := f.RemoveHost("web"); !errors.Is(err, ErrNoHost) {
		t.Errorf("rm twice: %v", err)
	}
}

func TestSetHostRefuses(t *testing.T) {
	f, _ := Parse("/x/config", []byte("Host a b\n  User x\n"))
	if _, err := f.SetHost("a", []Option{opt("User", "y")}, nil); err == nil || !strings.Contains(err.Error(), "split it by hand") {
		t.Errorf("shared Host line: %v", err)
	}
	if _, err := f.RemoveHost("b"); err == nil {
		t.Error("removed a host from a shared Host line")
	}
	for name, o := range map[string]Option{
		"n":         opt("User", "x\nHost evil"),
		"web":       opt("Host", "evil"),
		"web2":      opt("Include", "/etc/passwd"),
		"web3":      opt("Us er", "x"),
		"web4":      opt("User"),
		"*":         opt("User", "x"),
		"-oProxy":   opt("User", "x"),
		"a b":       opt("User", "x"),
		"web\nHost": opt("User", "x"),
	} {
		if _, err := f.SetHost(name, []Option{o}, nil); err == nil {
			t.Errorf("SetHost(%q, %v) accepted", name, o)
		}
	}
	if _, err := f.SetHost("c", []Option{opt("User", "x")}, []string{"user"}); err == nil {
		t.Error("set and unset the same key")
	}
}

func TestParseOption(t *testing.T) {
	for in, want := range map[string]Option{
		"ForwardAgent=yes":                  opt("ForwardAgent", "yes"),
		"LocalForward 8080 localhost:80":    opt("LocalForward", "8080", "localhost:80"),
		`SetEnv "A=b c"`:                    opt("SetEnv", "A=b c"),
		"ProxyCommand ssh -W %h:%p jump  ":  opt("ProxyCommand", "ssh -W %h:%p jump"),
		"ServerAliveInterval   60 # minute": opt("ServerAliveInterval", "60"),
	} {
		got, err := ParseOption(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ParseOption(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "Host x", "User", `User "x`} {
		if _, err := ParseOption(in); err == nil {
			t.Errorf("ParseOption(%q) accepted", in)
		}
	}
}

// What ferrybox writes reads back the same in ssh, quoting and %% included.
func TestWrittenFileMatchesSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	p := tempHome(t)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(p.Home, "ws 50%", "agent.sock")
	f := mustSet(t, c.Ferrybox, "box", []Option{opt("HostName", "box.example"), opt("User", `we"ird`), opt("Port", "2200"),
		opt("IdentityFile", filepath.Join(p.Home, "k 1")), opt("IdentityAgent", EscapePercent(agent)),
		opt("ProxyCommand", "nc -X 5 -x proxy:1080 %h %p"), opt("SetEnv", "A=1", "B=two words")})
	if err := c.SaveFerrybox(f); err != nil {
		t.Fatal(err)
	}
	g := sshG(t, p.FerryboxConfig(), "box")
	r := c.resolveListed("box", localUser(t))
	if len(c.Ferrybox.Lines) == 0 || r.HostName() != "box.example" {
		t.Fatalf("not reloaded: %v", c.Ferrybox.Lines)
	}
	for key, want := range map[string]string{
		"hostname": "box.example", "user": `we"ird`, "port": "2200", "identityfile": filepath.Join(p.Home, "k 1"),
		"identityagent": agent, "proxycommand": "nc -X 5 -x proxy:1080 %h %p", "setenv": "A=1,B=two words",
	} {
		if got := strings.Join(g[key], ","); got != want {
			t.Errorf("ssh -G %s = %q, want %q", key, got, want)
		}
	}
	if v, _ := r.Get("user"); v.String() != `we"ird` {
		t.Errorf("ferrybox reads user %q", v.String())
	}
}

func TestSaveFerrybox(t *testing.T) {
	p := tempHome(t)
	os.Remove(filepath.Join(p.Home, ".ssh"))
	c, _ := Load(p)
	if err := c.SaveFerrybox(mustSet(t, c.Ferrybox, "a", []Option{opt("HostName", "a.example")})); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]fs.FileMode{filepath.Join(p.Home, ".ssh"): 0o700, p.FerryboxDir(): 0o700, p.FerryboxConfig(): 0o600} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, fi.Mode(), err, want)
		}
	}
	if h, ok := c.Host("a", "me"); !ok || h.Source != FromFerrybox {
		t.Errorf("Host(a) = %+v %v", h, ok)
	}

	// Someone else edits the file: the stale Config refuses to write.
	stale, _ := Load(p)
	write(t, p.FerryboxConfig(), string(c.Ferrybox.Bytes())+"Host b\n")
	if err := stale.SaveFerrybox(mustSet(t, stale.Ferrybox, "c", []Option{opt("HostName", "c")})); !errors.Is(err, ErrChanged) {
		t.Errorf("stale save: %v", err)
	}

	// An open folder is closed; a symlinked file is not replaced.
	os.Chmod(p.FerryboxDir(), 0o755)
	c, _ = Load(p)
	if err := c.SaveFerrybox(mustSet(t, c.Ferrybox, "d", []Option{opt("HostName", "d")})); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p.FerryboxDir()); fi.Mode().Perm() != 0o700 {
		t.Errorf("folder left %v", fi.Mode())
	}
	other := filepath.Join(p.Home, "elsewhere")
	write(t, other, string(c.Ferrybox.Bytes()))
	os.Remove(p.FerryboxConfig())
	os.Symlink(other, p.FerryboxConfig())
	c, _ = Load(p)
	if err := c.SaveFerrybox(mustSet(t, c.Ferrybox, "e", []Option{opt("HostName", "e")})); err == nil {
		t.Error("wrote through a symlink")
	}
	entries, _ := os.ReadDir(p.FerryboxDir())
	for _, e := range entries {
		if e.Name() != "config" && e.Name() != ".lock" {
			t.Errorf("left %s behind", e.Name())
		}
	}
}

func TestIncludeLine(t *testing.T) {
	p := tempHome(t)
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	orig := "# mine\r\nHost *\r\n  User me\r\n"
	write(t, p.UserConfig(), orig)
	os.Chmod(p.UserConfig(), 0o644)
	c, _ := Load(p)
	if st := c.Link(); st.Linked {
		t.Fatalf("linked: %+v", st)
	}
	backup, err := c.AddInclude(now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(p.BackupDir(), "ssh_config-20261218T060000Z"); backup != want {
		t.Errorf("backup %s, want %s", backup, want)
	}
	if b, _ := os.ReadFile(backup); string(b) != orig {
		t.Errorf("backup holds %q", b)
	}
	if fi, _ := os.Stat(backup); fi.Mode().Perm() != 0o600 {
		t.Errorf("backup mode %v", fi.Mode())
	}
	got, _ := os.ReadFile(p.UserConfig())
	if string(got) != IncludeLine+"\r\n"+orig {
		t.Errorf("linked file %q", got)
	}
	if fi, _ := os.Stat(p.UserConfig()); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode changed to %v", fi.Mode())
	}
	if st := c.Link(); !st.Linked || !st.AtTop || st.Line != 1 {
		t.Errorf("after link: %+v", st)
	}
	// Again: nothing to do, no second backup.
	if b, err := c.AddInclude(now.Add(time.Second)); err != nil || b != "" {
		t.Errorf("second link: %q %v", b, err)
	}
	b2, err := c.RemoveInclude(now.Add(2 * time.Second))
	if err != nil || b2 == "" {
		t.Fatalf("unlink: %q %v", b2, err)
	}
	if got, _ := os.ReadFile(p.UserConfig()); string(got) != orig {
		t.Errorf("after unlink %q, want the original", got)
	}
	if b, err := c.RemoveInclude(now); err != nil || b != "" {
		t.Errorf("second unlink: %q %v", b, err)
	}
}

func TestIncludeLineNewFileAndSymlink(t *testing.T) {
	p := tempHome(t)
	c, _ := Load(p)
	if b, err := c.AddInclude(time.Now()); err != nil || b != "" {
		t.Fatalf("link with no file: %q %v", b, err)
	}
	if got, _ := os.ReadFile(p.UserConfig()); string(got) != IncludeLine+"\n" {
		t.Errorf("new file %q", got)
	}
	if fi, _ := os.Stat(p.UserConfig()); fi.Mode().Perm() != 0o600 {
		t.Errorf("new file mode %v", fi.Mode())
	}

	// A dotfiles symlink stays a symlink; its target gets the line.
	p = tempHome(t)
	target := filepath.Join(p.Home, "dotfiles", "ssh_config")
	write(t, target, "Host x\n")
	os.Symlink(target, p.UserConfig())
	c, _ = Load(p)
	if _, err := c.AddInclude(time.Now()); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(p.UserConfig()); fi.Mode()&fs.ModeSymlink == 0 {
		t.Error("the symlink was replaced")
	}
	if got, _ := os.ReadFile(target); string(got) != IncludeLine+"\nHost x\n" {
		t.Errorf("target %q", got)
	}
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		t.Errorf("a backup went into the dotfiles folder: %v", entries)
	}
	if entries, _ := os.ReadDir(p.BackupDir()); len(entries) != 1 || entries[0].Name()[:11] != "ssh_config-" {
		t.Errorf("backups: %v", entries)
	}

	// An Include inside a Host block is reported, not "fixed".
	p = tempHome(t)
	write(t, p.UserConfig(), "Host x\n  "+IncludeLine+"\n")
	c, _ = Load(p)
	if st := c.Link(); !st.Linked || st.AtTop || st.Problem == "" {
		t.Errorf("Link() = %+v", st)
	}
	if _, err := c.AddInclude(time.Now()); err == nil {
		t.Error("AddInclude with an Include inside a Host block")
	}
	if _, err := c.RemoveInclude(time.Now()); err == nil {
		t.Error("RemoveInclude removed a line it did not write")
	}

	// The user's file changed since it was read.
	p = tempHome(t)
	write(t, p.UserConfig(), "Host x\n")
	c, _ = Load(p)
	write(t, p.UserConfig(), "Host y\n")
	if _, err := c.AddInclude(time.Now()); !errors.Is(err, ErrChanged) {
		t.Errorf("stale AddInclude: %v", err)
	}
}

func TestMove(t *testing.T) {
	p := tempHome(t)
	user := "User bob\nHost keep\n  HostName keep.example\n\nHost web\n  HostName web.example\n  User alice\n  Port 2222\n\nHost two a\n  User z\n"
	write(t, p.UserConfig(), user)
	c, _ := Load(p)
	if _, err := c.PlanMove("web", "me"); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("move before link: %v", err)
	}
	if _, err := c.AddInclude(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PlanMove("two", "me"); err == nil {
		t.Error("moved a host from a shared Host line")
	}
	if _, err := c.PlanMove("nope", "me"); !errors.Is(err, ErrNoHost) {
		t.Errorf("move unknown: %v", err)
	}
	plan, err := c.PlanMove("web", "me")
	if err != nil {
		t.Fatal(err)
	}
	// The global "User bob" came first before; ferrybox's file is read
	// before it, so alice wins after the move.
	if want := []string{"user: bob -> alice"}; !reflect.DeepEqual(plan.Changes, want) {
		t.Errorf("changes %v, want %v", plan.Changes, want)
	}
	if plan.Header != 6 || plan.End != 9 {
		t.Errorf("lines %d-%d", plan.Header, plan.End)
	}
	if b, _ := os.ReadFile(p.FerryboxConfig()); b != nil {
		t.Fatal("PlanMove wrote ferrybox's file")
	}
	backup, err := c.Move(plan, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(backup); string(b) != IncludeLine+"\n"+user {
		t.Errorf("backup %q", b)
	}
	got, _ := os.ReadFile(p.UserConfig())
	want := IncludeLine + "\nUser bob\nHost keep\n  HostName keep.example\n\n" +
		movedPrefix + "Host web\n" + movedPrefix + "  HostName web.example\n" + movedPrefix + "  User alice\n" + movedPrefix + "  Port 2222\n" +
		"\nHost two a\n  User z\n"
	if string(got) != want {
		t.Errorf("user file:\n%s\nwant:\n%s", got, want)
	}
	h, ok := c.Host("web", "me")
	if !ok || h.Source != FromFerrybox || h.User != "alice" || h.Port != 2222 {
		t.Errorf("after move: %+v", h)
	}
	if _, err := c.PlanMove("web", "me"); err == nil {
		t.Error("moved twice")
	}
}

func TestMetaStore(t *testing.T) {
	ctx := context.Background()
	r := db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), "m.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := NewMetaStore(d.DB)
	if err := s.Put(ctx, Meta{Name: "web", Group: "prod", Container: "app"}); err != nil {
		t.Fatal(err)
	}
	s.Put(ctx, Meta{Name: "db", Group: "prod"})
	s.Put(ctx, Meta{Name: "dev", Group: "staging"})
	s.AddGroup(ctx, "empty")
	if m, _ := s.Get(ctx, "web"); m != (Meta{Name: "web", Group: "prod", Container: "app"}) {
		t.Errorf("Get(web) = %+v", m)
	}
	if m, err := s.Get(ctx, "none"); err != nil || m != (Meta{Name: "none"}) {
		t.Errorf("Get(none) = %+v %v", m, err)
	}
	groups, _ := s.Groups(ctx)
	if want := []Group{{"empty", 0}, {"prod", 2}, {"staging", 1}}; !reflect.DeepEqual(groups, want) {
		t.Errorf("groups %v", groups)
	}
	if err := s.RenameGroup(ctx, "prod", "production"); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Get(ctx, "db"); m.Group != "production" {
		t.Errorf("rename did not carry hosts: %+v", m)
	}
	if err := s.RenameGroup(ctx, "staging", "production"); err == nil {
		t.Error("renamed onto an existing group")
	}
	if err := s.RemoveGroup(ctx, "production"); err != nil {
		t.Fatal(err)
	}
	all, _ := s.All(ctx)
	if want := map[string]Meta{"web": {Name: "web", Container: "app"}, "dev": {Name: "dev", Group: "staging"}}; !reflect.DeepEqual(all, want) {
		t.Errorf("after removing the group: %v", all)
	}
	if err := s.RemoveGroup(ctx, "production"); !errors.Is(err, ErrNoGroup) {
		t.Errorf("remove twice: %v", err)
	}
	if err := s.Put(ctx, Meta{Name: "dev"}); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.All(ctx); len(all) != 1 {
		t.Errorf("empty metadata kept: %v", all)
	}
	for _, m := range []Meta{{Name: "*"}, {Name: "x", Group: " pad"}, {Name: "x", Container: "a b"}} {
		if err := s.Put(ctx, m); err == nil {
			t.Errorf("Put(%+v) accepted", m)
		}
	}
}

type fakeHost struct{ log *slog.Logger }

func (h fakeHost) Workspace() daemon.Workspace { return daemon.Workspace{} }
func (h fakeHost) DB() *db.DB                  { return nil }
func (h fakeHost) Logger() *slog.Logger        { return h.log }

// writeAtomic writes like an editor that saves safely: temp file, rename.
func writeAtomicT(t *testing.T, path, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o700)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestWatcher(t *testing.T) {
	p := tempHome(t)
	writeAtomicT(t, p.UserConfig(), "Host one\n")
	changes := make(chan *Config, 10)
	w := &Watcher{Paths: p, Interval: 5 * time.Millisecond, OnChange: func(c *Config) { changes <- c }}
	stop, err := w.Start(context.Background(), fakeHost{slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer stop(context.Background())
	waitFor := func(name string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case c := <-changes:
				if _, ok := c.Host(name, "me"); ok {
					return
				}
			case <-deadline:
				t.Fatalf("watcher never saw %s", name)
			}
		}
	}
	waitFor("one")
	bumps := 0
	bump := func(path string) { // mtimes can be coarse: move them on explicitly
		bumps++
		future := time.Now().Add(time.Duration(bumps) * time.Minute)
		os.Chtimes(path, future, future)
	}
	writeAtomicT(t, p.UserConfig(), "Host one\nHost two\n")
	bump(p.UserConfig())
	waitFor("two")
	writeAtomicT(t, p.FerryboxConfig(), "Host three\n") // a file that did not exist
	waitFor("three")
	// A broken edit keeps the last good config.
	writeAtomicT(t, p.UserConfig(), "Host one\n  User \"unterminated\n")
	bump(p.UserConfig())
	deadline := time.Now().Add(5 * time.Second)
	for {
		if c, err := w.Config(); err != nil {
			if _, ok := c.Host("two", "me"); !ok {
				t.Error("lost the last good config")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("parse error never reported")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := stop(context.Background()); err != nil {
		t.Errorf("stop: %v", err)
	}
}

func TestIncludeLoops(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"self":     {"config": "Include config\nHost a\n"},
		"star":     {"config": "Include *\nHost a\n", "other": "Host b\n"},
		"mutual":   {"config": "Include x\nHost a\n", "x": "Include y\n", "y": "Include x\nInclude config\n"},
		"absolute": {"config": "Host a\n  Include ~/.ssh/config\n"},
	} {
		t.Run(name, func(t *testing.T) {
			p := tempHome(t)
			for f, text := range files {
				write(t, filepath.Join(p.Home, ".ssh", f), text)
			}
			c, err := Load(p)
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Warnings) == 0 || !strings.Contains(strings.Join(c.Warnings, "\n"), "Include loop") {
				t.Errorf("no loop warning: %v", c.Warnings)
			}
			if h, ok := c.Host("a", "me"); !ok || h.HostName != "a" {
				t.Errorf("Host(a) = %+v %v", h, ok)
			}
			c.Resolve("a", "me")
			c.Link()
		})
	}
}

func TestIncludeGlobSkipsDotfiles(t *testing.T) {
	p := tempHome(t)
	d := filepath.Join(p.Home, ".ssh", "conf.d")
	write(t, filepath.Join(d, "visible"), "Host visible\n")
	write(t, filepath.Join(d, ".hidden"), "Host hidden\n")
	write(t, filepath.Join(d, ".swp"), "Host hidden2\n")
	write(t, p.UserConfig(), "Include conf.d/*\n")
	c, _ := Load(p)
	if _, ok := c.Host("visible", "me"); !ok {
		t.Error("visible not included")
	}
	if _, ok := c.Host("hidden", "me"); ok {
		t.Error("* matched a dotfile")
	}
	write(t, p.UserConfig(), "Include conf.d/.h*\n")
	c, _ = Load(p)
	if _, ok := c.Host("hidden", "me"); !ok {
		t.Error(".h* did not match .hidden")
	}
}

// Changed notices an edit that keeps the modification time but not the size.
func TestChangedSeesSize(t *testing.T) {
	p := tempHome(t)
	write(t, p.UserConfig(), "Host a\n")
	fixed := time.Now().Add(-time.Hour)
	os.Chtimes(p.UserConfig(), fixed, fixed)
	c, _ := Load(p)
	if c.Changed() {
		t.Fatal("changed right after loading")
	}
	write(t, p.UserConfig(), "Host a\nHost b\n")
	os.Chtimes(p.UserConfig(), fixed, fixed)
	if !c.Changed() {
		t.Error("an edit with the same mtime was missed")
	}
}

func TestWritesWaitForTheLock(t *testing.T) {
	p := tempHome(t)
	c, _ := Load(p)
	if err := c.ensureFerryboxDir(); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockFile(filepath.Join(p.FerryboxDir(), ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	old := lockWait
	lockWait = 100 * time.Millisecond
	defer func() { lockWait = old }()
	if err := c.SaveFerrybox(mustSet(t, c.Ferrybox, "a", []Option{opt("HostName", "a")})); err == nil || !strings.Contains(err.Error(), "another ferrybox") {
		t.Errorf("save while locked: %v", err)
	}
	if _, err := c.AddInclude(time.Now()); err == nil {
		t.Error("AddInclude while locked")
	}
	unlock()
	if err := c.SaveFerrybox(mustSet(t, c.Ferrybox, "a", []Option{opt("HostName", "a")})); err != nil {
		t.Errorf("save after unlock: %v", err)
	}
}
