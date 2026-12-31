//go:build unix

package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// TestRealComposeOnServer does it over the system's ssh: a throwaway sshd is
// the server, and its Docker is the one of FERRYBOX_DOCKER_TEST, which a
// second ssh puts there. It makes and removes only a project of its own.
func TestRealComposeOnServer(t *testing.T) {
	sock := os.Getenv("FERRYBOX_DOCKER_TEST")
	if sock == "" {
		t.Skip("FERRYBOX_DOCKER_TEST is not set")
	}
	t.Setenv("DOCKER_HOST", "unix://"+sock)
	dir := t.TempDir()
	key := filepath.Join(dir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "ferrybox-compose-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	s := sshdtest.StartWith(t, sshdtest.Options{AuthorizedKeys: strings.TrimSpace(string(pub)), AllowForwarding: true, NoPenalties: true})
	cfg := filepath.Join(dir, "config")
	os.WriteFile(cfg, []byte("Host harbor\n  HostName 127.0.0.1\n  Port "+s.Port+"\n  User root\n  IdentityFile "+key+"\n  IdentitiesOnly yes\n  IdentityAgent none\n  UserKnownHostsFile "+s.KnownHosts(t)+"\n  GlobalKnownHostsFile /dev/null\n"), 0o600)
	back := exec.Command("ssh", "-F", cfg, "-N", "-o", "ExitOnForwardFailure=yes", "-R", "/var/run/docker.sock:"+sock, "harbor")
	sshm.ProcessGroup(back)
	if err := back.Start(); err != nil {
		t.Fatal(err)
	}
	over := make(chan struct{})
	go func() { back.Wait(); close(over) }()
	t.Cleanup(func() { sshm.StopGroup(back, over) })
	for end := time.Now().Add(15 * time.Second); !strings.Contains(s.Exec(t, "sh", "-c", "ls /var/run/docker.sock 2>/dev/null || true"), "docker.sock"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no socket there")
		}
	}

	oldWatch := watchRun
	watchRun = 5 * time.Second
	t.Cleanup(func() { watchRun = oldWatch })
	b := make([]byte, 4)
	rand.Read(b)
	name := "ferrybox-test-compose-" + hex.EncodeToString(b)
	ctx := context.Background()
	const extra = "busybox:1.36.0-musl"
	direct := NewClient(sock)
	t.Cleanup(direct.Close)
	if here, err := imageHere(ctx, direct, extra); err != nil {
		t.Fatal(err)
	} else if !here {
		t.Cleanup(func() { _ = direct.Do(ctx, http.MethodDelete, "/images/"+extra, nil, nil, nil) })
	}

	g := newPlacesRig(t)
	t.Setenv("DOCKER_CONFIG", t.TempDir()) // no sign-ins, and no Keychain behind them
	g.stopped()
	os.Unsetenv(fakeSSHDir)
	g.start()
	g.Places.SSH, g.Places.SSHArgs = "", []string{"-F", cfg}
	g.add("harbor")
	x := g.At("harbor").More[0].(*Compose)
	if _, err := x.program(ctx); err != nil {
		t.Skipf("no docker compose here: %v", err)
	}
	t.Cleanup(func() {
		s, err := x.snapshot(ctx, direct, name)
		if err == nil {
			err = x.takeAway(ctx, direct, name, s, s.volumes)
		}
		if err != nil {
			t.Errorf("%s may be left behind: %v", name, err)
		}
	})
	const base = "/v1/docker/compose"
	// follow breaks the connection once, when the job is in the state cut.
	follow := func(j ComposeJob, cut string) ComposeJob {
		t.Helper()
		id, last := j.ID, ""
		for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			j = ComposeJob{}
			g.ask("GET", base+"/jobs/"+id+"?at=harbor", "", 200, &j)
			if now := j.State + " " + j.Waits; now != last {
				t.Log(now)
				last = now
			}
			if j.Ended != nil {
				x.wg.Wait() // the timeline is written right after that
				t.Logf("%s %s: %s %v, made %v", j.Kind, j.State, j.Error, j.Notes, j.Made)
				return j
			}
			if j.State == cut {
				cut = ""
				for _, pid := range g.procs() {
					syskill(pid)
				}
			}
		}
		t.Fatal("the job does not end")
		return j
	}

	q := ComposeRequest{Name: name, Env: "WORD=hunter2\n", File: "services:\n  pad:\n    image: " + extra + "\n    init: true\n    command: [sleep, \"600\"]\n    environment: {WORD: \"${WORD}\"}\n    volumes: [\"./data:/data\"]\n    mem_limit: 32m\n"}
	var plan ComposePlan
	if g.ask("POST", base+"/check?at=harbor", jsonOf(q), 200, &plan); plan.OK || len(plan.Missing) != 1 || !strings.Contains(plan.Missing[0].Text, "Write the whole path there") {
		t.Fatalf("%+v", plan)
	}
	q.File = strings.Replace(q.File, "./data", "data", 1) + "volumes: {data: {}}\n"
	plan = ComposePlan{}
	if g.ask("POST", base+"/check?at=harbor", jsonOf(q), 200, &plan); !plan.OK {
		t.Fatalf("%+v", plan)
	}
	var j ComposeJob
	g.ask("POST", base+"/up?at=harbor&confirm="+plan.Confirm, jsonOf(q), 202, &j)
	if j = follow(j, "watching"); j.State != ComposeRunning || len(j.Made.Containers) != 1 || len(j.Made.Volumes) != 1 {
		t.Errorf("%+v", j)
	}
	if s, err := x.snapshot(ctx, direct, name); err != nil || len(s.boxes) != 1 {
		t.Errorf("%v %+v", err, s)
	}
	j = ComposeJob{}
	g.ask("POST", base+"/projects/"+name+"/update?at=harbor", "", 202, &j)
	if j = follow(j, ""); j.State != ComposeRunning {
		t.Errorf("%+v", j)
	}
	var ask ConfirmComposeRemove
	g.ask("DELETE", base+"/projects/"+name+"?at=harbor&volume="+name+"_data", "", 409, &ask)
	j = ComposeJob{}
	g.ask("DELETE", base+"/projects/"+name+"?at=harbor&volume="+name+"_data&confirm="+ask.Confirm, "", 202, &j)
	if j = follow(j, ""); j.State != ComposeRemoved {
		t.Errorf("%+v", j)
	}
	if s, err := x.snapshot(ctx, direct, name); err != nil || len(s.boxes)+len(s.networks)+len(s.volumes) != 0 || x.has(name) {
		t.Errorf("%v %+v", err, s)
	}
	said := strings.Join(g.history.Take(), "\n")
	if t.Log(said); strings.Contains(said, "hunter2") || !strings.Contains(said, "harbor") {
		t.Error("the history")
	}
}
