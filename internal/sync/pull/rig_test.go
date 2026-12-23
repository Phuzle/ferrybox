package pull

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	clientjs "github.com/Phuzle/ferrybox/clients/js"
	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
)

// expectClient: CI builds the client first and says so; then a missing
// client or runtime fails the tests that need them instead of skipping.
func expectClient() bool { return os.Getenv("FERRYBOX_EXPECT_CLIENT") != "" }

func needClient(t *testing.T) {
	t.Helper()
	if clientjs.PullClient() == nil {
		if expectClient() {
			t.Fatal("the pull client is not built in")
		}
		t.Skip("no pull client: run `bun run --cwd clients/js build` first")
	}
}

// runtimePath is the Node or bun the tests on this machine run the client
// with: $FERRYBOX_TEST_RUNTIME (CI's matrix), else node, else bun.
func runtimePath(t *testing.T) string {
	t.Helper()
	needClient(t)
	names := []string{"node", "bun"}
	if r := os.Getenv("FERRYBOX_TEST_RUNTIME"); r != "" {
		names = []string{r}
	}
	for _, n := range names {
		// The program itself, not a version manager's shim: those need the
		// real HOME.
		out, err := exec.Command(n, "-e", "process.stdout.write(process.execPath)").Output()
		if err == nil && len(out) > 0 {
			v, _ := exec.Command(string(out), "--version").Output()
			t.Logf("runtime: %s %s", out, strings.TrimSpace(string(v)))
			return string(out)
		}
	}
	if expectClient() {
		t.Fatalf("none of %v runs here", names)
	}
	t.Skip("no Node or bun here")
	return ""
}

// rig is a daemon with the sync service and a Puller, as serve has them.
type rig struct {
	*Puller
	t    *testing.T
	dir  string
	ctx  context.Context
	d    *daemon.Daemon
	sec  secrets.Store
	free atomic.Pointer[func() (int64, error)] // what Puller.Free answers
}

func newRig(t *testing.T, change func(*Puller)) *rig {
	t.Helper()
	dir, err := os.MkdirTemp(realTmp, "fb") // short: the socket's path is limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	r := &rig{t: t, dir: dir, ctx: context.Background(), sec: secrets.NewMemory()}
	r.start(change)
	return r
}

func (r *rig) start(change func(*Puller)) {
	r.t.Helper()
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return r.sec, nil }}
	r.Puller = &Puller{Sync: svc, Free: func(dir string) (int64, error) {
		if f := r.free.Load(); f != nil {
			return (*f)()
		}
		return diskFree(dir)
	}}
	svc.Pulled = r.Puller.HasJob
	services := []daemon.Service{svc}
	if change != nil {
		change(r.Puller)
	}
	if r.Askpass != nil {
		services = append(services, r.Askpass)
	}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: r.dir}, HTTPAddr: "127.0.0.1:0",
		Services: append(services, r.Puller)})
	if err != nil {
		r.t.Fatal(err)
	}
	r.d = d
	r.t.Cleanup(func() { d.Shutdown(context.Background()) })
}

// app makes connection "c" (to host), an app and its job.
func (r *rig) app(host string, a App, job string, srcs ...Source) {
	r.t.Helper()
	must := func(err error) {
		if err != nil {
			r.t.Helper()
			r.t.Fatal(err)
		}
	}
	a.Connection = "c-" + a.Tenant
	must(r.st.AddConnection(r.ctx, a.Connection, host))
	must(r.addTenant(r.ctx, a.Tenant))
	must(r.st.SetApp(r.ctx, a))
	must(r.st.SetJob(r.ctx, a.Tenant, Job{Job: job, Sources: srcs}))
}

func (r *rig) begin(tenant, job, trigger string) Run {
	r.t.Helper()
	run, err := r.StartRun(r.ctx, tenant, job, trigger, 1)
	if err != nil {
		r.t.Fatal(err)
	}
	return run
}

// wait returns the run once it has ended.
func (r *rig) wait(id int64) Run {
	r.t.Helper()
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		run, err := r.st.Run(r.ctx, id)
		if err != nil {
			r.t.Fatal(err)
		}
		if run.State != StateRunning {
			return run
		}
	}
	r.t.Fatalf("run %d did not end:\n%s", id, r.logOf(id))
	return Run{}
}

func (r *rig) pull(tenant, job, trigger string) Run {
	r.t.Helper()
	return r.wait(r.begin(tenant, job, trigger).ID)
}

func (r *rig) logOf(id int64) string {
	lines, err := r.st.Log(r.ctx, id, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Text + "\n")
	}
	return b.String()
}

func (r *rig) wantState(run Run, state, code string) {
	r.t.Helper()
	if run.State != state || run.Code != code {
		r.t.Fatalf("run ended %s (%s) %q, want %s (%s)\n%s", run.State, run.Code, run.Error, state, code, r.logOf(run.ID))
	}
}

// restore writes a snapshot to a new folder and returns it.
func (r *rig) restore(tenant, job, tag string) string {
	r.t.Helper()
	keys, err := restore.LocalKeys(r.ctx, r.Sync.Store())
	if err != nil {
		r.t.Fatal(err)
	}
	snap, err := restore.Open(r.ctx, restore.Local(r.Sync.Store()), restore.Ref{Tenant: tenant, Job: job, Tag: tag}, keys)
	if err != nil {
		r.t.Fatal(err)
	}
	to := filepath.Join(r.t.TempDir(), "out")
	res, err := snap.ToDir(r.ctx, to, restore.Options{})
	if err != nil || len(res.Problems) > 0 {
		r.t.Fatalf("restore: %v %+v", err, res)
	}
	return to
}

func (r *rig) snapshots(tenant string) int64 {
	r.t.Helper()
	list, err := r.Sync.Store().Tenants(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, t := range list {
		if t.Name == tenant {
			return t.Snapshots
		}
	}
	return 0
}

// block makes uploads wait (each asks for the free space first) until the
// returned func is called; reached is closed when the first one waits.
func (r *rig) block() (reached <-chan struct{}, unblock func()) {
	in, out := make(chan struct{}), make(chan struct{})
	var first, open atomic.Bool
	f := func() (int64, error) {
		if first.CompareAndSwap(false, true) {
			close(in)
		}
		<-out
		return 1 << 50, nil
	}
	r.free.Store(&f)
	unblock = func() {
		if open.CompareAndSwap(false, true) {
			close(out)
		}
	}
	r.t.Cleanup(unblock)
	return in, unblock
}

func waitFor(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(60 * time.Second):
		t.Fatalf("waited too long for %s", what)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("not within 20 s: %s", what)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tree is a folder's files and their contents.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// queryText runs a query that gives one text on a SQLite file.
func queryText(t *testing.T, file, q string) string {
	t.Helper()
	d, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var s string
	if err := d.QueryRow(q).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s
}

// realTmp is the temporary folder before a test gives the client its own.
var realTmp = os.TempDir()
