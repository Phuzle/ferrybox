package plugins

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

const dropin = "/etc/ssh/sshd_config.d/00-ferrybox.conf"

// guarded are the two kinds, with a state from before that is not the
// default one, which must come back exactly.
var guarded = []struct {
	name   string
	id     string
	before string // makes the state before
	open   string // passes only while the change stands
	on     func(*testing.T, func(*testing.T, *server))
}{
	{"sshd", "sshd", "printf '# mine\nPermitRootLogin yes\n' > " + dropin + "; chown 1:2 " + dropin + "; chmod 640 " + dropin + "; systemctl try-reload-or-restart ssh",
		"sshd -T | grep -qx 'permitrootlogin no'", onAll},
	{"firewall that was off", "firewall", "ufw allow 8080/tcp; ufw default allow incoming; chmod 600 /etc/ufw/user.rules; chown 0:2 /etc/default/ufw", "ufw status | grep -q '^Status: active'", onSome},
	{"firewall that was on", "firewall", "ufw default allow incoming; ufw default deny routed; ufw deny 23/tcp; ufw --force enable; chmod 600 /etc/ufw/user6.rules",
		"ufw status verbose | grep -q 'deny (incoming)'", onSome},
}

// setUp makes a server with a user to log in as.
func setUp(t *testing.T, s *server) (env []string, key string) {
	t.Helper()
	key, pub := newKey(t)
	s.install("user", 0, "FB_NAME=deploy", "FB_PUBLIC_KEY="+pub)
	return []string{s.connection(), "FB_LOGIN_USER=deploy"}, key
}

// lostNothing: root's login works, and the guard left nothing behind.
func (s *server) lostNothing(what string) {
	s.t.Helper()
	if out, err := s.ssh("root", s.key, "true"); err != nil {
		s.t.Fatalf("%s: root's login: %v %s", what, err, out)
	}
	if out := s.sh("find /etc -name '*ferrybox*' ! -path " + dropin + " ! -path '/etc/sudoers.d/*'; find /etc/systemd/system -name '*guard*'; systemctl list-units --no-legend --all 'ferrybox-*' | grep -v ' not-found \\| inactive ' || :; pgrep -af '[g]uard.sh (start|timeout|boot)' || :"); out != "" {
		s.t.Fatalf("%s left something:\n%s", what, out)
	}
}

// state is etc without the guard's own notes.
func (s *server) state() string {
	s.t.Helper()
	var keep []string
	for _, l := range strings.Split(s.etc(), "\n") {
		if !strings.Contains(l, "var/lib/ferrybox") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// TestGuardPutsBack: every way in which the word "keep" does not come.
func TestGuardPutsBack(t *testing.T) {
	for _, g := range guarded {
		t.Run(g.name, func(t *testing.T) {
			g.on(t, func(t *testing.T, s *server) {
				env, key := setUp(t, s)
				s.sh(g.before)
				before := s.state()
				back := func(what, id, why string, limit time.Duration) {
					t.Helper()
					s.waitState(id, "put_back", limit)
					// It says so first, and then removes its own unit.
					s.wait(5*time.Second, "the boot unit to be gone", func() bool {
						return s.sh("cd /etc/systemd/system && ls ferrybox-guard-boot.service multi-user.target.wants/ferrybox-guard-boot.service 2>/dev/null || :") == ""
					})
					if out, _ := s.guard("state", id); out != fmt.Sprintf("put_back id=%s kind=%s why=%s", id, g.id, why) {
						t.Fatalf("%s: %s", what, out)
					}
					s.same(g.id+", "+what+", then put back,", before, s.state())
					s.lostNothing(what)
				}
				with := func(id, secs string) []string {
					return append([]string{"FB_GUARD=" + id, "FB_GUARD_SECONDS=" + secs}, env...)
				}

				// No word, and a second start while the first waits.
				id := g.id + "-silent"
				s.install(g.id, 0, with(id, "12")...)
				s.sh(g.open)
				for _, other := range guarded {
					if out := s.install(other.id, 1, with("second", "60")...); !strings.Contains(out, "waits to be kept") {
						t.Fatalf("a second start: %s", out)
					}
				}
				if out, _ := s.guard("state", "second"); out != "none id=second" {
					t.Fatalf("a second start: %s", out)
				}
				if out, _ := s.guard("state", id); !strings.HasPrefix(out, "waiting") {
					t.Fatalf("the first one after a second start: %s", out)
				}
				back("no word", id, "time", 25*time.Second)
				if out, code := s.guard("keep", id); code != 1 || !strings.HasPrefix(out, "put_back") {
					t.Fatalf("keep after the time: %d %s", code, out)
				}

				// Asked, twice.
				id = g.id + "-asked"
				s.install(g.id, 0, with(id, "90")...)
				if out, code := s.guard("put-back", id); code != 0 || !strings.HasPrefix(out, "put_back") {
					t.Fatalf("put-back: %d %s", code, out)
				}
				if out, code := s.guard("put-back", id); code != 0 {
					t.Fatalf("a second put-back: %d %s", code, out)
				}
				back("put-back", id, "asked", time.Second)

				// The ssh session that runs it dies, and all that it started with it.
				id = g.id + "-lost"
				session := s.sshCmd("root", s.key, "env "+quote(with(id, "8"))+" sh -c 'sh /srv/plugins/"+g.id+"/install.sh; sleep 600'")
				if err := session.Start(); err != nil {
					t.Fatal(err)
				}
				s.waitState(id, "waiting", 20*time.Second)
				session.Process.Kill()
				session.Wait()
				s.sh("pkill -KILL -f '[s]leep 600' || :")
				back("a lost session", id, "time", 25*time.Second)

				// The same login still works at the end.
				if out, err := s.ssh("deploy", key, "sudo -n true"); err != nil {
					t.Fatalf("deploy's login: %v %s", err, out)
				}
			})
		})
	}
}

func quote(env []string) string {
	for i, e := range env {
		env[i] = "'" + e + "'"
	}
	return strings.Join(env, " ")
}

// TestGuardReboot: a reboot is no word; and after keep it changes nothing.
func TestGuardReboot(t *testing.T) {
	for _, g := range guarded {
		t.Run(g.name, func(t *testing.T) {
			onAll(t, func(t *testing.T, s *server) {
				env, _ := setUp(t, s)
				s.sh(g.before)
				before := s.state()
				id := g.id + "-reboot"
				s.install(g.id, 0, append([]string{"FB_GUARD=" + id}, env...)...)
				s.sh(g.open)
				if g.id == "sshd" {
					s.crash()
				} else {
					s.restart()
				}
				if out, _ := s.guard("state", id); out != fmt.Sprintf("put_back id=%s kind=%s why=reboot", id, g.id) {
					t.Fatalf("after a reboot: %s\n%s", out, s.sh("journalctl -b --no-pager | grep -i -e ferrybox -e cycle || :"))
				}
				s.same(g.id+", then a reboot,", before, s.state())
				s.lostNothing("a reboot")
				if out := s.sh("journalctl -b --no-pager | grep -i 'ordering cycle' || :"); out != "" {
					t.Fatalf("the boot unit makes a cycle: %s", out)
				}
				// Before sshd and ufw started, not after. Docker's "boots" all have
				// one id, so this one begins where the journal last started. The
				// journal can lose a line this early: a unit's end will do then.
				log := s.sh("journalctl --no-pager -o cat")
				log = log[max(strings.LastIndex(log, "Journal started"), 0):]
				first := func(what string) int {
					at := regexp.MustCompile(`(?m)^` + what).FindStringIndex(log)
					if at == nil {
						t.Fatalf("the journal has no %q:\n%s", what, log)
					}
					return at[0]
				}
				undone := first("Finished .*ferrybox: undo a change that was not kept")
				for _, unit := range []string{"(Starting|Finished) .*Uncomplicated firewall", "(Starting|Started|Listening on) .*OpenBSD Secure Shell server"} {
					if first(unit) < undone {
						t.Fatalf("%s before the undoing:\n%s", unit, log)
					}
				}
			})
		})
	}
}

// TestGuardBroken: the change fails, its processes die, or undoing fails.
func TestGuardBroken(t *testing.T) {
	onSome(t, func(t *testing.T, s *server) {
		env, _ := setUp(t, s)
		before := s.state()
		guard := "sh /srv/plugins/sshd/lib/guard.sh "
		back := func(what, id, why string) {
			t.Helper()
			if out, _ := s.guard("state", id); out != fmt.Sprintf("put_back id=%s kind=sshd why=%s", id, why) {
				t.Fatalf("%s: %s", what, out)
			}
			s.same(what, before, s.state())
			s.lostNothing(what)
		}

		// The change ends with an error halfway.
		if out, code := s.try(guard + "start bad sshd 60 sh -c 'echo PermitRootLogin no > " + dropin + "; systemctl reload ssh; exit 3'"); code != 1 || !strings.Contains(out, "was undone") {
			t.Fatalf("a change that fails: %d %s", code, out)
		}
		back("a change that fails", "bad", "failed")

		// Everything of ours is killed in the middle of the change.
		s.sh(guard + "start killed sshd 7 sh -c 'echo PermitRootLogin no > " + dropin + "; systemctl reload ssh; sleep 777' >/dev/null 2>&1 &")
		s.waitState("killed", "changing", 10*time.Second)
		s.wait(10*time.Second, "the change", func() bool { _, code := s.try("test -s " + dropin); return code == 0 })
		if out, code := s.try("timeout 2 " + guard + "keep killed"); code == 0 {
			t.Fatalf("keep in the middle of a change: %s", out)
		}
		s.sh("pkill -KILL -f '[g]uard.sh start'; pkill -KILL -x timeout; pkill -KILL -f '[s]leep 777' || :")
		s.waitState("killed", "put_back", 25*time.Second)
		back("a killed change", "killed", "time")

		// A signal to the guard's shell undoes it at once.
		s.sh(guard + "start told sshd 60 sh -c 'echo PermitRootLogin no > " + dropin + "; sleep 3' >/dev/null 2>&1 &")
		s.wait(10*time.Second, "the change", func() bool { _, code := s.try("test -s " + dropin); return code == 0 })
		s.sh("pkill -TERM -f '[g]uard.sh start'")
		s.waitState("told", "put_back", 15*time.Second)
		back("a change that was told to end", "told", "failed")

		// Undoing does not work at first: the server goes on trying.
		s.install("sshd", 0, append([]string{"FB_GUARD=stuck", "FB_GUARD_SECONDS=8"}, env...)...)
		s.sh("mount --bind " + dropin + " " + dropin) // it can't be removed now
		s.waitState("stuck", "stuck", 20*time.Second)
		if out, code := s.guard("keep", "stuck"); code != 1 {
			t.Fatalf("keep while undoing does not work: %d %s", code, out)
		}
		s.install("sshd", 1, append([]string{"FB_GUARD=other"}, env...)...)
		s.sh("umount " + dropin)
		s.waitState("stuck", "put_back", 30*time.Second)
		back("undoing at the second try", "stuck", "time")

		// Kept: put-back comes too late, and the same id works again later.
		s.install("sshd", 0, append([]string{"FB_GUARD=kept", "FB_GUARD_SECONDS=8"}, env...)...)
		for range 2 {
			if out, code := s.guard("keep", "kept"); code != 0 || out != "kept id=kept kind=sshd" {
				t.Fatalf("keep: %d %s", code, out)
			}
		}
		if out, code := s.guard("put-back", "kept"); code != 1 || !strings.HasPrefix(out, "kept") {
			t.Fatalf("put-back after keep: %d %s", code, out)
		}
		time.Sleep(10 * time.Second)
		s.check("sshd", 0, env...)
		s.sh("rm " + dropin + "; systemctl try-reload-or-restart ssh")
		s.install("sshd", 0, append([]string{"FB_GUARD=kept"}, env...)...)
		s.guard("put-back", "kept")
		back("an id used again", "kept", "asked")

		// Bad words.
		for _, args := range []string{"", "state", "state ../x", "state A", "nothing x", "start x other 60 true", "start x sshd 2 true", "start x sshd 9999 true", "start x sshd 60"} {
			if out, code := s.try(guard + args); code != 1 {
				t.Errorf("guard.sh %s: %d %s", args, code, out)
			}
		}
		s.same("bad words", before, s.state())
	})
}

// TestSshdRefuses: settings that win over ferrybox's file.
func TestSshdRefuses(t *testing.T) {
	onAll(t, func(t *testing.T, s *server) {
		env, _ := setUp(t, s)
		s.sh("cp -a /etc/ssh/sshd_config /root/sshd_config")
		for i, c := range []struct {
			name, change, says, state string
		}{
			{"a line above the include", `sed -i '1i PermitRootLogin prohibit-password' /etc/ssh/sshd_config`,
				"/etc/ssh/sshd_config:1: PermitRootLogin prohibit-password", "put_back id=r%d kind=sshd why=failed"},
			{"a Match block for the user", `printf 'Match User deploy\n  PasswordAuthentication yes\n' >> /etc/ssh/sshd_config`,
				"PasswordAuthentication yes\nNothing was changed.", "none id=r%d"},
			{"a Match block for an address", `printf 'Match Address 10.9.0.0/16\n  permitrootlogin=yes\n' > /etc/ssh/sshd_config.d/90-office.conf`,
				"/etc/ssh/sshd_config.d/90-office.conf:2: permitrootlogin=yes", "none id=r%d"},
			{"no include", `sed -i '/^Include/d' /etc/ssh/sshd_config`, "Include /etc/ssh/sshd_config.d/*.conf", "none id=r%d"},
			{"a file that comes first", `echo 'KbdInteractiveAuthentication yes' > /etc/ssh/sshd_config.d/00-a.conf`,
				"/etc/ssh/sshd_config.d/00-a.conf:1: KbdInteractiveAuthentication yes", "put_back id=r%d kind=sshd why=failed"},
			{"no keys", `echo 'PubkeyAuthentication no' > /etc/ssh/sshd_config.d/00-a.conf`, "does not let deploy log in with a key", "none id=r%d"},
		} {
			s.sh(c.change)
			before := s.state()
			id := fmt.Sprintf("r%d", i)
			if out := s.install("sshd", 1, append([]string{"FB_GUARD=" + id}, env...)...); !strings.Contains(out, c.says) {
				t.Errorf("%s: want %q:\n%s", c.name, c.says, out)
			}
			if out, _ := s.guard("state", id); out != fmt.Sprintf(c.state, i) {
				t.Errorf("%s: %s", c.name, out)
			}
			s.same(c.name, before, s.state())
			s.check("sshd", 1, env...)
			s.sh("cp -a /root/sshd_config /etc/ssh/sshd_config; rm -f /etc/ssh/sshd_config.d/00-a.conf /etc/ssh/sshd_config.d/90-office.conf")
		}
		// A file that sshd can't read is an error, not "off".
		s.sh("echo Nonsense yes > /etc/ssh/sshd_config.d/10-x.conf")
		s.check("sshd", 2, env...)
		s.check("firewall", 1) // ufw is off, which is known without sshd
		s.install("sshd", 1, append([]string{"FB_GUARD=x"}, env...)...)
	})
}
