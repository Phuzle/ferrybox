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

// orphanPrefix starts the name of a folder AddTenant moved aside: files
// with no row that no removal left. Nothing deletes these.
const orphanPrefix = ".orphan-"

// removingMarker is a file in a tenant's folder that says its removal has
// begun. Only with it is a folder without a row deleted: without it, the
// row may be missing because the database was lost or is an older copy,
// and the folder is then the only thing left of the backups.
const removingMarker = ".removing"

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

// dropTenant marks the tenant's folder as being removed, deletes its rows,
// then moves the folder out of the way and returns where it is now ("" when
// it has none). A sweep finishes it after a crash at any point once the
// rows are gone; before that, the tenant stays.
func (s *Store) dropTenant(ctx context.Context, name, created string) (string, error) {
	if !protocol.ValidName(name) {
		return "", fmt.Errorf("%s: %w", name, ErrTenantUnknown)
	}
	tl := s.tenantLock(name)
	tl.Lock()
	defer tl.Unlock()
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM sync_tenants WHERE name = ? AND created_at = ?`, name, created).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%s: %w", name, ErrTenantUnknown)
	} else if err != nil {
		return "", err
	}
	if err := s.mark(name); err != nil {
		return "", fmt.Errorf("could not begin to remove %s: %w", name, err)
	}
	err = s.durableTx(ctx, func(tx *sql.Tx) error {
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
		if err := s.unmark(name); err != nil {
			s.log.Warn("sync: could not take back the mark of a removal that failed", "tenant", name, "err", err)
		}
		return "", err
	}
	gone, err := s.moveAway(name, removedPrefix)
	if err != nil {
		// The next sweep, or a new tenant with this name, tries again.
		s.log.Warn("sync: could not move a removed tenant's files away", "tenant", name, "err", err)
	}
	return gone, nil
}

// mark writes the tenant's removingMarker, on disk when it returns. A
// tenant without a folder needs none. Called with the tenant's lock held,
// as are unmark, marked and moveAway.
func (s *Store) mark(name string) error {
	dir := s.tenantDir(name)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return writeFileAtomic(dir, removingMarker, []byte("ferrybox is deleting this folder\n"))
}

func (s *Store) unmark(name string) error {
	dir := s.tenantDir(name)
	if err := os.Remove(filepath.Join(dir, removingMarker)); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return syncDir(dir)
}

func (s *Store) marked(name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(s.tenantDir(name), removingMarker))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// moveAway moves the tenant's folder into a new one next to it whose name
// starts with prefix, and returns that one, "" when the tenant has no
// folder. The move is on disk when it returns, so a tenant made after it
// never finds the old files.
func (s *Store) moveAway(name, prefix string) (string, error) {
	dir := s.tenantDir(name)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	to, err := os.MkdirTemp(filepath.Dir(dir), prefix+name+"-")
	if err != nil {
		return "", err
	}
	if err := os.Rename(dir, filepath.Join(to, name)); err != nil {
		os.Remove(to)
		return "", err
	}
	if err := syncDir(to); err != nil {
		return "", err
	}
	return to, syncDir(filepath.Dir(dir))
}

// clearTenantDir makes room for a new tenant called name when a folder
// without a row has that name. What a removal left is moved away and
// returned, to delete; anything else is kept, moved aside.
func (s *Store) clearTenantDir(ctx context.Context, name string) (gone string, err error) {
	tl := s.tenantLock(name)
	tl.Lock()
	defer tl.Unlock()
	if ok, err := s.tenantExists(ctx, name); ok || err != nil {
		return "", err
	}
	marked, err := s.marked(name)
	if err == nil && marked {
		gone, err = s.moveAway(name, removedPrefix)
	} else if err == nil {
		var kept string
		kept, err = s.moveAway(name, orphanPrefix)
		if kept != "" {
			s.log.Warn("sync: a new tenant's name had files of a tenant the database does not know: moved aside, not deleted",
				"tenant", name, "path", kept)
		}
	}
	if err != nil {
		return "", fmt.Errorf("files of an earlier tenant called %s are in the way: %w", name, err)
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
// moved away, and marked ones that have no row.
func (s *Store) finishRemovals(ctx context.Context) {
	dir := filepath.Join(s.dir, "tenants")
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		switch {
		case !e.IsDir():
		case strings.HasPrefix(e.Name(), removedPrefix):
			s.deleteRemoved(filepath.Join(dir, e.Name()))
		case protocol.ValidName(e.Name()):
			gone, err := s.finishRemoval(ctx, e.Name())
			if err != nil {
				s.log.Warn("sync: could not check a tenant's folder", "tenant", e.Name(), "err", err)
			}
			if gone != "" {
				s.deleteRemoved(gone)
			}
		}
	}
}

// finishRemoval looks at one tenant folder: marked and without a row, it is
// moved away and returned, to delete. A mark next to a row is of a removal
// that did not happen, and goes. A folder with neither stays.
func (s *Store) finishRemoval(ctx context.Context, name string) (gone string, err error) {
	tl := s.tenantLock(name)
	tl.Lock()
	defer tl.Unlock()
	exists, err := s.tenantExists(ctx, name)
	if err != nil {
		return "", err
	}
	marked, err := s.marked(name)
	switch {
	case err != nil:
		return "", err
	case exists:
		return "", s.unmark(name)
	case marked:
		return s.moveAway(name, removedPrefix)
	}
	if _, err := os.Lstat(s.tenantDir(name)); err == nil {
		s.log.Warn("sync: a folder of backups belongs to no tenant in the database: kept", "tenant", name, "path", s.tenantDir(name))
	}
	return "", nil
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
