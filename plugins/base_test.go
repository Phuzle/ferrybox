package plugins

import (
	"fmt"
	"strings"
	"testing"
)

// TestBase sets up a new server as ferrybox would, with real logins from
// outside, and runs every step twice.
func TestBase(t *testing.T) {
	onAll(t, func(t *testing.T, s *server) {
		key, pub := newKey(t)
		_, other := newKey(t)

		// user
		user := []string{"FB_NAME=deploy", "FB_PUBLIC_KEY=" + pub}
		s.done("user", user...)
		if out, err := s.ssh("deploy", key, "sudo -n id -u"); err != nil || out != "0" {
			t.Fatalf("deploy's login: %v %s", err, out)
		}
		s.install("user", 0, "FB_NAME=deploy", "FB_PUBLIC_KEY="+other)
		if got := s.sh("cat ~deploy/.ssh/authorized_keys; stat -c '%a %U' ~deploy/.ssh ~deploy/.ssh/authorized_keys"); got != pub+"\n"+other+"\n700 deploy\n600 deploy" {
			t.Fatalf("authorized_keys after a second key:\n%s", got)
		}

		conn := s.connection()
		login := "FB_LOGIN_USER=deploy"

		// firewall
		s.sh("ufw allow 8080/tcp") // a rule of the user's
		before := s.etc()
		s.check("firewall", 1, conn)
		s.same("firewall/check.sh", before, s.etc())
		s.install("firewall", 0, conn, "FB_GUARD=r1-firewall")
		if out, _ := s.guard("state", "r1-firewall"); !strings.HasPrefix(out, "waiting id=r1-firewall kind=firewall left=") {
			t.Fatalf("after the firewall: %s", out)
		}
		s.check("firewall", 1, conn) // not before it is kept
		if out, err := s.ssh("deploy", key, "sudo -n true"); err != nil {
			t.Fatalf("a login through the firewall: %v %s", err, out)
		}
		if out, code := s.guard("keep", "r1-firewall"); code != 0 || out != "kept id=r1-firewall kind=firewall" {
			t.Fatalf("keep: %d %s", code, out)
		}
		s.again("firewall", conn, "FB_GUARD=r2-firewall")
		if out, _ := s.guard("state", "r2-firewall"); out != "none id=r2-firewall" {
			t.Fatalf("a firewall that is done started a guard: %s", out)
		}
		rules := s.sh("ufw show added")
		if !strings.Contains(rules, "ufw allow 8080/tcp") || !strings.Contains(rules, "ufw allow 22/tcp") {
			t.Fatalf("ufw's rules:\n%s", rules)
		}

		// sshd
		s.sh("printf 'PasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/50-cloud-init.conf") // as many providers have it
		before = s.etc()
		s.check("sshd", 1, conn, login)
		s.same("sshd/check.sh", before, s.etc())
		s.install("sshd", 0, conn, login, "FB_GUARD=r1-sshd")
		if out, err := s.ssh("root", s.key, "true"); err == nil {
			t.Fatalf("root still logs in: %s", out)
		}
		if out, err := s.ssh("deploy", key, "sudo -n true"); err != nil {
			t.Fatalf("deploy's login: %v %s", err, out)
		}
		if out, code := s.guard("keep", "r1-sshd"); code != 0 {
			t.Fatalf("keep: %d %s", code, out)
		}
		s.again("sshd", conn, login, "FB_GUARD=r2-sshd")

		s.sh(`printf 'APT::Periodic::Update-Package-Lists "1";\nAPT::Periodic::Unattended-Upgrade "0";\n' > /etc/apt/apt.conf.d/20auto-upgrades; systemctl disable --now apt-daily-upgrade.timer`)
		s.done("auto-updates")
		s.done("hostname", "FB_HOSTNAME=web-1.example.com")
		if got := s.sh("hostname; cat /etc/hostname; getent hosts web-1 | tr -s ' '"); got != "web-1.example.com\nweb-1.example.com\n127.0.1.1 web-1.example.com web-1" {
			t.Fatalf("the name:\n%s", got)
		}
		s.done("timezone", "FB_TIMEZONE=Asia/Kolkata")
		if got := s.sh("date -d @0 +%H:%M"); got != "05:30" {
			t.Fatalf("the time zone: %s", got)
		}
		testSwap(s)

		// After a reboot it all holds.
		s.restart()
		if out, err := s.ssh("root", s.key, "true"); err == nil {
			t.Fatalf("root logs in after a reboot: %s", out)
		}
		if out, err := s.ssh("deploy", key, "sudo -n ufw status"); err != nil || !strings.HasPrefix(out, "Status: active") {
			t.Fatalf("after a reboot: %v %s", err, out)
		}
		for _, id := range []string{"r1-firewall", "r1-sshd"} {
			if out, _ := s.guard("state", id); !strings.HasPrefix(out, "kept") {
				t.Fatalf("%s after a reboot: %s", id, out)
			}
		}
	})
}

// restart is a reboot: /run is new, and systemd starts from the files.
func (s *server) restart() {
	s.t.Helper()
	if out, err := docker("restart", "-t", "20", s.name); err != nil {
		s.t.Fatalf("docker restart: %v\n%s", err, out)
	}
	s.up()
}

// crash is a reboot that nothing could prepare for.
func (s *server) crash() {
	s.t.Helper()
	if out, err := docker("kill", s.name); err != nil {
		s.t.Fatalf("docker kill: %v\n%s", err, out)
	}
	if out, err := docker("start", s.name); err != nil {
		s.t.Fatalf("docker start: %v\n%s", err, out)
	}
	s.up()
}

// testSwap has stand-ins for swapon and the look for a container: a real
// swapon would give swap to the computer that runs the tests, and a real look
// shows the swap which that computer has.
func testSwap(s *server) {
	s.t.Helper()
	s.sh(`cat > /usr/local/sbin/swapon <<'END'
#!/bin/sh
case $1 in
--show*) cat /run/swaps 2>/dev/null || : ;;
*) [ "$(stat -c %a "$1")" = 600 ] && echo "$1 256M" > /run/swaps ;;
esac
END
chmod 755 /usr/local/sbin/swapon`)
	s.install("swap", 1, "FB_SIZE=256M") // a container
	s.sh(`printf '#!/bin/sh\nexit 1\n' > /usr/local/bin/systemd-detect-virt
chmod 755 /usr/local/bin/systemd-detect-virt
printf '# no newline at the end' > /etc/fstab`)
	for _, bad := range []string{"", "2", "0G", "1G; id", "65G", "128M", "9999999G"} {
		s.install("swap", 1, "FB_SIZE="+bad)
	}
	s.done("swap", "FB_SIZE=256M")
	if got := s.sh("cat /etc/fstab; stat -c '%a %U %s' /swapfile; blkid -p -o value -s TYPE /swapfile; ls /swapfile*"); got !=
		"# no newline at the end\n/swapfile none swap sw 0 0\n600 root 268435456\nswap\n/swapfile" {
		s.t.Fatalf("the swap file:\n%s", got)
	}
	s.sh("rm /run/swaps") // as after a crash before swapon
	s.install("swap", 0, "FB_SIZE=256M")
	s.sh("rm /swapfile /usr/local/sbin/swapon /usr/local/bin/systemd-detect-virt")
}

// TestValues gives the scripts values that must not get through.
func TestValues(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		_, pub := newKey(t)
		before := s.etc()
		bad := func(id, want string, env ...string) {
			t.Helper()
			for _, script := range []string{"check.sh", "install.sh"} {
				out, code := s.try("sh /srv/plugins/"+id+"/"+script, env...)
				if script == "check.sh" && code != 2 || script == "install.sh" && code != 1 {
					t.Errorf("%s/%s with %q: exit %d\n%s", id, script, env, code, out)
				}
				if !strings.Contains(out, want) {
					t.Errorf("%s/%s with %q does not say %q:\n%s", id, script, env, want, out)
				}
			}
		}
		for _, name := range []string{"", "root", "Deploy", "-x", "a b", "a;id", "1a", "a\nb", "$(id)", strings.Repeat("a", 32)} {
			bad("user", "user", "FB_NAME="+name, "FB_PUBLIC_KEY="+pub)
		}
		for _, name := range []string{"daemon", "www-data", "nobody"} {
			bad("user", "a user of the system itself", "FB_NAME="+name, "FB_PUBLIC_KEY="+pub)
		}
		for _, key := range []string{"", "x", "-----BEGIN OPENSSH PRIVATE KEY-----", pub + "\n" + pub, `command="id" ` + pub, pub + " `id`", "ssh-dss " + strings.Fields(pub)[1]} {
			bad("user", "This is not a public key line", "FB_NAME=deploy", "FB_PUBLIC_KEY="+key)
		}
		for _, name := range []string{"", "a_b", "-a", "a.", "a b", "A", "a\nb", strings.Repeat("a", 65)} {
			bad("hostname", "The host name must be", "FB_HOSTNAME="+name)
		}
		for _, zone := range []string{"", "../../etc/passwd", "/etc/passwd", "Europe/", "a;b", "a\nb"} {
			bad("timezone", "The time zone must look like", "FB_TIMEZONE="+zone)
		}
		for _, conn := range []string{"x", "1.2.3.4 1 1.2.3.4", "1.2.3.4 1 1.2.3.4 22;id", "1.2.3.4 1 1.2.3.4 22\n"} {
			if conn[len(conn)-1] == '\n' {
				conn += "x"
			}
			bad("firewall", "FB_SSH_CONNECTION is not what", "FB_SSH_CONNECTION="+conn)
		}
		bad("sshd", "FB_LOGIN_USER is not a user name", "FB_LOGIN_USER=a b")
		bad("node-pm2", "must be 22, 24 or 26", "FB_VERSION=18")

		s.install("timezone", 1, "FB_TIMEZONE=Europe/Nowhere")
		s.install("firewall", 1)                                                                     // no guard, no connection
		s.install("firewall", 1, "FB_GUARD=x")                                                       // no connection
		s.install("firewall", 1, s.connection(), "FB_GUARD=../x")                                    // a bad id
		s.install("sshd", 1, "FB_LOGIN_USER=root", "FB_GUARD=x")                                     // root's own login
		s.install("sshd", 1, "FB_LOGIN_USER=nobody", "FB_GUARD=x")                                   // no sudo
		s.install("sshd", 1, "FB_LOGIN_USER=gone", "FB_GUARD=x")                                     // no such user
		s.install("user", 1, "FB_NAME=deploy", "FB_PUBLIC_KEY=ssh-ed25519 "+strings.Repeat("A", 68)) // no key, though it looks like one
		s.sh("rmdir /var/lib/ferrybox/guard /var/lib/ferrybox 2>/dev/null || :")
		s.same("a refused value", before, s.etc())

		// Only these systems.
		s.sh(`cp -L /etc/os-release /tmp/os; rm /etc/os-release; printf 'ID=alpine\nVERSION_ID=3.22\n' > /etc/os-release`)
		s.check("docker", 2)
		if out := s.install("docker", 2); !strings.Contains(out, "This system is not supported (alpine 3.22)") {
			t.Errorf("another system: %s", out)
		}
	})
}

// TestUserThatIsThere: what a user has stays.
func TestUserThatIsThere(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		_, pub := newKey(t)
		_, old := newKey(t)
		s.sh(`useradd -m -s /bin/bash ann && usermod -p x ann && mkdir ~ann/.ssh && printf '# mine\nfrom="10.0.0.1" ` + old + `' > ~ann/.ssh/authorized_keys && chown -R ann ~ann/.ssh`)
		was := s.sh("getent shadow ann")
		s.done("user", "FB_NAME=ann", "FB_PUBLIC_KEY="+pub)
		if got := s.sh("cat ~ann/.ssh/authorized_keys"); got != "# mine\nfrom=\"10.0.0.1\" "+old+"\n"+pub {
			t.Errorf("authorized_keys:\n%s", got)
		}
		if s.sh("getent shadow ann") != was {
			t.Error("the password changed")
		}
		// A line with limits is the user's decision.
		if out := s.install("user", 1, "FB_NAME=ann", "FB_PUBLIC_KEY="+old); !strings.Contains(out, "on a line with limits") {
			t.Errorf("a limited key: %s", out)
		}
		// A sudo rule that wins over ours: refused, and ours is gone.
		s.sh("useradd -m -s /bin/bash bob && usermod -p x bob && echo 'bob ALL=(ALL) PASSWD: ALL' > /etc/sudoers.d/zz-bob && chmod 440 /etc/sudoers.d/zz-bob")
		if out := s.install("user", 1, "FB_NAME=bob", "FB_PUBLIC_KEY="+pub); !strings.Contains(out, "still asks bob for a password") {
			t.Errorf("another sudo rule: %s", out)
		}
		if got := s.sh("ls /etc/sudoers.d"); strings.Contains(got, "ferrybox-bob") || !strings.Contains(got, "90-ferrybox-ann") {
			t.Errorf("sudoers.d: %s", got)
		}
		s.sh("groupadd web")
		if out := s.install("user", 1, "FB_NAME=web", "FB_PUBLIC_KEY="+pub); !strings.Contains(out, "a group called web") {
			t.Errorf("a group of that name: %s", out)
		}
		// authorized_keys that leads elsewhere is written as the user, not as root.
		s.sh("useradd -m -s /bin/bash eve && mkdir ~eve/.ssh && ln -s /etc/eve ~eve/.ssh/authorized_keys && chown -hR eve ~eve/.ssh")
		s.install("user", 2, "FB_NAME=eve", "FB_PUBLIC_KEY="+pub)
		s.sh("[ ! -e /etc/eve ]")
	})
}

// TestFirewallRefuses: another firewall, or rules that are in the way.
func TestFirewallRefuses(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		conn := s.connection()
		n := 0
		refused := func(want string) {
			t.Helper()
			n++
			before := s.etc()
			id := fmt.Sprintf("r%d", n)
			if out := s.install("firewall", 1, conn, "FB_GUARD="+id); !strings.Contains(out, want) {
				t.Errorf("want %q:\n%s", want, out)
			}
			s.same("a refused firewall", before, s.etc())
			if out, _ := s.guard("state", id); out != "none id="+id {
				t.Errorf("state: %s", out)
			}
		}
		s.sh("iptables -A INPUT -p tcp --dport 23 -j DROP")
		refused("already has a firewall: rules made with iptables")
		s.sh("iptables -F INPUT; printf '[Service]\nType=oneshot\nRemainAfterExit=yes\nExecStart=true\n' > /run/systemd/system/firewalld.service; systemctl daemon-reload; systemctl start firewalld")
		refused("already has a firewall: firewalld")
		s.sh("systemctl stop firewalld; rm /run/systemd/system/firewalld.service; systemctl daemon-reload; ufw deny 22/tcp")
		refused(`closes SSH's port 22: "ufw deny 22/tcp"`)
		s.sh("ufw delete deny 22/tcp; ufw limit 22/tcp")

		// sshd on two ports, one of them only in its settings' files.
		s.sh("printf 'Port 22\nPort 2222\n' > /etc/ssh/sshd_config.d/10-ports.conf")
		out := s.install("firewall", 0, conn, "FB_GUARD=ports")
		if !strings.Contains(out, `keeping "ufw limit 22/tcp"`) || !strings.Contains(out, "SSH's port 2222: allowed") {
			t.Errorf("two ports:\n%s", out)
		}
		s.guard("put-back", "ports")
	})
}
