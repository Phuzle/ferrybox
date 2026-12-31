package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/db"
)

// fakePG is a PostgreSQL server in a container, as pgScript drives it:
// databases by name, each with its rows of public.items.
type fakePG struct {
	mu      sync.Mutex
	dbs     map[string]int64 // name: rows
	free    int64
	calls   []string // ops and statements that change something
	failSQL string   // a statement that fails
	others  string   // roles that own tables, not the database's owner
	beside  string   // its settings (notCopied's rows)
}

var (
	pgExistsRE = regexp.MustCompile(`datname = '([^']+)'`)
	pgCreateRE = regexp.MustCompile(`CREATE DATABASE "([^"]+)"`)
	pgDropRE   = regexp.MustCompile(`DROP DATABASE "([^"]+)"`)
	pgRenameRE = regexp.MustCompile(`ALTER DATABASE "([^"]+)" RENAME TO "([^"]+)"`)
)

func (f *fakePG) Run(_ context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	say := func(s string) error {
		if stdout == nil {
			return nil
		}
		_, err := io.WriteString(stdout, s)
		return err
	}
	if len(argv) > 3 && argv[0] == "docker" && argv[1] == "inspect" && argv[3] == "{{.Config.User}}" {
		return say("")
	}
	if len(argv) > 2 && argv[0] == "docker" && argv[1] == "inspect" {
		return say("PATH=/usr/bin\nPOSTGRES_DB=shop\n")
	}
	c := slices.Index(argv, "-c")
	if c < 0 || len(argv) < c+5 {
		return fmt.Errorf("unexpected %q", argv)
	}
	args := argv[c+3:]
	op, name := args[0], args[1]
	var in string
	if stdin != nil {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		in = string(b)
	}
	if op == "swap" {
		op, in = "sql", name
	}
	if op == "sqlas" {
		_, in, _ = strings.Cut(in, "\n") // the password
	}
	if f.failSQL != "" && strings.Contains(in, f.failSQL) {
		return &RunError{Code: 3, Stderr: "ERROR: " + f.failSQL}
	}
	switch op {
	case "tool":
		return say("psql (PostgreSQL) 17.6\n")
	case "free":
		return say(fmt.Sprint(f.free))
	case "dump":
		return say(pgDump)
	case "load":
		if len(args) < 3 || !strings.HasPrefix(args[2], "fbx_load_") {
			return fmt.Errorf("loaded as %q", args)
		}
		f.calls = append(f.calls, "load "+name)
		f.dbs[name] = int64(len(regexp.MustCompile(`(?m)^\d+\t`).FindAllString(in, -1)))
		return nil
	}
	switch {
	case strings.Contains(in, "RENAME TO"):
		m := pgRenameRE.FindAllStringSubmatch(in, -1)
		f.calls = append(f.calls, fmt.Sprintf("swap %s>%s %s>%s", m[0][1], m[0][2], m[1][1], m[1][2]))
		a, b := f.dbs[m[0][1]], f.dbs[m[1][1]]
		delete(f.dbs, m[0][1])
		delete(f.dbs, m[1][1])
		f.dbs[m[0][2]], f.dbs[m[1][2]] = a, b
	case strings.HasPrefix(in, "REVOKE CONNECT, TEMPORARY ON DATABASE"):
		f.calls = append(f.calls, "close")
	case strings.Contains(in, "pg_db_role_setting"):
		return say(f.beside)
	case strings.Contains(in, "relowner"):
		return say(f.others)
	case strings.Contains(in, "SHOW server_version"):
		return say("17.2\n")
	case strings.Contains(in, "pg_get_userbyid"):
		return say("app\n")
	case strings.Contains(in, "pg_encoding_to_char"):
		return say("UTF8\ten_US.utf8\ten_US.utf8\n")
	case strings.Contains(in, "CREATE ROLE"), strings.Contains(in, "REASSIGN OWNED"), strings.Contains(in, "ALTER ROLE"), strings.Contains(in, "DROP ROLE") && !strings.Contains(in, "DROP DATABASE"):
	case strings.Contains(in, "FROM pg_roles"):
		return say("1\n")
	case strings.Contains(in, "NOT datistemplate"):
		var l []string
		for n := range f.dbs {
			l = append(l, n)
		}
		return say(strings.Join(l, "\n") + "\n")
	case strings.Contains(in, "CREATE DATABASE"):
		n := pgCreateRE.FindStringSubmatch(in)[1]
		f.calls = append(f.calls, "create "+n)
		f.dbs[n] = 0
	case strings.Contains(in, "DROP DATABASE"):
		n := pgDropRE.FindStringSubmatch(in)[1]
		f.calls = append(f.calls, "drop "+n)
		delete(f.dbs, n)
	case strings.Contains(in, "pg_relation_size"):
		return say(fmt.Sprintf("public.items\t%d\t8192\nsize\t9000\n", f.dbs[name]))
	case strings.Contains(in, "FROM pg_database WHERE datname"):
		if _, ok := f.dbs[pgExistsRE.FindStringSubmatch(in)[1]]; ok {
			return say("1\n")
		}
	default:
		return fmt.Errorf("fake: unknown SQL %q", in)
	}
	return nil
}

func (f *fakePG) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

func testManager(t *testing.T, f *fakePG) *Manager {
	t.Helper()
	reg := db.NewRegistry()
	reg.Register(MigrationDomain, Migrations()...)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "t.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	m := &Manager{DB: d.DB, Engine: &Engine{Run: f}, Tokens: &confirm.Tokens{}}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	return m
}

func opener(s string) Opener {
	return func(context.Context) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(s)), nil }
}

func waitState(t *testing.T, m *Manager, id int64) Restore {
	t.Helper()
	var r Restore
	err := wait(context.Background(), 5*time.Second, 10*time.Millisecond, func() (bool, error) {
		var err error
		r, err = m.Get(context.Background(), id)
		return r.State != StateLoading, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestManagerFlow(t *testing.T) {
	ctx := context.Background()
	f := &fakePG{dbs: map[string]int64{"shop": 1, "postgres": 0}, free: 10 << 30}
	m := testManager(t, f)
	target := Target{Kind: Postgres, Container: "shop_production_db", Database: "shop"}

	// The first request changes nothing and gives a token.
	_, err := m.Begin(ctx, "app:1", "db", "2026-12-29T03:00:00Z", target, opener(pgDump), "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) || need.Plan == nil || need.Plan.Aside == "" {
		t.Fatalf("first request: %v", err)
	}
	if c := f.changes(); len(c) != 0 {
		t.Fatalf("asking changed something: %v", c)
	}
	if _, err := m.Begin(ctx, "app:1", "db", "another", target, opener(pgDump), need.Token); !errors.Is(err, confirm.ErrStale) {
		t.Fatalf("a token for another snapshot: %v", err)
	}
	_, err = m.Begin(ctx, "app:1", "db", "2026-12-29T03:00:00Z", target, opener(pgDump), "")
	errors.As(err, &need)
	r, err := m.Begin(ctx, "app:1", "db", "2026-12-29T03:00:00Z", target, opener(pgDump), need.Token)
	if err != nil {
		t.Fatal(err)
	}
	r = waitState(t, m, r.ID)
	if r.State != StateReady || len(r.Tables) != 1 || r.Tables[0] != (Compare{Name: "public.items", Backup: 2, Now: 1, NowAbout: true}) {
		t.Fatalf("after the load: %+v", r)
	}

	// Swap needs a yes.
	if _, err := m.Swap(ctx, r.ID, ""); !errors.As(err, &need) {
		t.Fatalf("swap without a yes: %v", err)
	}
	if r, err = m.Swap(ctx, r.ID, need.Token); err != nil || r.State != StateSwapped || !r.CanGoBack {
		t.Fatalf("swap: %+v %v", r, err)
	}
	if f.dbs["shop"] != 2 || f.dbs[r.Before] != 1 {
		t.Fatalf("after the swap: %v", f.dbs)
	}
	if _, err := m.ThrowAway(ctx, r.ID, ""); !errors.Is(err, ErrState) {
		t.Fatalf("throw away after the swap: %v", err)
	}
	_, err = m.Back(ctx, r.ID, "")
	errors.As(err, &need)
	if r, err = m.Back(ctx, r.ID, need.Token); err != nil || r.State != StateReady {
		t.Fatalf("back: %+v %v", r, err)
	}
	if f.dbs["shop"] != 1 || f.dbs[r.Aside] != 2 {
		t.Fatalf("after going back: %v", f.dbs)
	}
	_, err = m.Swap(ctx, r.ID, "")
	errors.As(err, &need)
	if r, err = m.Swap(ctx, r.ID, need.Token); err != nil {
		t.Fatal(err)
	}
	_, err = m.RemoveOld(ctx, r.ID, "")
	errors.As(err, &need)
	if r, err = m.RemoveOld(ctx, r.ID, need.Token); err != nil || !r.OldRemoved || r.CanGoBack {
		t.Fatalf("remove old: %+v %v", r, err)
	}
	if _, err := m.Back(ctx, r.ID, "x"); err == nil {
		t.Fatal("went back without the old one")
	}
	// The one in use was never dropped or loaded into.
	for _, c := range f.changes() {
		if c == "drop shop" || c == "load shop" || c == "create shop" {
			t.Fatalf("touched the one in use: %v", f.changes())
		}
	}
	if list, err := m.List(ctx, "app:1"); err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
}

func TestManagerRefusesFirst(t *testing.T) {
	ctx := context.Background()
	target := Target{Kind: Postgres, Container: "db", Database: "shop"}
	for name, c := range map[string]struct {
		dump string
		free int64
		want string
	}{
		"cut off":     {pgDump[:len(pgDump)/2], 10 << 30, "early"},
		"newer":       {strings.ReplaceAll(pgDump, "database version 17.2", "database version 18.1"), 10 << 30, "newer"},
		"newer tool":  {strings.ReplaceAll(pgDump, "pg_dump version 17.2", "pg_dump version 17.9"), 10 << 30, "newer"},
		"little disk": {pgDump, 1 << 20, "disk"},
		"outside":     {strings.Replace(pgDump, "SET statement", "\\connect postgres\nSET statement", 1), 10 << 30, "client command"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakePG{dbs: map[string]int64{"shop": 1}, free: c.free}
			m := testManager(t, f)
			if _, err := m.Begin(ctx, "s", "", "x", target, opener(c.dump), ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%v", err)
			}
			if len(f.changes()) != 0 {
				t.Fatalf("changed: %v", f.changes())
			}
		})
	}
}

func TestManagerLoadFails(t *testing.T) {
	ctx := context.Background()
	f := &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}
	m := testManager(t, f)
	target := Target{Kind: Postgres, Container: "db", Database: "shop"}
	_, err := m.Begin(ctx, "s", "", "x", target, opener(pgDump), "")
	var need *ConfirmNeeded
	errors.As(err, &need)
	f.failSQL = "pg_relation_size" // the look after the load fails
	r, err := m.Begin(ctx, "s", "", "x", target, opener(pgDump), need.Token)
	if err != nil {
		t.Fatal(err)
	}
	r = waitState(t, m, r.ID)
	if r.State != StateFailed || !strings.Contains(r.Error, "nothing in use was changed") {
		t.Fatalf("%+v", r)
	}
	if _, ok := f.dbs[r.Aside]; ok || f.dbs["shop"] != 1 {
		t.Fatalf("after a failed load: %v", f.dbs)
	}
	if r, err = m.ThrowAway(ctx, r.ID, ""); err != nil || r.State != StateThrownAway {
		t.Fatalf("%+v %v", r, err)
	}
}
