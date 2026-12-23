package drill

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
	"github.com/Phuzle/ferrybox/internal/sync/store"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case sqlitecheck.Command:
			os.Exit(sqlitecheck.Main(os.Stdin, os.Stdout))
		case "crash":
			os.Exit(3)
		case "sleep":
			time.Sleep(time.Minute)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// rig is a daemon with the sync service and a Tester, as serve has them.
type rig struct {
	*Tester
	t    *testing.T
	dir  string
	ctx  context.Context
	d    *daemon.Daemon
	sec  secrets.Store
	hc   *http.Client
	s    *store.Store
	exe  string
	tags int

	mu     sync.Mutex
	events []notify.Event
	heard  []Test
	free   int64
	clock  time.Duration // ahead of the machine's
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"log_level": "debug"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, dir: dir, ctx: context.Background(), sec: secrets.NewMemory(), exe: exe, free: 1 << 40}
	r.start()
	return r
}

func (r *rig) start() {
	r.t.Helper()
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return r.sec, nil }}
	r.Tester = &Tester{Sync: svc, NoSchedules: true, Checker: &sqlitecheck.Checker{Program: r.exe, Args: []string{sqlitecheck.Command}},
		Free: func(string) (int64, error) { r.mu.Lock(); defer r.mu.Unlock(); return r.free, nil },
		Now:  func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return time.Now().Add(r.clock) },
		OnEnd: func(t Test) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.heard = append(r.heard, t)
		},
		Notify: notify.PostFunc(func(_ context.Context, e notify.Event) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.events = append(r.events, e)
			return nil
		})}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: r.dir}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{svc, r.Tester, &activity.Registry{Sources: []activity.Source{r.Tester}}}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.d, r.s = d, svc.Store()
	r.t.Cleanup(func() { d.Shutdown(context.Background()) })
}

func (r *rig) set(f func()) { r.mu.Lock(); defer r.mu.Unlock(); f() }

func (r *rig) posted() []notify.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

// src is one source of a snapshot: files by their path in it. A nil one is a
// symlink out of the folder.
type src struct {
	name, kind string
	files      map[string][]byte
}

func ptr[T any](v T) *T { return &v }

// commit stores a snapshot, whose tag it returns.
func (r *rig) commit(tenant, job string, srcs ...src) string {
	r.t.Helper()
	must := func(err error) {
		if err != nil {
			r.t.Helper()
			r.t.Fatal(err)
		}
	}
	if err := r.s.AddPulledTenant(r.ctx, tenant); err != nil && !strings.Contains(err.Error(), "already") {
		must(err)
	}
	stored := map[string]bool{}
	put := func(b []byte) string {
		d := protocol.Digest(b)
		if stored[d] {
			return d
		}
		stored[d] = true
		_, err := r.s.PutBlob(r.ctx, tenant, d, int64(len(b)), store.Raw, bytes.NewReader(b))
		must(err)
		return d
	}
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: chunk.ID,
		Created: "2026-12-18T10:00:00Z", Client: protocol.Client{Name: "drill-test", Version: "1"}, Entries: []protocol.Entry{}}
	slices.SortFunc(srcs, func(a, b src) int { return strings.Compare(a.name, b.name) })
	for _, s := range srcs {
		m.Sources = append(m.Sources, protocol.Source{Name: s.name, Kind: s.kind})
		if s.kind == "folder" {
			m.Entries = append(m.Entries, protocol.Entry{Path: s.name, Type: "dir", Mode: ptr(uint32(0o500))})
		}
		for p, data := range s.files {
			if data == nil {
				m.Entries = append(m.Entries, protocol.Entry{Path: s.name + "/" + p, Type: "symlink", Target: ptr("/etc")})
				continue
			}
			e := protocol.Entry{Path: s.name + "/" + p, Type: "file", Mode: ptr(uint32(0o4777)), Size: ptr(int64(len(data))), Blobs: []protocol.BlobRef{}}
			for _, n := range chunk.Split(data) {
				e.Blobs = append(e.Blobs, protocol.BlobRef{Digest: put(data[:n]), Size: int64(n)})
				data = data[n:]
			}
			m.Entries = append(m.Entries, e)
		}
	}
	slices.SortFunc(m.Entries, func(a, b protocol.Entry) int { return strings.Compare(a.Path, b.Path) })
	b, err := m.Encode()
	must(err)
	r.tags++
	tag := fmt.Sprintf("t%d", r.tags)
	_, _, err = r.s.Commit(r.ctx, tenant, job, tag, put(b), int64(len(b)))
	must(err)
	return tag
}

// database is an SQLite database's bytes after stmts.
func database(t *testing.T, stmts ...string) []byte {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.db")
	d, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	d.Close()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// rows makes a table with n rows.
func rows(name string, n int) string {
	return fmt.Sprintf(`CREATE TABLE %s (id INTEGER PRIMARY KEY, secret TEXT);
		INSERT INTO %s (secret) SELECT 'TOPSECRET' || value FROM (WITH RECURSIVE n(value) AS (SELECT 1 UNION ALL SELECT value + 1 FROM n WHERE value < %d) SELECT value FROM n) WHERE %d > 0`, name, name, n, n)
}

// ended waits for the test id.
func (r *rig) ended(id int64) Test {
	r.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if r.Running() == nil {
			t, err := r.Test(r.ctx, id)
			if err != nil {
				r.t.Fatal(err)
			}
			return t
		}
	}
	r.t.Fatal("the test did not end")
	return Test{}
}

// test tests the newest snapshot, and checks that nothing is left of it.
func (r *rig) test(tenant, job string) Test {
	r.t.Helper()
	t, err := r.StartTest(r.ctx, tenant, job, "", Manual)
	if err != nil {
		r.t.Fatal(err)
	}
	t = r.ended(t.ID)
	r.clean()
	return t
}

func (r *rig) copies() []string {
	ents, _ := os.ReadDir(filepath.Join(r.dir, "sync", copiesDir))
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func (r *rig) clean() {
	r.t.Helper()
	if left := r.copies(); len(left) > 0 {
		r.t.Errorf("copies left: %v", left)
	}
}

func (r *rig) log() string {
	r.t.Helper()
	var out strings.Builder
	filepath.WalkDir(r.dir, func(p string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && strings.HasSuffix(p, ".log") {
			b, _ := os.ReadFile(p)
			out.Write(b)
		}
		return nil
	})
	if out.Len() == 0 {
		r.t.Error("there is no log")
	}
	return out.String()
}

func (r *rig) signIn() { r.hc = webtest.SignIn(r.t, r.d.DB().DB, r.d.HTTPAddr()) }

func codes(t Test) string {
	var out []string
	for _, o := range t.Odd {
		out = append(out, o.Code)
	}
	return strings.Join(out, " ")
}

func stepResults(t Test) string {
	var out []string
	for _, s := range t.Steps {
		out = append(out, s.Result)
	}
	return strings.Join(out, " ")
}

// backup starts or ends a backup, as the scheduler sees one.
func (r *rig) backup(on bool) {
	r.t.Helper()
	q := `DELETE FROM sync_runs`
	if on {
		q = `INSERT INTO sync_runs (tenant, job, trigger, attempt, mode, state, started_at) VALUES ('app', 'data', 'manual', 1, 'client', 'running', '2026-01-01T00:00:00Z')`
	}
	if _, err := r.d.DB().Exec(q); err != nil {
		r.t.Fatal(err)
	}
}

// startWaiting starts a test, and a backup before the test reads its first
// file: it returns when the test waits.
func (r *rig) startWaiting(tenant, job string) Test {
	r.t.Helper()
	for {
		got, err := r.StartTest(r.ctx, tenant, job, "", Manual)
		if err != nil {
			r.t.Fatal(err)
		}
		r.backup(true)
		for range 40 {
			if run := r.Running(); run == nil {
				break
			} else if run.Progress != nil && run.Progress.Waiting {
				return got
			}
			time.Sleep(25 * time.Millisecond)
		}
		r.backup(false)
		r.ended(got.ID)
	}
}

// open opens the newest snapshot as a test does.
func (r *rig) open(tenant, job string) *restore.Snapshot {
	r.t.Helper()
	keys, err := restore.LocalKeys(r.ctx, r.s)
	if err != nil {
		r.t.Fatal(err)
	}
	snap, err := restore.Open(r.ctx, restore.Local(r.s), restore.Ref{Tenant: tenant, Job: job, Tag: "latest"}, keys)
	if err != nil {
		r.t.Fatal(err)
	}
	return snap
}
