package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// pgScript runs psql as the server's superuser, through the local socket.
const pgScript = prelude + `command -v psql >/dev/null 2>&1 || fail "psql is not in the container"
if [ -z "${PGUSER-}" ]; then first POSTGRES_USER POSTGRESQL_USERNAME; PGUSER=${v:-postgres}; fi
export PGUSER
if [ -z "${PGPASSWORD-}" ]; then first POSTGRES_PASSWORD POSTGRESQL_PASSWORD; if [ -n "$v" ]; then export PGPASSWORD="$v"; fi; fi
case $1 in
sql) exec psql -X -q -A -t -F "$(printf '\t')" -v ON_ERROR_STOP=1 --no-password -d "$2" ;;
load) exec psql -X -q -v ON_ERROR_STOP=1 --single-transaction --no-password -d "$2" -o /dev/null ;;
tool) psql --version ;;
dump) exec pg_dump --no-password --format=plain -d "$2" ;;
free) free "${PGDATA:-/var/lib/postgresql/data}" ;;
esac
`

type pgDriver struct {
	r Runner
	t Target
}

func (p *pgDriver) run(ctx context.Context, op, db string, stdin io.Reader) (string, error) {
	var out strings.Builder
	err := shell(ctx, p.r, p.t.Container, pgScript, []string{op, db}, stdin, &out)
	return out.String(), err
}

func (p *pgDriver) sql(ctx context.Context, db, query string) ([][]string, error) {
	out, err := p.run(ctx, "sql", db, strings.NewReader(query))
	return tsv(out), err
}

func (p *pgDriver) server(ctx context.Context) (string, error) {
	rows, err := p.sql(ctx, "postgres", "SHOW server_version;\n")
	if err != nil || len(rows) == 0 {
		return "", errors.Join(errors.New("PostgreSQL does not answer"), err)
	}
	return rows[0][0], nil
}

func (p *pgDriver) tool(ctx context.Context) (string, error) {
	out, err := p.run(ctx, "tool", "", nil)
	return strings.TrimPrefix(strings.TrimSpace(out), "psql (PostgreSQL) "), err
}

func (p *pgDriver) free(ctx context.Context) (int64, error) {
	return freeOf(p.run(ctx, "free", "", nil))
}

func (p *pgDriver) exists(ctx context.Context, name string) (bool, error) {
	rows, err := p.sql(ctx, "postgres", "SELECT 1 FROM pg_database WHERE datname = "+qlit(name)+";\n")
	return len(rows) > 0, err
}

func (p *pgDriver) create(ctx context.Context, name, _ string) error {
	// Owned by the owner of the one in use, so the app's user can use it
	// once it is swapped in, with its encoding.
	rows, err := p.sql(ctx, "postgres", "SELECT pg_get_userbyid(datdba), pg_encoding_to_char(encoding) FROM pg_database WHERE datname = "+qlit(p.t.Database)+";\n")
	if err != nil {
		return err
	}
	q := "CREATE DATABASE " + qident(name) + " WITH TEMPLATE template0"
	if len(rows) > 0 && len(rows[0]) == 2 {
		q += " OWNER " + qident(rows[0][0]) + " ENCODING " + qlit(rows[0][1])
	}
	_, err = p.sql(ctx, "postgres", q+";\n")
	return err
}

func (p *pgDriver) load(ctx context.Context, name string, _ Dump, dump io.Reader) error {
	_, err := p.run(ctx, "load", name, dump)
	return err
}

// pgLook lists the tables with their rows: counted for tables up to
// exactUpTo, else the planner's estimate.
const pgLook = `SELECT regexp_replace(n.nspname || '.' || c.relname, '[\t\r\n]', ' ', 'g'),
  CASE WHEN pg_relation_size(c.oid) <= %d
    THEN (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %%I.%%I', n.nspname, c.relname), false, true, '')))[1]::text::bigint
    ELSE c.reltuples::bigint END,
  pg_total_relation_size(c.oid)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition
  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%%'
ORDER BY 1;
SELECT 'size', pg_database_size(current_database());
`

func (p *pgDriver) look(ctx context.Context, name string, fresh bool) (Look, error) {
	q := "SET statement_timeout = '10min';\n"
	if fresh {
		q += "ANALYZE;\n"
	} else {
		// The one in use is only read.
		q = "SET default_transaction_read_only = on;\nSET statement_timeout = '60s';\n"
	}
	rows, err := p.sql(ctx, name, q+fmt.Sprintf(pgLook, exactUpTo))
	if err != nil {
		return Look{}, err
	}
	var l Look
	for _, r := range rows {
		switch {
		case len(r) == 2 && r[0] == "size":
			l.Size = atoi(r[1])
		case len(r) == 3:
			l.Tables = append(l.Tables, Table{Name: r[0], Rows: atoi(r[1]), Size: atoi(r[2])})
		}
	}
	return l, nil
}

func (p *pgDriver) swap(ctx context.Context, in, out, _ string) error {
	live := p.t.Database
	// Sessions on either are closed: an app reconnects to the one that is
	// then in use. Both renames are one transaction, so either both happen
	// or neither; a session that came back in between makes it fail, and it
	// is tried again.
	q := "SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname IN (" + qlit(live) + ", " + qlit(in) + ") AND pid <> pg_backend_pid();\n" +
		"BEGIN;\nALTER DATABASE " + qident(live) + " RENAME TO " + qident(out) + ";\n" +
		"ALTER DATABASE " + qident(in) + " RENAME TO " + qident(live) + ";\nCOMMIT;\n"
	var err error
	for range 10 {
		if _, err = p.sql(ctx, "postgres", q); err == nil || !strings.Contains(err.Error(), "being accessed by other users") {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("sessions kept coming back to the database; stop the app and try again (%w)", err)
}

func (p *pgDriver) drop(ctx context.Context, name, _ string) error {
	_, err := p.sql(ctx, "postgres", "DROP DATABASE "+qident(name)+";\n")
	return err
}
