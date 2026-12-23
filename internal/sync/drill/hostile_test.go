package drill

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
)

// inTime fails the test when f takes longer than d.
func inTime(t *testing.T, d time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("it took more than %s", d)
	}
}

// deep is a path in n folders that no entry names.
func deep(n int, name string) string { return strings.Repeat("d/", n) + name }

func TestVeryDeepPath(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{deep(2000, "x"): []byte("x"), deep(90, "y"): []byte("y"), "z": []byte("z")}})
	var got Test
	first, err := r.StartTest(r.ctx, "app", "data", "", Manual)
	if err != nil {
		t.Fatal(err)
	}
	inTime(t, 20*time.Second, func() { got = r.ended(first.ID) })
	r.clean()
	if got.Result != OddResult || codes(got) != "names" || len(got.Problems) != 0 || got.Steps[0].Detail != "2 files, 2 bytes" {
		t.Errorf("%+v", got)
	}
}

// Folders that no entry names are counted, and there is a most of them.
func TestImpliedFolders(t *testing.T) {
	r := newRig(t)
	files := map[string][]byte{}
	for i := range 50 {
		files[fmt.Sprintf("%d/", i)+deep(80, "x")] = []byte("x")
	}
	r.commit("app", "data", src{"files", "folder", files})
	snap := r.open("app", "data")
	if _, _, disk := room(snap); disk < 50*81*4096 {
		t.Errorf("room for %d bytes", disk)
	}
	files = map[string][]byte{}
	for i := range 1300 {
		files[fmt.Sprintf("%d/", i)+deep(90, "x")] = []byte("x")
	}
	r.commit("app", "more", src{"files", "folder", files})
	if _, _, disk := room(r.open("app", "more")); disk < maxImplied*4096 || disk > 2*maxImplied*4096 {
		t.Errorf("room for %d bytes", disk)
	}
}

// However it goes on, a test ends in time.
func TestOverallDeadline(t *testing.T) {
	r := newRig(t)
	r.MaxTime = func(int64) time.Duration { return 500 * time.Millisecond }
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{"sleep"}}
	r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"a.db": database(t, rows("a", 1))}})
	var got Test
	inTime(t, 20*time.Second, func() { got = r.test("app", "data") })
	if got.State != StateError || got.Code != CodeTooSlow || got.Result != "" {
		t.Errorf("%+v", got)
	}
	// Also when it waits for a backup that does not end.
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	r.MaxTime = func(int64) time.Duration { return 3 * time.Second }
	first := r.startWaiting("app", "data")
	inTime(t, 20*time.Second, func() { got = r.ended(first.ID) })
	if got.Code != CodeTooSlow {
		t.Errorf("waiting: %+v", got)
	}
}

// live is the main file of a database that its app has open: its rows are
// in the write-ahead log only.
func live(t *testing.T) []byte {
	t.Helper()
	p := filepath.Join(t.TempDir(), "live.db")
	d, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetMaxOpenConns(1)
	for _, s := range []string{`PRAGMA journal_mode = WAL`, `CREATE TABLE a (x)`, `INSERT INTO a VALUES (1)`, `PRAGMA wal_checkpoint(TRUNCATE)`, `PRAGMA wal_autocheckpoint = 0`,
		`INSERT INTO a WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 50000) SELECT i FROM n`} {
		if _, err := d.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLiveDatabaseNeverPasses(t *testing.T) {
	r := newRig(t)
	db := live(t)
	for name, s := range map[string]src{
		"a file":              {"x", "file", map[string][]byte{"app.db": db}},
		"a folder":            {"x", "folder", map[string][]byte{"app.db": db}},
		"with an empty log":   {"x", "folder", map[string][]byte{"app.db": db, "app.db-wal": {}}},
		"with its log":        {"x", "folder", map[string][]byte{"app.db": db, "app.db-wal": []byte("rows")}},
		"under another name":  {"x", "folder", map[string][]byte{"app.bin": db}},
		"next to other files": {"x", "folder", map[string][]byte{"app.db": db, "a.txt": []byte("a"), "b.db": database(t, rows("b", 2))}},
	} {
		job := strings.ReplaceAll(name, " ", "-")
		r.commit("app", job, s)
		got := r.test("app", job)
		if got.Result != Partial || codes(got) != "in_use" || got.Parts[0].Result != Partial || !strings.Contains(got.Summary, "Not fully tested: x") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// An SQLite source is copied by SQLite, whole, whatever its header says.
	r.commit("app", "whole", src{"x", "sqlite", map[string][]byte{"app.db": db}})
	if got := r.test("app", "whole"); got.Result != Passed {
		t.Errorf("an sqlite source: %+v", got)
	}
}

// Tens of thousands of names that cannot be written take one pass.
func TestManyRefusedNames(t *testing.T) {
	r := newRig(t)
	files := map[string][]byte{}
	for i := range 40_000 {
		files[deep(110, fmt.Sprintf("%05d", i))] = []byte("x")
	}
	r.commit("app", "data", src{"files", "folder", files})
	first, err := r.StartTest(r.ctx, "app", "data", "", Manual)
	if err != nil {
		t.Fatal(err)
	}
	var got Test
	inTime(t, 25*time.Second, func() { got = r.ended(first.ID) })
	if got.Result != OddResult || codes(got) != "names" || !strings.HasPrefix(got.Odd[0].Text, "40,000 entries in files") {
		t.Errorf("%+v", got)
	}
}

func TestManyEqualNames(t *testing.T) {
	inTime(t, 10*time.Second, func() {
		n := newNamer()
		n.unique("a (3)")
		if a, b, c := n.unique("a"), n.unique("a"), n.unique("a"); a != "a" || b != "a (2)" || c != "a (4)" {
			t.Errorf("%q %q %q", a, b, c)
		}
		for range 300_000 {
			n.unique("a")
		}
		if len(n.taken) != 300_004 {
			t.Errorf("%d names", len(n.taken))
		}
	})
}

// Cancel answers while the names of very many databases are gone through.
func TestLoopsStopWhenCancelled(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	ctx, cancel := context.WithCancelCause(r.ctx)
	cancel(errCancelled)
	w := &work{r: r.Tester, t: &Test{}, snap: r.open("app", "data"), src: &source{}, dir: t.TempDir()}
	w.t.fill()
	os.Mkdir(filepath.Join(w.dir, "files"), 0o700)
	w.kinds = kindsOf(w.snap)
	if err := w.checkFiles(ctx); err != errCancelled {
		t.Errorf("checking files: %v", err)
	}
}

// Databases that take too long do so twice, not fifty times.
func TestGivesUpAfterTwo(t *testing.T) {
	r := newRig(t)
	files := map[string][]byte{}
	for i := range 6 {
		files[fmt.Sprintf("%d.db", i)] = database(t, rows("a", 1))
	}
	r.commit("app", "data", src{"files", "folder", files})
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{sqlitecheck.Command}, Memory: 1 << 20}
	got := r.test("app", "data")
	if got.State != StateError || got.Code != CodeTooBig || len(got.Databases) != 6 {
		t.Fatalf("%+v", got)
	}
	for i, d := range got.Databases {
		if skipped := strings.HasPrefix(d.Detail, "Not opened"); d.Result != NotTested || skipped != (i >= 2) {
			t.Errorf("%d: %+v", i, d)
		}
	}
}

// A test that waits for a backup makes room for it.
func TestWaitingTestMakesRoom(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	first := r.startWaiting("app", "data")
	r.set(func() { r.free = r.MinFree + 1<<20 }) // a backup may still go on
	var got Test
	inTime(t, 20*time.Second, func() { got = r.ended(first.ID) })
	r.clean()
	if got.State != StateError || got.Code != CodeNoSpace {
		t.Errorf("%+v", got)
	}
}

// A test whose end could not be saved does not keep the next from starting.
func TestEndNotSaved(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	if _, err := r.d.DB().Exec(`CREATE TRIGGER full BEFORE UPDATE ON sync_tests BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	lost := r.test("app", "data")
	if lost.State != StateRunning {
		t.Fatalf("it was saved: %+v", lost)
	}
	if _, err := r.d.DB().Exec(`DROP TRIGGER full`); err != nil {
		t.Fatal(err)
	}
	if got := r.test("app", "data"); got.Result != Passed {
		t.Errorf("the next: %+v", got)
	}
	if got, err := r.Test(r.ctx, lost.ID); err != nil || got.State != StateInterrupted || got.Summary != unsavedText {
		t.Errorf("the lost one: %+v %v", got, err)
	}
}
