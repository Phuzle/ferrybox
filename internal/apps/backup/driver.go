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
	// create makes an empty database name, like the one in use.
	create(ctx context.Context, name, key string) error
	// load loads dump (already checked) into name, which create made.
	load(ctx context.Context, name string, d Dump, dump io.Reader) error
	// look says what is in name; fresh for one just loaded.
	look(ctx context.Context, name string, fresh bool) (Look, error)
	// swap puts in where the one in use is, and that one at out. out must
	// not be there yet. It is the swap and the way back.
	swap(ctx context.Context, in, out, key string) error
	// drop removes name, which is never the one in use.
	drop(ctx context.Context, name, key string) error
}

func (e *Engine) driver(t Target) driver {
	switch t.Kind {
	case Postgres:
		return &pgDriver{r: e.Run, t: t}
	case MySQL:
		return &myDriver{r: e.Run, t: t}
	case MongoDB:
		return &mongoDriver{r: e.Run, t: t}
	case Redis:
		return &redisDriver{r: e.Run, t: t}
	}
	return nil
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
