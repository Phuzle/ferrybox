package backup

// The lead's review of T-119 (docs/reviews/T-119), its tests made into
// checks of the fixes.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type stepFn func(context.Context, int64, string) (Restore, error)

// yes runs a step that needs a yes: once for the token, once with it.
func yes(t *testing.T, ctx context.Context, f stepFn, id int64) (Restore, error) {
	t.Helper()
	_, err := f(ctx, id, "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) {
		return Restore{}, fmt.Errorf("no token: %w", err)
	}
	return f(ctx, id, need.Token)
}

func beginPG(t *testing.T, m *Manager, snap, dump string) Restore {
	t.Helper()
	tg := Target{Kind: Postgres, Container: "c", Database: "shop"}
	_, err := m.Begin(context.Background(), "s", "db", snap, tg, opener(dump), "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) {
		t.Fatal(err)
	}
	r, err := m.Begin(context.Background(), "s", "db", snap, tg, opener(dump), need.Token)
	if err != nil {
		t.Fatal(err)
	}
	if r = waitState(t, m, r.ID); r.State != StateReady {
		t.Fatalf("%+v", r)
	}
	return r
}

// 7. The scan of SQL dumps refuses what the lead got past it.
func TestReviewScan(t *testing.T) {
	for name, bad := range map[string]string{
		"mid-line shell":     "SELECT 1 \\! touch /tmp/owned\n",
		"mid-line connect":   "SELECT 1; \\connect postgres\n",
		"program next line":  "COPY t FROM\n PROGRAM 'touch /tmp/owned';\n",
		"second statement":   "SELECT 1; ALTER ROLE app SUPERUSER;\n",
		"comment in front":   "/**/ALTER ROLE app SUPERUSER;\n",
		"fake copy in quote": "SELECT '\nCOPY t FROM stdin;\n';\n\\! touch /tmp/owned\n",
		"dollar quote":       "SELECT $x$ ; $x$; \\! id\n",
		"role grant":         "GRANT pg_read_server_files TO app;\n",
		"extension":          "CREATE EXTENSION IF NOT EXISTS adminpack WITH SCHEMA public;\n",
	} {
		d := strings.Replace(pgDump, "SET statement", bad+"SET statement", 1)
		if _, err := Inspect(Postgres, strings.NewReader(d)); !errors.Is(err, ErrRefused) {
			t.Errorf("postgres %s accepted: %v", name, err)
		}
	}
	// What pg_dump writes itself stays accepted; its extensions are kept.
	ok := strings.Replace(pgDump, "SET statement", "CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public;\nCOMMENT ON EXTENSION pgcrypto IS 'x; \\! no';\nCREATE FUNCTION f() RETURNS int LANGUAGE sql AS $_$ SELECT 1; $_$;\nSET statement", 1)
	if d, err := Inspect(Postgres, strings.NewReader(ok)); err != nil || !d.Restricted || len(d.Extensions) != 1 {
		t.Errorf("%+v %v", d, err)
	}
	my := "-- MySQL dump 10.13  Distrib 8.4.3, for Linux (x86_64)\n-- Server version\t8.4.3\n%s-- Dump completed\n"
	for name, bad := range map[string]string{
		"other database":   "DROP TABLE IF EXISTS `shop`.`users`;\n",
		"mid-line shell":   "SELECT 1 \\! touch /tmp/owned\n",
		"second statement": "SELECT 1; DROP DATABASE shop;\n",
		"comment in front": "/**/DROP DATABASE shop;\n",
		"versioned":        "/*!40000 DROP DATABASE shop */;\n",
		"trigger":          "/*!50003 CREATE*/ /*!50017 DEFINER=`root`@`localhost`*/ /*!50003 TRIGGER t BEFORE INSERT ON items FOR EACH ROW SET NEW.id = 1 */;\n",
		"gtid":             "SET @@GLOBAL.GTID_PURGED=/*!80000 '+'*/ 'x:1-5';\n",
	} {
		_, err := Inspect(MySQL, strings.NewReader(fmt.Sprintf(my, bad)))
		if !errors.Is(err, ErrRefused) {
			t.Errorf("mysql %s accepted: %v", name, err)
		}
		if name == "gtid" && (err == nil || !strings.Contains(err.Error(), "--set-gtid-purged=OFF")) {
			t.Errorf("gtid: %v", err)
		}
	}
	if _, err := Inspect(MySQL, strings.NewReader(fmt.Sprintf(my, "CREATE TABLE a (b varchar(9) DEFAULT 'x;\\\\! y');\n"))); err != nil {
		t.Error(err)
	}
}

// hookPG runs hook before the swap's command.
type hookPG struct {
	*fakePG
	hook func()
}

func (h *hookPG) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	for i, a := range argv {
		if a == "-c" && i+4 < len(argv) && argv[i+3] == "swap" && h.hook != nil {
			h.hook()
		}
	}
	return h.fakePG.Run(ctx, argv, in, out)
}

// 1. Closing the page (the request's context ends) during a swap: it goes
// on to its end, on the manager's context.
func TestReviewPageClosed(t *testing.T) {
	f := &hookPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	a := beginPG(t, m, "a", pgDump)
	ctx, cancel := context.WithCancel(context.Background())
	f.hook = func() { cancel(); time.Sleep(50 * time.Millisecond) }
	_, _ = yes(t, ctx, m.Swap, a.ID)
	r := waitFor(t, m, a.ID, func(r Restore) bool { return r.Progress == "" })
	if r.State != StateSwapped || f.dbs["shop"] != 2 {
		t.Fatalf("%+v %v", r, f.dbs)
	}
}

// 6. Two restores of one database: only the newest swap goes back, and a
// day of work is never thrown away without a yes.
func TestReviewTwoRestores(t *testing.T) {
	ctx := context.Background()
	f := &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}
	m := testManager(t, f)
	a := beginPG(t, m, "a", pgDump)
	b := beginPG(t, m, "b", strings.Replace(pgDump, "SET statement", "-- x\nSET statement", 1))
	for _, r := range []Restore{a, b} {
		if _, err := yes(t, ctx, m.Swap, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.dbs["shop"] = 777 // a day of work in B's database, the one in use
	if ra, _ := m.Get(ctx, a.ID); ra.CanGoBack || ra.SupersededBy != b.ID {
		t.Fatalf("%+v", ra)
	}
	if _, err := yes(t, ctx, m.Back, a.ID); !errors.Is(err, ErrState) {
		t.Fatalf("back on the older one: %v", err)
	}
	if _, err := m.ThrowAway(ctx, a.ID, ""); !errors.Is(err, ErrState) {
		t.Fatalf("threw away one in use: %v", err)
	}
	if f.dbs["shop"] != 777 {
		t.Fatal(f.dbs)
	}
	// Back on B, then on A: the older one has its way back again.
	if _, err := yes(t, ctx, m.Back, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := yes(t, ctx, m.Back, a.ID); err != nil {
		t.Fatal(err)
	}
	if f.dbs["shop"] != 1 || f.dbs[b.Aside] != 777 {
		t.Fatal(f.dbs)
	}
	// B was in use: throwing it away asks for a yes.
	var need *ConfirmNeeded
	if _, err := m.ThrowAway(ctx, b.ID, ""); !errors.As(err, &need) || !strings.Contains(need.Warning, "in use from") {
		t.Fatalf("no yes asked: %v", err)
	}
}

// The answer of a step comes when the database is free again: the next step
// right after it is not refused. To free it takes the manager's lock, which
// the step's own work keeps here for a moment longer.
func TestReviewFreeWithTheAnswer(t *testing.T) {
	m := testManager(t, &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30})
	r := beginPG(t, m, "a", pgDump)
	var open atomic.Bool
	_, err := m.step(context.Background(), r.ID, "", false, nil, []string{StateReady}, func(context.Context, Restore) error {
		m.mu.Lock()
		time.AfterFunc(200*time.Millisecond, func() {
			open.Store(true)
			m.mu.Unlock()
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !open.Load() {
		t.Error("the answer came while the database was still held")
	}
}

// cutPG does the rename, and then the answer is lost.
type cutPG struct {
	*fakePG
	cut bool
}

func (c *cutPG) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	n := len(c.changes())
	err := c.fakePG.Run(ctx, argv, in, out)
	if ch := c.changes(); c.cut && err == nil && len(ch) > n && strings.HasPrefix(ch[len(ch)-1], "swap") {
		c.cut = false
		return errors.New("signal: killed")
	}
	return err
}

// 2. The swap's answer is lost: the state follows what is on the server.
func TestReviewAnswerLost(t *testing.T) {
	ctx := context.Background()
	f := &cutPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	a := beginPG(t, m, "a", pgDump)
	f.cut = true
	if _, err := yes(t, ctx, m.Swap, a.ID); err != nil {
		t.Fatal(err)
	}
	if r, _ := m.Get(ctx, a.ID); r.State != StateSwapped || !r.CanGoBack || !strings.Contains(r.Warning, "answer was lost") {
		t.Fatalf("%+v", r)
	}
	if _, err := yes(t, ctx, m.Back, a.ID); err != nil {
		t.Fatal(err)
	}
}

// 2. ferrybox stopped during a swap: at start, what is on the server says
// what it did.
func TestReviewStartSettles(t *testing.T) {
	ctx := context.Background()
	f := &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}
	m := testManager(t, f)
	a := beginPG(t, m, "a", pgDump)
	f.dbs[a.Before], f.dbs["shop"] = f.dbs["shop"], f.dbs[a.Aside] // the swap took place
	delete(f.dbs, a.Aside)
	if _, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET progress = ? WHERE id = ?`, progressSwapping, a.ID); err != nil {
		t.Fatal(err)
	}
	m.Stop()
	m2 := &Manager{DB: m.DB, Engine: m.Engine}
	if err := m2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer m2.Stop()
	if r := waitFor(t, m2, a.ID, func(r Restore) bool { return r.Progress == "" }); r.State != StateSwapped {
		t.Fatalf("%+v", r)
	}
}

// 5. The database's name is asked of the container.
func TestReviewDatabaseName(t *testing.T) {
	ctx := context.Background()
	tg := Target{Kind: Postgres, Container: "c"}
	for _, c := range []struct {
		dbs          []string
		picked, want string
	}{
		{[]string{"shop", "other"}, "", "shop"}, // POSTGRES_DB in the container
		{[]string{"other"}, "", "other"},
		{[]string{"other", "shop_restore_0123abcd"}, "", "other"},
		{[]string{"a", "b"}, "b", "b"},
		{[]string{"a", "b"}, "", ""},
		{nil, "", ""},
		{[]string{"a"}, "zz", ""},
	} {
		f := &fakePG{dbs: map[string]int64{}}
		for _, n := range c.dbs {
			f.dbs[n] = 1
		}
		got, err := (&Engine{Run: f}).FindDatabase(ctx, tg, c.picked)
		if got != c.want || (c.want == "") != errors.Is(err, ErrRefused) {
			t.Errorf("%v %q: %q %v", c.dbs, c.picked, got, err)
		}
	}
}

// The links: a service keeps its job, a job its service.
func TestReviewLinks(t *testing.T) {
	ctx := context.Background()
	m := testManager(t, &fakePG{})
	l := Link{EnvironmentID: 1, Service: "db", Tenant: "app-1", Job: "db", Database: "shop"}
	if err := SaveLink(ctx, m.DB, l); err != nil {
		t.Fatal(err)
	}
	l.Database = "shop2"
	if err := SaveLink(ctx, m.DB, l); err != nil {
		t.Fatal(err)
	}
	if got, _ := LinkOf(ctx, m.DB, 1, "db"); got.Database != "shop2" {
		t.Fatal(got)
	}
	for _, bad := range []Link{{EnvironmentID: 1, Service: "db", Tenant: "app-1", Job: "other"}, {EnvironmentID: 1, Service: "cache", Tenant: "app-1", Job: "db"}} {
		if err := SaveLink(ctx, m.DB, bad); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// The rule: a swap runs under the host's lock with the app stopped.
func TestQuietScript(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("docker", `echo "$*" >>`+log+`
case $1 in ps) printf 'id1 shop_production_v3\nid2 shop_production_data\n' ;; esac
`)
	stub("flock", `[ -z "${FLOCK_FAIL-}" ] || exit 1; [ -e /dev/fd/9 ] || exit 2`)
	run := func(env ...string) (string, error) {
		cmd := exec.Command("sh", "-c", quietScript(filepath.Join(dir, "lock")), "sh", "shop", "production", "--", "sh", "-c", `echo swapped; [ ! -e /dev/fd/9 ] || echo fd9 left open`)
		cmd.Env = append(append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH")), env...)
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := run()
	b, _ := os.ReadFile(log)
	if err != nil || strings.TrimSpace(out) != "swapped" || !strings.Contains(string(b), "stop id1\n") || !strings.Contains(string(b), "start id1\n") || strings.Contains(string(b), "id2") {
		t.Fatalf("%q %v\n%s", out, err, b)
	}
	out, err = run("FLOCK_FAIL=1")
	if err != nil || strings.TrimSpace(out) != busyLine {
		t.Fatalf("busy: %q %v", out, err)
	}
	// What quietRunner makes of it.
	q := quietRunner{r: runnerFunc(func(context.Context, []string, io.Reader, io.Writer) error { return nil }), app: "shop", env: "production"}
	var warn []string
	q.warn = &warn
	q.r = runnerFunc(func(_ context.Context, _ []string, _ io.Reader, w io.Writer) error {
		_, err := io.WriteString(w, busyLine+"\n")
		return err
	})
	if err := q.Run(context.Background(), []string{"true"}, nil, nil); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	q.r = runnerFunc(func(_ context.Context, _ []string, _ io.Reader, w io.Writer) error {
		_, err := io.WriteString(w, "out\n"+warnPrefix+"the app did not start again\n")
		return err
	})
	var o strings.Builder
	if err := q.Run(context.Background(), []string{"true"}, nil, &o); err != nil || o.String() != "out\n" || len(warn) != 1 {
		t.Fatalf("%q %v %v", o.String(), warn, err)
	}
}

type runnerFunc func(context.Context, []string, io.Reader, io.Writer) error

func (f runnerFunc) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	return f(ctx, argv, in, out)
}

func TestPGLoadFilter(t *testing.T) {
	in := "CREATE TABLE t (a text);\nALTER TABLE public.t OWNER TO app;\nCOMMENT ON EXTENSION pgcrypto IS 'x';\nCOPY t (a) FROM stdin;\nALTER TABLE x OWNER TO y;\n\\.\nSELECT 1;\n"
	b, err := io.ReadAll(pgLoadFilter(strings.NewReader(in)))
	want := "CREATE TABLE t (a text);\nCOPY t (a) FROM stdin;\nALTER TABLE x OWNER TO y;\n\\.\nSELECT 1;\n"
	if err != nil || string(b) != want {
		t.Fatalf("%q %v", b, err)
	}
	for v, want := range map[string]bool{"17.6 (Debian)": true, "17.5": false, "16.10": true, "18.0": true, "12.22": false} {
		if psqlRestricts(v) != want {
			t.Errorf("%s", v)
		}
	}
}

// 3. The mongo swap script, run by node with a stand-in server, while the
// app writes to a collection that has just moved: the old data goes back,
// and what the app wrote is kept aside.
type grab struct{ code string }

func (g *grab) Run(_ context.Context, argv []string, _ io.Reader, out io.Writer) error {
	g.code = argv[len(argv)-2]
	_, err := io.WriteString(out, "FBX {}\n")
	return err
}

func TestReviewMongoBusy(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	g := &grab{}
	d := &mongoDriver{r: g, t: Target{Kind: MongoDB, Container: "c", Database: "shop"}}
	if err := d.swap(context.Background(), "aside", "before", "k"); err != nil {
		t.Fatal(err)
	}
	stub := `
const S = {shop: {orders: 'old', users: 'old'}, aside: {orders: 'restored', users: 'restored'}};
const print = (x) => console.log(x), quit = () => { fin(); process.exit(0); };
const fin = () => console.log('END ' + JSON.stringify(S));
process.on('uncaughtException', (e) => { console.log('SCRIPT DIED ' + e.message); fin(); process.exit(1); });
const JS = {};
const coll = {insertOne: (d) => { JS[d._id] = JSON.parse(JSON.stringify(d)); }, updateOne: (q, u) => { Object.assign(JS[q._id], u.$set); },
  deleteOne: (q) => { delete JS[q._id]; }, findOne: (q) => JS[q._id] || null, countDocuments: () => Object.keys(JS).length};
const api = (n) => ({
  getCollection: () => coll,
  getCollectionInfos: (f) => f.type === 'view' ? [] : Object.keys(S[n] || {}).map((name) => ({name})),
  runCommand: (c) => { // mongosh throws when the server says ok: 0
    const [a, ...ac0] = c.renameCollection.split('.'), [b, ...bc0] = c.to.split('.'), ac = ac0.join('.'), bc = bc0.join('.');
    if ((S[b] || {})[bc] !== undefined) throw new Error('target namespace exists');
    (S[b] = S[b] || {})[bc] = S[a][ac]; delete S[a][ac];
    if (a === 'shop' && ac === 'users') S.shop.users = 'written by the app during the swap';
    return {ok: 1};
  }});
const db = {getSiblingDB: api, getMongo: () => ({getDBNames: () => Object.keys(S)})};
`
	p := filepath.Join(t.TempDir(), "s.js")
	if err := os.WriteFile(p, []byte(stub+g.code+"\nfin();\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command(node, p).CombinedOutput()
	if !strings.Contains(string(out), `"shop":{"orders":"old"`) && !strings.Contains(string(out), `"shop":{"users":"old"`) {
		t.Errorf("the old data was not moved back: the app runs on a database without it\n%s", out)
	}
	if !strings.Contains(string(out), "written by the app") {
		t.Errorf("what the app wrote is gone\n%s", out)
	}
}

// mgrFor is testManager for a fake that is not a *fakePG.
func mgrFor(t *testing.T, r Runner) *Manager {
	t.Helper()
	m := testManager(t, &fakePG{})
	m.Stop()
	m2 := &Manager{DB: m.DB, Engine: &Engine{Run: r}, Tokens: m.Tokens}
	if err := m2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m2.Stop)
	return m2
}

// waitFor waits until ok says yes of restore id.
func waitFor(t *testing.T, m *Manager, id int64, ok func(Restore) bool) Restore {
	t.Helper()
	var r Restore
	for range 200 {
		var err error
		if r, err = m.Get(context.Background(), id); err == nil && ok(r) {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("waited: %+v", r)
	return r
}
