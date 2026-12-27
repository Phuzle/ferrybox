package plugins

import (
	"strings"
	"testing"
	"time"
)

// These run Dokploy's and Coolify's scripts with stand-ins for docker, for what
// curl loads and for Dokploy's installer. ssh, sshd, systemd, ufw and iptables
// are real. The real installations are in paas_real_test.go.

// standIns puts them on the server. What is in /run/fake says how they behave.
const standIns = `mkdir -p /run/fake /usr/local/bin
cat > /run/fake/page <<'END'
APP_ID=
APP_NAME=Coolify
APP_KEY=
DB_USERNAME=coolify
DB_PASSWORD=
REDIS_PASSWORD=
PUSHER_APP_ID=
PUSHER_APP_KEY=
PUSHER_APP_SECRET=
END
cat > /run/fake/installer <<'END'
[ "$ADVERTISE_ADDR" ] && [ "${DOKPLOY_VERSION%@sha256:*}" = v0.32.0 ] || exit 3
iptables -t raw -nL PREROUTING | grep -q FB-CLOSED-dokploy || touch /run/fake/was-open
echo "    docker swarm join --token SWMTKN-1-0abc-1def 192.0.2.1:2377"
echo "overall progress: 0 out of 1 tasks"
echo "Please go to http://192.0.2.1:3000"
[ ! -e /run/fake/broken ] || exit 1
touch /run/fake/dokploy
END
cat > /usr/local/bin/docker <<'END'
#!/bin/sh
f=/run/fake
echo "$*" >> $f/calls
case "$*" in
"info --format {{.Swarm.LocalNodeState}}") cat $f/swarm 2>/dev/null || echo inactive ;;
info) [ ! -e $f/down ] ;;
"volume ls -q") cat $f/volumes 2>/dev/null || : ;;
"ps -aq") cat $f/containers 2>/dev/null || : ;;
"ps -q --filter label=com.docker.swarm.service.name=dokploy"*) [ ! -e $f/dokploy ] || echo 1 ;;
"inspect -f {{.State.Running}} coolify") [ -e $f/coolify ] && echo true ;;
"inspect -f {{.State.Running}} dokploy-traefik") echo true ;;
"network inspect bridge"*) # another one after Docker's restart, as the real one may have
	if grep -q default-address-pools /etc/docker/daemon.json 2>/dev/null; then echo 127.0.0.2; else cat $f/bridge 2>/dev/null || echo 127.0.0.1; fi ;;
"network inspect coolify -f"*) echo 10.0.1.0/24 ;;
"volume inspect"*) [ -e $f/volume ] ;;
compose*" up "*) [ ! -e $f/broken ] && touch $f/coolify ;;
esac
END
cat > /usr/local/bin/curl <<'END'
#!/bin/sh
for a; do last=$a; done
case $last in
http:*) [ -e /run/fake/dokploy ] || [ -e /run/fake/coolify ] ; exit ;;
esac
while [ "$1" != -o ]; do shift; done
case $last in */install.sh) cp /run/fake/installer "$2" ;; *) cp /run/fake/page "$2" ;; esac
END
printf '#!/bin/sh\necho installed\n' > /usr/local/bin/dpkg-query
cat > /usr/local/bin/jq <<'END'
#!/usr/bin/python3
import json, sys
a = sys.argv[1:]
if a[1].startswith("type"):
    sys.exit(not isinstance(json.load(open(a[2])), dict))
if a[0] == "-e":
    sys.exit(json.load(open(a[4])) != json.load(open(a[7])))
d = json.load(open(a[4]))
out = {} if "log-driver" in d or "log-opts" in d else {"log-driver": "json-file", "log-opts": {}}
print(json.dumps({**out, **json.loads(a[2]), **d}))
END
chmod 755 /usr/local/bin/*
printf '[Service]\nExecStart=sleep infinity\n[Install]\nWantedBy=multi-user.target\n' > /etc/systemd/system/docker.service
systemctl daemon-reload
systemctl start docker`

// knowsStandIns gives the scripts the stand-ins' checksums, and room on any
// computer that runs the tests.
const knowsStandIns = `cd /srv/plugins
sed -i -E "s/^installer_sha256=.*/installer_sha256=$(sha256sum < /run/fake/installer | cut -d' ' -f1)/" dokploy/install.sh
sed -i -E "s/ [0-9a-f]{64} / $(sha256sum < /run/fake/page | cut -d' ' -f1) /" coolify/install.sh
sed -i -E 's/^(\tfit [A-Z][a-z]+) [0-9]+ [0-9]+ /\1 1 1 /' dokploy/install.sh coolify/install.sh`

func TestPaasRefuses(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		s.sh(standIns)
		s.sh(knowsStandIns)
		refuses := func(id, prepare, want, after string, env ...string) {
			t.Helper()
			if prepare != "" {
				s.sh(prepare)
			}
			before := s.etc()
			s.check(id, 1, env...)
			if out := s.install(id, 1, env...); !strings.Contains(out, want) {
				t.Errorf("%s, %s: no %q in\n%s", id, prepare, want, out)
			}
			s.same(id+" that refuses", before, s.etc())
			if after != "" {
				s.sh(after)
			}
		}
		listen := func(at, port string) string {
			return "python3 -m http.server --bind " + at + " " + port + " >/dev/null 2>&1 & echo $! > /run/fake/pid; for i in $(seq 50); do ss -Hltn | grep -q ':" + port + " ' && break; sleep 0.1; done"
		}
		const stop = "kill $(cat /run/fake/pid); sleep 0.3"
		for id, port := range map[string]string{"dokploy": "3000", "coolify": "6001"} {
			refuses(id, listen("0.0.0.0", "80"), "Port 80 is taken by: python3", stop)
			refuses(id, listen("127.0.0.1", port), "Port "+port+" is taken by: python3", stop)
			refuses(id, "touch /run/fake/down", "Docker does not run here", "rm /run/fake/down")
			refuses(id, "echo 0123abc > /run/fake/containers", "Docker has containers here already", "rm /run/fake/containers")
			refuses(id, "echo data > /run/fake/volumes", "Docker has volumes here already", "rm /run/fake/volumes")
			refuses(id, "echo active > /run/fake/swarm", "part of a swarm", "rm /run/fake/swarm")
			refuses(id, "touch /run/fake/volume", "ferrybox does not touch it", "rm /run/fake/volume")
			fit := "sed -i -E 's/^(.fit [A-Z][a-z]+) [0-9]+ [0-9]+ /\\1 "
			refuses(id, fit+"99999999 1 /' /srv/plugins/"+id+"/install.sh", "needs 2 GB of memory", "")
			refuses(id, fit+"1 99999999 /' /srv/plugins/"+id+"/install.sh", "GB of free disk", fit+"1 1 /' /srv/plugins/"+id+"/install.sh")
		}
		refuses("dokploy", "mkdir /etc/dokploy; touch /etc/dokploy/x", "There is a Dokploy here already", "rm -r /etc/dokploy")
		refuses("coolify", "mkdir -p /data/coolify/source", "There is a Coolify here already", "rm -r /data")
		refuses("coolify", "mkdir -p /etc/docker; echo '{nope' > /etc/docker/daemon.json", "is not JSON that ferrybox can read", "grep -qx '{nope' /etc/docker/daemon.json && rm /etc/docker/daemon.json")
		s.check("dokploy", 2, "FB_PUBLIC=yes")
		s.check("coolify", 2, "FB_AUTO_UPDATE=yes")
		// Another file than the one that ferrybox knows never runs.
		s.sh("echo '# changed' >> /run/fake/installer")
		refuses("dokploy", "", "is not the file that ferrybox knows", "[ ! -e /run/fake/dokploy ]")
		// root's login is off, and there is nobody else.
		s.sh("printf 'PermitRootLogin no\n' > /etc/ssh/sshd_config.d/00-test.conf; systemctl restart ssh")
		refuses("coolify", "", "root can't log in over ssh here", "")
		refuses("coolify", "echo 192.0.2.9 > /run/fake/bridge", "is not this server", "rm /run/fake/bridge")
		refuses("coolify", "useradd -m -s /bin/bash ana", "ana can't use sudo without a password", "", "FB_LOGIN_USER=ana")
	})
}

func TestDokploySteps(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		s.sh(standIns)
		s.sh(knowsStandIns)
		s.sh("ufw allow 22/tcp; ufw --force enable; touch /run/fake/broken")
		if out := s.install("dokploy", 1); !strings.Contains(out, "ended with an error") || !strings.Contains(out, "--token (not shown) 192") ||
			strings.Contains(out, "SWMTKN") || strings.Contains(out, "overall progress") || strings.Contains(out, "Please go to") {
			t.Errorf("a broken installer:\n%s", out)
		}
		if out := s.check("dokploy", 1); !strings.Contains(out, "does not run") {
			t.Errorf("after a broken installer: %s", out)
		}
		// Running, but the installation did not come to its end.
		s.sh("rm /run/fake/broken; touch /run/fake/dokploy")
		if out := s.check("dokploy", 1); !strings.Contains(out, "not finished") {
			t.Errorf("not finished: %s", out)
		}
		s.sh("rm /run/fake/dokploy")
		out := s.install("dokploy", 0)
		if !strings.Contains(out, "Taking away what an earlier try left") || !strings.HasSuffix(out, "FERRYBOX_FACT admin_page=tunnel\nFERRYBOX_FACT admin_ports=3000\n") {
			t.Errorf("the second try:\n%s", out)
		}
		s.sh("[ ! -e /run/fake/was-open ] && [ ! -e /var/lib/ferrybox/dokploy.begun ]")
		if rules := s.sh("ufw show added"); !strings.Contains(rules, "ufw allow 443/udp") || strings.Contains(rules, "3000") {
			t.Errorf("ufw: %s", rules)
		}
		s.again("dokploy")
		s.check("dokploy", 1, "FB_PUBLIC=true")
		if out := s.install("dokploy", 0, "FB_PUBLIC=true"); !strings.Contains(out, "FERRYBOX_FACT admin_page=public\n") {
			t.Errorf("public:\n%s", out)
		}
		s.again("dokploy", "FB_PUBLIC=true")
		s.sh("ufw show added | grep -q 'allow 3000/tcp' && ! iptables -t raw -S | grep -q FB-CLOSED")
	})
}

func TestCoolifySteps(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		s.sh(standIns)
		s.sh(knowsStandIns)
		_, pub := newKey(t)
		s.install("user", 0, "FB_NAME=deploy", "FB_PUBLIC_KEY="+pub)
		s.sh("printf 'PermitRootLogin no\nPasswordAuthentication no\n' > /etc/ssh/sshd_config.d/00-test.conf; systemctl restart ssh")
		sshd := s.sh("sshd -T | sort; cat /root/.ssh/authorized_keys")
		env := []string{"FB_LOGIN_USER=deploy", "FB_AUTO_UPDATE=false"}
		s.sh("ufw allow 22/tcp; ufw --force enable; touch /run/fake/broken")
		out := s.install("coolify", 1, env...)
		if !strings.Contains(out, "could not be started") {
			t.Errorf("a compose that fails:\n%s", out)
		}
		s.check("coolify", 1, env...)
		first := s.sh("cat /data/coolify/source/.env /home/deploy/.ssh/authorized_keys; ls /data/coolify/ssh/keys")
		s.sh("rm /run/fake/broken")
		out += s.install("coolify", 0, env...)
		if !strings.Contains(out, "logs in to this server as deploy") || !strings.Contains(out, "FERRYBOX_FACT admin_page=tunnel\nFERRYBOX_FACT admin_ports=8000,6001,6002\n") {
			t.Errorf("the second try:\n%s", out)
		}
		if second := s.sh("cat /data/coolify/source/.env /home/deploy/.ssh/authorized_keys; ls /data/coolify/ssh/keys"); second != first {
			t.Error("a second try makes other secrets or another key")
		}
		if now := s.sh("sshd -T | sort; cat /root/.ssh/authorized_keys"); now != sshd {
			t.Error("sshd or root's keys changed")
		}
		secrets := strings.Fields(s.sh(`sed -nE 's/^(APP_ID|APP_KEY|DB_PASSWORD|REDIS_PASSWORD|PUSHER_APP_[A-Z]+)=//p' /data/coolify/source/.env`))
		if len(secrets) != 7 {
			t.Errorf("%d secrets", len(secrets))
		}
		for _, secret := range append(secrets, "PRIVATE KEY") {
			if len(secret) < 11 || strings.Contains(out, secret) || strings.Contains(s.sh("cat /run/fake/calls"), secret) {
				t.Error("a secret is missing, in the log or in a command")
			}
		}
		s.sh(`cd /data/coolify && [ "$(stat -c '%a %u' source/.env ssh/keys/id.deploy@host.docker.internal . | sort -u | tr '\n' ' ')" = '600 9999 700 9999 ' ] &&
			grep -qx AUTOUPDATE=false source/.env && [ "$(grep -c '^APP_ID=' source/.env)" = 1 ] && grep -q json-file /etc/docker/daemon.json`)
		// Its own network reaches its page past ufw, and nobody else.
		if rules := s.sh("ufw status | grep 8000"); strings.Contains(rules, "Anywhere") || !strings.Contains(rules, "10.0.1.0/24") || strings.Count(rules, "\n") != 0 {
			t.Errorf("ufw: %s", rules)
		}
		s.again("coolify", env...)
	})
}

// TestCoolifyAsRoot: as a provider's server is, without the ssh step.
func TestCoolifyAsRoot(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		s.sh(standIns)
		s.sh(knowsStandIns)
		s.sh(`printf '{"dns": ["192.0.2.53"]}' > /etc/docker.json; mkdir -p /etc/docker; mv /etc/docker.json /etc/docker/daemon.json; printf 'Port 22\nPort 2222\n' > /etc/ssh/sshd_config.d/00-test.conf; printf x >> /root/.ssh/authorized_keys; systemctl restart ssh`)
		keys := s.sh("cat /root/.ssh/authorized_keys")
		out := s.install("coolify", 0, "FB_LOGIN_USER=deploy")
		if !strings.Contains(out, "as root, with a key of its own") || strings.Contains(out, "Set the port") {
			t.Errorf("as root:\n%s", out)
		}
		if now := s.sh("cat /root/.ssh/authorized_keys"); !strings.HasPrefix(now, keys+"\nssh-ed25519 ") || !strings.HasSuffix(now, " coolify") {
			t.Errorf("root's keys:\n%s", now)
		}
		// The user's own settings stay, and there is a copy of the file.
		s.sh(`grep -q '192.0.2.53' /etc/docker/daemon.json && grep -q log-driver /etc/docker/daemon.json && [ "$(cat /etc/docker/daemon.json.ferrybox-*)" = '{"dns": ["192.0.2.53"]}' ] &&
			! grep -q AUTOUPDATE /data/coolify/source/.env`)
	})
}

// TestClosedPorts: what the unit closes is closed for the network, whatever ufw
// lets in, and for nobody else, also after a restart.
func TestClosedPorts(t *testing.T) {
	onAll(t, func(t *testing.T, s *server) {
		s.net6()
		serve := func() {
			s.sh(`cd /tmp && for p in 3000 3001; do setsid python3 -m http.server --bind :: $p >/dev/null 2>&1 </dev/null & done
				for i in $(seq 100); do [ "$(ss -Hltn | grep -cE ':300[01] ')" = 2 ] && break; sleep 0.1; done`)
		}
		reach := func(want3000 string) {
			t.Helper()
			for _, from := range []func(string) string{s.outside, s.outside6} {
				s.wait(20*time.Second, "port 3001 from outside", func() bool { return from("3001") == "200" })
				if got := from("3000"); got != want3000 {
					t.Errorf("from outside: 3000 %s, want %s", got, want3000)
				}
			}
			s.sh("for a in 127.0.0.1 '[::1]'; do curl -gfsS -o /dev/null --max-time 5 http://$a:3000/; done")
		}
		s.sh("ufw allow 22/tcp; ufw allow 3000:3001/tcp; ufw --force enable")
		serve()
		reach("200")
		const run = "cd /srv/plugins/dokploy && here=. && . ./lib/common.sh && . ./values.sh && . ./lib/paas.sh && "
		s.sh(run + "close_ports 3000 && close_ports 3000")
		reach("000")
		if n := s.sh("iptables -t raw -S PREROUTING | grep -c FB-CLOSED; ip6tables -t raw -S PREROUTING | grep -c FB-CLOSED"); n != "1\n1" {
			t.Errorf("rules: %s", n)
		}
		s.restart()
		serve()
		reach("000")
		// Never a port of sshd's.
		if out, code := s.try(run + "close_ports 3000,22"); code != 1 || !strings.Contains(out, "sshd uses port 22") {
			t.Errorf("sshd's port: %d %s", code, out)
		}
		s.sh("printf 'Port 22\nPort 6001\n' > /etc/ssh/sshd_config.d/00-test.conf")
		if out, code := s.try(run + "close_ports 8000,6001"); code != 1 || !strings.Contains(out, "sshd uses port 6001") {
			t.Errorf("sshd's port to be: %d %s", code, out)
		}
		reach("000")
		// A rule that can't be set: nothing starts.
		s.sh("mv /usr/sbin/ip6tables /usr/sbin/ip6tables.off; ln -s /bin/false /usr/sbin/ip6tables")
		if out, code := s.try(run + "close_ports 3000"); code != 1 || !strings.Contains(out, "so dokploy was not started") {
			t.Errorf("no rule: %d %s", code, out)
		}
		s.sh("mv -f /usr/sbin/ip6tables.off /usr/sbin/ip6tables; " + run + "close_ports 3000")
		reach("000")
		s.sh("systemctl disable --now ferrybox-closed-dokploy.service && ! iptables -t raw -S | grep -q FB-CLOSED")
		reach("200")
		s.sh(run + "ports_closed && exit 1 || exit 0")
	})
}
