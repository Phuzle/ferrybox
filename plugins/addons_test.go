package plugins

import (
	"crypto/tls"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// These install packages from the internet: the system's own mirrors, and the
// repositories the addons trust. They take minutes, so they run only when asked:
//
//	FERRYBOX_SETUP_ONLINE_TESTS=1 go test -count=1 -timeout 40m -run Online ./plugins
func online(t *testing.T, more []string, test func(t *testing.T, s *server)) {
	if os.Getenv("FERRYBOX_SETUP_ONLINE_TESTS") != "1" {
		t.Skip("installs from the internet: set FERRYBOX_SETUP_ONLINE_TESTS=1")
	}
	needDocker(t)
	t.Parallel()
	for _, system := range systems {
		t.Run(strings.ReplaceAll(system, ":", "-"), func(t *testing.T) {
			t.Parallel()
			s := newServer(t, system, more...)
			s.trustHost("download.docker.com", "dl.cloudsmith.io", "deb.nodesource.com", "registry.npmjs.org")
			test(t, s)
		})
	}
}

// trustHost gives the server the root certificates that this computer itself
// trusts for the addons' addresses. On a network that inspects TLS (a company
// proxy), these are the company's, which a container does not know; elsewhere
// they are ones it has already. The checks in the scripts stay as they are.
func (s *server) trustHost(hosts ...string) {
	s.t.Helper()
	var roots strings.Builder
	for _, host := range hosts {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", host+":443", nil)
		if err != nil {
			s.t.Fatalf("this computer does not trust %s: %v", host, err)
		}
		chain := conn.ConnectionState().VerifiedChains[0]
		conn.Close()
		ca := chain[len(chain)-1]
		if !strings.Contains(roots.String(), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}))) {
			pem.Encode(&roots, &pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})
		}
	}
	if out, err := dockerIn([]byte(roots.String()), "exec", "-i", s.name, "sh", "-c",
		"cd /usr/local/share/ca-certificates && csplit -s -z -f host- -b %02d.crt - '/BEGIN CERTIFICATE/' '{*}' && update-ca-certificates"); err != nil {
		s.t.Fatalf("the root certificates: %v\n%s", err, out)
	}
	// Node.js brings its own list.
	s.sh("printf 'cafile=/etc/ssl/certs/ca-certificates.crt\n' > /root/.npmrc")
}

func TestOnlineUpdates(t *testing.T) {
	online(t, nil, func(t *testing.T, s *server) {
		out := s.install("updates", 0)
		s.check("updates", 0)
		if out = s.install("updates", 0); !strings.Contains(out, "Everything is up to date.") {
			t.Errorf("a second run:\n%s", out)
		}
		s.sh("touch -d '2 days ago' /var/lib/ferrybox/updated")
		s.check("updates", 1)
		// A repository that can't be read is an error, not "no updates".
		s.sh("echo 'deb [trusted=yes] http://127.0.0.1:9/debian none main' > /etc/apt/sources.list.d/broken.list")
		if out := s.install("updates", 1); !strings.Contains(out, "could not be updated") {
			t.Errorf("a broken repository:\n%s", out)
		}
	})
}

// TestOnlineBasePackages: a system without the packages of the base setup.
func TestOnlineBasePackages(t *testing.T) {
	online(t, nil, func(t *testing.T, s *server) {
		s.sh("apt-get purge -y ufw unattended-upgrades sudo tzdata", "SUDO_FORCE_REMOVE=yes", "DEBIAN_FRONTEND=noninteractive")
		_, pub := newKey(t)
		s.install("user", 0, "FB_NAME=deploy", "FB_PUBLIC_KEY="+pub)
		s.check("user", 0, "FB_NAME=deploy", "FB_PUBLIC_KEY="+pub)
		s.install("timezone", 0, "FB_TIMEZONE=Europe/Berlin")
		s.done("auto-updates")
		// apt's lock is taken by someone else at first, as on a new server.
		s.sh(`python3 -c 'import fcntl,time; f=open("/var/lib/apt/lists/lock","w"); fcntl.lockf(f, fcntl.LOCK_EX); g=open("/var/lib/dpkg/lock-frontend","w"); fcntl.lockf(g, fcntl.LOCK_EX); time.sleep(8)' >/dev/null 2>&1 & sleep 1`)
		if out := s.install("firewall", 0, s.connection(), "FB_GUARD=x"); !strings.Contains(out, "Waiting for another program that uses apt") {
			t.Errorf("a lock that is taken:\n%s", out)
		}
		s.guard("keep", "x")
		s.check("firewall", 0)
	})
}

func TestOnlineDocker(t *testing.T) {
	online(t, []string{"--privileged", "-v", "/var/lib/docker", "-v", "/var/lib/containerd"}, func(t *testing.T, s *server) {
		s.done("docker")
		s.sh("docker info && docker compose version && docker buildx version")
	})
}

func TestOnlineCaddy(t *testing.T) {
	online(t, nil, func(t *testing.T, s *server) {
		s.sh("ufw allow 22/tcp; ufw --force enable")
		s.done("caddy")
		if out := s.sh("curl -fsS http://127.0.0.1/ | head -c 300; ufw show added"); !strings.Contains(out, "Caddy") || !strings.Contains(out, "ufw allow 443/udp") {
			t.Errorf("Caddy's page and ufw:\n%s", out)
		}
	})
}

var loginLink = regexp.MustCompile(`(?m)^FERRYBOX_FACT login_url=https://login\.tailscale\.com/\S+$`)

func TestOnlineTailscale(t *testing.T) {
	if os.Getenv("FERRYBOX_SETUP_ONLINE_TESTS") == "1" {
		// A network may forbid Tailscale (company filters do): that is not
		// for a test to get around.
		r, err := http.Get("https://pkgs.tailscale.com/stable/")
		if err != nil {
			t.Skipf("pkgs.tailscale.com can't be reached: %v", err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Skipf("this network does not let pkgs.tailscale.com through (%s): the installation was not tested", r.Status)
		}
	}
	online(t, []string{"--device", "/dev/net/tun"}, func(t *testing.T, s *server) {
		s.trustHost("pkgs.tailscale.com", "login.tailscale.com")
		s.check("tailscale", 1)
		for range 2 {
			if out := s.install("tailscale", 0); !loginLink.MatchString(out) {
				t.Errorf("no link:\n%s", out)
			}
			s.check("tailscale", 0)
		}
	})
}

// TestTailscaleLink: what install.sh does once the package is there, with a
// stand-in for tailscale that behaves like the real one before a sign-in.
func TestTailscaleLink(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		s.sh(`cat > /usr/local/bin/tailscale <<'END'
#!/bin/sh
case $1 in
ip) [ -e /run/signed-in ] && echo 100.64.0.1 ;;
up)
	[ ! -e /run/no-link ] || exit 1
	printf '\nTo authenticate, visit:\n\n\thttps://login.tailscale.com/a/0123456789abc\n\n' >&2
	exec sleep 600 ;;
esac
END
chmod 755 /usr/local/bin/tailscale
printf '[Service]\nExecStart=sleep infinity\n[Install]\nWantedBy=multi-user.target\n' > /etc/systemd/system/tailscaled.service
systemctl daemon-reload`)
		s.check("tailscale", 1)
		out := s.install("tailscale", 0)
		if !strings.HasSuffix(out, "\nFERRYBOX_FACT login_url=https://login.tailscale.com/a/0123456789abc\n") {
			t.Errorf("no link at the end:\n%s", out)
		}
		s.sh("! pgrep -f '[s]leep 600'")
		if out := s.check("tailscale", 0); !strings.Contains(out, "not signed in") {
			t.Errorf("before the sign-in: %s", out)
		}
		s.sh("touch /run/signed-in")
		if out := s.check("tailscale", 0) + s.install("tailscale", 0); strings.Contains(out, "login_url") || !strings.Contains(out, "is signed in") {
			t.Errorf("after the sign-in: %s", out)
		}
		s.sh("rm /run/signed-in; touch /run/no-link")
		if out := s.install("tailscale", 0); !strings.Contains(out, "gave no link") {
			t.Errorf("no link: %s", out)
		}
	})
}

func TestOnlineNodePM2(t *testing.T) {
	online(t, nil, func(t *testing.T, s *server) {
		_, pub := newKey(t)
		s.install("user", 0, "FB_NAME=deploy", "FB_PUBLIC_KEY="+pub)
		env := []string{"FB_VERSION=24", "FB_LOGIN_USER=deploy"}
		s.done("node-pm2", env...)
		s.sh(`echo 'setInterval(() => {}, 1000)' > /srv/app.js; runuser -l deploy -c 'pm2 start /srv/app.js && pm2 save'`)
		s.restart()
		s.wait(30*time.Second, "pm2 to start the app after a reboot", func() bool {
			_, code := s.try("runuser -l deploy -c 'pm2 pid app' | grep -Eq '^[1-9]'")
			return code == 0
		})
		if out := s.install("node-pm2", 1, "FB_VERSION=22"); !strings.Contains(out, "Node.js 24 is installed already") {
			t.Errorf("another version:\n%s", out)
		}
	})
}

// TestOnlineWrongKey: a repository whose key is another one adds nothing.
func TestOnlineWrongKey(t *testing.T) {
	online(t, nil, func(t *testing.T, s *server) {
		s.sh("sed -i 's/65760C51EDEA2017CEA2CA15155B6D79CA56EA34/0000000000000000000000000000000000000000/' /srv/plugins/caddy/install.sh")
		before := s.etc()
		if out := s.install("caddy", 1); !strings.Contains(out, "is not the one ferrybox knows") {
			t.Errorf("a wrong key:\n%s", out)
		}
		s.same("a wrong key", before, s.etc())
	})
}
