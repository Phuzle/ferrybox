package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// myScript runs the mysql or mariadb client as the server's root, through
// the local socket; load as a restore's own user, with client commands off
// (--binary-mode, and --sandbox or --system-command=OFF where the client has
// them).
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
load) IFS= read -r p; export MYSQL_PWD="$p"
  db=$2 u=$3
  set -- "--user=$u" --default-character-set=utf8mb4 "--database=$db" --binary-mode
  h=$("$c" --help 2>/dev/null) || true
  case $h in *--binary-mode*) ;; *) fail "the $c client here has no --binary-mode, which keeps a dump from running commands; use a newer image" ;; esac
  if printf '%s\n' "$h" | grep -q -E '^ +--sandbox'; then set -- "$@" --sandbox; fi
  if printf '%s\n' "$h" | grep -q -E '^ +--system-command'; then set -- "$@" --system-command=OFF; fi
  exec "$c" "$@" ;;
swap) n=$("$c" --user=root --batch --skip-column-names -e "$2") || exit 1
  [ "$n" = 0 ] || fail "$n other clients are connected to the database; close them and swap again"
  exec "$c" --user=root --batch --skip-column-names -e "$3" ;;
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
	r    Runner
	q    Runner // swaps
	t    Target
	user string // in the container (execUser)
}

func (m *myDriver) run(ctx context.Context, op, db string, stdin io.Reader, more ...string) (string, error) {
	return m.runWith(ctx, m.r, op, db, stdin, more...)
}

func (m *myDriver) runWith(ctx context.Context, r Runner, op, db string, stdin io.Reader, more ...string) (string, error) {
	if m.user == "" {
		u, err := execUser(ctx, m.r, m.t.Container, "mysql")
		if err != nil {
			return "", err
		}
		m.user = u
	}
	var out strings.Builder
	err := shellAs(ctx, r, m.user, m.t.Container, myScript, append([]string{op, db}, more...), stdin, &out)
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

// load runs the dump as a user made for it, with rights on the new
// database only (no FILE, no other database), and the client in its sandbox
// (no client commands) where it has one.
func (m *myDriver) load(ctx context.Context, name string, _ Dump, dump io.Reader) (err error) {
	user, pw := qlit(loadRole(name))+"@'localhost'", randomHex(16)
	if _, err := m.sql(ctx, "DROP USER IF EXISTS "+user+";\nCREATE USER "+user+" IDENTIFIED BY "+qlit(pw)+";\nGRANT ALL PRIVILEGES ON "+bt(name)+".* TO "+user+";\n"); err != nil {
		return err
	}
	defer func() {
		if _, e := m.sql(context.WithoutCancel(ctx), "DROP USER IF EXISTS "+user+";\n"); err == nil {
			err = e
		}
	}()
	_, err = m.run(ctx, "load", name, io.MultiReader(strings.NewReader(pw+"\n"), dump), loadRole(name))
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
		// The app is stopped (quietRunner); another client still connected
		// refuses it.
		check := "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE DB IN (" + list + ") AND ID <> CONNECTION_ID()"
		_, err := m.runWith(ctx, orRun(m.q, m.r), "swap", check, nil, "SET SESSION lock_wait_timeout = 30; RENAME TABLE "+strings.Join(moves, ", ")+";")
		if err != nil {
			_ = m.dropEmpty(ctx, out)
			if strings.Contains(err.Error(), "other clients are connected") {
				return refuse("%s", strings.TrimPrefix(firstLine(lastLine(err.Error())), "ferrybox: "))
			}
			return err
		}
	}
	// in is empty now, and this package made it.
	return m.dropEmpty(ctx, in)
}

// canSwap refuses a database in use with what RENAME TABLE cannot move:
// views, triggers, routines, events, and MariaDB's sequences and versioned
// tables.
func (m *myDriver) canSwap(ctx context.Context) error {
	l := qlit(m.t.Database)
	rows, err := m.sql(ctx, "SELECT (SELECT COUNT(*) FROM information_schema.VIEWS WHERE TABLE_SCHEMA = "+l+")"+
		" + (SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = "+l+")"+
		" + (SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = "+l+")"+
		" + (SELECT COUNT(*) FROM information_schema.EVENTS WHERE EVENT_SCHEMA = "+l+")"+
		" + (SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = "+l+" AND TABLE_TYPE IN ('SEQUENCE', 'SYSTEM VERSIONED'));\n")
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0][0] != "0" {
		return refuse("the database in use has views, triggers, routines, events, sequences or versioned tables, which a swap cannot move; restore it by hand")
	}
	return nil
}

// swapped: the tables moved in one step, so in still has tables if it did
// not happen. What is left empty is removed.
func (m *myDriver) swapped(ctx context.Context, in, out, _ string) (bool, error) {
	count := func(name string) (int64, error) {
		rows, err := m.sql(ctx, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = "+qlit(name)+";\n")
		if err != nil || len(rows) == 0 {
			return 0, errors.Join(errors.New("MySQL does not answer"), err)
		}
		return atoi(rows[0][0]), nil
	}
	n, err := count(in)
	if err != nil {
		return false, err
	}
	// in has no tables: it ran. Going back (in is the old one) to a
	// database that had none is told by out: it gets the restored tables
	// when it runs; while the one in use still has them, it did not.
	if n == 0 && strings.HasPrefix(in, m.t.Database+"_before_") {
		o, err := count(out)
		if err != nil {
			return false, err
		}
		if o == 0 {
			l, err := count(m.t.Database)
			if err != nil {
				return false, err
			}
			n = l
		}
	}
	if n > 0 {
		if ok, _ := m.exists(ctx, out); ok {
			_ = m.dropEmpty(ctx, out)
		}
		return false, nil
	}
	if ok, _ := m.exists(ctx, in); ok {
		_ = m.dropEmpty(ctx, in)
	}
	return true, nil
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
	// A load cut off may have left its user.
	_, err := m.sql(ctx, "DROP DATABASE "+bt(name)+";\nDROP USER IF EXISTS "+qlit(loadRole(name))+"@'localhost';\n")
	return err
}
