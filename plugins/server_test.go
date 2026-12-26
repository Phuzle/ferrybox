package plugins

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The plugins run here against local containers with systemd and sshd, one
// image for each supported system. Images are made on first use and kept:
// docker image ls 'ferrybox-setup-test-*'. Nothing here starts Docker.

//go:embed testdata/Dockerfile
var dockerfile []byte

var systems = []string{"ubuntu:22.04", "ubuntu:24.04", "ubuntu:26.04", "debian:12", "debian:13"}

// mirror has Docker Hub's official images too, and needs no login.
const mirror = "public.ecr.aws/docker/library/"

func docker(args ...string) (string, error) {
	return dockerIn(nil, args...)
}

func dockerIn(stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func needDocker(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("plugins on containers: not in -short")
	}
	if os.Getenv("FERRYBOX_NO_DOCKER") == "1" {
		t.Skip("FERRYBOX_NO_DOCKER=1")
	}
	for _, tool := range []string{"docker", "ssh", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s here: the plugins were not run", tool)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}} {{.OSType}}").CombinedOutput(); err != nil {
		t.Skipf("docker does not answer, so the plugins were not run: %v %s", err, bytes.TrimSpace(out))
	} else if !strings.Contains(string(out), "linux") {
		t.Skipf("docker runs no linux containers here: %s", out)
	}
}

type image struct {
	once sync.Once
	name string
	err  error
}

var images = func() map[string]*image {
	m := map[string]*image{}
	for _, s := range systems {
		m[s] = &image{}
	}
	return m
}()

// needImage makes the system's image if it is not there.
func needImage(t *testing.T, system string) string {
	t.Helper()
	im := images[system]
	im.once.Do(func() {
		sum := sha256.Sum256(dockerfile)
		im.name = "ferrybox-setup-test-" + strings.ReplaceAll(system, ":", "-") + ":" + hex.EncodeToString(sum[:6])
		if _, err := docker("image", "inspect", im.name); err == nil {
			return
		}
		began := time.Now()
		var errs []error
		for try := range 3 {
			base := system
			if try%2 == 1 { // Docker Hub refuses pulls without a login when an address had too many
				base = mirror + system
			}
			out, err := dockerIn(dockerfile, "build", "-q", "-t", im.name, "--build-arg", "BASE="+base, "-")
			if err == nil {
				t.Logf("made the image %s in %s", im.name, time.Since(began).Round(time.Second))
				return
			}
			errs = append(errs, fmt.Errorf("from %s: %w\n%s", base, err, out))
		}
		im.err = errors.Join(errs...)
	})
	if im.err != nil {
		t.Fatalf("can't make the image for %s: %v", system, im.err)
	}
	return im.name
}

// atOnce is how many servers may run at the same time. They mostly wait, so it
// is no matter of cores; but each systemd takes some of the kernel's few
// inotify instances, and without them the next one does not start.
const atOnce = 8

// TestMain sets it for the parallel tests, unless -parallel says otherwise.
func TestMain(m *testing.M) {
	flag.Parse()
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "test.parallel" })
	if !set {
		flag.Set("test.parallel", strconv.Itoa(atOnce))
	}
	os.Exit(m.Run())
}

var runTag = func() string {
	b := make([]byte, 3)
	rand.Read(b)
	return fmt.Sprintf("%d-%s", os.Getpid(), hex.EncodeToString(b))
}()

var seq atomic.Int64

// server is a container that behaves like a new server.
type server struct {
	t      *testing.T
	system string
	name   string
	port   string // sshd's, on 127.0.0.1
	key    string // root's private key file
	pub    string
}

// onAll runs a test on a new server of each system.
func onAll(t *testing.T, test func(t *testing.T, s *server)) {
	t.Helper()
	on(t, systems, test)
}

// onSome is onAll for what hardly differs between the systems: the oldest and
// the newest one, or all with FERRYBOX_SETUP_ALL_TESTS=1.
func onSome(t *testing.T, test func(t *testing.T, s *server)) {
	t.Helper()
	some := []string{systems[0], systems[len(systems)-1]}
	if os.Getenv("FERRYBOX_SETUP_ALL_TESTS") == "1" {
		some = systems
	}
	on(t, some, test)
}

func on(t *testing.T, systems []string, test func(t *testing.T, s *server)) {
	t.Helper()
	needDocker(t)
	t.Parallel()
	for _, system := range systems {
		t.Run(strings.ReplaceAll(system, ":", "-"), func(t *testing.T) {
			t.Parallel()
			test(t, newServer(t, system))
		})
	}
}

func newServer(t *testing.T, system string, more ...string) *server {
	t.Helper()
	img := needImage(t, system)
	s := &server{t: t, system: system, name: fmt.Sprintf("ferrybox-setup-test-%s-%d", runTag, seq.Add(1))}
	run := func(rights ...string) (string, error) {
		args := append([]string{"run", "-d", "--pull", "never", "--name", s.name, "--cgroupns=private",
			"--tmpfs", "/run", "--tmpfs", "/run/lock", "--tmpfs", "/tmp", "-p", "127.0.0.1::22"}, rights...)
		return docker(append(append(args, more...), img)...)
	}
	t.Cleanup(func() { docker("rm", "-f", "-v", s.name) })
	// systemd needs its cgroups writable, ufw the network's rights. Before
	// Docker 28 only --privileged gives the first.
	out, err := run("--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined", "--security-opt", "writable-cgroups=true",
		"--cap-add", "SYS_ADMIN", "--cap-add", "NET_ADMIN", "--cap-add", "NET_RAW")
	if err != nil {
		docker("rm", "-f", "-v", s.name)
		if out2, err := run("--privileged"); err != nil {
			t.Fatalf("docker run: %v\n%s\n%s", err, out, out2)
		}
	}
	s.key, s.pub = newKey(t)
	s.up()
	s.sh("cat > /root/.ssh/authorized_keys <<'END'\n" + s.pub + "\nEND\nchmod 600 /root/.ssh/authorized_keys")
	s.copyPlugins()
	return s
}

// up waits until systemd has started everything and sshd answers.
func (s *server) up() {
	s.t.Helper()
	again := time.Now().Add(5 * time.Minute)
	for {
		ended := false
		s.wait(90*time.Second, "the server to start", func() bool {
			out, err := docker("exec", s.name, "systemctl", "is-system-running")
			if err != nil {
				state, _ := docker("inspect", "-f", "{{.State.Status}}", s.name)
				ended = strings.HasPrefix(state, "exited")
			}
			return ended || strings.HasPrefix(out, "running") || strings.HasPrefix(out, "degraded")
		})
		if !ended {
			break
		}
		// systemd ends at once, and says nothing, if the kernel has no inotify
		// instance left for it: other tests' servers have them all. It starts
		// when some of those are gone.
		if time.Now().After(again) {
			s.t.Fatal("the server ends as soon as it is started: is fs.inotify.max_user_instances used up?")
		}
		time.Sleep(5 * time.Second)
		if out, err := docker("start", s.name); err != nil {
			s.t.Fatalf("docker start: %v\n%s", err, out)
		}
	}
	out, err := docker("port", s.name, "22/tcp")
	_, port, ok := strings.Cut(strings.TrimSpace(strings.SplitN(out, "\n", 2)[0]), ":")
	if err != nil || !ok {
		s.t.Fatalf("docker port: %v %s", err, out)
	}
	s.port = port
	// Docker in a VM forwards the port a moment after sshd listens.
	s.wait(30*time.Second, "sshd to answer", func() bool {
		conn, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 2*time.Second)
		if err != nil {
			return false
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		b := make([]byte, 4)
		_, err = io.ReadFull(conn, b)
		return err == nil && string(b) == "SSH-"
	})
}

// copyPlugins puts every plugin's files where a run would, in its own folder.
func (s *server) copyPlugins() {
	s.t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, p := range All() {
		for _, f := range p.Files() {
			data := p.File(f)
			if err := w.WriteHeader(&tar.Header{Name: p.ID + "/" + f, Mode: 0o600, Size: int64(len(data))}); err != nil {
				s.t.Fatal(err)
			}
			w.Write(data)
		}
	}
	w.Close()
	if out, err := dockerIn(b.Bytes(), "exec", "-i", s.name, "sh", "-c", "umask 077; mkdir -p /srv/plugins && tar x -C /srv/plugins"); err != nil {
		s.t.Fatalf("copying the plugins: %v\n%s", err, out)
	}
}

// try runs a shell script as root and returns its output and exit status.
func (s *server) try(script string, env ...string) (string, int) {
	s.t.Helper()
	args := []string{"exec"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	out, err := docker(append(args, s.name, "sh", "-c", script)...)
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		s.t.Fatalf("docker exec: %v\n%s", err, out)
	}
	if exit != nil {
		return out, exit.ExitCode()
	}
	return out, 0
}

// sh runs a script that must work.
func (s *server) sh(script string, env ...string) string {
	s.t.Helper()
	out, code := s.try(script, env...)
	if code != 0 {
		s.t.Fatalf("%s: exit %d\n%s", script, code, out)
	}
	return strings.TrimSpace(out)
}

func (s *server) check(id string, want int, env ...string) string {
	s.t.Helper()
	return s.script(id, "check.sh", want, env...)
}

func (s *server) install(id string, want int, env ...string) string {
	s.t.Helper()
	return s.script(id, "install.sh", want, env...)
}

func (s *server) script(id, name string, want int, env ...string) string {
	s.t.Helper()
	out, code := s.try("sh /srv/plugins/"+id+"/"+name, env...)
	if code != want {
		s.t.Fatalf("%s/%s: exit %d, want %d\n%s", id, name, code, want, out)
	}
	return out
}

// guard asks lib/guard.sh and returns its answer, without "ferrybox:".
func (s *server) guard(cmd, id string) (string, int) {
	s.t.Helper()
	out, code := s.try("sh /srv/plugins/sshd/lib/guard.sh " + cmd + " " + id)
	return strings.TrimPrefix(strings.TrimSpace(out), "ferrybox:"), code
}

func (s *server) wait(limit time.Duration, what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(limit); !ok(); time.Sleep(300 * time.Millisecond) {
		if time.Now().After(end) {
			logs, _ := docker("logs", "--tail", "20", s.name)
			journal, _ := docker("exec", s.name, "journalctl", "-n", "60", "--no-pager")
			s.t.Fatalf("waited %s for %s\n%s\n%s", limit, what, logs, journal)
		}
	}
}

// waitState waits until the guard's answer starts with want.
func (s *server) waitState(id, want string, limit time.Duration) {
	s.t.Helper()
	last := ""
	s.wait(limit, "the guard "+id+" to be "+want, func() bool {
		last, _ = s.guard("state", id)
		return strings.HasPrefix(last, want)
	})
}

// etc is a fingerprint of what the scripts may change: every file in /etc and
// a few other places, with its mode, owner and content, and the firewall. ufw
// leaves its own chains there when it is turned off, but empty.
func (s *server) etc() string {
	s.t.Helper()
	return s.sh(`cd / && { find etc root home var/lib/ferrybox usr/local -printf '%p %m %u %g %l\n'
			find etc root home var/lib/ferrybox usr/local -type f -exec sha256sum {} +; } 2>/dev/null |
			grep -Ev '(^|  )(etc/(\.pwd\.lock|hosts|resolv\.conf|ld\.so\.cache|mtab)|root/\.cache.*)( |$)' | sort
		for t in iptables ip6tables; do $t-save | sed "s/\[.*//; /^[#*]/d; /^COMMIT/d; /^:[A-Z]* ACCEPT/d; /^:ufw/d; /^-A [A-Z]* -j ufw/d; s/^/$t /" | sort; done
		grep -v "$(hostname -i)" /etc/hosts # docker writes the address anew at each start
		ufw status verbose; systemctl list-unit-files --state=enabled --no-legend | sort`)
}

// same fails with the lines that differ.
func (s *server) same(what, before, after string) {
	s.t.Helper()
	if before == after {
		return
	}
	count := map[string]int{}
	for _, l := range strings.Split(after, "\n") {
		count[l]++
	}
	for _, l := range strings.Split(before, "\n") {
		count[l]--
	}
	var diff []string
	for l, n := range count {
		if n != 0 {
			diff = append(diff, fmt.Sprintf("%+d %s", n, l))
		}
	}
	if len(diff) == 0 { // the same lines in another order
		return
	}
	slices.SortFunc(diff, func(a, b string) int { return strings.Compare(a[3:], b[3:]) })
	s.t.Fatalf("%s changed something:\n%s", what, strings.Join(diff, "\n"))
}

// done runs check (not done, reads only), install, check (done), and install
// once more, which must change nothing.
func (s *server) done(id string, env ...string) string {
	s.t.Helper()
	before := s.etc()
	s.check(id, 1, env...)
	s.same(id+"/check.sh", before, s.etc())
	out := s.install(id, 0, env...)
	s.again(id, env...)
	return out
}

func (s *server) again(id string, env ...string) {
	s.t.Helper()
	before := s.etc()
	s.check(id, 0, env...)
	s.same(id+"/check.sh", before, s.etc())
	s.install(id, 0, env...)
	s.same("a second "+id+"/install.sh", before, s.etc())
}

// ssh logs in from this computer with one key and nothing of the user's own.
func (s *server) sshCmd(user, key string, args ...string) *exec.Cmd {
	return exec.Command("ssh", append([]string{"-F", "none", "-p", s.port, "-i", key, "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ControlPath=none", "-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null", "-o", "GlobalKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", user + "@127.0.0.1"}, args...)...)
}

func (s *server) ssh(user, key string, args ...string) (string, error) {
	out, err := s.sshCmd(user, key, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// connection is SSH_CONNECTION as the server shows it, in a real login.
func (s *server) connection() string {
	s.t.Helper()
	out, err := s.ssh("root", s.key, "echo $SSH_CONNECTION")
	if err != nil {
		s.t.Fatalf("ssh as root: %v\n%s", err, out)
	}
	return "FB_SSH_CONNECTION=" + out
}

// newKey makes a throwaway key.
func newKey(t *testing.T) (private, public string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test key", "-f", path).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, err := os.ReadFile(path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return path, strings.TrimSpace(string(pub))
}
