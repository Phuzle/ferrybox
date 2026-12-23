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
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// tmpMaxAge is how old a file in a tenant's tmp folder must be before a
// sweep deletes it: an upload left by a crash.
const tmpMaxAge = 24 * time.Hour

// maxKeepDays is as far back as keep_days reaches: more would overflow the
// time arithmetic, and drop everything.
const maxKeepDays = 36500

// SetRetention sets how long a job keeps its snapshots: every snapshot newer
// than keepDays days, and at least the keepLast newest (plan 6.4). The newest
// snapshot is always kept.
func (s *Store) SetRetention(ctx context.Context, tenant, job string, keepDays, keepLast int) error {
	if keepDays < 0 || keepLast < 1 {
		return errors.New("keep_days must be 0 or more and keep_last 1 or more")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sync_jobs SET keep_days = ?, keep_last = ? WHERE tenant = ? AND name = ?`,
		keepDays, keepLast, tenant, job)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errorf(http.StatusNotFound, "JOB_UNKNOWN", "tenant %s has no job %s", tenant, job)
	}
	s.changed(ChangedSnapshots)
	return nil
}

// AddJob makes a job that has no snapshot yet, so that its retention is set
// before the first one. If there is one already, only its retention changes.
func (s *Store) AddJob(ctx context.Context, tenant, job string, keepDays, keepLast int) error {
	if !protocol.ValidName(job) {
		return errorf(http.StatusBadRequest, "NAME_INVALID", "%q is not a valid job name", job)
	}
	if keepDays < 0 || keepLast < 1 {
		return errors.New("keep_days must be 0 or more and keep_last 1 or more")
	}
	if _, err := s.Tenant(ctx, tenant); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sync_jobs (tenant, name, created_at, keep_days, keep_last) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (tenant, name) DO UPDATE SET keep_days = excluded.keep_days, keep_last = excluded.keep_last`,
		tenant, job, nowText(s.now()), keepDays, keepLast); err != nil {
		return err
	}
	s.changed(ChangedSnapshots)
	return nil
}

// Prune deletes the snapshots retention no longer keeps, and returns how many
// it deleted. Blobs are left to Sweep.
func (s *Store) Prune(ctx context.Context) (int, error) {
	type job struct {
		tenant, name       string
		keepDays, keepLast int
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, name, keep_days, keep_last FROM sync_jobs ORDER BY tenant, name`)
	if err != nil {
		return 0, err
	}
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.tenant, &j.name, &j.keepDays, &j.keepLast); err != nil {
			rows.Close()
			return 0, err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	deleted := 0
	defer func() {
		if deleted > 0 {
			s.changed(ChangedSnapshots)
		}
	}()
	for _, j := range jobs {
		n, err := s.pruneJob(ctx, j.tenant, j.name, j.keepDays, j.keepLast)
		deleted += n
		if err != nil {
			return deleted, fmt.Errorf("prune %s/%s: %w", j.tenant, j.name, err)
		}
	}
	return deleted, nil
}

func (s *Store) pruneJob(ctx context.Context, tenant, job string, keepDays, keepLast int) (int, error) {
	jl := s.jobLock(tenant, job)
	jl.Lock()
	defer jl.Unlock()
	tl := s.tenantLock(tenant)
	tl.Lock()
	defer tl.Unlock()

	all, err := s.snapshotTimes(ctx, tenant, job)
	if err != nil {
		return 0, err
	}
	kept := s.keeps(keepDays, keepLast)
	n := 0
	for i, sn := range all {
		if kept(i, sn) {
			continue
		}
		tag := sn.Tag
		if _, err := s.db.ExecContext(ctx, `DELETE FROM sync_snapshots WHERE tenant = ? AND job = ? AND tag = ?`,
			tenant, job, tag); err != nil {
			return n, err
		}
		n++
		s.removeSnapshotFile(tenant, job, tag)
		s.log.Info("sync: snapshot pruned", "tenant", tenant, "job", job, "tag", tag)
	}
	return n, nil
}

// SnapshotTime is a snapshot's tag and when it was committed.
type SnapshotTime struct {
	Tag       string `json:"tag"`
	Committed string `json:"committed"`
	ns        int64
}

// snapshotTimes lists a job's snapshots, newest first.
func (s *Store) snapshotTimes(ctx context.Context, tenant, job string) ([]SnapshotTime, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tag, committed, committed_ns FROM sync_snapshots WHERE tenant = ? AND job = ?
		ORDER BY committed_ns DESC, tag DESC`, tenant, job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SnapshotTime
	for rows.Next() {
		var t SnapshotTime
		if err := rows.Scan(&t.Tag, &t.Committed, &t.ns); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// keeps is the retention rule now: whether a job keeps sn, the i-th newest
// (from 0) of its snapshots. The newest is kept whatever keepLast says.
func (s *Store) keeps(keepDays, keepLast int) func(i int, sn SnapshotTime) bool {
	cutoff := s.now().Add(-time.Duration(min(keepDays, maxKeepDays)) * 24 * time.Hour).UnixNano()
	return func(i int, sn SnapshotTime) bool { return i < max(keepLast, 1) || sn.ns >= cutoff }
}

// Drops is what a retention change makes the next Prune delete.
type Drops struct {
	Count  int           `json:"count"`
	Oldest *SnapshotTime `json:"oldest,omitempty"`
	Newest *SnapshotTime `json:"newest,omitempty"`
}

// RetentionDrops says which snapshots the job's current retention keeps and
// keepDays and keepLast would not.
func (s *Store) RetentionDrops(ctx context.Context, tenant, job string, keepDays, keepLast int) (Drops, error) {
	var d Drops
	var days, last int
	err := s.db.QueryRowContext(ctx, `SELECT keep_days, keep_last FROM sync_jobs WHERE tenant = ? AND name = ?`,
		tenant, job).Scan(&days, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return d, errorf(http.StatusNotFound, "JOB_UNKNOWN", "tenant %s has no job %s", tenant, job)
	} else if err != nil {
		return d, err
	}
	all, err := s.snapshotTimes(ctx, tenant, job)
	if err != nil {
		return d, err
	}
	before, after := s.keeps(days, last), s.keeps(keepDays, keepLast)
	for i, sn := range all {
		if !before(i, sn) || after(i, sn) {
			continue
		}
		if d.Count == 0 {
			d.Newest = &sn
		}
		d.Oldest = &sn
		d.Count++
	}
	return d, nil
}

// removeSnapshotFile deletes the file of a snapshot whose row is gone.
func (s *Store) removeSnapshotFile(tenant, job, tag string) {
	p := filepath.Join(s.jobDir(tenant, job), "snapshots", tag+".json")
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Warn("sync: could not delete a removed snapshot's file", "path", p, "err", err)
	}
}

// SweepStats says what a sweep deleted.
type SweepStats struct {
	Blobs int   `json:"blobs"`
	Bytes int64 `json:"bytes"`
	// Skipped lists tenants not swept because a manifest could not be read.
	Skipped []string `json:"skipped,omitempty"`
}

// Sweep deletes blobs that no snapshot uses and whose lease (Lease) has run
// out. A tenant with a manifest that cannot be read is skipped whole, so a
// damaged manifest never costs the blobs it names.
func (s *Store) Sweep(ctx context.Context) (SweepStats, error) {
	var st SweepStats
	s.finishRemovals(ctx)
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sync_tenants ORDER BY name`)
	if err != nil {
		return st, err
	}
	var tenants []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return st, err
		}
		tenants = append(tenants, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	for _, t := range tenants {
		if err := s.sweepTenant(ctx, t, &st); err != nil {
			return st, fmt.Errorf("sweep %s: %w", t, err)
		}
	}
	return st, nil
}

func (s *Store) sweepTenant(ctx context.Context, tenant string, st *SweepStats) error {
	now := s.now()
	s.removeTenantTemps(tenant, now)

	// Read the manifests under the shared lock, so uploads and commits go
	// on meanwhile; then take the lock alone to delete. A commit in between
	// changes the snapshot generation, and the tenant waits for the next
	// sweep.
	tl := s.tenantLock(tenant)
	tl.RLock()
	gen, err := s.snapshotGeneration(ctx, tenant)
	var used map[string]bool
	if err == nil {
		used, err = s.referenced(ctx, tenant)
		if err != nil {
			tl.RUnlock()
			s.log.Error("sync: sweep skipped a tenant: a manifest cannot be read", "tenant", tenant, "err", err)
			st.Skipped = append(st.Skipped, tenant)
			return nil
		}
	}
	tl.RUnlock()
	if err != nil {
		return err
	}

	tl.Lock()
	defer tl.Unlock()
	if now2, err := s.snapshotGeneration(ctx, tenant); err != nil {
		return err
	} else if now2 != gen {
		s.log.Info("sync: sweep of a tenant postponed: a snapshot was committed during it", "tenant", tenant)
		return nil
	}
	type cand struct {
		digest string
		stored int64
	}
	rows, err := s.db.QueryContext(ctx, `SELECT digest, stored_size FROM sync_blobs WHERE tenant = ? AND seen < ?`,
		tenant, now.Add(-Lease).Unix())
	if err != nil {
		return err
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.digest, &c.stored); err != nil {
			rows.Close()
			return err
		}
		if !used[c.digest] {
			cands = append(cands, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range cands {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM sync_blobs WHERE tenant = ? AND digest = ?`, tenant, c.digest); err != nil {
			return err
		}
		if err := os.Remove(s.blobPath(tenant, c.digest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("sync: could not delete a swept blob's file", "tenant", tenant, "digest", c.digest, "err", err)
		}
		st.Blobs++
		st.Bytes += c.stored
	}
	return nil
}

// snapshotGeneration changes whenever a snapshot of tenant is committed or
// deleted.
func (s *Store) snapshotGeneration(ctx context.Context, tenant string) (string, error) {
	var n, last int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(committed_ns), 0) FROM sync_snapshots WHERE tenant = ?`,
		tenant).Scan(&n, &last)
	return fmt.Sprintf("%d/%d", n, last), err
}

// removeTenantTemps deletes what crashed writes left: uploads in tmp/ and
// .tmp-* files next to snapshot and latest files.
func (s *Store) removeTenantTemps(tenant string, now time.Time) {
	removeStaleTemps(s.tmpDir(tenant), "", now, tmpMaxAge)
	jobs, _ := os.ReadDir(filepath.Join(s.tenantDir(tenant), "jobs"))
	for _, j := range jobs {
		if j.IsDir() {
			removeStaleTemps(s.jobDir(tenant, j.Name()), ".tmp-", now, tmpMaxAge)
			removeStaleTemps(filepath.Join(s.jobDir(tenant, j.Name()), "snapshots"), ".tmp-", now, tmpMaxAge)
		}
	}
}

// referenced returns every blob the tenant's snapshots use, manifests
// included. Called with the tenant's lock held (shared is enough).
func (s *Store) referenced(ctx context.Context, tenant string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT manifest FROM sync_snapshots WHERE tenant = ?`, tenant)
	if err != nil {
		return nil, err
	}
	var manifests []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			rows.Close()
			return nil, err
		}
		manifests = append(manifests, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, d := range manifests {
		used[d] = true
		data, err := s.readBlob(ctx, tenant, d)
		if err != nil {
			return nil, err
		}
		m, err := protocol.ParseManifest(data)
		if err != nil {
			return nil, fmt.Errorf("manifest %s: %w", d, err)
		}
		for _, e := range m.Entries {
			for _, b := range e.Blobs {
				used[b.Digest] = true
			}
		}
	}
	return used, nil
}
