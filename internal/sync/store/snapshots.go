package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// ListMaxResults caps one page of ListSnapshots (protocol.md, section 7.5).
const ListMaxResults = 1000

// missingMaxReported caps detail.missing of a BLOB_UNKNOWN commit refusal.
const missingMaxReported = 10_000

// foldTag is the form two tags of one job must not share: tags that differ
// only in case would be one file on a case-insensitive disk (section 6).
func foldTag(tag string) string { return strings.ToLower(tag) }

func checkJob(job string) error {
	if !protocol.ValidName(job) {
		return errNameInvalid("job", job)
	}
	return nil
}

func checkTag(tag string) error {
	if tag == "latest" {
		return errorf(http.StatusBadRequest, "TAG_RESERVED", "the tag latest is moved by the daemon; commit a time tag")
	}
	if !protocol.ValidTag(tag) {
		return errNameInvalid("tag", tag)
	}
	return nil
}

// Commit commits a snapshot as protocol.md, section 7.10 describes: the
// manifest blob and every blob it names must be stored, then the snapshot
// is written durably, latest moves to it, and the signed receipt is
// returned. created is false when the tag already held the same manifest:
// then body is the stored receipt, signed now.
func (s *Store) Commit(ctx context.Context, tenant, job, tag, manifest string, size int64) (body []byte, created bool, err error) {
	if err := checkJob(job); err != nil {
		return nil, false, err
	}
	if err := checkTag(tag); err != nil {
		return nil, false, err
	}
	if !protocol.ValidDigest(manifest) {
		return nil, false, digestInvalid(manifest)
	}

	jl := s.jobLock(tenant, job)
	jl.Lock()
	defer jl.Unlock()
	tl := s.tenantLock(tenant)
	tl.RLock()
	defer tl.RUnlock()

	// 2. An existing tag: the same manifest is a retry, anything else a clash.
	var oldTag, oldManifest, oldReceipt string
	err = s.db.QueryRowContext(ctx, `SELECT tag, manifest, receipt FROM sync_snapshots WHERE tenant = ? AND job = ? AND tag_fold = ?`,
		tenant, job, foldTag(tag)).Scan(&oldTag, &oldManifest, &oldReceipt)
	switch {
	case err == nil && oldTag == tag && oldManifest == manifest:
		body, err := s.signStored(ctx, oldReceipt)
		return body, false, err
	case err == nil:
		e := errorf(http.StatusConflict, "TAG_EXISTS", "tag %s of job %s already holds another snapshot", oldTag, job)
		e.Detail = map[string]any{"manifest": oldManifest, "tag": oldTag}
		if oldTag != tag {
			e.Message = fmt.Sprintf("tag %s differs from the existing tag %s only in case", tag, oldTag)
		}
		return nil, false, e
	case !errors.Is(err, sql.ErrNoRows):
		return nil, false, err
	}

	// 3. The manifest. (The size is checked here, not earlier: a retry of a
	// committed tag gets its receipt whatever it says, as section 7.10 orders.)
	if size < 1 || size > BlobMaxBytes {
		return nil, false, errorf(http.StatusBadRequest, "SIZE_INVALID", "a manifest is 1 to %d bytes, not %d", BlobMaxBytes, size)
	}
	msize, _, ok, err := blobSize(ctx, s.db, tenant, manifest)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, errorf(http.StatusBadRequest, "MANIFEST_BLOB_UNKNOWN", "the manifest blob %s is not stored; upload it first", manifest)
	}
	if msize != size {
		return nil, false, errorf(http.StatusBadRequest, "SIZE_INVALID", "the manifest blob is %d bytes, not %d", msize, size)
	}
	data, err := s.readBlob(ctx, tenant, manifest)
	if err != nil {
		return nil, false, err
	}
	m, err := protocol.ParseManifest(data)
	if err != nil {
		return nil, false, &Error{Status: http.StatusBadRequest, Code: "MANIFEST_INVALID", Message: "the manifest is not valid",
			Detail: map[string]any{"reason": err.Error()}}
	}

	// 4. Every blob it names.
	files, bytes, blobs := m.Stats()
	missing, err := s.notStored(ctx, tenant, blobs)
	if err != nil {
		return nil, false, err
	}
	if len(missing) > 0 {
		e := errorf(http.StatusBadRequest, "BLOB_UNKNOWN", "%d blobs are not stored", len(missing))
		e.Detail = map[string]any{"missing": missing[:min(len(missing), missingMaxReported)]}
		return nil, false, e
	}

	// 5. The job.
	var prevNS int64
	var jobExists bool
	err = s.db.QueryRowContext(ctx, `
		SELECT 1, COALESCE((SELECT MAX(committed_ns) FROM sync_snapshots WHERE tenant = ? AND job = ?), 0)
		FROM sync_jobs WHERE tenant = ? AND name = ?`, tenant, job, tenant, job).Scan(&jobExists, &prevNS)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	if !jobExists {
		ok, err := tenantAllowsNewJobs(ctx, s.db, tenant)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, errorf(http.StatusNotFound, "JOB_UNKNOWN", "tenant %s has no job %s", tenant, job)
		}
	}

	// 6. Record it. Commit times only go forward within a job, so latest
	// (the newest commit) is always the last one made.
	t := s.now().UTC().Truncate(time.Microsecond)
	if t.UnixNano() <= prevNS {
		t = time.Unix(0, prevNS).UTC().Add(time.Microsecond)
	}
	r := protocol.Receipt{
		Type: protocol.ReceiptType, Protocol: protocol.Version,
		Tenant: tenant, Job: job, Tag: tag, Manifest: manifest,
		Files: int64(files), Bytes: bytes, Blobs: int64(len(blobs)),
		Committed: protocol.FormatTime(t),
	}
	receipt, err := protocol.Marshal(r)
	if err != nil {
		return nil, false, err
	}
	body, err = s.sign(ctx, r)
	if err != nil {
		return nil, false, err
	}
	snapDir := filepath.Join(s.jobDir(tenant, job), "snapshots")
	if err := writeFileAtomic(snapDir, tag+".json", body); err != nil {
		return nil, false, err
	}
	err = s.durableTx(ctx, func(tx *sql.Tx) error {
		// Whatever jobExists said: the row may have come since, with the
		// retention that was saved (AddJob), or gone with a removed pull job.
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_jobs (tenant, name, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			tenant, job, nowText(t)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO sync_snapshots (tenant, job, tag, tag_fold, manifest, committed, committed_ns, files, bytes, blobs, receipt)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tenant, job, tag, foldTag(tag), manifest, r.Committed, t.UnixNano(), r.Files, r.Bytes, r.Blobs, string(receipt))
		return err
	})
	if err != nil {
		if rerr := os.Remove(filepath.Join(snapDir, tag+".json")); rerr != nil {
			s.log.Warn("sync: a commit failed and its receipt file could not be removed; the next commit of the tag replaces it",
				"tenant", tenant, "job", job, "tag", tag, "err", rerr)
		}
		return nil, false, err
	}
	if err := writeFileAtomic(s.jobDir(tenant, job), "latest", []byte(tag+"\n")); err != nil {
		s.log.Warn("sync: could not write the latest file", "tenant", tenant, "job", job, "err", err)
	}
	s.changed(ChangedSnapshots)
	return body, true, nil
}

// durableTx runs fn in a transaction that is on disk when it returns
// (synchronous=FULL for this one commit; the database otherwise runs
// NORMAL, which may lose the last transactions on power loss).
func (s *Store) durableTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA synchronous = FULL`); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA synchronous = NORMAL`)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// notStored returns the digests (distinct, valid) that tenant does not have.
func (s *Store) notStored(ctx context.Context, tenant string, digests []string) ([]string, error) {
	var missing []string
	for i := 0; i < len(digests); i += 500 {
		batch := digests[i:min(i+500, len(digests))]
		args := make([]any, 0, len(batch)+1)
		args = append(args, tenant)
		for _, d := range batch {
			args = append(args, d)
		}
		in := strings.Repeat("?,", len(batch))
		rows, err := s.db.QueryContext(ctx, `SELECT digest FROM sync_blobs WHERE tenant = ? AND bad_at IS NULL AND digest IN (`+in[:len(in)-1]+`)`, args...)
		if err != nil {
			return nil, err
		}
		have := map[string]bool{}
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				rows.Close()
				return nil, err
			}
			have[d] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		for _, d := range batch {
			if !have[d] {
				missing = append(missing, d)
			}
		}
	}
	return missing, nil
}

// signStored signs a receipt stored at commit.
func (s *Store) signStored(ctx context.Context, receipt string) ([]byte, error) {
	var r protocol.Receipt
	if err := json.Unmarshal([]byte(receipt), &r); err != nil {
		return nil, fmt.Errorf("stored receipt: %w", err)
	}
	return s.sign(ctx, r)
}

func (s *Store) jobExists(ctx context.Context, tenant, job string) error {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM sync_jobs WHERE tenant = ? AND name = ?`, tenant, job).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return errorf(http.StatusNotFound, "JOB_UNKNOWN", "tenant %s has no job %s", tenant, job)
	}
	return err
}

// Snapshot returns the receipt of a snapshot, signed now with every receipt
// key (protocol.md, section 7.11). The tag latest is the job's newest
// snapshot.
func (s *Store) Snapshot(ctx context.Context, tenant, job, tag string) ([]byte, error) {
	if err := checkJob(job); err != nil {
		return nil, err
	}
	if tag != "latest" && !protocol.ValidTag(tag) {
		return nil, errNameInvalid("tag", tag)
	}
	if err := s.jobExists(ctx, tenant, job); err != nil {
		return nil, err
	}
	var receipt string
	var err error
	if tag == "latest" {
		err = s.db.QueryRowContext(ctx, `SELECT receipt FROM sync_snapshots WHERE tenant = ? AND job = ?
			ORDER BY committed_ns DESC, tag DESC LIMIT 1`, tenant, job).Scan(&receipt)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT receipt FROM sync_snapshots WHERE tenant = ? AND job = ? AND tag = ?`,
			tenant, job, tag).Scan(&receipt)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(http.StatusNotFound, "SNAPSHOT_UNKNOWN", "job %s has no snapshot %s", job, tag)
	}
	if err != nil {
		return nil, err
	}
	return s.signStored(ctx, receipt)
}

// SnapshotInfo is one line of a snapshot list.
type SnapshotInfo struct {
	Tag       string `json:"tag"`
	Manifest  string `json:"manifest"`
	Committed string `json:"committed"`
}

// ListSnapshots returns up to n snapshots of a job, newest first, starting
// after the tag last when it is set. next is the tag to pass as last for the
// following page, or "" at the end.
func (s *Store) ListSnapshots(ctx context.Context, tenant, job string, n int, last string) (list []SnapshotInfo, next string, err error) {
	rows, next, err := s.SnapshotPage(ctx, tenant, job, n, last)
	if err != nil {
		return nil, "", err
	}
	list = make([]SnapshotInfo, len(rows))
	for i, r := range rows {
		list[i] = SnapshotInfo{Tag: r.Tag, Manifest: r.Manifest, Committed: r.Committed}
	}
	return list, next, nil
}

// SnapshotPage is ListSnapshots with each snapshot's counts.
func (s *Store) SnapshotPage(ctx context.Context, tenant, job string, n int, last string) (list []SnapshotRow, next string, err error) {
	if err := checkJob(job); err != nil {
		return nil, "", err
	}
	if n < 1 || n > ListMaxResults {
		return nil, "", errorf(http.StatusBadRequest, "BAD_REQUEST", "n is 1 to %d, not %d", ListMaxResults, n)
	}
	if err := s.jobExists(ctx, tenant, job); err != nil {
		return nil, "", err
	}
	q := `SELECT tag, manifest, committed, files, bytes, blobs FROM sync_snapshots WHERE tenant = ? AND job = ?`
	args := []any{tenant, job}
	if last != "" {
		if !protocol.ValidTag(last) {
			return nil, "", errNameInvalid("tag", last)
		}
		var ns int64
		err := s.db.QueryRowContext(ctx, `SELECT committed_ns FROM sync_snapshots WHERE tenant = ? AND job = ? AND tag = ?`,
			tenant, job, last).Scan(&ns)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", errorf(http.StatusNotFound, "SNAPSHOT_UNKNOWN", "job %s has no snapshot %s", job, last)
		}
		if err != nil {
			return nil, "", err
		}
		q += ` AND (committed_ns < ? OR (committed_ns = ? AND tag < ?))`
		args = append(args, ns, ns, last)
	}
	q += ` ORDER BY committed_ns DESC, tag DESC LIMIT ?`
	args = append(args, n+1)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	list = []SnapshotRow{}
	for rows.Next() {
		var i SnapshotRow
		if err := rows.Scan(&i.Tag, &i.Manifest, &i.Committed, &i.Files, &i.Bytes, &i.Blobs); err != nil {
			return nil, "", err
		}
		list = append(list, i)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if len(list) > n {
		list = list[:n]
		next = list[n-1].Tag
	}
	return list, next, nil
}
