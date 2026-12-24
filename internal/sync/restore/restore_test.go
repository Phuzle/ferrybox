package restore

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

func ptr[T any](v T) *T { return &v }

// memSource serves one job's snapshots from memory, signed with key.
type memSource struct {
	key       ed25519.PrivateKey
	receipts  map[string][]byte // tag -> body; "latest" too
	blobs     map[string][]byte
	corrupt   map[string]bool // blobs served with a flipped byte
	asTenant  string          // if set, receipts claim this tenant
	blobCalls int
}

func (s *memSource) Snapshot(_ context.Context, tenant, job, tag string) ([]byte, error) {
	b, ok := s.receipts[tag]
	if !ok {
		return nil, errors.New("SNAPSHOT_UNKNOWN")
	}
	return b, nil
}

func (s *memSource) Blob(_ context.Context, _, digest string) ([]byte, error) {
	s.blobCalls++
	b, ok := s.blobs[digest]
	if !ok {
		return nil, errors.New("BLOB_UNKNOWN")
	}
	if s.corrupt[digest] {
		b = bytes.Clone(b)
		b[0] ^= 1
	}
	return b, nil
}

// file is a test entry: a file (data), dir (dir), or symlink (target).
type file struct {
	path   string
	data   string
	dir    bool
	target string
	mode   uint32
	mtime  string
}

// commit builds a manifest of a folder source "src" and signs a receipt
// for it under tag, which also becomes "latest".
func (s *memSource) commit(t *testing.T, tenant, job, tag string, files []file) *protocol.Manifest {
	t.Helper()
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: "fastcdc-v1",
		Created: "2026-12-18T10:00:00Z", Client: protocol.Client{Name: "restore-test", Version: "1"},
		Sources: []protocol.Source{{Name: "src", Kind: "folder"}}}
	for _, f := range files {
		e := protocol.Entry{Path: f.path}
		if f.mode != 0 {
			e.Mode = ptr(f.mode)
		}
		if f.mtime != "" {
			e.Mtime = ptr(f.mtime)
		}
		switch {
		case f.dir:
			e.Type = "dir"
		case f.target != "":
			e.Type, e.Target = "symlink", ptr(f.target)
		default:
			e.Type, e.Size, e.Blobs = "file", ptr(int64(len(f.data))), []protocol.BlobRef{}
			// Two-byte chunks, so files share and split blobs.
			for d := f.data; d != ""; {
				n := min(2, len(d))
				c := []byte(d[:n])
				d = d[n:]
				s.blobs[protocol.Digest(c)] = c
				e.Blobs = append(e.Blobs, protocol.BlobRef{Digest: protocol.Digest(c), Size: int64(n)})
			}
		}
		m.Entries = append(m.Entries, e)
	}
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Path < m.Entries[j].Path })
	mb, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	s.blobs[protocol.Digest(mb)] = mb
	nf, nb, blobs := m.Stats()
	if s.asTenant != "" {
		tenant = s.asTenant
	}
	body, err := protocol.SignReceipt(protocol.Receipt{Tenant: tenant, Job: job, Tag: tag, Manifest: protocol.Digest(mb),
		Files: int64(nf), Bytes: nb, Blobs: int64(len(blobs)), Committed: "2026-12-18T10:00:02Z"}, s.key)
	if err != nil {
		t.Fatal(err)
	}
	s.receipts[tag], s.receipts["latest"] = body, body
	return m
}

func newSource(t *testing.T) (*memSource, []ed25519.PublicKey) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &memSource{key: key, receipts: map[string][]byte{}, blobs: map[string][]byte{}, corrupt: map[string]bool{}},
		[]ed25519.PublicKey{pub}
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]Ref{
		"acme/app@20261218T100000Z": {"acme", "app", "20261218T100000Z"},
		"acme/app":                  {"acme", "app", "latest"},
		"acme/app@latest":           {"acme", "app", "latest"},
	} {
		if got, err := ParseRef(in); err != nil || got != want {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "acme", "acme/", "/app", "acme/app@", "acme/app@x/y", "a/b/c", "Acme/app", "acme/app@-x"} {
		if r, err := ParseRef(in); err == nil {
			t.Errorf("%q was accepted: %+v", in, r)
		}
	}
}

var sample = []file{
	{path: "src", dir: true, mode: 0o750, mtime: "2026-12-01T00:00:00Z"},
	{path: "src/a.txt", data: "hello", mode: 0o644, mtime: "2026-12-17T09:30:00.123456789Z"},
	{path: "src/empty", data: "", mode: 0o600},
	{path: "src/deep/er/x.bin", data: "abcdef"}, // folders the manifest leaves out
	{path: "src/ro", dir: true, mode: 0o555},
	{path: "src/ro/in.txt", data: "inside", mode: 0o444},
	{path: "src/run", data: "#!", mode: 0o4755},
	{path: "src/link", target: "/etc/passwd"},
	{path: "src/rel", target: "a.txt"},
}

func TestOpenChecks(t *testing.T) {
	ctx := context.Background()
	src, trusted := newSource(t)
	src.commit(t, "acme", "app", "t1", sample)
	snap, err := Open(ctx, src, Ref{"acme", "app", "latest"}, trusted)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Ref.Tag != "t1" || snap.Receipt.Files != 5 {
		t.Errorf("opened %+v %+v", snap.Ref, snap.Receipt)
	}
	if _, err := Open(ctx, src, Ref{"other", "app", "t1"}, trusted); err == nil {
		t.Error("a receipt for acme opened as other's")
	}
	if _, err := Open(ctx, src, Ref{"acme", "app", "t2"}, trusted); err == nil {
		t.Error("an unknown tag opened")
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := Open(ctx, src, Ref{"acme", "app", "t1"}, []ed25519.PublicKey{other}); err == nil {
		t.Error("an untrusted receipt opened")
	}
	if _, err := Open(ctx, src, Ref{"acme", "app", "t1"}, nil); err == nil {
		t.Error("opened with no trusted keys")
	}
	// A receipt whose manifest is not what it names.
	src.corrupt[snap.Receipt.Manifest] = true
	if _, err := Open(ctx, src, Ref{"acme", "app", "t1"}, trusted); err == nil || !strings.Contains(err.Error(), "hash") {
		t.Errorf("a damaged manifest: %v", err)
	}
	delete(src.corrupt, snap.Receipt.Manifest)

	// A manifest that is not valid (a path with ..), signed all the same: a
	// restore treats manifests as hostile even after the receipt verifies.
	bad := []byte(`{"chunker":"fastcdc-v1","client":{"name":"x","version":"1"},"created":"2026-12-18T10:00:00Z",` +
		`"entries":[{"blobs":[],"path":"src/../x","size":0,"type":"file"}],` +
		`"mediaType":"application/vnd.ferrybox.manifest.v1+json","schemaVersion":1,"sources":[{"kind":"folder","name":"src"}]}`)
	src.blobs[protocol.Digest(bad)] = bad
	body, _ := protocol.SignReceipt(protocol.Receipt{Tenant: "acme", Job: "app", Tag: "evil", Manifest: protocol.Digest(bad),
		Files: 1, Committed: "2026-12-18T10:00:02Z"}, src.key)
	src.receipts["evil"] = body
	if _, err := Open(ctx, src, Ref{"acme", "app", "evil"}, trusted); err == nil {
		t.Error("an invalid manifest opened")
	}
	// Counts that do not match the receipt.
	m := src.commit(t, "acme", "app", "t3", sample[:2])
	mb, _ := m.Encode()
	body, _ = protocol.SignReceipt(protocol.Receipt{Tenant: "acme", Job: "app", Tag: "t4", Manifest: protocol.Digest(mb),
		Files: 9, Committed: "2026-12-18T10:00:02Z"}, src.key)
	src.receipts["t4"] = body
	if _, err := Open(ctx, src, Ref{"acme", "app", "t4"}, trusted); err == nil || !strings.Contains(err.Error(), "receipt says") {
		t.Errorf("wrong counts: %v", err)
	}
}

func openSample(t *testing.T, files []file) (*Snapshot, *memSource) {
	t.Helper()
	src, trusted := newSource(t)
	src.commit(t, "acme", "app", "t1", files)
	snap, err := Open(context.Background(), src, Ref{"acme", "app", "t1"}, trusted)
	if err != nil {
		t.Fatal(err)
	}
	return snap, src
}

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode()
}

func TestToDir(t *testing.T) {
	snap, _ := openSample(t, sample)
	dir := filepath.Join(t.TempDir(), "out")
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	res, err := snap.ToDir(context.Background(), dir, Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "src/ro"), 0o755) })
	if len(res.Problems) != 0 || res.Files != 5 || res.Symlinks != 2 || res.Dirs != 4 || res.Bytes != 19 || res.SetIDs != 1 {
		t.Fatalf("result %+v", res)
	}
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read("src/a.txt") != "hello" || read("src/empty") != "" || read("src/deep/er/x.bin") != "abcdef" || read("src/ro/in.txt") != "inside" {
		t.Error("contents differ")
	}
	for p, want := range map[string]os.FileMode{
		"src":               os.ModeDir | 0o750,
		"src/a.txt":         0o644,
		"src/empty":         0o600,
		"src/deep":          os.ModeDir | 0o755,
		"src/deep/er":       os.ModeDir | 0o755,
		"src/deep/er/x.bin": 0o644,
		"src/ro":            os.ModeDir | 0o555,
		"src/ro/in.txt":     0o444,
		"src/run":           0o755, // setuid dropped
	} {
		if got := mode(t, filepath.Join(dir, p)); got != want {
			t.Errorf("%s: mode %v, want %v", p, got, want)
		}
	}
	if l, _ := os.Readlink(filepath.Join(dir, "src/link")); l != "/etc/passwd" {
		t.Errorf("link target %q", l)
	}
	if l, _ := os.Readlink(filepath.Join(dir, "src/rel")); l != "a.txt" {
		t.Errorf("rel target %q", l)
	}
	fi, _ := os.Stat(filepath.Join(dir, "src/a.txt"))
	if want, _ := time.Parse(time.RFC3339Nano, "2026-12-17T09:30:00.123456789Z"); !fi.ModTime().Equal(want) {
		t.Errorf("mtime %v", fi.ModTime())
	}
	fi, _ = os.Stat(filepath.Join(dir, "src"))
	if want, _ := time.Parse(time.RFC3339, "2026-12-01T00:00:00Z"); !fi.ModTime().Equal(want) {
		t.Errorf("folder mtime %v", fi.ModTime())
	}
	fi, _ = os.Stat(filepath.Join(dir, "src/empty"))
	if !fi.ModTime().Equal(now) {
		t.Errorf("no mtime gave %v, want the restore time", fi.ModTime())
	}

	// KeepSetID keeps it.
	dir2 := filepath.Join(t.TempDir(), "out")
	if _, err := snap.ToDir(context.Background(), dir2, Options{KeepSetID: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(dir2, "src/ro"), 0o755) })
	if got := mode(t, filepath.Join(dir2, "src/run")); got != os.ModeSetuid|0o755 {
		t.Errorf("kept: %v", got)
	}
}

// Nothing in the destination is overwritten or written through: existing
// names are reported and skipped with what is under them.
func TestToDirExisting(t *testing.T) {
	snap, _ := openSample(t, []file{
		{path: "src/a.txt", data: "new"},
		{path: "src/b/c.txt", data: "cc"},
		{path: "src/b/d.txt", data: "dd"},
		{path: "src/esc/x.txt", data: "x"},
		{path: "src/ok.txt", data: "ok"},
	})
	dir := t.TempDir()
	outside := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	os.WriteFile(filepath.Join(dir, "src/a.txt"), []byte("old"), 0o644)
	os.WriteFile(filepath.Join(dir, "src/b"), []byte("a file where a folder goes"), 0o644)
	os.Symlink(outside, filepath.Join(dir, "src/esc")) // a planted symlink to elsewhere
	res, err := snap.ToDir(context.Background(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// "src" exists already: everything is under it, so all is skipped.
	if len(res.Problems) != 1 || res.Problems[0].Path != "src" || res.Problems[0].Skipped != 5 || res.Files != 0 {
		t.Fatalf("problems %+v, result %+v", res.Problems, res)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "src/a.txt")); string(b) != "old" {
		t.Errorf("an existing file was overwritten: %q", b)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("wrote outside the destination: %v", ents)
	}

	// Into a fresh folder, with clashes deeper down.
	dir = t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	snap2, _ := openSample(t, []file{
		{path: "src", dir: true},
		{path: "src/ok.txt", data: "ok"},
	})
	res, _ = snap2.ToDir(context.Background(), dir, Options{})
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0].Reason, "already there") {
		t.Errorf("an existing folder entry: %+v", res.Problems)
	}
}

func caseInsensitive(t *testing.T, dir string) bool {
	os.WriteFile(filepath.Join(dir, "probe"), nil, 0o600)
	defer os.Remove(filepath.Join(dir, "probe"))
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	return err == nil
}

// Names that differ only in case: both restored on a case-sensitive file
// system; on APFS (case-insensitive) the second is reported, not merged.
func TestToDirCaseCollision(t *testing.T) {
	snap, _ := openSample(t, []file{
		{path: "src/A/one.txt", data: "1"},
		{path: "src/Readme", data: "upper"},
		{path: "src/a/two.txt", data: "2"},
		{path: "src/readme", data: "lower"},
	})
	dir := t.TempDir()
	res, err := snap.ToDir(context.Background(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !caseInsensitive(t, dir) {
		if len(res.Problems) != 0 || res.Files != 4 {
			t.Errorf("case-sensitive: %+v", res)
		}
		return
	}
	paths := map[string]bool{}
	for _, p := range res.Problems {
		paths[p.Path] = true
	}
	if res.Files != 2 || !paths["src/a"] || !paths["src/readme"] {
		t.Errorf("case-insensitive: %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "src/Readme")); string(b) != "upper" {
		t.Errorf("Readme was overwritten: %q", b)
	}
}

func TestToDirDamagedBlob(t *testing.T) {
	snap, src := openSample(t, []file{
		{path: "src/bad.txt", data: "zzzz"},
		{path: "src/good.txt", data: "fine"},
	})
	src.corrupt[protocol.Digest([]byte("zz"))] = true
	dir := t.TempDir()
	res, err := snap.ToDir(context.Background(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) != 1 || res.Problems[0].Path != "src/bad.txt" || res.Files != 1 {
		t.Fatalf("result %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "src/bad.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a partial file was left: %v", err)
	}
	v, err := snap.Verify(context.Background())
	if err != nil || len(v.Problems) != 1 || v.Blobs != 3 || v.Problems[0].Blob != protocol.Digest([]byte("zz")) {
		t.Errorf("verify: %+v %v", v, err)
	}
	if _, err := snap.ToTar(context.Background(), io.Discard, Options{}); err == nil {
		t.Error("a tar with a damaged blob did not fail")
	}
}

func TestToTar(t *testing.T) {
	snap, _ := openSample(t, append(sample, file{path: "src/Same", data: "upper"}, file{path: "src/same", data: "lower"}))
	var buf bytes.Buffer
	res, err := snap.ToTar(context.Background(), &buf, Options{Now: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 7 || res.Symlinks != 2 || res.Dirs != 4 || res.SetIDs != 1 {
		t.Errorf("result %+v", res)
	}
	tr := tar.NewReader(&buf)
	got := map[string]*tar.Header{}
	data := map[string]string{}
	var order []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = h
		order = append(order, h.Name)
		b, _ := io.ReadAll(tr)
		data[h.Name] = string(b)
	}
	if data["src/Same"] != "upper" || data["src/same"] != "lower" || data["src/deep/er/x.bin"] != "abcdef" {
		t.Errorf("tar keeps every name: %v", data)
	}
	for name, h := range got {
		if h.Uid != max(os.Getuid(), 0) || h.Gid != max(os.Getgid(), 0) {
			t.Errorf("%s owned by %d:%d, want the restoring user", name, h.Uid, h.Gid)
		}
	}
	if h := got["src/deep/"]; h == nil || h.Typeflag != tar.TypeDir || h.Mode != 0o755 {
		t.Errorf("implicit folder %+v", h)
	}
	if h := got["src/run"]; h == nil || h.Mode != 0o755 {
		t.Errorf("setuid in tar: %+v", h)
	}
	if h := got["src/link"]; h == nil || h.Typeflag != tar.TypeSymlink || h.Linkname != "/etc/passwd" {
		t.Errorf("symlink %+v", h)
	}
	if h := got["src/"]; h == nil || h.Mode != 0o750 {
		t.Errorf("src/ %+v", h)
	}
	if order[0] != "src/" {
		t.Errorf("order %v", order)
	}
}

func TestDiff(t *testing.T) {
	src, trusted := newSource(t)
	src.commit(t, "acme", "app", "t1", []file{
		{path: "src/a", data: "one", mode: 0o644},
		{path: "src/b", data: "two"},
		{path: "src/c", target: "a"},
		{path: "src/d", dir: true},
		{path: "src/e", data: "same", mtime: "2026-12-01T00:00:00Z"},
		{path: "src/f", data: "abcd"},
	})
	src.commit(t, "acme", "app", "t2", []file{
		{path: "src/a", data: "one", mode: 0o600},
		{path: "src/c", target: "b"},
		{path: "src/d", data: "now a file"},
		{path: "src/e", data: "same", mtime: "2026-12-02T00:00:00Z"},
		{path: "src/f", data: "abce"},
		{path: "src/g", data: "new"},
	})
	ctx := context.Background()
	a, _ := Open(ctx, src, Ref{"acme", "app", "t1"}, trusted)
	b, _ := Open(ctx, src, Ref{"acme", "app", "t2"}, trusted)
	var got []string
	for _, c := range Diff(a.Manifest, b.Manifest) {
		got = append(got, c.String())
	}
	want := []string{
		"~ src/a  (mode 0644 → 0600)",
		"- src/b",
		`~ src/c  (target "a" → "b")`,
		"~ src/d  (dir → file)",
		"~ src/e  (mtime 2026-12-01T00:00:00Z → 2026-12-02T00:00:00Z)",
		"~ src/f  (content)",
		"+ src/g",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("diff:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if d := Diff(a.Manifest, a.Manifest); len(d) != 0 {
		t.Errorf("self diff %v", d)
	}
}

// lateCtx is cancelled after it has been asked n times.
type lateCtx struct {
	context.Context
	n int
}

func (c *lateCtx) Err() error {
	if c.n--; c.n < 0 {
		return context.Canceled
	}
	return nil
}

// One path can name very many folders: cancelling works in the middle.
func TestToDirCancelInAPath(t *testing.T) {
	snap, _ := openSample(t, []file{{path: "src/" + strings.Repeat("d/", 200) + "x", data: "x"}})
	res, err := snap.ToDir(&lateCtx{context.Background(), 20}, filepath.Join(t.TempDir(), "out"), Options{})
	if !errors.Is(err, context.Canceled) || res.Dirs > 30 {
		t.Errorf("%d folders made, %v", res.Dirs, err)
	}
}

func TestToDirLimits(t *testing.T) {
	snap, _ := openSample(t, []file{
		{path: "src/a/b/c", data: "ok"}, {path: "src/d/e/f/g", data: "deep"}, {path: "src/h", dir: true},
		{path: "src/h/x", data: "ok"}, {path: "src/i/x", data: "one folder too many"}, {path: "src/i/y", data: "so too"}})
	dir := filepath.Join(t.TempDir(), "out")
	res, err := snap.ToDir(context.Background(), dir, Options{Plain: true, MaxDepth: 4, MaxImplied: 3})
	if err != nil || res.Files != 2 || len(res.Problems) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if p := res.Problems[0]; p.Path != "src/d/e/f/g" || !errors.Is(p.Err, ErrTooDeep) {
		t.Errorf("deep: %+v", p)
	}
	if p := res.Problems[1]; p.Path != "src/i" || !errors.Is(p.Err, ErrTooManyFolders) || p.Skipped != 2 {
		t.Errorf("many: %+v", p)
	}
}
