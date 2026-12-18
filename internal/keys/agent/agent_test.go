package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	sshagent "golang.org/x/crypto/ssh/agent"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// shortTempDir is a temp folder short enough for a unix socket path (104
// bytes on macOS); t.TempDir adds the test name.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fba")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

type fixture struct {
	m                       *keys.Manager
	ed, ec, rsa, pub, sk, f keys.Key
}

// newFixture makes a Manager with one key of each kind the agent must
// handle: signable (Ed25519, ECDSA, RSA, a key file) and not (public only,
// security key).
func newFixture(t *testing.T, withRSA bool) *fixture {
	t.Helper()
	ctx := context.Background()
	m := keys.NewManager(store.NewMemory(), keys.NewMemRepo(), t.TempDir())
	fx := &fixture{m: m}
	var err error
	if fx.ed, err = m.New(ctx, keys.NewRequest{Name: "ed", Comment: "ed@test"}); err != nil {
		t.Fatal(err)
	}
	pass := []byte("agent-test-" + "pass")
	if fx.ec, err = m.New(ctx, keys.NewRequest{Name: "ec", Type: keys.ECDSA, Bits: 384, Passphrase: pass}); err != nil {
		t.Fatal(err)
	}
	if fx.f, err = m.New(ctx, keys.NewRequest{Name: "filed", File: true}); err != nil {
		t.Fatal(err)
	}
	if withRSA {
		if fx.rsa, err = m.New(ctx, keys.NewRequest{Name: "rsa", Type: keys.RSA}); err != nil {
			t.Fatal(err)
		}
	}
	g, err := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pubPath := filepath.Join(t.TempDir(), "elsewhere.pub")
	if err := os.WriteFile(pubPath, []byte(keys.AuthorizedLine(g.Pub, "")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fx.pub, err = m.Import(ctx, keys.ImportRequest{Path: pubPath}); err != nil {
		t.Fatal(err)
	}
	// A security key as T-04 records it; the agent must not offer it.
	g2, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	info, _ := keys.Describe(g2.Pub)
	fx.sk = keys.Key{ID: info.ID, Name: "yubi", Type: keys.Ed25519SK, Bits: 256, Fingerprint: info.Fingerprint,
		PublicKey: info.AuthorizedKey, Location: keys.OnSecurityKey}
	if err := m.Repo.Add(fx.sk); err != nil {
		t.Fatal(err)
	}
	return fx
}

// serve starts a Server for a and returns a client connected to it.
func serve(t *testing.T, a *Agent) (sshagent.ExtendedAgent, *Server) {
	t.Helper()
	srv, err := Listen(filepath.Join(shortTempDir(t), SocketName), a)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	t.Cleanup(func() {
		srv.Close()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	c, err := net.Dial("unix", srv.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return sshagent.NewClient(c), srv
}

func pubOf(t *testing.T, k keys.Key) ssh.PublicKey {
	t.Helper()
	pub, _, err := keys.ParsePublic([]byte(k.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func TestAgentListAndSign(t *testing.T) {
	fx := newFixture(t, true)
	client, srv := serve(t, New(fx.m, nil, nil))

	st, err := os.Stat(srv.Path())
	if err != nil || st.Mode()&fs.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Errorf("socket mode: %v %v", st.Mode(), err)
	}

	list, err := client.List()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, k := range list {
		names = append(names, k.Comment)
	}
	slices.Sort(names)
	if want := []string{"ec", "ed", "filed", "rsa"}; !slices.Equal(names, want) {
		t.Errorf("listed %v, want %v (no public-only or security keys)", names, want)
	}

	data := make([]byte, 32)
	rand.Read(data)
	// No SHA-1: ssh-rsa without a SHA-2 flag is refused.
	if _, err := client.Sign(pubOf(t, fx.rsa), data); err == nil {
		t.Error("made a SHA-1 ssh-rsa signature")
	}
	for _, k := range []keys.Key{fx.ed, fx.ec, fx.f} {
		pub := pubOf(t, k)
		sig, err := client.Sign(pub, data)
		if err != nil {
			t.Fatalf("sign with %s: %v", k.Name, err)
		}
		if err := pub.Verify(data, sig); err != nil {
			t.Errorf("%s: signature does not verify: %v", k.Name, err)
		}
	}
	// RSA with the SHA-2 flags ssh sends.
	rsaPub := pubOf(t, fx.rsa)
	for flag, algo := range map[sshagent.SignatureFlags]string{
		sshagent.SignatureFlagRsaSha256: ssh.KeyAlgoRSASHA256,
		sshagent.SignatureFlagRsaSha512: ssh.KeyAlgoRSASHA512,
	} {
		sig, err := client.SignWithFlags(rsaPub, data, flag)
		if err != nil {
			t.Fatal(err)
		}
		if sig.Format != algo {
			t.Errorf("flag %d: format %s, want %s", flag, sig.Format, algo)
		}
		if err := rsaPub.Verify(data, sig); err != nil {
			t.Errorf("%s does not verify: %v", algo, err)
		}
	}
	// Keys the agent does not hold.
	for _, k := range []keys.Key{fx.pub, fx.sk} {
		if _, err := client.Sign(pubOf(t, k), data); err == nil {
			t.Errorf("signed with %s (%s)", k.Name, k.Location)
		}
	}
	stranger, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if _, err := client.Sign(stranger.Pub, data); err == nil {
		t.Error("signed with a key ferrybox does not have")
	}
}

func TestAgentRefusesChanges(t *testing.T) {
	fx := newFixture(t, false)
	client, _ := serve(t, New(fx.m, nil, nil))
	g, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if err := client.Add(sshagent.AddedKey{PrivateKey: g.Private}); err == nil {
		t.Error("add accepted")
	}
	if err := client.Remove(pubOf(t, fx.ed)); err == nil {
		t.Error("remove accepted")
	}
	if err := client.RemoveAll(); err == nil {
		t.Error("remove all accepted")
	}
	if err := client.Lock([]byte("x")); err == nil {
		t.Error("lock accepted")
	}
	if err := client.Unlock([]byte("x")); err == nil {
		t.Error("unlock accepted")
	}
	if _, err := client.Extension("session-bind@openssh.com", nil); !errors.Is(err, sshagent.ErrExtensionUnsupported) {
		t.Errorf("extension: %v", err)
	}
	if list, _ := client.List(); len(list) != 3 {
		t.Errorf("keys changed: %d listed", len(list))
	}
	// In process too.
	a := New(fx.m, nil, nil)
	if _, err := a.Signers(); !errors.Is(err, ErrRefused) {
		t.Errorf("Signers: %v", err)
	}
}

func TestAgentConfirm(t *testing.T) {
	fx := newFixture(t, false)
	var mu sync.Mutex
	var seen []Request
	allow := true
	confirm := ConfirmFunc(func(_ context.Context, r Request) error {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r)
		if !allow {
			return errors.New("touch id cancelled")
		}
		return nil
	})
	a := New(fx.m, confirm, nil)
	pub := pubOf(t, fx.ed)
	data := []byte("session hash")
	if _, err := a.Sign(pub, data); err != nil {
		t.Fatal(err)
	}
	allow = false
	if _, err := a.Sign(pub, data); !errors.Is(err, ErrDenied) {
		t.Errorf("denied sign: %v", err)
	}
	if len(seen) != 2 || seen[0].Key.Name != "ed" || seen[0].Algorithm != ssh.KeyAlgoED25519 || seen[0].DataLen != len(data) || seen[0].Time.IsZero() {
		t.Errorf("confirm requests: %+v", seen)
	}
	// Listing does not ask.
	if _, err := a.List(); err != nil || len(seen) != 2 {
		t.Errorf("list asked the confirmer: %v", err)
	}
}

func TestServerSocket(t *testing.T) {
	fx := newFixture(t, false)
	a := New(fx.m, nil, nil)
	dir := shortTempDir(t)

	// A regular file in the way is not replaced.
	path := filepath.Join(dir, SocketName)
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(path, a); err == nil {
		t.Error("Listen replaced a regular file")
	}
	os.Remove(path)

	// A stale socket is replaced.
	stale, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()
	srv, err := Listen(path, a)
	if err != nil {
		t.Fatalf("over a stale socket: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()

	// Close ends open connections, Serve returns nil, the socket is gone.
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sshagent.NewClient(c).List(); err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("Serve after Close: %v", err)
	}
	if _, err := sshagent.NewClient(c).List(); err == nil {
		t.Error("connection still served after Close")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket left behind: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}
