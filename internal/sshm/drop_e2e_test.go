//go:build unix

package sshm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// TestDropEndToEnd drops files with the system ssh on a real sshd, whose
// host key is unknown and which wants a password: both are asked through
// askpass, once for a drop. Then odd names, a taken name, a full disk and
// a cancel, looking at what is left on the server each time.
func TestDropEndToEnd(t *testing.T) {
	password := randomPassword()
	srv := sshdtest.StartWith(t, sshdtest.Options{User: "alice", Password: password})
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config")
	write(t, cfg, "Host web\n    HostName 127.0.0.1\n    Port "+srv.Port+"\n    User alice\n    UserKnownHostsFile "+filepath.Join(dir, "known_hosts")+
		"\n    GlobalKnownHostsFile /dev/null\n"+strings.Replace(e2eOptions, "StrictHostKeyChecking yes", "StrictHostKeyChecking ask", 1)+
		// What a config may have that would break a drop.
		"    RemoteCommand tmux\n    RequestTTY yes\n    LocalForward 1 localhost:1\n    ExitOnForwardFailure yes\n")
	ask := newE2E(t, cfg)
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh")
	}
	wrapper := filepath.Join(dir, "ssh")
	os.WriteFile(wrapper, []byte("#!/bin/sh\nHOME='"+ask.home+"' exec '"+ssh+"' -F '"+cfg+"' \"$@\"\n"), 0o700)
	e := newDropEnv(t, func(s *Drops) { s.SSH, s.Askpass = wrapper, ask.e.a })
	sh := func(script string) string { return strings.TrimSpace(srv.Exec(t, "sh", "-c", script)) }
	answer := func(id string, kind PromptKind, with string, save bool) {
		t.Helper()
		var p PromptView
		eventually(t, "a "+string(kind)+" question", func() bool {
			for _, q := range ask.e.a.Prompts() {
				if q.State == StatePending && q.Kind == kind {
					p = q
					return true
				}
			}
			if it := e.item(id); it.State.Finished() {
				t.Fatalf("ended before asking: %+v", it)
			}
			return false
		})
		if it := e.item(id); it.State != activity.Waiting || p.Host != "web" || p.Job != "drop" {
			t.Errorf("while asked: %+v %+v", it, p)
		}
		if err := ask.e.a.Answer(p.ID, []byte(with), save); err != nil {
			t.Fatal(err)
		}
	}

	odd := []dropContent{{"it's $HOME `id`;*.txt", "odd"}, {"übung 東京.txt", "utf8"}, {"empty", ""}, {strings.Repeat("n", 250), "long"}}
	id := e.drop("", odd...)
	answer(id, KindHostKey, "yes", false)
	answer(id, KindPassword, password, true)
	if it := e.ended(id); it.State != activity.Done {
		t.Fatalf("%+v", it)
	}
	if got := sh("cd ~alice/uploads && ls -A | wc -l && stat -c '%U %a %s' empty"); got != "4\nalice 644 0" {
		t.Errorf("on the server: %q", got)
	}
	if got := sh("cat ~alice/uploads/it*.txt"); got != "odd" {
		t.Errorf("the odd name: %q", got)
	}

	// Taken: nothing is overwritten. The saved password logs in.
	if it := e.ended(e.drop("", dropContent{"empty", "new"})); it.State != activity.Failed || !strings.Contains(it.Detail, "not overwritten: empty") {
		t.Errorf("%+v", it)
	}
	if got := sh("wc -c < ~alice/uploads/empty"); got != "0" {
		t.Errorf("overwritten: %q", got)
	}

	// A folder that alice cannot write to. The "Permission denied" is not
	// the login's: the next drop still logs in with the saved password.
	if it := e.ended(e.drop("/etc", dropContent{"x", "x"})); it.State != activity.Failed || !strings.Contains(it.Detail, "cannot be written to") {
		t.Errorf("%+v", it)
	}

	// A full disk: /dev/shm is a small one of the container's own.
	sh("dd if=/dev/zero of=/dev/shm/fill bs=1M count=62 2>/dev/null; chmod 1777 /dev/shm")
	if it := e.ended(e.drop("/dev/shm/in", dropContent{"small", "x"}, dropContent{"big", strings.Repeat("x", 8<<20)})); it.State != activity.Failed || !strings.Contains(it.Detail, "the disk on web is full") {
		t.Errorf("%+v", it)
	}
	if got := sh("ls -A /dev/shm/in"); got != "" {
		t.Errorf("left on the full disk: %q", got)
	}

	// Cancelled while the server takes the files slowly.
	sh(`printf '#!/bin/sh\nsleep 2\nexec /bin/tar "$@"\n' > /usr/bin/tar && chmod 755 /usr/bin/tar`)
	id = e.drop("slow", dropContent{"big", strings.Repeat("x", 40<<20)})
	e.sending(id)
	if got := sh("ls -A ~alice/slow"); !strings.HasPrefix(got, ".ferrybox-drop.") {
		t.Errorf("while sending: %q", got)
	}
	if err := e.s.Act(context.Background(), id, activity.Cancel); err != nil {
		t.Fatal(err)
	}
	if it := e.ended(id); it.State != activity.Stopped || it.Detail != "Cancelled" {
		t.Errorf("%+v", it)
	}
	eventually(t, "the server to clean up", func() bool { return sh("ls -A ~alice/slow") == "" })
	e.clean()
	for _, p := range ask.e.a.Prompts() {
		if p.State == StatePending {
			t.Errorf("asked again: %+v", p)
		}
	}
}
