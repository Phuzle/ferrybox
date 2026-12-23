//go:build unix

package pull

import (
	"bufio"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clientjs "github.com/Phuzle/ferrybox/clients/js"
	"github.com/Phuzle/ferrybox/internal/activity"
)

// home gives the client a home of its own, for its file index and outbox.
func home(t *testing.T) string {
	h := t.TempDir()
	t.Setenv("HOME", h)
	for _, k := range []string{"FERRYBOX_OUTBOX", "FERRYBOX_STATE", "FERRYBOX_NAMESPACE", "XDG_STATE_HOME"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	tmp := filepath.Join(h, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	return h
}

// leftovers are temporary folders a client left behind.
func leftovers(t *testing.T) []string {
	l, err := filepath.Glob(filepath.Join(os.TempDir(), "ferrybox-pull-*"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestPullFromThisMachine(t *testing.T) {
	node := runtimePath(t)
	h := home(t)
	r := newRig(t, nil)
	data := filepath.Join(h, "it's da ta $(x)")
	write(t, filepath.Join(data, "a.txt"), "hello")
	write(t, filepath.Join(data, "sub/ü.bin"), strings.Repeat("0123456789", 300_000))
	write(t, filepath.Join(h, "one.conf"), "conf")

	// A database in use: its newest rows are only in the WAL.
	live := filepath.Join(h, "app.db")
	db, err := sql.Open("sqlite", live+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{"CREATE TABLE t (v TEXT)", "INSERT INTO t VALUES ('first')", "INSERT INTO t VALUES ('last')"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	r.app("", App{Tenant: "shop", Runtime: RuntimeHost, Node: node}, "data",
		Source{Kind: "folder", Name: "files", Path: data}, Source{Kind: "file", Name: "conf", Path: "~/one.conf"}, Source{Kind: "sqlite", Name: "db", Path: live})
	run := r.pull("shop", "data", TriggerSchedule)
	r.wantState(run, StateDone, "")
	if run.Files != 4 || run.Stored == 0 || run.Warnings != 0 {
		t.Errorf("%+v", run)
	}
	out := r.restore("shop", "data", run.Tag)
	if got := tree(t, filepath.Join(out, "files")); len(got) != 2 || got["a.txt"] != "hello" || got["sub/ü.bin"] != strings.Repeat("0123456789", 300_000) {
		t.Errorf("restored %d files", len(got))
	}
	if b, _ := os.ReadFile(filepath.Join(out, "conf/one.conf")); string(b) != "conf" {
		t.Errorf("conf %q", b)
	}
	if got := queryText(t, filepath.Join(out, "db/app.db"), "SELECT group_concat(v) FROM t"); got != "first,last" {
		t.Errorf("database %q", got)
	}
	if l := leftovers(t); len(l) > 0 {
		t.Errorf("left behind: %v", l)
	}

	// Nothing changed: a new snapshot, next to nothing stored.
	again := r.pull("shop", "data", TriggerManual)
	r.wantState(again, StateDone, "")
	if again.Tag == run.Tag || again.Stored > 64<<10 {
		t.Errorf("second run: %+v", again)
	}

	// Activity shows it, and offers nothing for a run that worked.
	items := r.Activity()
	if len(items) != 2 || items[1].State != activity.Done || len(items[1].Actions) != 0 {
		t.Errorf("%+v", items)
	}

	// Check stores nothing and says what is wrong.
	if err := r.st.SetJob(r.ctx, "shop", Job{Job: "more", Sources: []Source{{Kind: "folder", Name: "gone", Path: "/nonexistent-ferrybox"}}}); err != nil {
		t.Fatal(err)
	}
	res, err := r.Check(r.ctx, "shop")
	if err != nil || res.OK || len(res.Sources) != 4 || !res.Sources[0].OK || res.Sources[3].OK || res.Runtime == "" {
		t.Errorf("check: %+v %v", res, err)
	}
	// A source that is not there fails the run; it is not an empty backup.
	run = r.pull("shop", "more", TriggerManual)
	r.wantState(run, StateFailed, CodeClient)
	if !strings.Contains(run.Error, "source gone") || r.snapshots("shop") != 2 {
		t.Errorf("%q, %d snapshots", run.Error, r.snapshots("shop"))
	}
}

// A push that failed left snapshots in the app's outbox: a pull sends them,
// and only the app's own.
func TestPullDrainsTheOutbox(t *testing.T) {
	node := runtimePath(t)
	h := home(t)
	cli, err := filepath.Abs("../../../clients/js/dist/cli.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cli); err != nil {
		if expectClient() {
			t.Fatal(err)
		}
		t.Skip("no client CLI: run `bun run --cwd clients/js build` first")
	}
	r := newRig(t, nil)
	write(t, filepath.Join(h, "data/a.txt"), "hello")
	keys, err := r.Sync.Store().ReceiptKeys(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []string{"shop", "other"} {
		cmd := exec.Command(node, cli, "backup", "--job", "pushed", "--folder", "f="+filepath.Join(h, "data"),
			"--url", "http://127.0.0.1:9", "--tenant", tenant, "--receipt-keys", keys[0].Key)
		cmd.Env = append(os.Environ(), "FERRYBOX_TOKEN=fbx_"+strings.Repeat("A", 43),
			"FERRYBOX_CLIENT_RETRY_MS=1", "FERRYBOX_CLIENT_RETRIES=2")
		out, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != 3 {
			t.Fatalf("push to nowhere: %v\n%s", cmd.ProcessState, out)
		}
	}
	if err := r.addTenant(r.ctx, "other"); err != nil {
		t.Fatal(err)
	}
	r.app("", App{Tenant: "shop", Runtime: RuntimeHost, Node: node}, "data", Source{Kind: "folder", Name: "f", Path: filepath.Join(h, "data")})
	run := r.pull("shop", "data", TriggerManual)
	r.wantState(run, StateDone, "")
	if log := r.logOf(run.ID); !strings.Contains(log, "outbox saved") {
		t.Errorf("the saved snapshot is not mentioned:\n%s", log)
	}
	if run.Drained != 1 || r.snapshots("shop") != 2 {
		t.Errorf("drained %d, %d snapshots\n%s", run.Drained, r.snapshots("shop"), r.logOf(run.ID))
	}
	if n := r.snapshots("other"); n != 0 {
		t.Errorf("%d snapshots of the other app came in", n)
	}
	if log := r.logOf(run.ID); !strings.Contains(log, "another app (other)") {
		t.Errorf("the other app's snapshot is not mentioned:\n%s", log)
	}
	// It is still there for its own app.
	r.app("", App{Tenant: "other", Runtime: RuntimeHost, Node: node}, "data", Source{Kind: "folder", Name: "f", Path: filepath.Join(h, "data")})
	r.MaxLog = 2 // the first line, and the one that says no more are kept
	run = r.pull("other", "data", TriggerManual)
	if run.Drained != 1 {
		t.Errorf("the other app's own pull drained %d", run.Drained)
	}
	// Saved snapshots count against the limit: the server decides how many.
	if log := r.logOf(run.ID); strings.Contains(log, "outbox saved") || !strings.Contains(log, "more lines are not kept") {
		t.Errorf("the log went over its limit:\n%s", log)
	}
}

func TestPullLimits(t *testing.T) {
	node := runtimePath(t)
	h := home(t)
	r := newRig(t, nil)
	big := make([]byte, 6<<20)
	s := sha256.Sum256([]byte("seed"))
	for i := range big { // does not compress
		if i%32 == 0 {
			s = sha256.Sum256(s[:])
		}
		big[i] = s[i%32]
	}
	write(t, filepath.Join(h, "data/big"), string(big))
	src := Source{Kind: "folder", Name: "f", Path: filepath.Join(h, "data")}
	r.app("", App{Tenant: "shop", Runtime: RuntimeHost, Node: node}, "data", src)
	limit := func(n int64) {
		if err := r.st.SetJob(r.ctx, "shop", Job{Job: "data", Sources: []Source{src}, MaxBytes: n}); err != nil {
			t.Fatal(err)
		}
	}
	limit(2 << 20)
	run := r.pull("shop", "data", TriggerManual)
	r.wantState(run, StateFailed, CodeSizeLimit)
	if run.Stored > 2<<20 || !strings.Contains(run.Error, "2.0 MiB") {
		t.Errorf("stored %d: %s", run.Stored, run.Error)
	}
	limit(20 << 20)

	low := func() (int64, error) { return DefaultMinFree + 1<<20, nil }
	r.free.Store(&low)
	run = r.pull("shop", "data", TriggerManual)
	r.wantState(run, StateFailed, CodeDiskFull)
	unknown := func() (int64, error) { return 0, errors.New("no answer") }
	r.free.Store(&unknown)
	r.wantState(r.pull("shop", "data", TriggerManual), StateFailed, CodeDiskFull)
	r.free.Store(nil)
	if n := r.snapshots("shop"); n != 0 {
		t.Fatalf("%d snapshots", n)
	}
	if free, err := diskFree(r.dir); err == nil && free > DefaultMinFree+1<<30 {
		r.wantState(r.pull("shop", "data", TriggerManual), StateDone, "")
	}
}

func TestPullCancelAndOneAtATime(t *testing.T) {
	node := runtimePath(t)
	h := home(t)
	r := newRig(t, nil)
	write(t, filepath.Join(h, "data/a"), "hello")
	r.app("", App{Tenant: "shop", Runtime: RuntimeHost, Node: node}, "data", Source{Kind: "folder", Name: "f", Path: filepath.Join(h, "data")})
	reached, unblock := r.block()
	run := r.begin("shop", "data", TriggerManual)
	waitFor(t, "an upload", reached)

	if _, err := r.StartRun(r.ctx, "shop", "data", TriggerManual, 1); !errors.Is(err, ErrRunning) {
		t.Errorf("a second run: %v", err)
	}
	// The app cannot be removed under it.
	mux := http.NewServeMux()
	for _, rt := range r.Sync.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	remove := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/v1/sync/tenants/shop", nil))
		return w
	}
	if w := remove(); w.Code != 409 || !strings.Contains(w.Body.String(), "in_use") {
		t.Errorf("removal during a run: %d %s", w.Code, w.Body)
	}
	go func() { time.Sleep(200 * time.Millisecond); unblock() }()
	if err := r.Act(r.ctx, "sync-pull:"+itoa(run.ID), activity.Cancel); err != nil {
		t.Fatal(err)
	}
	r.wantState(r.wait(run.ID), StateCancelled, "")
	if r.snapshots("shop") != 0 || len(leftovers(t)) != 0 {
		t.Error("a cancelled run left something")
	}
	if w := remove(); !strings.Contains(w.Body.String(), "confirm_needed") {
		t.Errorf("removal after it: %d %s", w.Code, w.Body)
	}

	// Stopping the daemon ends a run as interrupted.
	reached, unblock = r.block()
	run = r.begin("shop", "data", TriggerManual)
	waitFor(t, "an upload", reached)
	go func() { time.Sleep(200 * time.Millisecond); unblock() }()
	r.d.Shutdown(r.ctx)
	r.free.Store(nil)
	r.start(nil)
	got, err := r.st.Run(r.ctx, run.ID)
	if err != nil || got.State != StateInterrupted {
		t.Errorf("%+v %v", got, err)
	}
	r.wantState(r.pull("shop", "data", TriggerManual), StateDone, "")
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestPullWithoutARuntime(t *testing.T) {
	needClient(t)
	h := home(t)
	r := newRig(t, nil)
	old := filepath.Join(h, "old-node")
	write(t, old, "#!/bin/sh\nprintf FBXV18.19.0\n")
	os.Chmod(old, 0o755)
	r.app("", App{Tenant: "a", Runtime: RuntimeHost, Node: old}, "data", Source{Kind: "folder", Name: "f", Path: h})
	r.app("", App{Tenant: "b", Runtime: RuntimeHost, Node: "/nonexistent/node"}, "data", Source{Kind: "folder", Name: "f", Path: h})
	run := r.pull("a", "data", TriggerManual)
	r.wantState(run, StateFailed, CodeNoRuntime)
	if !strings.Contains(run.Error, "18.19.0") {
		t.Error(run.Error)
	}
	r.wantState(r.pull("b", "data", TriggerManual), StateFailed, CodeNoRuntime)
}

// bareClient starts the client with a daemon that sends it its code and then
// nothing at all, and returns how long it lived.
func bareClient(t *testing.T, node string, idle time.Duration) (time.Duration, int) {
	t.Helper()
	script, err := clientScript(App{Runtime: RuntimeHost, Node: node})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", script)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	s := &session{p: &Puller{Client: clientBytes(t)}, cfg: clientConfig{Tenant: "a", Job: "b", Sources: []Source{}, ReceiptKeys: []string{}, IdleSeconds: idle.Seconds()}}
	br := bufio.NewReader(out)
	if err := s.start(br, in, &stderrLines{}); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	io.Copy(io.Discard, br) // until it exits; stdin stays open
	cmd.Wait()
	return time.Since(began), cmd.ProcessState.ExitCode()
}

// The client gives up on a daemon that has gone silent, as over a dead
// network. FERRYBOX_FULL_WATCHDOG=1 waits out the real minute.
func TestWatchdog(t *testing.T) {
	node := runtimePath(t)
	home(t)
	idle := 2 * time.Second
	if os.Getenv("FERRYBOX_FULL_WATCHDOG") != "" {
		idle = DefaultIdle
	}
	lived, code := bareClient(t, node, idle)
	t.Logf("idle limit %s: exited after %s with status %d", idle, lived.Round(10*time.Millisecond), code)
	if code != 75 || lived < idle*9/10 || lived > idle*3/2+time.Second {
		t.Errorf("exited after %s with %d", lived, code)
	}
}

// A quiet but living daemon pings, so a long wait does not end the run.
func TestPingsKeepAQuietRunAlive(t *testing.T) {
	node := runtimePath(t)
	h := home(t)
	r := newRig(t, func(p *Puller) { p.Idle, p.Ping = 2*time.Second, 400*time.Millisecond })
	write(t, filepath.Join(h, "data/a"), "hello")
	r.app("", App{Tenant: "shop", Runtime: RuntimeHost, Node: node}, "data", Source{Kind: "folder", Name: "f", Path: filepath.Join(h, "data")})
	reached, unblock := r.block()
	run := r.begin("shop", "data", TriggerManual)
	waitFor(t, "an upload", reached)
	time.Sleep(5 * time.Second)
	unblock()
	r.wantState(r.wait(run.ID), StateDone, "")
}

func clientBytes(t *testing.T) []byte {
	b := clientjs.PullClient()
	if b == nil {
		t.Fatal("no client")
	}
	return b
}

// A client damaged on its way is not run.
func TestDamagedClient(t *testing.T) {
	node := runtimePath(t)
	cmd := exec.Command(node, "-e", loaderJS)
	sum := sha256.Sum256([]byte("good"))
	head, _ := json.Marshal(map[string]any{"size": 3, "sha256": hex.EncodeToString(sum[:]), "config": nil})
	cmd.Stdin = strings.NewReader(string(head) + "\nbad")
	out, _ := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != 70 || !strings.Contains(string(out), "damaged") {
		t.Errorf("%v %s", cmd.ProcessState, out)
	}
}

// A real backup of this machine, started by its schedule.
func TestScheduledBackup(t *testing.T) {
	node := runtimePath(t)
	dir := t.TempDir()
	write(t, dir+"/a.txt", "hello")
	home(t)
	r := newRig(t, nil)
	r.app("", App{Tenant: "a", Runtime: RuntimeHost, Node: node}, "a", Source{Kind: "folder", Name: "f", Path: dir})
	if _, err := r.SetSchedule(r.ctx, "a", "a", Timing{Kind: EveryHours, Hours: 1}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the backup", func() bool {
		s, err := r.Schedule(r.ctx, "a", "a")
		return err == nil && s.LastGood != "" && s.State == ScheduleWaiting
	})
	l, err := r.st.Runs(r.ctx, "a", "a", 0, 10)
	if err != nil || len(l) != 1 || l[0].Trigger != TriggerSchedule {
		t.Fatalf("%+v %v", l, err)
	}
	r.wantState(l[0], StateDone, "")
	if got := tree(t, r.restore("a", "a", l[0].Tag)+"/f"); got["a.txt"] != "hello" {
		t.Errorf("%v", got)
	}
}

// How long backups are kept can be said before there is one.
func TestRetentionBeforeTheFirstBackup(t *testing.T) {
	node := runtimePath(t)
	dir := t.TempDir()
	write(t, dir+"/a.txt", "hello")
	home(t)
	r := newRig(t, nil)
	src := Source{Kind: "folder", Name: "f", Path: dir}
	r.app("", App{Tenant: "a", Runtime: RuntimeHost, Node: node}, "a", src)
	mux := http.NewServeMux()
	for _, x := range r.Sync.Routes() {
		mux.Handle(x.Pattern, x.Handler)
	}
	put := func(job, body string, status int) (days, last, snapshots int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/v1/sync/tenants/a/jobs/"+job+"/retention", strings.NewReader(body)))
		var out struct {
			Job struct{ KeepDays, KeepLast, Snapshots int }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != status {
			t.Fatalf("%s %s: %d %s", job, body, w.Code, w.Body)
		}
		return out.Job.KeepDays, out.Job.KeepLast, out.Job.Snapshots
	}
	jobs := func() int {
		l, err := r.Sync.Store().Jobs(r.ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		return len(l)
	}
	put("nope", `{"keepDays": 90}`, http.StatusNotFound)
	put("a", `{"keepDays": -1}`, http.StatusBadRequest)
	if jobs() != 0 {
		t.Fatal("a refused request made a job")
	}
	if d, l, _ := put("a", `{"keepDays": 90}`, http.StatusOK); d != 90 || l != 7 {
		t.Errorf("keeps %d days, %d last", d, l)
	}
	put("a", `{"keepLast": 3}`, http.StatusOK)

	r.wantState(r.pull("a", "a", TriggerManual), StateDone, "")
	if d, l, n := put("a", `{"keepLast": 3}`, http.StatusOK); d != 90 || l != 3 || n != 1 {
		t.Errorf("after a backup: %d days, %d last, %d snapshots", d, l, n)
	}
	// Removing the job keeps its backups, but not a job that has none.
	if err := r.st.SetJob(r.ctx, "a", Job{Job: "b", Sources: []Source{src}}); err != nil {
		t.Fatal(err)
	}
	put("b", `{"keepDays": 1}`, http.StatusOK)
	if n := jobs(); n != 2 {
		t.Errorf("%d jobs", n)
	}
	if err := r.st.RemoveJob(r.ctx, "a", "b"); err != nil || jobs() != 1 {
		t.Errorf("%v, %d jobs", err, jobs())
	}
	if err := r.st.RemoveApp(r.ctx, "a"); err != nil || jobs() != 1 {
		t.Errorf("%v, %d jobs", err, jobs())
	}
}
