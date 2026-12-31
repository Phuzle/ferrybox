package sqlitecheck

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case Command:
			os.Exit(Main(os.Stdin, os.Stdout))
		case "hog": // takes memory without watching itself
			var keep [][]byte
			for range 200 {
				b := make([]byte, 8<<20)
				for i := range b {
					b[i] = 1
				}
				keep = append(keep, b)
			}
			time.Sleep(time.Minute)
			fmt.Println(len(keep))
		case "eat-go", "eat-big", "eat-sqlite", "eat-sqlite-big":
			os.Exit(eat(os.Args[1]))
		case "chatter":
			for {
				if _, err := os.Stdout.Write(make([]byte, 64<<10)); err != nil {
					os.Exit(1)
				}
			}
		case "sleep":
			time.Sleep(time.Minute)
		case "liar":
			fmt.Println(os.Args[2])
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// eat takes memory as fast as it can, under the real limits.
func eat(how string) int {
	req, bad := begin(os.Stdin)
	if bad != exitOK {
		return bad
	}
	switch how {
	case "eat-go":
		var keep [][]byte
		for {
			keep = append(keep, bytes.Repeat([]byte{1}, 32<<20))
		}
	case "eat-big":
		b := make([]byte, 8<<30)
		fmt.Fprintln(os.Stderr, len(b))
	}
	ctx := context.Background()
	d, c, err := open(ctx, req.Path)
	if err != nil {
		return exitBad
	}
	defer d.Close()
	q := `SELECT max(length(x)) FROM (SELECT randomblob(900000000) AS x)`
	if how == "eat-sqlite" {
		q = `SELECT length(group_concat(hex(randomblob(1000000 + a.x)))) FROM a, a b, a c, a d, a e, a f`
	}
	var n int64
	err = c.QueryRowContext(ctx, q).Scan(&n)
	fmt.Fprintln(os.Stderr, n, err)
	if tooMuch(err) { // as Main has it
		return exitMemory
	}
	return exitBad
}

func checker(t *testing.T, args ...string) *Checker {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if len(args) == 0 {
		args = []string{Command}
	}
	return &Checker{Program: exe, Args: args}
}

// made makes a database with stmts run on it.
func made(t *testing.T, stmts ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a?b%20c#.db") // an awkward path, too
	d, err := sql.Open("sqlite", "file:"+strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(p))
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func run(t *testing.T, p string) *Report {
	t.Helper()
	r, err := checker(t).Run(t.Context(), p, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// brief is what a process said, line by line cleaned and cut short.
func brief(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = Clean(lines[i])
	}
	return strings.Join(lines[:min(len(lines), 40)], "\n")
}

func rowsOf(r *Report) string {
	var out []string
	for _, tb := range r.Tables {
		n := "-"
		if tb.Rows != nil {
			n = fmt.Sprint(*tb.Rows)
		}
		if tb.Virtual {
			n = "virtual"
		}
		out = append(out, tb.Name+"="+n)
	}
	return strings.Join(out, " ")
}

const fill = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000) `

func TestGoodDatabase(t *testing.T) {
	p := made(t, `PRAGMA journal_mode = WAL`,
		`CREATE TABLE photos (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT)`, `CREATE INDEX by_name ON photos(name)`,
		`INSERT INTO photos (name) `+fill+`SELECT 'photo ' || i FROM n`,
		`CREATE TABLE "odd ""name"" ; DROP" (a) `, `CREATE TABLE plain (a PRIMARY KEY) WITHOUT ROWID`, `INSERT INTO plain VALUES (1), (2)`,
		`CREATE VIRTUAL TABLE search USING fts5(name)`, `INSERT INTO search VALUES ('hello')`, `CREATE TABLE search_terms (a)`,
		`CREATE VIEW v AS SELECT * FROM photos`)
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	r := run(t, p)
	if r.Status != OK || r.Check != Full || len(r.Problems) != 0 {
		t.Errorf("report: %+v", r)
	}
	if got, want := rowsOf(r), `odd "name" ; DROP=0 photos=1000 plain=2 search=virtual search_terms=0`; got != want {
		t.Errorf("tables: %s\nwant    %s", got, want)
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(before, after) {
		t.Error("the check changed the file")
	}
	if ents, _ := os.ReadDir(filepath.Dir(p)); len(ents) != 1 {
		t.Errorf("the check left files: %v", ents)
	}
}

func TestDamagedDatabase(t *testing.T) {
	good, err := os.ReadFile(made(t, `CREATE TABLE a (x TEXT)`, `CREATE INDEX i ON a(x)`, `INSERT INTO a `+fill+`SELECT 'some text ' || i FROM n`))
	if err != nil {
		t.Fatal(err)
	}
	page := bytes.Clone(good)
	copy(page[3*4096:], bytes.Repeat([]byte{0xff}, 4096))
	for name, b := range map[string][]byte{
		"not a database": []byte(strings.Repeat("this is not a database. ", 100)),
		"encrypted":      bytes.Repeat([]byte{0x5a, 0xc3, 0x99}, 5000),
		"cut short":      good[:len(good)/2],
		"a bad page":     page,
		"only a header":  good[:100],
	} {
		p := filepath.Join(t.TempDir(), "x.db")
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if r := run(t, p); r.Status != Damaged || len(r.Problems) == 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// What only the app's own SQLite has is not damage.
func TestUnknownToThisSQLite(t *testing.T) {
	for _, c := range []struct{ index, status, check string }{
		{`CREATE INDEX i ON a(myfunction(x))`, OK, Quick},
		{`CREATE INDEX i ON a(x COLLATE MYAPP)`, Unchecked, ""},
	} {
		p := made(t, `CREATE TABLE a (x TEXT)`, `INSERT INTO a `+fill+`SELECT 'text ' || i FROM n`, `CREATE INDEX i ON a(lower(x))`,
			`PRAGMA writable_schema = ON`, `UPDATE sqlite_schema SET sql = '`+c.index+`' WHERE name = 'i'`)
		if r := run(t, p); r.Status != c.status || r.Check != c.check || rowsOf(r) != "a=1000" {
			t.Errorf("%s: %+v", c.index, r)
		}
	}
	p := made(t, `CREATE TABLE a (x)`, `PRAGMA writable_schema = ON`,
		`INSERT INTO sqlite_schema VALUES ('table', 'v', 'v', 0, 'CREATE VIRTUAL TABLE v USING vec0(x)')`)
	if r := run(t, p); r.Status != OK || rowsOf(r) != "a=0 v=virtual" {
		t.Errorf("an unknown virtual table: %+v", r)
	}
}

// Nothing but reading can be compiled on the connection.
func TestOnlyReading(t *testing.T) {
	other := made(t, `CREATE TABLE secret (a)`)
	p := made(t, `CREATE TABLE a (x)`, `INSERT INTO a VALUES (1)`, `CREATE VIRTUAL TABLE f USING fts5(x)`)
	ctx := context.Background()
	d, c, err := open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	defer c.Close()
	for _, s := range []string{
		`ATTACH '` + other + `' AS o`, `SELECT load_extension('x')`, `INSERT INTO a VALUES (2)`, `DELETE FROM a`, `CREATE TABLE b (x)`,
		`CREATE TEMP TABLE b (x)`, `PRAGMA query_only = OFF`, `PRAGMA trusted_schema = ON`, `PRAGMA writable_schema = ON`,
		`VACUUM INTO '` + filepath.Join(t.TempDir(), "copy.db") + `'`, `CREATE VIRTUAL TABLE temp.v USING dbstat`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n`,
	} {
		rows, err := c.QueryContext(ctx, s)
		if err == nil {
			rows.Next()
			err = rows.Err()
			rows.Close()
		}
		if err == nil {
			t.Errorf("allowed: %s", s)
		}
	}
	var n int
	if err := c.QueryRowContext(ctx, `SELECT count(*) FROM a`).Scan(&n); err != nil || n != 1 {
		t.Errorf("reading: %d %v", n, err)
	}
}

// A schema that calls functions with side effects, or never ends, does not
// get to: its views and triggers are never used.
func TestHostileSchema(t *testing.T) {
	p := made(t, `CREATE TABLE a (x)`, `INSERT INTO a VALUES (1)`,
		`CREATE VIEW forever AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n`,
		`CREATE VIEW ext AS SELECT load_extension('/tmp/evil')`,
		`CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT load_extension('/tmp/evil'); END`)
	if r := run(t, p); r.Status != OK || rowsOf(r) != "a=1" {
		t.Errorf("report: %+v", r)
	}
}

func TestNamesAreCleaned(t *testing.T) {
	p := made(t, "CREATE TABLE \"a\x1b[31mred\u202egnp\nline\" (x)", `CREATE TABLE "`+strings.Repeat("é", 1000)+`" (x)`)
	r := run(t, p)
	if len(r.Tables) != 2 || r.Tables[0].Name != "a?[31mred?gnp?line" {
		t.Fatalf("tables: %+v", r.Tables)
	}
	if n := utf8.RuneCountInString(r.Tables[1].Name); n != MaxName+1 {
		t.Errorf("a long name is %d runes", n)
	}
	if r.Tables[1].Rows == nil {
		t.Error("the table with the long name was not counted")
	}
}

func TestManyTables(t *testing.T) {
	stmts := []string{`BEGIN`}
	for i := range MaxTables + 20 {
		stmts = append(stmts, fmt.Sprintf(`CREATE TABLE t%04d (x)`, i))
	}
	r := run(t, made(t, append(stmts, `COMMIT`)...))
	if len(r.Tables) != MaxTables || r.TableCount != MaxTables+20 {
		t.Errorf("%d tables listed of %d", len(r.Tables), r.TableCount)
	}
}

// However fast the real limits are reached, and whichever is first, the
// user reads that it was memory. The program is built without the race
// detector, which leaves out a limit.
func TestRunsOutOfMemory(t *testing.T) {
	exe := checker(t).Program
	if raceBuild {
		exe = filepath.Join(t.TempDir(), "check.test")
		if out, err := exec.Command("go", "test", "-c", "-race=false", "-o", exe, ".").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	p := made(t, `CREATE TABLE a (x)`, `INSERT INTO a VALUES (1), (2), (3)`)
	for _, how := range []string{"eat-go", "eat-big", "eat-sqlite", "eat-sqlite-big"} {
		t.Run(how, func(t *testing.T) {
			k := checker(t, how)
			k.Program = exe
			said := &bytes.Buffer{}
			k.Stderr = said
			// SQLite fills 900 MB with chance: seconds, on a busy Mac a minute.
			if r, err := k.Run(t.Context(), p, 5*time.Minute); !errors.Is(err, ErrTooBig) {
				t.Errorf("%+v %v; it said: %s", r, err, brief(said.String()))
			}
		})
	}
}

// huge makes a database with one value of n bytes in a column with an index,
// as an app can whose own SQLite allows more than this one. The value is a
// hole in the file: only what links its pages is written.
func huge(t *testing.T, n int) string {
	t.Helper()
	const page = 64 << 10
	p := made(t, fmt.Sprintf(`PRAGMA page_size = %d`, page), `CREATE TABLE a (x)`, `CREATE INDEX i ON a (x)`, `INSERT INTO a VALUES (1)`)
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	write := func(at int64, b []byte) {
		if _, err := f.WriteAt(b, at); err != nil {
			t.Fatal(err)
		}
	}
	number := func(n int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(n)) }
	varint := func(n int) []byte { // SQLite's: 7 bits a byte, the high ones first
		b := []byte{byte(n & 0x7f)}
		for n >>= 7; n > 0; n >>= 7 {
			b = append([]byte{byte(n&0x7f) | 0x80}, b...)
		}
		return b
	}
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	first := int(st.Size()/page) + 1

	// The row: a blob, whose start is in the table's page (see "B-tree Cell
	// Format" in sqlite.org/fileformat2.html).
	kind := varint(2*n + 12)
	head := append(varint(len(kind)+1), kind...)
	payload := len(head) + n
	least := (page-12)*32/255 - 23
	local := least + (payload-least)%(page-4)
	if local > page-35 {
		local = least
	}
	cell := append(varint(payload), 1)
	cell = append(cell, head...)
	cell = append(cell, make([]byte, local-len(head))...)
	cell = append(cell, number(first)...)
	start := page - len(cell)
	leaf := append([]byte{0x0d, 0, 0, 0, 1, byte(start >> 8), byte(start), 0, byte(start >> 8), byte(start)}, make([]byte, start-10)...)
	write(page, append(leaf, cell...))

	// The rest of it: pages that each name the next one.
	pages := (payload - local + page - 5) / (page - 4)
	for i := range pages - 1 {
		write(int64(first-1+i)*page, number(first+i+1))
	}
	if err := f.Truncate(int64(first-1+pages) * page); err != nil {
		t.Fatal(err)
	}
	write(28, number(first-1+pages))
	return p
}

// A value that is larger than SQLite here can take: that is about memory, and
// not about what only its app has.
func TestHugeValue(t *testing.T) {
	p := huge(t, 1_010_000_000)
	if r, err := checker(t).Run(t.Context(), p, time.Minute); !errors.Is(err, ErrTooBig) {
		t.Errorf("%+v %v", r, err)
	}
	// Damage that was found before is told all the same.
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(make([]byte, 4), 3*64<<10) // the value's second page is its last
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	if r := run(t, p); r.Status != Damaged || len(r.Problems) == 0 {
		t.Errorf("%+v", r)
	}
	// The same with less is fine but for the index, which has another value.
	r := run(t, huge(t, 10_000_000))
	if r.Status != Damaged || !strings.Contains(strings.Join(r.Problems, " "), "missing from index i") {
		t.Errorf("%+v", r)
	}
}

// The parent's limits hold whatever the process does.
func TestLimits(t *testing.T) {
	p := made(t, `CREATE TABLE a (x)`)
	for _, c := range []struct {
		name  string
		args  []string
		limit time.Duration
		mem   int64
		want  error
	}{
		{"never ends", []string{"sleep"}, 300 * time.Millisecond, 0, ErrTooSlow},
		{"takes memory", []string{"hog"}, 30 * time.Second, 100 << 20, ErrTooBig},
		{"its own watch", []string{Command}, 30 * time.Second, 1 << 20, ErrTooBig},
		{"talks without end", []string{"chatter"}, 30 * time.Second, 0, ErrCrashed},
		{"says nothing", []string{"liar", ""}, 30 * time.Second, 0, ErrCrashed},
		{"wrong version", []string{"liar", `{"v":99,"status":"ok","check":"full"}`}, 30 * time.Second, 0, ErrCrashed},
		{"passes without a check", []string{"liar", `{"v":1,"status":"ok"}`}, 30 * time.Second, 0, ErrCrashed},
		{"negative rows", []string{"liar", `{"v":1,"status":"ok","check":"full","tableCount":1,"tables":[{"name":"a","rows":-1}]}`}, 30 * time.Second, 0, ErrCrashed},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			k := checker(t, c.args...)
			k.Memory = c.mem
			said := &bytes.Buffer{}
			k.Stderr = said
			start := time.Now()
			if r, err := k.Run(context.Background(), p, c.limit); !errors.Is(err, c.want) {
				t.Errorf("%+v %v, want %v; it said: %s", r, err, c.want, brief(said.String()))
			}
			if d := time.Since(start); d > 25*time.Second {
				t.Errorf("took %s", d)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if _, err := checker(t, "sleep").Run(ctx, p, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err: %v", err)
		}
	})
	t.Run("its answer is cleaned", func(t *testing.T) {
		r, err := checker(t, "liar", `{"v":1,"status":"damaged","problems":["a\u001b[2Jb"],"tableCount":1,"tables":[{"name":"x\u202ey","rows":1}]}`).Run(t.Context(), p, time.Minute)
		if err != nil || r.Problems[0] != "a?[2Jb" || r.Tables[0].Name != "x?y" {
			t.Errorf("%+v %v", r, err)
		}
	})
}
