// Package store is the daemon's side of Sync: the blobs, manifests and
// snapshots that clients push (docs/protocol.md), the tenants and their
// tokens, and the keys that sign receipts.
//
// Files live under <workspace>/sync (protocol.md, section 12), so a snapshot
// can be restored with zstd and a short script:
//
//	sync/tenants/<tenant>/
//	  blobs/sha256/<2 hex>/<64 hex>.zst   every blob, zstd, verified on write
//	  jobs/<job>/snapshots/<tag>.json      the signed commit response
//	  jobs/<job>/latest                    the tag latest points to
//	  tmp/                                 uploads being verified
//
// The metadata database (domain "sync") indexes them: a blob, snapshot or
// tenant exists for the protocol only once its row does, and a row is
// written only after its file is durable.
package store

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/fsperm"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
)

// Lease is how long a blob is kept after it was last uploaded or reported
// present, even when no snapshot uses it (protocol.md, section 7.12).
const Lease = 7 * 24 * time.Hour

// Retention defaults for a new job (plan 6.4).
const (
	DefaultKeepDays = 30
	DefaultKeepLast = 7
)

// Options configures Open.
type Options struct {
	// Dir is the sync folder, normally <workspace>/sync.
	Dir string
	// DB is the metadata database, with the sync migrations applied.
	DB *db.DB
	// Secrets holds the receipt keys. It may be nil for a store that only
	// manages tenants (the CLI); signing then fails.
	Secrets secrets.Store
	// Log gets warnings; nil discards them.
	Log *slog.Logger
	// Now is the clock; nil means time.Now. Tests move it.
	Now func() time.Time
	// Changed, if set, hears after the store changed something a list
	// shows. It must return promptly.
	Changed func(Changed)
}

// Changed says what a change was about.
type Changed string

const (
	// ChangedTenants: a tenant was added, removed or switched, or got a
	// new token.
	ChangedTenants Changed = "tenants"
	// ChangedSnapshots: snapshots came or went, their jobs' retention
	// changed, or one was found damaged.
	ChangedSnapshots Changed = "snapshots"
)

// Store is an open sync store. It is safe for concurrent use within one
// process; the daemon's lock keeps it to one process.
type Store struct {
	dir     string
	db      *db.DB
	secrets secrets.Store
	log     *slog.Logger
	now     func() time.Time
	changed func(Changed)

	mu      sync.Mutex
	tenants map[string]*sync.RWMutex // per tenant: sweeps exclude everything else
	jobs    map[string]*sync.Mutex   // per tenant/job: commits are serialized
	blobs   map[string]*digestLock   // per tenant/digest while an upload stores it

	scrubMu  sync.Mutex // held while a scrub runs
	scrubCur sync.Mutex // guards scrub
	scrub    *ScrubReport

	keysMu sync.Mutex
	keyIDs []string // the key ids keys was loaded for, in signing order
	keys   []ed25519.PrivateKey
}

// Open opens the sync store in opts.Dir, creating the folder (0700).
func Open(opts Options) (*Store, error) {
	if opts.DB == nil || opts.Dir == "" {
		return nil, errors.New("sync store: Dir and DB are required")
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("sync store: %w", err)
	}
	if _, err := fsperm.PrivateDir(opts.Dir); err != nil {
		return nil, fmt.Errorf("sync store: %w", err)
	}
	s := &Store{
		dir: opts.Dir, db: opts.DB, secrets: opts.Secrets, log: opts.Log, now: opts.Now, changed: opts.Changed,
		tenants: map[string]*sync.RWMutex{}, jobs: map[string]*sync.Mutex{}, blobs: map[string]*digestLock{},
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.changed == nil {
		s.changed = func(Changed) {}
	}
	return s, nil
}

// Dir is the sync folder.
func (s *Store) Dir() string { return s.dir }

func (s *Store) tenantDir(tenant string) string { return filepath.Join(s.dir, "tenants", tenant) }

func (s *Store) jobDir(tenant, job string) string {
	return filepath.Join(s.tenantDir(tenant), "jobs", job)
}

func (s *Store) tenantLock(tenant string) *sync.RWMutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.tenants[tenant]
	if l == nil {
		l = &sync.RWMutex{}
		s.tenants[tenant] = l
	}
	return l
}

func (s *Store) jobLock(tenant, job string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := tenant + "/" + job
	l := s.jobs[k]
	if l == nil {
		l = &sync.Mutex{}
		s.jobs[k] = l
	}
	return l
}

// digestLock serializes the uploads of one blob; refs counts the holders and
// waiters, so the map entry goes when the last one is done.
type digestLock struct {
	mu   sync.Mutex
	refs int
}

// lockDigest locks one blob of a tenant and returns the unlock func.
func (s *Store) lockDigest(tenant, digest string) func() {
	k := tenant + "/" + digest
	s.mu.Lock()
	l := s.blobs[k]
	if l == nil {
		l = &digestLock{}
		s.blobs[k] = l
	}
	l.refs++
	s.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		s.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(s.blobs, k)
		}
		s.mu.Unlock()
	}
}

// Error is a refusal the protocol names: the API sends Status with
// {"errors":[{"code":Code,"message":Message,"detail":Detail}]}.
type Error struct {
	Status  int
	Code    string
	Message string
	Detail  any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// AsError returns err's *Error, if it has one.
func AsError(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}

var errNameInvalid = func(what, name string) *Error {
	return errorf(http.StatusBadRequest, "NAME_INVALID", "%s %q is not a valid name", what, name)
}

// writeFileAtomic writes data to dir/name through a temporary file: fsynced,
// renamed into place, and the folder fsynced, so a crash leaves the old file
// or the new one.
func writeFileAtomic(dir, name string, data []byte) error {
	if err := mkdirAllSync(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // after the rename it no longer exists
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncDir(dir)
}

// mkdirAllSync is os.MkdirAll (0700) that also fsyncs the parent of every
// folder it creates, so a file written into a new folder is still reachable
// after a power cut.
func mkdirAllSync(dir string) error {
	var made []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		made = append(made, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if len(made) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, d := range made { // deepest first; each parent once is enough
		if err := syncDir(filepath.Dir(d)); err != nil {
			return err
		}
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil && !errors.Is(err, os.ErrInvalid) {
		return err
	}
	return nil
}

// removeStaleTemps deletes files in dir whose name starts with prefix and
// that are older than age: temporary files left by a crash during a write.
func removeStaleTemps(dir, prefix string, now time.Time, age time.Duration) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > age {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func nowText(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// withTx runs fn in a write transaction.
func (s *Store) withTx(ctx context.Context, fn func(tx *dbTx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(&dbTx{tx}); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}
