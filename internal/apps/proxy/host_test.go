package proxy

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
)

var me = apps.Owner{ID: "0123456789abcdef", Name: "ferrybox on a Mac"}

func ownerLine(o string) string {
	return "owner " + base64.StdEncoding.EncodeToString([]byte(o)) + "\n"
}

const freshLook = "arch x86_64\nsystemd yes\ntools yes\n"

func TestParseLook(t *testing.T) {
	l := parseLook(freshLook+"docker 29.1.0\n"+
		"caddy running caddy|caddy:2.10-alpine\npublished 80 fbx-caddy\npublished 443 fbx-caddy\n"+
		"listen tcp 0.0.0.0:80 users:((\"docker-proxy\",pid=1,fd=4))\n"+
		"listen tcp 127.0.0.1:8080 users:((\"node\",pid=2,fd=4))\n"+
		ownerLine(`{"id":"0123456789abcdef","name":"x"}`), me)
	if !l.Ours || l.Docker != "29.1.0" || l.Caddy != "running" || !l.CaddyOurs || len(l.Holders) != 0 || l.Platform != apps.AMD64 || !l.Systemd || !l.Tools {
		t.Fatalf("%+v", l)
	}
	l = parseLook("arch aarch64\nlisten tcp [::]:443 users:((\"nginx\",pid=3,fd=6))\nlisten udp 0.0.0.0:443 users:((\"x\u202e\",pid=3,fd=6))\n"+
		"published 80 web\ncaddy exited |caddy\n"+ownerLine(`{"id":"ffff","name":"Sam's laptop"}`), me)
	if l.Ours || l.Owner == nil || l.Owner.Name != "Sam's laptop" || l.CaddyOurs || len(l.Holders) != 3 || l.Platform != apps.ARM64 {
		t.Fatalf("%+v", l)
	}
	for _, h := range l.Holders {
		if strings.ContainsRune(h, '\u202e') {
			t.Fatalf("holder not cleaned: %q", h)
		}
	}
	if l := parseLook(ownerLine("garbage"), me); l.Owner == nil || l.Ours {
		t.Fatalf("%+v", l)
	}
}

type fakeDockerSetup struct {
	mu    sync.Mutex
	hosts []string
	err   error
}

func (f *fakeDockerSetup) InstallDocker(_ context.Context, host string, say func(string)) error {
	f.mu.Lock()
	f.hosts = append(f.hosts, host)
	f.mu.Unlock()
	say("installing")
	return f.err
}

func newHosts(look string, answer func(script string) (string, int)) (*Hosts, *recordRunner, *fakeDockerSetup) {
	d := &fakeDockerSetup{}
	run := &recordRunner{answer: func(script string) (string, int) {
		if script == lookScript {
			return look, 0
		}
		return answer(script)
	}}
	h := &Hosts{Run: run, Docker: d, Tokens: &confirm.Tokens{},
		Owner: func(context.Context) (apps.Owner, error) { return me, nil },
		Now:   func() time.Time { return time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC) }}
	return h, run, d
}

func waitJob(t *testing.T, h *Hosts, host string) Job {
	t.Helper()
	for range 200 {
		if j := h.JobOf(host); j != nil && j.State != JobRunning {
			return *j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not end")
	return Job{}
}

func TestHostOn(t *testing.T) {
	var done []Job
	h, run, d := newHosts(freshLook, func(script string) (string, int) {
		if strings.Contains(script, "docker run -d --name fbx-caddy") {
			return "fbx ok Caddy v2.10.2\n", 0
		}
		return "fbx ok fine\n", 0
	})
	h.Done = func(_ context.Context, j Job) { done = append(done, j) }
	ctx := context.Background()

	p, err := h.Plan(ctx, "app-1")
	if err != nil || p.Refused != "" || p.Confirm == "" || len(p.Steps) != 4 {
		t.Fatalf("%+v %v", p, err)
	}
	// No token, or a wrong one: nothing starts, a new plan comes back.
	if j, again, err := h.On(ctx, ctx, "app-1", "nope"); j != nil || again == nil || again.Confirm == "" || err != nil {
		t.Fatalf("%v %+v %v", j, again, err)
	}
	// A wrong token spends nothing: the plan's own still works.
	j, again, err := h.On(ctx, ctx, "app-1", p.Confirm)
	if err != nil || j == nil || again != nil {
		t.Fatalf("%v %+v %v", j, again, err)
	}
	got := waitJob(t, h, "app-1")
	if got.State != JobDone || got.Proxy != "v2.10.2" || got.Platform != apps.AMD64 {
		t.Fatalf("%+v", got)
	}
	for _, s := range got.Steps {
		if s.State != "done" {
			t.Errorf("step %+v", s)
		}
	}
	if len(d.hosts) != 1 || len(done) != 1 {
		t.Fatalf("docker %v done %v", d.hosts, done)
	}
	// The owner file and the Caddyfile went on stdin, not in a script.
	var sawOwner, sawCaddyfile bool
	for i, s := range run.scripts {
		if strings.Contains(s, me.Name) {
			t.Error("the owner's name is in a script")
		}
		in := string(run.stdins[i])
		sawOwner = sawOwner || strings.Contains(in, `"id":"`+me.ID+`"`)
		sawCaddyfile = sawCaddyfile || strings.Contains(in, "import sites/*.caddy")
	}
	if !sawOwner || !sawCaddyfile {
		t.Error("owner file or Caddyfile not sent")
	}
	// A token is good once.
	if j, again, _ := h.On(ctx, ctx, "app-1", p.Confirm); j != nil || again == nil {
		t.Fatal("token used twice")
	}
}

func TestHostOnFails(t *testing.T) {
	h, _, d := newHosts(freshLook, func(script string) (string, int) { return "fbx ok\n", 0 })
	d.err = errors.New("server setup could not install Docker: apt failed")
	ctx := context.Background()
	p, _ := h.Plan(ctx, "app-1")
	if _, _, err := h.On(ctx, ctx, "app-1", p.Confirm); err != nil {
		t.Fatal(err)
	}
	got := waitJob(t, h, "app-1")
	if got.State != JobFailed || !strings.Contains(got.Error, "apt failed") || got.Steps[1].State != "failed" || got.Steps[2].State != "waiting" {
		t.Fatalf("%+v", got)
	}
}

func TestHostRefused(t *testing.T) {
	cases := map[string]string{
		freshLook + ownerLine(`{"id":"ffffffffffffffff","name":"Sam"}`):         "another ferrybox (Sam)",
		freshLook + "listen tcp 0.0.0.0:80 users:((\"nginx\",pid=1,fd=1))\n":    "nginx listens on port 80",
		freshLook + "docker 29\npublished 443 shop\n":                           "the container shop publishes",
		freshLook + "docker 29\ncaddy running |caddy:2\npublished 80 fbx-caddy": "not ferrybox's",
		"arch x86_64\ntools yes\n":                                              "no systemd",
		"systemd yes\ntools yes\narch mips\n":                                   "amd64 and arm64",
	}
	for look, want := range cases {
		h, _, _ := newHosts(look, nil)
		p, err := h.Plan(context.Background(), "app-1")
		if err != nil || !strings.Contains(p.Refused, want) || p.Confirm != "" {
			t.Errorf("look %q: refused %q, want %q (%v)", look, p.Refused, want, err)
		}
	}
	h, _, _ := newHosts(freshLook, nil)
	if _, err := h.Plan(context.Background(), "-oProxyCommand=x"); !errors.Is(err, ErrBadHost) {
		t.Errorf("bad host: %v", err)
	}
}

func TestHostOff(t *testing.T) {
	look := freshLook + "docker 29\ncaddy running caddy|caddy:2.10-alpine\npublished 80 fbx-caddy\ncounted yes\n" + ownerLine(`{"id":"0123456789abcdef","name":"x"}`)
	h, run, _ := newHosts(look, func(string) (string, int) { return "fbx ok\n", 0 })
	n := 2
	h.Apps = func(context.Context, string) (int, error) { return n, nil }
	ctx := context.Background()
	if _, p, _ := h.Off(ctx, ctx, "app-1", ""); p == nil || !strings.Contains(p.Refused, "2 app environments") || p.Confirm != "" {
		t.Fatalf("%+v", p)
	}
	n = 0
	_, p, err := h.Off(ctx, ctx, "app-1", "")
	if err != nil || p.Refused != "" || p.Confirm == "" {
		t.Fatalf("%+v %v", p, err)
	}
	j, _, err := h.Off(ctx, ctx, "app-1", p.Confirm)
	if err != nil || j == nil {
		t.Fatalf("%v %v", j, err)
	}
	if got := waitJob(t, h, "app-1"); got.State != JobDone || got.Action != "off" {
		t.Fatalf("%+v", got)
	}
	last := run.scripts[len(run.scripts)-1]
	if !strings.Contains(last, "rm -f "+apps.OwnerFile) || !strings.Contains(last, me.ID) {
		t.Fatal(last)
	}
}

// What is on the host itself refuses switching off, whatever the record
// says (the host may be on under another ssh name).
func TestHostOffCountsOnTheHost(t *testing.T) {
	base := freshLook + "docker 29\ncaddy running caddy|caddy:2.10-alpine\n" + ownerLine(`{"id":"0123456789abcdef","name":"x"}`)
	for look, want := range map[string]string{
		base + "counted yes\npresent site shop.production.caddy\npresent container shop_production_web_v1\n": "present site shop.production.caddy, container shop_production_web_v1",
		base + "counted yes\npresent folder shop\n":                                                          "folder shop",
		base + "docker-stopped yes\n":                                                                        "could not count",
	} {
		h, _, _ := newHosts(look, nil)
		ctx := context.Background()
		if _, p, _ := h.Off(ctx, ctx, "app-1", ""); p == nil || !strings.Contains(p.Refused, strings.TrimPrefix(want, "present ")) || p.Confirm != "" {
			t.Errorf("%q: %+v", want, p)
		}
	}
}

func TestLookNetworksAndFolders(t *testing.T) {
	l := parseLook(freshLook+"docker 29\ncaddy running caddy|caddy:2.10-alpine\ncaddynet bridge\ncaddynet fbx_shop_production\n"+
		"net fbx_shop_production\nnet fbx_blog_production\nnet bad;name\nfolders yes\nno-ss yes\n", me)
	if !l.Folders || !l.NoPorts || len(l.Networks) != 2 || len(l.Missing) != 1 || l.Missing[0] != "fbx_blog_production" {
		t.Fatalf("%+v", l)
	}
	h, _, _ := newHosts(freshLook+"docker 29\ncaddy running caddy|caddy:2.10-alpine\nnet fbx_shop_production\nfolders yes\n", nil)
	p, _ := h.Plan(context.Background(), "app-1")
	if p.Steps[2].Done || !p.Steps[3].Done {
		t.Fatalf("Caddy off a network is a step to do; folders there are not: %+v", p.Steps)
	}
	h, _, _ = newHosts(freshLook+"docker-stopped yes\n", nil)
	if p, _ := h.Plan(context.Background(), "app-1"); !strings.Contains(p.Refused, "does not run") {
		t.Fatalf("Docker stopped: %q", p.Refused)
	}
}

// The step scripts on a local copy of the host's folders.
func TestStepScripts(t *testing.T) {
	l := newLocalRunner(t)
	l.fake(t, "systemd-run", "exit 0\n")
	h := &Hosts{Run: l}
	ctx := context.Background()
	if _, err := h.script(ctx, "app-1", must(ownerScript(me.ID)), map[string][]byte{"owner": []byte(`{"id":"` + me.ID + `","name":"x"}` + "\n")}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(l.path(apps.OwnerFile)); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("%v %v", fi, err)
	}
	// Another ferrybox's owner file stays.
	if _, err := h.script(ctx, "app-1", must(ownerScript("ffffffffffffffff")), map[string][]byte{"owner": []byte(`{"id":"ffffffffffffffff"}`)}); err == nil || !strings.Contains(err.Error(), "another ferrybox") {
		t.Fatalf("err %v", err)
	}
	if b, _ := os.ReadFile(l.path(apps.OwnerFile)); !strings.Contains(string(b), me.ID) {
		t.Fatal("owner file replaced")
	}
	if _, err := h.script(ctx, "app-1", helperScript, nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(l.path(apps.AppsDir)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", fi, err)
	}
	if _, err := h.script(ctx, "app-1", must(forgetScript("ffffffffffffffff")), nil); err == nil {
		t.Fatal("forgot another's owner file")
	}
	if _, err := h.script(ctx, "app-1", must(forgetScript(me.ID)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.path(apps.OwnerFile)); !os.IsNotExist(err) {
		t.Fatal("owner file still there")
	}
}
