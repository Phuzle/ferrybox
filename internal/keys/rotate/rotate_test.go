package rotate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestRotate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	srv := e.server(sshdtest.Options{})
	srv.Exec(t, "chmod", "640", "/root/.ssh/authorized_keys")
	e.alias("web", srv)
	if err := e.ssh("web"); err != nil {
		t.Fatal(err)
	}
	p := e.preview(Request{})
	if len(p.Servers) != 1 || p.Servers[0].Group != GroupReady || p.New != nil || p.NewType != "ed25519" {
		t.Fatalf("preview %+v", p)
	}
	if e.has(srv, e.old) != true || strings.Count(srv.AuthorizedKeys(t), "ssh-ed25519") != 2 {
		t.Error("the preview changed the server")
	}
	rot := e.begin(Request{})
	e.want(rot, Finished, "web=done")
	nk := e.key(rot.New)
	if nk.Name != "laptop-2" || nk.Comment != "laptop@test" {
		t.Errorf("new key %+v", nk)
	}
	if e.keyWorks(e.old, srv) || !e.keyWorks(nk, srv) {
		t.Error("want the old key out and the new one in")
	}
	if err := e.ssh("web"); err != nil {
		t.Errorf("ssh web: %v", err)
	}
	got := srv.AuthorizedKeys(t)
	if want := "# by hand\n" + otherLine + "\n" + nk.PublicKey + "\n"; got != want {
		t.Errorf("authorized_keys\n%s\nwant\n%s", got, want)
	}
	if got := srv.Exec(t, "sh", "-c", "stat -c '%a %u:%g' /root/.ssh/authorized_keys; ls -A /root/.ssh"); got != "640 0:0\nauthorized_keys\n" {
		t.Errorf("mode, owner or a file left:\n%s", got)
	}
	// The old key stays in ferrybox and may be removed now.
	if err := e.m.Remove(e.key(e.old.ID)); err != nil {
		t.Errorf("remove the old key: %v", err)
	}
}

// rotated checks the end of a good rotation: the new key is in once, the old
// one is out, the user's own ssh works.
func rotated(t *testing.T, e *env, srv *sshdtest.SSHD, rot Rotation, alias string) {
	t.Helper()
	nk := e.key(rot.New)
	if n := strings.Count(srv.AuthorizedKeys(t), strings.Fields(nk.PublicKey)[1]); n != 1 {
		t.Errorf("the new key has %d lines", n)
	}
	if !strings.Contains(srv.AuthorizedKeys(t), otherLine) {
		t.Error("someone else's line is gone")
	}
	if e.has(srv, e.old) || e.keyWorks(e.old, srv) {
		t.Error("the old key still works")
	}
	if !e.keyWorks(nk, srv) {
		t.Error("the new key does not work")
	}
	if err := e.ssh(alias); err != nil {
		t.Errorf("ssh %s: %v", alias, err)
	}
}

// ferrybox may die between any two steps, and in the middle of the removal.
// Each time the user's ssh and the old key still work, nothing goes on by
// itself after a restart, and a resume finishes.
func TestStopAtEveryStep(t *testing.T) {
	t.Parallel()
	for _, point := range []string{
		"before installing", "after installing", "before proving", "after proving",
		"before switching", "switched a host", "after switching",
		"before removing", "while removing", "after removing",
	} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			srv := e.server(sshdtest.Options{})
			e.alias("web", srv)
			reached := false
			e.s.hook = func(p string) error {
				if p == point {
					reached = true
					return errHalt
				}
				return nil
			}
			rot := e.begin(Request{})
			if !reached {
				t.Fatal("never got there")
			}
			if err := e.ssh("web"); err != nil {
				t.Errorf("stopped %s: ssh web: %v", point, err)
			}
			if !e.keyWorks(e.old, srv) && point != "after removing" {
				t.Errorf("stopped %s: the old key does not work", point)
			}
			if err := e.m.Remove(e.old); !errors.Is(err, keys.ErrRotating) {
				t.Errorf("removing the old key: %v", err)
			}
			e.restart()
			rot = e.wait(rot.ID)
			e.want(rot, Active, "web=stopped")
			e.skew.Add(int64(time.Minute)) // the server's guard is over
			rot = e.resume(rot.ID)
			e.want(rot, Finished, "web=done")
			rotated(t, e, srv, rot, "web")
		})
	}
}

// The new key stops working right after the old line went (here: its line
// is lost), and someone else adds a line in the same seconds.
func TestPutBackWhenTheNewKeyFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	srv := e.server(sshdtest.Options{})
	e.alias("web", srv)
	e.s.hook = func(p string) error {
		if p == "while removing" {
			if e.has(srv, e.old) {
				t.Error("the old line is not gone yet")
			}
			srv.Exec(t, "sh", "-c", "sed -i '/laptop@test/d' /root/.ssh/authorized_keys; echo '# added meanwhile' >> /root/.ssh/authorized_keys")
		}
		return nil
	}
	rot := e.begin(Request{})
	e.want(rot, Active, "web=failed")
	if !strings.Contains(rot.Servers[0].Detail, "put back") {
		t.Errorf("detail %q", rot.Servers[0].Detail)
	}
	if want := "# by hand\n" + otherLine + "\n# added meanwhile\n" + e.old.PublicKey + "\n"; srv.AuthorizedKeys(t) != want {
		t.Errorf("authorized_keys\n%s\nwant\n%s", srv.AuthorizedKeys(t), want)
	}
	if err := e.ssh("web"); err != nil || !e.keyWorks(e.old, srv) {
		t.Errorf("locked out: %v", err)
	}
	e.s.hook = nil
	rot = e.resume(rot.ID)
	e.want(rot, Finished, "web=done")
	rotated(t, e, srv, rot, "web")
	if !strings.Contains(srv.AuthorizedKeys(t), "# added meanwhile") {
		t.Error("a line added meanwhile is gone")
	}
}

// killShell kills the server's side of a removal outright. Only its watcher is
// left, which puts the line back when its time is up.
func killShell(t *testing.T, srv *sshdtest.SSHD) {
	t.Helper()
	srv.Exec(t, "sh", "-c", `up() { awk '/^PPid/ { print $2 }' "/proc/$1/status"; }
for p in /proc/[0-9]*; do
	[ "$(cat "$p/comm" 2>/dev/null)" = sleep ] || continue
	kill -9 "$(up "$(up "${p#/proc/}")")"
	exit
done
exit 1`)
}

// The server's shell dies before its last answer, and the user resumes at
// once: the line is gone, but not for good. The clock jumps, so that nothing
// waits for the guard's whole time.
func TestResumeWaitsForTheGuard(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"resume", "undo"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.s.guardSeconds = 5
			srv := e.server(sshdtest.Options{})
			e.alias("web", srv)
			waits := 0
			killed := false
			e.s.hook = func(p string) error {
				switch p {
				case "while removing":
					if !killed {
						killed = true
						killShell(t, srv)
					}
				case "waiting for the guard":
					if waits++; waits > 1 {
						return nil
					}
					if e.has(srv, e.old) {
						t.Error("it waits for a line that is there")
					}
					for range 100 {
						if e.has(srv, e.old) {
							break
						}
						time.Sleep(100 * time.Millisecond)
					}
					e.skew.Add(int64(time.Minute))
				}
				return nil
			}
			rot := e.begin(Request{})
			if s := rot.Servers[0]; closed(s.State) || !strings.Contains(s.Detail, "looks again") || e.has(srv, e.old) {
				t.Fatalf("%s: %s", s.State, s.Detail)
			}
			if what == "undo" {
				_, ask, err := e.s.change("undo", rot.ID, "web", "")
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := e.s.change("undo", rot.ID, "web", ask.Confirm); err != nil {
					t.Fatal(err)
				}
				rot = e.wait(rot.ID)
				e.want(rot, Active, "web=undone")
				if !e.keyWorks(e.old, srv) || e.has(srv, e.key(rot.New)) {
					t.Error("not back on the old key")
				}
			} else {
				rot = e.resume(rot.ID)
				e.want(rot, Finished, "web=done")
				rotated(t, e, srv, rot, "web")
			}
			if waits != 1 {
				t.Errorf("waited %d times, want once", waits)
			}
		})
	}
}

// Cancelling in the middle of a removal lets it end, and frees both keys.
func TestCancelWhileRemoving(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	srv := e.server(sshdtest.Options{})
	e.alias("web", srv)
	e.s.hook = func(p string) error {
		if p == "while removing" {
			list, _ := e.s.List()
			if len(e.s.Activity()) != 1 || e.s.Activity()[0].State != "running" {
				t.Errorf("activity %+v", e.s.Activity())
			}
			if err := e.s.Act(t.Context(), e.s.Activity()[0].ID, "cancel"); err != nil {
				t.Errorf("cancel %s: %v", list[0].ID, err)
			}
		}
		return nil
	}
	rot := e.begin(Request{})
	if err := e.ssh("web"); err != nil {
		t.Error(err)
	}
	e.want(rot, Cancelled, "web=done")
	rotated(t, e, srv, rot, "web")
	if _, err := e.s.Resume(rot.ID); !errors.Is(err, errConflict) {
		t.Errorf("resume a cancelled one: %v", err)
	}
}

// The user's own config is never edited, and the old line stays until the
// user did.
func TestWaitsForTheUsersConfig(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	srv := e.server(sshdtest.Options{})
	file, err := keys.IdentityFile(e.home, e.old)
	if err != nil {
		t.Fatal(err)
	}
	mine := func(file string) string {
		return "Host mine\n  HostName 127.0.0.1\n  Port " + srv.Port + "\n  User root\n  IdentityFile " + file + "\n  IdentityAgent " + e.h.ws.AgentSocketPath() + "\n"
	}
	e.config(mine(file))
	e.alias("web", srv)
	before, _ := os.ReadFile(e.path("config"))
	if p := e.preview(Request{}); p.Servers[0].Group != GroupNeedsEdit || !strings.Contains(p.Servers[0].Detail, "mine") {
		t.Errorf("preview %+v", p.Servers)
	}
	rot := e.begin(Request{})
	e.want(rot, Active, rot.Servers[0].Dest+"=needs-edit")
	nk := e.key(rot.New)
	newFile, _ := keys.IdentityFile(e.home, nk)
	d := rot.Servers[0].Detail
	for _, want := range []string{"mine", e.path("config") + ":", "IdentityFile " + newFile, "keys uninstall laptop"} {
		if !strings.Contains(d, want) {
			t.Errorf("the detail lacks %q:\n%s", want, d)
		}
	}
	if strings.Contains(d, "web") && !strings.Contains(d, "uninstall laptop web") {
		t.Errorf("ferrybox's own host is named:\n%s", d)
	}
	if after, _ := os.ReadFile(e.path("config")); string(after) != string(before) {
		t.Error("the user's config was changed")
	}
	// Resuming without the edit changes nothing.
	rot = e.resume(rot.ID)
	e.want(rot, Active, rot.Servers[0].Dest+"=needs-edit")
	for _, a := range []string{"mine", "web"} {
		if err := e.ssh(a); err != nil {
			t.Errorf("ssh %s: %v", a, err)
		}
	}
	if !e.keyWorks(e.old, srv) {
		t.Error("the old key is out before the edit")
	}
	edited := func() bool {
		t.Helper()
		var got Rotation
		for range 50 { // a slow check is in a later answer
			var err error
			if got, err = e.s.Get(rot.ID); err != nil {
				t.Fatal(err)
			}
			if got.Servers[0].Edited {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !got.Servers[0].CanUndo {
			t.Error("can_undo is not set")
		}
		return got.Servers[0].Edited
	}
	if edited() {
		t.Error("ready to finish before the edit")
	}
	e.config(mine(newFile))
	if !edited() {
		t.Error("not ready to finish after the edit")
	}
	if !e.keyWorks(e.old, srv) {
		t.Error("the edit alone took the old key out")
	}
	rot = e.resume(rot.ID)
	e.want(rot, Finished, rot.Servers[0].Dest+"=done")
	rotated(t, e, srv, rot, "mine")
	rotated(t, e, srv, rot, "web")
}

func TestOfflineThenResume(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := e.server(sshdtest.Options{}), e.server(sshdtest.Options{})
	e.alias("a", a)
	e.alias("b", b)
	docker(t, "pause", b.Name)
	rot := e.begin(Request{})
	e.want(rot, Active, "a=done b=offline")
	docker(t, "unpause", b.Name)
	if err := e.ssh("b"); err != nil || !e.keyWorks(e.old, b) {
		t.Errorf("b lost a login: %v", err)
	}
	rot = e.resume(rot.ID)
	e.want(rot, Finished, "a=done b=done")
	rotated(t, e, a, rot, "a")
	rotated(t, e, b, rot, "b")
}

func docker(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker %v: %v %s", args, err, out)
	}
}

// Whatever limits the old line limits the new one, and a line only the user
// can judge is left alone.
func TestLineOptions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	some := e.server(sshdtest.Options{AuthorizedKeys: otherLine + "\n" + `no-pty,from="*,!10.9.9.9" ` + e.old.PublicKey})
	forced := e.server(sshdtest.Options{AuthorizedKeys: `restrict,command="echo hi" ` + e.old.PublicKey})
	e.alias("some", some)
	e.alias("forced", forced)
	was := forced.AuthorizedKeys(t)
	rot := e.begin(Request{})
	if rot.Servers[1].State == Done || rot.Servers[1].State == Ready || rot.Servers[0].State != Done {
		t.Errorf("states %s", e.states(rot))
	}
	t.Logf("forced: %s: %s", rot.Servers[1].State, rot.Servers[1].Detail)
	if forced.AuthorizedKeys(t) != was {
		t.Error("a command= line was touched")
	}
	if !strings.Contains(some.AuthorizedKeys(t), `no-pty,from="*,!10.9.9.9" ssh-ed25519`) {
		t.Errorf("options not copied:\n%s", some.AuthorizedKeys(t))
	}
	rotated(t, e, some, rot, "some")
}

// The new key's line is there already but refuses this computer.
func TestNewKeyRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	nk := e.newKey("next")
	srv := e.server(sshdtest.Options{AuthorizedKeys: otherLine + "\n" + e.old.PublicKey + "\n" + `from="10.9.9.9" ` + nk.PublicKey})
	e.alias("web", srv)
	was := srv.AuthorizedKeys(t)
	rot := e.begin(Request{New: "next"})
	e.want(rot, Active, "web=failed")
	if !strings.Contains(rot.Servers[0].Detail, "the old one stays") || srv.AuthorizedKeys(t) != was {
		t.Errorf("detail %q, file\n%s", rot.Servers[0].Detail, srv.AuthorizedKeys(t))
	}
	if err := e.ssh("web"); err != nil {
		t.Error(err)
	}
}

// Two names of one login are one server; both names are switched.
func TestTwoNamesOneLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	srv := e.server(sshdtest.Options{})
	e.alias("one", srv)
	e.alias("two", srv)
	e.alias("three", srv, "HostName localhost", "HostKeyAlias [127.0.0.1]:"+srv.Port) // another address, the same file
	for _, s := range e.preview(Request{}).Servers {
		if s.fileID == "" {
			t.Errorf("%s: the preview does not know its file", s.Dest)
		}
	}
	rot := e.begin(Request{})
	if len(rot.Servers) != 2 || rot.State != Finished {
		t.Fatalf("%s %s", rot.State, e.states(rot))
	}
	for _, a := range []string{"one", "two", "three"} {
		rotated(t, e, srv, rot, a)
	}
}

// A jump host with the same key keeps its old line until the servers behind
// it are done.
func TestJumpHostGoesLast(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	net := sshdtest.Network(t)
	jump := e.server(sshdtest.Options{Network: net, AllowForwarding: true})
	inner := e.server(sshdtest.Options{Network: net, NoPublish: true})
	e.alias("jump", jump)
	e.alias("inner", inner, "ProxyJump jump")
	stop := true
	e.s.hook = func(p string) error {
		if p == "while removing" && stop {
			stop = false
			if !e.has(jump, e.old) || e.has(inner, e.old) {
				t.Error("the jump host was not left for last")
			}
			return errors.New("no")
		}
		return nil
	}
	rot := e.begin(Request{})
	if stop {
		t.Fatal("no removal was tried")
	}
	for _, s := range rot.Servers {
		if s.Dest == "jump" && (s.State != Ready || !strings.Contains(s.Detail, "waits for inner")) || s.Dest == "inner" && s.State != Failed {
			t.Errorf("%s is %s: %s", s.Dest, s.State, s.Detail)
		}
	}
	if err := e.ssh("inner"); err != nil {
		t.Error(err)
	}
	rot = e.resume(rot.ID)
	if rot.State != Finished {
		t.Fatalf("%s %s", rot.State, e.states(rot))
	}
	rotated(t, e, jump, rot, "jump")
	if err := e.ssh("inner"); err != nil || e.has(inner, e.old) {
		t.Errorf("inner: %v", err)
	}
}

func TestOldKeyStillAccepted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	srv := e.server(sshdtest.Options{})
	srv.Exec(t, "sh", "-c", "sed -i 's/^AuthorizedKeysFile.*//' /etc/ssh/sshd_config; cp /root/.ssh/authorized_keys /root/.ssh/authorized_keys2; kill -HUP 1; sleep 1")
	e.alias("web", srv)
	rot := e.begin(Request{})
	e.want(rot, Finished, "web=done")
	if !strings.Contains(rot.Servers[0].Warning, "still gets in") {
		t.Errorf("warning %q", rot.Servers[0].Warning)
	}
}

func TestUndoAndSkip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b := e.server(sshdtest.Options{}), e.server(sshdtest.Options{})
	e.alias("a", a)
	e.alias("b", b)
	config, _ := os.ReadFile(e.s.Paths.FerryboxConfig())
	e.s.hook = func(p string) error {
		if p == "while removing" {
			return errors.New("no")
		}
		return nil
	}
	rot := e.begin(Request{})
	e.want(rot, Active, "a=failed b=failed")
	e.s.hook = nil
	call := e.httpAPI()
	path := "/v1/key-rotations/" + rot.ID
	for _, name := range []string{"a", "b"} {
		var ask Confirmation
		if code := call("POST", path+"/undo", map[string]string{"server": name}, &ask); code != 409 || ask.Confirm == "" {
			t.Fatalf("undo without a token: %d %+v", code, ask)
		}
		if code := call("POST", path+"/skip?confirm="+ask.Confirm, map[string]string{"server": name}, nil); code != 409 {
			t.Errorf("an undo token skipped: %d", code)
		}
		call("POST", path+"/undo", map[string]string{"server": name}, &ask)
		if code := call("POST", path+"/undo?confirm="+ask.Confirm, map[string]string{"server": name}, nil); code != 202 {
			t.Fatalf("undo: %d", code)
		}
		e.wait(rot.ID)
	}
	rot = e.wait(rot.ID)
	e.want(rot, Active, "a=undone b=undone")
	if now, _ := os.ReadFile(e.s.Paths.FerryboxConfig()); string(now) != string(config) {
		t.Errorf("ferrybox's config is not as it was:\n%s", now)
	}
	for name, srv := range map[string]*sshdtest.SSHD{"a": a, "b": b} {
		if err := e.ssh(name); err != nil || !e.keyWorks(e.old, srv) || e.has(srv, e.key(rot.New)) {
			t.Errorf("%s is not back on the old key: %v", name, err)
		}
		var ask Confirmation
		call("POST", path+"/skip", map[string]string{"server": name}, &ask)
		if code := call("POST", path+"/skip?confirm="+ask.Confirm, map[string]string{"server": name}, nil); code != 202 {
			t.Fatalf("skip: %d", code)
		}
		rot = e.wait(rot.ID)
	}
	e.want(rot, Finished, "a=skipped b=skipped")
}

// The way in asks for a password: the user gets the question, the new key
// needs none.
func TestPasswordLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pass := "not-" + newID()
	srv := e.server(sshdtest.Options{User: "alice", Password: pass})
	srv.Exec(t, "sh", "-c", "cp -r /root/.ssh /home/alice/ && chown -R alice /home/alice/.ssh")
	e.alias("web", srv, "User alice", "PreferredAuthentications password")
	if p := e.preview(Request{}); p.Servers[0].Group != GroupNeedsYou {
		t.Errorf("preview %+v", p.Servers)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		c := api.NewSocketClient(e.h.ws.SocketPath())
		for range 600 {
			var l sshm.PromptsResponse
			if err := c.Get(context.Background(), "/v1/prompts", &l); err == nil && len(l.Prompts) > 0 {
				if list, _ := e.s.List(); !list[0].Waiting {
					t.Error("the rotation does not say that it waits")
				}
				if err := c.Do(context.Background(), "POST", "/v1/prompts/"+l.Prompts[0].ID+"/answer", map[string]string{"answer": pass}, nil); err != nil {
					t.Errorf("answer: %v", err)
				}
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Error("nobody asked for the password")
	}()
	rot := e.begin(Request{})
	<-done
	if e.notes.count() == 0 {
		t.Error("the question's notification did not reach the test's recorder")
	}
	e.want(rot, Finished, "web=done")
	if got := srv.Exec(t, "cat", "/home/alice/.ssh/authorized_keys"); strings.Contains(got, strings.Fields(e.old.PublicKey)[1]) || !strings.Contains(got, strings.Fields(e.key(rot.New).PublicKey)[1]) {
		t.Errorf("alice's keys:\n%s", got)
	}
}
