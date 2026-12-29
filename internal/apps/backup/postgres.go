package backup

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// pgScript runs psql as the server's superuser, through the local socket.
const pgScript = prelude + `command -v psql >/dev/null 2>&1 || fail "psql is not in the container"
if [ -z "${PGUSER-}" ]; then first POSTGRES_USER POSTGRESQL_USERNAME; PGUSER=${v:-postgres}; fi
export PGUSER
if [ -z "${PGPASSWORD-}" ]; then first POSTGRES_PASSWORD POSTGRESQL_PASSWORD; if [ -n "$v" ]; then export PGPASSWORD="$v"; fi; fi
case $1 in
sql) exec psql -X -q -A -t -F "$(printf '\t')" -v ON_ERROR_STOP=1 --no-password -d "$2" ;;
load) IFS= read -r p; export PGPASSWORD="$p"
  exec psql -X -q -v ON_ERROR_STOP=1 --single-transaction --no-password -U "$3" -d "$2" -o /dev/null ;;
tool) psql --version ;;
swap) i=0
  while :; do
    if o=$(psql -X -q -A -t -v ON_ERROR_STOP=1 --no-password -d postgres -c "$2" 2>&1); then exit 0; fi
    case $o in *"being accessed by other users"*) ;; *) echo "$o" >&2; exit 1 ;; esac
    i=$((i + 1)); [ $i -lt 20 ] || { echo "$o" >&2; exit 1; }
    sleep 0.5
  done ;;
dump) exec pg_dump --no-password --format=plain -d "$2" ;;
free) free "${PGDATA:-/var/lib/postgresql/data}" ;;
esac
`

type pgDriver struct {
	r Runner
	q Runner // swaps
	t Target
}

func (p *pgDriver) run(ctx context.Context, op, db string, stdin io.Reader, more ...string) (string, error) {
	var out strings.Builder
	err := shell(ctx, p.r, p.t.Container, pgScript, append([]string{op, db}, more...), stdin, &out)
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
	// Owned by the owner of the one in use once loaded, with its encoding
	// and locale.
	rows, err := p.sql(ctx, "postgres", "SELECT pg_encoding_to_char(encoding), datcollate, datctype FROM pg_database WHERE datname = "+qlit(p.t.Database)+";\n")
	if err != nil {
		return err
	}
	q := "CREATE DATABASE " + qident(name) + " WITH TEMPLATE template0"
	if len(rows) > 0 && len(rows[0]) == 3 {
		q += " ENCODING " + qlit(rows[0][0]) + " LC_COLLATE " + qlit(rows[0][1]) + " LC_CTYPE " + qlit(rows[0][2])
	}
	_, err = p.sql(ctx, "postgres", q+";\n")
	return err
}

// owner is the owner of the database in use.
func (p *pgDriver) owner(ctx context.Context) (string, error) {
	rows, err := p.sql(ctx, "postgres", "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = "+qlit(p.t.Database)+";\n")
	if err != nil || len(rows) == 0 || rows[0][0] == "" {
		return "", errors.Join(fmt.Errorf("could not read the owner of %s", p.t.Database), err)
	}
	return rows[0][0], nil
}

// loadRole is the user a load into name runs as, made for it and removed
// after it.
func loadRole(name string) string { return "fbx_load_" + name[max(0, len(name)-8):] }

// load runs the dump as a role made for it: no superuser, owner of the new
// database only, in psql's restricted mode (no client commands) where psql
// has it. The extensions the dump makes are made first, as the superuser,
// from a short list (the scan refuses others); the dump's own OWNER TO
// lines are left out. After the load, everything is the database owner's.
func (p *pgDriver) load(ctx context.Context, name string, d Dump, dump io.Reader) (err error) {
	owner, err := p.owner(ctx)
	if err != nil {
		return err
	}
	role, pw := loadRole(name), randomHex(16)
	q := "DROP ROLE IF EXISTS " + qident(role) + ";\nCREATE ROLE " + qident(role) + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD " + qlit(pw) + ";\n" +
		"ALTER DATABASE " + qident(name) + " OWNER TO " + qident(role) + ";\n"
	if _, err := p.sql(ctx, "postgres", q); err != nil {
		return err
	}
	defer func() {
		ctx := context.WithoutCancel(ctx)
		_, e1 := p.sql(ctx, name, "REASSIGN OWNED BY "+qident(role)+" TO "+qident(owner)+";\nDROP OWNED BY "+qident(role)+";\n")
		_, e2 := p.sql(ctx, "postgres", "ALTER DATABASE "+qident(name)+" OWNER TO "+qident(owner)+";\nDROP ROLE "+qident(role)+";\n")
		if err == nil {
			err = errors.Join(e1, e2)
		}
	}()
	var ext strings.Builder
	for _, e := range d.Extensions {
		ext.WriteString("CREATE EXTENSION IF NOT EXISTS " + qident(e) + ";\n")
	}
	if ext.Len() > 0 {
		if _, err := p.sql(ctx, name, ext.String()); err != nil {
			return err
		}
	}
	src := pgLoadFilter(dump)
	defer src.CloseWithError(errors.New("stopped"))
	var in io.Reader = src
	if tool, _ := p.tool(ctx); !d.Restricted && psqlRestricts(tool) {
		in = io.MultiReader(strings.NewReader(`\restrict `+randomHex(16)+"\n"), src)
	}
	_, err = p.run(ctx, "load", name, io.MultiReader(strings.NewReader(pw+"\n"), in), role)
	return err
}

// psqlRestricts says whether psql has \restrict (17.6, 16.10, 15.14, 14.19,
// 13.22 and later).
func psqlRestricts(tool string) bool {
	major, minor, ok := version(tool)
	if !ok {
		return false
	}
	need := map[int]int{17: 6, 16: 10, 15: 14, 14: 19, 13: 22}
	if n, ok := need[major]; ok {
		return minor >= n
	}
	return major >= 18
}

// pgOwnerRE: lines of pg_dump's that a load's user cannot run and needs
// not: the owner of each object, the comment of an extension.
var pgOwnerRE = regexp.MustCompile(`(?i)^(ALTER\s+[A-Z ]+\s.*\sOWNER\s+TO\s.*|COMMENT\s+ON\s+EXTENSION\s.*);\s*$`)

// pgLoadFilter passes a dump on without pgOwnerRE's lines (outside COPY
// data). Close it when the load ends.
func pgLoadFilter(r io.Reader) *io.PipeReader {
	pr, pw := io.Pipe()
	go func() {
		br := bufio.NewReaderSize(r, 64<<10)
		inCopy, start := false, true
		for {
			chunk, err := br.ReadSlice('\n')
			if len(chunk) > 0 {
				drop := false
				if start {
					line := bytes.TrimRight(chunk, "\r\n")
					whole := chunk[len(chunk)-1] == '\n' || err == io.EOF
					switch {
					case inCopy:
						inCopy = string(line) != `\.`
					case pgCopyRE.Match(line):
						inCopy = true
					case whole && pgOwnerRE.Match(line):
						drop = true
					}
				}
				start = chunk[len(chunk)-1] == '\n'
				if !drop {
					if _, werr := pw.Write(chunk); werr != nil {
						return
					}
				}
			}
			switch {
			case err == nil, errors.Is(err, bufio.ErrBufferFull):
			case err == io.EOF:
				pw.Close()
				return
			default:
				pw.CloseWithError(err)
				return
			}
		}
	}()
	return pr
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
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
	// The app is stopped (quietRunner). Another client still connected to
	// either refuses the swap: it would write to the wrong one. Both
	// renames are one transaction, so either both happen or neither; a
	// session of the server's own (autovacuum) makes it fail, and it is
	// tried again for a while.
	who := "FROM pg_stat_activity WHERE datname IN (" + qlit(live) + ", " + qlit(in) + ") AND backend_type = 'client backend' AND pid <> pg_backend_pid()"
	q := "DO $fbx$ BEGIN IF EXISTS (SELECT 1 " + who + ") THEN RAISE EXCEPTION 'ferrybox-clients: %', (SELECT string_agg(DISTINCT coalesce(nullif(usename, ''), '?') || ' from ' || coalesce(host(client_addr), 'this server'), ', ') " + who + "); END IF; END $fbx$;\n" +
		"BEGIN;\nALTER DATABASE " + qident(live) + " RENAME TO " + qident(out) + ";\n" +
		"ALTER DATABASE " + qident(in) + " RENAME TO " + qident(live) + ";\nCOMMIT;\n"
	err := shell(ctx, orRun(p.q, p.r), p.t.Container, pgScript, []string{"swap", q}, nil, nil)
	if err != nil && strings.Contains(err.Error(), "ferrybox-clients: ") {
		_, who, _ := strings.Cut(err.Error(), "ferrybox-clients: ")
		return refuse("other clients are connected to the database (%s); close them and swap again", clip(firstLine(who)))
	}
	return err
}

func (p *pgDriver) swapped(ctx context.Context, in, out, _ string) (bool, error) {
	return byNames(ctx, p, in, out)
}

// byNames says whether a swap of whole databases took place: in is gone
// and out is there, or not.
func byNames(ctx context.Context, d driver, in, out string) (bool, error) {
	i, err := d.exists(ctx, in)
	if err != nil {
		return false, err
	}
	o, err := d.exists(ctx, out)
	if err != nil {
		return false, err
	}
	switch {
	case !i && o:
		return true, nil
	case i && !o:
		return false, nil
	}
	return false, fmt.Errorf("%s and %s are both there or both gone; look at the databases", in, out)
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}

func (p *pgDriver) drop(ctx context.Context, name, _ string) error {
	// A load cut off may have left its role.
	_, err := p.sql(ctx, "postgres", "DROP DATABASE "+qident(name)+";\nDROP ROLE IF EXISTS "+qident(loadRole(name))+";\n")
	return err
}
