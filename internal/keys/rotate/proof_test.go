package rotate

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func (e *env) prove(k keys.Key, dest string) error {
	e.t.Helper()
	p, err := newProof(context.Background(), e.m, k, dest, e.s.Remote)
	if err != nil {
		e.t.Fatal(err)
	}
	defer p.Close()
	return p.login(context.Background(), p.remote)
}

// The ways an ordinary "ssh -i new" gets in without the new key.
func TestProofUsesOnlyItsKey(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	nk := e.newKey("next")
	srv := e.server(sshdtest.Options{})
	e.alias("web", srv, "ControlPath "+filepath.Join(e.dir, "cm"))

	// The old key is in the configuration, and a master connection is open.
	master := exec.Command("ssh", "-F", e.path("config"), "-M", "-N", "web")
	if err := master.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { master.Process.Kill(); master.Wait() }()
	for range 100 {
		if _, err := os.Stat(filepath.Join(e.dir, "cm")); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := sshRun("-F", e.path("config"), "-o", "IdentityFile="+e.path("nothing"), "web", "true"); err != nil {
		t.Fatalf("the master does not let anyone in, so this proves nothing: %v", err)
	}
	if err := e.prove(nk, "web"); err == nil || sshm.Classify(err.Error()) != "auth_failed" {
		t.Errorf("a key that is not on the server: %v", err)
	}
	if err := e.prove(e.old, "web"); err != nil {
		t.Errorf("a key that is: %v", err)
	}

	// An account that lets anyone in: ssh works, no key was used.
	open := sshdtest.StartWith(t, sshdtest.Options{User: "alice", Password: "x" + newID(), NoPenalties: true})
	open.Exec(t, "sh", "-c", `passwd -d alice >/dev/null; echo 'PermitEmptyPasswords yes' >> /etc/ssh/sshd_config; kill -HUP 1; sleep 1`)
	e.trust(open)
	e.alias("open", open, "User alice")
	if err := e.prove(nk, "open"); !errors.Is(err, keys.ErrUnproved) {
		t.Errorf("a server that lets anyone in: %v, want ErrUnproved", err)
	}
}

// The agent's folder is private and goes away with the proof; the private
// key is never in it.
func TestProofFolder(t *testing.T) {
	e := newEnv(t)
	e.config("Host web\n  HostName 127.0.0.1\n  Port 1\n  ProxyJump me@hop:2222\n  LocalForward 1234 localhost:1\n  RemoteCommand rm\n  CertificateFile " + e.path("cert") + "\n  ForwardAgent yes\n  SendEnv SECRET\n")
	p, err := newProof(context.Background(), e.m, e.old, "web", e.s.Remote)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p.dir)
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("folder %v %v", st.Mode(), err)
	}
	filepath.WalkDir(p.dir, func(path string, d fs.DirEntry, _ error) error {
		if d.Type().IsRegular() {
			b, _ := os.ReadFile(path)
			if keys.LooksPrivate(b) {
				t.Errorf("%s holds a private key", path)
			}
		}
		return nil
	})
	b, _ := os.ReadFile(filepath.Join(p.dir, "config"))
	cfg := strings.ToLower(string(b))
	for _, no := range []string{"localforward", "remotecommand rm", strings.ToLower(e.path("cert")), "sendenv", "forwardagent yes", "proxyjump"} {
		if strings.Contains(cfg, no) {
			t.Errorf("the proof's config has %q:\n%s", no, b)
		}
	}
	if !strings.Contains(string(b), "ssh://me@hop:2222") {
		t.Errorf("no way through the jump host:\n%s", b)
	}
	p.Close()
	if _, err := os.Stat(p.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}

func TestGate(t *testing.T) {
	g := newGate()
	var now, most atomic.Int32
	var mu sync.Mutex
	on := map[string]int{}
	var wg sync.WaitGroup
	for i := range 40 {
		addr := string(rune('a' + i%8))
		wg.Go(func() {
			leave, err := g.enter(t.Context(), addr)
			if err != nil {
				t.Error(err)
				return
			}
			defer leave()
			if n := now.Add(1); n > most.Load() {
				most.Store(n)
			}
			mu.Lock()
			on[addr]++
			if on[addr] > 1 {
				t.Errorf("two logins at once on %s", addr)
			}
			mu.Unlock()
			time.Sleep(3 * time.Millisecond)
			mu.Lock()
			on[addr]--
			mu.Unlock()
			now.Add(-1)
		})
	}
	wg.Wait()
	if most.Load() != 4 {
		t.Errorf("%d at once, want 4", most.Load())
	}
	if a, b := machine("root@h:22 via j"), machine("bob@h:22"); a != b || a != "h:22" {
		t.Errorf("machine: %q %q", a, b)
	}
}

func TestHopDest(t *testing.T) {
	for in, want := range map[string]string{
		"j": "j", "me@j": "me@j", "me@j:22": "ssh://me@j:22", "[::1]:22": "ssh://[::1]:22", "[::1]": "::1", "::1": "::1", "ssh://j:2": "ssh://j:2",
	} {
		if got := hopDest(in); got != want {
			t.Errorf("hopDest(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"-oProxyCommand=x", ""} {
		if _, err := jumpCommand("ssh", nil, bad); err == nil {
			t.Errorf("jump %q was taken", bad)
		}
	}
}

// Clones of one image can look like one authorized_keys: the message must not
// claim they are, and must say how to go on.
func TestSameFileMessage(t *testing.T) {
	a, b := &Server{ID: 1, Dest: "a", State: Ready, fileID: "0:1:2.3"}, &Server{ID: 2, Dest: "b", State: Offline, fileID: "0:1:2.3"}
	r := &run{old: keys.Key{Name: "laptop"}, servers: []*Server{a, b}}
	if why := r.blocked(a); !strings.Contains(why, "seems to have the same authorized_keys") || !strings.Contains(why, "keys rotate -skip b laptop") {
		t.Errorf("blocked: %q", why)
	}
	b.State = Skipped
	if why := r.blocked(a); why != "" {
		t.Errorf("still blocked after a skip: %q", why)
	}
}
