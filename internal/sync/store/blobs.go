package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/klauspost/compress/zstd"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// Limits of protocol.md, section 7.5.
const (
	ChunkMaxBytes     = 4 << 20
	BlobMaxBytes      = 64 << 20
	BlobMaxBodyBytes  = 65 << 20
	ZstdMaxWindow     = 8 << 20
	MissingMaxDigests = 10_000
)

// Encoding is how an uploaded blob body is sent (protocol.md, section 2.2).
type Encoding int

const (
	// Zstd is application/zstd: zstd frames, kept as sent once verified.
	Zstd Encoding = iota
	// Raw is application/octet-stream: the content, compressed on arrival.
	Raw
)

func (s *Store) blobPath(tenant, digest string) string {
	h := strings.TrimPrefix(digest, "sha256:")
	return filepath.Join(s.tenantDir(tenant), "blobs", "sha256", h[:2], h+".zst")
}

func (s *Store) tmpDir(tenant string) string { return filepath.Join(s.tenantDir(tenant), "tmp") }

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// blobSize returns a stored blob's size, and ok = false if it is not stored
// (or a scrub found it damaged).
func blobSize(ctx context.Context, q querier, tenant, digest string) (size, stored int64, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT size, stored_size FROM sync_blobs WHERE tenant = ? AND digest = ? AND bad_at IS NULL`,
		tenant, digest).Scan(&size, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	return size, stored, err == nil, err
}

func digestInvalid(digest string) *Error {
	return errorf(http.StatusBadRequest, "DIGEST_INVALID", "%q is not a blob id (sha256:<64 lowercase hex>)", digest)
}

// BodyError wraps an error reading the request body (a dropped connection,
// or a body over the limit), as opposed to a fault in the blob itself.
type BodyError struct{ Err error }

func (e *BodyError) Error() string { return "reading the upload: " + e.Err.Error() }
func (e *BodyError) Unwrap() error { return e.Err }

// HasBlob reports whether tenant has the blob stored and verified, renewing
// its lease if so.
func (s *Store) HasBlob(ctx context.Context, tenant, digest string) (bool, error) {
	if !protocol.ValidDigest(digest) {
		return false, digestInvalid(digest)
	}
	l := s.tenantLock(tenant)
	l.RLock()
	defer l.RUnlock()
	return s.touchBlob(ctx, tenant, digest)
}

// touchBlob renews a stored blob's lease and reports whether it is stored
// (a damaged one is not). Called with the tenant's lock held.
func (s *Store) touchBlob(ctx context.Context, tenant, digest string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sync_blobs SET seen = ? WHERE tenant = ? AND digest = ? AND bad_at IS NULL`,
		s.now().Unix(), tenant, digest)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// PutBlob stores one blob of tenant, as an upload of protocol.md, section
// 7.8: body is decompressed (Zstd) or compressed (Raw) while it is read,
// counted and hashed, and nothing is stored unless it is exactly size bytes
// that hash to digest. created is false when the blob was already stored;
// then body is not read. Refusals are *Error; a failure reading body is a
// *BodyError.
func (s *Store) PutBlob(ctx context.Context, tenant, digest string, size int64, enc Encoding, body io.Reader) (created bool, err error) {
	if !protocol.ValidDigest(digest) {
		return false, digestInvalid(digest)
	}
	if size > BlobMaxBytes {
		return false, errorf(http.StatusRequestEntityTooLarge, "TOO_LARGE", "a blob is at most %d bytes, not %d", BlobMaxBytes, size)
	}
	if size < 1 {
		return false, errorf(http.StatusBadRequest, "SIZE_INVALID", "a blob is 1 to %d bytes, not %d", BlobMaxBytes, size)
	}
	if ok, err := s.HasBlob(ctx, tenant, digest); err != nil || ok {
		return false, err
	}

	tmpDir := s.tmpDir(tenant)
	if err := mkdirAllSync(tmpDir); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(tmpDir, "blob-*")
	if err != nil {
		return false, err
	}
	tmp := f.Name()
	defer func() {
		if f != nil {
			f.Close()
		}
		if err != nil || !created {
			os.Remove(tmp)
		}
	}()
	stored, err := verifyInto(f, digest, size, enc, body)
	if err != nil {
		return false, err
	}
	if err := f.Sync(); err != nil {
		return false, err
	}
	err = f.Close()
	f = nil
	if err != nil {
		return false, err
	}

	l := s.tenantLock(tenant)
	l.RLock()
	defer l.RUnlock()
	// Two uploads of one blob may both get here (two clients, or a retry
	// racing the original). The first stores it; the second finds the row
	// and drops its copy, so the file on disk always matches the row. A row
	// a scrub marked bad is replaced, file and row, by this upload.
	unlock := s.lockDigest(tenant, digest)
	defer unlock()
	if ok, err := s.touchBlob(ctx, tenant, digest); err != nil || ok {
		return false, err
	}
	// The tenant may have been removed while the body came in: write
	// nothing into a folder that is gone.
	if ok, err := s.tenantExists(ctx, tenant); err != nil {
		return false, err
	} else if !ok {
		return false, errorf(http.StatusUnauthorized, "UNAUTHORIZED", "tenant %s was removed", tenant)
	}
	final := s.blobPath(tenant, digest)
	if err := mkdirAllSync(filepath.Dir(final)); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return false, err
	}
	if err := syncDir(filepath.Dir(final)); err != nil {
		return false, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO sync_blobs (tenant, digest, size, stored_size, seen) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (tenant, digest) DO UPDATE SET size = excluded.size, stored_size = excluded.stored_size,
			seen = excluded.seen, bad_at = NULL`,
		tenant, digest, size, stored, s.now().Unix())
	if err != nil {
		return false, err
	}
	return true, nil
}

// verifyInto writes the zstd form of body to w and checks that its content
// is size bytes hashing to digest. It returns the number of bytes written.
func verifyInto(w io.Writer, digest string, size int64, enc Encoding, body io.Reader) (int64, error) {
	br := &bodyReader{r: body}
	cw := &countWriter{w: w}
	h := sha256.New()
	var n int64
	var err error
	switch enc {
	case Zstd:
		// Keep the client's frames: tee what the decoder reads into the file.
		dec, derr := NewDecoder(io.TeeReader(br, cw))
		if derr != nil {
			return 0, derr
		}
		n, err = io.CopyN(h, dec, size+1)
		dec.Close()
		if br.err != nil {
			return 0, &BodyError{br.err}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, &Error{Status: http.StatusBadRequest, Code: "BLOB_ENCODING_INVALID",
				Message: "the body is not valid zstd for this protocol (no dictionary, window at most 8 MiB): " + err.Error()}
		}
	case Raw:
		zw, zerr := newEncoder(cw)
		if zerr != nil {
			return 0, zerr
		}
		n, err = io.CopyN(io.MultiWriter(h, zw), br, size+1)
		if br.err != nil {
			zw.Close()
			return 0, &BodyError{br.err}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			zw.Close()
			return 0, err
		}
		if err := zw.Close(); err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("unknown encoding %d", enc)
	}
	if n != size {
		more := ""
		if n > size {
			more = "more than "
		}
		return 0, errorf(http.StatusBadRequest, "SIZE_INVALID", "the content is %s%d bytes, not %d (Ferrybox-Blob-Size)", more, n, size)
	}
	if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); got != digest {
		return 0, &Error{Status: http.StatusBadRequest, Code: "DIGEST_INVALID",
			Message: "the content does not hash to the blob id", Detail: map[string]any{"actual": got}}
	}
	return cw.n, nil
}

// NewDecoder reads zstd frames as protocol.md, section 2.2 allows them:
// several frames, skippable frames skipped, no dictionary, window at most
// 8 MiB. Close it when done.
func NewDecoder(r io.Reader) (*zstd.Decoder, error) {
	return zstd.NewReader(r,
		zstd.WithDecoderMaxWindow(ZstdMaxWindow),
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
	)
}

func newEncoder(w io.Writer) (*zstd.Encoder, error) {
	return zstd.NewWriter(w,
		zstd.WithEncoderLevel(zstd.SpeedDefault),
		zstd.WithWindowSize(ZstdMaxWindow),
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderCRC(false),
	)
}

// bodyReader remembers the first error of the reader it wraps, so a fault
// in the body (a dropped connection) is not mistaken for broken zstd.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && b.err == nil {
		b.err = err
	}
	return n, err
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// Missing returns the digests tenant does not have stored and verified, in
// the order of their first appearance, without repeats; the ones it has get
// their lease renewed (protocol.md, section 7.7).
func (s *Store) Missing(ctx context.Context, tenant string, digests []string) ([]string, error) {
	if len(digests) == 0 || len(digests) > MissingMaxDigests {
		return nil, errorf(http.StatusBadRequest, "BAD_REQUEST", "send 1 to %d digests, not %d", MissingMaxDigests, len(digests))
	}
	var uniq []string
	seen := make(map[string]bool, len(digests))
	for _, d := range digests {
		if !protocol.ValidDigest(d) {
			return nil, digestInvalid(d)
		}
		if !seen[d] {
			seen[d] = true
			uniq = append(uniq, d)
		}
	}
	l := s.tenantLock(tenant)
	l.RLock()
	defer l.RUnlock()
	present := map[string]bool{}
	now := s.now().Unix()
	err := s.withTx(ctx, func(tx *dbTx) error {
		for i := 0; i < len(uniq); i += 500 {
			batch := uniq[i:min(i+500, len(uniq))]
			args := make([]any, 0, len(batch)+2)
			args = append(args, now, tenant)
			for _, d := range batch {
				args = append(args, d)
			}
			in := strings.Repeat("?,", len(batch))
			in = in[:len(in)-1]
			rows, err := tx.QueryContext(ctx, `UPDATE sync_blobs SET seen = ? WHERE tenant = ? AND bad_at IS NULL AND digest IN (`+in+`) RETURNING digest`, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var d string
				if err := rows.Scan(&d); err != nil {
					rows.Close()
					return err
				}
				present[d] = true
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	missing := []string{}
	for _, d := range uniq {
		if !present[d] {
			missing = append(missing, d)
		}
	}
	return missing, nil
}

// ErrBlobDamaged marks a read error that is the blob's own damage: its file
// is gone, its zstd frames do not decode, or its content has the wrong size
// or id. Other errors (a busy database, too many open files, a disk read
// error) say nothing about the blob and are returned without it.
var ErrBlobDamaged = errors.New("damaged")

// Blob is an open stored blob: File reads its zstd frames.
type Blob struct {
	*os.File
	// Size is the content's size; StoredSize the zstd frames' size.
	Size, StoredSize int64
}

// OpenBlob opens a stored blob of tenant. A blob that is not stored is a 404
// BLOB_UNKNOWN *Error.
func (s *Store) OpenBlob(ctx context.Context, tenant, digest string) (*Blob, error) {
	if !protocol.ValidDigest(digest) {
		return nil, digestInvalid(digest)
	}
	size, stored, ok, err := blobSize(ctx, s.db, tenant, digest)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errorf(http.StatusNotFound, "BLOB_UNKNOWN", "blob %s is not stored", digest)
	}
	f, err := os.Open(s.blobPath(tenant, digest))
	if errors.Is(err, fs.ErrNotExist) {
		s.log.Error("sync: a blob in the database has no file", "tenant", tenant, "digest", digest)
		return nil, fmt.Errorf("blob %s of %s is indexed but its file is gone: %w", digest, tenant, ErrBlobDamaged)
	}
	if err != nil {
		return nil, err
	}
	return &Blob{File: f, Size: size, StoredSize: stored}, nil
}

// ReadBlob returns a stored blob's content, checked against its size and id.
func (s *Store) ReadBlob(ctx context.Context, tenant, digest string) ([]byte, error) {
	if !protocol.ValidDigest(digest) {
		return nil, digestInvalid(digest)
	}
	return s.readBlob(ctx, tenant, digest)
}

// readBlob returns a stored blob's content, checked against its size and id.
func (s *Store) readBlob(ctx context.Context, tenant, digest string) ([]byte, error) {
	b, err := s.OpenBlob(ctx, tenant, digest)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	dec, err := NewDecoder(b)
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	var buf bytes.Buffer
	buf.Grow(int(b.Size))
	if _, err := io.CopyN(&buf, dec, b.Size+1); err != nil && !errors.Is(err, io.EOF) {
		if ioError(err) {
			return nil, fmt.Errorf("blob %s of %s: %w", digest, tenant, err)
		}
		return nil, fmt.Errorf("blob %s of %s does not decode: %w (%w)", digest, tenant, ErrBlobDamaged, err)
	}
	if int64(buf.Len()) != b.Size || protocol.Digest(buf.Bytes()) != digest {
		s.log.Error("sync: a stored blob is damaged", "tenant", tenant, "digest", digest)
		return nil, fmt.Errorf("blob %s of %s is %w on disk", digest, tenant, ErrBlobDamaged)
	}
	return buf.Bytes(), nil
}

// ioError reports whether a read error came from reading the file (the
// operating system), not from what was read.
func ioError(err error) bool {
	var pe *fs.PathError
	var errno syscall.Errno
	return errors.As(err, &pe) || errors.As(err, &errno)
}
