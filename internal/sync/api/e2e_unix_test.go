//go:build unix

package api_test

// Restoring by hand, as a client would, uses O_NOFOLLOW: unix only.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// restore verifies the receipt of job/tag, fetches the manifest and writes
// every entry under dest, created exclusively and never through a symlink
// (protocol.md, sections 7.11 and 13).
func (c *client) restore(job, tag, dest string) *protocol.Receipt {
	c.t.Helper()
	resp, body, err := c.do(http.MethodGet, "/jobs/"+job+"/snapshots/"+tag, nil, nil)
	if err != nil || resp.StatusCode != 200 {
		c.t.Fatalf("snapshot: %v %s", err, body)
	}
	want := protocol.Expect{Tenant: c.tenant, Job: job}
	if tag != "latest" {
		want.Tag = tag
	}
	r, err := protocol.VerifyReceipt(body, want, c.trusted...)
	if err != nil {
		c.t.Fatalf("receipt: %v", err)
	}
	var size int64
	resp, _, _ = c.do(http.MethodHead, "/blobs/"+r.Manifest, nil, nil)
	size, _ = strconv.ParseInt(resp.Header.Get("Ferrybox-Blob-Size"), 10, 64)
	m, err := protocol.ParseManifest(c.blob(r.Manifest, size, false))
	if err != nil {
		c.t.Fatal(err)
	}
	var links []protocol.Entry
	for i, e := range m.Entries {
		p := filepath.Join(dest, filepath.FromSlash(e.Path))
		switch e.Type {
		case "dir":
			if err := os.Mkdir(p, 0o700); err != nil {
				c.t.Fatal(err)
			}
		case "symlink":
			links = append(links, e)
		case "file":
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				c.t.Fatal(err)
			}
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
			if err != nil {
				c.t.Fatal(err)
			}
			for j, b := range e.Blobs {
				f.Write(c.blob(b.Digest, b.Size, (i+j)%2 == 0))
			}
			f.Close()
		}
	}
	for _, e := range links {
		if err := os.Symlink(*e.Target, filepath.Join(dest, filepath.FromSlash(e.Path))); err != nil {
			c.t.Fatal(err)
		}
	}
	// Modes and times last, folders deepest first.
	for i := len(m.Entries) - 1; i >= 0; i-- {
		e := m.Entries[i]
		p := filepath.Join(dest, filepath.FromSlash(e.Path))
		if e.Type == "symlink" {
			continue
		}
		os.Chmod(p, fs.FileMode(*e.Mode&0o777))
		mt, _ := time.Parse(time.RFC3339Nano, *e.Mtime)
		os.Chtimes(p, mt, mt)
	}
	return r
}

// makeFolder writes a small tree: text, a few MiB of random bytes (several
// chunks), an empty file, a nested folder, a symlink.
func makeFolder(t *testing.T, dir string) {
	t.Helper()
	rng := rand.New(rand.NewPCG(1, 2))
	big := make([]byte, 6<<20+12345)
	for i := range big {
		big[i] = byte(rng.Uint32())
	}
	files := map[string][]byte{
		"readme.txt":            []byte("hello from ferrybox\n"),
		"data/big.bin":          big,
		"data/empty":            nil,
		"data/nested/deep.json": []byte(`{"a":1}`),
		"a-b.txt":               []byte("sorts before a/"),
	}
	for n, b := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("data/nested/deep.json", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
}

// makeSQLite writes a SQLite database and returns a consistent copy of it,
// the way a client backs one up (VACUUM INTO, like the backup API).
func makeSQLite(t *testing.T, dir string, rows int) string {
	t.Helper()
	live := filepath.Join(dir, "live.db")
	d, err := sql.Open("sqlite", live)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if _, err := d.Exec(`INSERT INTO notes (body) VALUES (?)`, strings.Repeat(fmt.Sprintf("note %d ", i), 50)); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "app.db")
	os.Remove(out)
	if _, err := d.Exec(`VACUUM INTO ?`, out); err != nil {
		t.Fatal(err)
	}
	return out
}

// sameTree compares two folders: names, types, file bytes, modes,
// symlink targets.
func sameTree(t *testing.T, a, b string) {
	t.Helper()
	walk := func(root string) map[string]string {
		out := map[string]string{}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(root, p)
			fi, _ := os.Lstat(p)
			switch {
			case fi.Mode()&fs.ModeSymlink != 0:
				tg, _ := os.Readlink(p)
				out[rel] = "link " + tg
			case fi.IsDir():
				out[rel] = "dir " + fi.Mode().Perm().String()
			default:
				data, _ := os.ReadFile(p)
				out[rel] = fmt.Sprintf("file %s %s", fi.Mode().Perm(), protocol.Digest(data))
			}
			return nil
		})
		return out
	}
	wa, wb := walk(a), walk(b)
	if len(wa) != len(wb) {
		t.Errorf("%d entries, restored %d", len(wa), len(wb))
	}
	for k, v := range wa {
		if wb[k] != v {
			t.Errorf("%s: %q, restored %q", k, v, wb[k])
		}
	}
}

func TestPushAndRestore(t *testing.T) {
	svc := startDaemon(t)
	ctx := context.Background()
	token, err := svc.Store().AddTenant(ctx, "acme-web")
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, svc, "acme-web", token)

	work := t.TempDir()
	folder := filepath.Join(work, "site")
	os.Mkdir(folder, 0o755)
	makeFolder(t, folder)
	dbCopy := makeSQLite(t, work, 500)

	sources := []source{{"site", "folder", folder}, {"db", "sqlite", dbCopy}}
	snap := build(t, sources)
	r := c.push("app", "20261218T100000Z", snap)
	if r.Files != 6 || r.Blobs != int64(len(snap.blobs)) {
		t.Errorf("receipt %+v, %d blobs", r, len(snap.blobs))
	}
	first := c.uploaded

	// A second backup after a small change uploads only what changed.
	os.WriteFile(filepath.Join(folder, "readme.txt"), []byte("hello again\n"), 0o640)
	dbCopy = makeSQLite(t, work, 1)
	snap2 := build(t, sources)
	c.uploaded = 0
	c.push("app", "20261218T110000Z", snap2)
	if c.uploaded >= first {
		t.Errorf("second backup uploaded %d blobs, the first %d: no dedupe", c.uploaded, first)
	}
	t.Logf("uploads: first %d, second %d", first, c.uploaded)

	// Restore latest and compare bytes.
	dest := filepath.Join(work, "restore")
	os.Mkdir(dest, 0o700)
	r2 := c.restore("app", "latest", dest)
	if r2.Tag != "20261218T110000Z" {
		t.Errorf("latest is %s", r2.Tag)
	}
	sameTree(t, folder, filepath.Join(dest, "site"))
	want, _ := os.ReadFile(dbCopy)
	got, err := os.ReadFile(filepath.Join(dest, "db", "app.db"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("the SQLite file differs after restore (%v)", err)
	}
	rdb, err := sql.Open("sqlite", filepath.Join(dest, "db", "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	var n int
	if err := rdb.QueryRow(`SELECT COUNT(*) FROM notes`).Scan(&n); err != nil || n != 501 {
		t.Errorf("restored database: %d rows, %v", n, err)
	}

	// The first snapshot is still whole.
	dest1 := filepath.Join(work, "restore1")
	os.Mkdir(dest1, 0o700)
	c.restore("app", "20261218T100000Z", dest1)
	if b, _ := os.ReadFile(filepath.Join(dest1, "site", "readme.txt")); string(b) != "hello from ferrybox\n" {
		t.Errorf("first snapshot's readme: %q", b)
	}

	// The list endpoint pages newest first.
	resp, body, _ := c.do(http.MethodGet, "/jobs/app/snapshots?n=1", nil, nil)
	var list struct {
		Snapshots []struct{ Tag string }
		Next      string
	}
	json.Unmarshal(body, &list)
	if resp.StatusCode != 200 || len(list.Snapshots) != 1 || list.Snapshots[0].Tag != "20261218T110000Z" || list.Next != "20261218T110000Z" {
		t.Errorf("list: %d %s", resp.StatusCode, body)
	}

	// The files under <workspace>/sync are enough without ferrybox: the
	// snapshot file is the signed receipt, the blobs are plain zstd.
	ws := filepath.Dir(svc.Store().Dir())
	sf, err := os.ReadFile(filepath.Join(ws, "sync", "tenants", "acme-web", "jobs", "app", "snapshots", "20261218T100000Z.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := protocol.VerifyReceipt(sf, protocol.Expect{Tenant: "acme-web", Job: "app", Tag: "20261218T100000Z"}, c.trusted...); err != nil {
		t.Errorf("snapshot file: %v", err)
	}
	md := protocol.Digest(snap.manifest)
	zf, _ := os.ReadFile(filepath.Join(ws, "sync", "tenants", "acme-web", "blobs", "sha256", md[7:9], md[7:]+".zst"))
	dec, _ := zstd.NewReader(nil)
	defer dec.Close()
	if plain, err := dec.DecodeAll(zf, nil); err != nil || !bytes.Equal(plain, snap.manifest) {
		t.Errorf("manifest file on disk: %v", err)
	}
}
