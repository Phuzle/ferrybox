package agent

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	sshagent "golang.org/x/crypto/ssh/agent"
)

func TestAgentRefusesSHA1InProcess(t *testing.T) {
	fx := newFixture(t, true)
	a := New(fx.m, nil, nil)
	if _, err := a.Sign(pubOf(t, fx.rsa), []byte("x")); !errors.Is(err, ErrSHA1) {
		t.Errorf("Sign RSA without flags: %v", err)
	}
	if sig, err := a.SignWithFlags(pubOf(t, fx.rsa), []byte("x"), sshagent.SignatureFlagRsaSha256); err != nil || sig.Format != "rsa-sha2-256" {
		t.Errorf("rsa-sha2-256: %v %v", sig, err)
	}
}

// Close ends a confirmation that is waiting (Touch ID in M6) at once.
func TestCloseCancelsPendingConfirm(t *testing.T) {
	fx := newFixture(t, false)
	asked := make(chan struct{})
	confirm := ConfirmFunc(func(ctx context.Context, r Request) error {
		close(asked)
		<-ctx.Done()
		return ctx.Err()
	})
	srv, err := Listen(filepath.Join(shortTempDir(t), SocketName), New(fx.m, confirm, nil))
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	c, err := net.Dial("unix", srv.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	signed := make(chan error, 1)
	go func() {
		_, err := sshagent.NewClient(c).Sign(pubOf(t, fx.ed), []byte("x"))
		signed <- err
	}()
	<-asked
	start := time.Now()
	if err := srv.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Close took %v with a confirmation pending", d)
	}
	if err := <-signed; err == nil {
		t.Error("sign succeeded during shutdown")
	}
}

// A Close that is still waiting for a stuck handler must not delete the
// socket of an agent started after it at the same path.
func TestSlowCloseKeepsNewSocket(t *testing.T) {
	fx := newFixture(t, false)
	release := make(chan struct{})
	asked := make(chan struct{})
	stuck := ConfirmFunc(func(ctx context.Context, r Request) error {
		close(asked)
		<-release // ignores ctx, like a hung prompt
		return nil
	})
	path := filepath.Join(shortTempDir(t), SocketName)
	old, err := Start(path, New(fx.m, stuck, nil))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := net.Dial("unix", path)
	defer c.Close()
	signed := make(chan error, 1)
	go func() {
		_, err := sshagent.NewClient(c).Sign(pubOf(t, fx.ed), []byte("x"))
		signed <- err
	}()
	<-asked
	closed := make(chan error, 1)
	go func() { closed <- old.Close() }()
	// The old socket is gone as soon as the listener closes.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("old socket still there")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A new agent takes the path while the old Close is still waiting.
	fresh, err := Start(path, New(fx.m, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	close(release)
	if err := <-closed; err != nil {
		t.Errorf("old Close: %v", err)
	}
	if err := <-signed; err == nil {
		t.Error("the stuck sign succeeded after Stop")
	}
	c2, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("the new agent's socket was removed: %v", err)
	}
	defer c2.Close()
	if _, err := sshagent.NewClient(c2).List(); err != nil {
		t.Errorf("new agent: %v", err)
	}
}

func TestListenNeedsPrivateFolder(t *testing.T) {
	fx := newFixture(t, false)
	dir := shortTempDir(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(filepath.Join(dir, SocketName), New(fx.m, nil, nil)); err == nil {
		t.Error("Listen in a folder others can enter")
	}
}

func TestConnectionCapAndIdle(t *testing.T) {
	fx := newFixture(t, false)
	old := IdleTimeout
	IdleTimeout = 300 * time.Millisecond
	t.Cleanup(func() { IdleTimeout = old })
	_, srv := serve(t, New(fx.m, nil, nil)) // one connection already open
	var conns []net.Conn
	t.Cleanup(func() {
		for _, c := range conns {
			c.Close()
		}
	})
	for len(conns) < MaxConns-1 {
		c, err := net.Dial("unix", srv.Path())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		if _, err := sshagent.NewClient(c).List(); err != nil {
			t.Fatalf("conn %d: %v", len(conns), err)
		}
	}
	extra, err := net.Dial("unix", srv.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	if _, err := sshagent.NewClient(extra).List(); err == nil {
		t.Error("connection over MaxConns was served")
	}
	// Idle connections are closed after IdleTimeout, freeing room.
	time.Sleep(IdleTimeout + 300*time.Millisecond)
	if _, err := sshagent.NewClient(conns[0]).List(); err == nil {
		t.Error("idle connection still open")
	}
	c, err := net.Dial("unix", srv.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := sshagent.NewClient(c).List(); err != nil {
		t.Errorf("new connection after idle ones closed: %v", err)
	}
}
