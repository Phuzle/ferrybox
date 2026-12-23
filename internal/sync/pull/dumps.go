package pull

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	clientjs "github.com/Phuzle/ferrybox/clients/js"
)

// Database dumps the daemon runs itself (stream mode). The scripts and the
// guard are the client's own, generated from its TypeScript
// (clients/js/scripts/gen-dumps.mjs). What is repeated here in Go, the
// options' checks, the scripts' arguments and the checks of a dump, is held to the
// client's by the vectors in testdata/dumps.json.

var dumpScripts = func() (d struct {
	Guard   string            `json:"guard"`
	Scripts map[string]string `json:"scripts"`
}) {
	if err := json.Unmarshal(clientjs.Dumps, &d); err != nil {
		panic("clients/js/pull/dumps.json: " + err.Error())
	}
	return d
}()

// Database kinds of a Source.
const (
	KindPostgres = "postgres"
	KindMySQL    = "mysql"
	KindMongoDB  = "mongodb"
	KindRedis    = "redis"
)

func isDatabase(kind string) bool { _, ok := dumpScripts.Scripts[kind]; return ok }

var (
	envNameRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	passwordRE = regexp.MustCompile(`(?i)\bpassword\s*=`)
)

// checkDatabase is checkOptions in databases.ts, and stricter with user and
// host, which are shown in commands and pages. It says which option is
// wrong, never its value: a pasted URL holds a password.
func checkDatabase(s Source) error {
	if (s.Kind == KindPostgres || s.Kind == KindMySQL) && s.Database == "" {
		return errors.New("name the database to dump")
	}
	for what, v := range map[string]string{"database": s.Database, "user": s.User, "host": s.Host} {
		if strings.ContainsAny(v, "\x00\r\n") {
			return fmt.Errorf("the %s has characters it cannot have", what)
		}
		if strings.Contains(v, "://") || passwordRE.MatchString(v) {
			return fmt.Errorf("the %s looks like a connection string; give the plain name, and the password through an environment variable", what)
		}
	}
	if strings.ContainsAny(s.User, ":@") {
		return errors.New("the user cannot have a : or @; give the plain name, and the password through an environment variable")
	}
	if strings.Contains(s.Host, "@") {
		return errors.New("the host cannot have an @; give the plain name or address, and the user and password on their own")
	}
	if strings.HasPrefix(s.Host, "-") || strings.HasPrefix(s.User, "-") {
		return errors.New("the host or user cannot start with a dash")
	}
	if s.Port < 0 || s.Port > 65535 {
		return errors.New("the port is not a port number")
	}
	for _, v := range []string{s.PasswordEnv, s.URIEnv} {
		if v != "" && !envNameRE.MatchString(v) {
			return errors.New("give the name of an environment variable, not a password or a URL")
		}
	}
	if s.Tool != "" && (s.Kind != KindMySQL || s.Tool != "mysqldump" && s.Tool != "mariadb-dump") {
		return errors.New("the tool is mysqldump or mariadb-dump, for a mysql source")
	}
	if s.Kind != KindMongoDB && (s.URIEnv != "" || s.Oplog) {
		return errors.New("a URI variable and oplog are for mongodb only")
	}
	if s.URIEnv != "" && (s.Host != "" || s.Port != 0 || s.User != "" || s.PasswordEnv != "") {
		return errors.New("a URI variable replaces host, port, user and password variable; give one or the other")
	}
	if s.Oplog && s.Database != "" {
		return errors.New("oplog works only for every database at once: leave the database out")
	}
	if s.Kind == KindRedis && s.Database != "" {
		return errors.New("a redis dump is the whole server: leave the database out")
	}
	if strings.Contains(s.Database, "/") {
		return errors.New("the database's name cannot have a /, as its dump is a file of that name")
	}
	return nil
}

// dumpFile is databaseFilename.
func dumpFile(s Source) string {
	switch s.Kind {
	case KindMongoDB:
		if s.Database == "" {
			return "all.archive"
		}
		return s.Database + ".archive"
	case KindRedis:
		return "dump.rdb"
	}
	return s.Database + ".sql"
}

// dumpArgs are the arguments databaseCommand gives a kind's script.
func dumpArgs(s Source) []string {
	port := ""
	if s.Port != 0 {
		port = strconv.Itoa(s.Port)
	}
	conn := []string{s.User, s.Host, port, s.PasswordEnv}
	switch s.Kind {
	case KindRedis:
		return conn
	case KindMySQL:
		return append(append([]string{s.Database}, conn...), s.Tool)
	case KindMongoDB:
		oplog := ""
		if s.Oplog {
			oplog = "1"
		}
		return append(append([]string{s.Database}, conn...), s.URIEnv, oplog)
	}
	return append([]string{s.Database}, conn...)
}

// dumpError is a dump that must not be kept. code is the CommandError's in
// the client.
type dumpError struct{ code, msg string }

func (e *dumpError) Error() string { return e.msg }

const (
	dumpIncomplete = "DUMP_INCOMPLETE"
	dumpEmpty      = "DUMP_EMPTY"
	dumpToolOld    = "TOOL_TOO_OLD"
)

func incomplete(kind string) error {
	return &dumpError{dumpIncomplete, fmt.Sprintf("the %s dump ends too early; nothing was backed up", kind)}
}

func toolOld(tool, toolVersion, server, serverVersion string) error {
	return &dumpError{dumpToolOld, fmt.Sprintf("%s %s is older than the %s server (%s), so its dump could be wrong or incomplete; use the one in the database's own container, or update it",
		tool, toolVersion, server, serverVersion)}
}

// dumpHold is how much of a dump is held back until it is known to be whole.
const dumpHold = 4096

// dumpReader is checkDump: it passes a dump through and checks its start and
// end. Its error, if any, comes in place of the dump's last bytes, so a dump
// that is not whole is never read to its end.
type dumpReader struct {
	r       io.Reader
	kind    string
	warn    func(string)
	held    []byte
	started bool
	err     error // once set, held is what may still be given out
}

func (d *dumpReader) Read(p []byte) (int, error) {
	for d.err == nil && len(d.held) <= dumpHold {
		n := len(d.held)
		if cap(d.held)-n < 64<<10 {
			d.held = append(make([]byte, 0, 256<<10), d.held...)
		}
		m, err := d.r.Read(d.held[n:cap(d.held)])
		d.held = d.held[:n+m]
		if err == nil {
			continue
		}
		if err == io.EOF {
			if err = d.head(); err == nil {
				d.held, err = dumpTail(d.kind, d.held)
			}
		}
		if err == nil {
			err = io.EOF
		} else {
			d.held = nil
		}
		d.err = err
	}
	if d.err != nil {
		if len(d.held) == 0 {
			return 0, d.err
		}
		n := copy(p, d.held)
		d.held = d.held[n:]
		return n, nil
	}
	if err := d.head(); err != nil {
		d.held, d.err = nil, err
		return 0, err
	}
	n := copy(p, d.held[:len(d.held)-dumpHold])
	d.held = d.held[n:]
	return n, nil
}

var (
	mysqlToolRE   = regexp.MustCompile(`(?m)^-- (?:MySQL|MariaDB) dump [\d.]+(?:-|\s+Distrib )(\d+)\.(\d+)[^\n]*`)
	mysqlServerRE = regexp.MustCompile(`(?m)^-- Server version\s+(?:5\.5\.5-)?(\d+)\.(\d+)[^\n]*`)
	mysqlEndRE    = regexp.MustCompile(`\n-- Dump completed[^\n]*\n\z`)
	redisMarkRE   = regexp.MustCompile(`^[0-9a-f]{40}\z`)
)

func (d *dumpReader) head() error {
	if d.started {
		return nil
	}
	d.started = true
	head := d.held
	switch d.kind {
	case KindMySQL:
		tool, server := mysqlToolRE.FindSubmatch(head), mysqlServerRE.FindSubmatch(head)
		if tool == nil || server == nil {
			return nil
		}
		vendor := func(maria bool) string {
			if maria {
				return "MariaDB"
			}
			return "MySQL"
		}
		toolMaria, serverMaria := bytes.Contains(tool[0], []byte("MariaDB")), bytes.Contains(bytes.ToLower(server[0]), []byte("mariadb"))
		num := func(b []byte) int { n, _ := strconv.Atoi(string(b)); return n }
		if toolMaria != serverMaria {
			if d.warn != nil {
				d.warn(fmt.Sprintf("dumped a %s server with %s's dump tool; use the server's own tool to be sure it loads back", vendor(serverMaria), vendor(toolMaria)))
			}
		} else if num(tool[1]) < num(server[1]) || num(tool[1]) == num(server[1]) && num(tool[2]) < num(server[2]) {
			name := "mysqldump"
			if toolMaria {
				name = "mariadb-dump"
			}
			return toolOld(name, string(tool[1])+"."+string(tool[2]), vendor(serverMaria), string(server[1])+"."+string(server[2]))
		}
	case KindRedis:
		if !bytes.HasPrefix(head, []byte("REDIS")) {
			return incomplete(d.kind)
		}
	case KindMongoDB:
		if len(head) < 8 {
			return nil // dumpTail refuses it
		}
		if binary.LittleEndian.Uint32(head) != 0x8199e26d {
			return incomplete(d.kind)
		}
		next := 4 + int64(int32(binary.LittleEndian.Uint32(head[4:])))
		if next >= 0 && next+4 <= int64(len(head)) && binary.LittleEndian.Uint32(head[next:]) == 0xffffffff {
			return &dumpError{dumpEmpty, "the mongodb dump holds no collections: the database does not exist or is empty"}
		}
	}
	return nil
}

// dumpTail returns the bytes of tail that belong to the dump, or an error if
// it has no proper end.
func dumpTail(kind string, tail []byte) ([]byte, error) {
	n := len(tail)
	switch kind {
	case KindPostgres:
		if bytes.Contains(tail, []byte("\n-- PostgreSQL database dump complete\n")) {
			return tail, nil
		}
	case KindMySQL:
		if mysqlEndRE.Match(tail) {
			return tail, nil
		}
	case KindMongoDB:
		if n >= 4 && binary.LittleEndian.Uint32(tail[n-4:]) == 0xffffffff {
			return tail, nil
		}
	case KindRedis:
		// Writing to stdout, redis-cli adds the 40 hex digits the server
		// marks the end with.
		if n >= 49 && tail[n-49] == 0xff && redisMarkRE.Match(tail[n-40:]) {
			return tail[:n-40], nil
		}
		if n >= 9 && tail[n-9] == 0xff {
			return tail, nil
		}
	}
	return nil, incomplete(kind)
}

var pgVersionsRE = regexp.MustCompile(`server version: (\S+?);? .*?pg_dump version: (\S+)`)

// explainDump turns a dump tool's failure into one that names the fix, as
// explain in databases.ts does. text is what it printed, on one line.
func explainDump(s Source, exit int, text string) *Error {
	if exit == 127 && strings.Contains(text, "ferrybox: tool missing") {
		tool := map[string]string{KindPostgres: "pg_dump", KindMySQL: "mysqldump or mariadb-dump", KindMongoDB: "mongodump", KindRedis: "redis-cli"}[s.Kind]
		if s.Tool != "" {
			tool = s.Tool
		}
		return failure(CodeConfig, "source %s: %s is not installed there; name the container the database runs in, or install the database's client tools", s.Name, tool)
	}
	if m := pgVersionsRE.FindStringSubmatch(text); s.Kind == KindPostgres && m != nil {
		return failure(CodeConfig, "source %s: %v", s.Name, toolOld("pg_dump", m[2], "PostgreSQL", m[1]))
	}
	hint := ""
	switch {
	case s.Kind == KindMySQL && strings.Contains(strings.ToLower(text), "column_statistics"):
		hint = " (this is MySQL's mysqldump against a MariaDB or older MySQL server: use the server's own dump tool)"
	case s.Kind == KindRedis && strings.Contains(text, "NOAUTH"):
		hint = " (the server wants a password: name the variable that holds it)"
	}
	return failure(CodeClient, "source %s: the %s dump failed (status %d): %s%s", s.Name, s.Kind, exit, clean(text, 400), hint)
}
