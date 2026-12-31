// Package sqlitecheck looks into SQLite databases that nobody vouches for:
// ones that came out of a backup. Run starts a new process of this same
// program (Main) for each database, which opens it read-only, checks it and
// counts its tables' rows. The process has limits on time, memory and
// files, cannot write a file, and answers with names and numbers only.
package sqlitecheck

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Command is the hidden command that must call Main.
const Command = "__check-sqlite"

// version goes with both messages: an upgrade can replace the program
// under a daemon that still runs the old one.
const version = 1

const (
	// MaxTables is how many tables are counted and listed.
	MaxTables = 500
	// MaxProblems is how many problems a database's check lists.
	MaxProblems = 10
	// MaxName is the longest name shown, in runes.
	MaxName = 200
	// maxTableName is the longest name of a table that is counted, in bytes.
	maxTableName = 4096
)

// Statuses of a Report.
const (
	OK      = "ok"
	Damaged = "damaged" // or not a database at all
	// Unchecked: it opens and its tables were counted, but SQLite here
	// cannot check it: it needs a sort order only its app has.
	Unchecked = "unchecked"
)

// Checks of a Report.
const (
	// Full is PRAGMA integrity_check: the structure, and that indexes match
	// their tables. SQLite does not look at CHECK constraints in a file it
	// opens read-only.
	Full  = "full"
	Quick = "quick" // PRAGMA quick_check: indexes were not compared
)

// Report is what the process says of a database.
type Report struct {
	V          int      `json:"v"`
	Status     string   `json:"status"`
	Check      string   `json:"check"`
	Problems   []string `json:"problems"`
	Tables     []Table  `json:"tables"`
	TableCount int      `json:"tableCount"`
}

// Table is one table. Rows is nil when it was not counted, and Virtual says
// that this is because it is a virtual one.
type Table struct {
	Name    string `json:"name"`
	Rows    *int64 `json:"rows"`
	Virtual bool   `json:"virtual,omitempty"`
}

type request struct {
	V      int    `json:"v"`
	Path   string `json:"path"`
	Memory int64  `json:"memory"`
	CPU    uint64 `json:"cpu"` // seconds
}

// Exit codes of the process.
const (
	exitOK      = 0
	exitBad     = 1
	exitMemory  = 40
	exitOrphan  = 41
	exitNoLimit = 42
)

// Clean makes a name from a backup safe to print, log and show: one line of
// valid UTF-8 without control or direction characters, at most MaxName
// runes.
func Clean(s string) string {
	if len(s) > 16*MaxName {
		s = s[:16*MaxName]
	}
	n := 0
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r):
			r = '?'
		}
		if n++; n > MaxName {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if n > MaxName {
		s += "…"
	}
	return s
}

// Main is the process: it reads a request from stdin, which stays open for
// as long as its parent wants the answer, and writes a Report to stdout.
func Main(stdin io.Reader, stdout io.Writer) int {
	req, bad := begin(stdin)
	if bad != exitOK {
		return bad
	}
	r, err := look(context.Background(), req.Path)
	if err != nil {
		if tooMuch(err) {
			return exitMemory
		}
		return exitBad
	}
	r.V = version
	if err := json.NewEncoder(stdout).Encode(r); err != nil {
		return exitBad
	}
	return exitOK
}

// begin reads the request and puts this process under its limits.
func begin(stdin io.Reader) (request, int) {
	dec := json.NewDecoder(io.LimitReader(stdin, 64<<10))
	var req request
	if err := dec.Decode(&req); err != nil || req.V != version || !filepath.IsAbs(req.Path) || req.Memory <= 0 || req.CPU == 0 {
		return req, exitBad
	}
	if err := limitSelf(req); err != nil {
		return req, exitNoLimit
	}
	go func() {
		// The parent is gone, or wants no answer any more.
		io.Copy(io.Discard, stdin)
		os.Exit(exitOrphan)
	}()
	over := func() bool {
		used, err := memoryUsed()
		return err != nil || used > req.Memory
	}
	if over() { // a quick check could end before the watch looks
		return req, exitMemory
	}
	go func() {
		for !over() {
			time.Sleep(20 * time.Millisecond)
		}
		os.Exit(exitMemory)
	}()
	return req, exitOK
}

// settings is what SQLite's own advice for untrusted files asks for
// (sqlite.org/security.html), and that nothing is written or mapped.
var settings = []struct{ set, name, want string }{
	{"PRAGMA trusted_schema = OFF", "trusted_schema", "0"},
	{"PRAGMA cell_size_check = ON", "cell_size_check", "1"},
	{"PRAGMA mmap_size = 0", "", ""}, // answers nothing where it is compiled out
	{"PRAGMA temp_store = MEMORY", "temp_store", "2"},
	{"PRAGMA cache_size = -32768", "cache_size", "-32768"},
	{"PRAGMA query_only = ON", "query_only", "1"},
}

// allowed is the only SQL that can be compiled once the database is open:
// reading, and the two checks.
func allowed(action sqlite.AuthorizerActionCode, arg1, arg2, _, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthSelect, sqlite.AuthRead:
		return sqlite.AuthorizerOK
	case sqlite.AuthFunction:
		if !strings.EqualFold(arg2, "load_extension") {
			return sqlite.AuthorizerOK
		}
	case sqlite.AuthPragma:
		switch strings.ToLower(arg1) {
		case "integrity_check", "quick_check", "data_version":
			return sqlite.AuthorizerOK
		}
	}
	return sqlite.AuthorizerDeny
}

// open opens the database at path read-only, taking it as it is: immutable
// means that SQLite looks for no journal next to it and locks nothing.
func open(ctx context.Context, path string) (*sql.DB, *sql.Conn, error) {
	// The path is the parent's, but a ? or % in it must not become options.
	esc := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
	d, err := sql.Open("sqlite", "file:"+esc+"?mode=ro&immutable=1&_defensive=1")
	if err != nil {
		return nil, nil, err
	}
	d.SetMaxOpenConns(1)
	c, err := d.Conn(ctx)
	if err == nil {
		err = harden(ctx, c)
	}
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	return d, c, nil
}

func harden(ctx context.Context, c *sql.Conn) error {
	for _, s := range settings {
		if _, err := c.ExecContext(ctx, s.set); err != nil {
			return err
		}
		if s.name == "" {
			continue
		}
		var got string
		if err := c.QueryRowContext(ctx, "PRAGMA "+s.name).Scan(&got); err != nil {
			return err
		}
		if got != s.want {
			return fmt.Errorf("%s is %s, not %s", s.name, got, s.want)
		}
	}
	if _, err := sqlite.Limit(c, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		return err
	}
	return c.Raw(func(dc any) error {
		r, ok := dc.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("no authorizer")
		}
		return r.RegisterAuthorizer(allowed)
	})
}

// code is the primary SQLite result code of err, 0 for another error.
func code(err error) int {
	var e *sqlite.Error
	if errors.As(err, &e) {
		return e.Code() & 0xff
	}
	return 0
}

// broken says that err is about the file, not about what this SQLite can do.
func broken(err error) bool {
	switch code(err) {
	case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
		return true
	case sqlite3.SQLITE_IOERR: // a page past the end of the file
		return true
	}
	return false
}

// tooMuch says that err is about memory: there was none, or a value is larger
// than the 1 GB that SQLite here can take, which is more than the process may
// use. An app's own SQLite can allow such values. SQLite can also get there
// with many small ones, before the process sees that it is over its limit.
func tooMuch(err error) bool {
	return code(err) == sqlite3.SQLITE_NOMEM || code(err) == sqlite3.SQLITE_TOOBIG
}

func problem(err error) string {
	switch code(err) {
	case sqlite3.SQLITE_NOTADB:
		return "it is not an SQLite database, or it is encrypted"
	case sqlite3.SQLITE_IOERR:
		return "part of the file cannot be read"
	}
	return "its structure is damaged"
}

func look(ctx context.Context, path string) (*Report, error) {
	r := &Report{Problems: []string{}, Tables: []Table{}}
	d, c, err := open(ctx, path)
	if broken(err) {
		r.Status, r.Problems = Damaged, append(r.Problems, problem(err))
		return r, nil
	} else if err != nil {
		return nil, err
	}
	defer d.Close()
	defer c.Close()

	r.Status, r.Check = OK, Full
	found, err := check(ctx, c, "integrity_check")
	if err != nil && !broken(err) && !tooMuch(err) {
		// An index that needs a function or a sort order this SQLite does
		// not have. The shorter check does without.
		r.Check = Quick
		found, err = check(ctx, c, "quick_check")
	}
	switch {
	case broken(err):
		found = append(found, problem(err))
	case tooMuch(err):
		if len(found) == 0 {
			return nil, err
		} // else it is damaged, whatever else
	case err != nil:
		r.Status, r.Check = Unchecked, "" // its tables can still be counted
	}
	if len(found) > 0 {
		r.Status, r.Problems = Damaged, found
	}
	if err := count(ctx, c, r); broken(err) {
		if r.Status = Damaged; len(r.Problems) == 0 {
			r.Problems = append(r.Problems, problem(err))
		}
	} else if err != nil {
		return nil, err
	}
	return r, nil
}

// check runs one of SQLite's checks and returns what it found.
func check(ctx context.Context, c *sql.Conn, pragma string) ([]string, error) {
	rows, err := c.QueryContext(ctx, fmt.Sprintf("PRAGMA %s(%d)", pragma, MaxProblems))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return out, err
		}
		if s != "ok" && len(out) < MaxProblems {
			out = append(out, Clean(strings.TrimPrefix(s, "*** in database main ***\n")))
		}
	}
	return out, rows.Err()
}

// shadows are the endings of the tables that FTS and R-tree tables keep
// their own data in.
var shadows = []string{"_data", "_idx", "_content", "_docsize", "_config", "_segments", "_segdir", "_stat", "_node", "_rowid", "_parent"}

// count lists the tables with their rows. Virtual tables are listed, not
// read: their data is in ordinary tables, which are.
func count(ctx context.Context, c *sql.Conn, r *Report) error {
	rows, err := c.QueryContext(ctx, `SELECT name, rootpage FROM sqlite_schema WHERE type = 'table' AND typeof(name) = 'text'
		AND length(CAST(name AS BLOB)) <= ? ORDER BY name`, maxTableName)
	if err != nil {
		return err
	}
	type table struct {
		name    string
		virtual bool
	}
	var all []table
	virtual := map[string]bool{}
	for rows.Next() {
		var t table
		var root sql.NullInt64
		if err := rows.Scan(&t.name, &root); err != nil {
			rows.Close()
			return err
		}
		if strings.HasPrefix(strings.ToLower(t.name), "sqlite_") || strings.ContainsRune(t.name, 0) {
			continue
		}
		t.virtual = root.Int64 == 0
		virtual[t.name] = t.virtual
		all = append(all, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(t table) bool {
		for _, s := range shadows {
			if owner, ok := strings.CutSuffix(t.name, s); ok && virtual[owner] {
				return true
			}
		}
		return false
	})
	r.TableCount = len(all)
	for _, t := range all[:min(len(all), MaxTables)] {
		out := Table{Name: Clean(t.name), Virtual: t.virtual}
		if !t.virtual {
			var n int64
			err := c.QueryRowContext(ctx, `SELECT count(*) FROM main."`+strings.ReplaceAll(t.name, `"`, `""`)+`"`).Scan(&n)
			switch {
			case err == nil:
				out.Rows = &n
			case broken(err) || tooMuch(err):
				return err
			}
		}
		r.Tables = append(r.Tables, out)
	}
	return nil
}
