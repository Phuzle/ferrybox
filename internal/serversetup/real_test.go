package serversetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// These tests set up local containers that have systemd and sshd as a new
// server has them (plugins/testdata/Dockerfile), with the real plugins over
// the real ssh. They skip without Docker, and never start it.

func docker(stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var imageLock sync.Mutex

func needImage(t *testing.T, system string) string {
	t.Helper()
	if testing.Short() || os.Getenv("FERRYBOX_NO_DOCKER") == "1" {
		t.Skip("setups of containers: not in -short, nor with FERRYBOX_NO_DOCKER=1")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker here: no server was set up")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.OSType}}").CombinedOutput(); err != nil || !strings.Contains(string(out), "linux") {
		t.Skipf("docker does not answer, or runs no linux, so no server was set up: %v %s", err, out)
	}
	recipe, err := os.ReadFile(filepath.Join("..", "..", "plugins", "testdata", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	// The same name as in the plugins' own tests: made once for both.
	sum := sha256.Sum256(recipe)
	name := "ferrybox-setup-test-" + strings.ReplaceAll(system, ":", "-") + ":" + hex.EncodeToString(sum[:6])
	imageLock.Lock()
	defer imageLock.Unlock()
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

// slots are for the servers of these tests that run at once. "go test ./..."
// runs plugins' tests at the same time, with 8 of their own, and at about 20
// a small Docker machine starts no more.
var slots = make(chan struct{}, 4)

var runTag = func() string {
	b := make([]byte, 3)
	rand.Read(b)
	return fmt.Sprintf("b%d-%s", os.Getpid(), hex.EncodeToString(b))
}()

var seq atomic.Int64

type box struct {
	t    *testing.T
	name string
	port string
}

// newBox starts a server that lets root in with authorized (a key line).
func newBox(t *testing.T, system, authorized string, more ...string) *box {
	t.Helper()
	img := needImage(t, system)
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
	// A port of its own, so that it is the same after a restart.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	b := &box{t: t, name: fmt.Sprintf("ferrybox-setup-test-%s-%d", runTag, seq.Add(1)), port: port}
	run := func(rights ...string) (string, error) {
		args := append([]string{"run", "-d", "--pull", "never", "--name", b.name, "--cgroupns=private",
			"--tmpfs", "/run", "--tmpfs", "/run/lock", "--tmpfs", "/tmp", "-p", "127.0.0.1:" + port + ":22"}, rights...)
		return docker(nil, append(append(args, more...), img)...)
	}
	t.Cleanup(func() { docker(nil, "rm", "-f", "-v", b.name) })
	if out, err := run("--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined", "--security-opt", "writable-cgroups=true",
		"--cap-add", "SYS_ADMIN", "--cap-add", "NET_ADMIN", "--cap-add", "NET_RAW"); err != nil {
		docker(nil, "rm", "-f", "-v", b.name)
		if out2, err := run("--privileged"); err != nil {
			t.Fatalf("docker run: %v\n%s\n%s", err, out, out2)
		}
	}
	b.up()
	b.sh("cat > /root/.ssh/authorized_keys <<'END'\n" + authorized + "\nEND\nchmod 600 /root/.ssh/authorized_keys")
	return b
}

func (b *box) up() {
	b.t.Helper()
	again := time.Now().Add(5 * time.Minute)
	for end := time.Now().Add(90 * time.Second); ; time.Sleep(300 * time.Millisecond) {
		out, err := docker(nil, "exec", b.name, "systemctl", "is-system-running")
		if err != nil {
			// systemd ends at once, and says nothing, if the kernel has no
			// inotify instance left for it: other tests' servers have them all.
			// It starts when some of those are gone.
			if state, _ := docker(nil, "inspect", "-f", "{{.State.Status}}", b.name); strings.HasPrefix(state, "exited") {
				if time.Now().After(again) {
					b.t.Fatal("the server ends as soon as it is started: is fs.inotify.max_user_instances used up?")
				}
				time.Sleep(5 * time.Second)
				if out, err := docker(nil, "start", b.name); err != nil {
					b.t.Fatalf("docker start: %v\n%s", err, out)
				}
				end = time.Now().Add(90 * time.Second)
				continue
			}
		}
		if (strings.HasPrefix(out, "running") || strings.HasPrefix(out, "degraded")) && b.answers() {
			return
		}
		if time.Now().After(end) {
			b.t.Fatalf("the container does not start: %s", out)
		}
	}
}

// answers says whether sshd can be reached from here: Docker's virtual machine
// forwards the port a moment after the container starts.
func (b *box) answers() bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+b.port, time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	word := make([]byte, 4)
	_, err = io.ReadFull(c, word)
	return err == nil && string(word) == "SSH-"
}

func (b *box) sh(script string) string {
	b.t.Helper()
	out, err := docker(nil, "exec", b.name, "sh", "-c", script)
	if err != nil {
		b.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return strings.TrimSpace(out)
}

// cut ends every ssh login on the server, as a lost connection does.
func (b *box) cut() {
	docker(nil, "exec", b.name, "sh", "-c", `for p in $(ps -eo pid=,args= | awk '/sshd(-session)?: .*(@|\[priv\])/ && !/awk/ { print $1 }'); do kill -9 $p; done`)
}

func (e *env) trust(b *box, name string) {
	e.t.Helper()
	for _, l := range strings.Split(b.sh("cat /etc/ssh/ssh_host_*_key.pub"), "\n") {
		e.known.WriteString(name + " " + l + "\n")
	}
	e.write("known_hosts", e.known.String())
}

// root is another key of ferrybox, the one a new server knows.
func (e *env) root() (line string, options []string) {
	e.t.Helper()
	k, err := e.m.New(context.Background(), keys.NewRequest{Name: "first"})
	if err != nil {
		e.t.Fatal(err)
	}
	set, err := e.s.entry("root", k)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, o := range set {
		options = append(options, o.String())
	}
	return k.PublicKey, options
}

// realEnv is an env whose host "vps" is a new container.
func realEnv(t *testing.T, system string, set func(*Service), more ...string) (*env, *box) {
	t.Helper()
	needImage(t, system)
	e := newEnv(t, set)
	line, options := e.root()
	b := newBox(t, system, line, more...)
	e.trust(b, "[127.0.0.1]:"+b.port)
	e.alias("vps", append(options, "HostName 127.0.0.1", "Port "+b.port)...)
	return e, b
}

func (e *env) look(host string) Look {
	e.t.Helper()
	l, err := e.s.Look(context.Background(), host)
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

// ssh logs in as the user would.
func (e *env) ssh(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args = append([]string{"-F", e.path("config"), "-o", "BatchMode=yes", "-o", "ControlPath=none"}, args...)
	if out, err := exec.CommandContext(ctx, "ssh", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// must fails the test with the logs of a run that is not in state.
func (e *env) must(run Run, state string) {
	e.t.Helper()
	if run.State == state {
		return
	}
	for _, st := range run.Steps {
		if st.State != StepWaiting {
			e.t.Logf("-- %s: %s %s\n%s", st.ID, st.State, st.Detail, e.logText(run.ID, st.ID))
		}
	}
	e.t.Fatalf("%s, want %s: %s", states(run), state, run.Error)
}

func quiet(s *Service) { s.guardSeconds = 40 }

func TestRealSetup(t *testing.T) {
	for _, system := range []string{"ubuntu:22.04", "ubuntu:24.04", "ubuntu:26.04", "debian:12", "debian:13"} {
		t.Run(system, func(t *testing.T) {
			t.Parallel()
			e, b := realEnv(t, system, quiet)
			before := b.sh("find /etc /root /home /var/lib /usr/local -type f -exec sha256sum {} + | sort")
			l := e.look("vps")
			if !l.OS.Supported || !l.Root || !l.New || l.Firewall != "none" || !slices.Equal(l.SSH.Ports, []int{22}) || l.SSH.RootLogin == "" {
				t.Errorf("look: %+v", l)
			}
			for _, id := range []string{pluginFirewall, pluginSSHD, "docker"} {
				if l.Steps[id] != "todo" {
					t.Errorf("%s is %q", id, l.Steps[id])
				}
			}
			for _, l := range strings.Split(b.sh("find /etc /root /home /var/lib /usr/local -type f -exec sha256sum {} + | sort"), "\n") {
				if !strings.Contains(before, l) && !strings.Contains(l, "/root/.cache/motd") { // any login writes that
					t.Errorf("a look changed something: %s", l)
				}
			}
			if left := b.sh("ls /run | grep ferrybox || :"); left != "" {
				t.Errorf("a look left %s", left)
			}
			steps := []string{"updates", pluginUser, pluginFirewall, pluginSSHD, "auto-updates", "timezone"}
			r := req(steps...)
			for i := range r.Steps {
				if r.Steps[i].ID == "timezone" {
					r.Steps[i].Inputs["timezone"] = "Asia/Kolkata"
				}
			}
			fixInputs(e, &r)
			was := e.options("vps")
			run := e.wait(e.begin("vps", r).ID, 8*time.Minute)
			e.must(run, RunDone)
			if err := e.ssh("root@vps", "true"); err == nil {
				t.Error("root still gets in")
			}
			if err := e.ssh("vps", `[ "$(id -un)" = deploy ] && sudo -n true`); err != nil {
				t.Errorf("ssh vps: %v", err)
			}
			if now := e.options("vps"); now == was || !strings.Contains(now, "User deploy") || !strings.Contains(now, e.key.ID) {
				t.Errorf("host entry: %s", now)
			}
			copies, _ := filepath.Glob(filepath.Join(sshm.Paths{Home: e.home}.FerryboxDir(), "backups", "*"))
			if len(copies) != 1 {
				t.Errorf("backups: %v", copies)
			} else if text, _ := os.ReadFile(copies[0]); !strings.Contains(string(text), "User root") {
				t.Errorf("the backup is not the entry as it was: %s", text)
			}
			var st serverState
			if err := json.Unmarshal([]byte(b.sh("cat /etc/ferrybox/setup.json")), &st); err != nil || len(st.Applied) < 4 || st.User != "deploy" {
				t.Errorf("setup.json: %+v %v", st, err)
			}
			if secret := b.sh("grep -rl 'PRIVATE KEY' /var/lib/ferrybox /etc/ferrybox || :"); secret != "" {
				t.Errorf("a key in %s", secret)
			}
			if modes := b.sh("stat -c %a /var/lib/ferrybox/setup /var/lib/ferrybox/setup/*/*.log | sort -u | tr '\\n' ' '"); modes != "600 700" {
				t.Errorf("modes: %s", modes)
			}

			// Once more: it is all done, and nothing changes.
			l = e.look("vps")
			for _, id := range steps {
				if l.Steps[id] != "done" && id != "timezone" {
					t.Errorf("after the setup, %s is %q", id, l.Steps[id])
				}
			}
			if l.New || l.User != "deploy" || l.Sudo != "free" || len(l.Applied) < 4 || l.Firewall != "ufw" || l.SSH.RootLogin != "no" || l.SSH.PasswordLogin {
				t.Errorf("look after: %+v", l)
			}
			run = e.wait(e.begin("vps", r).ID, 4*time.Minute)
			e.must(run, RunDone)
			for _, st := range run.Steps {
				if st.State != StepSkipped {
					t.Errorf("a second time, %s is %s", st.ID, st.State)
				}
			}
		})
	}
}

// fixInputs drops what the plugin does not ask for.
func fixInputs(e *env, r *PlanRequest) {
	for i, st := range r.Steps {
		p, _ := e.s.catalog.get(st.ID)
		for id, v := range st.Inputs {
			if !slices.ContainsFunc(p.Inputs, func(in Input) bool { return in.ID == id }) {
				delete(r.Steps[i].Inputs, id)
				if len(p.Inputs) == 1 {
					r.Steps[i].Inputs[p.Inputs[0].ID] = v
				}
			}
		}
	}
}

const small = "ubuntu:24.04"

// The connection goes while a guarded change is made, and after ferrybox has
// said keep: the first ends in put back, the second in done.
func TestRealConnectionLost(t *testing.T) {
	for _, c := range []struct{ point, want string }{
		{"after start sshd", "failed: user=done sshd=put_back"},
		{"guard state sshd", "failed: user=done sshd=put_back"},
		{"after guard keep sshd", "done: user=done sshd=done"},
		{"after start user", "done: user=done sshd=done"},
	} {
		t.Run(c.point, func(t *testing.T) {
			t.Parallel()
			var b *box
			cut := false
			e, b := realEnv(t, small, func(s *Service) {
				s.guardSeconds = 30
				s.hook = func(p string) error {
					if p == c.point && !cut {
						cut = true
						b.cut()
					}
					return nil
				}
			})
			e.look("vps")
			run := e.wait(e.begin("vps", req(pluginUser, pluginSSHD)).ID, 5*time.Minute)
			if got := states(run); got != c.want || !cut {
				t.Errorf("%s: %s", got, run.Error)
			}
			rootIn := e.ssh("-i", "none", "-l", "root", "vps", "true")
			if strings.Contains(c.want, "put_back") {
				if rootIn != nil {
					t.Errorf("put back, but root is locked out: %v", rootIn)
				}
				if _, err := e.s.Resume(context.Background(), run.ID); err != nil {
					t.Fatal(err)
				}
				run = e.wait(run.ID, 5*time.Minute)
				e.must(run, RunDone)
			}
			if err := e.ssh("vps", "sudo -n true"); err != nil {
				t.Error(err)
			}
		})
	}
}

// ferrybox stops while the server is at a step, and a new one takes over.
func TestRealRestart(t *testing.T) {
	for _, c := range []struct{ point, want string }{
		{"following user", RunDone},
		{"after start sshd", RunFailed},
	} {
		t.Run(c.point, func(t *testing.T) {
			t.Parallel()
			killed := false
			e, _ := realEnv(t, small, func(s *Service) {
				s.guardSeconds = 40
				s.hook = func(p string) error {
					if p == c.point && !killed {
						killed = true
						return errHalt
					}
					return nil
				}
			})
			e.look("vps")
			id := e.begin("vps", req(pluginUser, pluginSSHD)).ID
			e.wait(id, 2*time.Minute)
			e.restart()
			run := e.wait(id, 5*time.Minute)
			e.must(run, c.want)
			if c.want == RunFailed {
				if run.Steps[1].State != StepPutBack {
					t.Errorf("%s: %s", states(run), run.Error)
				}
				if err := e.ssh("vps", "true"); err != nil {
					t.Errorf("locked out: %v", err)
				}
			}
		})
	}
}

// The server restarts before it got ferrybox's word: everything is back.
func TestRealReboot(t *testing.T) {
	t.Parallel()
	var b *box
	down := false
	e, b := realEnv(t, small, func(s *Service) {
		s.guardSeconds = 60
		s.hook = func(p string) error {
			if p == "guard state sshd" && !down {
				down = true
				if out, err := docker(nil, "restart", "-t", "5", b.name); err != nil {
					t.Errorf("restart: %v %s", err, out)
				}
			}
			return nil
		}
	})
	e.look("vps")
	run := e.wait(e.begin("vps", req(pluginUser, pluginSSHD)).ID, 6*time.Minute)
	if got := states(run); got != "failed: user=done sshd=put_back" {
		e.must(run, RunFailed)
		t.Errorf("%s: %s", got, run.Error)
	}
	if err := e.ssh("vps", "true"); err != nil {
		t.Errorf("locked out: %v", err)
	}
}

// The new user's key stops working right after the change: the server undoes
// it at ferrybox's word.
func TestRealProofFails(t *testing.T) {
	t.Parallel()
	var b *box
	e, b := realEnv(t, small, func(s *Service) {
		s.guardSeconds = 60
		s.hook = func(p string) error {
			if p == "guard state sshd" {
				b.sh("mv /home/deploy/.ssh /home/deploy/.gone 2>/dev/null || :")
			}
			return nil
		}
	})
	e.look("vps")
	run := e.wait(e.begin("vps", req(pluginUser, pluginSSHD)).ID, 4*time.Minute)
	if got := states(run); got != "failed: user=done sshd=put_back" || !strings.Contains(run.Error, "a new login as deploy did not work") {
		t.Errorf("%s: %s", got, run.Error)
	}
	if err := e.ssh("vps", "true"); err != nil {
		t.Errorf("locked out: %v", err)
	}
	if now := e.options("vps"); !strings.Contains(now, "User root") {
		t.Errorf("the host entry changed: %s", now)
	}
}

func TestRealJumpAndOwnConfig(t *testing.T) {
	t.Parallel()
	needImage(t, small)
	e := newEnv(t, quiet)
	line, options := e.root()
	network := fmt.Sprintf("ferrybox-setup-test-net-%s-%d", runTag, seq.Add(1))
	if out, err := docker(nil, "network", "create", network); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Cleanup(func() { docker(nil, "network", "rm", network) })
	jump := newBox(t, small, line, "--network", network)
	target := newBox(t, small, line, "--network", network)
	e.trust(jump, "[127.0.0.1]:"+jump.port)
	e.trust(target, target.name)
	login := "\n  " + strings.Join(options, "\n  ")
	e.config("Host jump\n  HostName 127.0.0.1\n  Port " + jump.port + login + "\n\nHost inner\n  HostName " + target.name + "\n  ProxyJump jump" + login + "\n")
	was, _ := os.ReadFile(e.path("config"))
	e.look("inner")
	run := e.wait(e.begin("inner", req(pluginUser, pluginFirewall, pluginSSHD)).ID, 5*time.Minute)
	e.must(run, RunDone)
	if run.After.HostEntry != EntryShown || !strings.Contains(run.After.Lines, "User deploy") {
		t.Errorf("after: %+v", run.After)
	}
	if is, _ := os.ReadFile(e.path("config")); !bytes.Equal(is, was) {
		t.Error("the user's own config was edited")
	}
	if err := e.ssh("inner", "true"); err == nil {
		t.Error("root still gets in")
	}
	// With the lines that were shown it works.
	e.config("Host jump\n  HostName 127.0.0.1\n  Port " + jump.port + login + "\n\nHost inner\n  HostName " + target.name + "\n  ProxyJump jump\n  " +
		strings.ReplaceAll(run.After.Lines, "\n", "\n  ") + "\n")
	if err := e.ssh("inner", "sudo -n true"); err != nil {
		t.Errorf("the lines shown do not work: %v", err)
	}
}

// Logins that are not root's: sudo that asks for a password is refused, and
// one that does not is used.
func TestRealSudo(t *testing.T) {
	t.Parallel()
	e, b := realEnv(t, small, quiet)
	b.sh(`useradd -m -s /bin/bash ana && usermod -aG sudo ana && mkdir -p /home/ana/.ssh && cp /root/.ssh/authorized_keys /home/ana/.ssh/ && chown -R ana: /home/ana/.ssh`)
	lines := strings.Split(e.options("vps"), "\n")
	for i := range lines {
		if strings.HasPrefix(lines[i], "User ") {
			lines[i] = "User ana"
		}
	}
	e.alias("vps", lines...)
	l := e.look("vps")
	if l.Root || l.Sudo != "password" || l.User != "ana" || l.SSH.RootLogin != "" || l.Firewall != "unknown" {
		t.Errorf("%+v", l)
	}
	r := req(pluginSSHD)
	r.Key = "" // the one the host has
	if p := e.plan(r); len(p.Problems) != 1 || !strings.Contains(p.Problems[0], "NOPASSWD") {
		t.Errorf("%q", p.Problems)
	}
	b.sh(`echo 'ana ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/ana`)
	if l = e.look("vps"); l.Sudo != "free" || l.SSH.RootLogin == "" || l.Firewall != "none" {
		t.Errorf("%+v", l)
	}
	run := e.wait(e.begin("vps", r).ID, 3*time.Minute)
	e.must(run, RunDone)
	if err := e.ssh("vps", "sudo -n true"); err != nil {
		t.Error(err)
	}
	if err := e.ssh("-l", "root", "vps", "true"); err == nil {
		t.Error("root still gets in")
	}
}

// A new server that only has a password: ssh's question goes to the user,
// and the password nowhere else.
func TestRealPassword(t *testing.T) {
	t.Parallel()
	e, b := realEnv(t, small, quiet)
	secret := "pw-" + rand.Text()
	if out, err := docker([]byte("root:"+secret+"\n"), "exec", "-i", b.name, "chpasswd"); err != nil {
		t.Fatal(err, out)
	}
	b.sh(`rm /root/.ssh/authorized_keys; printf 'PermitRootLogin yes\nPasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/10-provider.conf; systemctl restart ssh`)
	e.alias("vps", "HostName 127.0.0.1", "Port "+b.port, "User root", "IdentitiesOnly yes", "IdentityAgent none", "IdentityFile "+e.path("nothing"))
	asked := atomic.Int64{}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				for _, p := range e.ask.Prompts() {
					if e.ask.Answer(p.ID, []byte(secret), false) == nil {
						asked.Add(1)
					}
				}
			}
		}
	}()
	l := e.look("vps")
	if !l.New || !l.SSH.PasswordLogin || l.SSH.RootLogin != "yes" {
		t.Errorf("%+v", l)
	}
	run := e.wait(e.begin("vps", req(pluginUser, pluginSSHD)).ID, 4*time.Minute)
	e.must(run, RunDone)
	if n := asked.Load(); n != 2 { // the look's login and the run's
		t.Errorf("asked %d times", n)
	}
	if err := e.ssh("vps", "sudo -n true"); err != nil {
		t.Error(err)
	}
	if found := b.sh("grep -rlF " + secret + " /var/lib/ferrybox /etc/ferrybox /var/log 2>/dev/null || :"); found != "" {
		t.Errorf("the password is in %s", found)
	}
	filepath.WalkDir(e.dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if text, _ := os.ReadFile(path); bytes.Contains(text, []byte(secret)) {
				t.Errorf("the password is in %s", path)
			}
		}
		return nil
	})
}

func TestRealFullDisk(t *testing.T) {
	t.Parallel()
	fill := rehash(Plugin{ID: "fill", Name: "Fill", Version: "1", OS: []string{"ubuntu", "debian"}, Files: []File{
		{"check.sh", "exit 1\n"}, {"install.sh", "echo filling\ncat /dev/zero > /var/lib/ferrybox/fill\necho $?\nexit 3\n"}, {"plugin.json", "{}"}}})
	e, b := realEnv(t, small, func(s *Service) { s.Plugins = []Plugin{fill} }, "--tmpfs", "/var/lib/ferrybox:size=130m,mode=700")
	e.look("vps")
	// The disk gets full while the step runs: its end is still known.
	run := e.wait(e.begin("vps", req("fill")).ID, 3*time.Minute)
	e.must(run, RunFailed)
	if !strings.Contains(run.Error, "its script ended with an error (3)") {
		t.Error(run.Error)
	}
	// It is full before: nothing starts.
	if _, err := e.s.Resume(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	run = e.wait(run.ID, 3*time.Minute)
	if run.State != RunFailed || !strings.Contains(run.Error, "disk is nearly full") {
		t.Errorf("%s: %s", states(run), run.Error)
	}
	b.sh("rm /var/lib/ferrybox/fill")
}

func TestRealUnits(t *testing.T) {
	t.Parallel()
	slow := rehash(Plugin{ID: "slow", Name: "Slow", Version: "1", OS: []string{"ubuntu", "debian"}, Files: []File{
		{"check.sh", "exit 1\n"}, {"install.sh", "echo began\nprintf '\\033[31mred\\033[0m\\n'\nsleep 12\necho ended >> /root/ran\n"}, {"plugin.json", "{}"}}})
	e, b := realEnv(t, small, func(s *Service) { s.Plugins = []Plugin{slow} })
	e.look("vps")
	id := e.begin("vps", req("slow")).ID
	for end := time.Now().Add(time.Minute); !strings.Contains(e.logText(id, "slow"), "red"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no log")
		}
	}
	// Another ferrybox (another computer's) starts something meanwhile.
	remote := e.s.remote()
	ses, err := openSession(context.Background(), remote, "vps")
	if err != nil {
		t.Fatal(err)
	}
	defer ses.Close()
	other := &sshServer{session: ses}
	if got, err := other.start(context.Background(), unitOf{"ffffffffffff", "slow", 1}, slow, nil, ""); err != nil || got.word != "busy" {
		t.Errorf("a second setup: %+v %v", got, err)
	}
	// The same start again changes nothing.
	if got, err := other.start(context.Background(), unitOf{id, "slow", 1}, slow, nil, ""); err != nil || got.word != "started" {
		t.Errorf("the same start: %+v %v", got, err)
	}
	b.cut()
	if _, _, err := ses.do(context.Background(), "echo x", 5*time.Second); !isLost(err) {
		t.Errorf("a cut login answers: %v", err)
	}
	if _, err := e.s.Cancel(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	run := e.wait(id, 2*time.Minute)
	if run.State != RunCancelled && run.State != RunDone {
		t.Errorf("%s: %s", states(run), run.Error)
	}
	if run.State == RunCancelled {
		if _, err := e.s.Resume(context.Background(), id); err != nil && !errors.Is(err, errConflict) {
			t.Fatal(err)
		}
		run = e.wait(id, 2*time.Minute)
	}
	e.must(run, RunDone)
	if got := b.sh("cat /root/ran"); got != "ended" {
		t.Errorf("it ran more than once: %q", got)
	}
	if got := e.logText(id, "slow"); strings.Contains(got, "\x1b") || strings.Count(got, "began\nred\n") != 1 {
		t.Errorf("log: %q", got)
	}
}
