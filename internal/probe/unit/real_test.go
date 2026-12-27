package unit

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

// These tests put the probe on local containers with systemd that stand in
// for servers (plugins/testdata/Dockerfile), and take it off again. They skip
// without Docker, and never start it. The containers are in a network of
// their own, which has no way out.

func docker(stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// needImage gives an image that the tests of the server setup use too.
func needImage(t *testing.T, system string) string {
	t.Helper()
	recipe, err := os.ReadFile(filepath.Join("..", "..", "..", "plugins", "testdata", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(recipe)
	name := "ferrybox-setup-test-" + strings.ReplaceAll(system, ":", "-") + ":" + hex.EncodeToString(sum[:6])
	if _, err := docker(nil, "image", "inspect", name); err == nil {
		return name
	}
	var last string
	for _, base := range []string{system, "public.ecr.aws/docker/library/" + system} {
		if last, err = docker(recipe, "build", "-q", "-t", name, "--build-arg", "BASE="+base, "-"); err == nil {
			return name
		}
	}
	t.Fatalf("can't make the image for %s: %v\n%s", system, err, last)
	return ""
}

func build(t *testing.T, arch, version, dir, pkg string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "program")
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w -X main.version="+version, "-o", out, pkg)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func zip(t *testing.T, b []byte) (data []byte, sum string) {
	t.Helper()
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write(b)
	w.Close()
	h := sha256.Sum256(z.Bytes())
	return z.Bytes(), hex.EncodeToString(h[:])
}

// server is one container.
type server struct {
	t    *testing.T
	name string
}

func (s server) try(stdin, user string, args ...string) (string, error) {
	return docker([]byte(stdin), append([]string{"exec", "-i", "-u", user, s.name}, args...)...)
}

func (s server) sh(script string) string {
	s.t.Helper()
	out, err := s.try("", "root", "sh", "-c", script)
	if err != nil {
		s.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return out
}

func (s server) check() Found {
	s.t.Helper()
	out, err := s.try(CheckScript(), "deploy", "sh", "-s")
	if err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
	f, err := ParseCheck(out)
	if err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
	return f
}

func (s server) install(program []byte, change func(*Install)) (string, error) {
	s.t.Helper()
	data, sum := zip(s.t, program)
	if out, err := s.try(string(data), "deploy", "sh", "-c", "mkdir -p -m 700 /home/deploy/up && cat > /home/deploy/up/"+Upload); err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
	in := Install{Dir: "/home/deploy/up", SHA256: sum, SSHUser: "deploy"}
	if change != nil {
		change(&in)
	}
	return s.try(InstallScript(in), "root", "sh", "-s")
}

type answer = struct {
	probe.Head
	samples []probe.Sample
	events  []probe.Event
	alerts  []probe.Alert
}

func (s server) read(args ...string) answer { s.t.Helper(); return s.readAs("deploy", "", args...) }

func (s server) readAs(user, seat string, args ...string) (g answer) {
	s.t.Helper()
	out, err := s.try("", user, append([]string{"env", probe.SeatEnv + "=" + seat, probe.Program, "read"}, args...)...)
	if err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
	end := false
	for _, text := range strings.Split(out, "\n") {
		var l probe.Line
		if err := json.Unmarshal([]byte(text), &l); err != nil {
			s.t.Fatalf("%v: %s", err, text)
		}
		switch {
		case l.Head != nil:
			g.Head = *l.Head
		case l.Sample != nil:
			g.samples = append(g.samples, *l.Sample)
		case l.Event != nil:
			g.events = append(g.events, *l.Event)
		case l.Alert != nil:
			g.alerts = append(g.alerts, *l.Alert)
		case l.End != nil:
			end = true
		}
	}
	if !end {
		s.t.Fatalf("no end: %s", out)
	}
	return g
}

func (s server) until(what string, most time.Duration, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(most); !ok(); time.Sleep(2 * time.Second) {
		if time.Now().After(end) {
			log, _ := s.try("", "root", "journalctl", "-u", "ferrybox-*", "-n", "30", "--no-pager", "-o", "cat")
			s.t.Fatalf("not within %s: %s\n%s", most, what, log)
		}
	}
}

// trace is all that an installation could leave: every file, the accounts,
// and systemd's units.
func (s server) trace() string {
	return s.sh(`find / -xdev \( -path /proc -o -path /sys -o -path /tmp -o -path /var/log -o -path /home/deploy/up -o -path /run/systemd -o -path /run/udev \) -prune -o -print | sort
find /run -path /run/systemd -prune -o -path /run/user -prune -o -print | sort
cat /etc/passwd /etc/group /etc/shadow /etc/gshadow
systemctl list-units --all --plain --no-legend 'ferrybox*'; systemctl list-unit-files --no-legend | sort`)
}

// Not the probe's: systemd makes its key when anything first asks for one,
// and useradd keeps a copy of the files it changes.
func known(line string) bool {
	return line == "/var/lib/systemd/credential.secret" || strings.HasSuffix(line, "-") && strings.HasPrefix(line, "/etc/") || strings.HasPrefix(line, "/etc/.pwd.lock")
}

func difference(a, b string) (d []string) {
	was, is := map[string]bool{}, map[string]bool{}
	for _, l := range strings.Split(a, "\n") {
		was[l] = true
	}
	for _, l := range strings.Split(b, "\n") {
		is[l] = true
		if !was[l] && !known(l) {
			d = append(d, "+ "+l)
		}
	}
	for l := range was {
		if !is[l] && !known(l) {
			d = append(d, "- "+l)
		}
	}
	slices.Sort(d)
	return d
}

func TestOnServers(t *testing.T) {
	if testing.Short() || os.Getenv("FERRYBOX_NO_DOCKER") == "1" {
		t.Skip("installs in containers: not in -short, nor with FERRYBOX_NO_DOCKER=1")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker here: the probe was installed nowhere")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.OSType}} {{.Architecture}} {{.CgroupVersion}}").CombinedOutput()
	about := strings.Fields(string(info))
	if err != nil || len(about) != 3 || about[0] != "linux" || about[2] != "2" {
		t.Skipf("docker does not answer, or its system is another, so the probe was installed nowhere: %v %s", err, info)
	}
	arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64", "amd64": "amd64", "arm64": "arm64"}[about[1]]
	if arch == "" {
		t.Skipf("there is no probe for %s", about[1])
	}
	first := build(t, arch, "1.0.0", ".", "github.com/Phuzle/ferrybox/cmd/ferrybox-probe")
	second := build(t, arch, "1.0.1", ".", "github.com/Phuzle/ferrybox/cmd/ferrybox-probe")
	helper := build(t, arch, "", filepath.Join("testdata", "hook"), "main.go")

	run := fmt.Sprintf("fbmon-probe-it-%d", os.Getpid())
	if out, err := docker(nil, "network", "create", "--internal", run); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Cleanup(func() { docker(nil, "network", "rm", run) })

	t.Run("systems", func(t *testing.T) {
		slots := make(chan struct{}, 2) // each has several of root's 128 inotify instances
		for _, c := range []struct {
			system string
			plain  bool // the container's systemd cannot give a service its key
		}{{"debian:13", false}, {"ubuntu:24.04", false}, {"ubuntu:22.04", false}, {"ubuntu:26.04", false}, {"debian:12", true}} {
			t.Run(strings.ReplaceAll(c.system, ":", "-"), func(t *testing.T) {
				t.Parallel()
				slots <- struct{}{}
				defer func() { <-slots }()
				onServer(t, run, c.system, c.plain, first, second, helper)
			})
		}
	})
}

func onServer(t *testing.T, network, system string, plain bool, first, second, helper []byte) {
	img := needImage(t, system)
	name := network + "-" + strings.NewReplacer(":", "-", ".", "").Replace(system)
	file := filepath.Join(t.TempDir(), "hook")
	if err := os.WriteFile(file, helper, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { docker(nil, "rm", "-f", "-v", name, name+"-hook") })
	for _, args := range [][]string{
		{"create", "--pull", "never", "--name", name + "-hook", "--network", network, "--entrypoint", "/hook", img, "webhook"},
		{"cp", "-q", file, name + "-hook:/hook"},
		{"start", name + "-hook"},
		{"run", "-d", "--pull", "never", "--name", name, "--network", network, "--cgroupns=private", "--privileged",
			"--tmpfs", "/run", "--tmpfs", "/run/lock", "--tmpfs", "/tmp", img},
	} {
		if out, err := docker(nil, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	s := server{t, name}
	s.until("the container starts", 90*time.Second, func() bool {
		out, _ := docker(nil, "exec", name, "systemctl", "is-system-running")
		return strings.HasPrefix(out, "running") || strings.HasPrefix(out, "degraded")
	})
	if !plain {
		s.sh("mount --make-rshared /")
	}
	s.sh("useradd -m deploy; useradd -m ops")
	if out, err := docker(nil, "cp", "-q", file, name+":/root/hook"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	id := fmt.Sprintf("%012x%052x", 0xabc, 1)
	start := func() {
		s.sh("systemd-run -q --unit=docker-" + id + ".scope --scope -p MemoryMax=64M sleep 100000 >/dev/null 2>&1 &")
	}
	start()
	s.sh("systemd-run -q --unit=fake-docker /root/hook docker " + id)
	time.Sleep(time.Second)

	f := s.check()
	if f.Reason != "" || f.Installed != "" || f.Leftovers || f.Running || f.Health || f.Root == "root" || !f.Docker || f.Systemd < 249 {
		t.Fatalf("%+v", f)
	}
	encrypts := !plain && f.Systemd >= 250
	before := s.trace()

	// What cannot work leaves nothing.
	if out, err := s.install(first, func(in *Install) { in.SHA256 = strings.Repeat("0", 64) }); err == nil || !strings.Contains(out, "not the one that ferrybox sent") {
		t.Fatalf("a wrong sum: %v\n%s", err, out)
	}
	bad := []byte("#!/bin/sh\n[ \"$1\" != run ] && echo bad\n")
	if out, err := s.install(bad, nil); err == nil || !strings.Contains(out, "does not start") {
		t.Fatalf("a program that does not run: %v\n%s", err, out)
	}
	if d := difference(before, s.trace()); len(d) != 0 {
		t.Errorf("failed installations left:\n%s", strings.Join(d, "\n"))
	}

	out, err := s.install(first, func(in *Install) { in.Health = true })
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if f := s.check(); f.Installed != "1.0.0" || !f.Running || !f.Health || f.Leftovers {
		t.Fatalf("%+v", f)
	}
	head := s.read("-fine", "0")
	if head.Version != "1.0.0" || head.Key == "" || head.Encrypted != encrypts || head.Memory == 0 || head.Cores == 0 || len(head.Disks) == 0 || head.Config != "" {
		t.Errorf("%+v", head.Head)
	}
	// Its folders, and who may what.
	for _, c := range []struct {
		user, script string
		ok           bool
	}{
		{"deploy", "touch " + probe.Inbox + "/x && rm " + probe.Inbox + "/x", true},
		{"deploy", "touch " + Data + "/x", false}, {"deploy", "touch " + probe.DataDir + "/x", false},
		{"deploy", "cat " + probe.KeyDir + "/*", false}, {"nobody", "ls " + probe.Inbox, false}, {"nobody", "cat " + HealthDir + "/*", false},
		{probe.User, "touch " + probe.Inbox + "/x", false}, {probe.User, "touch " + probe.KeyDir + "/x", false},
	} {
		if out, err := s.try("", c.user, "sh", "-c", c.script); (err == nil) != c.ok {
			t.Errorf("%s: %s: %v %s", c.user, c.script, err, out)
		}
	}
	if encrypts && s.sh("ls "+probe.KeyDir) != "key.cred" {
		t.Error("the key is there in plain")
	}

	// It takes a Config from the ssh user, and tells the webhook.
	asked := time.Now()
	c := probe.Config{ID: "one", Test: &probe.Test{At: asked, Channel: "hook"}, Protocol: probe.Protocol, Made: time.Now(), Host: "web-prod", Names: map[string]string{id[:12]: "web"},
		Rules: []probe.Rule{{ID: "disk", Kind: probe.RuleDisk, Value: 1, Channels: []string{"hook"}},
			{ID: "health", Kind: probe.RuleHealth, Channels: []string{"hook"}}},
		Channels: []send.Channel{{ID: "hook", Kind: send.Webhook, URL: "http://" + name + "-hook:8080/", Secret: "0123456789abcdef-secret"}}}
	sealed, err := probe.Seal(head.Key, c)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := s.try(string(sealed), "deploy", "sh", "-c", PutConfig()); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s.until("the Config is taken", 40*time.Second, func() bool {
		h := s.read("-since", "9999999999")
		if h.ConfigError != "" {
			t.Fatal(h.ConfigError)
		}
		return h.Config == "one"
	})
	hook := func() string {
		got, _ := docker(nil, "logs", name+"-hook")
		return got
	}
	s.until("all messages are there", 2*time.Minute, func() bool {
		got := hook()
		return strings.Contains(got, "This is a test") && strings.Contains(got, "Disk ") && strings.Contains(got, "web fails")
	})
	if h := s.read("-since", "9999999999").Head; !h.Tests || h.Channels["hook"].Sent == nil || h.Channels["hook"].Failed != nil {
		t.Errorf("%+v", h)
	}
	s.until("a minute is over", 2*time.Minute, func() bool { return len(s.read("-since", "0").samples) > 0 })
	g := s.read("-since", "0", "-fine", "0")
	if !g.Health {
		t.Error("nothing of the part that asks Docker")
	}
	last := g.samples[len(g.samples)-1]
	if u, ok := last.Containers[id[:12]]; !ok || u.Limit != 64<<20 || u.Memory == 0 {
		t.Errorf("containers: %+v", last.Containers)
	}
	if len(g.alerts) == 0 || g.Own.Memory == 0 || g.Own.Memory > 32<<20 || g.Own.Disk > 12<<20 {
		t.Errorf("%+v %+v", g.alerts, g.Own)
	}
	if out, err := s.try("", "root", "cat", "/run/wrong-question"); err == nil {
		t.Errorf("Docker was asked something else: %s", out)
	}
	if logs := s.sh("journalctl -u ferrybox-probe -o cat --no-pager"); strings.Contains(logs, "secret") || strings.Contains(logs, "0123456789abcdef") {
		t.Errorf("the log has a secret:\n%s", logs)
	}

	// An update that fails leaves the older one running; one that works
	// keeps the key, the Config and the figures. The other part goes.
	if out, err := s.install(bad, nil); err == nil {
		t.Fatalf("a program that does not run was taken:\n%s", out)
	}
	if f := s.check(); f.Installed != "1.0.0" || !f.Running || !f.Health {
		t.Fatalf("after a failed update: %+v", f)
	}
	if out, err := s.install(second, nil); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	u := s.read("-since", "0")
	if u.Version != "1.0.1" || u.Key != head.Key || u.Config != "one" || u.ConfigError != "" || u.Health || len(u.samples) == 0 || len(u.alerts) == 0 {
		t.Errorf("after an update: %+v, %d samples, %d alerts", u.Head, len(u.samples), len(u.alerts))
	}
	if got := hook(); strings.Count(got, "\n")+1 != 3 || strings.Count(got, `"host":"web-prod"`) != 3 {
		t.Errorf("the webhook got:\n%s", got)
	}
	if f := s.check(); f.Installed != "1.0.1" || !f.Running || f.Health {
		t.Errorf("after an update: %+v", f)
	}

	other := seats(t, s, second, bad, c, hook)
	for _, script := range []string{LeaveScript(other, false), RemoveScript()} { // the second time there is nothing to remove, and that is fine
		if out, err := s.try(script, "root", "sh", "-s"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if d := difference(before, s.trace()); len(d) != 0 {
			t.Errorf("removed, and this is left:\n%s", strings.Join(d, "\n"))
		}
	}
	if f := s.check(); f.Installed != "" || f.Leftovers || f.Running {
		t.Errorf("%+v", f)
	}
}

// seats has two ferryboxes, that log in as deploy and as ops, share the probe
// that deploy's had alone, without a seat. It gives the seat that is left.
func seats(t *testing.T, s server, program, bad []byte, c probe.Config, hook func() string) string {
	const mine, other = "00000000000000aa", "00000000000000bb"
	folder := func(seat string) string { return probe.SeatsDir + "/" + seat }
	there := func(path string) bool { _, err := s.try("", "root", "test", "-e", path); return err == nil }
	put := func(user, seat string, c probe.Config) error {
		sealed, err := probe.Seal(s.read("-since", "9999999999").Key, c)
		if err != nil {
			t.Fatal(err)
		}
		out, err := s.try(string(sealed), user, "sh", "-c", PutConfigAt(seat))
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		s.until("the Config of "+seat+" is taken", 40*time.Second, func() bool {
			return s.readAs(user, seat, "-since", "9999999999").Config == c.ID
		})
		return nil
	}
	told := func() int { return strings.Count(hook(), `"Disk `) + strings.Count(hook(), "Disk / ") }

	// One that fails takes no seat, and puts the settings back.
	if out, err := s.install(bad, func(in *Install) { in.Seat = mine }); err == nil {
		t.Fatalf("a program that does not run was taken:\n%s", out)
	}
	if there(folder(mine)) || !there(probe.InboxFile) || s.read("-since", "9999999999").Config != "one" {
		t.Error("a failed update with a seat changed something")
	}

	was := told()
	if out, err := s.install(program, func(in *Install) { in.Seat = mine }); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if h := s.readAs("deploy", mine, "-since", "9999999999"); !h.Seats || !h.Seat || h.Config != "" || len(h.Others) != 0 || there(probe.InboxFile) {
		t.Errorf("with a seat: %+v", h.Head)
	}
	c.ID, c.Made, c.Test = "mine", time.Now(), nil
	if err := put("deploy", mine, c); err != nil {
		t.Fatal(err)
	}

	// The second one joins. The program does not even start anew.
	began := s.sh("systemctl show -p MainPID ferrybox-probe")
	join := Install{SSHUser: "ops", Seat: other, Keep: true}
	if out, err := s.try(InstallScript(join), "root", "sh", "-s"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if s.sh("systemctl show -p MainPID ferrybox-probe") != began {
		t.Error("the program was started anew")
	}
	if err := put("deploy", other, c); err == nil {
		t.Error("deploy can change the rules of ops")
	}
	if _, err := s.try("", "deploy", "cat", folder(other)+"/config"); err == nil {
		t.Error("deploy can read the settings of ops")
	}
	theirs := c
	theirs.ID, theirs.Host, theirs.Made = "theirs", "web-of-ops", time.Now()
	if err := put("ops", other, theirs); err != nil {
		t.Fatal(err)
	}
	s.until("ops is told too", 2*time.Minute, func() bool { return strings.Contains(hook(), `"host":"web-of-ops"`) })
	if n := told(); n <= was || strings.Count(hook(), `"host":"web-prod"`) != 3 {
		t.Errorf("deploy was told again of what it knew:\n%s", hook())
	}
	a, b := s.readAs("deploy", mine, "-since", "0"), s.readAs("ops", other, "-since", "0")
	if a.Config != "mine" || b.Config != "theirs" || len(a.alerts) == 0 || len(b.alerts) == 0 || a.alerts[0].ID == b.alerts[0].ID {
		t.Errorf("%+v %+v\n%+v %+v", a.Head, a.alerts, b.Head, b.alerts)
	}
	if len(a.Others) != 1 || a.Others[0].User != "ops" || a.Others[0].Seen == nil || len(b.Others) != 1 || b.Others[0].User != "deploy" {
		t.Errorf("others: %+v, %+v", a.Others, b.Others)
	}

	// deploy leaves; ops goes on.
	out, err := s.try(LeaveScript(mine, false), "root", "sh", "-s")
	if err != nil || !strings.Contains(out, StepStays) {
		t.Fatalf("%v\n%s", err, out)
	}
	s.until("the probe forgets deploy's", 40*time.Second, func() bool { return !there(Data + "/seat-" + mine) })
	if h := s.readAs("ops", other, "-since", "9999999999"); h.Config != "theirs" || len(h.Others) != 0 || there(folder(mine)) || !s.check().Running {
		t.Errorf("after deploy left: %+v", h.Head)
	}
	return other
}
