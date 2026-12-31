package proxy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/keys"
)

// Caddy on a real host: a local container with systemd, sshd and Docker
// inside (plugins/testdata/Dockerfile, run --privileged with volumes for
// /var/lib/docker and /var/lib/containerd, then apt-get install docker.io).
// It is never started here: name a running one. The test logs in over ssh on
// 127.0.0.1 with a key of its own, switches the host on with Caddy's own
// local authority (tls internal, never a public one), and removes what it
// made at the end.
//
//	FERRYBOX_APPS_TEST_SERVER=<container> go test -count=1 -v -run TestRealCaddy ./internal/apps/proxy

type realHost struct {
	t    *testing.T
	name string
	run  SSH
	host string
}

func newRealHost(t *testing.T) *realHost {
	name := os.Getenv("FERRYBOX_APPS_TEST_SERVER")
	if name == "" {
		t.Skip("set FERRYBOX_APPS_TEST_SERVER to a running test container")
	}
	r := &realHost{t: t, name: name, host: "root@127.0.0.1"}
	dir, err := os.MkdirTemp("", "fbproxy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	key := filepath.Join(dir, "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "proxy-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, _ := os.ReadFile(key + ".pub")
	r.exec("mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%s\\n' '" + strings.TrimSpace(string(pub)) + "' >> /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys")
	out, err := exec.Command("docker", "port", name, "22/tcp").Output()
	if err != nil {
		t.Fatalf("docker port: %v", err)
	}
	_, port, _ := strings.Cut(strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]), ":")
	// ferrybox's ssh turns accept-new into ask, so known_hosts is filled
	// first, from the container's own host key.
	hostKey := r.exec("cat /etc/ssh/ssh_host_ed25519_key.pub")
	f := strings.Fields(hostKey)
	if len(f) < 2 {
		t.Fatalf("host key %q", hostKey)
	}
	if err := os.WriteFile(filepath.Join(dir, "known_hosts"), []byte("[127.0.0.1]:"+port+" "+f[0]+" "+f[1]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.run = SSH{Remote: keys.Remote{Args: []string{"-F", "/dev/null", "-p", port, "-i", key, "-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none", "-o", "BatchMode=yes", "-o", "UserKnownHostsFile=" + filepath.Join(dir, "known_hosts"),
		"-o", "StrictHostKeyChecking=yes", "-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "ConnectTimeout=5"}}, Wait: 5 * time.Minute}
	return r
}

// exec runs sh as root in the container, without ssh: for set-up and looking.
func (r *realHost) exec(script string) string {
	r.t.Helper()
	out, err := exec.Command("docker", "exec", r.name, "sh", "-c", script).CombinedOutput()
	if err != nil {
		r.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

// get asks Caddy on the host, as a visitor would, and gives the status code
// and body ("code body").
func (r *realHost) get(args string) string {
	r.t.Helper()
	out, _ := exec.Command("docker", "exec", r.name, "sh", "-c",
		"curl -s -k -o /tmp/body -D /tmp/head -w '%{http_code}' --max-time 20 "+args+"; printf ' '; cat /tmp/body").CombinedOutput()
	return strings.TrimSpace(string(out))
}

func (r *realHost) head(name string) string {
	r.t.Helper()
	out, _ := exec.Command("docker", "exec", r.name, "sh", "-c", "grep -i '^"+name+":' /tmp/head | tr -d '\\r'").CombinedOutput()
	return strings.TrimSpace(string(out))
}

func (r *realHost) wait(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if ok() {
			return
		}
	}
	r.t.Fatalf("waited too long for %s", what)
}

const https = "--resolve shop.example.com:443:127.0.0.1 --resolve www.shop.example.com:443:127.0.0.1 "

func TestRealCaddy(t *testing.T) {
	r := newRealHost(t)
	ctx := context.Background()
	owner := apps.Owner{ID: "proxy-test-owner-1", Name: "the proxy test"}
	ownerOf := func(context.Context) (apps.Owner, error) { return owner, nil }
	h := &Hosts{Run: r.run, Owner: ownerOf, Tokens: &confirm.Tokens{}, Options: Options{Internal: true}}
	c := &Caddy{Run: r.run, Owner: ownerOf, Checker: &Checker{}}
	host := apps.HostRef{Host: r.host}
	t.Cleanup(func() {
		r.exec("docker rm -f fbx-caddy shop_production_web_v1 shop_production_web_v2 >/dev/null 2>&1; docker network rm fbx_shop_production >/dev/null 2>&1; " +
			"rm -rf /opt/ferrybox/caddy /opt/ferrybox/owner; true")
	})

	// Switched on: plan, yes, job.
	p, err := h.Plan(ctx, r.host)
	if err != nil || p.Refused != "" {
		t.Fatalf("plan: %+v %v", p, err)
	}
	if _, again, err := h.On(ctx, ctx, r.host, p.Confirm); err != nil || again != nil {
		t.Fatalf("on: %+v %v", again, err)
	}
	var j Job
	r.wait("the job", func() bool { jj := h.JobOf(r.host); j = *jj; return jj.State != JobRunning })
	if j.State != JobDone || !strings.HasPrefix(j.Proxy, "v2.") {
		t.Fatalf("job: %+v", j)
	}
	t.Logf("switched on: Caddy %s", j.Proxy)
	if got := r.exec("stat -c '%a %n' /opt/ferrybox/owner /opt/ferrybox/caddy/Caddyfile /opt/ferrybox/caddy/sites /opt/ferrybox/caddy/run /opt/ferrybox/caddy/data /opt/ferrybox/apps"); !strings.Contains(got, "644 /opt/ferrybox/owner") ||
		!strings.Contains(got, "700 /opt/ferrybox/caddy/sites") || !strings.Contains(got, "700 /opt/ferrybox/caddy/run") || !strings.Contains(got, "700 /opt/ferrybox/apps") {
		t.Fatalf("modes:\n%s", got)
	}
	// A second plan: everything done; a second ferrybox is refused.
	if p, _ := h.Plan(ctx, r.host); p.Refused != "" || !p.Steps[0].Done || !p.Steps[2].Done {
		t.Fatalf("again: %+v", p)
	}
	other := &Hosts{Run: r.run, Owner: func(context.Context) (apps.Owner, error) {
		return apps.Owner{ID: "someone-else-0001", Name: "Sam"}, nil
	}, Tokens: &confirm.Tokens{}}
	if p, _ := other.Plan(ctx, r.host); !strings.Contains(p.Refused, "the proxy test") {
		t.Fatalf("other owner: %+v", p)
	}

	// A web service on the environment's network.
	r.exec("docker network create --label com.phuzle.ferrybox.app=shop fbx_shop_production >/dev/null && " +
		"docker run -d --name shop_production_web_v1 --network fbx_shop_production " + DefaultImage + " caddy respond --listen :8080 'v1' >/dev/null")
	if err := c.Join(ctx, host, "fbx_shop_production"); err != nil {
		t.Fatal(err)
	}
	if err := c.Join(ctx, host, "fbx_shop_production"); err != nil {
		t.Fatalf("join twice: %v", err)
	}
	pw, _ := NewPassword("admin", "long enough")
	site := Site{App: "shop", Environment: "production",
		Domains: []Domain{
			{Name: "shop.example.com", Service: "web", Ready: true},
			{Name: "www.shop.example.com", RedirectTo: "shop.example.com", Ready: true},
		},
		Upstreams: map[string][]string{"web": {"shop_production_web_v1:8080"}}}
	load := func(s Site) error {
		name, content, err := BuildSite(s)
		if err != nil {
			t.Fatal(err)
		}
		return c.Load(ctx, host, map[string][]byte{name: content})
	}
	if err := load(site); err != nil {
		t.Fatal(err)
	}
	r.wait("HTTPS", func() bool { return r.get(https+"https://shop.example.com/") == "200 v1" })
	if got := r.get(https + "https://www.shop.example.com/x?y=1"); !strings.HasPrefix(got, "301") || r.head("location") != "location: https://shop.example.com/x?y=1" {
		t.Fatalf("www: %q %q", got, r.head("location"))
	}
	if got := r.get("--resolve shop.example.com:80:127.0.0.1 http://shop.example.com/a"); !strings.HasPrefix(got, "308") {
		t.Fatalf("http to https with the catch-all: %q", got)
	}
	if got := r.get("http://127.0.0.1" + CheckPath); got != "200 "+CheckToken(owner) {
		t.Fatalf("check path: %q", got)
	}
	certs, err := c.Certificates(ctx, host)
	if err != nil || len(certs) == 0 || certs[0].Domain != "shop.example.com" && certs[len(certs)-1].Domain != "shop.example.com" {
		t.Fatalf("certificates: %+v %v", certs, err)
	}
	for _, ce := range certs {
		t.Logf("certificate %s from %q until %s", ce.Domain, ce.Issuer, ce.NotAfter.Format(time.RFC3339))
		if !strings.Contains(ce.Issuer, "Caddy Local Authority") {
			t.Errorf("not Caddy's own authority: %+v", ce)
		}
	}
	if got := r.exec("docker logs fbx-caddy 2>&1 | grep -c -i 'acme' || true"); strings.TrimSpace(got) != "0" {
		t.Errorf("Caddy talked about ACME %s times", strings.TrimSpace(got))
	}

	// A bad config: refused, the old one runs on, the files are the old.
	before := r.exec("cat /opt/ferrybox/caddy/sites/shop.production.caddy")
	err = c.Load(ctx, host, map[string][]byte{"shop.production.caddy": []byte("shop.example.com {\n\tnot_a_directive\n}\n")})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("bad config: %v", err)
	}
	t.Logf("refused as it should be: %v", err)
	if got := r.get(https + "https://shop.example.com/"); got != "200 v1" {
		t.Fatalf("after a bad config: %q", got)
	}
	if after := r.exec("cat /opt/ferrybox/caddy/sites/shop.production.caddy"); after != before {
		t.Fatalf("files not put back:\n%s", after)
	}

	// Caddy restarted: serves again from the files, and its socket works.
	r.exec("docker restart -t 10 fbx-caddy >/dev/null")
	r.wait("Caddy after a restart", func() bool { return r.get(https+"https://shop.example.com/") == "200 v1" })
	site.Domains[0].Auth = &pw
	if err := load(site); err != nil {
		t.Fatalf("load after restart: %v", err)
	}
	if got := r.get(https + "https://shop.example.com/"); !strings.HasPrefix(got, "401") {
		t.Fatalf("password: %q", got)
	}
	if got := r.get(https + "-u admin:'long enough' https://shop.example.com/"); got != "200 v1" {
		t.Fatalf("with the password: %q", got)
	}
	if got := r.get(https + "-u admin:wrong https://shop.example.com/"); !strings.HasPrefix(got, "401") {
		t.Fatalf("wrong password: %q", got)
	}
	if got := r.exec("stat -c %a /opt/ferrybox/caddy/sites/shop.production.caddy"); strings.TrimSpace(got) != "600" {
		t.Fatalf("site file mode %s", got)
	}

	// Caddy made new (stopped, then switched on again): it is back on the
	// apps' network, so the site still reaches its service.
	r.exec("docker stop -t 5 fbx-caddy >/dev/null")
	p, err = h.Plan(ctx, r.host)
	if err != nil || p.Refused != "" || p.Steps[2].Done {
		t.Fatalf("plan with Caddy stopped: %+v %v", p, err)
	}
	if _, again, err := h.On(ctx, ctx, r.host, p.Confirm); err != nil || again != nil {
		t.Fatalf("on again: %+v %v", again, err)
	}
	r.wait("the second job", func() bool { jj := h.JobOf(r.host); j = *jj; return jj.State != JobRunning })
	if j.State != JobDone {
		t.Fatalf("second job: %+v", j)
	}
	r.wait("the site after Caddy was made new", func() bool { return r.get(https+"-u admin:'long enough' https://shop.example.com/") == "200 v1" })
	if l, err := h.Look(ctx, r.host); err != nil || len(l.Missing) != 0 || !l.Folders || !l.Counted {
		t.Fatalf("look after: %+v %v", l, err)
	}

	// A load cut off between the swap and the reload (a bad file live, the
	// old folder left as .old): the next load puts the old folder back
	// first, then goes on.
	good := r.exec("cat /opt/ferrybox/caddy/sites/shop.production.caddy")
	r.exec("cd /opt/ferrybox/caddy && cp -a sites .old && printf 'shop.example.com {\\n\\tnot_a_directive\\n}\\n' > sites/shop.production.caddy")
	if err := c.Load(ctx, host, map[string][]byte{"blog.production.caddy": []byte("# nothing yet\n")}); err != nil {
		t.Fatalf("load after a cut-off one: %v", err)
	}
	if got := r.exec("cat /opt/ferrybox/caddy/sites/shop.production.caddy"); got != good {
		t.Fatalf("not undone:\n%s", got)
	}
	if got := r.exec("ls -a /opt/ferrybox/caddy | grep -E '^[.](old|cut|stage)' || true"); strings.TrimSpace(got) != "" {
		t.Fatalf("left behind: %q", got)
	}
	if err := c.Load(ctx, host, map[string][]byte{"blog.production.caddy": nil}); err != nil {
		t.Fatal(err)
	}

	// The gap: "Updating", 503 and Retry-After.
	site.Domains[0].Auth = nil
	site.Updating = []string{"web"}
	if err := load(site); err != nil {
		t.Fatal(err)
	}
	if got := r.get(https + "https://shop.example.com/"); !strings.HasPrefix(got, "503") || !strings.Contains(got, "Updating") || r.head("retry-after") != "retry-after: 10" {
		t.Fatalf("updating: %q %q", got, r.head("retry-after"))
	}

	// The environment goes: its file is removed and Caddy leaves its network.
	if err := c.Load(ctx, host, map[string][]byte{"shop.production.caddy": nil}); err != nil {
		t.Fatal(err)
	}
	if err := c.Leave(ctx, host, "fbx_shop_production"); err != nil {
		t.Fatal(err)
	}

	// Switched off.
	_, p2, err := h.Off(ctx, ctx, r.host, "")
	if err != nil || p2.Refused != "" {
		t.Fatalf("off plan: %+v %v", p2, err)
	}
	if _, again, err := h.Off(ctx, ctx, r.host, p2.Confirm); err != nil || again != nil {
		t.Fatalf("off: %+v %v", again, err)
	}
	r.wait("switching off", func() bool { return h.JobOf(r.host).State != JobRunning })
	if j := h.JobOf(r.host); j.State != JobDone {
		t.Fatalf("off job: %+v", j)
	}
	if got := r.exec("docker ps -a --filter name=^fbx-caddy$ --format '{{.Names}}'; test -f /opt/ferrybox/owner && echo owner; true"); strings.TrimSpace(got) != "" {
		t.Fatalf("left after off: %q", got)
	}
}
