package backup

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// driver does a kind's work on its server. Names are checked by the engine
// before they get here (dbNameRE and the names it makes from them).
type driver interface {
	// server is the server's version; tool the loading tool's ("" if it
	// does not matter).
	server(ctx context.Context) (string, error)
	tool(ctx context.Context) (string, error)
	// free is how many bytes are free where the server keeps its data.
	free(ctx context.Context) (int64, error)
	exists(ctx context.Context, name string) (bool, error)
	// list gives the server's databases but its own (postgres, mysql,
	// admin...).
	list(ctx context.Context) ([]string, error)
	// create makes an empty database name, like the one in use.
	create(ctx context.Context, name, key string) error
	// load loads dump (already checked) into name, which create made.
	load(ctx context.Context, name string, d Dump, dump io.Reader) error
	// look says what is in name; fresh for one just loaded.
	look(ctx context.Context, name string, fresh bool) (Look, error)
	// swap puts in where the one in use is, and that one at out. out must
	// not be there yet. It is the swap and the way back. What changes runs
	// as one command of the swap runner (quietRunner, under the host's
	// lock with the app stopped), which refuses while other clients are
	// connected where the server can say so.
	swap(ctx context.Context, in, out, key string) error
	// swapped says from what is on the server whether swap(in, out) took
	// place, finishing or undoing what it left half done; an error when it
	// cannot tell.
	swapped(ctx context.Context, in, out, key string) (bool, error)
	// drop removes name, which is never the one in use.
	drop(ctx context.Context, name, key string) error
}

func (e *Engine) driver(t Target) driver { return e.driverWith(t, nil) }

// driverWith gives t's driver, which swaps through q (nil: e.Run).
func (e *Engine) driverWith(t Target, q Runner) driver {
	switch t.Kind {
	case Postgres:
		return &pgDriver{r: e.Run, q: q, t: t}
	case MySQL:
		return &myDriver{r: e.Run, q: q, t: t}
	case MongoDB:
		return &mongoDriver{r: e.Run, q: q, t: t}
	case Redis:
		return &redisDriver{r: e.Run, q: q, t: t}
	}
	return nil
}

// orRun is q, or r when there is no q.
func orRun(q, r Runner) Runner {
	if q != nil {
		return q
	}
	return r
}

// tsv splits a client's tab-separated output into rows.
func tsv(out string) [][]string {
	var rows [][]string
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if l = strings.TrimRight(l, "\r"); l != "" {
			rows = append(rows, strings.Split(l, "\t"))
		}
	}
	return rows
}

func atoi(s string) int64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return -1
	}
	return int64(n)
}

// qident quotes a PostgreSQL identifier; qlit a literal.
func qident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func qlit(s string) string   { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// bt quotes a MySQL identifier.
func bt(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

func freeOf(out string, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	n := atoi(out)
	if n < 0 {
		return 0, fmt.Errorf("could not read the free disk space (%q)", clip(strings.TrimSpace(out)))
	}
	return n, nil
}

func firstColumn(rows [][]string, err error) ([]string, error) {
	var out []string
	for _, r := range rows {
		if len(r) > 0 && r[0] != "" {
			out = append(out, r[0])
		}
	}
	return out, err
}

func (p *pgDriver) list(ctx context.Context) ([]string, error) {
	return firstColumn(p.sql(ctx, "postgres", "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres';\n"))
}

func (m *myDriver) list(ctx context.Context) ([]string, error) {
	return firstColumn(m.sql(ctx, "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN ('mysql', 'information_schema', 'performance_schema', 'sys');\n"))
}

func (m *mongoDriver) list(ctx context.Context) ([]string, error) {
	var l []string
	err := m.js(ctx, `out(db.getMongo().getDBNames().filter((n) => !['admin', 'local', 'config', '`+mongoJournalDB+`'].includes(n)));`, &l)
	return l, err
}

func (d *redisDriver) list(context.Context) ([]string, error) { return nil, nil }

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
