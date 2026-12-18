package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// ScrubEvery is how often the daemon re-reads every stored blob (plan 6.4).
const ScrubEvery = 7 * 24 * time.Hour

// DefaultScrubRate caps how fast a scrub reads, in stored bytes per second,
// so it does not starve uploads.
const DefaultScrubRate = 64 << 20

// MaxScrubSkips is how many blobs a scrub may fail to read, for reasons
// other than their damage, before it stops.
const MaxScrubSkips = 10

// ErrScrubRunning means a scrub is already running in this process, or
// another process holds the store's maintenance lock (LockMaintenance).
var ErrScrubRunning = errors.New("a scrub is already running")

// ScrubReport is one scrub's progress or result.
type ScrubReport struct {
	ID       int64  `json:"id"`
	Started  string `json:"started"`
	Finished string `json:"finished,omitempty"` // "" while it runs, or if it was cut short
	Blobs    int64  `json:"blobs"`              // blobs read
	Bytes    int64  `json:"bytes"`              // their content bytes
	Bad      int64  `json:"bad"`                // blobs found damaged or missing
	// Error is why the scrub stopped, or which blobs it could not read
	// (left as they are, not marked bad).
	Error string `json:"error,omitempty"`
}

// ScrubOptions tune a scrub.
type ScrubOptions struct {
	// Rate caps the read rate in stored bytes per second; 0 means
	// DefaultScrubRate, a negative value no cap.
	Rate int64
	// OnStart, if set, is called once the scrub has started (its progress
	// is visible), before it reads anything.
	OnStart func()
}

// Scrub re-reads every stored blob of every tenant and checks its size and
// id. A blob that is damaged (ErrBlobDamaged: it does not decode, has the
// wrong size or id, or its file is gone) is marked bad. A blob that cannot be
// read for another reason (a busy database, too many open files, a disk read
// error) is left as it is, and the scrub stops after MaxScrubSkips of them.
// A bad blob then
// counts as not stored, so the next push that has it uploads it again
// (protocol.md, section 7.7), and BadBlobs and DamagedSnapshots report it.
// Only one scrub runs at a time; another call gets ErrScrubRunning.
func (s *Store) Scrub(ctx context.Context, opt ScrubOptions) (ScrubReport, error) {
	if !s.scrubMu.TryLock() {
		return ScrubReport{}, ErrScrubRunning
	}
	defer s.scrubMu.Unlock()
	unlock, ok, err := s.LockMaintenance()
	if err != nil {
		return ScrubReport{}, err
	}
	if !ok {
		return ScrubReport{}, ErrScrubRunning
	}
	defer unlock()
	rate := opt.Rate
	if rate == 0 {
		rate = DefaultScrubRate
	}
	rep := ScrubReport{Started: nowText(s.now())}
	res, err := s.db.ExecContext(ctx, `INSERT INTO sync_scrubs (started_at) VALUES (?)`, rep.Started)
	if err != nil {
		return rep, err
	}
	rep.ID, _ = res.LastInsertId()
	s.setScrub(&rep)
	defer s.setScrub(nil)
	s.log.Info("sync: scrub started")
	if opt.OnStart != nil {
		opt.OnStart()
	}

	err = s.scrubAll(ctx, &rep, rate)
	if err != nil {
		rep.Error = err.Error()
	} else {
		rep.Finished = nowText(s.now())
	}
	// Record the result even when ctx is cancelled (the daemon stopping).
	wctx := context.WithoutCancel(ctx)
	var fin any
	if rep.Finished != "" {
		fin = rep.Finished
	}
	if _, werr := s.db.ExecContext(wctx, `UPDATE sync_scrubs SET finished_at = ?, blobs = ?, bytes = ?, bad = ?, error = ? WHERE id = ?`,
		fin, rep.Blobs, rep.Bytes, rep.Bad, nullText(rep.Error), rep.ID); werr != nil && err == nil {
		err = werr
	}
	s.db.ExecContext(wctx, `DELETE FROM sync_scrubs WHERE id <= ?`, rep.ID-100)
	s.log.Info("sync: scrub done", "blobs", rep.Blobs, "bytes", rep.Bytes, "bad", rep.Bad, "err", err)
	return rep, err
}

func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Store) setScrub(r *ScrubReport) {
	s.scrubCur.Lock()
	defer s.scrubCur.Unlock()
	if r == nil {
		s.scrub = nil
		return
	}
	c := *r
	s.scrub = &c
}

// ScrubProgress returns the running scrub's progress, or nil.
func (s *Store) ScrubProgress() *ScrubReport {
	s.scrubCur.Lock()
	defer s.scrubCur.Unlock()
	if s.scrub == nil {
		return nil
	}
	c := *s.scrub
	return &c
}

func (s *Store) scrubAll(ctx context.Context, rep *ScrubReport, rate int64) error {
	tenants, err := s.tenantNames(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	var stored int64
	var skipped int
	for _, tenant := range tenants {
		after := ""
		for {
			type blob struct {
				digest       string
				size, stored int64
			}
			rows, err := s.db.QueryContext(ctx, `SELECT digest, size, stored_size FROM sync_blobs
				WHERE tenant = ? AND bad_at IS NULL AND digest > ? ORDER BY digest LIMIT 1000`, tenant, after)
			if err != nil {
				return err
			}
			var page []blob
			for rows.Next() {
				var b blob
				if err := rows.Scan(&b.digest, &b.size, &b.stored); err != nil {
					rows.Close()
					return err
				}
				page = append(page, b)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if len(page) == 0 {
				break
			}
			for _, b := range page {
				if err := ctx.Err(); err != nil {
					return err
				}
				bad, err := s.scrubBlob(ctx, tenant, b.digest)
				if err != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil && !bad {
					// Not the blob's damage: leave it, and stop when it keeps
					// happening (a failing disk, a database that stays busy).
					skipped++
					s.log.Warn("sync: scrub could not read a blob; left as it is", "tenant", tenant, "digest", b.digest, "err", err)
					if skipped >= MaxScrubSkips {
						return fmt.Errorf("stopped: %d blobs could not be read (left as they are); the last: %w", skipped, err)
					}
					rep.Error = fmt.Sprintf("%d blobs could not be read (left as they are); the last: %v", skipped, err)
					s.setScrub(rep)
					continue
				}
				if err != nil {
					return err
				}
				rep.Blobs++
				rep.Bytes += b.size
				if bad {
					rep.Bad++
				}
				stored += b.stored
				s.setScrub(rep)
				if rate > 0 {
					if ahead := time.Duration(float64(stored)/float64(rate)*float64(time.Second)) - time.Since(start); ahead > 0 {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(ahead):
						}
					}
				}
			}
			after = page[len(page)-1].digest
		}
	}
	return nil
}

// scrubBlob checks one blob and marks it bad if it is damaged. The tenant's
// shared lock keeps a sweep from deleting it meanwhile, and its digest lock
// keeps an upload from replacing it between the read and the mark.
func (s *Store) scrubBlob(ctx context.Context, tenant, digest string) (bad bool, err error) {
	l := s.tenantLock(tenant)
	l.RLock()
	defer l.RUnlock()
	unlock := s.lockDigest(tenant, digest)
	defer unlock()
	_, rerr := s.readBlob(ctx, tenant, digest)
	if rerr == nil {
		return false, nil
	}
	if e, ok := AsError(rerr); ok && e.Code == "BLOB_UNKNOWN" {
		return false, nil // swept, or replaced and marked, since the page was read
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if !errors.Is(rerr, ErrBlobDamaged) {
		return false, rerr
	}
	s.log.Error("sync: scrub found a damaged blob", "tenant", tenant, "digest", digest, "err", rerr)
	_, err = s.db.ExecContext(ctx, `UPDATE sync_blobs SET bad_at = ? WHERE tenant = ? AND digest = ? AND bad_at IS NULL`,
		s.now().Unix(), tenant, digest)
	return true, err
}

func (s *Store) tenantNames(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sync_tenants ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// LastScrub returns the newest scrub's report, or nil if none ran yet.
func (s *Store) LastScrub(ctx context.Context) (*ScrubReport, error) {
	var r ScrubReport
	var fin, msg sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, started_at, finished_at, blobs, bytes, bad, error FROM sync_scrubs
		ORDER BY id DESC LIMIT 1`).Scan(&r.ID, &r.Started, &fin, &r.Blobs, &r.Bytes, &r.Bad, &msg)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Finished, r.Error = fin.String, msg.String
	return &r, nil
}

// ScrubDue reports whether a scrub should run now: none ever started, or
// the last one started ScrubEvery ago.
func (s *Store) ScrubDue(ctx context.Context) (bool, error) {
	last, err := s.LastScrub(ctx)
	if err != nil || last == nil {
		return last == nil, err
	}
	t, err := time.Parse(time.RFC3339, last.Started)
	if err != nil {
		return true, nil
	}
	return s.now().Sub(t) >= ScrubEvery, nil
}

// BadBlob is a blob a scrub found damaged.
type BadBlob struct {
	Tenant string `json:"tenant"`
	Digest string `json:"digest"`
	Since  string `json:"since"`
}

// BadBlobs lists the blobs marked bad, by tenant.
func (s *Store) BadBlobs(ctx context.Context) ([]BadBlob, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, digest, bad_at FROM sync_blobs WHERE bad_at IS NOT NULL ORDER BY tenant, digest`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BadBlob
	for rows.Next() {
		var b BadBlob
		var at int64
		if err := rows.Scan(&b.Tenant, &b.Digest, &at); err != nil {
			return nil, err
		}
		b.Since = nowText(time.Unix(at, 0))
		out = append(out, b)
	}
	return out, rows.Err()
}

// DamagedSnapshot is a snapshot that uses a bad blob, or whose manifest is
// bad or unreadable.
type DamagedSnapshot struct {
	Tenant string `json:"tenant"`
	Job    string `json:"job"`
	Tag    string `json:"tag"`
	// Bad counts the bad blobs it uses (the manifest included).
	Bad int `json:"bad"`
}

// DamagedSnapshots lists the snapshots that a restore would fail on, given
// the blobs marked bad. Only tenants with bad blobs are read.
func (s *Store) DamagedSnapshots(ctx context.Context) ([]DamagedSnapshot, error) {
	bad, err := s.BadBlobs(ctx)
	if err != nil {
		return nil, err
	}
	byTenant := map[string]map[string]bool{}
	for _, b := range bad {
		if byTenant[b.Tenant] == nil {
			byTenant[b.Tenant] = map[string]bool{}
		}
		byTenant[b.Tenant][b.Digest] = true
	}
	var out []DamagedSnapshot
	tenants := make([]string, 0, len(byTenant))
	for t := range byTenant {
		tenants = append(tenants, t)
	}
	slices.Sort(tenants)
	for _, tenant := range tenants {
		marks := byTenant[tenant]
		rows, err := s.db.QueryContext(ctx, `SELECT job, tag, manifest FROM sync_snapshots WHERE tenant = ? ORDER BY job, committed_ns DESC, tag DESC`, tenant)
		if err != nil {
			return nil, err
		}
		type snap struct{ job, tag, manifest string }
		var snaps []snap
		for rows.Next() {
			var sn snap
			if err := rows.Scan(&sn.job, &sn.tag, &sn.manifest); err != nil {
				rows.Close()
				return nil, err
			}
			snaps = append(snaps, sn)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		for _, sn := range snaps {
			n := 0
			if marks[sn.manifest] {
				n = 1
			} else if b, err := s.readBlob(ctx, tenant, sn.manifest); err != nil {
				n = 1
			} else if m, err := protocol.ParseManifest(b); err != nil {
				n = 1
			} else {
				_, _, blobs := m.Stats()
				for _, d := range blobs {
					if marks[d] {
						n++
					}
				}
			}
			if n > 0 {
				out = append(out, DamagedSnapshot{Tenant: tenant, Job: sn.job, Tag: sn.tag, Bad: n})
			}
		}
	}
	return out, nil
}

// JobInfo is one job with its retention and newest snapshot.
type JobInfo struct {
	Tenant    string `json:"tenant"`
	Name      string `json:"name"`
	Created   string `json:"created"`
	KeepDays  int    `json:"keepDays"`
	KeepLast  int    `json:"keepLast"`
	Snapshots int    `json:"snapshots"`
	Newest    string `json:"newest,omitempty"` // tag
	NewestAt  string `json:"newestAt,omitempty"`
}

// Jobs lists the jobs of tenant, or of every tenant when tenant is "".
func (s *Store) Jobs(ctx context.Context, tenant string) ([]JobInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT j.tenant, j.name, j.created_at, j.keep_days, j.keep_last,
			(SELECT COUNT(*) FROM sync_snapshots s WHERE s.tenant = j.tenant AND s.job = j.name),
			COALESCE((SELECT s.tag FROM sync_snapshots s WHERE s.tenant = j.tenant AND s.job = j.name
				ORDER BY committed_ns DESC, tag DESC LIMIT 1), ''),
			COALESCE((SELECT s.committed FROM sync_snapshots s WHERE s.tenant = j.tenant AND s.job = j.name
				ORDER BY committed_ns DESC, tag DESC LIMIT 1), '')
		FROM sync_jobs j WHERE ? = '' OR j.tenant = ? ORDER BY j.tenant, j.name`, tenant, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobInfo
	for rows.Next() {
		var j JobInfo
		if err := rows.Scan(&j.Tenant, &j.Name, &j.Created, &j.KeepDays, &j.KeepLast, &j.Snapshots, &j.Newest, &j.NewestAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// SnapshotRow is one snapshot with its counts.
type SnapshotRow struct {
	Tag       string `json:"tag"`
	Manifest  string `json:"manifest"`
	Committed string `json:"committed"`
	Files     int64  `json:"files"`
	Bytes     int64  `json:"bytes"`
	Blobs     int64  `json:"blobs"`
}

// JobSnapshots lists every snapshot of a job, newest first.
func (s *Store) JobSnapshots(ctx context.Context, tenant, job string) ([]SnapshotRow, error) {
	if err := s.jobExists(ctx, tenant, job); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tag, manifest, committed, files, bytes, blobs FROM sync_snapshots
		WHERE tenant = ? AND job = ? ORDER BY committed_ns DESC, tag DESC`, tenant, job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SnapshotRow
	for rows.Next() {
		var r SnapshotRow
		if err := rows.Scan(&r.Tag, &r.Manifest, &r.Committed, &r.Files, &r.Bytes, &r.Blobs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
