package apps

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// passwordRegistry serves one image, example/private:1 (a program that only
// sleeps), to who has the login. Plain http: Docker takes that from
// 127.0.0.1, where the test's ssh connection puts it on the server.
func passwordRegistry(t *testing.T) (addr string, pin ImagePin) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	_ = os.WriteFile(src, []byte("package main\n\nimport \"time\"\n\nfunc main() { time.Sleep(time.Hour) }\n"), 0o600)
	arch := strings.TrimSpace(func() string {
		out, _ := exec.Command("docker", "exec", os.Getenv("FERRYBOX_APPS_TEST_SERVER"), "dpkg", "--print-architecture").Output()
		return string(out)
	}())
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "sleep"), src)
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	bin, _ := os.ReadFile(filepath.Join(dir, "sleep"))
	var layer bytes.Buffer
	tw := tar.NewWriter(&layer)
	_ = tw.WriteHeader(&tar.Header{Name: "sleep", Mode: 0o755, Size: int64(len(bin))})
	_, _ = tw.Write(bin)
	_ = tw.Close()
	config := fmt.Sprintf(`{"os":"linux","architecture":%q,"config":{"Entrypoint":["/sleep"]},"rootfs":{"type":"layers","diff_ids":[%q]}}`, arch, textSum(layer.String()))
	manifest, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": mediaManifest,
		"config": map[string]any{"mediaType": "application/vnd.docker.container.image.v1+json", "digest": textSum(config), "size": len(config)},
		"layers": []any{map[string]any{"mediaType": "application/vnd.docker.image.rootfs.diff.tar", "digest": textSum(layer.String()), "size": layer.Len()}}})
	parts := map[string]string{textSum(config): config, textSum(layer.String()): layer.String(), textSum(string(manifest)): string(manifest), "1": string(manifest)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != regUser || p != regPass {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			http.Error(w, `{"errors":[{"code":"UNAUTHORIZED"}]}`, http.StatusUnauthorized)
			return
		}
		name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		body, ok := parts[name]
		if name != "" && !ok {
			http.NotFound(w, r)
			return
		}
		if strings.Contains(r.URL.Path, "/manifests/") {
			w.Header().Set("Content-Type", mediaManifest)
			w.Header().Set("Docker-Content-Digest", textSum(body))
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(body))
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), ImagePin{Service: "web", Digest: textSum(string(manifest))}
}

// TestRealLogin deploys an image that needs a login on a real systemd and
// Docker (FERRYBOX_APPS_TEST_SERVER, see helper_real_test.go), and looks for
// the login on the host during and after: a pull that works, one that fails,
// a killed helper and a launch cut off right after it started the unit.
func TestRealLogin(t *testing.T) {
	s := newRealServer(t)
	addr, pin := passwordRegistry(t)
	const port = "5126"
	args := append([]string{"-N", "-R", "127.0.0.1:" + port + ":" + addr}, s.runner.Remote.Args...)
	tunnel := exec.Command("ssh", append(args, s.host)...)
	if err := tunnel.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tunnel.Process.Kill(); _ = tunnel.Wait() })
	s.exec("for i in $(seq 20); do curl -s -o /dev/null http://127.0.0.1:" + port + "/v2/ && exit 0; sleep 1; done; exit 1")
	pin.Ref = "127.0.0.1:" + port + "/example/private:1"
	secret := Login{regUser, regPass}.pair()
	login := func(pass string) []byte {
		return fmt.Appendf(nil, `{"auths":{"127.0.0.1:%s":{"auth":%q}}}`, port, Login{regUser, pass}.pair())
	}
	s.exec("mkdir -p /root/.docker && rm -f /root/.docker/config.json")

	a := &testApp{s: s, name: randomName("apt-"), images: map[string]ImagePin{"web": pin}}
	t.Cleanup(a.cleanup)
	forget := func() { s.exec("docker image rm -f " + PinnedRef(pin) + " >/dev/null 2>&1; true") }
	// nowhere looks for the login: in /run, on the disk (what ferrybox and
	// Docker keep), in the journal and in the units.
	nowhere := func(when string) {
		t.Helper()
		out := s.exec(fmt.Sprintf(`ls -d /run/ferrybox-login-* 2>/dev/null; grep -rl -e '%s' -e '%s' /run /opt/ferrybox /root /etc /tmp /var/tmp 2>/dev/null
journalctl --no-pager | grep -c -e '%s' -e '%s' | grep -v '^0$'; true`, secret, regPass, secret, regPass))
		if strings.TrimSpace(out) != "" {
			t.Errorf("%s: the login is on the host: %s", when, out)
		}
	}
	launch := func(n int, pass string) Launch {
		c, v, _ := a.version(n, "services:\n  web:\n    image: "+pin.Ref+"\n", nil)
		a.id++
		return Launch{App: a.name, Environment: "production", Deployment: a.id, Run: "run" + randomName("")[:6], From: a.current, To: n,
			Owner: s.owner, Version: &v, Volumes: c.Volumes, HealthSeconds: 20, StopSeconds: 2, Images: []string{PinnedRef(pin)}, Login: login(pass)}
	}
	start := func(l Launch) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if res, err := l.Start(ctx, s.runner, s.host); err != nil || !res.Started {
			t.Fatalf("%+v %v", res, err)
		}
	}

	forget()
	l := launch(1, "wrong")
	start(l)
	if o := a.follow(l, 2*time.Minute); o.State != StateStopped || o.Code != "pull" {
		t.Errorf("with a wrong login it ended %s %s: %s", o.State, o.Code, o.Error)
	}
	nowhere("after a failed pull")

	l = launch(1, regPass)
	start(l)
	if o := a.follow(l, 2*time.Minute); o.State != StateLive {
		t.Fatalf("with the login it ended %s %s: %s", o.State, o.Code, o.Error)
	}
	a.current = 1
	nowhere("after a deployment")

	// The helper is killed while it has the login: a docker that hangs in
	// its place on the helper's PATH holds it there.
	forget()
	s.exec(`printf '#!/bin/sh\ncase "$1" in pull) sleep 600 ;; esac\nexec /usr/bin/docker "$@"\n' > /usr/local/bin/docker && chmod 755 /usr/local/bin/docker`)
	t.Cleanup(func() { s.exec("rm -f /usr/local/bin/docker") })
	l = launch(2, regPass)
	start(l)
	dir := "/run/" + loginDir(l.Deployment, l.Run)
	s.exec("for i in $(seq 60); do [ -f " + dir + "/config.json ] && exit 0; sleep 0.5; done; exit 1")
	if got := strings.TrimSpace(s.exec("stat -c '%a %U' " + dir + " " + dir + "/config.json")); got != "700 root\n600 root" {
		t.Errorf("modes: %s", got)
	}
	s.exec("sleep 2; systemctl kill -s KILL " + Unit(l.Deployment, l.Run, false) + "; for i in $(seq 20); do [ -e " + dir + " ] || exit 0; sleep 0.5; done; exit 1")
	nowhere("after a kill of the helper")
	s.exec("rm -f /usr/local/bin/docker")

	// The launch is cut off when the unit runs and before it wrote the
	// login: the helper gives up by itself, and there is nothing to remove.
	l = launch(3, regPass)
	script, in, err := l.Script()
	if err != nil {
		t.Fatal(err)
	}
	cut := strings.Replace(script, "\ngive_login; ans started", "\nkill -9 $$", 1)
	if cut == script {
		t.Fatal("the launch has no such end")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, _ = s.runner.Run(ctx, s.host, cut, in)
	nowhereFile := s.exec("ls /run/" + loginDir(l.Deployment, l.Run))
	if strings.TrimSpace(nowhereFile) != "" {
		t.Errorf("the cut off launch left %s", nowhereFile)
	}
	if o := a.follow(l, 2*time.Minute); o.State != StateStopped || !strings.Contains(o.Error, "did not reach") {
		t.Errorf("without its login it ended %s %s: %s", o.State, o.Code, o.Error)
	}
	nowhere("after a cut off launch")

	if got := strings.TrimSpace(s.exec("ls -A /root/.docker")); strings.Contains(got, "config.json") {
		t.Errorf("Docker's own config was written: %s", got)
	}
}
