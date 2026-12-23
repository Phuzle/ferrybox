//go:build unix

package pull

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// noNode takes the server's Node away.
func (s *server) noNode() { s.sh("mkdir -p /opt/off && mv /usr/bin/node /opt/off/node") }

// logins counts the ssh logins so far.
func (s *server) logins() int {
	out, err := exec.Command("docker", "logs", s.Name).CombinedOutput()
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.Count(string(out), "Accepted publickey")
}

func muxFolders(t *testing.T) []string {
	l, err := filepath.Glob("/tmp/ferrybox-ssh-*")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (s *server) temps() string { return s.sh("ls -d /tmp/ferrybox-pull-* 2>/dev/null || true") }

func TestStreamOverSSH(t *testing.T) {
	s := newServer(t)
	s.noNode()
	s.put("/usr/local/bin/docker", strings.Replace(fakeDocker, `[ "$1" = exec ] || exit 9`, `if [ "$1" = cp ]; then
	for a; do case $a in web:*) p=${a#web:} ;; esac; done
	case $p in */.) cd "$p" && exec tar -cf - . ;; esac
	cd "$(dirname "$p")" && exec tar -chf - "$(basename "$p")"
fi
[ "$1" = exec ] || exit 9`, 1))
	s.sh(`chmod 755 /usr/local/bin/docker; mkdir -p /app-home`)
	s.put("/srv/up loads/it's $(x).txt", "hello")
	s.put("/srv/up loads/sub/b", strings.Repeat("world", 200_000))
	s.put("/srv/one.conf", "conf")
	s.sh(`ln -s "it's \$(x).txt" '/srv/up loads/link'
sqlite3 /srv/app.db "PRAGMA journal_mode=WAL; CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('row')" >/dev/null`)
	r := s.rig(nil)
	srcs := []Source{{Kind: "folder", Name: "files", Path: "/srv/up loads"}, {Kind: "sqlite", Name: "db", Path: "/srv/app.db"}, {Kind: "file", Name: "conf", Path: "/srv/one.conf"}}
	r.app("vps", App{Tenant: "onhost", Runtime: RuntimeHost}, "j", srcs...)
	r.app("vps", App{Tenant: "indocker", Runtime: RuntimeDocker, Target: "web"}, "j", srcs...)
	r.app("vps", App{Tenant: "given", Runtime: RuntimeHost, Node: "/usr/bin/node"}, "j", srcs...)
	muxes := muxFolders(t)
	for _, tenant := range []string{"onhost", "indocker"} {
		res, err := r.Check(r.ctx, tenant)
		if err != nil || !res.OK || res.Mode != modeStream || len(res.Sources) != 3 || !strings.Contains(res.Runtime, streamNotice) {
			t.Errorf("%s: check %+v %v", tenant, res, err)
		}
		before := s.logins()
		run := r.pull(tenant, "j", TriggerSchedule)
		r.wantState(run, StateDone, "")
		if n := s.logins() - before; n != 1 {
			t.Errorf("%s: %d logins for one run", tenant, n)
		}
		if log := r.logOf(run.ID); run.Mode != modeStream || !strings.Contains(log, streamNotice) || !strings.Contains(log, "outbox") {
			t.Errorf("%s: mode %q, log %s", tenant, run.Mode, log)
		}
		out := r.restore(tenant, "j", run.Tag)
		got := tree(t, filepath.Join(out, "files"))
		if got["it's $(x).txt"] != "hello" || got["sub/b"] != strings.Repeat("world", 200_000) {
			t.Errorf("%s: %d files", tenant, len(got))
		}
		if l, _ := os.Readlink(filepath.Join(out, "files/link")); l != "it's $(x).txt" {
			t.Errorf("%s: link %q", tenant, l)
		}
		if b, _ := os.ReadFile(filepath.Join(out, "conf/one.conf")); string(b) != "conf" {
			t.Errorf("%s: conf %q", tenant, b)
		}
		if got := queryText(t, filepath.Join(out, "db/app.db"), "SELECT v FROM t"); got != "row" {
			t.Errorf("%s: database %q", tenant, got)
		}
		// Again: all is sent, little is stored.
		again := r.pull(tenant, "j", TriggerSchedule)
		r.wantState(again, StateDone, "")
		if again.Stored >= run.Stored {
			t.Errorf("%s: stored %d, then %d", tenant, run.Stored, again.Stored)
		}
	}
	// The Node the user chose must work, or they are told.
	r.wantState(r.pull("given", "j", TriggerSchedule), StateFailed, CodeNoRuntime)

	// The limits of a job hold.
	s.sh("head -c 6000000 /dev/urandom > '/srv/up loads/big'")
	n := r.snapshots("onhost")
	if err := r.st.SetJob(r.ctx, "onhost", Job{Job: "j", Sources: srcs, MaxBytes: 2 << 20}); err != nil {
		t.Fatal(err)
	}
	r.wantState(r.pull("onhost", "j", TriggerSchedule), StateFailed, CodeSizeLimit)
	low := func() (int64, error) { return DefaultMinFree + 1<<20, nil }
	r.free.Store(&low)
	r.wantState(r.pull("indocker", "j", TriggerSchedule), StateFailed, CodeDiskFull)
	r.free.Store(nil)

	// One source that fails means no snapshot.
	if err := r.st.SetJob(r.ctx, "onhost", Job{Job: "j", Sources: append(slices.Clone(srcs), Source{Kind: "folder", Name: "gone", Path: "/none"})}); err != nil {
		t.Fatal(err)
	}
	r.wantState(r.pull("onhost", "j", TriggerSchedule), StateFailed, CodeConfig)
	if res, err := r.Check(r.ctx, "onhost"); err != nil || len(res.Sources) != 4 || res.Sources[0].OK != true || res.Sources[3].OK {
		t.Errorf("check %+v %v", res, err)
	}
	if got := r.snapshots("onhost"); got != n {
		t.Errorf("failed runs made %d snapshots", got-n)
	}
	if left := s.temps() + s.sh("pgrep -af 'ferrybox-guar[d]|FERRYBOX_PUL[L]' || true"); left != "" {
		t.Errorf("left on the server: %s", left)
	}
	if l := muxFolders(t); len(l) != len(muxes) {
		t.Errorf("left here: %q, before %q", l, muxes)
	}
}

// Each command after the first joins its login, and if it has to log in
// itself it takes no new host key and asks nothing.
func TestStreamHostKeys(t *testing.T) {
	s := newServer(t)
	s.put("/srv/f/a", "hello")
	r := s.rig(nil)
	ses := &session{p: r.Puller, app: App{Tenant: "shop", Runtime: RuntimeHost, Host: "vps"}, mux: "/tmp/ferrybox-no-such-socket", log: func(string) {}}
	cfg, _ := os.ReadFile(s.config)
	write(t, s.config, string(cfg)+"\tStrictHostKeyChecking no\n")
	script, err := sourceScript(ses.app, Source{Kind: "folder", Name: "f", Path: "/srv/f"}, false)
	if err != nil {
		t.Fatal(err)
	}
	read := func() error {
		l := &listing{warn: func(string) {}}
		_, err := ses.remote(r.ctx, script, reading{use: func(r2 io.Reader) error { return readFolder(r2, "f", l, memStore) }})
		return err
	}
	if err := read(); err != nil {
		t.Fatalf("control: %v", err)
	}
	write(t, s.known, "")
	if err := read(); err == nil {
		t.Error("a new host key was taken")
	}
	if b, _ := os.ReadFile(s.known); len(b) != 0 {
		t.Errorf("known_hosts became %q", b)
	}
}

// ssh dies, or the run is cancelled, while sqlite3 is copying and while the
// copy is being sent: nothing stays on the server, and no snapshot is made.
func TestStreamKilledDuringSQLite(t *testing.T) {
	s := newServer(t)
	s.noNode()
	s.sh(`mkdir -p /srv; sqlite3 /srv/app.db "CREATE TABLE t (v BLOB); WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 60) INSERT INTO t SELECT randomblob(1048576) FROM n"`)
	r := s.rig(nil)
	r.app("vps", App{Tenant: "shop", Runtime: RuntimeHost}, "data", Source{Kind: "sqlite", Name: "db", Path: "/srv/app.db"})
	procs := func() string { return s.sh("pgrep -af 'ferrybox-guar[d]|[s]qlite3|[s]leep 1005' || true") }
	for _, when := range []string{"sending", "copying"} {
		if when == "copying" { // a slow sqlite3: it copies, then stays
			s.put("/usr/local/bin/sqlite3", "#!/bin/sh\n/usr/bin/sqlite3 \"$@\"\nsleep 1005\n")
			s.sh("chmod 755 /usr/local/bin/sqlite3")
		}
		for _, how := range []string{"killed", "cancelled"} {
			reached, unblock := r.block()
			id := r.begin("shop", "data", TriggerSchedule).ID
			if when == "sending" {
				waitFor(t, "an upload", reached)
				if l := s.temps(); l != "" {
					t.Errorf("the copy still has a name while it is sent: %s", l)
				}
			} else {
				eventually(t, "the copy", func() bool { return s.sh("ls /tmp/ferrybox-pull-*/copy 2>/dev/null || true") != "" })
				if m := s.sh("stat -c %a /tmp/ferrybox-pull-* /tmp/ferrybox-pull-*/copy"); m != "700\n600\n" {
					t.Errorf("modes of the copy's folder and the copy: %q", m)
				}
			}
			if how == "killed" {
				killSSH(t, s.config)
				unblock()
				r.wantState(r.wait(id), StateFailed, CodeUnreachable)
			} else {
				// Cancel waits for the run, and the run for its uploads.
				time.AfterFunc(300*time.Millisecond, unblock)
				if err := r.Cancel(r.ctx, id); err != nil {
					t.Fatal(err)
				}
				r.wantState(r.wait(id), StateCancelled, "")
			}
			eventually(t, when+", "+how+": the commands end", func() bool { return procs() == "" })
			if l := s.temps(); l != "" {
				t.Errorf("%s, %s: left on the server: %s", when, how, l)
			}
		}
	}
	if n := r.snapshots("shop"); n != 0 {
		t.Errorf("%d snapshots", n)
	}
}

// container runs one more container, removed at the test's end.
func container(t *testing.T, image string, args ...string) string {
	t.Helper()
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		t.Skip("no image " + image + " here")
	}
	name := "ferrybox-stream-" + strings.ToLower(strings.NewReplacer("/", "-", "_", "-").Replace(t.Name())) + "-" + itoa(time.Now().UnixNano()%1e9)
	opts, cmd := args, []string(nil)
	if i := slices.Index(args, "--"); i >= 0 {
		opts, cmd = args[:i], args[i+1:]
	}
	argv := append(append([]string{"run", "-d", "--rm", "--pull", "never", "--name", name, "--label", "dev.phuzle.ferrybox.test=stream"}, opts...), append([]string{image}, cmd...)...)
	if out, err := exec.Command("docker", argv...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", "-v", name).Run() })
	return name
}

func inContainer(t *testing.T, name string, argv ...string) string {
	t.Helper()
	out, err := exec.Command("docker", append([]string{"exec", name}, argv...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%q: %v %s", argv, err, out)
	}
	return string(out)
}

// dockerRig is a rig whose apps are in this machine's containers.
func dockerRig(t *testing.T) *rig {
	t.Helper()
	needClient(t)
	d := dockerConfig()
	home(t)
	if d != "" {
		t.Setenv("DOCKER_HOST", d)
	}
	return newRig(t, nil)
}

// closed runs script under guard in the container, waits for ready there,
// closes its input, as a killed ssh does, and waits for the guard's end.
func closed(t *testing.T, name, guard, ready, script string, args ...string) {
	t.Helper()
	cmd := exec.Command("docker", append([]string{"exec", "-i", name, "sh", "-c", guard, "ferrybox-guard", "sh", "-c", script, "ferrybox"}, args...)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the command runs", func() bool { return exec.Command("docker", "exec", name, "sh", "-c", ready).Run() == nil })
	in.Close()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		cmd.Process.Kill()
		t.Error("the guard did not end within 20 s")
	}
}

// A shell starts its next command just after the guard looked for its
// children and before it signals it. That command was left behind for good.
func TestGuardWhileAProcessIsStarted(t *testing.T) {
	const look = `k=$(kids "$2")`
	if strings.Count(dumpScripts.Guard, look) != 1 {
		t.Fatal("the guard looks for children in another way now: this test needs a new hook")
	}
	// Only a shell that is not stopped can use this time.
	guard := strings.Replace(dumpScripts.Guard, look, look+"\n[ -e /tmp/go ] || { : >/tmp/go; sleep 1; }", 1)
	for shell, image := range map[string]string{"busybox": sshdtest.Image, "dash": "mongo:8", "bash": "mysql:8.4"} {
		t.Run(shell, func(t *testing.T) {
			dockerRig(t)
			name := container(t, image, "--init", "--entrypoint", "sleep", "--", "1000")
			closed(t, name, guard, "[ -e /tmp/up ]", ": >/tmp/up; until [ -e /tmp/go ]; do :; done; sleep 1006; exit 3")
			if inContainer(t, name, "sh", "-c", "[ -e /tmp/go ] && echo yes || true") == "" {
				t.Error("the hook did not run")
			}
			if left := inContainer(t, name, "sh", "-c", `for p in /proc/[0-9]*; do case $(tr '\0' ' ' <$p/cmdline 2>/dev/null) in *"sleep 1"006" "*) grep -E "^(Pid|PPid|State)" $p/status ;; esac; done`); left != "" {
				t.Errorf("left behind:\n%s", left)
			}
		})
	}
}

// The connection dies after mktemp made the folder and before it said which.
func TestStreamKilledDuringMktemp(t *testing.T) {
	dockerRig(t)
	name := container(t, sshdtest.Image, "--init", "--entrypoint", "sleep", "--", "1000")
	const seen = "\n  trap \"\" TERM\n"
	if strings.Count(dumpScripts.Guard, seen) != 1 {
		t.Fatal("the guard's watcher starts in another way now: this test needs a new hook")
	}
	guard := strings.Replace(dumpScripts.Guard, seen, seen+": >/tmp/closed\n", 1)
	// It waits in the shell itself: a child would be ended in its place.
	inContainer(t, name, "sh", "-c", `mkdir -p /srv; mkfifo /tmp/wait; sqlite3 /srv/app.db "CREATE TABLE t (v TEXT)"
printf '#!/bin/sh\nd=$(/bin/mktemp "$@"); until [ -e /tmp/closed ]; do :; done; read -t 1 _ <>/tmp/wait; echo "$d"\n' > /usr/local/bin/mktemp; chmod 755 /usr/local/bin/mktemp`)
	closed(t, name, guard, "ls -d /tmp/ferrybox-pull-*", stripComments(sqliteSh, "#"), "/srv/app.db", "")
	if left := inContainer(t, name, "sh", "-c", "ls -d /tmp/ferrybox-pull-* 2>/dev/null || true"); left != "" {
		t.Errorf("left behind: %s", left)
	}
}

// The real docker cp, with an image that has no shell and no tar.
func TestStreamFromAContainerWithoutAShell(t *testing.T) {
	r := dockerRig(t)
	name := container(t, "busybox:latest", "--", "sleep", "1000")
	inContainer(t, name, "sh", "-c", `mkdir -p /srv/f/sub; echo -n hello > /srv/f/a; echo -n deep > "/srv/f/sub/b c"; ln -s /srv/f/a /srv/one; ln /srv/f/a /srv/f/hard; rm -f /bin/tar /bin/sh`)
	r.app("", App{Tenant: "shop", Runtime: RuntimeDocker, Target: name}, "j",
		Source{Kind: "folder", Name: "f", Path: "/srv/f"}, Source{Kind: "file", Name: "o", Path: "/srv/one"})
	if res, err := r.Check(r.ctx, "shop"); err != nil || !res.OK || res.Mode != modeStream {
		t.Errorf("check %+v %v", res, err)
	}
	run := r.pull("shop", "j", TriggerManual)
	r.wantState(run, StateDone, "")
	out := r.restore("shop", "j", run.Tag)
	if got := tree(t, filepath.Join(out, "f")); len(got) != 3 || got["a"] != "hello" || got["hard"] != "hello" || got["sub/b c"] != "deep" {
		t.Errorf("%v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "o/one")); string(b) != "hello" {
		t.Errorf("one file: %q", b)
	}
}

// A container's HOME and TMPDIR belong to the app's user, `docker exec` is
// root: nothing in them is obeyed or written through.
func TestStreamRootTrustsNothingOfTheAppsUser(t *testing.T) {
	r := dockerRig(t)
	name := container(t, sshdtest.Image, "-e", "HOME=/home/www", "-e", "TMPDIR=/home/www/tmp", "--entrypoint", "sleep", "--", "1000")
	inContainer(t, name, "sh", "-c", `rm /usr/bin/node; adduser -D www; mkdir -p /home/www/tmp /srv
sqlite3 /srv/app.db "CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('row')"
printf '.shell id > /tmp/ran\n' > /home/www/.sqliterc
printf '#!/bin/sh\n/usr/bin/sqlite3 "$@"; s=$?; pwd > /tmp/where; echo "$HOME" >> /tmp/where; exit $s\n' > /usr/local/bin/sqlite3
chmod 755 /usr/local/bin/sqlite3; chown -R www /home/www`)
	r.app("", App{Tenant: "shop", Runtime: RuntimeDocker, Target: name}, "j", Source{Kind: "sqlite", Name: "db", Path: "/srv/app.db"})
	run := r.pull("shop", "j", TriggerManual)
	r.wantState(run, StateDone, "")
	if got := queryText(t, filepath.Join(r.restore("shop", "j", run.Tag), "db/app.db"), "SELECT v FROM t"); got != "row" {
		t.Errorf("database %q", got)
	}
	if got := inContainer(t, name, "cat", "/tmp/where"); !strings.HasPrefix(got, "/tmp/ferrybox-pull-") || !strings.HasSuffix(got, "\n/root\n") {
		t.Errorf("the copy's folder and HOME: %q", got)
	}
	if got := inContainer(t, name, "sh", "-c", "cat /tmp/ran 2>/dev/null; ls -d /tmp/ferrybox-pull-* 2>/dev/null; true"); got != "" {
		t.Errorf("ran or left: %s", got)
	}
}

// Real databases in their own containers, none of which has a Node.
func TestStreamDatabases(t *testing.T) {
	r := dockerRig(t)
	const pw = "not-a-secret-1"
	for _, c := range []struct {
		kind, image string
		opts        []string
		src         Source
		ready, fill string
		want        string // in the dump
	}{
		{KindPostgres, "postgres:17-alpine", []string{"-e", "POSTGRES_PASSWORD=" + pw, "-e", "POSTGRES_USER=shop", "-e", "POSTGRES_DB=app"},
			Source{Database: "app"}, "pg_isready -h 127.0.0.1 -U shop -d app", `psql -qU shop app -c "create table t(v text); insert into t values ('row-in-the-dump')"`, "row-in-the-dump"},
		{KindMySQL, "mysql:8.4", []string{"-e", "MYSQL_ROOT_PASSWORD=" + pw, "-e", "MYSQL_DATABASE=app"},
			Source{Database: "app", User: "root", PasswordEnv: "MYSQL_ROOT_PASSWORD"}, "MYSQL_PWD=$MYSQL_ROOT_PASSWORD mysql -h127.0.0.1 -uroot -e 'select 1' app",
			`MYSQL_PWD=$MYSQL_ROOT_PASSWORD mysql -uroot app -e "create table t(v text); insert into t values ('row-in-the-dump')"`, "row-in-the-dump"},
		{KindMongoDB, "mongo:8", nil, Source{Database: "app"}, "mongosh --quiet --eval 'db.runCommand({ping:1})'",
			`mongosh --quiet app --eval 'db.t.insertOne({v:"row-in-the-dump"})'`, "row-in-the-dump"},
		{KindRedis, "redis:8-alpine", nil, Source{}, "redis-cli ping | grep PONG", "redis-cli set k row-in-the-dump", "row-in-the-dump"},
	} {
		name := container(t, c.image, c.opts...)
		t.Run(c.kind, func(t *testing.T) {
			for end := time.Now().Add(90 * time.Second); ; time.Sleep(300 * time.Millisecond) {
				if exec.Command("docker", "exec", name, "sh", "-c", c.ready).Run() == nil {
					break
				}
				if time.Now().After(end) {
					t.Fatal("the server did not start")
				}
			}
			inContainer(t, name, "sh", "-c", c.fill)
			c.src.Kind, c.src.Name = c.kind, "db"
			r.app("", App{Tenant: c.kind, Runtime: RuntimeDocker, Target: name}, "j", c.src)
			run := r.pull(c.kind, "j", TriggerManual)
			r.wantState(run, StateDone, "")
			b, err := os.ReadFile(filepath.Join(r.restore(c.kind, "j", run.Tag), "db", dumpFile(c.src)))
			if err != nil || !bytes.Contains(b, []byte(c.want)) {
				t.Errorf("%v; a dump of %d bytes without the row", err, len(b))
			}
			if log := r.logOf(run.ID); strings.Contains(log, pw) {
				t.Errorf("the password is in the log: %s", log)
			}
			// Wrong: an error with the tool's words, and no snapshot.
			bad := c.src
			bad.Host, bad.Port = "127.0.0.1", 1
			if err := r.st.SetJob(r.ctx, c.kind, Job{Job: "bad", Sources: []Source{bad}}); err != nil {
				t.Fatal(err)
			}
			fail := r.pull(c.kind, "bad", TriggerManual)
			if fail.State != StateFailed || fail.Tag != "" || !strings.Contains(fail.Error, "source db") {
				t.Errorf("a dump that cannot connect: %+v", fail)
			}
			if c.kind != KindPostgres {
				return
			}
			// Postgres is PID 1 there: ending a dump must not look to it
			// like a crash of one of its own (T-85).
			inContainer(t, name, "sh", "-c", `psql -qU shop app -c "create table big as select repeat(md5(i::text), 40) v from generate_series(1, 100000) i"`)
			reached, unblock := r.block()
			id := r.begin(c.kind, "j", TriggerManual).ID
			waitFor(t, "an upload", reached)
			time.AfterFunc(300*time.Millisecond, unblock)
			if err := r.Cancel(r.ctx, id); err != nil {
				t.Fatal(err)
			}
			r.wantState(r.wait(id), StateCancelled, "")
			eventually(t, "pg_dump ends", func() bool {
				return inContainer(t, name, "sh", "-c", "pgrep -f '[p]g_dump' || true") == ""
			})
			time.Sleep(time.Second)
			log, _ := exec.CommandContext(context.Background(), "docker", "logs", name).CombinedOutput()
			for _, crash := range []string{"recovery mode", "untracked child process", "crash of another server process", "was not properly shut down"} {
				if bytes.Contains(log, []byte(crash)) {
					t.Errorf("the server went through %q:\n%s", crash, log)
				}
			}
		})
	}
}

// GNU tar and dash, as on Debian and Ubuntu: a file that cannot be read or
// changes meanwhile is a warning, and an ended copy leaves nothing.
func TestStreamScriptsOnDebian(t *testing.T) {
	needClient(t)
	name := container(t, "debian:stable-slim", "--", "sleep", "1000")
	inContainer(t, name, "sh", "-c", `mkdir -p /srv/f; echo hello > /srv/f/a; echo secret > /srv/f/hidden; chmod 600 /srv/f/hidden
head -c 30000000 /dev/zero > /srv/f/log; chmod 666 /srv/f/log
printf '#!/bin/sh\necho x > copy; sleep 1006; echo late >&2; exit 1\n' > /usr/bin/sqlite3; chmod 755 /usr/bin/sqlite3; echo db > /srv/db`)
	guarded := func(user, script string, args ...string) *exec.Cmd {
		return exec.Command("docker", append([]string{"exec", "-i", "-u", user, name, "sh", "-c", dumpScripts.Guard, "ferrybox-guard", "sh", "-c", stripComments(script, "#"), "ferrybox"}, args...)...)
	}
	grow := exec.Command("docker", "exec", name, "sh", "-c", "touch /srv/go; while [ -e /srv/go ]; do echo more >> /srv/f/log; done")
	if err := grow.Start(); err != nil {
		t.Fatal(err)
	}
	cmd := guarded("nobody", folderSh, "/srv/f")
	in, _ := cmd.StdinPipe()
	defer in.Close()
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil || !strings.Contains(said.String(), "hidden") {
		t.Errorf("%v: %s", err, said.String())
	}
	t.Log(said.String())
	l := &listing{warn: func(string) {}}
	if err := readFolder(bytes.NewReader(out), "f", l, memStore); err != nil || len(l.entries) != 3 {
		t.Errorf("%v %+v", err, l.entries)
	}
	inContainer(t, name, "rm", "/srv/go")
	grow.Wait()

	cmd = guarded("root", sqliteSh, "/srv/db", "")
	in, _ = cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	copies := func() string {
		return inContainer(t, name, "sh", "-c", "ls -d /tmp/ferrybox-pull-*/copy 2>/dev/null; true")
	}
	eventually(t, "the copy", func() bool { return copies() != "" })
	in.Close()
	cmd.Wait()
	if l := inContainer(t, name, "sh", "-c", "ls -d /tmp/ferrybox-pull-* 2>/dev/null; true"); l != "" {
		t.Errorf("left: %s", l)
	}
}

// A database on the server's host: the client and stream mode make the same
// snapshot of it.
func TestDatabaseBothModes(t *testing.T) {
	s := newServer(t)
	s.put("/usr/local/bin/pg_dump", "#!/bin/sh\nprintf -- '--\\n-- PostgreSQL database dump\\n--\\nrow\\n--\\n-- PostgreSQL database dump complete\\n--\\n\\n'\n")
	s.sh("chmod 755 /usr/local/bin/pg_dump")
	r := s.rig(nil)
	r.app("vps", App{Tenant: "shop", Runtime: RuntimeHost}, "db", Source{Kind: KindPostgres, Name: "main", Database: "it's $(app)", User: "u"})
	var got []string
	for _, mode := range []string{modeClient, modeStream} {
		if mode == modeStream {
			s.noNode()
		}
		run := r.pull("shop", "db", TriggerSchedule)
		r.wantState(run, StateDone, "")
		if run.Mode != mode {
			t.Errorf("mode %q, want %q", run.Mode, mode)
		}
		b, err := os.ReadFile(filepath.Join(r.restore("shop", "db", run.Tag), "main", "it's $(app).sql"))
		if err != nil || !bytes.Contains(b, []byte("\nrow\n")) {
			t.Errorf("%s: %v %q", mode, err, b)
		}
		got = append(got, string(b))
	}
	if got[0] != got[1] {
		t.Errorf("the two modes differ: %q", got)
	}
}

// The client keeps to the same rule for its temporary files.
func TestClientAvoidsTheAppUsersTMPDIR(t *testing.T) {
	r := dockerRig(t)
	name := container(t, sshdtest.Image, "-e", "TMPDIR=/home/www/tmp", "--entrypoint", "sleep", "--", "1000")
	inContainer(t, name, "sh", "-c", `adduser -D www; mkdir -p /home/www/tmp /srv; chown -R www /home/www
sqlite3 /srv/app.db "CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('row')"
su -s /bin/sh www -c 'sleep 1000' >/dev/null 2>&1 </dev/null &`)
	r.app("", App{Tenant: "shop", Runtime: RuntimeDocker, Target: name}, "j", Source{Kind: "sqlite", Name: "db", Path: "/srv/app.db"})
	reached, unblock := r.block()
	id := r.begin("shop", "j", TriggerManual).ID
	waitFor(t, "an upload", reached)
	got := inContainer(t, name, "find", "/tmp", "/home/www", "-maxdepth", "2", "-type", "d", "-name", "ferrybox-pull-*")
	unblock()
	run := r.wait(id)
	r.wantState(run, StateDone, "")
	if !strings.HasPrefix(got, "/tmp/ferrybox-pull-") || strings.Contains(got, "/home/www") || run.Mode != modeClient {
		t.Errorf("mode %s, the copy was in %q", run.Mode, got)
	}
}
