package drill

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
)

func TestGoodBackup(t *testing.T) {
	r := newRig(t)
	db := database(t, rows("photos", 1200), rows("empty", 0))
	r.commit("photos", "data", src{"db", "sqlite", map[string][]byte{"photos.db": db}},
		src{"uploads", "folder", map[string][]byte{"a/b.txt": []byte("hello"), "c.txt": {}, "deep/cache.db": db}})
	got := r.test("photos", "data")
	if got.State != StateDone || got.Result != Passed || got.Summary != "Opened: 4 tables, 2,400 rows; 4 files" || codes(got) != "" {
		t.Errorf("test: %+v", got)
	}
	if s := stepResults(got); s != "ok ok ok skipped ok" || got.Step != 5 {
		t.Errorf("steps: %s (%d)", s, got.Step)
	}
	if len(got.Databases) != 2 || got.Databases[0].Path != "db/photos.db" || got.Databases[0].Check != "full" || got.Databases[0].Rows != 1200 || got.Databases[1].Path != "uploads/deep/cache.db" {
		t.Errorf("databases: %+v", got.Databases)
	}
	if len(got.Parts) != 2 || got.Parts[1].Detail != "3 files, 1 database, 2 tables" {
		t.Errorf("parts: %+v", got.Parts)
	}
	if n := r.posted(); len(n) != 0 {
		t.Errorf("a passed test notifies: %+v", n)
	}
	if len(r.heard) != 1 || r.heard[0].ID != got.ID {
		t.Errorf("OnEnd heard %+v", r.heard)
	}
	if items := r.Activity(); len(items) != 1 || items[0].State != activity.Done || len(items[0].Actions) != 0 {
		t.Errorf("activity: %+v", items)
	}
}

// Dumps are never called passed.
func TestDumpsAreNotTested(t *testing.T) {
	r := newRig(t)
	dump := src{"pg", "postgres", map[string][]byte{"dump.sql": []byte("CREATE TABLE a;")}}
	r.commit("app", "dumps", dump, src{"what", "somethingnew", map[string][]byte{"x": []byte("x")}})
	got := r.test("app", "dumps")
	if got.Result != NotTested || got.Summary != notTested || got.Parts[0].Result != NotTested || got.Parts[1].Result != NotTested || stepResults(got) != "ok skipped skipped ok ok" {
		t.Errorf("only dumps: %+v", got)
	}
	r.commit("app", "both", dump, src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	got = r.test("app", "both")
	if got.Result != Partial || !strings.HasSuffix(got.Summary, "Not fully tested: pg") {
		t.Errorf("both: %+v", got)
	}
	if n := r.posted(); len(n) != 0 {
		t.Errorf("notified: %+v", n)
	}
}

func TestWhatIsOdd(t *testing.T) {
	r := newRig(t)
	one := func(stmts ...string) Test {
		t.Helper()
		r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"app.db": database(t, stmts...)}})
		return r.test("app", "data")
	}
	if got := one(rows("photos", 48210), rows("users", 3)); got.Result != Passed {
		t.Fatalf("first: %+v", got)
	}
	got := one(rows("photos", 0))
	if got.Result != OddResult || codes(got) != "table_empty table_gone" || got.Summary != "app.db: photos has 0 rows, 48,210 before" ||
		*got.Odd[0].Before != 48210 || got.Odd[1].Text != "users is gone, it had 3 rows before" || *got.Databases[0].Tables[0].Before != 48210 {
		t.Errorf("second: %+v", got)
	}
	if n := r.posted(); len(n) != 1 || !n[0].NoAlert || n[0].Kind != notify.SyncTestFailed {
		t.Errorf("notified: %+v", n)
	}
	// Both stay odd for a month after rows were last seen in them.
	if got = one(rows("photos", 0)); codes(got) != "table_empty table_gone" || *got.Odd[1].Before != 3 {
		t.Errorf("third: %+v", got.Odd)
	}
	r.set(func() { r.clock = 40 * 24 * time.Hour })
	if got = one(rows("photos", 0)); got.Result != Passed {
		t.Errorf("after 40 days: %+v", got.Odd)
	}
	if got = one(`PRAGMA user_version = 1`); codes(got) != "no_tables" {
		t.Errorf("no tables: %+v", got.Odd)
	}
	r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"app.db": {}}})
	if got := r.test("app", "data"); codes(got) != "no_tables" || got.Result != OddResult {
		t.Errorf("an empty file: %+v", got)
	}
	// A table that was emptied and is then dropped is still missed.
	one(rows("photos", 2), rows("users", 1))
	one(rows("photos", 0), rows("users", 1))
	if got = one(rows("users", 1)); codes(got) != "table_gone" || *got.Odd[0].Before != 2 {
		t.Errorf("emptied, then dropped: %+v", got.Odd)
	}
	if got = one(rows("photos", 1), rows("users", 1)); got.Result != Passed {
		t.Errorf("back again: %+v", got.Odd)
	}
	for i := range 2 {
		r.commit("app", "data", src{"db", "sqlite", nil})
		if got = r.test("app", "data"); codes(got) != "no_files database_gone" || got.Result != OddResult {
			t.Errorf("no database, test %d: %+v", i, got.Odd)
		}
	}
	r.set(func() { r.clock = 80 * 24 * time.Hour })
	// The first test after the month still says it, and then forgets it.
	r.test("app", "data")
	if got = r.test("app", "data"); codes(got) != "no_files" {
		t.Errorf("no database, a month later: %+v", got.Odd)
	}
	// What the job no longer backs up is forgotten at once.
	one(rows("photos", 1))
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	if got = r.test("app", "data"); got.Result != Passed {
		t.Errorf("no longer backed up: %+v", got.Odd)
	}
}

func TestCopiedInUse(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a.db": database(t, rows("a", 1)), "a.db-wal": []byte("x")}})
	got := r.test("app", "data")
	if got.Result != Partial || codes(got) != "in_use" || got.Databases[0].Result != NotTested {
		t.Errorf("%+v", got)
	}
}

func TestDamage(t *testing.T) {
	r := newRig(t)
	good := database(t, rows("a", 5000))
	bad := bytes.Clone(good)
	copy(bad[2*4096:], bytes.Repeat([]byte{0xff}, 4096))
	r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"app.db": bad}}, src{"junk", "sqlite", map[string][]byte{"b.db": []byte("not a database")}})
	got := r.test("app", "data")
	if got.Result != Failed || len(got.Problems) < 2 || got.Parts[0].Result != Failed || got.Parts[1].Result != Failed || stepResults(got) != "ok ok failed skipped ok" {
		t.Errorf("damaged databases: %+v", got)
	}
	if n := r.posted(); len(n) != 1 || n[0].NoAlert || n[0].Severity != notify.Error || n[0].Title != "Test restore of app/data failed" || n[0].Link != "/sync/apps/app" {
		t.Errorf("notified: %+v", n)
	}

	// A blob that is gone from the disk, of a file and of a dump.
	r.commit("app", "blobs", src{"files", "folder", map[string][]byte{"x.txt": []byte("only in x")}}, src{"pg", "postgres", map[string][]byte{"d": []byte("only in d")}})
	filepath.WalkDir(filepath.Join(r.dir, "sync", "tenants", "app", "blobs"), func(p string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if fi, _ := e.Info(); fi.Size() < 40 {
				os.WriteFile(p, []byte("garbage"), 0o600)
			}
		}
		return nil
	})
	got = r.test("app", "blobs")
	if got.Result != Failed || len(got.Problems) != 2 || got.Parts[0].Result != Failed || got.Parts[1].Result != Failed {
		t.Errorf("damaged blobs: %+v", got)
	}
	var n int
	if err := r.d.DB().QueryRow(`SELECT count(*) FROM sync_blobs WHERE bad_at IS NOT NULL`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d blobs marked bad (%v)", n, err)
	}
}

// What a backup says about itself never reaches a terminal, a log or a
// notification as it is, links are not made, and contents stay out of
// everything.
func TestHostileBackup(t *testing.T) {
	r := newRig(t)
	evil := "ev\x1b[31mil\u202e.db"
	r.commit("app", "data", src{"files", "folder", map[string][]byte{
		evil: database(t, rows("\"t\x1b]0;x\x07\u202e\"", 5)), "link": nil, "%2e%2e?mode=rwc&x=.db": database(t, rows("b", 1)),
		"bad\n\x1b[2J.db": append([]byte(sqliteMagic), bytes.Repeat([]byte("TOPSECRET"), 1000)...)}})
	first, err := r.StartTest(r.ctx, "app", "data", "", Manual)
	if err != nil {
		t.Fatal(err)
	}
	got := r.ended(first.ID)
	r.clean()
	if got.Result != Failed || len(got.Databases) != 3 {
		t.Fatalf("%+v", got)
	}
	body, _ := json.Marshal(got)
	posted, _ := json.Marshal(r.posted())
	items, _ := json.Marshal(r.Activity())
	for where, s := range map[string]string{"the result": string(body), "a notification": string(posted), "activity": string(items), "the log": r.log()} {
		for _, bad := range []string{"\\u001b", "\x1b", "\u202e", "\\u202e", "\\u0007", "TOPSECRET", copyPrefix} {
			if strings.Contains(s, bad) {
				t.Errorf("%q is in %s: %s", bad, where, s)
			}
		}
	}
	if got.Files != 3 {
		t.Errorf("%d files", got.Files)
	}
}

// The copy is private, and holds no links.
func TestTheCopy(t *testing.T) {
	r := newRig(t)
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{"sleep"}}
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a.db": database(t, rows("a", 1)), "link": nil, "x/y": []byte("y")}})
	first, err := r.StartTest(r.ctx, "app", "data", "", Manual)
	if err != nil {
		t.Fatal(err)
	}
	r.untilStep(3)
	seen := 0
	filepath.WalkDir(filepath.Join(r.dir, "sync", copiesDir), func(p string, e os.DirEntry, err error) error {
		if err != nil {
			t.Error(err)
			return nil
		}
		fi, err := e.Info()
		if err != nil {
			t.Error(err)
			return nil
		}
		seen++
		if fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm()&0o077 != 0 || fi.Mode()&os.ModeSetuid != 0 {
			t.Errorf("%s is %s", p, fi.Mode())
		}
		return nil
	})
	if seen < 6 {
		t.Errorf("only %d entries seen", seen)
	}
	if _, err := r.StartTest(r.ctx, "app", "data", "", Manual); !errors.As(err, &runningError{}) {
		t.Errorf("a second test: %v", err)
	}
	// The app cannot be removed under it.
	if _, err := r.Sync.Hold("app", "data", "x"); err != nil {
		t.Error(err)
	}
	if items := r.Activity(); len(items) != 1 || items[0].State != activity.Running {
		t.Errorf("activity: %+v", items)
	}
	if err := r.Act(r.ctx, r.Activity()[0].ID, activity.Cancel); err != nil {
		t.Fatal(err)
	}
	r.clean() // gone when Cancel answers
	if got := r.ended(first.ID); got.State != StateCancelled || got.Result != "" || got.Summary == "" {
		t.Errorf("%+v", got)
	}
	if err := r.Cancel(r.ctx, first.ID); !errors.Is(err, errNotRunning) {
		t.Errorf("cancelled twice: %v", err)
	}
	if len(r.posted()) != 0 {
		t.Error("a cancelled test notifies")
	}
}

func (r *rig) untilStep(n int) {
	r.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if t := r.Running(); t != nil && t.Step >= n {
			time.Sleep(100 * time.Millisecond)
			return
		}
	}
	r.t.Fatal("the step was not reached")
}

// A process that crashes or takes too much says nothing of the backup.
func TestCheckerFails(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"a.db": database(t, rows("a", 1))}})
	said := &bytes.Buffer{}
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{"crash"}}
	if got := r.test("app", "data"); got.State != StateError || got.Code != CodeCrashed || got.Result != "" || got.Error == "" || got.Summary != got.Error {
		t.Errorf("crash: %+v", got)
	}
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{sqlitecheck.Command}, Memory: 1 << 20, Stderr: said}
	if got := r.test("app", "data"); got.Code != CodeTooBig {
		t.Errorf("memory: %+v; it said: %s", got, sqlitecheck.Clean(said.String()))
	}
	r.Checker = &sqlitecheck.Checker{Program: filepath.Join(r.dir, "nothing")}
	if got := r.test("app", "data"); got.Code != CodeInternal {
		t.Errorf("no program: %+v", got)
	}
	if len(r.posted()) != 0 {
		t.Error("manual tests that could not run notify")
	}
}

func TestDiskSpace(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"a.db": database(t, rows("a", 1))}})
	r.set(func() { r.free = 6 << 30 })
	var space noSpaceError
	if _, err := r.StartTest(r.ctx, "app", "data", "", Manual); !errors.As(err, &space) || space.free != 6<<30 || space.need <= space.free {
		t.Fatalf("start: %v", err)
	}
	r.clean()
	// It fills up while the test runs.
	r.set(func() { r.free = 1 << 40 })
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{"sleep"}}
	first, err := r.StartTest(r.ctx, "app", "data", "", Manual)
	if err != nil {
		t.Fatal(err)
	}
	r.set(func() { r.free = 1 << 30 })
	if got := r.ended(first.ID); got.State != StateError || got.Code != CodeNoSpace {
		t.Errorf("%+v", got)
	}
	r.clean()
}

// Stopping ferrybox ends a test and deletes its copy; after a crash the
// next start does.
func TestStopAndCrash(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"a.db": database(t, rows("a", 1))}})
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{"sleep"}}
	first, err := r.StartTest(r.ctx, "app", "data", "", Manual)
	if err != nil {
		t.Fatal(err)
	}
	r.untilStep(3)
	r.d.Shutdown(r.ctx)
	r.clean()

	// As a crash leaves it, next to things that are not a test's.
	dir := filepath.Join(r.dir, "sync", copiesDir)
	outside := filepath.Join(r.dir, "outside")
	for _, p := range []string{filepath.Join(dir, "test-123", "files"), filepath.Join(dir, "mine"), outside} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(outside, "keep"), []byte("x"), 0o600)
	os.Symlink(outside, filepath.Join(dir, "test-123", "files", "link"))
	os.Symlink(outside, filepath.Join(dir, "test-link"))
	r.start()
	if got, err := r.Test(r.ctx, first.ID); err != nil || got.State != StateInterrupted || got.Summary == "" {
		t.Errorf("stopped: %+v %v", got, err)
	}
	if left := strings.Join(r.copies(), " "); left != "mine test-link" {
		t.Errorf("left: %s", left)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Error("the sweep followed a link")
	}
	if _, err := r.d.DB().Exec(`UPDATE sync_tests SET state = 'running'`); err != nil {
		t.Fatal(err)
	}
	r.d.Shutdown(r.ctx)
	r.start()
	if got, err := r.Test(r.ctx, first.ID); err != nil || got.State != StateInterrupted || got.Ended == "" {
		t.Errorf("crashed: %+v %v", got, err)
	}
}

// A test waits while a backup runs, and does not begin during one.
func TestBackupsGoFirst(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	r.backup(true)
	if _, err := r.StartTest(r.ctx, "app", "data", "", Manual); !errors.Is(err, errBackup) {
		t.Fatalf("during a backup: %v", err)
	}
	r.backup(false)
	r.Checker = nil // no database: not needed
	first := r.startWaiting("app", "data")
	if items := r.Activity(); items[len(items)-1].Detail != "Waiting for a backup to finish" {
		t.Errorf("activity: %+v", items)
	}
	r.backup(false)
	if got := r.ended(first.ID); got.Result != Passed {
		t.Errorf("%+v", got)
	}
}

// Retention took the backup while it was tested: nothing is wrong with it.
func TestGone(t *testing.T) {
	r := newRig(t)
	tag := r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"a.db": database(t, rows("a", 1))}})
	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{"crash"}}
	row, err := r.s.FindSnapshot(r.ctx, "app", "data", tag)
	if err != nil {
		t.Fatal(err)
	}
	r.Checker.Args = []string{"sleep"}
	first, err := r.StartTest(r.ctx, "app", "data", "", Scheduled)
	if err != nil {
		t.Fatal(err)
	}
	r.untilStep(3)
	if err := r.s.RemoveSnapshot(r.ctx, "app", "data", tag, row.Manifest); err != nil {
		t.Fatal(err)
	}
	r.Tester.mu.Lock()
	r.active.cancel(errors.New("something failed"))
	r.Tester.mu.Unlock()
	if got := r.ended(first.ID); got.State != StateError || got.Code != CodeGone {
		t.Errorf("%+v", got)
	}
}

// Names that are one name on this disk do not fail a backup.
func TestNamesTheDiskCannotHold(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a disk that ignores case")
	}
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"README": []byte("a"), "readme": []byte("b")}})
	if got := r.test("app", "data"); got.Result != OddResult || codes(got) != "names" || len(got.Problems) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestStartRefusals(t *testing.T) {
	r := newRig(t)
	files := src{"files", "folder", map[string][]byte{"a": []byte("a")}}
	r.commit("one", "data", files)
	r.commit("two", "a", files)
	r.commit("two", "b", files)
	if got := r.test("one", ""); got.Job != "data" {
		t.Errorf("the only job: %+v", got)
	}
	var inv invalidError
	if _, err := r.StartTest(r.ctx, "two", "", "", Manual); !errors.As(err, &inv) || !strings.Contains(err.Error(), "a, b") {
		t.Errorf("several jobs: %v", err)
	}
	for _, c := range [][3]string{{"none", "", ""}, {"none", "a", ""}, {"one", "nope", ""}, {"one", "data", "t99"}, {"../one", "", ""}, {"one", "../x", ""}, {"one", "data", "../x"}} {
		if _, err := r.StartTest(r.ctx, c[0], c[1], c[2], Manual); err == nil {
			t.Errorf("%v started", c)
		}
	}
	if r.starting || r.Running() != nil {
		t.Error("a refused test holds the place of the next")
	}
}

func TestOnlyTheNewestAreKept(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	for range KeepTests + 3 {
		x := Test{Tenant: "app", Job: "data", Tag: "t1", Trigger: Manual, State: StateDone, Result: Passed, Started: "2026-01-01T00:00:00Z"}
		if err := r.st.begin(r.ctx, &x); err != nil {
			t.Fatal(err)
		}
		if err := r.st.end(r.ctx, x, nil); err != nil {
			t.Fatal(err)
		}
	}
	list, next, err := r.Tests(r.ctx, "app", "data", 0, 40)
	if err != nil || len(list) != 40 || next == 0 {
		t.Fatalf("%d, next %d, %v", len(list), next, err)
	}
	if list, next, err = r.Tests(r.ctx, "app", "", next, 40); err != nil || len(list) != KeepTests-40 || next != 0 {
		t.Errorf("%d, next %d, %v", len(list), next, err)
	}
}

// A few stored bytes that become many files are counted as what they take.
func TestSmallBackupBigCopy(t *testing.T) {
	r := newRig(t)
	files := map[string][]byte{}
	for i := range 300 {
		files[fmt.Sprintf("%03d", i)] = bytes.Repeat([]byte("same"), 25_000)
	}
	r.commit("app", "data", src{"files", "folder", files})
	r.set(func() { r.free = r.floor() + 20<<20 }) // 30 MB are needed
	var space noSpaceError
	if _, err := r.StartTest(r.ctx, "app", "data", "", Manual); !errors.As(err, &space) || space.need < r.floor()+30_000_000 {
		t.Errorf("%v", err)
	}
}
