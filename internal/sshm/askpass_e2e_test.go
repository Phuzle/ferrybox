package sshm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// buildFerrybox builds the ferrybox command, which is the askpass helper.
func buildFerrybox(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "ferrybox")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "github.com/Phuzle/ferrybox/cmd/ferrybox").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func randomPassword() string {
	b := make([]byte, 12)
	rand.Read(b)
	return "pw-" + hex.EncodeToString(b)
}

// e2eSSH runs the system ssh as the daemon does: registered with Askpass,
// with its environment, the real peer check on the socket, and the built
// ferrybox as SSH_ASKPASS. Only the -F config file is read (never the real
// ~/.ssh).
type e2eSSH struct {
	t    *testing.T
	e    *askpassEnv
	cfg  string
	home string
}

type e2eResult struct {
	out string
	err error
}

func (s e2eSSH) start(host string) chan e2eResult {
	cmd := exec.Command("ssh", "-F", s.cfg, "--", host, "echo ferrybox-askpass-ok")
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SSH_AUTH_SOCK=") && !strings.HasPrefix(kv, "HOME=") && !strings.HasPrefix(kv, "DISPLAY=") {
			env = append(env, kv)
		}
	}
	run := s.e.a.Prepare(host, "e2e")
	cmd.Env = append(append(env, "HOME="+s.home), run.Env()...)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	done := make(chan e2eResult, 1)
	if err := cmd.Start(); err != nil {
		done <- e2eResult{"", err}
		return done
	}
	run.Started(cmd.Process.Pid)
	go func() {
		err := cmd.Wait()
		// As forwards do: the server's refusal, from ssh's own stderr.
		var login LoginLines
		for _, l := range strings.Split(out.String(), "\n") {
			login.Line(strings.TrimSpace(l))
		}
		run.Done(login.Refused())
		done <- e2eResult{out.String(), err}
	}()
	return done
}

// prompt waits for the one held question; if ssh ends first, the test
// fails with its output.
func (s e2eSSH) prompt(done chan e2eResult) PromptView {
	s.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ps := s.e.a.Prompts(); len(ps) == 1 {
			return ps[0]
		}
		select {
		case r := <-done:
			s.t.Fatalf("ssh ended before asking: %v\n%s", r.err, r.out)
		default:
		}
	}
	s.t.Fatal("no held question")
	return PromptView{}
}

func newE2E(t *testing.T, cfg string) e2eSSH {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	e := startAskpass(t, time.Hour)
	e.a.Executable = buildFerrybox(t)
	e.a.Settings = func(ctx context.Context, host string) (map[string]string, error) {
		out, err := exec.CommandContext(ctx, "ssh", "-F", cfg, "-G", "--", host).Output()
		if err != nil {
			return nil, err
		}
		m := map[string]string{}
		for _, l := range strings.Split(string(out), "\n") {
			if k, v, ok := strings.Cut(l, " "); ok {
				if _, seen := m[k]; !seen {
					m[k] = v
				}
			}
		}
		return m, nil
	}
	serveAskpass(t, e.a)
	return e2eSSH{t: t, e: e, cfg: cfg, home: t.TempDir()}
}

const e2eOptions = `    StrictHostKeyChecking yes
    PubkeyAuthentication no
    PreferredAuthentications password
    IdentityAgent none
    ConnectTimeout 20
`

// TestAskpassPasswordLoginEndToEnd: the system ssh logs in to a
// password-only user on a real sshd, its questions held until answered (as
// `ferrybox prompts answer` does); then a saved password logs in without
// asking, and a wrong saved one is not retried: the question is held
// again, and a dismissal fails the ssh. A process that is not ssh's
// helper, even with the same environment, gets nothing.
func TestAskpassPasswordLoginEndToEnd(t *testing.T) {
	password := randomPassword()
	srv := sshdtest.StartWith(t, sshdtest.Options{User: "alice", Password: password})
	dir := t.TempDir()
	kh := filepath.Join(dir, "known_hosts")
	os.WriteFile(kh, []byte(srv.HostKeyLines(t, "[127.0.0.1]:"+srv.Port)), 0o600)
	cfg := filepath.Join(dir, "config")
	host := "    HostName 127.0.0.1\n    Port " + srv.Port + "\n    User alice\n    UserKnownHostsFile " + kh + "\n" + e2eOptions
	// e2e1 asks once only: a refusal shows only in ssh's stderr.
	os.WriteFile(cfg, []byte("Host e2e\n"+host+"Host e2e1\n    NumberOfPasswordPrompts 1\n"+host), 0o600)
	s := newE2E(t, cfg)

	// 1. Held, then answered.
	done := s.start("e2e")
	p := s.prompt(done)
	if p.Kind != KindPassword || p.Host != "e2e" || !strings.Contains(p.Text, "alice@127.0.0.1") || p.Note != "" {
		t.Fatalf("prompt %+v", p)
	}
	if err := s.e.a.Answer(p.ID, []byte(password), true); err != nil {
		t.Fatal(err) // -save: the host's own question
	}
	if r := <-done; r.err != nil || !strings.Contains(r.out, "ferrybox-askpass-ok") {
		t.Fatalf("answered login: %v\n%s", r.err, r.out)
	}

	// 2. The saved password: no question.
	if r := <-s.start("e2e"); r.err != nil || !strings.Contains(r.out, "ferrybox-askpass-ok") {
		t.Fatalf("saved login: %v\n%s", r.err, r.out)
	}
	if ps := s.e.a.Prompts(); len(ps) != 0 {
		t.Errorf("asked with a saved password: %+v", ps)
	}

	// 3. Not ssh's helper: the built ferrybox run with the same environment
	// by another process gets 403 and no password.
	helper := exec.Command(s.e.a.Executable, "alice@127.0.0.1's password: ")
	run := s.e.a.Prepare("e2e", "x")
	helper.Env = append(os.Environ(), run.Env()...)
	out, err := helper.Output()
	if err == nil || strings.Contains(string(out), password) {
		t.Errorf("a non-ssh client got %q (%v)", out, err)
	}

	// 4. A wrong saved password is tried once, then held; dismissing fails
	// the ssh, and the next ssh does not try it again.
	SavePassword(s.e.st, "e2e", []byte("wrong-"+password))
	done = s.start("e2e")
	p = s.prompt(done)
	if !strings.Contains(p.Note, "refused") {
		t.Errorf("note %q", p.Note)
	}
	s.e.a.Dismiss(p.ID)
	select {
	case r := <-done:
		if r.err == nil || strings.Contains(r.out, "ferrybox-askpass-ok") {
			t.Errorf("dismissed login succeeded:\n%s", r.out)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("ssh still running after the dismissal")
	}

	// 5. (T-37) ssh does not ask again (NumberOfPasswordPrompts 1): the
	// server's "Permission denied" in its stderr is the evidence, and the
	// next ssh (a forward's restart) does not send the password again.
	SavePassword(s.e.st, "e2e1", []byte("wrong-"+password))
	if r := <-s.start("e2e1"); r.err == nil || !strings.Contains(r.out, "Permission denied") {
		t.Fatalf("wrong saved password, one prompt: %v\n%s", r.err, r.out)
	}
	done = s.start("e2e1")
	p = s.prompt(done)
	if !strings.Contains(p.Note, "refused earlier") {
		t.Errorf("after a refusal seen in stderr: note %q", p.Note)
	}
	s.e.a.Dismiss(p.ID)
	<-done

	if strings.Contains(strings.Join(s.e.n.all(), "\n"), password) {
		t.Error("the password is in a notification")
	}
}

// TestAskpassProxyJumpEndToEnd (T-31 item 1): the target is reached only
// through a jump host. The jump's ssh -W asks for the jump's password: it
// must not get the target's saved password, and -save must not save the
// jump's password under the target. The target's own question then gets
// the target's saved password.
func TestAskpassProxyJumpEndToEnd(t *testing.T) {
	jumpPW, targetPW := randomPassword(), randomPassword()
	if testing.Short() || os.Getenv("FERRYBOX_NO_DOCKER") == "1" {
		t.Skip("end-to-end ssh test")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := exec.CommandContext(ctx, "docker", "info").Run()
	cancel()
	if err != nil {
		t.Skip("docker does not answer")
	}
	network := sshdtest.Network(t)
	jump := sshdtest.StartWith(t, sshdtest.Options{User: "alice", Password: jumpPW, Network: network, AllowForwarding: true})
	target := sshdtest.StartWith(t, sshdtest.Options{User: "bob", Password: targetPW, Network: network, NoPublish: true})

	dir := t.TempDir()
	kh := filepath.Join(dir, "known_hosts")
	os.WriteFile(kh, []byte(jump.HostKeyLines(t, "[127.0.0.1]:"+jump.Port)+target.HostKeyLines(t, target.Name)), 0o600)
	cfg := filepath.Join(dir, "config")
	os.WriteFile(cfg, []byte("Host jump\n    HostName 127.0.0.1\n    Port "+jump.Port+"\n    User alice\n    UserKnownHostsFile "+kh+"\n"+e2eOptions+
		"\nHost target\n    HostName "+target.Name+"\n    User bob\n    ProxyJump jump\n    UserKnownHostsFile "+kh+"\n"+e2eOptions), 0o600)
	s := newE2E(t, cfg)
	if err := SavePassword(s.e.st, "target", []byte(targetPW)); err != nil {
		t.Fatal(err)
	}

	done := s.start("target")
	p := s.prompt(done)
	if p.Host != "target" || !strings.Contains(p.Text, "alice@127.0.0.1") || !strings.Contains(p.Note, "jump host") {
		t.Fatalf("jump's question: %+v", p)
	}
	if err := s.e.a.Answer(p.ID, []byte(jumpPW), true); err == nil {
		t.Fatal("-save of the jump's password accepted")
	}
	if err := s.e.a.Answer(p.ID, []byte(jumpPW), false); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || !strings.Contains(r.out, "ferrybox-askpass-ok") {
			t.Fatalf("login through the jump: %v\n%s", r.err, r.out)
		}
	case <-time.After(90 * time.Second):
		t.Fatalf("ssh through the jump still running; prompts %+v", s.e.a.Prompts())
	}
	if v, _ := s.e.st.Get(passwordID("target")); string(v) != targetPW {
		t.Error("the target's saved password changed")
	}
	if ps := s.e.a.Prompts(); len(ps) != 0 {
		t.Errorf("the target's own question was held: %+v", ps)
	}
}
