package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	syncstore "github.com/Phuzle/ferrybox/internal/sync/store"
)

// syncWorkspace makes a workspace with tenant acme and two snapshots of
// job app, signed with keys in a memory secret store the CLI also uses.
func syncWorkspace(t *testing.T) string {
	t.Helper()
	ws := shortTempDir(t)
	sec := store.NewMemory()
	old := openSecrets
	openSecrets = func(string) (store.Store, error) { return sec, nil }
	t.Cleanup(func() { openSecrets = old })
	ctx := context.Background()
	d, err := db.Open(ctx, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st, err := syncstore.Open(syncstore.Options{Dir: filepath.Join(ws, "sync"), DB: d, Secrets: sec})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddTenant(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	commit := func(tag string, files map[string]string) {
		m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: "fastcdc-v1",
			Created: "2026-12-18T10:00:00Z", Client: protocol.Client{Name: "cli-test", Version: "1"},
			Labels:  map[string]string{"host": "web-1"},
			Sources: []protocol.Source{{Name: "files", Kind: "folder"}}}
		names := make([]string, 0, len(files))
		for n := range files {
			names = append(names, n)
		}
		sort.Strings(names)
		put := func(b []byte) string {
			dg := protocol.Digest(b)
			if _, err := st.PutBlob(ctx, "acme", dg, int64(len(b)), syncstore.Raw, bytes.NewReader(b)); err != nil {
				t.Fatal(err)
			}
			return dg
		}
		for _, n := range names {
			mode := uint32(0o644)
			e := protocol.Entry{Path: "files/" + n, Type: "file", Mode: &mode, Blobs: []protocol.BlobRef{}}
			size := int64(len(files[n]))
			e.Size = &size
			if size > 0 {
				e.Blobs = append(e.Blobs, protocol.BlobRef{Digest: put([]byte(files[n])), Size: size})
			}
			m.Entries = append(m.Entries, e)
		}
		mb, err := m.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Commit(ctx, "acme", "app", tag, put(mb), int64(len(mb))); err != nil {
			t.Fatal(err)
		}
	}
	commit("20261218T100000Z", map[string]string{"a.txt": "one", "b.txt": "two", "Readme": "R"})
	commit("20261218T110000Z", map[string]string{"a.txt": "one!", "c.txt": "three", "Readme": "R"})
	return ws
}

func TestSnapshotsCLI(t *testing.T) {
	ws := syncWorkspace(t)
	snap := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"snapshots", "-workspace", ws}, args...)...)
	}
	code, out, errOut := snap("ls")
	if code != exitOK || !strings.Contains(out, "acme/app") || !strings.Contains(out, "20261218T110000Z") || !strings.Contains(out, "30 days, at least 7") {
		t.Fatalf("ls: %d %q %q", code, out, errOut)
	}
	code, out, _ = snap("ls", "acme/app")
	if code != exitOK || strings.Index(out, "20261218T110000Z") > strings.Index(out, "20261218T100000Z") {
		t.Errorf("ls job (newest first): %q", out)
	}
	code, out, errOut = snap("show", "acme/app", "-files")
	if code != exitOK || !strings.Contains(out, "acme/app@20261218T110000Z (receipt verified)") || !strings.Contains(out, "files/c.txt") ||
		!strings.Contains(out, "host=web-1") || !strings.Contains(out, "files (folder)") {
		t.Errorf("show: %d %q %q", code, out, errOut)
	}
	code, out, errOut = snap("diff", "acme/app@20261218T100000Z", "@20261218T110000Z")
	want := "~ files/a.txt  (size 3 → 4)\n  - files/b.txt\n  + files/c.txt\n1 added, 1 removed, 1 changed."
	if code != exitOK || !strings.Contains(out, want) {
		t.Errorf("diff: %d %q %q", code, out, errOut)
	}
	code, out, _ = snap("verify", "acme/app@20261218T100000Z")
	if code != exitOK || !strings.Contains(out, "is intact") || !strings.Contains(out, "3 blobs verified") {
		t.Errorf("verify: %d %q", code, out)
	}
	code, out, _ = snap("verify", "-json", "acme/app")
	var v struct{ OK bool }
	if json.Unmarshal([]byte(out), &v); code != exitOK || !v.OK {
		t.Errorf("verify -json: %d %q", code, out)
	}
	// Untrusted keys are refused.
	code, _, errOut = snap("verify", "acme/app", "-key", "ed25519:"+strings.Repeat("A", 43))
	if code != exitError || !strings.Contains(errOut, "receipt") {
		t.Errorf("untrusted key: %d %q", code, errOut)
	}

	code, out, _ = snap("keep", "acme/app")
	if code != exitOK || !strings.Contains(out, "keeps 30 days, at least 7") {
		t.Errorf("keep: %q", out)
	}
	code, out, _ = snap("keep", "acme/app", "-days", "3")
	if code != exitOK || !strings.Contains(out, "now keeps 3 days, at least 7") {
		t.Errorf("keep -days: %q", out)
	}
	if code, _, errOut := snap("keep", "acme/app", "-last", "0"); code != exitError {
		t.Errorf("keep -last 0: %d %q", code, errOut)
	}
	if code, _, _ := snap("keep", "acme/nope", "-days", "1"); code != exitError {
		t.Error("keep for an unknown job")
	}

	// The daemon is not running: scrub runs here.
	code, out, errOut = snap("scrub")
	if code != exitOK || !strings.Contains(out, "No scrub has run yet") {
		t.Errorf("scrub: %d %q %q", code, out, errOut)
	}
	code, out, errOut = snap("scrub", "-now")
	if code != exitOK || !strings.Contains(out, "7 blobs") || !strings.Contains(out, "0 bad") || !strings.Contains(errOut, "scrubbing here") {
		t.Errorf("scrub -now: %d %q %q", code, out, errOut)
	}
	// Damage a blob: scrub reports it and the snapshot, verify fails.
	blob := filepath.Join(ws, "sync", "tenants", "acme", "blobs", "sha256")
	var victim string
	filepath.WalkDir(blob, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && victim == "" {
			b, _ := os.ReadFile(p)
			if len(b) < 40 { // a small chunk, not a manifest
				victim = p
			}
		}
		return nil
	})
	os.WriteFile(victim, []byte("not zstd"), 0o600)
	code, out, _ = snap("verify", "acme/app@20261218T100000Z")
	code2, out2, _ := snap("verify", "acme/app@20261218T110000Z")
	if (code == exitOK) == (code2 == exitOK) && code == exitOK {
		t.Errorf("verify after damage: %q / %q", out, out2)
	}
	code, out, _ = snap("scrub", "-now")
	if code != exitError || !strings.Contains(out, "1 bad") || !strings.Contains(out, "Damaged blobs (1)") || !strings.Contains(out, "acme/app@") {
		t.Errorf("scrub -now after damage: %d %q", code, out)
	}

	for _, args := range [][]string{{}, {"frob"}, {"show"}, {"show", "a", "b"}, {"diff", "acme/app"}, {"verify"}, {"keep"}, {"ls", "a", "b"}, {"scrub", "x"}, {"show", "Bad Ref"}} {
		if code, _, errOut := snap(args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d (%q)", args, code, exitUsage, errOut)
		}
	}
}

func TestRestoreCLI(t *testing.T) {
	ws := syncWorkspace(t)
	dir := filepath.Join(t.TempDir(), "out")
	code, out, errOut := runCLI("restore", "-workspace", ws, "acme/app@20261218T100000Z", "-to", dir)
	if code != exitOK || !strings.Contains(out, "Restored acme/app@20261218T100000Z to "+dir+": 3 files") {
		t.Fatalf("restore: %d %q %q", code, out, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "files/b.txt")); string(b) != "two" {
		t.Errorf("b.txt %q", b)
	}
	// Again into the same folder: nothing is overwritten, and it says so.
	code, out, errOut = runCLI("restore", "-workspace", ws, "acme/app", "-to", dir)
	if code != exitError || !strings.Contains(out, "Not restored (1)") || !strings.Contains(out, "files: something with this name") ||
		!strings.Contains(errOut, "entries were not restored") {
		t.Errorf("restore over: %d %q %q", code, out, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "files/a.txt")); string(b) != "one" {
		t.Errorf("a.txt was overwritten: %q", b)
	}

	// To a tar file, and to standard output.
	tarPath := filepath.Join(t.TempDir(), "out.tar")
	if code, _, errOut := runCLI("restore", "-workspace", ws, "-tar", tarPath, "acme/app"); code != exitOK {
		t.Fatalf("tar: %d %q", code, errOut)
	}
	if code, _, errOut := runCLI("restore", "-workspace", ws, "-tar", tarPath, "acme/app"); code != exitError || !strings.Contains(errOut, "exists") {
		t.Errorf("tar over an existing file: %d %q", code, errOut)
	}
	f, _ := os.Open(tarPath)
	names := tarNames(t, f)
	f.Close()
	if strings.Join(names, ",") != "files/,files/Readme,files/a.txt,files/c.txt" {
		t.Errorf("tar names %v", names)
	}
	code, out, errOut = runCLI("restore", "-workspace", ws, "acme/app", "-tar", "-")
	if code != exitOK || !strings.Contains(errOut, "to standard output") {
		t.Fatalf("tar -: %d %q", code, errOut)
	}
	if names := tarNames(t, strings.NewReader(out)); len(names) != 4 {
		t.Errorf("tar on stdout: %v", names)
	}

	for _, args := range [][]string{{"acme/app"}, {"acme/app", "-to", "x", "-tar", "-"}, {"-to", "x"}, {"nope", "-to", "x"}, {"a/b", "c/d", "-to", "x"}} {
		if code, _, errOut := runCLI(append([]string{"restore", "-workspace", ws}, args...)...); code != exitUsage {
			t.Errorf("%v: exit %d (%q)", args, code, errOut)
		}
	}
	if code, _, errOut := runCLI("restore", "-workspace", ws, "acme/app@20991231T000000Z", "-to", t.TempDir()); code != exitError || !strings.Contains(errOut, "SNAPSHOT_UNKNOWN") {
		t.Errorf("unknown tag: %d %q", code, errOut)
	}

	// A tar cut short by a damaged blob is removed, not left looking whole.
	filepath.WalkDir(filepath.Join(ws, "sync", "tenants", "acme", "blobs", "sha256"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			os.WriteFile(p, []byte("not zstd"), 0o600)
		}
		return nil
	})
	cut := filepath.Join(t.TempDir(), "cut.tar")
	if code, _, errOut := runCLI("restore", "-workspace", ws, "-tar", cut, "acme/app"); code != exitError {
		t.Errorf("tar from damaged blobs: %d %q", code, errOut)
	}
	if _, err := os.Stat(cut); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a partial tar was left: %v", err)
	}
}

func tarNames(t *testing.T, r io.Reader) []string {
	t.Helper()
	var names []string
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

func TestAppsKeysAndSwitch(t *testing.T) {
	ws := syncWorkspace(t)
	apps := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"apps", "-workspace", ws}, args...)...)
	}
	code, out, _ := apps("keys")
	if code != exitOK || strings.Count(out, "ed25519:") != 1 || !strings.Contains(out, "active") {
		t.Fatalf("keys: %q", out)
	}
	old := strings.Fields(strings.Split(out, "\n")[1])[0]
	code, out, errOut := apps("keys", "rotate")
	if code != exitOK || !strings.Contains(out, "New active receipt key: ed25519:") {
		t.Fatalf("rotate: %d %q %q", code, out, errOut)
	}
	code, out, _ = apps("keys", "ls", "-json")
	var keys []syncstore.ReceiptKey
	if json.Unmarshal([]byte(out), &keys); code != exitOK || len(keys) != 2 || keys[1].Key != old || keys[1].Status != "retired" {
		t.Errorf("keys after rotate: %q", out)
	}
	// Receipts verify with the old key alone while it is retired...
	if code, _, errOut := runCLI("snapshots", "-workspace", ws, "verify", "acme/app", "-key", old); code != exitOK {
		t.Errorf("verify with the retired key: %d %q", code, errOut)
	}
	if code, _, errOut := apps("keys", "rm", keys[0].Key); code != exitError || !strings.Contains(errOut, "active") {
		t.Errorf("rm the active key: %d %q", code, errOut)
	}
	if code, out, _ := apps("keys", "rm", old); code != exitOK || !strings.Contains(out, "Deleted") {
		t.Errorf("rm: %d %q", code, out)
	}
	// ...and no longer once it is deleted.
	if code, _, _ := runCLI("snapshots", "-workspace", ws, "verify", "acme/app", "-key", old); code != exitError {
		t.Error("verified with a deleted key")
	}
	for _, args := range [][]string{{"keys", "rm"}, {"keys", "rotate", "x"}, {"keys", "frob"}} {
		if code, _, _ := apps(args...); code != exitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}

	if code, out, _ := apps("disable", "acme"); code != exitOK || !strings.Contains(out, "Disabled acme") {
		t.Errorf("disable: %q", out)
	}
	if _, out, _ := apps("ls"); !strings.Contains(out, "disabled") {
		t.Errorf("ls after disable: %q", out)
	}
	if code, out, _ := apps("enable", "acme"); code != exitOK || !strings.Contains(out, "Enabled acme") {
		t.Errorf("enable: %q", out)
	}
	if code, _, _ := apps("disable", "nobody"); code != exitError {
		t.Error("disabled an unknown app")
	}
}
