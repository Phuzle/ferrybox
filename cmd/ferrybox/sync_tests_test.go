package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/drill"
	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

func TestTestRef(t *testing.T) {
	for in, want := range map[string]string{"a": "a||", "a/b": "a|b|", "a/b@t": "a|b|t", "a/b@latest": "a|b|", "": "", "/b": "", "a/": "", "a@t": "", "a/b@": ""} {
		app, job, tag, err := testRef(in)
		if got := app + "|" + job + "|" + tag; (err != nil) != (want == "") || err == nil && got != want {
			t.Errorf("%q: %s %v", in, got, err)
		}
	}
}

// The commands against a daemon, with the real program as the one that
// opens the database.
func TestSyncTestCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("not supported there")
	}
	exe := filepath.Join(t.TempDir(), "ferrybox")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	ws := shortTempDir(t)
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return secrets.NewMemory(), nil }}
	tests := &drill.Tester{Sync: svc, NoSchedules: true, Free: func(string) (int64, error) { return 1 << 40, nil },
		Checker: &sqlitecheck.Checker{Program: exe, Args: []string{sqlitecheck.Command}}}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{svc, tests}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())

	// ferrybox's own database will do as a backup.
	db := filepath.Join(t.TempDir(), "copy.db")
	if _, err := d.DB().Exec(`VACUUM INTO ?`, db); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	st, ctx := svc.Store(), context.Background()
	if err := st.AddPulledTenant(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	put := func(b []byte) protocol.BlobRef {
		dg := protocol.Digest(b)
		if _, err := st.PutBlob(ctx, "shop", dg, int64(len(b)), store.Raw, bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
		return protocol.BlobRef{Digest: dg, Size: int64(len(b))}
	}
	size := int64(len(data))
	e := protocol.Entry{Path: "db/app.db", Type: "file", Size: &size}
	for _, n := range chunk.Split(data) {
		e.Blobs = append(e.Blobs, put(data[:n]))
		data = data[n:]
	}
	five := int64(5)
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: chunk.ID, Created: "2026-12-18T10:00:00Z",
		Client: protocol.Client{Name: "t", Version: "1"}, Sources: []protocol.Source{{Name: "db", Kind: "sqlite"}, {Name: "pg", Kind: "postgres"}},
		Entries: []protocol.Entry{e, {Path: "pg/dump", Type: "file", Size: &five, Blobs: []protocol.BlobRef{put([]byte("dump!"))}}}}
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ref := put(b)
	if _, _, err := st.Commit(ctx, "shop", "data", "t1", ref.Digest, ref.Size); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		args string
		code int
		want string
	}{
		{"tests", exitOK, "No test restores yet"},
		{"test", exitUsage, "Usage"},
		{"test shop@t1", exitUsage, "is not <app>"},
		{"test nope", exitError, "no such"},
		{"test shop/data@t1", exitOK, "passed in part"},
		{"test shop -json", exitOK, `"result": "partial"`},
		{"tests ls shop", exitOK, "Not fully tested: pg"},
		{"tests show 1", exitOK, "sync_tenants"},
		{"tests show 1", exitOK, "Not tested, only checked that the bytes are intact"},
		{"tests show 99", exitError, "not found"},
		{"tests show x", exitUsage, "not a test's id"},
		{"tests cancel 1", exitError, "not running any more"},
		{"tests schedule shop", exitUsage, "Usage"},
		{"tests schedule shop daily", exitUsage, "Usage"},
		{"tests schedule shop week", exitOK, "every week"},
		{"tests schedule nope week", exitError, "no such"},
		{"tests schedule", exitOK, "every week"},
	} {
		code, out, errOut := runCLI(append([]string{"sync", "-workspace", ws}, strings.Fields(c.args)...)...)
		if code != c.code || !strings.Contains(out+errOut, c.want) {
			t.Errorf("sync %s: %d, want %d with %q:\n%s%s", c.args, code, c.code, c.want, out, errOut)
		}
	}
}
