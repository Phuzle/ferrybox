package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// removedPrefix starts the name a removed tenant's folder has while it is
// deleted. No tenant name starts with a dot.
const removedPrefix = ".removed-"

func (s *Store) tenantExists(ctx context.Context, tenant string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM sync_tenants WHERE name = ?`, tenant).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// FindSnapshot returns one snapshot's row, without reading its manifest.
// The tag latest is the job's newest snapshot. An unknown tenant is
// ErrTenantUnknown, an unknown job or snapshot a 404 *Error.
func (s *Store) FindSnapshot(ctx context.Context, tenant, job, tag string) (SnapshotRow, error) {
	var r SnapshotRow
	if ok, err := s.tenantExists(ctx, tenant); err != nil {
		return r, err
	} else if !ok {
		return r, fmt.Errorf("%s: %w", tenant, ErrTenantUnknown)
	}
	if err := checkJob(job); err != nil {
		return r, err
	}
	if tag != "latest" && !protocol.ValidTag(tag) {
		return r, errNameInvalid("tag", tag)
	}
	if err := s.jobExists(ctx, tenant, job); err != nil {
		return r, err
	}
	q := `SELECT tag, manifest, committed, files, bytes, blobs FROM sync_snapshots WHERE tenant = ? AND job = ?`
	args := []any{tenant, job}
	if tag == "latest" {
		q += ` ORDER BY committed_ns DESC, tag DESC LIMIT 1`
	} else {
		q += ` AND tag = ?`
		args = append(args, tag)
	}
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&r.Tag, &r.Manifest, &r.Committed, &r.Files, &r.Bytes, &r.Blobs)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errorf(http.StatusNotFound, "SNAPSHOT_UNKNOWN", "job %s has no snapshot %s", job, tag)
	}
	return r, err
}

// RemoveSnapshot deletes the snapshot tag if it still holds manifest, the
// newest one too: latest then points to the one before. Blobs nothing else
// uses go at a later Sweep.
func (s *Store) RemoveSnapshot(ctx context.Context, tenant, job, tag, manifest string) error {
	if err := checkJob(job); err != nil {
		return err
	}
	if err := checkTag(tag); err != nil {
		return err
	}
	jl := s.jobLock(tenant, job)
	jl.Lock()
	defer jl.Unlock()
	tl := s.tenantLock(tenant)
	tl.Lock()
	defer tl.Unlock()

	res, err := s.db.ExecContext(ctx, `DELETE FROM sync_snapshots WHERE tenant = ? AND job = ? AND tag = ? AND manifest = ?`,
		tenant, job, tag, manifest)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errorf(http.StatusNotFound, "SNAPSHOT_UNKNOWN", "job %s has no snapshot %s", job, tag)
	}
	// The row is gone, so the snapshot is; the files follow even if the
	// request ends now.
	ctx = context.WithoutCancel(ctx)
	s.removeSnapshotFile(tenant, job, tag)
	s.writeLatest(ctx, tenant, job)
	s.log.Info("sync: snapshot removed", "tenant", tenant, "job", job, "tag", tag)
	s.changed(ChangedSnapshots)
	return nil
}

// writeLatest makes the job's latest file name its newest snapshot, or
// deletes it when there is none. Called with the job's lock held.
func (s *Store) writeLatest(ctx context.Context, tenant, job string) {
	var tag string
	err := s.db.QueryRowContext(ctx, `SELECT tag FROM sync_snapshots WHERE tenant = ? AND job = ?
		ORDER BY committed_ns DESC, tag DESC LIMIT 1`, tenant, job).Scan(&tag)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err = os.Remove(filepath.Join(s.jobDir(tenant, job), "latest")); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	case err == nil:
		err = writeFileAtomic(s.jobDir(tenant, job), "latest", []byte(tag+"\n"))
	}
	if err != nil {
		s.log.Warn("sync: could not update the latest file", "tenant", tenant, "job", job, "err", err)
	}
}

// RemoveTenant deletes a tenant with its token, jobs, snapshots and blobs.
// created is Tenant.Created: a tenant made since with the same name is
// ErrTenantUnknown.
func (s *Store) RemoveTenant(ctx context.Context, name, created string) error {
	gone, err := s.dropTenant(ctx, name, created)
	if err != nil {
		return err
	}
	s.log.Info("sync: tenant removed", "tenant", name)
	s.changed(ChangedTenants)
	if gone != "" {
		if err := os.RemoveAll(gone); err != nil {
			// The next sweep tries again.
			s.log.Warn("sync: could not delete all of a removed tenant's files", "path", gone, "err", err)
		}
	}
	return nil
}

// dropTenant deletes the tenant's rows, then moves its folder out of the
// way and returns where it is now ("" when it has none).
func (s *Store) dropTenant(ctx context.Context, name, created string) (string, error) {
	if !protocol.ValidName(name) {
		return "", fmt.Errorf("%s: %w", name, ErrTenantUnknown)
	}
	tl := s.tenantLock(name)
	tl.Lock()
	defer tl.Unlock()
	err := s.durableTx(ctx, func(tx *sql.Tx) error {
		// Jobs, snapshots and blobs go with it (ON DELETE CASCADE).
		res, err := tx.ExecContext(ctx, `DELETE FROM sync_tenants WHERE name = ? AND created_at = ?`, name, created)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%s: %w", name, ErrTenantUnknown)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	dir := s.tenantDir(name)
	gone, err := os.MkdirTemp(filepath.Dir(dir), removedPrefix+name+"-")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil // no tenant ever pushed anything
	}
	if err == nil {
		err = os.Rename(dir, filepath.Join(gone, name))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("sync: could not move a removed tenant's files away", "tenant", name, "err", err)
	}
	return gone, nil
}

// finishRemovals deletes the folders of removed tenants that a crash left.
func (s *Store) finishRemovals() {
	dir := filepath.Join(s.dir, "tenants")
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), removedPrefix) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				s.log.Warn("sync: could not delete a removed tenant's files", "path", e.Name(), "err", err)
			}
		}
	}
}

// RecheckBlob reads one blob again and marks it bad if it is damaged, as a
// scrub does.
func (s *Store) RecheckBlob(ctx context.Context, tenant, digest string) (bad bool, err error) {
	bad, err = s.scrubBlob(ctx, tenant, digest)
	if bad {
		s.changed(ChangedSnapshots)
	}
	return bad, err
}
