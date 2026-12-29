package backup

import (
	"context"
	"database/sql"
	"errors"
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
	Made          time.Time `json:"made"`
}

// SaveLink keeps l, in place of the service's link before.
func SaveLink(ctx context.Context, db *sql.DB, l Link) error {
	if l.Made.IsZero() {
		l.Made = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO apps_backup_links (environment_id, service, tenant, job, created_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (environment_id, service) DO UPDATE SET tenant = excluded.tenant, job = excluded.job, created_at = excluded.created_at`,
		l.EnvironmentID, l.Service, l.Tenant, l.Job, l.Made.Format(time.RFC3339))
	return err
}

func scanLink(row *sql.Row) (Link, error) {
	var l Link
	var made string
	err := row.Scan(&l.EnvironmentID, &l.Service, &l.Tenant, &l.Job, &made)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	l.Made, _ = time.Parse(time.RFC3339, made)
	return l, err
}

// LinkOf gives a data service's link; ErrNotFound if it has none.
func LinkOf(ctx context.Context, db *sql.DB, env int64, service string) (Link, error) {
	return scanLink(db.QueryRowContext(ctx, `SELECT environment_id, service, tenant, job, created_at FROM apps_backup_links WHERE environment_id = ? AND service = ?`, env, service))
}

// LinkOfJob gives the data service a Sync job backs up; ErrNotFound if none.
func LinkOfJob(ctx context.Context, db *sql.DB, tenant, job string) (Link, error) {
	return scanLink(db.QueryRowContext(ctx, `SELECT environment_id, service, tenant, job, created_at FROM apps_backup_links WHERE tenant = ? AND job = ?`, tenant, job))
}

// DeleteLinks removes an environment's links (it is deleted). The Sync jobs
// and their snapshots stay.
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
