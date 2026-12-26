package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history/historytest"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "0.1.9", true},
		{"0.1.10", "v0.1.9", true},
		{"v1.0.0", "v1.0.0", false},
		{"v1.0.0", "v1.0.0-rc.1", true},
		{"v1.0.0-rc.2", "v1.0.0-rc.1", true},
		{"v1.0.0-rc.10", "v1.0.0-rc.9", true},
		{"v1.0.0-rc.1", "v1.0.0", false},
		{"v0.9.0", "v1.0.0", false},
		{"v1.0.0", "dev", false},
		{"dev", "v1.0.0", false},
		{"v1.0", "v0.1.0", false},
		{"v1.0.0+meta", "v0.9.0", true},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	if !Same("v1.2.3", "1.2.3") || Same("1.2.3", "1.2.4") {
		t.Error("Same")
	}
}

func TestCheckerETagAndUserAgent(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if ua := r.Header.Get("User-Agent"); ua != "ferrybox/0.1.0" {
			t.Errorf("User-Agent %q", ua)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("the check sends credentials")
		}
		if r.Header.Get("If-None-Match") == `"abc"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"abc"`)
		json.NewEncoder(w).Encode(map[string]any{"tag_name": "v0.2.0", "html_url": "https://example.test/r/v0.2.0", "body": "notes"})
	}))
	defer srv.Close()
	c := &Checker{URL: srv.URL, Version: "0.1.0"}
	for i := range 2 {
		r, err := c.Latest(context.Background())
		if err != nil || r.Tag != "v0.2.0" || r.URL != "https://example.test/r/v0.2.0" {
			t.Fatalf("try %d: %+v, %v", i, r, err)
		}
	}
	if calls != 2 {
		t.Errorf("calls = %d", calls)
	}
}

func TestCheckerErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/limited":
			http.Error(w, "rate limited", http.StatusForbidden)
		case "/notag":
			io.WriteString(w, `{"tag_name":"nightly"}`)
		}
	}))
	defer srv.Close()
	for _, p := range []string{"/limited", "/notag"} {
		if _, err := (&Checker{URL: srv.URL + p}).Latest(context.Background()); err == nil {
			t.Errorf("%s: no error", p)
		}
	}
	srv.Close()
	if _, err := (&Checker{URL: srv.URL}).Latest(context.Background()); err == nil {
		t.Error("offline: no error")
	}
}

// brewTree makes <dir>/Cellar/ferrybox/<v>/bin/ferrybox for each version and
// <dir>/opt/ferrybox -> Cellar/ferrybox/<first>, like Homebrew.
func brewTree(t *testing.T, versions ...string) (dir, opt string) {
	t.Helper()
	dir, _ = filepath.EvalSymlinks(t.TempDir())
	for _, v := range versions {
		bin := filepath.Join(dir, "Cellar", "ferrybox", v, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "ferrybox"), []byte("#!/bin/sh\necho "+v+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "opt"), 0o755)
	moveOpt(t, dir, versions[0])
	return dir, filepath.Join(dir, "opt", "ferrybox", "bin", "ferrybox")
}

// moveOpt points the opt link at version v, as brew upgrade does.
func moveOpt(t *testing.T, dir, v string) {
	t.Helper()
	link := filepath.Join(dir, "opt", "ferrybox")
	tmp := link + ".new"
	os.Remove(tmp)
	if err := os.Symlink(filepath.Join("..", "Cellar", "ferrybox", v), tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, link); err != nil {
		t.Fatal(err)
	}
}

func TestBinaryChanged(t *testing.T) {
	dir, opt := brewTree(t, "1.0.0", "1.1.0", "1.2.0")
	stable, ok := HomebrewStable(opt)
	if !ok || stable != opt {
		t.Fatalf("HomebrewStable = %q, %v", stable, ok)
	}
	b, err := NewBinary(opt, stable)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := b.Changed(); ok {
		t.Fatalf("changed before the upgrade: %s", p)
	}
	moveOpt(t, dir, "1.1.0")
	p, ok := b.Changed()
	if !ok || !strings.Contains(p, "/1.1.0/") {
		t.Fatalf("Changed = %q, %v", p, ok)
	}
	// Half-done: not executable yet.
	os.Chmod(filepath.Join(dir, "Cellar", "ferrybox", "1.2.0", "bin", "ferrybox"), 0o644)
	moveOpt(t, dir, "1.2.0")
	if p, ok := b.Changed(); ok {
		t.Fatalf("a file that cannot run counts as changed: %s", p)
	}
	// Gone (brew in the middle of moving things).
	os.Remove(filepath.Join(dir, "opt", "ferrybox"))
	if _, ok := b.Changed(); ok {
		t.Fatal("a missing opt path counts as changed")
	}
	if got := BrewFor(opt); got != filepath.Join(dir, "bin", "brew") {
		t.Errorf("BrewFor = %s", got)
	}
}

func TestServiceManaged(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	noFile := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	if !ServiceManaged("darwin", env(map[string]string{"XPC_SERVICE_NAME": "dev.phuzle.ferrybox-dev"}), noFile) {
		t.Error("launchd agent not seen") // tests run in the dev namespace
	}
	for _, v := range []string{"", "0", "com.apple.Terminal", "dev.phuzle.ferrybox-other"} {
		if ServiceManaged("darwin", env(map[string]string{"XPC_SERVICE_NAME": v}), noFile) {
			t.Errorf("XPC_SERVICE_NAME=%q counts as the agent", v)
		}
	}
	cg := func(s string) func(string) ([]byte, error) {
		return func(string) ([]byte, error) { return []byte(s), nil }
	}
	if !ServiceManaged("linux", env(nil), cg("0::/user.slice/user-1000.slice/user@1000.service/app.slice/ferrybox-dev.service\n")) {
		t.Error("systemd unit not seen")
	}
	if ServiceManaged("linux", env(nil), cg("0::/user.slice/user-1000.slice/session-2.scope\n")) || ServiceManaged("linux", env(nil), noFile) {
		t.Error("a terminal counts as the unit")
	}
	if ServiceManaged("windows", env(nil), noFile) {
		t.Error("windows")
	}
}

func TestBrewEnvAndFind(t *testing.T) {
	env := BrewEnv([]string{"HOME=/h", "HOMEBREW_NO_INSTALL_CLEANUP=1", "PATH=/usr/bin:/bin", "NONINTERACTIVE=0"}, "/opt/homebrew/bin/brew")
	want := []string{"HOME=/h", "PATH=/opt/homebrew/bin:/opt/homebrew/sbin:/usr/bin:/bin", "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ENV_HINTS=1", "NONINTERACTIVE=1", "GIT_TERMINAL_PROMPT=0"}
	if !slices.Equal(env, want) {
		t.Errorf("BrewEnv = %q", env)
	}
	short := BrewEnv(nil, "/usr/local/bin/brew")
	if !slices.Contains(short, "PATH=/usr/local/bin:/usr/local/sbin:/usr/bin:/bin:/usr/sbin:/sbin") {
		t.Errorf("no PATH: %q", short)
	}
	has := map[string]bool{}
	exists := func(p string) bool { return has[p] }
	look := func(string) (string, error) { return "", errors.New("not found") }
	if got := FindBrew("/x/opt/ferrybox/bin/ferrybox", look, exists); got != "" {
		t.Errorf("FindBrew = %q", got)
	}
	has["/usr/local/bin/brew"] = true
	if got := FindBrew("/x/opt/ferrybox/bin/ferrybox", look, exists); got != "/usr/local/bin/brew" {
		t.Errorf("FindBrew = %q", got)
	}
	has["/x/bin/brew"] = true
	if got := FindBrew("/x/opt/ferrybox/bin/ferrybox", look, exists); got != "/x/bin/brew" {
		t.Errorf("FindBrew = %q, want the prefix's brew", got)
	}
}

// --- the Updater ---

type testHost struct{ dir string }

func (h testHost) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.dir} }
func (h testHost) DB() *db.DB                  { return nil }
func (h testHost) Logger() *slog.Logger        { return slog.New(slog.DiscardHandler) }

type posts struct {
	mu sync.Mutex
	ev []notify.Event
}

func (p *posts) Post(_ context.Context, e notify.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ev = append(p.ev, e)
	return nil
}

func (p *posts) titles() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, e := range p.ev {
		out = append(out, e.Title)
	}
	return out
}

type busyList struct {
	mu sync.Mutex
	l  []string
}

func (b *busyList) Busy() []string  { b.mu.Lock(); defer b.mu.Unlock(); return slices.Clone(b.l) }
func (b *busyList) set(l ...string) { b.mu.Lock(); b.l = l; b.mu.Unlock() }

type rig struct {
	u        *Updater
	dir, opt string
	posts    *posts
	restarts chan struct{}
	clock    *clock
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// newRig starts an Updater running 1.0.0 from a fake Homebrew opt path,
// managed by launchd, with the loop idle (tests call Step).
func newRig(t *testing.T, mod func(*Updater)) *rig {
	t.Helper()
	dir, opt := brewTree(t, "1.0.0", "1.1.0", "1.2.0")
	r := &rig{dir: dir, opt: opt, posts: &posts{}, restarts: make(chan struct{}, 4),
		clock: &clock{t: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}}
	r.u = &Updater{
		Version: "1.0.0", Enabled: true, Managed: true, Argv0: opt,
		Notify:     r.posts,
		Restart:    func() { r.restarts <- struct{}{} },
		Executable: func() (string, error) { return opt, nil },
		BinaryVersion: func(_ context.Context, p string) (string, error) {
			v := filepath.Base(filepath.Dir(filepath.Dir(p)))
			if v == "1.2.0" {
				return "", errors.New("exec format error")
			}
			return v, nil
		},
		Checker:    &Checker{URL: "http://127.0.0.1:1/never"},
		Interval:   time.Hour,
		CheckDelay: time.Hour,
		MaxWait:    30 * time.Minute,
		Now:        r.clock.now,
		RunBrew: func(context.Context, string, []string, []string, io.Writer) error {
			return errors.New("brew must not run here")
		},
	}
	if mod != nil {
		mod(r.u)
	}
	stop, err := r.u.Start(context.Background(), testHost{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if stop != nil {
		t.Cleanup(func() { stop(context.Background()) })
	}
	return r
}

func (r *rig) restarted() bool {
	select {
	case <-r.restarts:
		return true
	default:
		return false
	}
}

func TestRestartWhenIdle(t *testing.T) {
	r := newRig(t, nil)
	st := r.u.Status()
	if st.InstallMethod != "brew" || !st.AutoRestart || st.PendingRestart || st.Current != "1.0.0" {
		t.Fatalf("status at start: %+v", st)
	}
	r.u.Step(context.Background())
	if r.restarted() {
		t.Fatal("restarted with no upgrade")
	}
	moveOpt(t, r.dir, "1.1.0")
	r.u.Step(context.Background())
	if !r.restarted() {
		t.Fatal("no restart after the upgrade")
	}
	if got := r.posts.titles(); !slices.Equal(got, []string{"ferrybox v1.1.0 installed"}) {
		t.Errorf("posts = %q", got)
	}
	r.u.Step(context.Background())
	if r.restarted() {
		t.Error("asked to restart twice")
	}
}

func TestRestartWaitsForBusy(t *testing.T) {
	hard, soft := &busyList{}, &busyList{}
	r := newRig(t, func(u *Updater) { u.Busy = []Busy{hard}; u.Soft = []Busy{soft} })
	hard.set("AWS sign-in for lyzr")
	soft.set("a prompt for vps")
	moveOpt(t, r.dir, "1.1.0")
	r.u.Step(context.Background())
	if r.restarted() {
		t.Fatal("restarted while busy")
	}
	st := r.u.Status()
	if !st.PendingRestart || st.AvailableVersion != "1.1.0" || !slices.Equal(st.BlockedBy, []string{"AWS sign-in for lyzr", "a prompt for vps"}) {
		t.Fatalf("status: %+v", st)
	}
	if e := r.posts.ev[0]; !strings.Contains(e.Body, "waiting for: AWS sign-in for lyzr, a prompt for vps") {
		t.Errorf("post body %q", e.Body)
	}
	// Past MaxWait, the hard blocker still holds it.
	r.clock.add(time.Hour)
	r.u.Step(context.Background())
	if r.restarted() {
		t.Fatal("restarted past a hard blocker")
	}
	// Only the soft one left, and MaxWait is over: go.
	hard.set()
	r.u.Step(context.Background())
	if !r.restarted() {
		t.Fatal("no restart once only a soft blocker was left past MaxWait")
	}
}

func TestSoftBlockerWithinMaxWait(t *testing.T) {
	soft := &busyList{}
	r := newRig(t, func(u *Updater) { u.Soft = []Busy{soft} })
	soft.set("a backup scrub")
	moveOpt(t, r.dir, "1.1.0")
	r.u.Step(context.Background())
	r.clock.add(10 * time.Minute)
	r.u.Step(context.Background())
	if r.restarted() {
		t.Fatal("restarted within MaxWait")
	}
	soft.set()
	r.u.Step(context.Background())
	if !r.restarted() {
		t.Fatal("no restart once idle")
	}
}

func TestNoRestartWhenNotTheService(t *testing.T) {
	for name, mod := range map[string]func(*Updater){
		"terminal":    func(u *Updater) { u.Managed = false },
		"cellar argv": func(u *Updater) { u.Argv0 = "/somewhere/Cellar/ferrybox/1.0.0/bin/ferrybox" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, mod)
			moveOpt(t, r.dir, "1.1.0")
			r.u.Step(context.Background())
			if r.restarted() {
				t.Fatal("restarted")
			}
			st := r.u.Status()
			if st.AutoRestart || st.PendingRestart || st.AvailableVersion != "1.1.0" {
				t.Fatalf("status: %+v", st)
			}
			if !strings.Contains(Describe(st), "restart ferrybox to use it") {
				t.Errorf("Describe = %q", Describe(st))
			}
			if e := r.posts.ev[0]; !strings.Contains(e.Body, "ferrybox setup") {
				t.Errorf("post body %q", e.Body)
			}
		})
	}
}

func TestBrokenUpgradeDoesNotRestart(t *testing.T) {
	r := newRig(t, nil)
	moveOpt(t, r.dir, "1.2.0") // its version answer fails
	r.u.Step(context.Background())
	if r.restarted() {
		t.Fatal("restarted into a binary that does not run")
	}
	st := r.u.Status()
	if st.PendingRestart || st.RestartError == "" {
		t.Fatalf("status: %+v", st)
	}
	if e := r.posts.ev[0]; e.Severity != notify.Error {
		t.Errorf("post %+v", e)
	}
	// Asked once, not every step.
	r.u.Step(context.Background())
	if len(r.posts.ev) != 1 {
		t.Errorf("posted %d times", len(r.posts.ev))
	}
}

func TestSameVersionReinstall(t *testing.T) {
	r := newRig(t, func(u *Updater) {
		u.BinaryVersion = func(context.Context, string) (string, error) { return "v1.0.0", nil }
	})
	moveOpt(t, r.dir, "1.1.0")
	r.u.Step(context.Background())
	if r.restarted() || r.u.Status().PendingRestart || len(r.posts.ev) != 0 {
		t.Fatal("restarted for the same version")
	}
}

func TestDevBuildDoesNothing(t *testing.T) {
	r := newRig(t, func(u *Updater) { u.Enabled = false })
	moveOpt(t, r.dir, "1.1.0")
	r.u.Step(context.Background()) // no binary watched
	if r.restarted() {
		t.Fatal("a dev build restarted")
	}
	if r.u.Status() != nil {
		t.Error("a dev build has an update status")
	}
	for _, rt := range r.u.Routes() {
		method, path, _ := strings.Cut(rt.Pattern, " ")
		w := httptest.NewRecorder()
		rt.Handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != http.StatusConflict {
			t.Errorf("%s: %d", rt.Pattern, w.Code)
		}
	}
}

func TestCheckAndAvailable(t *testing.T) {
	tag := "v1.1.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"tag_name": tag, "html_url": "https://example.test/" + tag})
	}))
	defer srv.Close()
	busy := &busyList{}
	r := newRig(t, func(u *Updater) { u.Checker = &Checker{URL: srv.URL}; u.Busy = []Busy{busy} })
	w := httptest.NewRecorder()
	r.u.serveCheck(w, httptest.NewRequest("POST", "/v1/update/check", nil))
	var st api.Update
	json.NewDecoder(w.Body).Decode(&st)
	if !st.Available || st.Latest != "v1.1.0" || st.NotesURL != "https://example.test/v1.1.0" || st.CheckedAt == nil {
		t.Fatalf("check: %+v", st)
	}
	// Installed already (waiting for a restart): not available again.
	busy.set("x")
	moveOpt(t, r.dir, "1.1.0")
	r.u.Step(context.Background())
	if st := r.u.Status(); st.Available || st.AvailableVersion != "1.1.0" {
		t.Fatalf("after install: %+v", st)
	}
	// A failed check keeps what it knew and says why.
	srv.Close()
	r.clock.add(time.Minute)
	r.u.Check(context.Background())
	if st := r.u.Status(); st.Latest != "v1.1.0" || st.Error == "" {
		t.Fatalf("offline: %+v", st)
	}
}

func TestUpgradeJob(t *testing.T) {
	var r *rig
	var ran [][]string
	r = newRig(t, func(u *Updater) {
		u.FindBrew = func(stable string) string { return "/fake/bin/brew" }
		u.RunBrew = func(_ context.Context, name string, args, env []string, out io.Writer) error {
			if strings.HasPrefix(args[0], "--") {
				return errors.New("no such folder") // --repository, --cache
			}
			ran = append(ran, append([]string{name}, args...))
			if !slices.Contains(env, "NONINTERACTIVE=1") {
				t.Error("brew env without NONINTERACTIVE")
			}
			io.WriteString(out, "==> Upgrading phuzle/tap/ferrybox\n")
			if args[0] == "upgrade" {
				moveOpt(t, r.dir, "1.1.0")
			}
			return nil
		}
	})
	w := httptest.NewRecorder()
	r.u.serveUpgrade(w, httptest.NewRequest("POST", "/v1/update/upgrade", nil))
	if w.Code != http.StatusAccepted {
		t.Fatalf("upgrade: %d %s", w.Code, w.Body)
	}
	var res api.UpdateResponse
	deadline := time.Now().Add(5 * time.Second)
	for {
		w := httptest.NewRecorder()
		r.u.serveGet(w, httptest.NewRequest("GET", "/v1/update", nil))
		res = api.UpdateResponse{}
		json.NewDecoder(w.Body).Decode(&res)
		if res.Job != nil && !res.Job.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the job did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if res.Job.Error != "" || res.Job.Installed != "1.1.0" || res.Job.Ended == nil {
		t.Fatalf("job: %+v", res.Job)
	}
	if !strings.Contains(res.Job.Log, "$ brew update --quiet") || !strings.Contains(res.Job.Log, "$ brew upgrade phuzle/tap/ferrybox") {
		t.Errorf("log: %q", res.Job.Log)
	}
	// The fake brew knows no tap folder, so all of Homebrew is updated.
	if !slices.EqualFunc(ran, [][]string{{"/fake/bin/brew", "update", "--quiet"}, {"/fake/bin/brew", "upgrade", Formula}}, slices.Equal) {
		t.Errorf("ran %q", ran)
	}
	// The job kicks the loop, which restarts (the loop's own goroutine).
	select {
	case <-r.restarts:
	case <-time.After(5 * time.Second):
		t.Fatal("no restart after the upgrade")
	}
}

func TestUpgradeRefusals(t *testing.T) {
	r := newRig(t, func(u *Updater) { u.Stable = func(string) (string, bool) { return "", false } })
	if st := r.u.Status(); st.InstallMethod != "other" || st.AutoRestart {
		t.Fatalf("status: %+v", st)
	}
	if err := r.u.Upgrade(); !errors.Is(err, ErrNotBrew) {
		t.Fatalf("Upgrade = %v", err)
	}
	if !strings.Contains(Describe(&api.Update{Available: true, Latest: "v2.0.0", InstallMethod: "other"}), ReleasesURL) {
		t.Error("Describe for a download install has no release link")
	}
}

func TestAnnounceUpdated(t *testing.T) {
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, LastVersionFile), []byte("0.9.0\n"), 0o600)
	p, hist := &posts{}, &historytest.Log{}
	u := &Updater{Version: "1.0.0", Enabled: true, Notify: p, History: hist, Checker: &Checker{URL: "http://127.0.0.1:1/"},
		Executable: func() (string, error) { return "", errors.New("none") }, Interval: time.Hour, CheckDelay: time.Hour}
	stop, err := u.Start(context.Background(), testHost{ws})
	if err != nil {
		t.Fatal(err)
	}
	stop(context.Background())
	if got := p.titles(); !slices.Equal(got, []string{"ferrybox updated to v1.0.0"}) {
		t.Errorf("posts = %q", got)
	}
	if got := hist.Take(); !slices.Equal(got, []string{"change ok ferrybox: Updated to v1.0.0 (It was v0.9.0)"}) {
		t.Errorf("timeline = %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, LastVersionFile)); string(b) != "1.0.0\n" {
		t.Errorf("last-version = %q", b)
	}
	// The next start of the same version says nothing.
	p.ev = nil
	u2 := &Updater{Version: "1.0.0", Enabled: true, Notify: p, Checker: &Checker{URL: "http://127.0.0.1:1/"},
		Executable: func() (string, error) { return "", errors.New("none") }, Interval: time.Hour, CheckDelay: time.Hour}
	stop, _ = u2.Start(context.Background(), testHost{ws})
	stop(context.Background())
	if len(p.ev) != 0 {
		t.Errorf("posted %q", p.titles())
	}
}

// The installed daemon's launchd job is dev.phuzle.ferrybox, and launchd
// puts exactly that in $XPC_SERVICE_NAME (checked on a real install);
// ServiceManaged compares with setup.LaunchdLabel, ns.Label of the
// namespace.
func TestReleaseLaunchdLabel(t *testing.T) {
	if got := ns.Label(ns.Release); got != "dev.phuzle.ferrybox" {
		t.Errorf("release label = %q", got)
	}
	if setup.LaunchdLabel != ns.Label(ns.Name()) {
		t.Errorf("setup.LaunchdLabel = %q, want ns.Label(%q)", setup.LaunchdLabel, ns.Name())
	}
}
