package plugins

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// realPaas installs one of the big addons for real, on one server with 3 GB of
// memory. It loads about 2 GB, takes minutes and works Docker hard, so it runs
// only when asked, and one at a time:
//
//	FERRYBOX_SETUP_PAAS_TESTS=1 go test -count=1 -timeout 40m -v -run RealDokploy ./plugins
//	FERRYBOX_SETUP_PAAS_TESTS=1 go test -count=1 -timeout 40m -v -run RealCoolify ./plugins
func realPaas(t *testing.T, system string) *server {
	if os.Getenv("FERRYBOX_SETUP_PAAS_TESTS") != "1" {
		t.Skip("installs Dokploy or Coolify for real: set FERRYBOX_SETUP_PAAS_TESTS=1")
	}
	needDocker(t)
	s := newServer(t, system, "--privileged", "--memory", "3g", "--cpus", "4", "-v", "/var/lib/docker", "-v", "/var/lib/containerd")
	s.trustHost("download.docker.com", "github.com", "release-assets.githubusercontent.com", "raw.githubusercontent.com", "auth.docker.io", "registry-1.docker.io",
		"production.cloudflare.docker.com")
	s.net6()
	s.sh("rm -f /.dockerenv") // Dokploy's installer does not run in a container
	s.done("docker")
	s.sh("ufw allow 22/tcp; ufw --force enable")
	return s
}

// timed runs install.sh and says how long it took.
func (s *server) timed(id string, env ...string) string {
	s.t.Helper()
	began := time.Now()
	out := s.install(id, 0, env...)
	s.t.Logf("%s in %s:\n%s", id, time.Since(began).Round(time.Second), out)
	return out
}

// outside asks for a page of the server from another container, as anybody
// could over the network, and returns the HTTP status, 000 for no answer.
func (s *server) outside(port string) string {
	return s.ask("bridge", "{{(index .NetworkSettings.Networks \"bridge\").IPAddress}}", "http://%s:"+port+"/")
}

// outside6 is outside over IPv6, after net6.
func (s *server) outside6(port string) string {
	return s.ask(s.name+"-v6", "{{(index .NetworkSettings.Networks \""+s.name+"-v6\").GlobalIPv6Address}}", "http://[%s]:"+port+"/")
}

func (s *server) ask(network, address, url string) string {
	s.t.Helper()
	ip, err := docker("inspect", "-f", address, s.name)
	if ip = strings.TrimSpace(ip); err != nil || ip == "" {
		s.t.Fatalf("no address in %s: %v %s", network, err, ip)
	}
	out, _ := docker("run", "--rm", "--pull", "never", "--network", network, "--entrypoint", "curl", needImage(s.t, s.system), "-g", "-s", "-o", "/dev/null", "-w", "%{http_code}",
		"--max-time", "5", fmt.Sprintf(url, ip))
	return strings.TrimSpace(out)
}

// net6 puts the server in a network of its own that has IPv6 too.
func (s *server) net6() {
	s.t.Helper()
	name := s.name + "-v6"
	if out, err := docker("network", "create", "--ipv6", name); err != nil {
		s.t.Fatal(err, out)
	}
	s.t.Cleanup(func() {
		docker("network", "disconnect", "-f", name, s.name)
		docker("network", "rm", name)
	})
	if out, err := docker("network", "connect", name, s.name); err != nil {
		s.t.Fatal(err, out)
	}
	s.up() // Docker gives ssh another port with it
}

// tunnel asks for a page of the server's own through ssh, as a ferrybox tunnel
// does, and returns the status and where it leads.
func (s *server) tunnel(user, key, port string) (int, string) {
	s.t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.t.Fatal(err)
	}
	here := l.Addr().String()
	l.Close()
	cmd := s.sshCmd(user, key, "-N", "-L", here+":localhost:"+port)
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	code, to := 0, ""
	c := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s.wait(60*time.Second, "the tunnel", func() bool {
		r, err := c.Get("http://" + here + "/")
		if err != nil {
			return false
		}
		r.Body.Close()
		code, to = r.StatusCode, r.Header.Get("Location")
		return true
	})
	return code, to
}

// closed checks who reaches the admin page: this server and a tunnel, not the
// network, whatever ufw says.
func (s *server) closed(user, key string, ports ...string) {
	s.t.Helper()
	for _, port := range ports {
		if v4, v6 := s.outside(port), s.outside6(port); v4 != "000" || v6 != "000" {
			s.t.Errorf("port %s answers the network: %s, IPv6 %s", port, v4, v6)
		}
	}
	// So that no answer means closed: the web server beside it does answer.
	s.wait(2*time.Minute, "port 80 from outside", func() bool { return s.outside("80") != "000" && s.outside6("80") != "000" })
	s.sh("curl -fsS -L -o /dev/null http://127.0.0.1:" + ports[0] + "/")
	if code, to := s.tunnel(user, key, ports[0]); code < 200 || code >= 400 {
		s.t.Errorf("through a tunnel: %d %s", code, to)
	} else {
		s.t.Logf("through a tunnel: %d %s", code, to)
	}
}

func TestRealDokploy(t *testing.T) {
	s := realPaas(t, "ubuntu:24.04")
	s.check("dokploy", 1)
	out := s.timed("dokploy")
	if !strings.Contains(out, "FERRYBOX_FACT admin_page=tunnel\n") || !strings.Contains(out, "FERRYBOX_FACT admin_ports=3000\n") {
		t.Errorf("no facts")
	}
	if strings.Contains(out, "SWMTKN") {
		t.Error("the swarm's token is in the log")
	}
	s.check("dokploy", 0)
	s.install("dokploy", 0)
	t.Log(s.sh("docker service ls; docker ps; ss -Hltnup; ufw status; docker service inspect dokploy -f '{{.Spec.TaskTemplate.ContainerSpec.Image}}'; free -m; df -h /var/lib/docker"))
	s.closed("root", s.key, "3000")
	if code := s.outside("80"); code == "000" {
		t.Error("port 80 does not answer the network")
	}
	// A sign-up from the tunnel's address is refused for its content, not for
	// where it comes from. (No account is made.)
	t.Log(s.sh(`curl -s -w ' %{http_code}' -H 'Origin: http://localhost:3000' -H 'Content-Type: application/json' -d '{}' http://127.0.0.1:3000/api/auth/sign-up/email`))
	s.sh("systemctl restart docker")
	s.wait(4*time.Minute, "Dokploy after Docker's restart", func() bool { _, code := s.try("curl -fsS -L -o /dev/null http://127.0.0.1:3000/"); return code == 0 })
	s.closed("root", s.key, "3000")
	s.restart()
	s.wait(4*time.Minute, "Dokploy after a restart", func() bool { _, code := s.try("curl -fsS -L -o /dev/null http://127.0.0.1:3000/"); return code == 0 })
	s.check("dokploy", 0)
	s.closed("root", s.key, "3000")
	s.check("dokploy", 1, "FB_PUBLIC=true")
	if out := s.install("dokploy", 0, "FB_PUBLIC=true"); !strings.Contains(out, "admin_page=public") || s.outside("3000") == "000" || s.outside6("3000") == "000" {
		t.Errorf("not open:\n%s", out)
	}
	s.check("coolify", 1)
	if out := s.install("coolify", 1); !strings.Contains(out, "Nothing was changed") {
		t.Errorf("Coolify beside Dokploy:\n%s", out)
	}
}

func TestRealCoolify(t *testing.T) {
	s := realPaas(t, "debian:13")
	key, pub := newKey(t)
	s.install("user", 0, "FB_NAME=deploy", "FB_PUBLIC_KEY="+pub)
	// As the sshd step leaves it.
	s.sh("printf 'PermitRootLogin no\nPasswordAuthentication no\n' > /etc/ssh/sshd_config.d/00-test.conf; systemctl restart ssh")
	env := []string{"FB_LOGIN_USER=deploy"}
	s.check("coolify", 1, env...)
	if out := s.install("coolify", 1); !strings.Contains(out, "root can't log in") {
		t.Errorf("without a user:\n%s", out)
	}
	out := s.timed("coolify", env...)
	if !strings.Contains(out, "FERRYBOX_FACT admin_page=tunnel\n") || !strings.Contains(out, "FERRYBOX_FACT admin_ports=8000,6001,6002\n") {
		t.Errorf("no facts")
	}
	for _, secret := range strings.Fields(s.sh(`sed -nE 's/^(APP_ID|APP_KEY|DB_PASSWORD|REDIS_PASSWORD|PUSHER_APP_[A-Z]+)=//p' /data/coolify/source/.env`)) {
		if strings.Contains(out, secret) {
			t.Error("a secret is in the log")
		}
	}
	s.check("coolify", 0, env...)
	s.install("coolify", 0, env...)
	s.wait(4*time.Minute, "Coolify to start its proxy over ssh as deploy", func() bool { return s.sh("docker ps -q --filter name=coolify-proxy --filter status=running") != "" })
	t.Log(s.sh("docker ps; ss -Hltnup; ufw status; cat /etc/docker/daemon.json; ls -la /data/coolify /data/coolify/source /data/coolify/ssh/keys; journalctl -u ssh --no-pager | grep Accepted | tail -n 3; free -m; df -h /var/lib/docker"))
	t.Log(s.sh(`docker exec coolify php artisan tinker --execute 'echo App\Models\Server::find(0)->user, " ", App\Models\InstanceSettings::get()->is_auto_update_enabled, PHP_EOL;'`))
	s.wait(4*time.Minute, "port 80", func() bool { return s.outside("80") != "000" })
	s.closed("deploy", key, "8000", "6001", "6002")
	// Coolify's own containers ask for its page at the server's address.
	own := func() {
		s.sh("docker run --rm --pull never --network coolify --add-host host.docker.internal:host-gateway --entrypoint curl coollabsio/coolify:4.7.13 -fsS --max-time 10 http://host.docker.internal:8000/api/health")
	}
	own()
	s.sh("systemctl restart docker")
	s.wait(4*time.Minute, "Coolify after Docker's restart", func() bool { _, code := s.try("curl -fsS http://127.0.0.1:8000/api/health"); return code == 0 })
	s.closed("deploy", key, "8000", "6001", "6002")
	s.restart()
	s.wait(4*time.Minute, "Coolify after a restart", func() bool { _, code := s.try("curl -fsS http://127.0.0.1:8000/api/health"); return code == 0 })
	s.check("coolify", 0, env...)
	s.closed("deploy", key, "8000", "6001", "6002")
	own()
}
