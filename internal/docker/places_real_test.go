//go:build unix

package docker

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// TestPlacesRealSSH is the whole way over the system's ssh, to a throwaway
// sshd. Its "Docker" is the fake engine here: a second ssh puts a socket there
// that leads back. No real Docker is asked anything but to run the sshd.
func TestPlacesRealSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	dir := t.TempDir()
	key := filepath.Join(dir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "ferrybox-places-test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	s := sshdtest.StartWith(t, sshdtest.Options{AuthorizedKeys: strings.TrimSpace(string(pub)), User: "ana", Password: strings.Repeat("x1", 8), AllowForwarding: true, NoPenalties: true})
	s.Exec(t, "sh", "-c", `mkdir -p /home/ana/.ssh && cp /root/.ssh/authorized_keys /home/ana/.ssh/ && chown -R ana /home/ana && chmod 700 /home/ana/.ssh && chmod 600 /home/ana/.ssh/authorized_keys`)
	cfg, empty := filepath.Join(dir, "config"), filepath.Join(dir, "empty")
	os.WriteFile(empty, nil, 0o600)
	host := func(name, user, id, known string) string {
		return fmt.Sprintf("Host %s\n  HostName 127.0.0.1\n  Port %s\n  User %s\n  IdentityFile %s\n  IdentitiesOnly yes\n  IdentityAgent none\n  UserKnownHostsFile %s\n  GlobalKnownHostsFile /dev/null\n  StrictHostKeyChecking %s\n",
			name, s.Port, user, id, known, map[bool]string{true: "ask", false: "yes"}[known == empty])
	}
	known := s.KnownHosts(t)
	os.WriteFile(cfg, []byte(host("root", "root", key, known)+
		// The user's own settings for a host must not get in the way.
		"  ControlMaster auto\n  ControlPath "+filepath.Join(dir, "cm")+"\n  RequestTTY yes\n  RemoteCommand top\n"+
		host("ana", "ana", key, known)+host("asks", "ana", filepath.Join(dir, "none"), known)+host("new", "root", key, empty)), 0o600)

	real, set := os.LookupEnv("DOCKER_HOST")
	g := newPlacesRig(t)
	// The rig hides the real Docker from ferrybox, but it runs the sshd.
	inside := func(script string) string {
		hidden := os.Getenv("DOCKER_HOST")
		defer os.Setenv("DOCKER_HOST", hidden)
		if os.Setenv("DOCKER_HOST", real); !set {
			os.Unsetenv("DOCKER_HOST")
		}
		return s.Exec(t, "sh", "-c", script)
	}
	g.stopped()
	os.Unsetenv(fakeSSHDir)
	g.start()
	g.Places.SSH, g.Places.SSHArgs = "", []string{"-F", cfg}
	add := func(host, code, say string) {
		t.Helper()
		var no Refusal
		if g.ask("POST", "/v1/docker/places", `{"host":"`+host+`"}`, 422, &no); no.Code != code || !strings.Contains(no.Error, say) {
			t.Errorf("%s: %+v, want %s with %q", host, no, code, say)
		}
	}
	add("root", codeNoDocker, "no Docker on root")
	add("asks", codePassword, "password")
	add("new", codeHostKey, "compare the key")

	// Docker is there from now on.
	engine := filepath.Join(g.ws, "engine.sock")
	serveSocket(t, engine, engineWith("web", "db"))
	back := exec.Command("ssh", "-F", cfg, "-N", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "RemoteCommand=none", "-o", "RequestTTY=no",
		"-o", "ExitOnForwardFailure=yes", "-R", "/var/run/docker.sock:"+engine, "root")
	back.Stderr = io.Discard
	sshm.ProcessGroup(back)
	if err := back.Start(); err != nil {
		t.Fatal(err)
	}
	over := make(chan struct{})
	go func() { back.Wait(); close(over) }()
	t.Cleanup(func() { sshm.StopGroup(back, over) })
	for end := time.Now().Add(15 * time.Second); !strings.Contains(inside("ls /var/run/docker.sock 2>/dev/null || true"), "docker.sock"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no socket there")
		}
	}
	add("ana", codeNoPermission, "sudo usermod -aG docker ana")

	p := g.add("root")
	if p.Status.Health != Healthy || p.Containers.Running != 2 {
		t.Fatalf("%+v", p)
	}
	sv := g.servers["root"].server
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if size, used := sv.room(time.Now()); size > used && used > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no size of the disk")
		}
	}
	if fi, err := os.Stat(filepath.Dir(sv.tunnel.local)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the socket's folder: %v %v", fi, err)
	}

	// The server drops the connection: it comes back by itself, and only one
	// ssh runs. The other way round (-R) must stay.
	first := g.procs()
	syskill(first[0])
	for end := time.Now().Add(20 * time.Second); len(g.procs()) != 1 || slices.Equal(g.procs(), first); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no new ssh: %v", g.procs())
		}
	}
	g.until("root", "healthy", func(s Status) bool { return s.Health == Healthy })
	if err := g.At("root").Service.Containers(); len(err.Containers) != 2 {
		t.Errorf("%+v", err)
	}

	// Its sshd forwards nothing any more.
	inside(`printf '#!/bin/sh\necho 1.57\n' > /usr/bin/docker; chmod +x /usr/bin/docker; echo 'AllowStreamLocalForwarding no' >> /etc/ssh/sshd_config; kill -HUP 1`)
	time.Sleep(time.Second)
	sv.tunnel.kick()
	st := g.until("root", "a fault", func(s Status) bool { return s.Health == Fault })
	if !strings.Contains(st.Why, "AllowStreamLocalForwarding") {
		t.Errorf("%+v", st)
	}
	pids := g.procs()
	g.stopped()
	for _, pid := range pids {
		if alive(pid) {
			t.Errorf("ssh %d still runs", pid)
		}
	}
}
