package pull

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// sink stores a backup the daemon reads itself. It goes through the same
// handler as a pull's client, so it can do no more than one, and the size
// limit, the free-space floor and the caps on uploads hold for it too.
type sink struct {
	ctx         context.Context
	h           http.Handler
	tenant, job string

	seen    map[string]bool
	batch   []blob
	size    int
	sending chan error // the batch on its way; nil when none is
}

type blob struct {
	digest string
	data   []byte
}

const (
	sinkBatch   = 16 << 20
	sinkUploads = 4
)

var encoder, _ = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(sinkUploads))

func newSink(ctx context.Context, h http.Handler, tenant, job string) *sink {
	return &sink{ctx: ctx, h: h, tenant: tenant, job: job, seen: map[string]bool{}}
}

// store cuts r into blobs and stores the ones that are missing.
func (s *sink) store(r io.Reader, l *listing) ([]protocol.BlobRef, int64, error) {
	refs := []protocol.BlobRef{}
	var size int64
	take := func(data []byte) error {
		if err := l.blob(); err != nil {
			return err
		}
		d, err := s.put(data)
		refs = append(refs, protocol.BlobRef{Digest: d, Size: int64(len(data))})
		size += int64(len(data))
		return err
	}
	// Most files are smaller than the smallest chunk: no chunker for them.
	head, err := io.ReadAll(io.LimitReader(r, chunk.MinSize+1))
	if err != nil {
		return nil, 0, err
	}
	if len(head) <= chunk.MinSize {
		if len(head) > 0 {
			err = take(head)
		}
		return refs, size, err
	}
	c := chunk.New(io.MultiReader(bytes.NewReader(head), r))
	for {
		ch, err := c.Next()
		if err == io.EOF {
			return refs, size, nil
		}
		if err == nil {
			err = take(ch.Data)
		}
		if err != nil {
			return nil, 0, err
		}
	}
}

func (s *sink) put(data []byte) (string, error) {
	d := protocol.Digest(data)
	if s.seen[d] {
		return d, s.ctx.Err()
	}
	s.seen[d] = true
	s.batch = append(s.batch, blob{d, bytes.Clone(data)})
	s.size += len(data)
	if s.size >= sinkBatch || len(s.batch) >= 1000 {
		return d, s.next()
	}
	return d, nil
}

// next waits for the batch on its way and sends the current one.
func (s *sink) next() error {
	if err := s.wait(); err != nil {
		return err
	}
	batch, done := s.batch, make(chan error, 1)
	s.batch, s.size, s.sending = nil, 0, done
	go func() { done <- s.send(batch) }()
	return nil
}

func (s *sink) wait() error {
	if s.sending == nil {
		return nil
	}
	err := <-s.sending
	s.sending = nil
	return err
}

func (s *sink) flush() error {
	if err := s.next(); err != nil {
		return err
	}
	return s.wait()
}

func (s *sink) send(batch []blob) error {
	if len(batch) == 0 {
		return nil
	}
	digests := make([]string, len(batch))
	for i, b := range batch {
		digests[i] = b.digest
	}
	var ans struct {
		Missing []string `json:"missing"`
	}
	if _, err := s.call(http.MethodPost, "/blobs/missing", map[string]any{"digests": digests}, &ans); err != nil {
		return err
	}
	missing := map[string]bool{}
	for _, d := range ans.Missing {
		missing[d] = true
	}
	var wg sync.WaitGroup
	todo, errs := make(chan blob), make(chan error, sinkUploads)
	for range sinkUploads {
		wg.Go(func() {
			var failed error
			for b := range todo {
				if failed == nil {
					failed = s.upload(b)
				}
			}
			errs <- failed
		})
	}
	for _, b := range batch {
		if missing[b.digest] {
			todo <- b
		}
	}
	close(todo)
	wg.Wait()
	var err error
	for range sinkUploads {
		if e := <-errs; e != nil {
			err = e
		}
	}
	return err
}

func (s *sink) upload(b blob) error {
	body := encoder.EncodeAll(b.data, nil)
	_, err := s.do(http.MethodPut, "/v1/"+s.tenant+"/blobs/"+b.digest, body, map[string]string{
		"Content-Type": "application/zstd", "Ferrybox-Blob-Size": strconv.Itoa(len(b.data))}, nil)
	return err
}

// commit makes the snapshot of everything in l.
func (s *sink) commit(m *protocol.Manifest, started time.Time) error {
	b, err := m.Encode()
	if err != nil {
		return failure(CodeClient, "the backup cannot be described: %s", clean(err.Error(), 400))
	}
	d := protocol.Digest(b)
	if !s.seen[d] {
		s.batch = append(s.batch, blob{d, b})
	}
	if err := s.flush(); err != nil {
		return err
	}
	base := protocol.TimeTag(started)
	for n := range 1000 {
		tag := base
		if n > 0 {
			tag += "." + strconv.Itoa(n)
		}
		code, err := s.call(http.MethodPut, "/jobs/"+s.job+"/snapshots/"+tag, map[string]any{"manifest": d, "size": len(b)}, nil)
		if code != "TAG_EXISTS" {
			return err
		}
	}
	return failure(CodeInternal, "no free tag after %s", base)
}

func (s *sink) report(rep syncapi.PullReport) error {
	b, err := json.Marshal(rep)
	if err == nil {
		_, err = s.do(http.MethodPost, "/v1/pull/report", b, map[string]string{"Content-Type": "application/json"}, nil)
	}
	return err
}

func (s *sink) call(method, path string, in, out any) (string, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return s.do(method, "/v1/"+s.tenant+path, b, map[string]string{"Content-Type": "application/json"}, out)
}

// do is one request to the handler, tried again while the daemon is busy.
// code is the refusal's.
func (s *sink) do(method, path string, body []byte, headers map[string]string, out any) (code string, err error) {
	for wait := 200 * time.Millisecond; ; wait *= 2 {
		req, err := http.NewRequestWithContext(s.ctx, method, "http://localhost"+path, bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Content-Length", strconv.Itoa(len(body)))
		req.Header.Set(syncapi.PullPhaseHeader, syncapi.PullPhaseBackup)
		w := &answer{header: http.Header{}, status: http.StatusOK}
		s.h.ServeHTTP(w, req)
		if err := context.Cause(s.ctx); err != nil {
			return "", err
		}
		if w.status < 300 {
			if out != nil {
				err = json.Unmarshal(w.body.Bytes(), out)
			}
			return "", err
		}
		var refused struct {
			Errors []struct{ Code, Message string }
		}
		json.Unmarshal(w.body.Bytes(), &refused)
		msg := fmt.Sprintf("status %d", w.status)
		if len(refused.Errors) > 0 {
			code, msg = refused.Errors[0].Code, refused.Errors[0].Message
		}
		if w.status != http.StatusServiceUnavailable && w.status != http.StatusTooManyRequests || wait > 30*time.Second {
			return code, failure(CodeInternal, "the backup could not be stored: %s", clean(msg, 400))
		}
		select {
		case <-time.After(wait):
		case <-s.ctx.Done():
			return "", context.Cause(s.ctx)
		}
	}
}

// answer is the response of a handler called in this process.
type answer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *answer) Header() http.Header         { return a.header }
func (a *answer) WriteHeader(status int)      { a.status = status }
func (a *answer) Write(b []byte) (int, error) { return a.body.Write(b) }
