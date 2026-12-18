package api_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// startDaemon runs a daemon with the sync service on loopback ports and an
// in-memory secret store, and returns the service.
func startDaemon(t *testing.T) *api.Service {
	t.Helper()
	dir, err := os.MkdirTemp("", "fb") // short: the API socket path is limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sec := secrets.NewMemory()
	svc := &api.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return sec, nil }}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: dir},
		HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Shutdown(context.Background()) })
	return svc
}

// client is a small push client built from the protocol package, as the
// TypeScript client is meant to work: chunk, ask what is missing, upload,
// commit, verify the receipt; and the reverse to restore.
type client struct {
	t       *testing.T
	base    string
	tenant  string
	token   string
	trusted []ed25519.PublicKey
	hc      *http.Client
	// uploaded counts blob uploads, for the dedupe check.
	uploaded int
	mu       sync.Mutex
}

func newClient(t *testing.T, svc *api.Service, tenant, token string) *client {
	keys, err := svc.Store().ReceiptKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, base: "http://" + svc.ListenAddr(), tenant: tenant, token: token, hc: &http.Client{}}
	for _, k := range keys {
		p, err := protocol.ParseKeyID(k.Key)
		if err != nil {
			t.Fatal(err)
		}
		c.trusted = append(c.trusted, p)
	}
	return c
}

func (c *client) do(method, p string, hdr map[string]string, body []byte) (*http.Response, []byte, error) {
	req, err := http.NewRequest(method, c.base+"/v1/"+c.tenant+p, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Ferrybox-Protocol", "1")
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", "ferrybox-go-test/1")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp, b, err
}

func (c *client) postJSON(method, p string, v any) (*http.Response, []byte) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	resp, body, err := c.do(method, p, map[string]string{"Content-Type": "application/json"}, b)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp, body
}

// snapshot is what a client builds before uploading.
type snapshot struct {
	manifest []byte
	blobs    map[string][]byte
}

// source is one thing to back up: a folder, or one file of another kind.
type source struct {
	name, kind, path string
}

// build chunks the sources into a manifest and its blobs.
func build(t *testing.T, sources []source) snapshot {
	t.Helper()
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: chunk.ID,
		Created: protocol.FormatTime(time.Now()), Client: protocol.Client{Name: "ferrybox-go-test", Version: "1"},
		Entries: []protocol.Entry{}}
	snap := snapshot{blobs: map[string][]byte{}}
	sort.Slice(sources, func(i, j int) bool { return sources[i].name < sources[j].name })
	for _, s := range sources {
		m.Sources = append(m.Sources, protocol.Source{Name: s.name, Kind: s.kind})
		if s.kind != "folder" {
			m.Entries = append(m.Entries, fileEntry(t, s.name+"/"+filepath.Base(s.path), s.path, snap.blobs))
			continue
		}
		err := filepath.WalkDir(s.path, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(s.path, p)
			mp := s.name
			if rel != "." {
				mp += "/" + filepath.ToSlash(rel)
			}
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			switch {
			case fi.IsDir():
				m.Entries = append(m.Entries, protocol.Entry{Path: mp, Type: "dir", Mode: ptr(uint32(fi.Mode().Perm())),
					Mtime: ptr(protocol.FormatTime(fi.ModTime()))})
			case fi.Mode()&fs.ModeSymlink != 0:
				target, err := os.Readlink(p)
				if err != nil {
					return err
				}
				m.Entries = append(m.Entries, protocol.Entry{Path: mp, Type: "symlink", Target: &target})
			case fi.Mode().IsRegular():
				m.Entries = append(m.Entries, fileEntry(t, mp, p, snap.blobs))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Bytewise order by path (WalkDir's order differs: "a/b" vs "a-b").
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Path < m.Entries[j].Path })
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	snap.manifest = b
	return snap
}

func ptr[T any](v T) *T { return &v }

// fileEntry chunks one file as a stream.
func fileEntry(t *testing.T, mp, p string, blobs map[string][]byte) protocol.Entry {
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, _ := f.Stat()
	e := protocol.Entry{Path: mp, Type: "file", Mode: ptr(uint32(fi.Mode().Perm())),
		Mtime: ptr(protocol.FormatTime(fi.ModTime())), Size: ptr(int64(0)), Blobs: []protocol.BlobRef{}}
	ch := chunk.New(f)
	for {
		c, err := ch.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		d := protocol.Digest(c.Data)
		blobs[d] = bytes.Clone(c.Data)
		e.Blobs = append(e.Blobs, protocol.BlobRef{Digest: d, Size: int64(len(c.Data))})
		*e.Size += int64(len(c.Data))
	}
	return e
}

var zenc, _ = zstd.NewWriter(nil, zstd.WithWindowSize(4<<20))

// upload sends one blob, as zstd or as is.
func (c *client) upload(d string, data []byte, asZstd bool) error {
	hdr := map[string]string{"Ferrybox-Blob-Size": strconv.Itoa(len(data)), "Content-Type": "application/octet-stream"}
	body := data
	if asZstd {
		body = zenc.EncodeAll(data, nil)
		hdr["Content-Type"] = "application/zstd"
	}
	resp, b, err := c.do(http.MethodPut, "/blobs/"+d, hdr, body)
	if err != nil {
		return err
	}
	if resp.StatusCode != 201 && resp.StatusCode != 200 {
		return fmt.Errorf("upload %s: %d %s", d, resp.StatusCode, b)
	}
	if resp.Header.Get("Ferrybox-Digest") != d {
		return fmt.Errorf("upload %s: Ferrybox-Digest %q", d, resp.Header.Get("Ferrybox-Digest"))
	}
	c.mu.Lock()
	c.uploaded++
	c.mu.Unlock()
	return nil
}

// push uploads what is missing and commits job/tag, returning the verified
// receipt (protocol.md, section 7.12).
func (c *client) push(job, tag string, s snapshot) *protocol.Receipt {
	c.t.Helper()
	ids := make([]string, 0, len(s.blobs)+1)
	for d := range s.blobs {
		ids = append(ids, d)
	}
	md := protocol.Digest(s.manifest)
	ids = append(ids, md)
	resp, body := c.postJSON(http.MethodPost, "/blobs/missing", map[string]any{"digests": ids})
	if resp.StatusCode != 200 {
		c.t.Fatalf("missing: %d %s", resp.StatusCode, body)
	}
	var missing struct{ Missing []string }
	json.Unmarshal(body, &missing)

	work := make(chan string)
	errs := make(chan error, len(missing.Missing))
	var wg sync.WaitGroup
	for range api.UploadConcurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range work {
				data, ok := s.blobs[d]
				if !ok {
					data = s.manifest
				}
				errs <- c.upload(d, data, d[len(d)-1]%2 == 0)
			}
		}()
	}
	for _, d := range missing.Missing {
		work <- d
	}
	close(work)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			c.t.Fatal(err)
		}
	}

	resp, body = c.postJSON(http.MethodPut, "/jobs/"+job+"/snapshots/"+tag, map[string]any{"manifest": md, "size": len(s.manifest)})
	if resp.StatusCode != 201 {
		c.t.Fatalf("commit: %d %s", resp.StatusCode, body)
	}
	r, err := protocol.VerifyReceipt(body, protocol.Expect{Tenant: c.tenant, Job: job, Tag: tag, Manifest: md}, c.trusted...)
	if err != nil {
		c.t.Fatalf("receipt: %v", err)
	}
	return r
}

// blob downloads one blob and checks it (protocol.md, section 2.3).
func (c *client) blob(d string, size int64, raw bool) []byte {
	c.t.Helper()
	accept := "application/zstd"
	if raw {
		accept = "application/octet-stream"
	}
	resp, body, err := c.do(http.MethodGet, "/blobs/"+d, map[string]string{"Accept": accept}, nil)
	if err != nil || resp.StatusCode != 200 {
		c.t.Fatalf("get %s: %v %v %s", d, err, resp.Status, body)
	}
	if resp.Header.Get("Content-Type") != accept {
		c.t.Fatalf("get %s: Content-Type %s", d, resp.Header.Get("Content-Type"))
	}
	data := body
	if !raw {
		dec, _ := zstd.NewReader(nil, zstd.WithDecoderMaxWindow(8<<20))
		defer dec.Close()
		data, err = dec.DecodeAll(body, nil)
		if err != nil {
			c.t.Fatal(err)
		}
	}
	if int64(len(data)) != size || protocol.Digest(data) != d || resp.Header.Get("Ferrybox-Blob-Size") != strconv.FormatInt(size, 10) {
		c.t.Fatalf("get %s: bad content", d)
	}
	return data
}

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

func TestAPIErrors(t *testing.T) {
	svc := startDaemon(t)
	ctx := context.Background()
	token, _ := svc.Store().AddTenant(ctx, "acme")
	otherToken, _ := svc.Store().AddTenant(ctx, "other")
	c := newClient(t, svc, "acme", token)
	data := []byte("some content")
	d := protocol.Digest(data)

	type errBody struct {
		Errors []struct {
			Code    string
			Message string
			Detail  map[string]any
		}
	}
	check := func(name string, resp *http.Response, body []byte, status int, code string) errBody {
		t.Helper()
		var e errBody
		if err := json.Unmarshal(body, &e); err != nil || resp.StatusCode != status || len(e.Errors) != 1 || e.Errors[0].Code != code {
			t.Errorf("%s: got %d %s, want %d %s", name, resp.StatusCode, body, status, code)
		}
		if resp.Header.Get("Ferrybox-Protocol") != "1" || resp.Header.Get("Ferrybox-Request-Id") == "" {
			t.Errorf("%s: protocol headers missing", name)
		}
		return e
	}
	raw := func(method, url string, hdr map[string]string, body io.Reader) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://"+svc.ListenAddr()+url, body)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}

	// Capabilities need no token.
	resp, body := raw("GET", "/v1/", nil, nil)
	var caps struct {
		Protocol    int
		ReceiptKeys []struct{ Key, Status string }
		Limits      map[string]int
	}
	if json.Unmarshal(body, &caps); resp.StatusCode != 200 || caps.Protocol != 1 || len(caps.ReceiptKeys) != 1 ||
		caps.ReceiptKeys[0].Status != "active" || caps.Limits["blobMaxBodyBytes"] != 68157440 {
		t.Errorf("capabilities: %d %s", resp.StatusCode, body)
	}

	resp, body = raw("POST", "/v1/acme/blobs/missing", map[string]string{"Content-Type": "application/json"}, strings.NewReader(`{"digests":[]}`))
	check("no token", resp, body, 401, "UNAUTHORIZED")
	if resp.Header.Get("WWW-Authenticate") != `Bearer realm="ferrybox"` {
		t.Errorf("WWW-Authenticate %q", resp.Header.Get("WWW-Authenticate"))
	}
	resp, body = raw("GET", "/v1/acme/jobs/app/snapshots", map[string]string{"Authorization": "Bearer " + otherToken}, nil)
	check("another tenant's token", resp, body, 403, "DENIED")
	resp, body, _ = c.do("GET", "/jobs/app/snapshots", map[string]string{"Ferrybox-Protocol": "2"}, nil)
	if e := check("protocol 2", resp, body, 400, "PROTOCOL_UNSUPPORTED"); len(e.Errors) == 1 && fmt.Sprint(e.Errors[0].Detail["supported"]) != "[1]" {
		t.Errorf("supported: %v", e.Errors[0].Detail)
	}
	resp, body, _ = c.do("PUT", "/blobs/"+d, map[string]string{"Content-Type": "application/zstd", "Content-Encoding": "gzip", "Ferrybox-Blob-Size": "12"}, data)
	check("Content-Encoding", resp, body, 415, "UNSUPPORTED_MEDIA_TYPE")
	resp, body, _ = c.do("PUT", "/blobs/"+d, map[string]string{"Content-Type": "text/plain", "Ferrybox-Blob-Size": "12"}, data)
	check("text/plain", resp, body, 415, "UNSUPPORTED_MEDIA_TYPE")
	resp, body, _ = c.do("PUT", "/blobs/"+d, map[string]string{"Content-Type": "application/octet-stream"}, data)
	check("no size", resp, body, 400, "SIZE_INVALID")
	resp, body, _ = c.do("PUT", "/blobs/"+d, map[string]string{"Content-Type": "application/octet-stream", "Ferrybox-Blob-Size": "11"}, data)
	check("length differs", resp, body, 400, "SIZE_INVALID")
	resp, body, _ = c.do("PUT", "/blobs/"+protocol.Digest([]byte("other")), map[string]string{"Content-Type": "application/octet-stream", "Ferrybox-Blob-Size": "12"}, data)
	check("wrong digest", resp, body, 400, "DIGEST_INVALID")
	resp, body, _ = c.do("PUT", "/blobs/"+d, map[string]string{"Content-Type": "application/zstd", "Ferrybox-Blob-Size": "12"}, data)
	check("not zstd", resp, body, 400, "BLOB_ENCODING_INVALID")
	// Chunked: no Content-Length.
	req, _ := http.NewRequest("PUT", c.base+"/v1/acme/blobs/"+d, io.MultiReader(bytes.NewReader(data)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Ferrybox-Blob-Size", "12")
	req.ContentLength = -1
	if r2, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	} else {
		b, _ := io.ReadAll(r2.Body)
		r2.Body.Close()
		check("chunked", r2, b, 411, "LENGTH_REQUIRED")
	}
	resp, body, _ = c.do("GET", "/blobs/"+d, nil, nil)
	check("unknown blob", resp, body, 404, "BLOB_UNKNOWN")

	if err := c.upload(d, data, false); err != nil {
		t.Fatal(err)
	}
	resp, body, _ = c.do("PUT", "/blobs/"+d, map[string]string{"Content-Type": "application/octet-stream", "Ferrybox-Blob-Size": "12"}, data)
	if resp.StatusCode != 200 {
		t.Errorf("repeat upload: %d %s", resp.StatusCode, body)
	}
	resp, body, _ = c.do("GET", "/blobs/"+d, map[string]string{"Accept": "text/html"}, nil)
	check("Accept text/html", resp, body, 406, "NOT_ACCEPTABLE")
	resp, body, _ = c.do("GET", "/blobs/"+d, map[string]string{"Accept": "application/zstd;q=0.5, application/octet-stream"}, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(body, data) {
		t.Errorf("Accept octet-stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp, body, _ = c.do("HEAD", "/blobs/"+d, map[string]string{"Accept": "*/*"}, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/zstd" || len(body) != 0 || resp.Header.Get("Ferrybox-Blob-Size") != "12" {
		t.Errorf("HEAD: %d %v", resp.StatusCode, resp.Header)
	}

	many := make([]string, 10_001)
	for i := range many {
		many[i] = d
	}
	resp, body = c.postJSON("POST", "/blobs/missing", map[string]any{"digests": many})
	check("10 001 digests", resp, body, 413, "TOO_LARGE")
	resp, body = c.postJSON("POST", "/blobs/missing", map[string]any{"digests": []string{"sha256:XYZ"}})
	check("bad digest", resp, body, 400, "DIGEST_INVALID")
	resp, body = c.postJSON("POST", "/blobs/missing", map[string]any{"nope": 1})
	check("no digests", resp, body, 400, "BAD_REQUEST")
	resp, body = c.postJSON("POST", "/blobs/missing", map[string]any{"digests": []string{d, d}, "future": true})
	if resp.StatusCode != 200 || string(body) != `{"missing":[]}` {
		t.Errorf("missing with an unknown field: %d %s", resp.StatusCode, body)
	}

	resp, body = c.postJSON("PUT", "/jobs/app/snapshots/latest", map[string]any{"manifest": d, "size": 12})
	check("latest", resp, body, 400, "TAG_RESERVED")
	resp, body = c.postJSON("PUT", "/jobs/App/snapshots/t1", map[string]any{"manifest": d, "size": 12})
	check("job name", resp, body, 400, "NAME_INVALID")
	resp, body = c.postJSON("PUT", "/jobs/app/snapshots/t1", map[string]any{"manifest": d, "size": 12})
	check("not a manifest", resp, body, 400, "MANIFEST_INVALID")
	resp, body = c.postJSON("PUT", "/jobs/app/snapshots/t1", map[string]any{"manifest": d})
	check("no size", resp, body, 400, "BAD_REQUEST")
	resp, body, _ = c.do("GET", "/jobs/app/snapshots/t1", nil, nil)
	check("unknown job", resp, body, 404, "JOB_UNKNOWN")
	resp, body, _ = c.do("DELETE", "/jobs/app/snapshots/t1", nil, nil)
	check("DELETE", resp, body, 405, "METHOD_NOT_ALLOWED")

	// Disabled tenants are refused.
	svc.Store().SetTenantDisabled(ctx, "acme", true)
	resp, body, _ = c.do("GET", "/blobs/"+d, nil, nil)
	check("disabled", resp, body, 403, "DENIED")

	// Repeated bad tokens are slowed down.
	var last *http.Response
	for range 25 {
		last, body = raw("GET", "/v1/acme/jobs/app/snapshots", map[string]string{"Authorization": "Bearer fbx_wrong"}, nil)
	}
	check("rate limit", last, body, 429, "TOO_MANY_REQUESTS")
	if last.Header.Get("Retry-After") == "" {
		t.Errorf("no Retry-After")
	}
	// ...but a valid token from the same address still works: every client
	// behind a tunnel shares 127.0.0.1 (review of T-18/T-19, item 2).
	svc.Store().SetTenantDisabled(ctx, "acme", false)
	resp, body, _ = c.do("GET", "/blobs/"+d, nil, nil)
	if resp.StatusCode != 200 {
		t.Errorf("a valid token after others failed: %d %s", resp.StatusCode, body)
	}
	resp, body = raw("GET", "/v1/acme/jobs/app/snapshots", map[string]string{"Authorization": "Bearer fbx_wrong"}, nil)
	check("still limited", resp, body, 429, "TOO_MANY_REQUESTS")
}
