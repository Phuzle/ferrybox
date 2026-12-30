package backup

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// The scan of SQL dumps is a first, friendly check: what keeps a dump
// inside its own database is the load, which runs as a user that has rights
// on the new database only (postgres.go, mysql.go). The scan reads the dump
// as the client would: strings, quoted names, comments, dollar quotes and a
// COPY's data are told apart, statements are split at their semicolons, and
// every statement is checked with its comments and string contents left
// out. A client command (a backslash outside strings) is refused wherever it
// is, but for those the dump tools write themselves.

// stmtKeep: text past it in a statement is not looked at (INSERT values).
const stmtKeep = 64 << 10

var (
	// pgStmtBadRE: statements that reach outside the database.
	pgStmtBadRE  = regexp.MustCompile(`(?i)^((CREATE|DROP|ALTER)\s+(DATABASE|ROLE|USER|GROUP|TABLESPACE|SUBSCRIPTION|SERVER|EVENT\s+TRIGGER|FOREIGN\s+DATA\s+WRAPPER|USER\s+MAPPING)\b|ALTER\s+SYSTEM\b|(SET|RESET)\s+((SESSION|LOCAL)\s+)?(ROLE|SESSION\s+AUTHORIZATION|SESSION_AUTHORIZATION)\b|LOAD\b|CHECKPOINT\b|VACUUM\b|REINDEX\s+(SYSTEM|DATABASE)\b)`)
	pgCopyStmtRE = regexp.MustCompile(`(?is)^COPY\s+[^;]*?\s+FROM\s+stdin\s*;$`)
	// pgGrantRoleRE: GRANT or REVOKE of a role (no ON).
	pgGrantRE    = regexp.MustCompile(`(?is)^(GRANT|REVOKE)\b`)
	pgOnRE       = regexp.MustCompile(`(?is)\sON\s`)
	pgExtRE      = regexp.MustCompile(`(?is)^CREATE\s+EXTENSION\s+(IF\s+NOT\s+EXISTS\s+)?("?)([a-z0-9_-]+)("?)(\s+WITH)?(\s+SCHEMA\s+("?)([a-z0-9_]+)("?))?(\s+VERSION\s+'')?\s*;$`)
	pgRestrictRE = regexp.MustCompile(`^\\(un)?restrict ([A-Za-z0-9]+)\s*$`)
	// pgStdStringsRE: how psql reads strings depends on it; pg_dump only
	// ever sets it on.
	pgStdStringsRE = regexp.MustCompile(`(?i)\bstandard_conforming_strings\b`)
	pgStdOnRE      = regexp.MustCompile(`(?i)^SET\s+(SESSION\s+)?standard_conforming_strings\s*(=|TO)\s*(on|true)\s*;$`)
	pgStdQuotedRE  = regexp.MustCompile(`(?i)^SET\s+(SESSION\s+)?standard_conforming_strings\s*(=|TO)\s*''\s*;$`)

	myStmtBadRE  = regexp.MustCompile(`(?i)^((USE|CONNECT|SOURCE|SYSTEM|DELIMITER)\b|(CREATE|DROP|ALTER)\s+(DATABASE|SCHEMA|USER|ROLE|SERVER|TABLESPACE|LOGFILE)\b|(GRANT|REVOKE|INSTALL|UNINSTALL|SHUTDOWN|KILL|FLUSH|RESET|PURGE|CHANGE\s+(MASTER|REPLICATION)|START\s+(SLAVE|REPLICA)|STOP\s+(SLAVE|REPLICA))\b|SET\s+(PASSWORD|GLOBAL|PERSIST|PERSIST_ONLY|DEFAULT\s+ROLE|ROLE)\b|SET\s+@@(GLOBAL|PERSIST)|LOAD\s+(DATA|XML|INDEX)\b|HANDLER\b|CALL\b)`)
	myIntoFileRE = regexp.MustCompile(`(?i)\bINTO\s+(OUT|DUMP)FILE\b|\bLOAD_FILE\s*\(`)
	// mySwapRE: what a MySQL swap cannot move (RENAME TABLE).
	mySwapRE = regexp.MustCompile("(?i)^CREATE\\s+(OR\\s+REPLACE\\s+)?((ALGORITHM\\s*=\\s*\\w+|DEFINER\\s*=\\s*\\S+|SQL\\s+SECURITY\\s+\\w+)\\s+)*(VIEW|TRIGGER|PROCEDURE|FUNCTION|EVENT|SEQUENCE)\\b|\\bWITH\\s+SYSTEM\\s+VERSIONING\\b")
	myGTIDRE = regexp.MustCompile(`(?i)\bGTID_PURGED\b|\bSQL_LOG_BIN\b`)
	myQualRE = regexp.MustCompile("`[^`]*`\\s*\\.\\s*`")
	// The line MariaDB's dump tool starts with: it puts the client in its
	// sandbox (no client commands), which is good.
	mySandboxRE = regexp.MustCompile(`^/\*M!999999\\- enable the sandbox mode \*/\s*$`)
)

// pgExtensions are the extensions a load may have: ferrybox makes them, as
// the server's superuser, before the load (the load's user cannot).
var pgExtensions = []string{"plpgsql", "pgcrypto", "uuid-ossp", "citext", "hstore", "pg_trgm", "btree_gin", "btree_gist", "unaccent", "fuzzystrmatch", "intarray", "ltree", "cube", "earthdistance", "tablefunc", "pg_stat_statements", "postgis", "vector"}

// sqlInfo is what the scan learned for the load.
type sqlInfo struct {
	// Restricted: the dump starts with pg_dump's own \restrict line.
	Restricted bool
	// Extensions the dump makes, and the schema each is made in.
	Extensions []string
	Schemas    map[string]string
	// Code: it makes functions, procedures or triggers.
	Code bool
}

// sqlLexer reads a dump byte by byte, as psql or mysql would.
type sqlLexer struct {
	kind string
	// schemas: the ones the dump made so far (CREATE SCHEMA).
	schemas []string
	r       *bufio.Reader
	line    int
	stmt    strings.Builder // the statement so far, without comments and string contents
	// atStart: nothing but blanks since the last statement ended.
	atStart bool
	info    sqlInfo
	key     string // pg's \restrict key
	stmts   int

	// psql ends a statement at a semicolon only outside parentheses and
	// outside a CREATE FUNCTION's BEGIN ATOMIC ... END (psqlscan.l).
	paren, begin int
	word         strings.Builder // the word being read
	words        int             // words read in the statement
	first        [4]byte         // the first letters of its first words
	strs         []string        // its strings (their start)
	// strStar: a string read in a MySQL comment the server runs had */.
	strStar bool

	// With out, the lexer passes the dump on as it reads it, without the
	// statements drop says (whole, as the lexer splits them) and without
	// pg_dump's own \restrict and \unrestrict lines: pgLoadFilter.
	out  io.Writer
	pend bytes.Buffer
	drop func(stmt string) bool
}

func scanSQL(kind string, r io.Reader) (sqlInfo, error) {
	l := &sqlLexer{kind: kind, r: bufio.NewReaderSize(r, 64<<10), line: 1, atStart: true}
	err := l.run()
	return l.info, err
}

func (l *sqlLexer) next() (byte, error) {
	b, err := l.r.ReadByte()
	if err != nil {
		return b, err
	}
	if b == '\n' {
		l.line++
	}
	if l.out != nil {
		l.pend.WriteByte(b)
		if l.pend.Len() > 1<<20 && !l.mayDrop() {
			return b, l.flush()
		}
	}
	return b, nil
}

// mayDrop: the statement being read may be one drop takes out (they start
// with ALTER or COMMENT), so it is kept until its end.
func (l *sqlLexer) mayDrop() bool {
	if l.drop == nil {
		return false
	}
	s := strings.ToUpper(strings.TrimSpace(l.stmt.String()))
	return s == "" || strings.HasPrefix(s, "ALTER") || strings.HasPrefix(s, "COMMENT") || len(s) < 7
}

// flush passes on what was read.
func (l *sqlLexer) flush() error {
	if l.out == nil || l.pend.Len() == 0 {
		return nil
	}
	_, err := l.out.Write(l.pend.Bytes())
	l.pend.Reset()
	return err
}

func (l *sqlLexer) peek() byte {
	p, err := l.r.Peek(1)
	if err != nil {
		return 0
	}
	return p[0]
}

func (l *sqlLexer) keep(s string) {
	if l.stmt.Len() < stmtKeep {
		l.stmt.WriteString(s)
	}
}

func (l *sqlLexer) bad(format string, a ...any) error {
	tool := "pg_dump"
	if l.kind == MySQL {
		tool = "mysqldump"
	}
	return refuse("line %d of the dump %s; a restore loads only what %s writes for one database", l.line, fmt.Sprintf(format, a...), tool)
}

// restOfLine reads to the end of the line, for a client command.
func (l *sqlLexer) restOfLine() (string, error) {
	s, err := l.r.ReadString('\n')
	if strings.HasSuffix(s, "\n") {
		l.line++
	}
	if l.out != nil {
		l.pend.WriteString(s)
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return strings.TrimRight(s, "\r\n"), err
}

func (l *sqlLexer) run() error {
	for {
		b, err := l.next()
		if err == io.EOF {
			l.endWord()
			if strings.TrimSpace(l.stmt.String()) != "" {
				return l.end(false)
			}
			return l.flush()
		}
		if err != nil {
			return err
		}
		if !isWord(b) || b == '$' {
			l.endWord()
		}
		switch {
		case b == '\\':
			if err := l.command(); err != nil {
				return err
			}
			continue
		case b == '\'':
			err = l.quoted('\'', l.kind == MySQL || l.escapeString())
			l.keep("''")
		case b == '"' && l.kind == MySQL:
			err = l.quoted('"', true)
			l.keep(`""`)
		case b == '"':
			err = l.ident('"')
		case b == '`' && l.kind == MySQL:
			err = l.ident('`')
		case b == '-' && l.peek() == '-':
			if l.kind == MySQL {
				// "--" is a comment only before a blank.
				l.next()
				if c := l.peek(); c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != 0 {
					l.keep("--")
					continue
				}
			}
			if _, err := l.restOfLine(); err != nil {
				return err
			}
			l.keep(" ")
			continue
		case b == '#' && l.kind == MySQL:
			if _, err := l.restOfLine(); err != nil {
				return err
			}
			l.keep(" ")
			continue
		case b == '/' && l.peek() == '*':
			l.next()
			if err := l.comment(); err != nil {
				return err
			}
			continue
		case b == '$' && l.kind == Postgres && !l.afterWord():
			err = l.dollar()
		case b == ';':
			l.keep(";")
			if l.kind == Postgres && (l.paren > 0 || l.begin > 0) {
				l.atStart = false
				continue
			}
			if err := l.end(true); err != nil {
				return err
			}
			continue
		default:
			if l.atStart && (b == ' ' || b == '\t' || b == '\n' || b == '\r') {
				continue
			}
			l.atStart = false
			l.keep(string(b))
			switch {
			case isWord(b) && b != '$':
				l.word.WriteByte(b)
			case b == '(' && l.kind == Postgres:
				l.paren++
			case b == ')' && l.paren > 0:
				l.paren--
			}
			continue
		}
		l.atStart = false
		if err != nil {
			return err
		}
	}
}

// escapeString: a PostgreSQL E'...' string, where backslashes escape.
func (l *sqlLexer) escapeString() bool {
	s := l.stmt.String()
	return len(s) > 0 && (s[len(s)-1] == 'E' || s[len(s)-1] == 'e') && (len(s) == 1 || !isWord(s[len(s)-2]))
}

// endWord ends the word being read, as psqlscan.l does: in a statement
// that starts CREATE [OR REPLACE] FUNCTION or PROCEDURE, and outside
// parentheses only, BEGIN opens a body that a semicolon does not end, CASE
// inside one opens one more, and END closes one.
func (l *sqlLexer) endWord() {
	if l.word.Len() == 0 {
		return
	}
	w := strings.ToLower(l.word.String())
	l.word.Reset()
	if w[0] >= '0' && w[0] <= '9' {
		return
	}
	switch w {
	case "create", "function", "procedure", "or", "replace":
		if l.words < len(l.first) {
			l.first[l.words] = w[0]
		}
	}
	l.words++
	f := l.first
	if f[0] != 'c' || !(f[1] == 'f' || f[1] == 'p' || f[1] == 'o' && f[2] == 'r' && (f[3] == 'f' || f[3] == 'p')) || l.paren > 0 {
		return
	}
	switch {
	case w == "begin":
		l.begin++
	case w == "case" && l.begin >= 1:
		l.begin++
	case w == "end" && l.begin > 0:
		l.begin--
	}
}

func (l *sqlLexer) afterWord() bool {
	s := l.stmt.String()
	return len(s) > 0 && isWord(s[len(s)-1])
}

func isWord(b byte) bool {
	return b == '_' || b == '$' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// quoted skips a string to its closing q (doubled q is one; with esc, a
// backslash escapes the next byte).
func (l *sqlLexer) quoted(q byte, esc bool) error {
	var sb strings.Builder
	var prev byte
	defer func() {
		if q == '\'' {
			l.strs = append(l.strs, strings.TrimSuffix(sb.String(), "'"))
		}
	}()
	for {
		b, err := l.next()
		if err != nil {
			return l.cut(err, "a string")
		}
		if sb.Len() < 256 {
			sb.WriteByte(b)
		}
		if prev == '*' && b == '/' {
			l.strStar = true
		}
		prev = b
		switch {
		case esc && b == '\\':
			c, err := l.next()
			if err != nil {
				return l.cut(err, "a string")
			}
			prev = c
		case b == q && l.peek() == q:
			l.next()
		case b == q:
			return nil
		}
	}
}

// ident keeps a quoted name.
func (l *sqlLexer) ident(q byte) error {
	var sb strings.Builder
	sb.WriteByte(q)
	for {
		b, err := l.next()
		if err != nil {
			return l.cut(err, "a quoted name")
		}
		sb.WriteByte(b)
		if b == '\\' && q == '`' {
			// The mariadb client takes it as an escape, the server not:
			// they would split the dump otherwise.
			return l.bad("has a backslash in a quoted name")
		}
		if b == '/' && strings.HasSuffix(sb.String(), "*/") {
			l.strStar = true
		}
		if b == q {
			if l.peek() == q {
				c, _ := l.next()
				sb.WriteByte(c)
				continue
			}
			l.keep(sb.String())
			return nil
		}
	}
}

// comment skips a /* */ comment (nested in PostgreSQL). A MySQL comment that
// starts with ! (or M!) and a version is SQL the server runs: its contents
// are read on, and its end is skipped where it comes.
func (l *sqlLexer) comment() error {
	if l.kind == MySQL {
		if p, _ := l.r.Peek(11); l.stmts == 0 && string(p) == `M!999999\- ` {
			rest, err := l.restOfLine()
			if err != nil || !mySandboxRE.MatchString("/*"+rest) {
				return errors.Join(l.bad("has a client command inside a comment the server runs"), err)
			}
			return nil
		}
		p, _ := l.r.Peek(2)
		if len(p) > 0 && (p[0] == '!' || len(p) > 1 && p[0] == 'M' && p[1] == '!') {
			if p[0] == 'M' {
				l.next()
			}
			l.next()
			for c := l.peek(); c >= '0' && c <= '9'; c = l.peek() {
				l.next()
			}
			l.keep(" ")
			return l.versioned()
		}
	}
	depth := 1
	for depth > 0 {
		b, err := l.next()
		if err != nil {
			return l.cut(err, "a comment")
		}
		switch {
		case b == '*' && l.peek() == '/':
			l.next()
			depth--
		case b == '/' && l.peek() == '*' && l.kind == Postgres:
			l.next()
			depth++
		}
	}
	l.keep(" ")
	return nil
}

// versioned reads a MySQL /*!NNNNN ... */ as SQL until its */.
func (l *sqlLexer) versioned() error {
	for {
		b, err := l.next()
		if err != nil {
			return l.cut(err, "a comment")
		}
		var e error
		switch {
		case b == '*' && l.peek() == '/':
			l.next()
			l.keep(" ")
			return nil
		case b == '\\':
			return l.bad("has a client command inside a comment the server runs")
		case b == '\'' || b == '"':
			l.strStar = false
			e = l.quoted(b, true)
			l.keep("''")
		case b == '`':
			l.strStar = false
			e = l.ident('`')
		case b == ';':
			l.keep(";")
			e = l.end(true)
		default:
			l.atStart = false
			l.keep(string(b))
		}
		if e == nil && l.strStar {
			// MySQL's own client ends a /*M! comment at the first */, the
			// server and MariaDB's client not.
			e = l.bad("has */ in a string inside a comment the server runs")
		}
		if e != nil {
			return e
		}
	}
}

// dollar skips a PostgreSQL $tag$ ... $tag$ string; a lone $ is kept.
func (l *sqlLexer) dollar() error {
	tag := "$"
	for {
		c := l.peek()
		if c == '$' {
			l.next()
			tag += "$"
			break
		}
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80 || (len(tag) > 1 && c >= '0' && c <= '9')) {
			l.keep(tag)
			return nil
		}
		l.next()
		tag += string(c)
	}
	// Find the closing tag.
	got := 0
	for got < len(tag) {
		b, err := l.next()
		if err != nil {
			return l.cut(err, "a $$ string")
		}
		switch {
		case b == tag[got]:
			got++
		case b == tag[0]:
			got = 1
		default:
			got = 0
		}
	}
	l.keep("''")
	return nil
}

// command is a backslash outside strings: a client command.
func (l *sqlLexer) command() error {
	rest, err := l.restOfLine()
	if err != nil {
		return err
	}
	line := `\` + rest
	if l.kind == Postgres && l.atStart && strings.TrimSpace(l.stmt.String()) == "" {
		if m := pgRestrictRE.FindStringSubmatch(line); m != nil {
			switch {
			case m[1] == "" && l.stmts == 0 && l.key == "":
				l.key, l.info.Restricted = m[2], true
				l.pend.Reset() // the load puts its own key
				return nil
			case m[1] == "un" && l.key != "" && m[2] == l.key:
				l.key = "-" // nothing may follow but blanks and comments
				l.pend.Reset()
				return nil
			}
		}
	}
	return l.bad("has a client command (%s)", clip(line))
}

func (l *sqlLexer) cut(err error, what string) error {
	if err == io.EOF {
		return l.bad("ends inside %s", what)
	}
	return err
}

// end checks the statement that ended (semi: at a semicolon).
func (l *sqlLexer) end(semi bool) error {
	l.endWord()
	s := strings.Join(strings.Fields(l.stmt.String()), " ")
	strs := l.strs
	l.stmt.Reset()
	l.atStart, l.paren, l.begin, l.words, l.first, l.strs = true, 0, 0, 0, [4]byte{}, nil
	if s == "" || s == ";" {
		return nil
	}
	if err := l.statement(s, semi, strs); err != nil {
		return err
	}
	if l.drop != nil && l.drop(s) {
		l.pend.Reset()
		return nil
	}
	return l.flush()
}

func (l *sqlLexer) statement(s string, semi bool, strs []string) error {
	l.stmts++
	if l.key == "-" {
		return l.bad("has more after pg_dump's end (%s)", clip(s))
	}
	if !semi {
		return l.bad("ends inside a statement (%s)", clip(s))
	}
	for _, str := range strs {
		str = strings.ToLower(str)
		switch {
		case l.kind == MySQL && strings.Contains(str, "no_backslash_escapes"):
			return l.bad("turns off backslash escapes (NO_BACKSLASH_ESCAPES), which changes how the rest is read")
		case l.kind == Postgres && strings.Contains(str, "standard_conforming_strings"):
			return l.bad("changes how strings are read (standard_conforming_strings)")
		}
	}
	if l.kind == Postgres {
		if pgStdStringsRE.MatchString(s) && !pgStdOnRE.MatchString(s) && !(pgStdQuotedRE.MatchString(s) && len(strs) == 1 && strings.EqualFold(strs[0], "on")) {
			return l.bad("changes how strings are read (standard_conforming_strings)")
		}
		return l.pgStatement(s)
	}
	if strings.Contains(strings.ToLower(s), "no_backslash_escapes") {
		return l.bad("turns off backslash escapes (NO_BACKSLASH_ESCAPES), which changes how the rest is read")
	}
	return l.myStatement(s)
}

var (
	pgCodeRE = regexp.MustCompile(`(?i)^CREATE\s+(OR\s+REPLACE\s+)?(CONSTRAINT\s+)?(FUNCTION|PROCEDURE|TRIGGER|AGGREGATE|OPERATOR|RULE)\b`)
	// pgWritesRE: a column default (or anything else of a table) that
	// calls a function which writes outside the row.
	pgWritesRE = regexp.MustCompile(`(?i)^(CREATE|ALTER)\s+(UNLOGGED\s+)?TABLE\b.*\b(lo_export|lo_import|lo_unlink|lo_put|lo_create|lo_creat|lo_from_bytea|pg_file_write|pg_file_rename|pg_file_unlink|pg_file_sync|dblink\w*|pg_logical_emit_message|pg_notify|set_config|setval|pg_terminate_backend|pg_cancel_backend|pg_reload_conf|pg_switch_wal|pg_create_restore_point|pg_advisory\w*)\s*\(`)
	// pgNeverRE: statements pg_dump never writes, which run code.
	pgNeverRE  = regexp.MustCompile(`(?i)^(DO|PREPARE|EXECUTE|CALL)\b`)
	pgSchemaRE = regexp.MustCompile(`(?i)^CREATE\s+SCHEMA\s+("?)([a-z0-9_]+)("?)\s*;$`)
)

// pgMadeSchema gives the schema a CREATE SCHEMA statement makes ("" for
// another statement).
func pgMadeSchema(s string) string {
	if m := pgSchemaRE.FindStringSubmatch(s); m != nil && m[1] == m[3] {
		return m[2]
	}
	return ""
}

func (l *sqlLexer) pgStatement(s string) error {
	if pgCodeRE.MatchString(s) || pgWritesRE.MatchString(s) {
		l.info.Code = true
	}
	if n := pgMadeSchema(s); n != "" {
		l.schemas = append(l.schemas, n)
	}
	switch {
	case pgNeverRE.MatchString(s):
		return l.bad("has a statement pg_dump never writes, which runs code (%s)", clip(s))
	case pgStmtBadRE.MatchString(s):
		return l.bad("reaches outside its own database (%s)", clip(s))
	case pgGrantRE.MatchString(s) && !pgOnRE.MatchString(s):
		return l.bad("grants a role (%s)", clip(s))
	case strings.HasPrefix(strings.ToUpper(s), "COPY"):
		if !pgCopyStmtRE.MatchString(s) || strings.Contains(strings.ToUpper(s), " PROGRAM") {
			return l.bad("has a COPY that is not of the dump's own data (%s)", clip(s))
		}
		return l.copyData()
	case strings.HasPrefix(strings.ToUpper(s), "CREATE EXTENSION"):
		m := pgExtRE.FindStringSubmatch(s)
		if m == nil || !slices.Contains(pgExtensions, m[3]) || m[8] != "" && m[8] != "public" && m[8] != "pg_catalog" && !slices.Contains(l.schemas, m[8]) {
			return l.bad("makes an extension a restore does not make (%s); restore it by hand", clip(s))
		}
		if !slices.Contains(l.info.Extensions, m[3]) {
			l.info.Extensions = append(l.info.Extensions, m[3])
			if m[8] != "" {
				if l.info.Schemas == nil {
					l.info.Schemas = map[string]string{}
				}
				l.info.Schemas[m[3]] = m[8]
			}
		}
	}
	return nil
}

// copyData skips a COPY's data: its lines up to \. alone. The COPY must
// end its line.
func (l *sqlLexer) copyData() error {
	rest, err := l.restOfLine()
	if err != nil {
		return err
	}
	if strings.TrimSpace(rest) != "" {
		return l.bad("has more on the line of a COPY")
	}
	if err := l.flush(); err != nil {
		return err
	}
	for {
		line, err := l.r.ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if strings.HasSuffix(line, "\n") {
			l.line++
		}
		if l.out != nil {
			if _, werr := io.WriteString(l.out, line); werr != nil {
				return werr
			}
		}
		if strings.TrimRight(line, "\r\n") == `\.` {
			return nil
		}
		if err == io.EOF {
			return l.bad("ends inside a COPY's data")
		}
	}
}

func (l *sqlLexer) myStatement(s string) error {
	switch {
	case myGTIDRE.MatchString(s):
		return l.bad("sets the server's GTIDs, which needs more rights than a restore has; make the dump with --set-gtid-purged=OFF")
	case mySwapRE.MatchString(s):
		return l.bad("has views, triggers, routines, events, sequences or versioned tables, which a swap cannot move; restore it by hand")
	case myStmtBadRE.MatchString(s), myIntoFileRE.MatchString(s):
		return l.bad("reaches outside its own database (%s)", clip(s))
	case myQualRE.MatchString(s):
		return l.bad("names another database's table (%s)", clip(s))
	}
	return nil
}
