package serversetup

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseListening(t *testing.T) {
	first := []string{"udp 443 caddy", "tcp 443 caddy", "tcp 80 ng\x1b[31minx\u202e  x", "tcp 80 other", "tcp 22 sshd", "udp 40000 dig", "udp 51820", "udp 51820 ",
		"tcp 0 x", "tcp 65536 x", "tcp -1 x", "tcp 8x x", "sctp 9 x", "tcp", "", "tcp  81", "udp 5000 " + strings.Repeat("A", 500)}
	second := []string{"udp 443 caddy", "udp 51820", "udp 5000 x"}
	var got []string
	for _, l := range parseListening(first, second) {
		got = append(got, l.String())
	}
	want := []string{"22 (sshd)", "80 (nginx x)", "443 (caddy)", "443/udp (caddy)", "5000/udp (" + strings.Repeat("A", 37) + "...)", "51820/udp"}
	if !slices.Equal(got, want) {
		t.Errorf("%q\nwant %q", got, want)
	}
	var many []string
	for i := range 1000 {
		many = append(many, fmt.Sprintf("tcp %d x", 1000+i))
	}
	if n := len(parseListening(many, nil)); n != maxListening {
		t.Errorf("%d ports", n)
	}
	if parseListening(nil, nil) == nil {
		t.Error("null in the JSON")
	}
}

func TestUFWAllows(t *testing.T) {
	const all = " 0.0.0.0/0 any 0.0.0.0/0 "
	for _, c := range []struct {
		rules string // with ";" between them
		port  string
		want  bool
	}{
		{"allow tcp 80" + all + "in", "tcp 80", true},
		{"allow tcp 80" + all + "in", "udp 80", false},
		{"allow any 80" + all + "in", "udp 80", true},
		{"limit tcp 80" + all + "in comment=6869", "tcp 80", true},
		{"allow_log tcp 80" + all + "in", "tcp 80", true},
		{"allow tcp 80,443" + all + "Nginx%20Full - in", "tcp 443", true},
		{"allow udp 6000:6010,7000" + all + "in", "udp 6005", true},
		{"allow udp 6000:6010,7000" + all + "in", "udp 6011", false},
		{"allow any any" + all + "in", "tcp 1", true},
		{"allow tcp 80 0.0.0.0/0 any 10.0.0.1 in", "tcp 80", false}, // only from one address
		{"allow tcp 80 10.0.0.2 any 0.0.0.0/0 in", "tcp 80", false},
		{"allow tcp 80 0.0.0.0/0 1024 0.0.0.0/0 in", "tcp 80", false},
		{"allow tcp 80" + all + "in_eth0", "tcp 80", false},
		{"allow tcp 80" + all + "out", "tcp 80", false},
		{"deny tcp 80" + all + "in", "tcp 80", false},
		{"deny any 80" + all + "in;allow tcp 80" + all + "in", "tcp 80", false},
		{"allow tcp 80" + all + "in;deny any 80" + all + "in", "tcp 80", true},
		{"allow tcp 99999999999" + all + "in", "tcp 80", false},
		{"allow tcp 0:x" + all + "in", "tcp 80", false},
		{"allow tcp :90" + all + "in", "tcp 80", false},
		{"evil tcp 80" + all + "in", "tcp 80", false},
		{"allow", "tcp 80", false},
		{"", "tcp 80", false},
	} {
		l := parseListening([]string{c.port}, []string{c.port})[0]
		if got := ufwAllows(strings.Split(c.rules, ";"), l); got != c.want {
			t.Errorf("%q, %s: %t", c.rules, c.port, got)
		}
	}
}

func TestLookListening(t *testing.T) {
	s := &session{user: "root", how: "root", conn: "192.0.2.7 50000 192.0.2.1 22"}
	out := "firewall=ufw\nufw=yes\nufw_policy=DROP\nlisten=yes\nlisten1=tcp 80 nginx\nlisten1=udp 53 firewall=none\nlisten2=udp 53 x\n" +
		"ufw_rule=allow tcp 80 0.0.0.0/0 any 0.0.0.0/0 in\nfirewall=none\n"
	l := parseLook(out, s, time.Now())
	if len(l.Listening) != 2 || !l.kept.Listened || !l.kept.UFW || !l.kept.Closing || !slices.Equal(l.kept.Allowed, []string{"80/tcp"}) || l.Firewall != "ufw" {
		t.Errorf("%+v", l)
	}
	if l = parseLook("listen1=tcp 80 nginx\n", s, time.Now()); l.kept.Listened || l.kept.Closing {
		t.Errorf("%+v", l)
	}
}

// The plan says which services the firewall cuts off, and only those.
func TestPlanWarnsClosed(t *testing.T) {
	e, w := setup(t)
	const closes = "The firewall closes"
	warnings := func(change func(*Look), steps ...string) string {
		t.Helper()
		l := w.look
		l.Steps = map[string]string{}
		l.Listening = []Listener{{22, "tcp", "sshd"}, {68, "udp", "systemd-network"}, {80, "tcp", "nginx"}, {443, "tcp", "nginx"}, {443, "udp", "nginx"}, {2200, "tcp", "sshd"}, {8080, "tcp", "docker-proxy"}}
		if change != nil {
			change(&l)
		}
		e.looked("vps", l)
		p := e.plan(req(steps...))
		if len(p.Problems) != 0 {
			t.Fatalf("problems: %q", p.Problems)
		}
		return strings.Join(p.Warnings, "\n")
	}
	got := warnings(nil, pluginFirewall)
	for _, want := range []string{
		`The firewall closes these ports, which have a service now: 80 (nginx), 443 (nginx), 443/udp (nginx). To keep one open, run "ufw allow 80/tcp" on the server first`,
		"does not close these ports, since Docker opens what it publishes past it: 8080 (docker-proxy)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	for name, c := range map[string]struct {
		change func(*Look)
		steps  []string
	}{
		"no firewall step": {nil, []string{"updates"}},
		"it is done":       {func(l *Look) { l.Steps[pluginFirewall] = "done" }, []string{pluginFirewall}},
		"ufw allows them":  {func(l *Look) { l.kept.Allowed = []string{"80/tcp", "443/tcp", "443/udp"} }, []string{pluginFirewall}},
		"closed already":   {func(l *Look) { l.kept.Closing = true }, []string{pluginFirewall}},
		"only SSH":         {func(l *Look) { l.Listening = l.Listening[:2] }, []string{pluginFirewall}},
	} {
		if got := warnings(c.change, c.steps...); strings.Contains(got, closes) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := warnings(func(l *Look) { l.kept.Allowed = []string{"80/tcp"} }, pluginFirewall); !strings.Contains(got, "now: 443 (nginx), 443/udp") {
		t.Errorf("one allowed: %q", got)
	}
	if got := warnings(func(l *Look) { l.kept.UFW = false }, pluginFirewall); !strings.Contains(got, `run "apt install ufw" and "ufw allow 80/tcp"`) {
		t.Errorf("no ufw: %q", got)
	}
	if got := warnings(func(l *Look) { l.kept.Listened = false }, pluginFirewall); !strings.Contains(got, "could not see which ports") {
		t.Errorf("not known: %q", got)
	}

	// A picked addon opens its own; one that is not picked is the way to keep
	// its own service open, and no advice for another's.
	web := rehash(Plugin{ID: "webby", Name: "Webby", Version: "1", OS: []string{"ubuntu"}, Ports: []Port{{80, "tcp", "web"}, {443, "tcp", "web"}}, Files: []File{{"check.sh", ""}, {"install.sh", ""}}})
	e.s.catalog = append(slices.Clone(e.s.catalog), web)
	if got := warnings(nil, pluginFirewall, "webby"); !strings.Contains(got, "now: 443/udp (nginx).") {
		t.Errorf("with the addon: %q", got)
	}
	if got := warnings(nil, pluginFirewall); strings.Contains(got, "Webby") {
		t.Errorf("Webby for nginx: %q", got)
	}
	if got := warnings(func(l *Look) { l.Listening = []Listener{{80, "tcp", "webby"}} }, pluginFirewall); !strings.Contains(got, "or add Webby to this setup") {
		t.Errorf("Webby for Webby: %q", got)
	}

	// What it closes is part of what the user says yes to.
	hash := func(allowed ...string) string {
		warnings(func(l *Look) { l.kept.Allowed = allowed }, pluginFirewall)
		return e.plan(req(pluginFirewall)).Hash
	}
	if hash() == hash("80/tcp") {
		t.Error("another port is closed, but the hash is the same")
	}
}

// Between the look and the start, a rule that kept a port open went away.
func TestRuleGone(t *testing.T) {
	e, w := setup(t)
	w.look.Listening = []Listener{{80, "tcp", "nginx"}}
	w.look.kept.Allowed = []string{"80/tcp"}
	e.looked("vps", w.look)
	w.look.kept.Allowed = nil
	run := e.wait(e.begin("vps", req(pluginFirewall)).ID, 20*time.Second)
	if run.State != RunFailed || !strings.Contains(run.Error, "close one more port: 80/tcp") || len(w.did) != 0 {
		t.Error(states(run), run.Error, w.did)
	}
}

// serve has the box listen on ports, as a program with a name of its own.
func (b *box) serve(unit, name string, ports ...string) {
	b.t.Helper()
	var open strings.Builder
	for i, p := range ports {
		proto, addr, _ := strings.Cut(p, " ")
		kind := `Type => SOCK_DGRAM, Proto => "udp"`
		if proto == "tcp" {
			kind = "Listen => 5"
		}
		fmt.Fprintf(&open, "my $s%d = IO::Socket::INET->new(LocalAddr => %q, %s) or die $!; ", i, addr, kind)
	}
	b.sh("cat > /root/" + unit + ".pl <<'END'\nuse IO::Socket::INET; " + open.String() + "$0 = " + name + "; sleep 1 while 1;\nEND\n" +
		"systemd-run -q --unit " + unit + " perl /root/" + unit + ".pl && sleep 1 && systemctl is-active " + unit)
}

// The real script on real servers: what listens, what ufw allows, a program
// with a hostile name, and a service that comes after the look.
func TestRealListening(t *testing.T) {
	for _, system := range []string{"ubuntu:22.04", "debian:13"} {
		t.Run(system, func(t *testing.T) {
			t.Parallel()
			e, b := realEnv(t, system, quiet)
			b.serve("odd", `"x\ntcp L 0 0 0:1"`, "tcp 0.0.0.0:8083")
			b.serve("site", `"web\033[31mx"`, "tcp 0.0.0.0:8080", "tcp 0.0.0.0:8081", "tcp 127.0.0.1:9000", "udp 0.0.0.0:51820", "udp 0.0.0.0:8081")
			b.sh("ufw allow 8081/tcp")
			l := e.look("vps")
			for _, id := range []string{"22/tcp", "8080/tcp", "8081/tcp", "8081/udp", "8083/tcp", "51820/udp"} {
				if !slices.Contains(ids(l.Listening), id) {
					t.Errorf("no %s in %v", id, l.Listening)
				}
			}
			if slices.Contains(ids(l.Listening), "9000/tcp") || l.Firewall != "none" || !l.kept.Listened || !l.kept.UFW || l.kept.Closing || !slices.Equal(l.kept.Allowed, []string{"8081/tcp"}) {
				t.Errorf("%+v", l)
			}
			t.Logf("%v", l.Listening)
			for _, o := range l.Listening {
				if o.Port > 1024 && o.Port != 8083 && !strings.HasPrefix(o.Process, "web") || strings.ContainsAny(o.Process, "\x1b\n") {
					t.Errorf("%q", o)
				}
			}
			p := e.plan(req(pluginFirewall))
			if got := strings.Join(p.Warnings, "\n"); !strings.Contains(got, "8080 (web") || strings.Contains(got, "8081 (web") || !strings.Contains(got, "8081/udp (web") || !strings.Contains(got, "51820/udp (web") || strings.Contains(got, "22 (") {
				t.Errorf("warnings: %q", got)
			}

			// Another service comes up: the user has not read about it.
			b.serve("late", `"late"`, "tcp 0.0.0.0:8082")
			steps := req(pluginUser, pluginFirewall)
			run := e.wait(e.begin("vps", steps).ID, time.Minute)
			if run.State != RunFailed || !strings.Contains(run.Error, "new port: 8082/tcp") || !strings.HasPrefix(b.sh("ufw status"), "Status: inactive") {
				t.Fatalf("%s %s", states(run), run.Error)
			}
			// After a new look it goes on, and the warning was right.
			e.look("vps")
			e.must(e.wait(e.begin("vps", steps).ID, 3*time.Minute), RunDone)
			if l = e.look("vps"); l.Firewall != "ufw" || !l.kept.Closing || l.Steps[pluginFirewall] != "done" {
				t.Errorf("%+v", l)
			}
		})
	}
}
