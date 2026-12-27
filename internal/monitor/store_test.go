package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

func newStore(t testing.TB) (store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "h.db")
	d, err := openHostDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return store{d.DB}, path
}

func TestPack(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, wide := range []bool{true, false} {
		in := make([]point, 60)
		for i := range in {
			if r.IntN(4) == 0 {
				continue
			}
			in[i].ok = true
			for _, m := range orderOf(wide) {
				in[i].v[m] = r.Int64N(1 << uint(1+r.IntN(40)))
			}
			in[i].v[mCPUMax] = in[i].v[mCPU] + r.Int64N(100)
		}
		b := pack(in, wide)
		if got := unpack(b, 60, wide); !reflect.DeepEqual(got, in) {
			t.Fatalf("wide %v: got %v\nwant %v", wide, got, in)
		}
		// Damaged ones are no reason to fall over.
		for i := range b {
			unpack(b[:i], 60, wide)
			c := slices.Clone(b)
			c[i] ^= 0xff
			unpack(c, 60, wide)
		}
	}
	if got := pack(make([]point, 40), true); len(got) != 40 {
		t.Errorf("40 empty points are %d bytes", len(got))
	}
}

func TestMerge(t *testing.T) {
	p := func(cpu, most, mem int64) point {
		return point{true, [metrics]int64{mCPU: cpu, mCPUMax: most, mMemory: mem}}
	}
	if got := merge([]point{p(10, 90, 4), {}, p(20, 30, 8)}); got != p(15, 90, 6) {
		t.Errorf("%+v", got)
	}
	if merge([]point{{}, {}}).ok {
		t.Error("nothing measured is something")
	}
}

// sampled puts samples in a store as a visit does.
func sampled(t testing.TB, st store, now time.Time, h probe.Head, names map[string]name, samples []probe.Sample) {
	t.Helper()
	a := answer{head: h, samples: samples}
	b := a.batchOf(names, 0, now, nil)
	if err := st.put(context.Background(), b, now); err != nil {
		t.Fatal(err)
	}
}

func points(t testing.TB, st store, series, long string, now time.Time) History {
	t.Helper()
	p, _ := spanNamed(long)
	h, err := st.history(context.Background(), series, p, now)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSameSampleTwiceAndLate(t *testing.T) {
	st, _ := newStore(t)
	var list []probe.Sample
	for at := noon.Unix() - 3600 + 60; at <= noon.Unix(); at += 60 {
		list = append(list, probe.Sample{At: at, Step: 60, CPU: float64(at % 97), Memory: at % 1000 << 20})
	}
	// The newer half first, then all of it, twice.
	sampled(t, st, noon, probe.Head{}, nil, list[30:])
	sampled(t, st, noon, probe.Head{}, nil, list)
	once := points(t, st, "", "24h", noon)
	hours := points(t, st, "", "30d", noon)
	sampled(t, st, noon, probe.Head{}, nil, list)
	if got := points(t, st, "", "24h", noon); !reflect.DeepEqual(got, once) {
		t.Error("the same samples again changed the history")
	}
	if got := points(t, st, "", "30d", noon); !reflect.DeepEqual(got, hours) {
		t.Error("the same samples again changed the hours")
	}
	if n := measuredIn(once.CPU); n != 12 {
		t.Errorf("%d points of 5 minutes in an hour", n)
	}
	sum := 0.0
	for _, x := range list {
		sum += x.CPU
	}
	for _, v := range hours.CPU {
		if v != nil && math.Abs(*v-sum/60) > 0.01 {
			t.Errorf("the hour's average is %v, not %v", *v, sum/60)
		}
	}
	var rows int
	st.conn.QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&rows)
	if rows != 2 {
		t.Errorf("%d blocks for an hour of minutes", rows)
	}
}

func TestHistoryHasGaps(t *testing.T) {
	st, _ := newStore(t)
	var list []probe.Sample
	for at := noon.Unix() - 3585; at <= noon.Unix(); at += 15 {
		if at > noon.Unix()-1800 && at <= noon.Unix()-900 {
			continue // it was off
		}
		list = append(list, probe.Sample{At: at, Step: 15, CPU: 5, Load: 1.25, Disks: []int64{7 << 30}})
	}
	sampled(t, st, noon, probe.Head{Disks: []probe.Disk{{Mount: "/", Size: 1 << 40}}}, nil, list)
	h := points(t, st, "", "1h", noon)
	if n := measuredIn(h.CPU); n != 179 && n != 180 {
		t.Fatalf("%d points of 180", n)
	}
	for i, v := range h.CPU {
		at := h.From.Unix() + int64(i)*15
		if off := at >= noon.Unix()-1800 && at < noon.Unix()-900; off != (v == nil) && at < noon.Unix() && at > noon.Unix()-3585 {
			t.Fatalf("at %v: %v", when(at), v)
		}
	}
	if got := *h.Load[100]; got != 1.25 {
		t.Errorf("load %v", got)
	}
	if got := *h.Disk[100]; got != 7<<30 {
		t.Errorf("disk %v", got)
	}
}

func TestContainersKeepTheirName(t *testing.T) {
	st, _ := newStore(t)
	use := func(id string) map[string]probe.Use { return map[string]probe.Use{id: {CPU: 3, Memory: 50 << 20}} }
	old, new := "aaaaaaaaaaaa", "bbbbbbbbbbbb"
	names := map[string]name{old: {"web", false}, new: {"web", true}}
	var list []probe.Sample
	for at := noon.Unix() - 540; at <= noon.Unix(); at += 60 {
		id := old
		if at > noon.Unix()-300 {
			id = new
		}
		list = append(list, probe.Sample{At: at, Step: 60, Containers: use(id)})
	}
	sampled(t, st, noon, probe.Head{}, names, list)
	if n := measuredIn(points(t, st, "web", "24h", noon).CPU); n < 2 {
		t.Errorf("%d points", n)
	}
	p, _ := spanNamed("1h")
	if _, err := st.history(context.Background(), "db", p, noon); err != errNoSeries {
		t.Errorf("a container that never was: %v", err)
	}
}

func TestPrune(t *testing.T) {
	st, _ := newStore(t)
	ctx := context.Background()
	many := map[string]probe.Use{}
	for i := range 250 {
		many[fmt.Sprintf("%012x", i)] = probe.Use{Memory: 1 << 20}
	}
	sampled(t, st, noon, probe.Head{}, nil, []probe.Sample{{At: noon.Unix(), Step: 60, Containers: many}})
	more := map[string]probe.Use{}
	for i := range 250 {
		more[fmt.Sprintf("%012x", 1000+i)] = probe.Use{Memory: 1 << 20}
	}
	now := noon.Add(time.Hour)
	sampled(t, st, now, probe.Head{}, nil, []probe.Sample{{At: now.Unix(), Step: 60, Containers: more}, {At: now.Unix(), Step: 15}})
	count := func(q string) (n int) { st.conn.QueryRow(q).Scan(&n); return n }
	if n := count(`SELECT COUNT(*) FROM series`); n > mostSeries {
		t.Errorf("%d series", n)
	}
	if err := st.prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM series`); n != mostSeries*9/10+1 {
		t.Errorf("%d series after the cleanup", n)
	}
	for _, x := range []struct {
		after            time.Duration
		fine, mins, hour bool
	}{{23 * time.Hour, true, true, true}, {26 * time.Hour, false, true, true}, {31 * 24 * time.Hour, false, false, true}, {370 * 24 * time.Hour, false, false, false}} {
		if err := st.prune(ctx, now.Add(x.after)); err != nil {
			t.Fatal(err)
		}
		got := []bool{count(`SELECT COUNT(*) FROM blocks WHERE res = 15`) > 0, count(`SELECT COUNT(*) FROM blocks WHERE res = 60`) > 0, count(`SELECT COUNT(*) FROM blocks WHERE res = 3600`) > 0}
		if !slices.Equal(got, []bool{x.fine, x.mins, x.hour}) {
			t.Errorf("after %v: %v", x.after, got)
		}
	}
	if ok, err := st.empty(ctx); !ok || err != nil {
		t.Errorf("not empty after a year: %v", err)
	}
}

func TestGrowth(t *testing.T) {
	const gb = int64(1) << 30
	days := func(v ...int64) map[int64]int64 {
		out := map[int64]int64{}
		for i, x := range v {
			if x >= 0 {
				out[int64(100+i)] = x * gb
			}
		}
		return out
	}
	for name, x := range map[string]struct {
		days map[int64]int64
		want int64
		ok   bool
	}{
		"nothing yet":       {days(), 0, false},
		"two days":          {days(10, 11), 0, false},
		"steady":            {days(10, 11, 12, 13, 14), 1, true},
		"with a day off":    {days(10, 11, -1, 13, 14), 1, true},
		"after a cleanup":   {days(50, 52, 54, 56, 20, 22, 24, 26), 2, true},
		"two cleanups":      {days(50, 52, 54, 20, 22, 24, 10, 12), 2, true},
		"one odd day":       {days(10, 11, 12, 40, 14, 15, 16, 17), 1, true},
		"it shrinks slowly": {days(20, 19, 18, 17, 16), -1, true},
		"still":             {days(20, 20, 20, 20), 0, true},
	} {
		got, ok := growth(x.days, 100*gb)
		if ok != x.ok || (got-x.want*gb+gb/4)/gb != 0 || (got-x.want*gb) > gb/4 || (got-x.want*gb) < -gb/4 {
			t.Errorf("%s: %.2f GB, %v", name, float64(got)/float64(gb), ok)
		}
	}
	for _, x := range []struct {
		size, used, pace int64
		want             float64
		ok               bool
	}{{100 * gb, 90 * gb, 2 * gb, 5, true}, {100 * gb, 90 * gb, 0, 0, false}, {100 * gb, 90 * gb, -gb, 0, false}, {100 * gb, 90 * gb, gb / 1000, 0, false}, {100 * gb, 100 * gb, gb, 0, true}, {1 << 50, gb, 1 << 37, 0, false}} {
		if got, ok := fullIn(x.size, x.used, x.pace); got != x.want || ok != x.ok {
			t.Errorf("%+v: %v %v", x, got, ok)
		}
	}
}

func TestFold(t *testing.T) {
	at := func(min int) int64 { return noon.Unix() + int64(min)*60 }
	list := []saved{
		{id: 1, kind: probe.EventBoot, at: at(0), since: at(-5), clean: true},
		{id: 2, kind: probe.EventOOM, at: at(10), container: "web", limit: 100, count: 1},
		{id: 3, kind: probe.EventOOM, at: at(20), container: "web", limit: 100, count: 2},
		{id: 4, kind: probe.EventGone, at: at(30), container: "api"},
		{id: 5, kind: probe.EventNew, at: at(31), container: "api"},
		{id: 6, kind: probe.EventGone, at: at(32), container: "worker"},
		{id: 7, kind: probe.EventNew, at: at(33), container: "worker"},
		{id: 8, kind: probe.EventNew, at: at(34), container: "redis"},
		{id: 9, kind: probe.EventUnhealthy, at: at(40), container: "api"},
		{id: 10, kind: probe.EventHealthy, at: at(45), container: "api"},
		{id: 11, kind: probe.EventUnhealthy, at: at(50), container: "web"},
		{id: 12, kind: probe.EventFreed, at: at(60), bytes: 7 << 30},
		{id: 13, kind: probe.EventStart, at: at(61), since: at(60)},
		{id: 15, kind: probe.EventGone, at: at(75), container: "loop"},
		{id: 16, kind: probe.EventNew, at: at(76), container: "loop", count: 2},
		{id: 17, kind: probe.EventNew, at: at(80), container: "loop", count: 5},
		{id: 14, kind: probe.EventNew, at: at(100), container: "late"},
	}
	got := fold(list, []own{{1, EventSilent, at(110), 0}})
	var kinds []string
	by := map[string]Event{}
	for _, e := range got {
		kinds = append(kinds, e.Kind)
		by[e.Kind+e.Container] = e
	}
	if want := []string{"silent", "new", "restarted", "disk_freed", "unhealthy", "unhealthy", "new", "replaced", "oom", "boot"}; !slices.Equal(kinds, want) {
		t.Errorf("%v\nwant %v", kinds, want)
	}
	if e := by["oomweb"]; len(e.Times) != 3 || !e.At.Equal(when(at(20))) || !e.Times[2].Equal(when(at(10))) || e.Limit != 100 {
		t.Errorf("%+v", e)
	}
	if e := by["restartedloop"]; e.Count != 7 || len(e.Times) != 2 || !e.At.Equal(when(at(80))) {
		t.Errorf("%+v", e)
	}
	if e := by["replaced"]; !slices.Equal(e.Containers, []string{"api", "worker"}) {
		t.Errorf("%+v", e)
	}
	if e := by["unhealthyapi"]; e.Open || e.Ended == nil || !e.Ended.Equal(when(at(45))) {
		t.Errorf("%+v", e)
	}
	if e := by["unhealthyweb"]; !e.Open {
		t.Errorf("%+v", e)
	}
	if e := by["boot"]; !e.Clean || !e.At.Equal(when(at(-5))) || !e.Ended.Equal(when(at(0))) {
		t.Errorf("%+v", e)
	}
	b, _ := json.Marshal(by["silent"])
	if !strings.Contains(string(b), `"times":[]`) || !strings.Contains(string(b), `"ended":null`) || !strings.Contains(string(b), `"open":true`) {
		t.Errorf("%s", b)
	}
}

// A server that wants to do harm.
func TestHostileAnswers(t *testing.T) {
	head := `{"head":{"protocol":1,"now":"2026-12-26T12:00:00Z","alive":"2026-12-26T12:00:00Z","memory":8589934592,"os":"\u001b[2JUbuntu\u202e<script>","disks":[{"mount":"/","size":-5,"used":9}],"channels":{"a\nb":{"error":"x"}}}}` + "\n"
	end := `{"end":{"next":5}}` + "\n"
	read := func(body string) (answer, error) {
		return parseAnswer([]byte("motd\nferrybox-visit names=yes\n" +
			strings.Repeat("c", 64) + " running ok\n" + strings.Repeat("d", 64) + " running $(rm -rf /)\nnonsense\n" + "ferrybox-read\n" + body))
	}
	a, err := read(head + end)
	if err != nil || len(a.names) != 1 || strings.ContainsAny(a.head.OS, "\x1b\u202e") || a.head.Disks[0].Size != 0 || len(a.head.Channels) != 0 {
		t.Fatalf("%v %+v", err, a)
	}
	for _, s := range []string{
		`{"t":1,"s":15,"c":-1}`, `{"t":1,"s":15,"c":900}`, `{"t":1,"s":1}`, `{"t":0,"s":15}`, `{"t":1,"s":15,"m":-1}`, `{"t":1,"s":15,"m":99999999999999}`,
		`{"t":1,"s":60,"r":-1}`, `{"t":1,"s":60,"i":9000000000000000000}`, `{"t":1,"s":60,"l":1e300}`,
	} {
		if a, err := read(head + `{"sample":` + s + "}\n" + end); err != nil || len(a.samples) != 0 {
			t.Errorf("%s was taken: %v", s, err)
		}
	}
	a, err = read(head + `{"sample":{"t":1,"s":15,"k":{"aaaaaaaaaaaa":{"c":1,"m":2},"../../etc":{"c":1,"m":2},"bbbbbbbbbbbb":{"c":-1,"m":2}}}}` + "\n" + end)
	if err != nil || len(a.samples) != 1 || len(a.samples[0].Containers) != 1 {
		t.Errorf("%v %+v", err, a.samples)
	}
	for name, body := range map[string]string{
		"too many":     head + strings.Repeat(`{"alert":{"id":"a","at":"2026-12-26T12:00:00Z"}}`+"\n", mostNew+1) + end,
		"a long line":  head + `{"alert":{"id":"` + strings.Repeat("a", mostLine) + `"}}` + "\n" + end,
		"no end":       head,
		"after end":    head + end + head,
		"no head":      end,
		"a year of 1":  `{"head":{"protocol":1,"now":"0001-01-01T00:00:00Z"}}` + "\n" + end,
		"another file": "root:x:0:0:root:/root:/bin/bash\n",
	} {
		if _, err := read(body); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	// A small gzip that is huge.
	if _, err := read(string(bomb(t))); err == nil {
		t.Error("a bomb was taken")
	}
}

func bomb(t *testing.T) []byte {
	return gz(t, head0+strings.Repeat(" ", 100<<20))
}

const head0 = `{"head":{"protocol":1,"now":"2026-12-26T12:00:00Z","alive":"2026-12-26T12:00:00Z"}}` + "\n"

func FuzzParseAnswer(f *testing.F) {
	f.Add([]byte("x\nferrybox-visit names=no\nferrybox-read\n" + head0 + `{"sample":{"t":1,"s":15}}` + "\n" + `{"end":{"next":5}}` + "\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, err := parseAnswer(b)
		if err == nil && !a.missing {
			a.shift(7200)
			a.batchOf(a.names, 7200, noon, make([]int64, len(a.events)))
		}
	})
}

func TestOffBy(t *testing.T) {
	for _, x := range []struct{ off, before, want float64 }{
		{0.4, 0, 0}, {4.9, 0, 0}, {-4.9, 0, 0}, {6.2, 0, 6}, {8.1, 6, 6}, {12, 6, 12}, {0.5, 6, 0}, {-7200, 0, -7200}, {-7203, -7200, -7200},
	} {
		if got := offBy(noon.Add(time.Duration(x.off*float64(time.Second))), noon, x.before); got != x.want {
			t.Errorf("%+v: %v", x, got)
		}
	}
}

// A disk that was not there for a while is no empty one that fills up.
func TestDiskThatWasAway(t *testing.T) {
	st, _ := newStore(t)
	h := probe.Head{Disks: []probe.Disk{{Mount: "/", Size: 100 << 30}, {Mount: "/data", Size: 100 << 30}}}
	var list []probe.Sample
	for day := range 6 {
		at := noon.Add(time.Duration(day-5) * 24 * time.Hour)
		data := int64(50<<30) + int64(day)<<30
		if day == 2 {
			data = 0
		}
		list = append(list, probe.Sample{At: at.Unix(), Step: 60, Disks: []int64{20 << 30, data}})
	}
	sampled(t, st, noon, h, nil, list)
	got, err := st.paces(context.Background(), map[string]int64{"/": 100 << 30, "/data": 100 << 30, "/new": 1 << 30}, noon.Unix())
	if err != nil || len(got) != 2 || got["/"] != 0 || got["/data"] != 1<<30 {
		t.Errorf("%v %v", got, err)
	}
}

// TestSize is a year of a server with 10 containers: how large it gets, and
// how long things take. It takes a while, and only runs when asked for.
func TestSize(t *testing.T) {
	if os.Getenv("FERRYBOX_TEST_SIZE") == "" {
		t.Skip("set FERRYBOX_TEST_SIZE=1")
	}
	st, path := newStore(t)
	r := rand.New(rand.NewPCG(3, 4))
	h := probe.Head{Memory: 8 << 30, Disks: []probe.Disk{{Mount: "/", Size: 100 << 30}}}
	names := map[string]name{}
	for i := range 10 {
		names[fmt.Sprintf("%012x", i)] = name{fmt.Sprintf("app-%d", i), true}
	}
	mem := int64(3 << 30)
	sample := func(at int64, step int) probe.Sample {
		mem += r.Int64N(8<<20) - 4<<20
		s := probe.Sample{At: at, Step: step, CPU: r.Float64() * 30, Load: r.Float64() * 2, Memory: mem, Disks: []int64{40<<30 + at%86400*1000},
			Read: r.Int64N(1 << 20), Write: r.Int64N(1 << 21), NetIn: r.Int64N(1 << 20), NetOut: r.Int64N(1 << 20), Containers: map[string]probe.Use{}}
		s.CPUMax = s.CPU + r.Float64()*20
		for id := range names {
			s.Containers[id] = probe.Use{CPU: r.Float64() * 3, Memory: 100<<20 + r.Int64N(4<<20)}
		}
		return s
	}
	start, now := time.Now(), noon.Add(-365*24*time.Hour)
	for now.Before(noon) {
		next := now.Add(24 * time.Hour)
		var list []probe.Sample
		for at := now.Unix() + 60; at <= next.Unix(); at += 60 {
			list = append(list, sample(at, 60))
		}
		if noon.Sub(next) < 24*time.Hour {
			for at := now.Unix() + 15; at <= next.Unix(); at += 15 {
				list = append(list, sample(at, 15))
			}
		}
		now = next
		sampled(t, st, now, h, names, list)
		if err := st.prune(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("a year put in within %v", time.Since(start).Round(time.Millisecond))
	st.conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	fi, _ := os.Stat(path)
	t.Logf("the file: %.1f MB", float64(fi.Size())/(1<<20))
	for _, q := range []struct{ what, sql string }{{"15 s", `SELECT SUM(LENGTH(points)) FROM blocks WHERE res = 15`}, {"minutes", `SELECT SUM(LENGTH(points)) FROM blocks WHERE res = 60`}, {"hours", `SELECT SUM(LENGTH(points)) FROM blocks WHERE res = 3600`}} {
		var n int64
		st.conn.QueryRow(q.sql).Scan(&n)
		t.Logf("%s: %.2f MB", q.what, float64(n)/(1<<20))
	}
	for _, p := range spans {
		start := time.Now()
		for range 20 {
			points(t, st, "", p.name, noon)
		}
		t.Logf("range %s: %.1f ms", p.name, float64(time.Since(start).Microseconds())/20000)
	}
	start = time.Now()
	for i := range 40 {
		at := noon.Unix() + int64(i)*15
		sampled(t, st, time.Unix(at, 0), h, names, []probe.Sample{sample(at, 15)})
	}
	t.Logf("a visit's figures while watched: %.1f ms", float64(time.Since(start).Microseconds())/40000)
}
