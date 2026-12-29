package backup

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// Link ties an app's data service to the Sync job that backs it up: the app
// page shows the job, and the job's page the app (links both ways).
type Link struct {
	EnvironmentID int64     `json:"environment_id"`
	Service       string    `json:"service"`
	Tenant        string    `json:"sync_app"`
	Job           string    `json:"job"`
	Database      string    `json:"database,omitempty"`
	Made          time.Time `json:"made"`
}

// SaveLink keeps l. A service keeps its Sync job: a link to another job,
// or a job another service has, is refused (ErrRefused).
func SaveLink(ctx context.Context, db *sql.DB, l Link) error {
	if l.Made.IsZero() {
		l.Made = time.Now().UTC()
	}
	res, err := db.ExecContext(ctx, `INSERT INTO apps_backup_links (environment_id, service, tenant, job, database, created_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (environment_id, service) DO UPDATE SET database = excluded.database WHERE tenant = excluded.tenant AND job = excluded.job`,
		l.EnvironmentID, l.Service, l.Tenant, l.Job, l.Database, l.Made.Format(time.RFC3339))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return refuse("the Sync job %s/%s backs up another service", l.Tenant, l.Job)
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return refuse("the service is backed up by another Sync job")
	}
	return nil
}

// UnLink removes a link that was just made, when its Sync job could not be.
func UnLink(ctx context.Context, db *sql.DB, env int64, service string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM apps_backup_links WHERE environment_id = ? AND service = ?`, env, service)
	return err
}

func scanLink(row *sql.Row) (Link, error) {
	var l Link
	var made string
	err := row.Scan(&l.EnvironmentID, &l.Service, &l.Tenant, &l.Job, &l.Database, &made)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	l.Made, _ = time.Parse(time.RFC3339, made)
	return l, err
}

// LinkOf gives a data service's link; ErrNotFound if it has none.
func LinkOf(ctx context.Context, db *sql.DB, env int64, service string) (Link, error) {
	return scanLink(db.QueryRowContext(ctx, `SELECT environment_id, service, tenant, job, database, created_at FROM apps_backup_links WHERE environment_id = ? AND service = ?`, env, service))
}

// LinkOfJob gives the data service a Sync job backs up; ErrNotFound if none.
func LinkOfJob(ctx context.Context, db *sql.DB, tenant, job string) (Link, error) {
	return scanLink(db.QueryRowContext(ctx, `SELECT environment_id, service, tenant, job, database, created_at FROM apps_backup_links WHERE tenant = ? AND job = ?`, tenant, job))
}

// LinkedJobs gives the Sync jobs of an environment's links.
func LinkedJobs(ctx context.Context, db *sql.DB, env int64) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT job FROM apps_backup_links WHERE environment_id = ? ORDER BY job`, env)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var j string
		if err := rows.Scan(&j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// DeleteLinks removes an environment's links (it is deleted). The Sync jobs
// and their snapshots stay. Sync names are made of the environment's id, so
// an app made again gets new ones and never meets the old backups.
func DeleteLinks(ctx context.Context, db *sql.DB, env int64) error {
	_, err := db.ExecContext(ctx, `DELETE FROM apps_backup_links WHERE environment_id = ?`, env)
	return err
}

// JobSource is the Sync source that dumps a data service: the server's own
// tool in its own container (the password comes from the container's
// variables, never from ferrybox).
func JobSource(name string, t Target) pull.Source {
	return pull.Source{Kind: t.Kind, Name: name, Database: t.Database, Container: t.Container}
}
