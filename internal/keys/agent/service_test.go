package agent

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"testing"
	"time"

	sshagent "golang.org/x/crypto/ssh/agent"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// TestServiceInDaemon starts a real daemon with the agent service and signs
// through <workspace>/agent.sock with a key made through the database.
func TestServiceInDaemon(t *testing.T) {
	ctx := context.Background()
	ws := daemon.Workspace{Dir: shortTempDir(t)}
	secrets := store.NewMemory()

	// Make a key the way `ferrybox keys new` does, before the daemon runs.
	d, err := db.Open(ctx, ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := keys.OpenManager(secrets, d.DB)
	if err != nil {
		t.Fatal(err)
	}
	k, err := m.New(ctx, keys.NewRequest{Name: "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()

	svc := &Service{OpenStore: func(string) (store.Store, error) { return secrets, nil }}
	dm, err := daemon.Start(ctx, daemon.Options{Workspace: ws, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			dm.Shutdown(context.Background())
		}
	})

	sock := ws.AgentSocketPath()
	st, err := os.Stat(sock)
	if err != nil || st.Mode()&fs.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("agent socket: %v %v", st, err)
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	client := sshagent.NewClient(c)
	list, err := client.List()
	if err != nil || len(list) != 1 || list[0].Comment != "laptop" {
		t.Fatalf("list: %v %v", list, err)
	}
	pub := pubOf(t, k)
	data := []byte("through the daemon")
	sig, err := client.Sign(pub, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := pub.Verify(data, sig); err != nil {
		t.Error(err)
	}

	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := dm.Shutdown(sctx); err != nil {
		t.Errorf("shutdown: %v", err)
	}
	stopped = true
	if _, err := os.Stat(sock); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("agent socket left after shutdown: %v", err)
	}
	if _, err := client.List(); err == nil {
		t.Error("agent still answers after shutdown")
	}
}

// A secret store that cannot open stops the daemon from starting, loudly.
func TestServiceStoreFailure(t *testing.T) {
	ws := daemon.Workspace{Dir: shortTempDir(t)}
	svc := &Service{OpenStore: func(string) (store.Store, error) { return nil, store.ErrUnavailable }}
	_, err := daemon.Start(context.Background(), daemon.Options{Workspace: ws, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{svc}})
	if !errors.Is(err, store.ErrUnavailable) {
		t.Errorf("start: %v", err)
	}
	if _, err := os.Stat(ws.AgentSocketPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket exists after a failed start: %v", err)
	}
}
