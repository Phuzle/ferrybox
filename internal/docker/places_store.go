package docker

import (
	"context"
	"database/sql"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// PlacesDomain is the migration domain of the list of servers, in the main
// database. Each server's own history is in a file of its own.
const PlacesDomain = "docker_places"

// Never edit a pushed migration: add a new version (see db.Migration).
var placesMigrations = []db.Migration{
	{Version: 1, Name: "create the servers with Docker", SQL: `
		CREATE TABLE docker_places (
			host   TEXT NOT NULL PRIMARY KEY, -- its name in the ssh settings
			file   TEXT NOT NULL UNIQUE,      -- its database, in the workspace's folder docker
			socket TEXT NOT NULL,             -- Docker's, on the server
			added  INTEGER NOT NULL           -- milliseconds
		) STRICT;
		CREATE TABLE docker_place_procs ( -- the ssh that run, to end them after a crash
			pid     INTEGER NOT NULL PRIMARY KEY,
			host    TEXT NOT NULL,
			command TEXT NOT NULL
		) STRICT`},
}

func init() { db.Register(PlacesDomain, placesMigrations...) }

// RegisterPlacesMigrations is RegisterMigrations for the list of servers.
func RegisterPlacesMigrations(r *db.Registry) { r.Register(PlacesDomain, placesMigrations...) }

type placeRow struct{ host, file, socket string }

type placeStore struct{ conn *sql.DB }

func (s placeStore) list(ctx context.Context) ([]placeRow, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT host, file, socket FROM docker_places ORDER BY host`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []placeRow
	for rows.Next() {
		var r placeRow
		if err := rows.Scan(&r.host, &r.file, &r.socket); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s placeStore) add(ctx context.Context, r placeRow, now time.Time) error {
	_, err := s.conn.ExecContext(ctx, `INSERT INTO docker_places (host, file, socket, added) VALUES (?, ?, ?, ?)`, r.host, r.file, r.socket, now.UnixMilli())
	return err
}

func (s placeStore) remove(ctx context.Context, host string) error {
	_, err := s.conn.ExecContext(ctx, `DELETE FROM docker_places WHERE host = ?`, host)
	return err
}

func (s placeStore) started(ctx context.Context, pid int, host, command string) error {
	_, err := s.conn.ExecContext(ctx, `INSERT OR REPLACE INTO docker_place_procs (pid, host, command) VALUES (?, ?, ?)`, pid, host, command)
	return err
}

func (s placeStore) ended(ctx context.Context, pid int) error {
	_, err := s.conn.ExecContext(ctx, `DELETE FROM docker_place_procs WHERE pid = ?`, pid)
	return err
}

func (s placeStore) procs(ctx context.Context) ([]sshm.LeftOver, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT pid, command FROM docker_place_procs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sshm.LeftOver
	for rows.Next() {
		var p sshm.LeftOver
		if err := rows.Scan(&p.PID, &p.Command); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
