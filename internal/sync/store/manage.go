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
		s.deleteRemoved(gone)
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
	gone, err := s.moveAway(name)
	if err != nil {
		// The next sweep, or a new tenant with this name, tries again.
		s.log.Warn("sync: could not move a removed tenant's files away", "tenant", name, "err", err)
	}
	return gone, nil
}

// moveAway renames the tenant's folder out of the way and returns where it
// is now, "" when it has none. The tenant has no row, and its lock is held.
func (s *Store) moveAway(name string) (string, error) {
	dir := s.tenantDir(name)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	gone, err := os.MkdirTemp(filepath.Dir(dir), removedPrefix+name+"-")
	if err != nil {
		return "", err
	}
	if err := os.Rename(dir, filepath.Join(gone, name)); err != nil {
		os.Remove(gone)
		return "", err
	}
	return gone, nil
}

// clearTenantDir moves away a folder called name that belongs to no tenant:
// a crash, or a rename that failed, left it when its tenant was removed.
func (s *Store) clearTenantDir(ctx context.Context, name string) (gone string, err error) {
	tl := s.tenantLock(name)
	tl.Lock()
	defer tl.Unlock()
	if ok, err := s.tenantExists(ctx, name); ok || err != nil {
		return "", err
	}
	if gone, err = s.moveAway(name); err != nil {
		return "", fmt.Errorf("the files of a removed tenant called %s are in the way: %w", name, err)
	}
	if gone != "" {
		s.log.Info("sync: found the files of a removed tenant", "tenant", name)
	}
	return gone, nil
}

// deleteRemoved deletes what moveAway moved.
func (s *Store) deleteRemoved(gone string) {
	if err := os.RemoveAll(gone); err != nil {
		// The next sweep tries again.
		s.log.Warn("sync: could not delete all of a removed tenant's files", "path", gone, "err", err)
	}
}

// finishRemovals deletes what is left of removed tenants: folders already
// moved away, and folders named like a tenant that have no row.
func (s *Store) finishRemovals(ctx context.Context) {
	dir := filepath.Join(s.dir, "tenants")
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		switch {
		case !e.IsDir():
		case strings.HasPrefix(e.Name(), removedPrefix):
			s.deleteRemoved(filepath.Join(dir, e.Name()))
		case protocol.ValidName(e.Name()):
			gone, err := s.clearTenantDir(ctx, e.Name())
			if err != nil {
				s.log.Warn("sync: could not clear a removed tenant's files", "tenant", e.Name(), "err", err)
			}
			if gone != "" {
				s.deleteRemoved(gone)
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
