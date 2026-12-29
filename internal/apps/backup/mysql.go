package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// myScript runs the mysql or mariadb client as root, through the local socket.
const myScript = prelude + `first MYSQL_ROOT_PASSWORD MARIADB_ROOT_PASSWORD
if [ -n "$v" ]; then export MYSQL_PWD="$v"
elif [ -z "${MYSQL_PWD-}${MYSQL_ALLOW_EMPTY_PASSWORD-}${MARIADB_ALLOW_EMPTY_ROOT_PASSWORD-}" ]; then
  fail "loading a dump needs root, and its password is not in MYSQL_ROOT_PASSWORD or MARIADB_ROOT_PASSWORD"
fi
if command -v mariadb >/dev/null 2>&1; then c=mariadb
elif command -v mysql >/dev/null 2>&1; then c=mysql
else fail "the mysql client is not in the container"; fi
case $1 in
sql) exec "$c" --user=root --batch --skip-column-names --default-character-set=utf8mb4 ;;
load) exec "$c" --user=root --default-character-set=utf8mb4 "--database=$2" ;;
dump) if command -v mariadb-dump >/dev/null 2>&1; then t=mariadb-dump; else t=mysqldump; fi
  db=$2
  set -- --user=root --single-transaction --quick --routines --triggers --events --hex-blob --no-tablespaces \
    --default-character-set=utf8mb4 --comments --skip-dump-date
  case $("$t" --version) in *MariaDB*) ;; *) set -- "$@" --set-gtid-purged=OFF ;; esac
  exec "$t" "$@" -- "$db" ;;
free) free "$(exec "$c" --user=root --batch --skip-column-names -e 'SELECT @@datadir')" ;;
esac
`

type myDriver struct {
	r Runner
	t Target
}

func (m *myDriver) run(ctx context.Context, op, db string, stdin io.Reader) (string, error) {
	var out strings.Builder
	err := shell(ctx, m.r, m.t.Container, myScript, []string{op, db}, stdin, &out)
	return out.String(), err
}

func (m *myDriver) sql(ctx context.Context, query string) ([][]string, error) {
	out, err := m.run(ctx, "sql", "", strings.NewReader(query))
	return tsv(out), err
}

func (m *myDriver) server(ctx context.Context) (string, error) {
	rows, err := m.sql(ctx, "SELECT VERSION();\n")
	if err != nil || len(rows) == 0 {
		return "", errors.Join(errors.New("the MySQL server does not answer"), err)
	}
	return rows[0][0], nil
}

func (m *myDriver) tool(context.Context) (string, error) { return "", nil }

func (m *myDriver) free(ctx context.Context) (int64, error) {
	return freeOf(m.run(ctx, "free", "", nil))
}

func (m *myDriver) exists(ctx context.Context, name string) (bool, error) {
	rows, err := m.sql(ctx, "SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = "+qlit(name)+";\n")
	return err == nil && len(rows) > 0 && rows[0][0] != "0", err
}

var charsetRE = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func (m *myDriver) create(ctx context.Context, name, _ string) error {
	rows, err := m.sql(ctx, "SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = "+qlit(m.t.Database)+";\n")
	if err != nil {
		return err
	}
	q := "CREATE DATABASE " + bt(name)
	if len(rows) > 0 && len(rows[0]) == 2 && charsetRE.MatchString(rows[0][0]) && charsetRE.MatchString(rows[0][1]) {
		q += " CHARACTER SET " + rows[0][0] + " COLLATE " + rows[0][1]
	}
	_, err = m.sql(ctx, q+";\n")
	return err
}

func (m *myDriver) load(ctx context.Context, name string, _ Dump, dump io.Reader) error {
	_, err := m.run(ctx, "load", name, dump)
	return err
}

// tables lists name's base tables with the server's estimate of their rows
// and their size.
func (m *myDriver) tables(ctx context.Context, name string) ([][]string, error) {
	return m.sql(ctx, "SELECT TABLE_NAME, IFNULL(TABLE_ROWS, -1), IFNULL(DATA_LENGTH, 0) + IFNULL(INDEX_LENGTH, 0) FROM information_schema.TABLES WHERE TABLE_SCHEMA = "+qlit(name)+" AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME;\n")
}

func (m *myDriver) look(ctx context.Context, name string, _ bool) (Look, error) {
	rows, err := m.tables(ctx, name)
	if err != nil {
		return Look{}, err
	}
	var l Look
	var counts []string
	for i, r := range rows {
		if len(r) != 3 {
			continue
		}
		t := Table{Name: r[0], Rows: atoi(r[1]), Size: atoi(r[2])}
		l.Size += max(t.Size, 0)
		l.Tables = append(l.Tables, t)
		if t.Size <= exactUpTo {
			counts = append(counts, fmt.Sprintf("SELECT %d, COUNT(*) FROM %s.%s", i, bt(name), bt(r[0])))
		}
	}
	if len(counts) > 0 {
		exact, err := m.sql(ctx, "SET SESSION TRANSACTION READ ONLY;\n"+strings.Join(counts, "\nUNION ALL ")+";\n")
		if err != nil {
			return Look{}, err
		}
		for _, r := range exact {
			if i := atoi(r[0]); len(r) == 2 && i >= 0 && int(i) < len(l.Tables) {
				l.Tables[i].Rows = atoi(r[1])
			}
		}
	}
	return l, nil
}

func (m *myDriver) swap(ctx context.Context, in, out, _ string) error {
	live := m.t.Database
	// MySQL cannot rename a database: its tables move, all in one RENAME
	// TABLE, which is atomic. Views, triggers, routines and events do not
	// move with them, so a database with any is not swapped here.
	list := qlit(live) + ", " + qlit(in)
	rows, err := m.sql(ctx, "SELECT (SELECT COUNT(*) FROM information_schema.VIEWS WHERE TABLE_SCHEMA IN ("+list+"))"+
		" + (SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA IN ("+list+"))"+
		" + (SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA IN ("+list+"))"+
		" + (SELECT COUNT(*) FROM information_schema.EVENTS WHERE EVENT_SCHEMA IN ("+list+"));\n")
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0][0] != "0" {
		return refuse("the database has views, triggers, routines or events, which a swap cannot move; swap it by hand")
	}
	liveTables, err := m.tables(ctx, live)
	if err != nil {
		return err
	}
	inTables, err := m.tables(ctx, in)
	if err != nil {
		return err
	}
	if err := m.create(ctx, out, ""); err != nil {
		return err
	}
	var moves []string
	for _, r := range liveTables {
		moves = append(moves, bt(live)+"."+bt(r[0])+" TO "+bt(out)+"."+bt(r[0]))
	}
	for _, r := range inTables {
		moves = append(moves, bt(in)+"."+bt(r[0])+" TO "+bt(live)+"."+bt(r[0]))
	}
	if len(moves) > 0 {
		if _, err := m.sql(ctx, "SET SESSION lock_wait_timeout = 30;\nRENAME TABLE "+strings.Join(moves, ",\n  ")+";\n"); err != nil {
			_ = m.dropEmpty(ctx, out)
			return err
		}
	}
	// in is empty now, and this package made it.
	return m.dropEmpty(ctx, in)
}

// dropEmpty drops name only if no table is left in it.
func (m *myDriver) dropEmpty(ctx context.Context, name string) error {
	rows, err := m.sql(ctx, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = "+qlit(name)+";\n")
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0][0] != "0" {
		return fmt.Errorf("%s is not empty, so it was left", name)
	}
	return m.drop(ctx, name, "")
}

func (m *myDriver) drop(ctx context.Context, name, _ string) error {
	_, err := m.sql(ctx, "DROP DATABASE "+bt(name)+";\n")
	return err
}
