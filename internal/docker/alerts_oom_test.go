package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kernelText is a kernel's log: lines at seconds since it started, after how
// long it runs.
func kernelText(uptime float64, lines ...string) func() ([]byte, error) {
	return func() ([]byte, error) {
		return []byte(fmt.Sprintf("%.2f 1000.00\n", uptime) + strings.Join(lines, "\n") + "\n"), nil
	}
}

func globalKill(ts float64, group, task string, pid int, kb int) string {
	return fmt.Sprintf(`[%12.6f] oom-kill:constraint=CONSTRAINT_NONE,nodemask=(null),cpuset=x,mems_allowed=0,global_oom,task_memcg=%s,task=%s,pid=%d,uid=999
[%12.6f] Out of memory: Killed process %d (%s) total-vm:5000000kB, anon-rss:%dkB, file-rss:0kB, shmem-rss:0kB, UID:999 pgtables:3800kB oom_score_adj:0`, ts, group, task, pid, ts+0.01, pid, task, kb)
}

func ownKill(ts float64, id, task string, pid int, kb int) string {
	group := "/system.slice/docker-" + id + ".scope"
	return fmt.Sprintf(`<6>[%12.6f] oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=docker-%s.scope,mems_allowed=0,oom_memcg=%s,task_memcg=%s/init,task=%s,pid=%d,uid=0
<3>[%12.6f] Memory cgroup out of memory: Killed process %d (%s) total-vm:900000kB, anon-rss:%dkB, file-rss:1024kB, shmem-rss:0kB, UID:0 pgtables:700kB oom_score_adj:0`, ts, id, group, group, task, pid, ts+0.01, pid, task, kb)
}

func (g *alertRig) die(name string, exit int) {
	c := g.box(name)
	c.State, c.Usage, c.Since = StateStopped, nil, g.at
	g.event(Event{At: g.at, Action: "die", ID: c.ID, Name: name, Exit: &exit})
}

func (g *alertRig) readKernel() { g.Alerts.kernel(context.Background(), g.at) }

func TestParseKills(t *testing.T) {
	text, _ := kernelText(5000,
		"[ 100.000001] eth0: link up",
		globalKill(4000, "/docker/"+id64(1), "mongod", 77, 1000),
		globalKill(4001.5, "/user.slice/session-1.scope", "stress, or (so)", 78, 2000),
		ownKill(4100, id64(2), "vector", 79, 261120),
		"[ 4200.000000] Memory cgroup out of memory: Killed process 80 (node) total-vm:1kB, anon-rss:5kB, file-rss:6kB",
		"[ nonsense",
	)()
	uptime, kills := parseKills(string(text))
	if uptime != 5000 || len(kills) != 4 {
		t.Fatalf("%v %+v", uptime, kills)
	}
	for i, want := range []kill{
		{ts: 4000.01, process: "mongod", pid: 77, container: id64(1), memory: 1000 << 10},
		{ts: 4001.51, process: "stress, or (so)", pid: 78, memory: 2000 << 10},
		{ts: 4100.01, process: "vector", pid: 79, container: id64(2), own: true, memory: (261120 + 1024) << 10},
		{ts: 4200, process: "node", pid: 80, own: true, memory: 11 << 10},
	} {
		if math.Abs(kills[i].ts-want.ts) < 0.001 {
			want.ts = kills[i].ts
		}
		if kills[i] != want {
			t.Errorf("%d: %+v, want %+v", i, kills[i], want)
		}
	}
	if up, kills := parseKills("something else\n"); up != 0 || kills != nil {
		t.Errorf("%v %v", up, kills)
	}
}

func TestAlertMachineOOM(t *testing.T) {
	g := newAlertRig(t)
	for _, n := range []string{"clickhouse", "mongo-1", "mongo-2", "worker", "web"} {
		g.box(n)
	}
	g.box("clickhouse").Usage = &Usage{Memory: 6 * gb}
	g.box("mongo-1").Temporary = true
	for i := range 180 {
		g.Engine.store.add("clickhouse", g.at.Add(time.Duration(i-180)*time.Minute), sample{memory: gb + int64(i)*5*gb/180})
		g.Engine.store.add(machineName, g.at.Add(time.Duration(i-180)*time.Minute), sample{memory: 9 * gb})
	}
	g.machine.MemoryUsed = 15*gb + gb/2
	g.run(20 * time.Second)
	// The kernel's clock is 40 minutes behind, as after a sleep: Docker's event
	// says when it was.
	g.kernel = kernelText(9000,
		globalKill(100, "/docker/"+g.box("web").ID, "old", 5, 1),
		globalKill(6600, "/docker/"+g.box("mongo-1").ID, "mongod", 48213, 1677721),
		globalKill(6608, "/docker/"+g.box("mongo-2").ID, "mongod", 48377, 1572864),
		globalKill(6609, "/system.slice/cron.service", "backup", 48400, 1024))
	killed := g.at
	if !g.event(Event{At: g.at, Action: "oom", ID: g.box("mongo-1").ID, Name: "mongo-1"}) {
		t.Fatal("the kernel's log is to be read")
	}
	g.die("mongo-1", 137)
	g.at = g.at.Add(8 * time.Second)
	g.die("mongo-2", 137)
	g.at = g.at.Add(4 * time.Second)
	g.die("worker", 1)
	g.readKernel()
	e := g.said("alert: Docker ran out of memory")[0]
	if e.Body != "The kernel ended 3 processes in 2 containers to free memory." || g.reads != 1 {
		t.Errorf("%q, read %d times", e.Body, g.reads)
	}
	d := g.one()
	if !d.Urgent || d.Container != "" || d.Kernel != kernelRead || len(d.Killed) != 3 || d.Killed[0].Container != "mongo-1" || d.Killed[0].Memory != 1677721<<10 || d.Killed[2].Container != "" || !d.At.Equal(killed.Add(10*time.Millisecond)) && d.At.Sub(killed).Abs() > 20*time.Millisecond {
		t.Errorf("%+v", d)
	}
	if len(d.Possibly) != 1 || d.Possibly[0].Container != "worker" || d.Possibly[0].Exit != 1 {
		t.Errorf("possibly: %+v", d.Possibly)
	}
	if len(d.Growing) != 1 || d.Growing[0].Container != "clickhouse" || d.Chart == nil {
		t.Errorf("growing: %+v", d.Growing)
	}
	if n := len(d.Todo); n != 2 || d.Todo[0].Fix.Container != "clickhouse" || d.Todo[1].Fix.Do != FixRules {
		t.Errorf("todo: %+v", d.Todo)
	}
	has(t, "steps", steps(d), "clickhouse starts to grow", "The kernel ends 3 processes in 9 seconds", "possibly because of this")

	// One more a bit later is the same alert. What was read is not read twice.
	g.at = g.at.Add(20 * time.Second)
	g.die("web", 1)
	g.die("clickhouse", 137)
	more := kernelText(9041, globalKill(6600, "/docker/"+g.box("mongo-1").ID, "mongod", 48213, 1677721), globalKill(6640, "/docker/"+g.box("clickhouse").ID, "clickhouse", 1, 9))
	g.kernel = more
	g.readKernel()
	g.said()
	if d := g.one(); len(d.Killed) != 4 || d.Killed[3].Container != "clickhouse" || !strings.Contains(d.Body, "4 processes") || len(d.Possibly) != 2 {
		t.Errorf("%+v", d)
	}
	g.drop("mongo-2")
	g.machine.MemoryUsed = 6 * gb
	g.run(3 * time.Minute)
	g.said("recovered: Docker has memory again")
	g.none()
	if d := g.page(d.ID); !d.Killed[1].Gone || d.Killed[0].Gone || d.Fix != nil {
		t.Errorf("%+v", d.Killed)
	}
}

func TestAlertContainerOOM(t *testing.T) {
	g := newAlertRig(t)
	c := g.box("vector")
	c.MemLimit, c.Usage = 256<<20, &Usage{Memory: 250 << 20}
	g.run(20 * time.Second)
	hit := func(ts float64) {
		c := g.box("vector")
		g.event(Event{At: g.at, Action: "oom", ID: c.ID, Name: "vector"})
		g.die("vector", 137)
		c.State, c.Restarts, c.Usage = StateRunning, c.Restarts+1, &Usage{Memory: 100 << 20}
		g.kernel = kernelText(ts+3, ownKill(ts, c.ID, "vector", int(ts), 261120))
	}
	hit(7000)
	g.at = g.at.Add(3 * time.Second)
	g.readKernel()
	e := g.said("alert: vector hit its memory limit")[0]
	if e.Body != "Its own limit of 256 MB. Docker as a whole had memory left." {
		t.Errorf("%q", e.Body)
	}
	d := g.one()
	if d.Urgent || d.Tone != toneWarn || d.Container != "vector" || len(d.Killed) != 1 || d.Todo[0].Text != "Raise its limit to 512 MB" {
		t.Errorf("%+v", d)
	}
	// It goes on: how is known, so nothing is read again and nobody told.
	for i := range 4 {
		g.run(4 * time.Minute)
		hit(float64(7240 + 240*i))
		g.at = g.at.Add(3 * time.Second)
		g.readKernel()
	}
	g.said()
	if g.reads != 1 {
		t.Errorf("read %d times", g.reads)
	}
	has(t, "steps", steps(g.one()), "It hits its limit again")
	g.run(11 * time.Minute)
	g.said("recovered: vector runs normally again")
}

// Without the kernel's log only what Docker said is told.
func TestAlertOOMUnread(t *testing.T) {
	g := newAlertRig(t)
	g.box("web")
	g.box("job")
	g.run(20 * time.Second)
	kill := func(name string) {
		g.event(Event{At: g.at, Action: "kill", ID: g.box(name).ID, Name: name})
	}
	// Someone asked for this one.
	kill("job")
	g.at = g.at.Add(10 * time.Second)
	g.die("job", 137)
	g.readKernel()
	if g.reads != 0 {
		t.Error("the kernel's log was read for a stop that was asked for")
	}
	// 137 alone proves nothing.
	g.die("job", 137)
	g.readKernel()
	g.said()
	if g.reads != 1 {
		t.Errorf("read %d times", g.reads)
	}
	g.event(Event{At: g.at, Action: "oom", ID: g.box("web").ID, Name: "web"})
	g.readKernel()
	e := g.said("alert: web ran out of memory")[0]
	has(t, "body", e.Body, "Docker says so", "is not known")
	if d := g.one(); d.Kernel != kernelUnread || len(d.Killed) != 0 {
		t.Errorf("%+v", d)
	}
	// Memory was low: possibly.
	g.machine.MemoryUsed = 15 * gb
	g.run(20 * time.Second)
	g.die("job", 137)
	g.readKernel()
	g.said() // the alert about Docker's memory may still come
	has(t, "body", g.openOf(AlertOOM, "job").Body, "possibly")
	g.machine.MemoryUsed = 8 * gb
	g.run(10 * time.Second)
	g.said("alert: job was killed") // it did not

	// Read, and nothing in it: it was for another reason.
	g = newAlertRig(t)
	g.box("job")
	g.run(20 * time.Second)
	g.kernel = kernelText(9000, ownKill(10, g.box("job").ID, "old", 3, 9))
	g.die("job", 137)
	g.readKernel()
	g.said()
	g.none()
	// How often it is read has a limit.
	if d := g.kernelWait(g.at.Add(time.Second)); d != oomReadEvery-time.Second {
		t.Errorf("wait %s", d)
	}
	if d := g.kernelWait(g.at.Add(time.Hour)); d != oomGather {
		t.Errorf("wait %s", d)
	}
}

func TestKernelLog(t *testing.T) {
	mac := newFakeMac(t, "default")
	var asked string
	mac.sys.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		asked = name + " " + strings.Join(args, " ")
		return []byte("1.00 2.00\n[ 1.0] oom-kill:x\n[ 1.0] other\n"), nil
	}
	lima := filepath.Join(mac.home, ".colima/_lima/colima")
	if _, err := mac.sys.kernelLog(short(t), place{lima: lima}); err != nil || !strings.Contains(asked, "ControlPath=none") || !strings.Contains(asked, "sudo -n dmesg") {
		t.Errorf("%v %s", err, asked)
	}
	// A Docker in a machine that ferrybox cannot look into: this computer's
	// own log is another kernel's.
	asked = ""
	if _, err := mac.sys.kernelLog(short(t), place{}); !errors.Is(err, errNoLoad) || asked != "" {
		t.Errorf("%v %q", err, asked)
	}
	if err := os.MkdirAll(mac.sys.proc, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mac.sys.proc, "uptime"), []byte("77.50 9.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, err := mac.sys.kernelLog(short(t), place{}); err != nil || asked != "dmesg " || text != "77.50 9.00\n[ 1.0] oom-kill:x\n" {
		t.Errorf("%v %q %q", err, asked, text)
	}
}

// What is read once from Docker, with the secrets taken out.
func TestAlertWords(t *testing.T) {
	g := newAlertRig(t)
	mux := http.NewServeMux()
	id := g.box("worker").ID
	mux.HandleFunc("GET /v1.44/containers/{name}/json", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"Id": id, "Name": "/" + r.PathValue("name"), "Config": map[string]any{"Tty": true},
			"State": map[string]any{"Status": "running", "Health": map[string]any{"Status": "unhealthy", "FailingStreak": 4,
				"Log": []map[string]any{{"Output": "old"}, {"Output": "connection refused\nAPI_TOKEN=hunter2\x1b[31m\n"}}}}})
	})
	mux.HandleFunc("GET /v1.44/containers/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tail") != "15" || r.URL.Query().Get("follow") != "" {
			t.Errorf("asked %s", r.URL)
		}
		io.WriteString(w, "2026-06-01T10:00:00Z connecting to postgres://app:hunter2@db/x\n2026-06-01T10:00:01Z error: no table jobs\n")
	})
	cl := fakeDocker(t, mux)
	g.Engine.client = cl
	g.Control = &Control{Engine: g.Engine, Hide: HideText}

	g.box("worker").State = StateUnhealthy
	g.run(10 * time.Second)
	e := g.said("alert: worker fails its health check")[0]
	if e.Body != "4 times in a row: connection refused." {
		t.Errorf("%q", e.Body)
	}
	if out := g.one().Output; out == nil || strings.Contains(out.Text, "hunter2") || !strings.Contains(out.Text, "refused\nAPI_TOKEN="+Hidden) {
		t.Errorf("%+v", out)
	}
	g.box("worker").State = StateRunning
	g.run(6 * time.Minute)
	g.said("recovered: worker is healthy again")
	for range 6 {
		g.box("worker").Restarts++
		g.run(10 * time.Second)
	}
	g.said("alert: worker keeps restarting")
	if out := g.one().Output; out == nil || out.Text != "connecting to postgres://"+Hidden+"@db/x\nerror: no table jobs" {
		t.Errorf("%+v", out)
	}
}

func TestLimitFor(t *testing.T) {
	const mb = 1 << 20
	for peak, want := range map[int64]int64{50 * mb: 128 * mb, 256 * mb: 512 * mb, 640 * mb: 1024 * mb, 6 * gb: 7*gb + gb/2, 4 * gb: 5 * gb} {
		if got := limitFor(peak); got != want {
			t.Errorf("%s: %s, want %s", bytesText(peak), bytesText(got), bytesText(want))
		}
	}
}
