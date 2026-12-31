package backup

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// pgScript runs psql through the local socket: as the server's superuser,
// or (load, sqlas) as a restore's own role whose password is the first line
// of stdin. Every session reads names in pg_catalog only, unless it sets
// its own search_path: a restored database's functions never stand in for
// the server's own.
const pgScript = prelude + `command -v psql >/dev/null 2>&1 || fail "psql is not in the container"
if [ -z "${PGUSER-}" ]; then first POSTGRES_USER POSTGRESQL_USERNAME; PGUSER=${v:-postgres}; fi
export PGUSER
if [ -z "${PGPASSWORD-}" ]; then first POSTGRES_PASSWORD POSTGRESQL_PASSWORD; if [ -n "$v" ]; then export PGPASSWORD="$v"; fi; fi
export PGOPTIONS="-c search_path=pg_catalog,pg_temp"
case $1 in
sql) exec psql -X -q -A -t -F "$(printf '\t')" -v ON_ERROR_STOP=1 --no-password -d "$2" ;;
sqlas) IFS= read -r p; export PGPASSWORD="$p"
  exec psql -X -q -A -t -F "$(printf '\t')" -v ON_ERROR_STOP=1 --no-password -U "$3" -d "$2" ;;
load) IFS= read -r p; export PGPASSWORD="$p"
  exec psql -X -q -v ON_ERROR_STOP=1 --single-transaction --no-password -U "$3" -d "$2" -o /dev/null ;;
tool) psql --version ;;
swap) if [ -n "${3-}" ]; then
    psql -X -q -v ON_ERROR_STOP=1 --no-password -d "$4" -c "$3" >/dev/null || exit 1
    psql -X -q -v ON_ERROR_STOP=1 --no-password -d postgres -c "$5" >/dev/null || exit 1
  fi
  i=0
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
	r    Runner
	q    Runner // swaps
	t    Target
	user string // in the container (execUser)
}

func (p *pgDriver) as(ctx context.Context) (string, error) {
	if p.user == "" {
		u, err := execUser(ctx, p.r, p.t.Container, "postgres")
		if err != nil {
			return "", err
		}
		p.user = u
	}
	return p.user, nil
}

func (p *pgDriver) run(ctx context.Context, op, db string, stdin io.Reader, more ...string) (string, error) {
	return p.runWith(ctx, p.r, op, db, stdin, more...)
}

func (p *pgDriver) runWith(ctx context.Context, r Runner, op, db string, stdin io.Reader, more ...string) (string, error) {
	u, err := p.as(ctx)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	err = shellAs(ctx, r, u, p.t.Container, pgScript, append([]string{op, db}, more...), stdin, &out)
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

// otherOwners lists the roles other than the database's owner that own
// tables, views or sequences of the one in use: after a swap all of the
// restored one is the database owner's, so those roles may get "permission
// denied". The plan says so before the yes.
func (p *pgDriver) otherOwners(ctx context.Context) ([]string, string, error) {
	owner, err := p.owner(ctx)
	if err != nil {
		return nil, "", err
	}
	rows, err := p.sql(ctx, p.t.Database, `SET default_transaction_read_only = on;
SELECT DISTINCT pg_catalog.pg_get_userbyid(c.relowner) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid OPERATOR(pg_catalog.=) c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%'
  AND c.relowner OPERATOR(pg_catalog.<>) (SELECT datdba FROM pg_catalog.pg_database WHERE datname OPERATOR(pg_catalog.=) pg_catalog.current_database())
ORDER BY 1;
`)
	var l []string
	for _, r := range rows {
		if len(r) > 0 && r[0] != "" {
			l = append(l, r[0])
		}
	}
	return l, owner, err
}

// notCopied names the settings (ALTER DATABASE SET) of the database in use
// and who may connect to it when not everyone may. Never a setting's value:
// some apps keep a secret in one.
func (p *pgDriver) notCopied(ctx context.Context) (string, error) {
	db := "(SELECT oid FROM pg_database WHERE datname = " + qlit(p.t.Database) + ")"
	rows, err := p.sql(ctx, "postgres", `SET default_transaction_read_only = on;
SELECT DISTINCT 'setting', split_part(c, '=', 1) || CASE WHEN s.setrole = 0 THEN '' ELSE ' for ' || pg_get_userbyid(s.setrole)::text END
FROM pg_db_role_setting s, unnest(s.setconfig) c WHERE s.setdatabase = `+db+` ORDER BY 2;
SELECT DISTINCT 'connect', CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE pg_get_userbyid(a.grantee)::text END
FROM pg_database d, aclexplode(d.datacl) a WHERE d.oid = `+db+` AND a.privilege_type = 'CONNECT' ORDER BY 2;
SELECT 'closed', '' FROM pg_database d WHERE d.oid = `+db+` AND d.datacl IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM aclexplode(d.datacl) a WHERE a.grantee = 0 AND a.privilege_type = 'CONNECT');
`)
	if err != nil {
		return "", err
	}
	var settings, who []string
	closed := false
	for _, r := range rows {
		switch {
		case r[0] == "closed":
			closed = true
		case len(r) == 2 && r[0] == "setting":
			settings = append(settings, clip(r[1]))
		case len(r) == 2 && r[0] == "connect":
			who = append(who, clip(r[1]))
		}
	}
	var out []string
	if len(settings) > 0 {
		out = append(out, "The settings of "+p.t.Database+" are not in a backup: after the swap, set them again ("+strings.Join(settings, ", ")+").")
	}
	if closed {
		s := "Only some users may connect to " + p.t.Database + " now. After the swap every user of this server may, until you take that away again"
		if len(who) > 0 {
			s += " and let only these in: " + strings.Join(who, ", ")
		}
		out = append(out, s+".")
	}
	return strings.Join(out, " "), nil
}

// loadRole is the user a load into name runs as, made for it and removed
// after it.
func loadRole(name string) string { return "fbx_load_" + name[max(0, len(name)-8):] }

// load runs the dump as a role made for it: no superuser, owner of the new
// database only, with psql in its restricted mode (no client commands) under
// a key of ferrybox's own, which the dump can't know. The extensions the
// dump makes are made first, as the superuser, from a short list (the scan
// refuses others); the dump's own OWNER TO statements are left out. The
// role keeps what it made until the swap (pgDriver.swap gives it to the
// owner of the one in use): nothing of the restored database runs as the
// superuser before.
func (p *pgDriver) load(ctx context.Context, name string, d Dump, dump io.Reader) error {
	tool, err := p.tool(ctx)
	if err != nil {
		return err
	}
	if !psqlRestricts(tool) {
		return errNoRestrict(tool)
	}
	role, pw := loadRole(name), randomHex(16)
	q := "DROP ROLE IF EXISTS " + qident(role) + ";\nCREATE ROLE " + qident(role) + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION BYPASSRLS PASSWORD " + qlit(pw) + ";\n" +
		"ALTER DATABASE " + qident(name) + " OWNER TO " + qident(role) + ";\n"
	if _, err := p.sql(ctx, "postgres", q); err != nil {
		return err
	}
	var ext strings.Builder
	var made []string // schemas of the dump's own that extensions go into
	for _, e := range d.Extensions {
		// In the schema the dump names, else public: the session's
		// search_path is pg_catalog, where it would land otherwise.
		schema := d.ExtensionSchemas[e]
		if schema == "" {
			schema = "public"
			if e == "plpgsql" {
				schema = "pg_catalog"
			}
		}
		if schema != "public" && schema != "pg_catalog" && !slices.Contains(made, schema) {
			// Made here first, as the role's (the dump's CREATE SCHEMA is
			// left out of the load).
			made = append(made, schema)
			ext.WriteString("CREATE SCHEMA " + qident(schema) + " AUTHORIZATION " + qident(role) + ";\n")
		}
		ext.WriteString("CREATE EXTENSION IF NOT EXISTS " + qident(e) + " WITH SCHEMA " + qident(schema) + ";\n")
	}
	if ext.Len() > 0 { // the database is empty yet
		if _, err := p.sql(ctx, name, ext.String()); err != nil {
			return err
		}
	}
	src := pgLoadFilter(dump, made...)
	defer src.CloseWithError(errors.New("stopped"))
	in := io.MultiReader(strings.NewReader(pw+"\n\\restrict "+randomHex(16)+"\n"), src)
	_, err = p.run(ctx, "load", name, in, role)
	_, err2 := p.sql(context.WithoutCancel(ctx), "postgres", "ALTER ROLE "+qident(role)+" NOLOGIN PASSWORD NULL;\n")
	return errors.Join(err, err2)
}

// errNoRestrict: a psql without \restrict runs what a dump's client
// commands say.
func errNoRestrict(tool string) error {
	return refuse("psql here is %s, which can't keep a dump from running commands in the container; use a PostgreSQL image of 18, 17.6, 16.10, 15.14, 14.19, 13.22 or later and restore again", tool)
}

// asRole runs query in name as its load role (a new password each time,
// set by the superuser, which runs nothing of name for it).
func (p *pgDriver) asRole(ctx context.Context, name, query string) ([][]string, error) {
	role, pw := loadRole(name), randomHex(16)
	if _, err := p.sql(ctx, "postgres", "ALTER ROLE "+qident(role)+" LOGIN PASSWORD "+qlit(pw)+";\n"); err != nil {
		return nil, err
	}
	out, err := p.run(ctx, "sqlas", name, strings.NewReader(pw+"\n"+query), role)
	// Nobody logs in as it until it is used again.
	_, err2 := p.sql(context.WithoutCancel(ctx), "postgres", "ALTER ROLE "+qident(role)+" NOLOGIN PASSWORD NULL;\n")
	return tsv(out), errors.Join(err, err2)
}

// handOver is what gives name's load role's objects to the owner of the one
// in use and removes the role: SQL in name, then SQL in postgres; both ""
// when there is no such role (a database swapped before). The swap command
// runs them, under the host's lock after its owner check.
func (p *pgDriver) handOver(ctx context.Context, name string) (inName, inPostgres string, err error) {
	role := loadRole(name)
	rows, err := p.sql(ctx, "postgres", "SELECT 1 FROM pg_roles WHERE rolname = "+qlit(role)+";\n")
	if err != nil || len(rows) == 0 {
		return "", "", err
	}
	owner, err := p.owner(ctx)
	if err != nil {
		return "", "", err
	}
	return "REASSIGN OWNED BY " + qident(role) + " TO " + qident(owner) + ";\nDROP OWNED BY " + qident(role) + ";\n",
		"ALTER DATABASE " + qident(name) + " OWNER TO " + qident(owner) + ";\nDROP ROLE " + qident(role) + ";\n", nil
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

// pgOwnerRE: statements of pg_dump's that a load's user cannot run and
// needs not: the owner of each object, the comment of an extension. They are
// matched as the scan writes a statement (one line, string contents left
// out), in pg_dump's own capitals.
var pgOwnerRE = regexp.MustCompile(`^(ALTER [A-Z ]+ .* OWNER TO ("([^"]|"")+"|[^ ;"]+)|COMMENT ON EXTENSION .*);$`)

// pgLoadFilter passes a dump on as the scan reads it, without pgOwnerRE's
// statements (whole) and without pg_dump's own \restrict and \unrestrict
// lines: the load puts ferrybox's own key first. What psql gets is what the
// scan checked. A dump the scan refuses ends the reader with the error.
// Close it when the load ends. made are schemas the load made already:
// their CREATE SCHEMA is left out too.
func pgLoadFilter(r io.Reader, made ...string) *io.PipeReader {
	pr, pw := io.Pipe()
	drop := func(s string) bool {
		return pgOwnerRE.MatchString(s) || slices.Contains(made, pgMadeSchema(s))
	}
	go func() {
		l := &sqlLexer{kind: Postgres, r: bufio.NewReaderSize(r, 64<<10), line: 1, atStart: true, out: pw, drop: drop}
		pw.CloseWithError(l.run())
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

// pgLook lists a new restore's tables with their rows, run as its own role:
// counted for tables up to exactUpTo, else the planner's estimate. A
// partitioned table is counted with its parts (which are not listed); a
// table of the old kind of inheritance without its children. Every name is
// pg_catalog's.
const pgLook = `SET search_path = pg_catalog, pg_temp;
SELECT pg_catalog.regexp_replace(n.nspname OPERATOR(pg_catalog.||) '.' OPERATOR(pg_catalog.||) c.relname, '[\t\r\n]', ' ', 'g'),
  CASE WHEN t.size OPERATOR(pg_catalog.<=) %d
    THEN (pg_catalog.xpath('/row/c/text()', pg_catalog.query_to_xml(pg_catalog.format('SELECT pg_catalog.count(*) AS c FROM %%I.%%I%%s', n.nspname, c.relname,
      CASE WHEN c.relkind OPERATOR(pg_catalog.=) 'r' THEN ' WHERE tableoid OPERATOR(pg_catalog.=) ' OPERATOR(pg_catalog.||) c.oid::pg_catalog.text ELSE '' END), false, true, '')))[1]::pg_catalog.text::pg_catalog.int8
    ELSE t.rows END,
  t.total
` + pgLookFrom

// pgLookLive is the look at the database in use: the planner's estimates
// only. A count would run what an index or a policy of an earlier restore
// calls, as the superuser.
const pgLookLive = `SET search_path = pg_catalog, pg_temp;
SELECT pg_catalog.regexp_replace(n.nspname OPERATOR(pg_catalog.||) '.' OPERATOR(pg_catalog.||) c.relname, '[\t\r\n]', ' ', 'g'), t.rows, t.total
` + pgLookFrom

// pgLookFrom: a table's size, estimate and total size; a partitioned one's
// are the sums of its leaves.
const pgLookFrom = `FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid OPERATOR(pg_catalog.=) c.relnamespace,
LATERAL (SELECT pg_catalog.sum(pg_catalog.pg_relation_size(x.oid))::pg_catalog.int8 AS size,
    -- reltuples -1: never counted (not known, not 0).
    COALESCE(CASE WHEN pg_catalog.bool_or(x.reltuples OPERATOR(pg_catalog.<) 0) THEN -1 ELSE pg_catalog.sum(x.reltuples) END, 0)::pg_catalog.int8 AS rows,
    pg_catalog.sum(pg_catalog.pg_total_relation_size(x.oid))::pg_catalog.int8 AS total
  FROM pg_catalog.pg_class x
  WHERE x.oid OPERATOR(pg_catalog.=) c.oid AND c.relkind OPERATOR(pg_catalog.=) 'r'
     OR x.oid IN (SELECT relid FROM pg_catalog.pg_partition_tree(c.oid) WHERE isleaf) AND c.relkind OPERATOR(pg_catalog.<>) 'r') t
WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition
  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%%'
ORDER BY 1;
SELECT 'size', pg_catalog.pg_database_size(pg_catalog.current_database());
`

func (p *pgDriver) look(ctx context.Context, name string, fresh bool) (Look, error) {
	var rows [][]string
	var err error
	if fresh {
		// A new restore: as its own role, which is all that runs there.
		rows, err = p.asRole(ctx, name, "SET search_path = pg_catalog, pg_temp;\nSET statement_timeout = '10min';\nANALYZE;\n"+fmt.Sprintf(pgLook, exactUpTo))
	} else {
		// The one in use is only read, and nothing of it runs.
		rows, err = p.sql(ctx, name, "SET default_transaction_read_only = on;\nSET statement_timeout = '60s';\n"+pgLookLive)
	}
	if err != nil {
		return Look{}, err
	}
	l := Look{About: !fresh}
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
	// A restore's own role gives it to the owner first (only now: nothing
	// of it ran as anyone more before), in the swap's own command.
	hoIn, hoPG, err := p.handOver(ctx, in)
	if err != nil {
		return err
	}
	// The app is stopped (quietRunner). Another client still connected to
	// either refuses the swap: it would write to the wrong one. Both
	// renames are one transaction, so either both happen or neither; a
	// session of the server's own (autovacuum) makes it fail, and it is
	// tried again for a while.
	who := "FROM pg_stat_activity WHERE datname IN (" + qlit(live) + ", " + qlit(in) + ") AND backend_type = 'client backend' AND pid <> pg_backend_pid()"
	q := "DO $fbx$ BEGIN IF EXISTS (SELECT 1 " + who + ") THEN RAISE EXCEPTION 'ferrybox-clients: %', (SELECT string_agg(DISTINCT coalesce(nullif(usename, ''), '?') || ' from ' || coalesce(host(client_addr), 'this server'), ', ') " + who + "); END IF; END $fbx$;\n" +
		"BEGIN;\nALTER DATABASE " + qident(live) + " RENAME TO " + qident(out) + ";\n" +
		"ALTER DATABASE " + qident(in) + " RENAME TO " + qident(live) + ";\nCOMMIT;\n"
	_, err = p.runWith(ctx, orRun(p.q, p.r), "swap", q, nil, hoIn, in, hoPG)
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
