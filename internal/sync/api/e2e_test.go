package api_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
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
