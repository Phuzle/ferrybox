package store

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/Phuzle/ferrybox/internal/db"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

type fixture struct {
	s   *Store
	db  *db.DB
	sec *secrets.Memory
	dir string

	mu    sync.Mutex
	clock time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	r := db.NewRegistry()
	RegisterMigrations(r)
	dir := t.TempDir()
	d, err := db.OpenFile(ctx, filepath.Join(dir, "ferrybox.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	f := &fixture{db: d, sec: secrets.NewMemory(), dir: filepath.Join(dir, "sync"),
		clock: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)}
	f.s, err = Open(Options{Dir: f.dir, DB: d, Secrets: f.sec, Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(d)
}

func (f *fixture) tenant(t *testing.T, name string) string {
	t.Helper()
	tok, err := f.s.AddTenant(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (f *fixture) put(t *testing.T, tenant string, data []byte) string {
	t.Helper()
	d := protocol.Digest(data)
	if _, err := f.s.PutBlob(context.Background(), tenant, d, int64(len(data)), Raw, bytes.NewReader(data)); err != nil {
		t.Fatalf("put %s: %v", d, err)
	}
	return d
}

func zst(t *testing.T, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil, zstd.WithWindowSize(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return enc.EncodeAll(data, nil)
}

func ptr[T any](v T) *T { return &v }

// buildManifest makes a manifest of one folder source "files" holding
// files, and returns it with the chunks its files use.
func buildManifest(t *testing.T, files map[string][]byte) (*protocol.Manifest, map[string][]byte) {
	t.Helper()
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: chunk.ID,
		Created: "2026-12-18T10:00:00Z", Client: protocol.Client{Name: "store-test", Version: "1"},
		Sources: []protocol.Source{{Name: "files", Kind: "folder"}},
		Entries: []protocol.Entry{{Path: "files", Type: "dir"}}}
	chunks := map[string][]byte{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		data := files[n]
		e := protocol.Entry{Path: "files/" + n, Type: "file", Mode: ptr(uint32(0o644)),
			Mtime: ptr("2026-12-18T09:00:00Z"), Size: ptr(int64(len(data))), Blobs: []protocol.BlobRef{}}
		for _, sz := range chunk.Split(data) {
			c := data[:sz]
			data = data[sz:]
			d := protocol.Digest(c)
			chunks[d] = c
			e.Blobs = append(e.Blobs, protocol.BlobRef{Digest: d, Size: int64(sz)})
		}
		m.Entries = append(m.Entries, e)
	}
	return m, chunks
}

// push uploads files and their manifest, and returns the manifest's id and
// size, without committing.
func (f *fixture) push(t *testing.T, tenant string, files map[string][]byte) (string, int64) {
	t.Helper()
	m, chunks := buildManifest(t, files)
	for _, c := range chunks {
		f.put(t, tenant, c)
	}
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return f.put(t, tenant, b), int64(len(b))
}

func wantCode(t *testing.T, err error, status int, code string) *Error {
	t.Helper()
	e, ok := AsError(err)
	if !ok {
		t.Fatalf("got %v, want %d %s", err, status, code)
	}
	if e.Status != status || e.Code != code {
		t.Fatalf("got %d %s (%s), want %d %s", e.Status, e.Code, e.Message, status, code)
	}
	return e
}

func trusted(t *testing.T, f *fixture) []ed25519.PublicKey {
	t.Helper()
	keys, err := f.s.ReceiptKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []ed25519.PublicKey
	for _, k := range keys {
		p, err := protocol.ParseKeyID(k.Key)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestPutBlob(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	f.tenant(t, "other-window")
	data := bytes.Repeat([]byte("ferrybox "), 1000)
	d := protocol.Digest(data)
	n := int64(len(data))

	// Refusals store nothing.
	bad := []struct {
		name   string
		digest string
		size   int64
		enc    Encoding
		body   []byte
		status int
		code   string
	}{
		{"bad digest", "sha256:ABC", n, Raw, data, 400, "DIGEST_INVALID"},
		{"wrong hash", protocol.Digest([]byte("x")), n, Raw, data, 400, "DIGEST_INVALID"},
		{"short", d, n + 1, Raw, data, 400, "SIZE_INVALID"},
		{"long", d, n - 1, Raw, data, 400, "SIZE_INVALID"},
		{"zstd long", d, n - 1, Zstd, zst(t, data), 400, "SIZE_INVALID"},
		{"empty", d, 0, Raw, nil, 400, "SIZE_INVALID"},
		{"too large", d, BlobMaxBytes + 1, Raw, data, 413, "TOO_LARGE"},
		{"not zstd", d, n, Zstd, data, 400, "BLOB_ENCODING_INVALID"},
		{"truncated zstd", d, n, Zstd, zst(t, data)[:20], 400, "BLOB_ENCODING_INVALID"},
		{"dictionary", protocol.Digest([]byte("hi")), 2, Zstd, dictFrame(), 400, "BLOB_ENCODING_INVALID"},
		{"window over 8 MiB", d, n, Zstd, bigWindowFrame(t, data), 400, "BLOB_ENCODING_INVALID"},
	}
	for _, c := range bad {
		_, err := f.s.PutBlob(ctx, "acme", c.digest, c.size, c.enc, bytes.NewReader(c.body))
		if e, ok := AsError(err); !ok || e.Status != c.status || e.Code != c.code {
			t.Errorf("%s: got %v, want %d %s", c.name, err, c.status, c.code)
		}
	}
	// A body that fails is a BodyError, not a blob fault.
	_, err := f.s.PutBlob(ctx, "acme", d, n, Raw, io.MultiReader(bytes.NewReader(data[:10]), errReader{}))
	var be *BodyError
	if !errors.As(err, &be) {
		t.Errorf("failing body: got %v, want a BodyError", err)
	}
	if miss, _ := f.s.Missing(ctx, "acme", []string{d}); len(miss) != 1 {
		t.Fatalf("a refused blob is stored")
	}
	if ents, _ := os.ReadDir(f.s.tmpDir("acme")); len(ents) != 0 {
		t.Errorf("refused uploads left %d temporary files", len(ents))
	}

	// The same frame with an 8 MiB window is fine.
	w8 := bigWindowFrame(t, data)
	w8[5] = 13 << 3
	if _, err := f.s.PutBlob(ctx, "other-window", d, n, Zstd, bytes.NewReader(w8)); err != nil {
		t.Errorf("8 MiB window: %v", err)
	}

	// zstd with several frames and a skippable frame is accepted and kept.
	frames := append(append(zst(t, data[:100]), 0x50, 0x2a, 0x4d, 0x18, 3, 0, 0, 0, 'a', 'b', 'c'), zst(t, data[100:])...)
	created, err := f.s.PutBlob(ctx, "acme", d, n, Zstd, bytes.NewReader(frames))
	if err != nil || !created {
		t.Fatalf("zstd upload: created %v, %v", created, err)
	}
	onDisk, err := os.ReadFile(f.s.blobPath("acme", d))
	if err != nil || !bytes.Equal(onDisk, frames) {
		t.Errorf("the client's frames were not kept as sent")
	}
	if fi, _ := os.Stat(f.s.blobPath("acme", d)); fi.Mode().Perm() != 0o600 {
		t.Errorf("blob file mode %v, want 0600", fi.Mode().Perm())
	}
	// Again: already stored, the body is not read.
	created, err = f.s.PutBlob(ctx, "acme", d, n, Zstd, errReader{})
	if err != nil || created {
		t.Fatalf("repeat upload: created %v, %v", created, err)
	}
	got, err := f.s.readBlob(ctx, "acme", d)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back: %v", err)
	}

	// Raw uploads are compressed.
	raw := bytes.Repeat([]byte{7}, 100_000)
	rd := f.put(t, "acme", raw)
	b, err := f.s.OpenBlob(ctx, "acme", rd)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Size != 100_000 || b.StoredSize >= 1000 {
		t.Errorf("raw blob: size %d stored %d", b.Size, b.StoredSize)
	}
	// Tenants do not see each other's blobs.
	f.tenant(t, "other")
	if _, err := f.s.OpenBlob(ctx, "other", rd); err == nil {
		t.Errorf("another tenant can read the blob")
	} else {
		wantCode(t, err, 404, "BLOB_UNKNOWN")
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

// dictFrame is a zstd frame for "hi" that names dictionary 7.
func dictFrame() []byte {
	// magic, descriptor (single segment, 1-byte dictionary id), dict id,
	// content size 2, one raw last block of 2 bytes.
	return []byte{0x28, 0xb5, 0x2f, 0xfd, 0x21, 0x07, 0x02, 0x11, 0x00, 0x00, 'h', 'i'}
}

// bigWindowFrame is data (at most 128 KiB) as one zstd frame declaring a
// 16 MiB window: no single-segment flag, window descriptor 2^24, one raw
// last block.
func bigWindowFrame(t *testing.T, data []byte) []byte {
	if len(data) > 128<<10 {
		t.Fatal("too much data for one block")
	}
	n := len(data)<<3 | 1
	f := []byte{0x28, 0xb5, 0x2f, 0xfd, 0x00, 14 << 3, byte(n), byte(n >> 8), byte(n >> 16)}
	return append(f, data...)
}

func TestMissing(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	a := f.put(t, "acme", []byte("a"))
	b, c := protocol.Digest([]byte("b")), protocol.Digest([]byte("c"))
	got, err := f.s.Missing(ctx, "acme", []string{c, a, b, c, a})
	if err != nil || !slices.Equal(got, []string{c, b}) {
		t.Fatalf("missing = %v, %v", got, err)
	}
	if _, err := f.s.Missing(ctx, "acme", []string{a, "sha256:00"}); err == nil {
		t.Fatal("a bad digest was accepted")
	} else {
		wantCode(t, err, 400, "DIGEST_INVALID")
	}
	if _, err := f.s.Missing(ctx, "acme", nil); err == nil {
		t.Fatal("an empty list was accepted")
	}
	many := make([]string, MissingMaxDigests+1)
	for i := range many {
		many[i] = a
	}
	if _, err := f.s.Missing(ctx, "acme", many); err == nil {
		t.Fatal("10 001 digests were accepted")
	}
	got, err = f.s.Missing(ctx, "acme", many[:MissingMaxDigests])
	if err != nil || len(got) != 0 {
		t.Fatalf("10 000 digests: %v, %v", got, err)
	}
}

func TestCommit(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	big := make([]byte, 3<<20)
	for i := range big {
		big[i] = byte(i * 7 % 251)
	}
	files := map[string][]byte{"a.txt": []byte("hello\n"), "big.bin": big, "same.txt": []byte("hello\n")}
	man, size := f.push(t, "acme", files)

	body, created, err := f.s.Commit(ctx, "acme", "app", "20261218T100000Z", man, size)
	if err != nil || !created {
		t.Fatalf("commit: created %v, %v", created, err)
	}
	want := protocol.Expect{Tenant: "acme", Job: "app", Tag: "20261218T100000Z", Manifest: man}
	r, err := protocol.VerifyReceipt(body, want, trusted(t, f)...)
	if err != nil {
		t.Fatalf("receipt: %v\n%s", err, body)
	}
	if r.Files != 3 || r.Bytes != int64(len(big)+12) || r.Blobs != int64(1+len(chunk.Split(big))) {
		t.Errorf("receipt counts: %+v", r)
	}
	if r.Committed != "2026-12-18T10:00:00Z" {
		t.Errorf("committed %s", r.Committed)
	}
	// The files a restore without ferrybox needs.
	jd := f.s.jobDir("acme", "app")
	if b, _ := os.ReadFile(filepath.Join(jd, "snapshots", "20261218T100000Z.json")); !bytes.Equal(b, body) {
		t.Errorf("snapshot file differs from the receipt")
	}
	if b, _ := os.ReadFile(filepath.Join(jd, "latest")); string(b) != "20261218T100000Z\n" {
		t.Errorf("latest file %q", b)
	}

	// A retry gets the stored receipt, signed again.
	f.advance(time.Minute)
	again, created, err := f.s.Commit(ctx, "acme", "app", "20261218T100000Z", man, size)
	if err != nil || created || !bytes.Equal(again, body) {
		t.Fatalf("retry: created %v, %v, same body %v", created, err, bytes.Equal(again, body))
	}

	other, osize := f.push(t, "acme", map[string][]byte{"b.txt": []byte("other\n")})
	_, _, err = f.s.Commit(ctx, "acme", "app", "20261218T100000Z", other, osize)
	if e := wantCode(t, err, 409, "TAG_EXISTS"); e.Detail.(map[string]any)["manifest"] != man {
		t.Errorf("TAG_EXISTS detail %v", e.Detail)
	}
	// A tag that differs only in case clashes too, even with the same manifest.
	_, _, err = f.s.Commit(ctx, "acme", "app", "20261218t100000z", man, size)
	wantCode(t, err, 409, "TAG_EXISTS")
	_, _, err = f.s.Commit(ctx, "acme", "app", "latest", man, size)
	wantCode(t, err, 400, "TAG_RESERVED")
	_, _, err = f.s.Commit(ctx, "acme", "App", "t1", man, size)
	wantCode(t, err, 400, "NAME_INVALID")
	_, _, err = f.s.Commit(ctx, "acme", "app", "-t", man, size)
	wantCode(t, err, 400, "NAME_INVALID")
	_, _, err = f.s.Commit(ctx, "acme", "app", "t1", man, size+1)
	wantCode(t, err, 400, "SIZE_INVALID")
	_, _, err = f.s.Commit(ctx, "acme", "app", "t1", protocol.Digest([]byte("nothing")), 7)
	wantCode(t, err, 400, "MANIFEST_BLOB_UNKNOWN")
	notManifest := f.put(t, "acme", []byte(`{"a":1}`))
	_, _, err = f.s.Commit(ctx, "acme", "app", "t1", notManifest, 7)
	if e := wantCode(t, err, 400, "MANIFEST_INVALID"); e.Detail.(map[string]any)["reason"] == "" {
		t.Errorf("no reason")
	}

	// Blobs not stored are listed.
	m, chunks := buildManifest(t, map[string][]byte{"c.txt": []byte("not uploaded"), "a.txt": []byte("hello\n")})
	mb, _ := m.Encode()
	md := f.put(t, "acme", mb)
	_, _, err = f.s.Commit(ctx, "acme", "app", "t2", md, int64(len(mb)))
	e := wantCode(t, err, 400, "BLOB_UNKNOWN")
	if miss := e.Detail.(map[string]any)["missing"].([]string); len(miss) != 1 || miss[0] != protocol.Digest([]byte("not uploaded")) {
		t.Errorf("missing %v", miss)
	}
	for _, c := range chunks {
		f.put(t, "acme", c)
	}
	if _, _, err := f.s.Commit(ctx, "acme", "app", "t2", md, int64(len(mb))); err != nil {
		t.Fatalf("commit after upload: %v", err)
	}

	// A tenant that may not create jobs.
	if _, err := f.db.ExecContext(ctx, `UPDATE sync_tenants SET create_jobs = 0 WHERE name = 'acme'`); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.s.Commit(ctx, "acme", "newjob", "t1", man, size)
	wantCode(t, err, 404, "JOB_UNKNOWN")
	if _, _, err := f.s.Commit(ctx, "acme", "app", "t3", man, size); err != nil {
		t.Fatalf("an existing job: %v", err)
	}
}

// A job's row may come or go while its first backup is committed: the
// retention is saved, or the pull job is removed.
func TestCommitWhileJobChanges(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*Store) error{
		"retention": func(s *Store) error { return s.AddJob(ctx, "acme", "app", 90, 3) },
		"removed": func(s *Store) error {
			if err := s.AddJob(ctx, "acme", "app", 90, 3); err != nil {
				return err
			}
			_, err := s.db.Exec(`DELETE FROM sync_jobs`)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.tenant(t, "acme")
			m, n := f.push(t, "acme", map[string][]byte{"a": []byte("a")})
			if name == "removed" {
				if err := f.s.AddJob(ctx, "acme", "app", 30, 7); err != nil {
					t.Fatal(err)
				}
			}
			// Commit asks for the time after it looked for the job, and
			// before its transaction.
			now, done := f.s.now, false
			f.s.now = func() time.Time {
				if !done {
					done = true
					if err := change(f.s); err != nil {
						t.Error(err)
					}
				}
				return now()
			}
			if _, _, err := f.s.Commit(ctx, "acme", "app", "t1", m, n); err != nil || !done {
				t.Fatalf("%v, changed: %v", err, done)
			}
			jobs, err := f.s.Jobs(ctx, "acme")
			if err != nil || len(jobs) != 1 || jobs[0].Snapshots != 1 {
				t.Fatalf("%+v %v", jobs, err)
			}
			if name == "retention" && (jobs[0].KeepDays != 90 || jobs[0].KeepLast != 3) {
				t.Errorf("the saved retention is lost: %+v", jobs[0])
			}
		})
	}
}

func TestSnapshots(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	man, size := f.push(t, "acme", map[string][]byte{"a": []byte("a")})
	var tags []string
	for i := range 5 {
		tag := protocol.TimeTag(f.now())
		tags = append(tags, tag)
		if _, _, err := f.s.Commit(ctx, "acme", "app", tag, man, size); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			// The clock goes back: commit times still move forward.
			f.advance(-time.Hour)
		}
		f.advance(time.Second)
	}
	body, err := f.s.Snapshot(ctx, "acme", "app", "latest")
	if err != nil {
		t.Fatal(err)
	}
	r, err := protocol.VerifyReceipt(body, protocol.Expect{Tenant: "acme", Job: "app"}, trusted(t, f)...)
	if err != nil || r.Tag != tags[4] {
		t.Fatalf("latest: %v, %+v", err, r)
	}
	if b, _ := os.ReadFile(filepath.Join(f.s.jobDir("acme", "app"), "latest")); string(b) != tags[4]+"\n" {
		t.Errorf("latest file %q, want %s", b, tags[4])
	}
	if _, err := f.s.Snapshot(ctx, "acme", "app", tags[1]); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.Snapshot(ctx, "acme", "app", "nope")
	wantCode(t, err, 404, "SNAPSHOT_UNKNOWN")
	_, err = f.s.Snapshot(ctx, "acme", "nojob", "latest")
	wantCode(t, err, 404, "JOB_UNKNOWN")

	var got []string
	last := ""
	for {
		page, next, err := f.s.ListSnapshots(ctx, "acme", "app", 2, last)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range page {
			got = append(got, p.Tag)
		}
		if next == "" {
			break
		}
		last = next
	}
	wantOrder := slices.Clone(tags)
	slices.Reverse(wantOrder)
	if !slices.Equal(got, wantOrder) {
		t.Errorf("list %v, want %v", got, wantOrder)
	}
	_, _, err = f.s.ListSnapshots(ctx, "acme", "app", 0, "")
	wantCode(t, err, 400, "BAD_REQUEST")
}

func TestReceiptKeyRotation(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	man, size := f.push(t, "acme", map[string][]byte{"a": []byte("a")})
	body, _, err := f.s.Commit(ctx, "acme", "app", "t1", man, size)
	if err != nil {
		t.Fatal(err)
	}
	first := trusted(t, f)
	if len(first) != 1 {
		t.Fatalf("%d keys after the first commit", len(first))
	}
	if ids, _ := f.sec.List(); len(ids) != 1 || !strings.HasPrefix(ids[0], receiptSecretPrefix) {
		t.Fatalf("secret store holds %v", ids)
	}

	nk, err := f.s.RotateReceiptKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := f.s.ReceiptKeys(ctx)
	if len(keys) != 2 || keys[0].Key != nk.Key || keys[0].Status != "active" || keys[1].Status != "retired" {
		t.Fatalf("keys after rotation: %+v", keys)
	}
	// Old receipts are now signed by both; a client trusting either verifies.
	body2, err := f.s.Snapshot(ctx, "acme", "app", "t1")
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Signatures []protocol.Signature `json:"signatures"`
	}
	json.Unmarshal(body2, &resp)
	if len(resp.Signatures) != 2 || resp.Signatures[0].Key != nk.Key {
		t.Fatalf("signatures %+v", resp.Signatures)
	}
	newPub, _ := protocol.ParseKeyID(nk.Key)
	for _, tr := range [][]ed25519.PublicKey{first, {newPub}} {
		if _, err := protocol.VerifyReceipt(body2, protocol.Expect{Tenant: "acme", Job: "app", Tag: "t1"}, tr...); err != nil {
			t.Errorf("verify: %v", err)
		}
	}
	if bytes.Equal(body, body2) {
		t.Errorf("the receipt did not change after rotation")
	}

	if err := f.s.DeleteReceiptKey(ctx, nk.Key); err == nil {
		t.Errorf("the active key was deleted")
	}
	if err := f.s.DeleteReceiptKey(ctx, keys[1].Key); err != nil {
		t.Fatal(err)
	}
	body3, _ := f.s.Snapshot(ctx, "acme", "app", "t1")
	if _, err := protocol.VerifyReceipt(body3, protocol.Expect{Tenant: "acme", Job: "app"}, first...); err == nil {
		t.Errorf("a deleted key still signs")
	}
	if ids, _ := f.sec.List(); len(ids) != 1 {
		t.Errorf("the deleted key's secret is still stored: %v", ids)
	}

	for range MaxRetiredKeys {
		if _, err := f.s.RotateReceiptKey(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.RotateReceiptKey(ctx); err == nil {
		t.Fatalf("rotated past %d retired keys", MaxRetiredKeys)
	}
	body4, err := f.s.Snapshot(ctx, "acme", "app", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := protocol.VerifyReceipt(body4, protocol.Expect{Tenant: "acme", Job: "app"}, trusted(t, f)...); err != nil {
		t.Errorf("8 signatures: %v", err)
	}

	// A second store on the same database and secrets (a restart) signs with
	// the same keys.
	s2, err := Open(Options{Dir: f.dir, DB: f.db, Secrets: f.sec, Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	body5, err := s2.Snapshot(ctx, "acme", "app", "t1")
	if err != nil || !bytes.Equal(body5, body4) {
		t.Errorf("after a restart: %v, same %v", err, bytes.Equal(body5, body4))
	}
}

func TestTenants(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	tok := f.tenant(t, "acme")
	if !strings.HasPrefix(tok, TokenPrefix) || len(tok) != len(TokenPrefix)+43 {
		t.Fatalf("token %d chars", len(tok))
	}
	if _, err := f.s.AddTenant(ctx, "acme"); !errors.Is(err, ErrTenantExists) {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := f.s.AddTenant(ctx, "Acme"); err == nil {
		t.Errorf("a bad name was accepted")
	}
	// Only the hash is stored.
	var n int
	f.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_tenants WHERE CAST(token_hash AS TEXT) LIKE '%' || ? || '%'`, tok[4:20]).Scan(&n)
	if n != 0 {
		t.Errorf("the token is stored in the clear")
	}
	name, disabled, err := f.s.Authenticate(ctx, tok)
	if err != nil || name != "acme" || disabled {
		t.Fatalf("authenticate: %s %v %v", name, disabled, err)
	}
	for _, bad := range []string{"", tok + "x", strings.Repeat("a", 300)} {
		if _, _, err := f.s.Authenticate(ctx, bad); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	tok2, err := f.s.ResetToken(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.Authenticate(ctx, tok); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("the old token still works")
	}
	if err := f.s.SetTenantDisabled(ctx, "acme", true); err != nil {
		t.Fatal(err)
	}
	if _, disabled, _ := f.s.Authenticate(ctx, tok2); !disabled {
		t.Errorf("not disabled")
	}
	if _, err := f.s.ResetToken(ctx, "nobody"); !errors.Is(err, ErrTenantUnknown) {
		t.Errorf("reset of an unknown tenant: %v", err)
	}
	f.put(t, "acme", []byte("x"))
	ts, err := f.s.Tenants(ctx)
	if err != nil || len(ts) != 1 || ts[0].Blobs != 1 || !ts[0].Disabled || ts[0].TokenCreated == "" {
		t.Fatalf("tenants %+v %v", ts, err)
	}
}

func TestPruneAndSweep(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	day := 24 * time.Hour

	// One snapshot a day for 40 days, each with its own file and a shared one.
	shared := []byte("in every snapshot")
	var mans []string
	for i := range 40 {
		man, size := f.push(t, "acme", map[string][]byte{"shared": shared, "day": []byte{'d', byte(i)}})
		mans = append(mans, man)
		if _, _, err := f.s.Commit(ctx, "acme", "app", protocol.TimeTag(f.now()), man, size); err != nil {
			t.Fatal(err)
		}
		f.advance(day)
	}
	// An upload no snapshot uses.
	orphan := f.put(t, "acme", []byte("orphan"))
	f.advance(-day) // now = the last commit's day

	n, err := f.s.Prune(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// keep_days 30 keeps the snapshots of the last 30 days (31 commits, days
	// 9..39 inclusive of the boundary) ; days 0..8 go.
	list, _, _ := f.s.ListSnapshots(ctx, "acme", "app", 1000, "")
	if n != 40-len(list) || len(list) < 30 || len(list) > 31 {
		t.Fatalf("pruned %d, kept %d", n, len(list))
	}
	if _, err := os.Stat(filepath.Join(f.s.jobDir("acme", "app"), "snapshots", protocol.TimeTag(f.now().Add(-39*day))+".json")); !os.IsNotExist(err) {
		t.Errorf("a pruned snapshot's file is still there")
	}

	// Gone: the day file and manifest of each pruned snapshot, all uploaded
	// more than a lease ago. The orphan is new: its lease keeps it.
	st, err := f.s.Sweep(ctx)
	if err != nil || st.Blobs != 2*n {
		t.Fatalf("first sweep: %+v %v, want %d blobs", st, err, 2*n)
	}
	if miss, _ := f.s.Missing(ctx, "acme", []string{orphan}); len(miss) != 0 {
		t.Fatalf("the orphan was swept within its lease")
	}
	// Asking about it renewed the lease; once that runs out it goes.
	f.advance(Lease + time.Hour)
	st, err = f.s.Sweep(ctx)
	if err != nil || st.Blobs != 1 {
		t.Fatalf("second sweep: %+v %v", st, err)
	}
	miss, _ := f.s.Missing(ctx, "acme", []string{orphan, mans[0], mans[39], protocol.Digest(shared)})
	if !slices.Equal(miss, []string{orphan, mans[0]}) {
		t.Errorf("after the sweep, missing %v", miss)
	}
	if _, err := os.Stat(f.s.blobPath("acme", orphan)); !os.IsNotExist(err) {
		t.Errorf("the orphan's file is still there")
	}
	// Every kept snapshot is still whole.
	used, err := f.s.referenced(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if miss, _ := f.s.notStored(ctx, "acme", slices.Collect(maps.Keys(used))); len(miss) != 0 {
		t.Fatalf("kept snapshots lost %d blobs", len(miss))
	}

	// keep_last wins over keep_days, and the newest is never pruned.
	if err := f.s.SetRetention(ctx, "acme", "app", 0, 1); err != nil {
		t.Fatal(err)
	}
	f.advance(100 * day)
	if _, err := f.s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	list, _, _ = f.s.ListSnapshots(ctx, "acme", "app", 1000, "")
	if len(list) != 1 || list[0].Manifest != mans[39] {
		t.Fatalf("kept %+v", list)
	}

	// A damaged manifest stops the tenant's sweep rather than losing blobs.
	if err := os.WriteFile(f.s.blobPath("acme", mans[39]), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.put(t, "acme", []byte("orphan 2"))
	f.advance(Lease + time.Hour)
	st, err = f.s.Sweep(ctx)
	if err != nil || st.Blobs != 0 || !slices.Equal(st.Skipped, []string{"acme"}) {
		t.Fatalf("sweep with a damaged manifest: %+v %v", st, err)
	}
}

func TestConcurrentUploadsAndCommits(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	man, size := f.push(t, "acme", map[string][]byte{"a": []byte("a")})
	data := []byte("same blob from many clients")
	d := protocol.Digest(data)
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := f.s.PutBlob(ctx, "acme", d, int64(len(data)), Zstd, bytes.NewReader(zst(t, data)))
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, _, err := f.s.Commit(ctx, "acme", "app", "t"+string(rune('a'+i%5)), man, size)
			errs <- err
		}()
	}
	go func() {
		for range 5 {
			f.s.Sweep(ctx)
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	list, _, _ := f.s.ListSnapshots(ctx, "acme", "app", 100, "")
	if len(list) != 5 {
		t.Errorf("%d snapshots, want 5", len(list))
	}
	if _, err := f.s.readBlob(ctx, "acme", d); err != nil {
		t.Error(err)
	}
}

// Two uploads of one blob at once, one raw and one zstd (so their stored
// sizes differ), must leave a file that matches the row (review of
// T-18/T-19, item 1): the file is read back whole and checked.
func TestConcurrentSameBlob(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	for round := range 20 {
		data := bytes.Repeat([]byte(fmt.Sprintf("blob %d ", round)), 20_000)
		d := protocol.Digest(data)
		z := zst(t, data)
		start := make(chan struct{})
		var wg sync.WaitGroup
		created := make([]bool, 6)
		for i := range created {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				var err error
				if i%2 == 0 {
					created[i], err = f.s.PutBlob(ctx, "acme", d, int64(len(data)), Raw, bytes.NewReader(data))
				} else {
					created[i], err = f.s.PutBlob(ctx, "acme", d, int64(len(data)), Zstd, bytes.NewReader(z))
				}
				if err != nil {
					t.Errorf("upload %d: %v", i, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		n := 0
		for _, c := range created {
			if c {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("round %d: %d uploads report creating the blob, want 1", round, n)
		}
		b, err := f.s.OpenBlob(ctx, "acme", d)
		if err != nil {
			t.Fatal(err)
		}
		fi, _ := b.File.Stat()
		b.File.Close()
		if fi.Size() != b.StoredSize {
			t.Fatalf("round %d: the row says %d bytes stored, the file has %d", round, b.StoredSize, fi.Size())
		}
		if got, err := f.s.readBlob(ctx, "acme", d); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("round %d: read back: %v", round, err)
		}
	}
	f.s.mu.Lock()
	left := len(f.s.blobs)
	f.s.mu.Unlock()
	if left != 0 {
		t.Errorf("%d digest locks left behind", left)
	}
}

func TestMkdirAllSync(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "a", "b", "c")
	if err := mkdirAllSync(dir); err != nil {
		t.Fatal(err)
	}
	if err := mkdirAllSync(dir); err != nil {
		t.Fatalf("existing folder: %v", err)
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("made %v %v", fi, err)
	}
	os.WriteFile(filepath.Join(root, "file"), nil, 0o600)
	if err := mkdirAllSync(filepath.Join(root, "file", "x")); err == nil {
		t.Errorf("a folder under a file was made")
	}
}

// A sweep postpones a tenant when a snapshot is committed while it reads
// the manifests, and still never deletes what a snapshot uses.
func TestSweepGeneration(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	g1, err := f.s.snapshotGeneration(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	man, size := f.push(t, "acme", map[string][]byte{"a": []byte("one")})
	if _, _, err := f.s.Commit(ctx, "acme", "app", "20261218T100000Z", man, size); err != nil {
		t.Fatal(err)
	}
	g2, _ := f.s.snapshotGeneration(ctx, "acme")
	if g1 == g2 {
		t.Errorf("a commit left the generation at %q", g1)
	}
}

func TestStaleTemps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	man, size := f.push(t, "acme", map[string][]byte{"a": []byte("one")})
	if _, _, err := f.s.Commit(ctx, "acme", "app", "20261218T100000Z", man, size); err != nil {
		t.Fatal(err)
	}
	snaps := filepath.Join(f.s.jobDir("acme", "app"), "snapshots")
	stale := filepath.Join(snaps, ".tmp-123")
	keep := filepath.Join(snaps, "keep.json.note")
	os.WriteFile(stale, []byte("x"), 0o600)
	os.WriteFile(keep, []byte("x"), 0o600)
	// Their age counts from the fixture's clock, not the wall clock: the test
	// must not depend on today's date.
	for _, p := range []string{stale, keep} {
		os.Chtimes(p, f.now(), f.now())
	}
	f.advance(48 * time.Hour)
	if _, err := f.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale temp file left: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("a non-temp file was removed: %v", err)
	}
}
