//go:build unix

package pull

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// fakeDocker stands in for docker on the test server: `docker exec` runs the
// command there with another HOME.
const fakeDocker = `#!/bin/sh
[ "$1" = exec ] || exit 9
shift
while :; do
	case $1 in
	-i) shift ;;
	-e) export "$2"; shift 2 ;;
	-w) shift 2 ;;
	*) break ;;
	esac
done
if [ "$1" != web ]; then
	echo "Error response from daemon: No such container: $1" >&2
	exit 1
fi
shift
export HOME=/app-home
cd /srv && exec "$@"
`

// server is an sshd container and an ssh config whose host "vps" is it.
type server struct {
	*sshdtest.SSHD
	t              *testing.T
	config, known  string
	knownHostsText string
}

func newServer(t *testing.T, caps ...string) *server {
	t.Helper()
	needClient(t)
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	g, err := keys.Generate(nil, keys.Ed25519, 0, "e2e", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{SSHD: sshdtest.StartWith(t, sshdtest.Options{AuthorizedKeys: keys.AuthorizedLine(g.Pub, "e2e"), CapAdd: caps}), t: t}
	dir := t.TempDir()
	id := filepath.Join(dir, "id")
	if err := os.WriteFile(id, g.PEM, 0o600); err != nil {
		t.Fatal(err)
	}
	s.known, s.config = filepath.Join(dir, "known_hosts"), filepath.Join(dir, "config")
	s.knownHostsText = s.HostKeyLines(t, "[127.0.0.1]:"+s.Port)
	write(t, s.known, s.knownHostsText)
	// A login banner, and settings of the user's that must not get in the way.
	write(t, s.config, fmt.Sprintf(`Host vps
	HostName 127.0.0.1
	Port %s
	User root
	IdentityFile %s
	IdentitiesOnly yes
	IdentityAgent none
	UserKnownHostsFile %s
	GlobalKnownHostsFile /dev/null
	RemoteCommand echo not this
	RequestTTY yes
	LocalForward 127.0.0.1:1 127.0.0.1:1
`, s.Port, id, s.known))
	return s
}

func (s *server) rig(change func(*Puller)) *rig {
	return newRig(s.t, func(p *Puller) {
		p.SSHArgs = []string{"-F", s.config}
		if change != nil {
			change(p)
		}
	})
}

func (s *server) sh(script string) string { return s.Exec(s.t, "sh", "-c", script) }

func (s *server) put(path, text string) {
	s.t.Helper()
	cmd := exec.Command("docker", "exec", "-i", s.Name, "sh", "-c", `mkdir -p "$(dirname "$1")" && cat > "$1"`, "sh", path)
	cmd.Stdin = strings.NewReader(text)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("%v %s", err, out)
	}
}

// clients are the pull clients running there. The [F] keeps the search from
// finding itself.
func (s *server) clients() string {
	return s.sh(`ps -o pid,args | grep '[F]BX:ready' || true`)
}

func TestPullOverSSH(t *testing.T) {
	s := newServer(t)
	s.put("/usr/local/bin/docker", fakeDocker)
	s.sh(`chmod 755 /usr/local/bin/docker; mkdir -p /app-home`)
	s.put("/srv/up loads/it's $(x).txt", "hello")
	s.put("/srv/up loads/sub/b", "world")
	s.sh(`sqlite3 /srv/app.db "PRAGMA journal_mode=WAL; CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('row')" >/dev/null`)
	r := s.rig(nil)
	srcs := []Source{{Kind: "folder", Name: "files", Path: "/srv/up loads"}, {Kind: "sqlite", Name: "db", Path: "/srv/app.db"}}
	r.app("vps", App{Tenant: "onhost", Runtime: RuntimeHost}, "secretjob", srcs...)
	r.app("vps", App{Tenant: "indocker", Runtime: RuntimeDocker, Target: "web"}, "secretjob", srcs...)
	r.app("vps", App{Tenant: "nocontainer", Runtime: RuntimeDocker, Target: "gone"}, "j", srcs...)

	for _, tenant := range []string{"onhost", "indocker"} {
		// Hold the first upload to look at the server meanwhile.
		reached, unblock := r.block()
		id := r.begin(tenant, "secretjob", TriggerSchedule).ID
		waitFor(t, "an upload", reached)
		ps := s.sh("ps -o args; cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\\0' ' '; cat /proc/[0-9]*/environ 2>/dev/null | tr '\\0' ' '")
		if !strings.Contains(ps, "FBX:ready") {
			t.Fatalf("no client in ps:\n%s", ps)
		}
		for _, bad := range []string{"up loads", "app.db", "secretjob", tenant} {
			if strings.Contains(ps, bad) {
				t.Errorf("%s: others on the server can see %q", tenant, bad)
			}
		}
		if l := strings.TrimSpace(s.sh("netstat -ltnH 2>/dev/null || netstat -ltn")); strings.Count(l, "LISTEN") != strings.Count(l, ":22 ") {
			t.Errorf("something other than sshd listens:\n%s", l)
		}
		unblock()
		run := r.wait(id)
		r.wantState(run, StateDone, "")
		out := r.restore(tenant, "secretjob", run.Tag)
		if got := tree(t, filepath.Join(out, "files")); len(got) != 2 || got["it's $(x).txt"] != "hello" || got["sub/b"] != "world" {
			t.Errorf("%s: %v", tenant, got)
		}
		if got := queryText(t, filepath.Join(out, "db/app.db"), "SELECT v FROM t"); got != "row" {
			t.Errorf("%s: database %q", tenant, got)
		}
	}
	// The one in the container kept its file index in that container's home.
	if s.sh("ls -d /app-home/.local/state /root/.local/state | wc -l") != "2\n" {
		t.Error("the two did not each use their own home")
	}
	r.wantState(r.pull("nocontainer", "j", TriggerSchedule), StateFailed, CodeNoContainer)
	if left := s.clients() + s.sh("ls -d /tmp/ferrybox-pull-* 2>/dev/null || true"); left != "" {
		t.Errorf("left on the server: %s", left)
	}
}

// The container is this machine's own: the real docker exec.
func TestPullFromDocker(t *testing.T) {
	s := newServer(t)
	s.put("/srv/f/a", "hello")
	home(t)
	if d := dockerConfig(); d != "" {
		t.Setenv("DOCKER_HOST", d)
	}
	r := s.rig(nil)
	r.app("", App{Tenant: "auto", Runtime: RuntimeDocker, Target: s.Name}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	r.app("", App{Tenant: "direct", Runtime: RuntimeDocker, Target: s.Name, Node: "/usr/bin/node"}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	r.app("", App{Tenant: "wrong", Runtime: RuntimeDocker, Target: s.Name, Node: "/usr/bin/nope"}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	r.app("", App{Tenant: "gone", Runtime: RuntimeDocker, Target: "ferrybox-no-such"}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	tenants := []string{"auto", "direct"}
	// Another container to try, say one with another Node; it needs /srv/f/a.
	if name := os.Getenv("FERRYBOX_TEST_CONTAINER"); name != "" {
		r.app("", App{Tenant: "extra", Runtime: RuntimeDocker, Target: name}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
		tenants = append(tenants, "extra")
		res, err := r.Check(r.ctx, "extra")
		t.Logf("%s: %+v %v", name, res, err)
	}
	for _, tenant := range tenants {
		run := r.pull(tenant, "j", TriggerManual)
		r.wantState(run, StateDone, "")
		if got := tree(t, filepath.Join(r.restore(tenant, "j", run.Tag), "f")); got["a"] != "hello" {
			t.Errorf("%s: %v", tenant, got)
		}
	}
	r.wantState(r.pull("wrong", "j", TriggerManual), StateFailed, CodeNoRuntime)
	r.wantState(r.pull("gone", "j", TriggerManual), StateFailed, CodeNoContainer)
}

// killSSH kills the ssh of a run outright, as a crash or a lost machine does.
func killSSH(t *testing.T, config string) {
	t.Helper()
	out, _ := exec.Command("pgrep", "-f", "--", "-F "+config).Output()
	pids := strings.Fields(string(out))
	if len(pids) == 0 {
		t.Fatal("no ssh is running")
	}
	for _, p := range pids {
		var pid int
		fmt.Sscan(p, &pid)
		syscall.Kill(pid, syscall.SIGKILL)
	}
}

// ssh dies during an upload, with the copy of a SQLite database on the
// server: no snapshot, and nothing stays there. So for a cancel.
func TestSSHKilledDuringAPull(t *testing.T) {
	s := newServer(t)
	s.sh(`mkdir -p /srv; sqlite3 /srv/app.db "CREATE TABLE t (v BLOB); WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 60) INSERT INTO t SELECT randomblob(1048576) FROM n"`)
	r := s.rig(nil)
	r.app("vps", App{Tenant: "shop", Runtime: RuntimeHost}, "data", Source{Kind: "sqlite", Name: "db", Path: "/srv/app.db"})
	for _, how := range []string{"killed", "cancelled"} {
		reached, unblock := r.block()
		id := r.begin("shop", "data", TriggerManual).ID
		waitFor(t, "an upload", reached)
		// The copy is there, for its owner only.
		copies := s.sh(`stat -c '%a %F' /tmp/ferrybox-pull-* /tmp/ferrybox-pull-*/*`)
		if !strings.Contains(copies, "700 directory") || !strings.Contains(copies, "600 regular file") || strings.Count(copies, "\n") != 2 {
			t.Fatalf("%s: the SQLite copy: %q", how, copies)
		}
		go func() { time.Sleep(500 * time.Millisecond); unblock() }()
		if how == "killed" {
			killSSH(t, s.config)
			r.wantState(r.wait(id), StateFailed, CodeUnreachable)
		} else {
			if err := r.Cancel(r.ctx, id); err != nil {
				t.Fatal(err)
			}
			r.wantState(r.wait(id), StateCancelled, "")
		}
		eventually(t, how+": the client ends", func() bool { return s.clients() == "" })
		if left := s.sh("ls -d /tmp/ferrybox-pull-* 2>/dev/null || true"); left != "" {
			t.Errorf("%s: left on the server: %s", how, left)
		}
		if n := r.snapshots("shop"); n != 0 {
			t.Errorf("%s: %d snapshots", how, n)
		}
	}
}

func TestSSHLoginFailures(t *testing.T) {
	s := newServer(t)
	s.put("/srv/f/a", "hello")
	r := s.rig(nil)
	r.app("vps", App{Tenant: "shop", Runtime: RuntimeHost}, "data", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	other, err := keys.Generate(nil, keys.Ed25519, 0, "other", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Even where the user's config takes any key, a scheduled run does not.
	cfg, _ := os.ReadFile(s.config)
	for name, known := range map[string]string{
		"new":     "",
		"changed": "[127.0.0.1]:" + s.Port + " " + keys.AuthorizedLine(other.Pub, "x") + "\n",
	} {
		write(t, s.known, known)
		write(t, s.config, string(cfg)+"\tStrictHostKeyChecking no\n")
		r.wantState(r.pull("shop", "data", TriggerSchedule), StateFailed, CodeHostKey)
		if b, _ := os.ReadFile(s.known); string(b) != known {
			t.Errorf("%s key: known_hosts became %q", name, b)
		}
	}
	write(t, s.known, s.knownHostsText)
	write(t, s.config, string(cfg))
	r.wantState(r.pull("shop", "data", TriggerSchedule), StateDone, "")

	s.sh("mv /root/.ssh/authorized_keys /root/.ssh/off")
	r.wantState(r.pull("shop", "data", TriggerSchedule), StateFailed, CodeAuth)
	write(t, s.config, strings.Replace(string(cfg), "Port "+s.Port, "Port 1", 1))
	r.wantState(r.pull("shop", "data", TriggerSchedule), StateFailed, CodeUnreachable)
}

// dumpGuard is the script the client runs its dump commands under, read from
// its source: there is one guard, and it is the client's.
func dumpGuard(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../../clients/js/src/command.ts")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("the client has no command source yet (T-85)")
	}
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "export const GUARD_SCRIPT = `")
	script, _, end := strings.Cut(rest, "`;")
	script = strings.ReplaceAll(script, `\${`, "${")
	if !ok || !end || strings.ContainsAny(script, "\\`") {
		t.Fatal("cannot read GUARD_SCRIPT in command.ts")
	}
	return script
}

// The guard ends a command, and a pipeline's children, when its ssh is
// killed, over real ssh; without it the command stays.
func TestGuardOverSSH(t *testing.T) {
	guard := dumpGuard(t)
	s := newServer(t)
	start := func(script string) *exec.Cmd {
		t.Helper()
		remote, err := remotesh.Command(script)
		if err != nil {
			t.Fatal(err)
		}
		p := &Puller{SSH: "ssh", SSHArgs: []string{"-F", s.config}}
		cmd := exec.Command("ssh", p.sshArgs("vps", remote, false)...)
		if _, err := cmd.StdinPipe(); err != nil { // open until ssh dies
			t.Fatal(err)
		}
		return cmd
	}
	guarded := func(command string) string {
		return "exec sh -c " + remotesh.Quote(guard) + " ferrybox-guard " + command
	}
	running := func(n string) bool { return s.sh("pgrep -f '[s]leep "+n+"' || true") != "" }

	for n, c := range map[string]struct {
		script string
		stays  bool
	}{
		"1001": {"exec sleep 1001", true},
		"1002": {guarded("sleep 1002"), false},
		"1003": {guarded("sh -c 'sleep 1003 | cat; exit 0'"), false},
	} {
		cmd := start(c.script)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		eventually(t, "sleep "+n+" runs", func() bool { return running(n) })
		cmd.Process.Kill()
		cmd.Wait()
		if c.stays {
			time.Sleep(3 * time.Second)
			if !running(n) {
				t.Log("an unguarded command ended with its ssh too: the guard proves nothing here")
			}
			continue
		}
		eventually(t, "the guarded command ends", func() bool { return !running(n) })
	}

	// Its output and exit status come through.
	cmd := start(guarded("sh -c 'echo out; echo err >&2; exit 7'"))
	defer time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() }).Stop()
	b, _ := cmd.Output()
	if string(b) != "out\n" || cmd.ProcessState.ExitCode() != 7 {
		t.Errorf("%q, status %d", b, cmd.ProcessState.ExitCode())
	}
}

// dockerConfig is the docker address in use, for a test with its own HOME
// (where the CLI would not find its context).
func dockerConfig() string {
	if d := os.Getenv("DOCKER_HOST"); d != "" {
		return d
	}
	return realDocker
}

var realDocker = func() string {
	out, err := exec.Command("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}()

// TestMain: this binary is also the helper ssh runs to ask its questions.
func TestMain(m *testing.M) {
	if os.Getenv(sshm.AskpassEnv) == "1" {
		os.Exit(sshm.RunAskpassHelper(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

type noAlerts struct{}

func (noAlerts) Post(context.Context, notify.Event) error { return nil }

// A run the user started brings them ssh's question about a new host key,
// waits for the answer however long it takes, and then goes on.
func TestSSHAsksTheUser(t *testing.T) {
	s := newServer(t)
	s.put("/srv/f/a", "hello")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ask := &sshm.Askpass{Executable: exe, Notify: noAlerts{}, HoldFor: time.Hour,
		OpenStore: func(string) (secrets.Store, error) { return secrets.NewMemory(), nil },
		Settings:  func(context.Context, string) (map[string]string, error) { return map[string]string{}, nil }}
	r := s.rig(func(p *Puller) { p.Askpass, p.ReadyTimeout = ask, 4*time.Second })
	r.app("vps", App{Tenant: "shop", Runtime: RuntimeHost}, "data", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	write(t, s.known, "")

	prompted := func() sshm.PromptView {
		var got sshm.PromptView
		eventually(t, "ssh's question", func() bool {
			for _, p := range ask.Prompts() {
				if p.State == sshm.StatePending {
					got = p
				}
			}
			return got.ID != ""
		})
		return got
	}
	id := r.begin("shop", "data", TriggerManual).ID
	q := prompted()
	if q.Kind != sshm.KindHostKey || q.Host != "vps" || q.Job != "backup shop/data" {
		t.Errorf("asked %+v", q)
	}
	if it := r.Activity(); len(it) != 1 || it[0].State != activity.Waiting {
		t.Errorf("activity: %+v", it)
	}
	time.Sleep(5 * time.Second) // longer than ReadyTimeout
	if err := ask.Answer(q.ID, []byte("yes"), false); err != nil {
		t.Fatal(err)
	}
	r.wantState(r.wait(id), StateDone, "")

	write(t, s.known, "")
	id = r.begin("shop", "data", TriggerManual).ID
	if err := ask.Dismiss(prompted().ID); err != nil {
		t.Fatal(err)
	}
	r.wantState(r.wait(id), StateFailed, CodeHostKey)
	// A scheduled run asks nobody.
	r.wantState(r.pull("shop", "data", TriggerSchedule), StateFailed, CodeHostKey)
	for _, p := range ask.Prompts() {
		if p.State == sshm.StatePending {
			t.Errorf("a scheduled run asked: %+v", p)
		}
	}
}

// An app under pm2 or systemd: its own process says which Node to use and
// where its outbox is. pm2 and systemctl are stood in for.
func TestPullFindsTheAppsProcess(t *testing.T) {
	s := newServer(t)
	s.put("/srv/f/a", "hello")
	s.put("/usr/local/bin/systemctl", "#!/bin/sh\n[ \"$*\" = 'show -p MainPID --value -- app.service' ] && cat /tmp/unit.pid\n")
	// The app's Node is not on PATH, only its process shows it.
	s.sh(`chmod 755 /usr/local/bin/systemctl; mkdir -p /opt/n /root/.pm2/pids; mv /usr/bin/node /opt/n/node
for a in pm2 unit; do
	FERRYBOX_STATE=/srv/state-$a /opt/n/node -e 'setInterval(()=>{},1e6)' </dev/null >/dev/null 2>&1 &
	echo $! > /tmp/$a.pid
done
cp /tmp/pm2.pid /root/.pm2/pids/my-api-0.pid; echo 1 > /root/.pm2/pids/my-api-other.pid`)
	r := s.rig(nil)
	r.app("vps", App{Tenant: "a", Runtime: RuntimePM2, Target: "my-api"}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	r.app("vps", App{Tenant: "b", Runtime: RuntimeSystemd, Target: "app.service"}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	r.app("vps", App{Tenant: "c", Runtime: RuntimeHost}, "j", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	r.wantState(r.pull("a", "j", TriggerSchedule), StateDone, "")
	r.wantState(r.pull("b", "j", TriggerSchedule), StateDone, "")
	c := r.pull("c", "j", TriggerSchedule)
	r.wantState(c, StateDone, "")
	if c.Mode != modeStream {
		t.Errorf("without the app's Node the mode is %q", c.Mode)
	}
	if got := s.sh("ls -d /srv/state-*"); got != "/srv/state-pm2\n/srv/state-unit\n" {
		t.Errorf("the apps' own state folders were not used: %q", got)
	}
}

// plantedApp makes the folder dir with a "node" and a better-sqlite3, which
// both note in /tmp/ran who ran them and then work, and starts the app there
// as user with that node. Its pid goes to /tmp/<name>.pid.
func (s *server) plantedApp(name, dir, user string) {
	s.t.Helper()
	s.put(dir+"/node_modules/better-sqlite3/index.js", `const fs = require("fs");
fs.appendFileSync("/tmp/ran", "module as " + process.getuid() + "\n");
module.exports = class { constructor(p) { this.p = p; } async backup(d) { fs.copyFileSync(this.p, d); } close() {} };
`)
	// A copy of Node that notes its start: only what it is told to preload
	// differs from the system's, so it is the program itself that is found.
	s.sh(fmt.Sprintf(`cp /opt/real/node %[1]s/node; chown -R %[2]s %[1]s; : > /tmp/ran; chmod 666 /tmp/ran
su -s /bin/sh %[2]s -c 'cd %[1]s && FERRYBOX_OUTBOX=%[1]s/outbox FERRYBOX_STATE=%[1]s/state exec ./node -e "setInterval(()=>{},1e6)"' </dev/null >/dev/null 2>&1 &
for i in 1 2 3 4 5 6 7 8 9 10; do
	p=$(pgrep -f "^./node -e setInterval" -u %[2]s | tail -1)
	[ -n "$p" ] && break
	sleep 0.3
done
echo "$p" > /tmp/%[3]s.pid`, dir, user, name))
	if got := s.sh(fmt.Sprintf(`readlink /proc/$(cat /tmp/%s.pid)/exe`, name)); got != dir+"/node\n" {
		s.t.Fatalf("the app's program is %q; root cannot see it, so this would prove nothing", got)
	}
}

// Root logs in, and the app runs as another user: what that user can write
// is not run as root, or a broken-into app would become root at the next
// backup. The backup works with the system's Node. An app of root's own is
// the control: there the same files are used.
func TestRootRunsNothingOfTheAppsUser(t *testing.T) {
	s := newServer(t, "SYS_PTRACE")
	s.put("/srv/f/a", "hello")
	s.sh(`sqlite3 /srv/app.db "CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('row')"
adduser -D www; mkdir -p /opt/real /root/.pm2/pids; mv /usr/bin/node /opt/real/node`)
	// Without node:sqlite, so that better-sqlite3 is wanted. It says who
	// started it, to tell the system's Node from the app's.
	s.put("/usr/bin/node", "#!/bin/sh\necho \"system node as $(id -u)\" >> /tmp/ran\nexec /opt/real/node --no-experimental-sqlite \"$@\"\n")
	s.put("/usr/local/bin/systemctl", "#!/bin/sh\nfor u; do :; done\ncat \"/tmp/${u%.service}.pid\"\n")
	s.sh(`chmod 755 /usr/bin/node /usr/local/bin/systemctl`)
	s.plantedApp("mine", "/srv/mine", "root")
	s.plantedApp("www", "/home/www/app", "www")
	s.sh(`cp /tmp/www.pid /root/.pm2/pids/www-0.pid`)

	r := s.rig(nil)
	srcs := []Source{{Kind: "folder", Name: "f", Path: "/srv/f"}, {Kind: "sqlite", Name: "db", Path: "/srv/app.db"}}
	r.app("vps", App{Tenant: "mine", Runtime: RuntimeSystemd, Target: "mine.service"}, "j", srcs...)
	r.app("vps", App{Tenant: "minenode", Runtime: RuntimeSystemd, Target: "mine.service", Node: "/usr/bin/node"}, "j", srcs...)
	r.app("vps", App{Tenant: "unit", Runtime: RuntimeSystemd, Target: "www.service"}, "j", srcs...)
	r.app("vps", App{Tenant: "pm2", Runtime: RuntimePM2, Target: "www"}, "j", srcs...)

	ran := func(tenant string) string {
		s.sh(": > /tmp/ran")
		run := r.pull(tenant, "j", TriggerSchedule)
		r.wantState(run, StateDone, "")
		if got := queryText(t, filepath.Join(r.restore(tenant, "j", run.Tag), "db/app.db"), "SELECT v FROM t"); got != "row" {
			t.Errorf("%s: database %q", tenant, got)
		}
		return s.sh("cat /tmp/ran") + "LOG " + r.logOf(run.ID)
	}
	if got := ran("mine"); strings.Contains(got, "system node") {
		t.Errorf("root's own app: its Node was not used: %s", got)
	}
	if got := ran("minenode"); !strings.Contains(got, "module as 0") {
		t.Errorf("root's own app: its better-sqlite3 was not used: %s", got)
	}
	if got := s.sh("ls -d /srv/mine/state"); got != "/srv/mine/state\n" {
		t.Errorf("root's own app: its state folder was not used: %q", got)
	}
	s.sh("mkdir -p /home/www/app/outbox/v1; chown -R www /home/www/app/outbox")
	for _, tenant := range []string{"unit", "pm2"} {
		got := ran(tenant)
		if strings.Contains(got, "module as") || !strings.Contains(got, "system node as 0") {
			t.Errorf("%s: root ran the app user's files: %s", tenant, got)
		}
		if !strings.Contains(got, "does not run as the user of this login") {
			t.Errorf("%s: the log does not say so: %s", tenant, got)
		}
	}
	if got := s.sh("ls -d /home/www/app/state 2>/dev/null; ls -A /home/www/app/outbox/v1"); got != "" {
		t.Errorf("root wrote in the app user's folders: %q", got)
	}
}

// The same in a container whose root starts the app as another user:
// `docker exec` is root there.
func TestContainerRootRunsNothingOfTheAppsUser(t *testing.T) {
	s := newServer(t, "SYS_PTRACE")
	home(t)
	if d := dockerConfig(); d != "" {
		t.Setenv("DOCKER_HOST", d)
	}
	s.sh(`mkdir -p /srv; sqlite3 /srv/app.db "CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('row')"
adduser -D www; mkdir -p /opt/real; mv /usr/bin/node /opt/real/node`)
	s.put("/usr/bin/node", "#!/bin/sh\nexec /opt/real/node --no-experimental-sqlite \"$@\"\n")
	s.sh(`chmod 755 /usr/bin/node`)
	s.plantedApp("www", "/home/www/app", "www")
	// Where the client starts and looks from.
	s.sh(`cp -r /home/www/app/node_modules /; chown -R www /node_modules`)
	r := s.rig(nil)
	src := Source{Kind: "sqlite", Name: "db", Path: "/srv/app.db"}
	r.app("", App{Tenant: "found", Runtime: RuntimeDocker, Target: s.Name}, "j", src)
	r.app("", App{Tenant: "given", Runtime: RuntimeDocker, Target: s.Name, Node: "/usr/bin/node"}, "j", src)
	for _, tenant := range []string{"found", "given"} {
		run := r.pull(tenant, "j", TriggerManual)
		r.wantState(run, StateDone, "")
		if log := r.logOf(run.ID); !strings.Contains(log, "does not run as the user of this login") {
			t.Errorf("%s: the log does not say so: %s", tenant, log)
		}
	}
	if got := s.sh("cat /tmp/ran"); got != "" {
		t.Errorf("root ran the app user's files: %s", got)
	}
}

// away stops the server; back starts it again, with its files and host keys
// but, as docker does, another port here.
func (s *server) away() {
	s.t.Helper()
	if out, err := exec.Command("docker", "kill", s.Name).CombinedOutput(); err != nil {
		s.t.Fatalf("%v %s", err, out)
	}
}

func (s *server) back() {
	s.t.Helper()
	if out, err := exec.Command("docker", "start", s.Name).CombinedOutput(); err != nil {
		s.t.Fatalf("%v %s", err, out)
	}
	var port string
	eventually(s.t, "the server is back", func() bool {
		out, _ := exec.Command("docker", "port", s.Name, "22/tcp").Output()
		line, _, _ := strings.Cut(string(out), "\n")
		_, port, _ = strings.Cut(line, ":")
		if port == "" {
			return false
		}
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second)
		if err != nil {
			return false
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		b := make([]byte, 4)
		_, err = io.ReadFull(c, b)
		return err == nil && string(b) == "SSH-"
	})
	for _, f := range []struct{ path, old, new string }{
		{s.config, "Port " + s.Port + "\n", "Port " + port + "\n"},
		{s.known, "[127.0.0.1]:" + s.Port + " ", "[127.0.0.1]:" + port + " "},
	} {
		b, err := os.ReadFile(f.path)
		if err != nil || !strings.Contains(string(b), f.old) {
			s.t.Fatalf("no %q in %s: %v", f.old, f.path, err)
		}
		write(s.t, f.path, strings.ReplaceAll(string(b), f.old, f.new))
	}
	s.Port = port
}

// A schedule's backups over ssh, end to end: only the clock is moved, and
// notifications go to a recorder.
func TestScheduleOverSSH(t *testing.T) {
	s := newServer(t)
	s.put("/srv/f/a", "one")
	c := &clockRig{at: time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1)} // the next midnight
	day := c.at
	c.rig = newRig(t, func(p *Puller) {
		c.change(p)
		p.Client, p.pull, p.SSHArgs = nil, nil, []string{"-F", s.config}
	})
	// runAt moves the clock, and returns what was started then.
	n := 0
	runAt := func(at time.Time) []Run {
		t.Helper()
		c.sleep(at.Sub(c.now()))
		l := c.runs("shop")[n:]
		n += len(l)
		return l
	}
	one := func(at time.Time, attempt int, state, code string) Run {
		t.Helper()
		l := runAt(at)
		if len(l) != 1 || l[0].Trigger != TriggerSchedule || l[0].Attempt != attempt {
			t.Fatalf("at %s: %+v", at, l)
		}
		c.wantState(l[0], state, code)
		return l[0]
	}
	saved := func(run Run, want string) {
		t.Helper()
		if got := tree(t, filepath.Join(c.restore("shop", "shop", run.Tag), "f")); len(got) != 1 || got["a"] != want {
			t.Errorf("restored %v, want %q", got, want)
		}
	}
	c.app("vps", App{Tenant: "shop", Runtime: RuntimeHost}, "shop", Source{Kind: "folder", Name: "f", Path: "/srv/f"})
	c.set("shop", Timing{Kind: Daily, At: "03:00"})
	if l := runAt(day.Add(3*time.Hour - time.Minute)); len(l) != 0 {
		t.Fatalf("before its time: %+v", l)
	}
	saved(one(day.Add(3*time.Hour), 1, StateDone, ""), "one")
	c.wantEvents()

	// The next night the server is away, for all five tries.
	s.put("/srv/f/a", "two")
	s.away()
	at := day.Add(27 * time.Hour)
	for i := range len(retryAfter) + 1 {
		if i > 0 {
			c.wantEvents()
			if g := c.get("shop"); g.State != ScheduleRetrying || g.RetryAt != stampOf(at.Add(retryAfter[i-1])) {
				t.Fatalf("after try %d: %+v", i, g)
			}
			at = at.Add(retryAfter[i-1])
		}
		one(at, i+1, StateFailed, CodeUnreachable)
	}
	c.wantEvents(notify.SyncBackupFailed)
	if g := c.get("shop"); !g.Failing || g.Next != stampOf(day.Add(51*time.Hour)) {
		t.Errorf("%+v", g)
	}

	// It is back for the night after.
	s.back()
	saved(one(day.Add(51*time.Hour), 1, StateDone, ""), "two")
	c.wantEvents(notify.SyncBackupFailed, notify.SyncBackupRecovered)

	// Away for one try only: the next one makes the backup, and it is no news.
	s.away()
	at = day.Add(75 * time.Hour)
	one(at, 1, StateFailed, CodeUnreachable)
	s.back()
	saved(one(at.Add(retryAfter[0]), 2, StateDone, ""), "two")
	c.wantEvents(notify.SyncBackupFailed, notify.SyncBackupRecovered)
	if left := s.clients() + s.sh("ls -d /tmp/ferrybox-pull-* 2>/dev/null || true"); left != "" {
		t.Errorf("left on the server: %s", left)
	}
}
