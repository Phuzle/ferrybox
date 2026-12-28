package apps

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
)

// The helper on a real host: a local container with systemd, sshd and
// Docker inside (plugins/testdata/Dockerfile, run --privileged with volumes
// for /var/lib/docker and /var/lib/containerd, then apt-get install docker.io
// docker-compose-v2). It is never started here: name a running one, and the
// test logs in with a key of its own over ssh on 127.0.0.1.
//
//	FERRYBOX_APPS_TEST_SERVER=<container> go test -count=1 -v -run TestRealHelper ./internal/apps
//
// What it leaves on that server is its own (labelled app names apt-*).

type realServer struct {
	t      *testing.T
	name   string
	runner SSHRunner
	host   string
	owner  Owner
	key    string
	dir    string
}

func newRealServer(t *testing.T) *realServer {
	name := os.Getenv("FERRYBOX_APPS_TEST_SERVER")
	if name == "" {
		t.Skip("set FERRYBOX_APPS_TEST_SERVER to a running test container")
	}
	s := &realServer{t: t, name: name, owner: Owner{ID: "apps-test-owner-1", Name: "the test"}}
	dir, err := os.MkdirTemp("", "fbapps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	key := filepath.Join(dir, "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "apps-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, _ := os.ReadFile(key + ".pub")
	s.exec("mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%s' '" + strings.TrimSpace(string(pub)) + "\n' >> /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys")
	s.exec(`mkdir -p /opt/ferrybox && printf '{"id":"apps-test-owner-1","name":"the test"}\n' > /opt/ferrybox/owner`)
	s.key, s.dir = key, dir
	s.connect()
	return s
}

// connect finds sshd's port, which a restart of the container changes.
func (s *realServer) connect() {
	key, dir := s.key, s.dir
	out, err := exec.Command("docker", "port", s.name, "22/tcp").Output()
	if err != nil {
		s.t.Fatalf("docker port: %v", err)
	}
	_, port, _ := strings.Cut(strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]), ":")
	// keys.Remote asks about an unknown host key (it only ever tightens):
	// the test knows the key before it logs in.
	var known []byte
	for i := 0; i < 30 && len(known) == 0; i++ {
		known, _ = exec.Command("ssh-keyscan", "-p", port, "-t", "ed25519", "127.0.0.1").Output()
		if len(known) == 0 {
			time.Sleep(time.Second)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "known_hosts"), known, 0o600); err != nil {
		s.t.Fatal(err)
	}
	s.runner = SSHRunner{Remote: keys.Remote{Args: []string{"-F", "/dev/null", "-p", port, "-i", key, "-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none", "-o", "BatchMode=yes", "-o", "UserKnownHostsFile=" + filepath.Join(dir, "known_hosts"),
		"-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=5"}}}
	s.host = "root@127.0.0.1"
}

// exec runs sh as root in the container, without ssh: for set-up and looking.
func (s *realServer) exec(script string) string {
	s.t.Helper()
	out, err := exec.Command("docker", "exec", s.name, "sh", "-c", script).CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

func (s *realServer) run(script string, stdin []byte) string {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, err := s.runner.Run(ctx, s.host, script, stdin)
	if err != nil {
		s.t.Fatalf("ssh: %v\n%s", err, out)
	}
	return out
}

// testApp is one app on the test server, deployed version after version.
type testApp struct {
	s       *realServer
	name    string
	current int
	id      int64
	images  map[string]ImagePin
	pull    []string // instead of the images' refs, when set
}

func randomName(prefix string) string {
	b := make([]byte, 4)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// pin pulls ref on the server and gives its digest, as the registry would.
func (s *realServer) pin(service, ref string) ImagePin {
	out := s.run("docker pull -q "+ref+" >/dev/null && docker image inspect --format '{{index .RepoDigests 0}}' "+ref, nil)
	_, digest, ok := strings.Cut(strings.TrimSpace(out), "@")
	if !ok {
		s.t.Fatalf("no digest for %s: %q", ref, out)
	}
	return ImagePin{Service: service, Ref: ref, Digest: digest}
}

// version makes version n from a compose file, as the engine will: docker
// compose reads it on the host, Copy makes ferrybox's copy.
func (a *testApp) version(n int, compose string, vars []EnvEntry) (*ComposeCopy, VersionFiles, DataFiles) {
	t := a.s.t
	t.Helper()
	script, err := ComposeConfigScript(a.name, "production")
	if err != nil {
		t.Fatal(err)
	}
	model := a.s.run(script, []byte(compose))
	c, err := Copy(ComposeInput{App: a.name, Environment: "production", Version: n, Model: []byte(model), Images: a.images,
		Services: []Service{{Name: "cache", Kind: KindData}}})
	if err != nil || len(c.Refused) > 0 {
		t.Fatalf("copy: %v %v", err, c.Refused)
	}
	env, err := WriteEnv(vars)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("sha256:%064x", n)
	return c, VersionFiles{Sum: sum, Compose: c.Version, Env: env}, DataFiles{Compose: c.Data, Env: env}
}

func (a *testApp) launch(to int, c *ComposeCopy, v VersionFiles, data DataFiles, health int) (Launch, LaunchResult) {
	a.id++
	l := Launch{App: a.name, Environment: "production", Deployment: a.id, Run: "run" + randomName("")[:6], From: a.current, To: to,
		Owner: a.s.owner, Version: &v, Data: &data, Volumes: c.Volumes, HealthSeconds: health, StopSeconds: 5}
	for _, p := range a.images {
		l.Images = append(l.Images, PinnedRef(p))
	}
	if a.pull != nil {
		l.Images = a.pull
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := l.Start(ctx, a.s.runner, a.s.host)
	if err != nil {
		a.s.t.Fatalf("launch: %v", err)
	}
	return l, res
}

// follow reads the deployment until it ends, as ferrybox does.
func (a *testApp) follow(l Launch, within time.Duration) Outcome {
	t := a.s.t
	t.Helper()
	d := Deployment{ID: l.Deployment, Run: l.Run, App: l.App, Environment: l.Environment, State: StateWaiting}
	var off int64
	var log strings.Builder
	end := time.Now().Add(within)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		rd, err := Read(ctx, a.s.runner, a.s.host, l.App, l.Environment, l.Deployment, l.Run, off)
		cancel()
		if err == nil {
			off += int64(len(rd.Log))
			log.WriteString(rd.Log)
			o := Judge(d, rd)
			d.State = o.State
			if IsEnd(o.State) || o.State == StateUnknown {
				t.Logf("deployment %d ended %s %s %s\n%s", l.Deployment, o.State, o.Code, o.Error, log.String())
				return o
			}
		}
		if time.Now().After(end) {
			t.Fatalf("deployment %d did not end in %s; log:\n%s", l.Deployment, within, log.String())
		}
		time.Sleep(time.Second)
	}
}

// waitSwitching waits until the deployment on the host is switching.
func (a *testApp) waitSwitching() {
	a.s.exec(fmt.Sprintf(`for i in $(seq 90); do grep -q '"state":"switching"' /opt/ferrybox/apps/%s/production/state.json && exit 0; sleep 1; done; exit 1`, a.name))
}

// serving says which version of the app answers on its network.
func (a *testApp) serving() string {
	out, _ := exec.Command("docker", "exec", a.s.name, "sh", "-c",
		"docker run --rm --network fbx_"+a.name+"_production "+PinnedRef(a.images["web"])+" wget -q -T 3 -O- http://web:8080/ 2>&1").CombinedOutput()
	return strings.TrimSpace(string(out))
}

func (a *testApp) cleanup() {
	a.s.exec(fmt.Sprintf(`ids=$(docker ps -aq --filter label=%s=%s); [ -z "$ids" ] || docker rm -f $ids >/dev/null
docker network rm fbx_%s_production >/dev/null 2>&1; docker volume ls -q --filter label=%s=%s | xargs -r docker volume rm >/dev/null
rm -rf /opt/ferrybox/apps/%s`, LabelApp, a.name, a.name, LabelApp, a.name, a.name))
}

// webCompose is a web service that says its version, and is healthy after
// delay seconds (never, with delay < 0), with a data service beside it.
func webCompose(version string, delay int) string {
	health := `["CMD", "test", "-e", "/tmp/ready"]`
	if delay < 0 {
		health = `["CMD", "false"]`
	}
	return fmt.Sprintf(`services:
  web:
    image: busybox:1.37
    command: ["sh", "-c", "mkdir -p /www && echo %s > /www/index.html && sleep %d && touch /tmp/ready; exec httpd -f -p 8080 -h /www"]
    environment:
      SECRET: ${SECRET}
      PLAIN: ${PLAIN:-none}
    ports: ["8080:8080"]
    container_name: web
    depends_on: [cache]
    healthcheck: {test: %s, interval: 1s, retries: 3}
    volumes: ["files:/files"]
  cache:
    image: busybox:1.37
    command: ["sh", "-c", "touch /tmp/ready; exec sleep 100000"]
    healthcheck: {test: ["CMD", "test", "-e", "/tmp/ready"], interval: 1s}
    volumes: ["cachedata:/data"]
volumes:
  files: {}
  cachedata: {}
`, version, max(delay, 0), health)
}

func TestRealHelper(t *testing.T) {
	s := newRealServer(t)
	a := &testApp{s: s, name: randomName("apt-")}
	a.images = map[string]ImagePin{"web": s.pin("web", "busybox:1.37"), "cache": s.pin("cache", "busybox:1.37")}
	t.Cleanup(a.cleanup)
	secret := "it's a \"quoted\" $HOME ${X} `x` value\twith a tab,\nline 2 and   spaces  "
	vars := []EnvEntry{{Name: "SECRET", Value: secret}}

	t.Run("compose fetches nothing", func(t *testing.T) {
		script, err := ComposeConfigScript(a.name, "production")
		if err != nil {
			t.Fatal(err)
		}
		for _, inc := range []string{"oci://registry.invalid/x/y:1", "https://git.invalid/x/y.git"} {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			out, err := s.runner.Run(ctx, s.host, script, []byte("include:\n  - "+inc+"\nservices:\n  web: {image: busybox:1.37}\n"))
			cancel()
			if err == nil || !strings.Contains(err.Error()+out, "disabled") {
				t.Fatalf("%s: %v\n%s", inc, err, out)
			}
		}
	})

	t.Run("first deployment", func(t *testing.T) {
		c, v, d := a.version(1, webCompose("one", 1), vars)
		l, res := a.launch(1, c, v, d, 60)
		if !res.Started {
			t.Fatalf("not started: %+v", res)
		}
		if o := a.follow(l, 3*time.Minute); o.State != StateLive {
			t.Fatalf("ended %s %s: %s", o.State, o.Code, o.Error)
		}
		a.current = 1
		if got := a.serving(); got != "one" {
			t.Fatalf("serving %q", got)
		}
		got := s.exec(fmt.Sprintf("docker exec %s_production_web_v1 printenv SECRET", a.name))
		if got != secret+"\n" {
			t.Fatalf("the value arrived as %q, not %q", got, secret)
		}
		if p := s.exec(fmt.Sprintf("docker exec %s_production_web_v1 printenv PLAIN", a.name)); p != "none\n" {
			t.Fatalf("PLAIN = %q", p)
		}
		// Launched twice (an answer lost): started once.
		res2, err := l.Start(context.Background(), s.runner, s.host)
		if err != nil || !res2.Started {
			t.Fatalf("second launch: %+v %v", res2, err)
		}
		if n := strings.Count(s.exec("cat /opt/ferrybox/apps/"+a.name+"/production/deployments/1/log"), "ferrybox apps helper,"); n != 1 {
			t.Fatalf("the helper ran %d times", n)
		}
	})

	t.Run("by hand with the README", func(t *testing.T) {
		e := EnvDir(a.name, "production")
		readme := s.exec("cat " + e + "/README.txt")
		var lines []string
		for l := range strings.Lines(readme) {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "docker compose -f ") {
				lines = append(lines, l)
			}
		}
		if len(lines) != 2 {
			t.Fatalf("README: %s", readme)
		}
		s.exec(fmt.Sprintf("docker rm -f %s_production_web_v1 %s_production_cache", a.name, a.name))
		s.exec("cd / && " + lines[0] + " && " + lines[1])
		s.exec(fmt.Sprintf(`for i in $(seq 30); do [ "$(docker inspect -f '{{.State.Health.Status}}' %s_production_web_v1)" = healthy ] && exit 0; sleep 1; done; exit 1`, a.name))
		if got := a.serving(); got != "one" {
			t.Fatalf("by hand: serving %q", got)
		}
		if got := s.exec(fmt.Sprintf("docker exec %s_production_web_v1 printenv SECRET", a.name)); got != secret+"\n" {
			t.Fatalf("by hand: the value arrived as %q", got)
		}
	})

	t.Run("update", func(t *testing.T) {
		c, v, d := a.version(2, webCompose("two", 1), vars)
		l, _ := a.launch(2, c, v, d, 60)
		if o := a.follow(l, 3*time.Minute); o.State != StateLive || o.Host.Current != 2 {
			t.Fatalf("ended %s %s: %s", o.State, o.Code, o.Error)
		}
		a.current = 2
		if got := a.serving(); got != "two" {
			t.Fatalf("serving %q", got)
		}
		if out := s.exec(fmt.Sprintf("docker ps -aq --filter label=%s=%s --filter label=%s=1", LabelApp, a.name, LabelVersion)); strings.TrimSpace(out) != "" {
			t.Fatal("version 1's containers are still there")
		}
	})

	t.Run("never healthy goes back", func(t *testing.T) {
		c, v, d := a.version(3, webCompose("three", -1), vars)
		l, _ := a.launch(3, c, v, d, 15)
		o := a.follow(l, 3*time.Minute)
		if o.State != StateWentBack || o.Code != CodeHealth || o.Host.Current != 2 {
			t.Fatalf("ended %s %s: %s", o.State, o.Code, o.Error)
		}
		if got := a.serving(); got != "two" {
			t.Fatalf("serving %q after going back", got)
		}
		if link := strings.TrimSpace(s.exec("readlink " + EnvDir(a.name, "production") + "/current")); link != "versions/2" {
			t.Fatalf("current is %s", link)
		}
	})

	t.Run("ferrybox gone in the middle", func(t *testing.T) {
		c, v, d := a.version(4, webCompose("four", 8), vars)
		l, res := a.launch(4, c, v, d, 60)
		if !res.Started {
			t.Fatalf("%+v", res)
		}
		// Nobody follows: the helper goes on alone. Later ferrybox reads.
		time.Sleep(25 * time.Second)
		if o := a.follow(l, 2*time.Minute); o.State != StateLive {
			t.Fatalf("ended %s %s: %s", o.State, o.Code, o.Error)
		}
		a.current = 4
	})

	t.Run("host restarted in the middle", func(t *testing.T) {
		c, v, d := a.version(5, webCompose("five", 40), vars)
		l, _ := a.launch(5, c, v, d, 90)
		// Wait for the switch, then restart the host.
		a.waitSwitching()
		time.Sleep(3 * time.Second)
		if out, err := exec.Command("docker", "restart", "-t", "10", s.name).CombinedOutput(); err != nil {
			t.Fatalf("restart: %v %s", err, out)
		}
		waitUp(t, s)
		s.connect()
		o := a.follow(l, time.Minute)
		if o.State != StateUnknown || o.Code != CodeHelperGone || o.Known != StateSwitching {
			t.Fatalf("after the restart: %s %s (%s)", o.State, o.Code, o.Known)
		}
		// Stop starts a helper that brings version 4 back.
		back := l
		back.Back, back.Version, back.Data = true, nil, nil
		res, err := back.Start(context.Background(), s.runner, s.host)
		if err != nil || !res.Started {
			t.Fatalf("back: %+v %v", res, err)
		}
		if o := a.follow(back, 3*time.Minute); o.State != StateWentBack || o.Host.Current != 4 {
			t.Fatalf("back ended %s %s: %s", o.State, o.Code, o.Error)
		}
		if got := a.serving(); got != "four" {
			t.Fatalf("serving %q", got)
		}
	})

	t.Run("second ferrybox refused", func(t *testing.T) {
		c, v, d := a.version(6, webCompose("six", 1), vars)
		other := *a
		other.s = &realServer{t: t, name: s.name, runner: s.runner, host: s.host, owner: Owner{ID: "another-ferrybox-2", Name: "other"}}
		other.id = 100
		_, res := other.launch(6, c, v, d, 30)
		if res.Started || res.Code != CodeOtherOwner || !strings.Contains(res.Error, "the test") {
			t.Fatalf("%+v", res)
		}
		if out := s.exec("ls /opt/ferrybox/apps/" + a.name + "/production/deployments/; ls /opt/ferrybox/apps/" + a.name + "/production/versions/"); strings.Contains(out, "101") || strings.Contains(out, "6\n") {
			t.Fatalf("the other ferrybox wrote: %s", out)
		}
	})

	t.Run("stopped before the switch", func(t *testing.T) {
		c, v, d := a.version(7, webCompose("seven", 1), vars)
		a.pull = []string{"busybox@sha256:" + strings.Repeat("0", 64)}
		l, _ := a.launch(7, c, v, d, 30)
		a.pull = nil
		o := a.follow(l, 3*time.Minute)
		if o.State != StateStopped || o.Code != CodePull || o.Host.Current != 4 {
			t.Fatalf("ended %s %s", o.State, o.Code)
		}
		if got := a.serving(); got != "four" {
			t.Fatalf("serving %q", got)
		}
	})

	t.Run("stop during the switch goes back", func(t *testing.T) {
		c, v, d := a.version(8, webCompose("eight", 40), vars)
		l, _ := a.launch(8, c, v, d, 90)
		a.waitSwitching()
		time.Sleep(3 * time.Second)
		if err := AskStop(context.Background(), s.runner, s.host, l.App, l.Environment, l.Deployment); err != nil {
			t.Fatal(err)
		}
		o := a.follow(l, 3*time.Minute)
		if o.State != StateWentBack || o.Code != CodeByUser || o.Host.Current != 4 {
			t.Fatalf("ended %s %s: %s", o.State, o.Code, o.Error)
		}
		if got := a.serving(); got != "four" {
			t.Fatalf("serving %q", got)
		}
	})

	t.Run("two deployments one after the other", func(t *testing.T) {
		c9, v9, d9 := a.version(9, webCompose("nine", 5), vars)
		c10, v10, d10 := a.version(10, webCompose("ten", 1), vars)
		l9, _ := a.launch(9, c9, v9, d9, 60)
		a.current = 9
		// The second waits for the host's lock; it was planned from 9.
		l10, res := a.launch(10, c10, v10, d10, 60)
		if !res.Started {
			t.Fatalf("%+v", res)
		}
		if o := a.follow(l9, 3*time.Minute); o.State != StateLive {
			t.Fatalf("first ended %s %s: %s", o.State, o.Code, o.Error)
		}
		if o := a.follow(l10, 3*time.Minute); o.State != StateLive || o.Host.Current != 10 {
			t.Fatalf("second ended %s %s: %s", o.State, o.Code, o.Error)
		}
		a.current = 10
		if got := a.serving(); got != "ten" {
			t.Fatalf("serving %q", got)
		}
		// One planned from a version that is no longer live does nothing.
		c11, v11, d11 := a.version(11, webCompose("eleven", 1), vars)
		a.current = 9
		l11, _ := a.launch(11, c11, v11, d11, 60)
		a.current = 10
		if o := a.follow(l11, 2*time.Minute); o.State != StateStopped || o.Code != CodeReplaced {
			t.Fatalf("stale ended %s %s: %s", o.State, o.Code, o.Error)
		}
		if got := a.serving(); got != "ten" {
			t.Fatalf("serving %q", got)
		}
	})

	t.Run("a deployment after helper_gone", func(t *testing.T) {
		c, v, d := a.version(12, webCompose("twelve", 40), vars)
		l, _ := a.launch(12, c, v, d, 90)
		a.waitSwitching()
		time.Sleep(3 * time.Second)
		if out, err := exec.Command("docker", "restart", "-t", "10", s.name).CombinedOutput(); err != nil {
			t.Fatalf("restart: %v %s", err, out)
		}
		waitUp(t, s)
		s.connect()
		if o := a.follow(l, time.Minute); o.State != StateUnknown || o.Code != CodeHelperGone {
			t.Fatalf("after the restart: %s %s", o.State, o.Code)
		}
		// Docker brought the half-started version 12 back with the host.
		c13, v13, d13 := a.version(13, webCompose("thirteen", 1), vars)
		l13, _ := a.launch(13, c13, v13, d13, 60)
		if o := a.follow(l13, 3*time.Minute); o.State != StateLive || o.Host.Current != 13 {
			t.Fatalf("ended %s %s: %s", o.State, o.Code, o.Error)
		}
		a.current = 13
		if got := a.serving(); got != "thirteen" {
			t.Fatalf("serving %q", got)
		}
		if out := s.exec(fmt.Sprintf("docker ps -q --filter label=%s=%s --filter label=%s=12", LabelApp, a.name, LabelVersion)); strings.TrimSpace(out) != "" {
			t.Fatal("version 12 still runs")
		}
	})

	t.Run("stop, start, delete", func(t *testing.T) {
		op := EnvOp{App: a.name, Environment: "production", Owner: s.owner, Volumes: []string{"cachedata"}}
		ctx := context.Background()
		if err := op.Stop(ctx, s.runner, s.host); err != nil {
			t.Fatal(err)
		}
		if got := a.serving(); got == "thirteen" {
			t.Fatal("still serving after Stop")
		}
		if err := op.Start(ctx, s.runner, s.host); err != nil {
			t.Fatal(err)
		}
		// The old /tmp/ready is still in the container: wait for the answer.
		got := ""
		for i := 0; i < 30 && got != "thirteen"; i++ {
			time.Sleep(time.Second)
			got = a.serving()
		}
		if got != "thirteen" {
			t.Fatalf("serving %q after Start", got)
		}
		other := EnvOp{App: a.name, Environment: "production", Owner: Owner{ID: "another-ferrybox-2"}}
		if err := other.Delete(ctx, s.runner, s.host); err == nil {
			t.Fatal("another ferrybox deleted")
		}
		var hs HostState
		if err := json.Unmarshal([]byte(s.exec("cat /opt/ferrybox/apps/"+a.name+"/production/state.json")), &hs); err != nil || hs.Helper != HelperSum {
			t.Fatalf("state.json: %v, helper %s (want %s)", err, hs.Helper, HelperSum)
		}
		if err := op.Delete(ctx, s.runner, s.host); err != nil {
			t.Fatal(err)
		}
		out := s.exec(fmt.Sprintf("docker ps -aq --filter label=%s=%s; docker volume ls -q --filter label=%s=%s; ls /opt/ferrybox/apps", LabelApp, a.name, LabelApp, a.name))
		if strings.Contains(out, "cachedata") || strings.Contains(out, a.name+"\n") {
			t.Fatalf("left after delete: %s", out)
		}
		if !strings.Contains(out, a.name+"_production_files") {
			t.Fatalf("a volume not named was removed: %s", out)
		}
	})
}

func waitUp(t *testing.T, s *realServer) {
	t.Helper()
	end := time.Now().Add(2 * time.Minute)
	for time.Now().Before(end) {
		out, _ := exec.Command("docker", "exec", s.name, "systemctl", "is-system-running").Output()
		if st := strings.TrimSpace(string(out)); st == "running" || st == "degraded" {
			if exec.Command("docker", "exec", s.name, "docker", "info").Run() == nil {
				return
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatal("the server did not come back")
}
