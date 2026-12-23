package drill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
)

func TestDueAt(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) string { return stampOf(now.Add(-d)) }
	j := jobRow{"app", "data", "t2", "m2"}
	test := func(state, code, tag string, d time.Duration) *Test {
		return &Test{State: state, Code: code, Tag: tag, manifest: "m" + tag[1:], Started: ago(d), Ended: ago(d)}
	}
	day := 24 * time.Hour
	for _, c := range []struct {
		name, often string
		last        *Test
		cut         int
		want        time.Time
	}{
		{"never tested", Month, nil, 0, now},
		{"each, a new backup", Each, test(StateDone, "", "t1", time.Hour), 0, now},
		{"each, the same", Each, test(StateDone, "", "t2", 90*day), 0, time.Time{}},
		{"each, cancelled", Each, test(StateCancelled, "", "t2", time.Hour), 0, time.Time{}},
		{"week", Week, test(StateDone, "", "t2", 2*day), 0, now.Add(5 * day)},
		{"month", Month, test(StateDone, "", "t1", 0), 0, now.AddDate(0, 1, 0)},
		{"error", Each, test(StateError, CodeNoSpace, "t1", time.Hour), 0, now.Add(5 * time.Hour)},
		{"gone", Each, test(StateError, CodeGone, "t1", time.Hour), 0, now},
		{"interrupted", Week, test(StateInterrupted, "", "t2", time.Hour), 1, now},
		{"interrupted twice", Each, test(StateInterrupted, "", "t2", time.Hour), 2, time.Time{}},
		{"interrupted twice, a new backup", Each, test(StateInterrupted, "", "t1", time.Hour), 2, now},
		{"from the future", Week, test(StateDone, "", "t2", -400*day), 0, now},
	} {
		if got := dueAt(c.often, j, c.last, c.cut, now); !got.Equal(c.want) {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// tick does what the loop does once, and returns the test it started.
func (r *rig) tick() *Test {
	r.t.Helper()
	before, _, err := r.Tests(r.ctx, "", "", 0, 1)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.step(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	after, _, err := r.Tests(r.ctx, "", "", 0, 1)
	if err != nil {
		r.t.Fatal(err)
	}
	if len(after) == 0 || len(before) > 0 && before[0].ID == after[0].ID {
		return nil
	}
	t := r.ended(after[0].ID)
	return &t
}

func TestSchedule(t *testing.T) {
	r := newRig(t)
	files := src{"files", "folder", map[string][]byte{"a": []byte("a")}}
	r.commit("app", "a", files)
	r.commit("app", "b", files)
	r.commit("other", "x", files)
	if got := r.tick(); got != nil {
		t.Fatalf("off, and tested: %+v", got)
	}
	if a, err := r.SetOften(r.ctx, "app", Week); err != nil || !a.Due || a.Often != Week || len(a.Jobs) != 2 {
		t.Fatalf("set: %+v %v", a, err)
	}
	one, two := r.tick(), r.tick()
	if one == nil || two == nil || one.Job != "a" || two.Job != "b" || one.Trigger != Scheduled {
		t.Fatalf("tests: %+v %+v", one, two)
	}
	if got := r.tick(); got != nil {
		t.Errorf("tested again: %+v", got)
	}
	apps, err := r.Apps(r.ctx)
	if err != nil || len(apps) != 2 || apps[0].Due || apps[0].Next == "" || apps[0].Last.ID != two.ID || apps[1].Often != Off || apps[1].Last != nil {
		t.Errorf("apps: %+v %v", apps, err)
	}
	r.set(func() { r.clock = 8 * 24 * time.Hour })
	if got := r.tick(); got == nil || got.Job != "a" {
		t.Errorf("a week later: %+v", got)
	}
	r.tick()
	r.SetOften(r.ctx, "app", Each)
	if got := r.tick(); got != nil {
		t.Errorf("each, without a new backup: %+v", got)
	}
	r.commit("app", "b", files)
	if got := r.tick(); got == nil || got.Job != "b" {
		t.Errorf("each, after a backup: %+v", got)
	}
	r.commit("app", "b", files)
	if a, err := r.SetOften(r.ctx, "app", Off); err != nil || a.Due || a.Next != "" {
		t.Errorf("off: %+v %v", a, err)
	}
	if got := r.tick(); got != nil {
		t.Errorf("off, and tested: %+v", got)
	}
	if _, err := r.SetOften(r.ctx, "app", "hourly"); err == nil {
		t.Error("hourly is taken")
	}
	if _, err := r.SetOften(r.ctx, "nope", Week); err == nil {
		t.Error("an unknown app is taken")
	}
}

// What a scheduled test could not do is seen, once, without an alert.
func TestScheduledTestThatCannotRun(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"db", "sqlite", map[string][]byte{"a.db": database(t, rows("a", 1))}})
	r.SetOften(r.ctx, "app", Each)
	r.set(func() { r.free = 1 << 30 })
	if got := r.tick(); got == nil || got.State != StateError || got.Code != CodeNoSpace {
		t.Fatalf("no space: %+v", got)
	}
	if got := r.tick(); got != nil {
		t.Errorf("tried again at once: %+v", got)
	}
	if n := r.posted(); len(n) != 1 || !n[0].NoAlert {
		t.Errorf("notified: %+v", n)
	}
	r.set(func() { r.free, r.clock = 1<<40, 7*time.Hour })
	if got := r.tick(); got == nil || got.Result != Passed {
		t.Errorf("after 6 hours: %+v", got)
	}

	// A backup whose list is damaged has failed, whoever asked.
	tag := r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	row, err := r.s.FindSnapshot(r.ctx, "app", "data", tag)
	if err != nil {
		t.Fatal(err)
	}
	hex := row.Manifest[len("sha256:"):]
	hit := 0
	filepath.WalkDir(filepath.Join(r.dir, "sync"), func(p string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && len(e.Name()) >= 32 && strings.Contains(hex, strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))) {
			hit++
			os.WriteFile(p, []byte("garbage"), 0o600)
		}
		return nil
	})
	if hit != 1 {
		t.Fatalf("%d manifests damaged", hit)
	}
	if got := r.tick(); got == nil || got.State != StateDone || got.Result != Failed {
		t.Errorf("a damaged list: %+v", got)
	}
	if n := r.posted(); len(n) != 2 || n[1].NoAlert {
		t.Errorf("notified: %+v", n)
	}
	if got := r.tick(); got != nil {
		t.Errorf("tested again: %+v", got)
	}
}

func TestLoop(t *testing.T) {
	r := newRig(t)
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	r.SetOften(r.ctx, "app", Each)
	r.StartDelay = time.Millisecond
	r.Checker = &sqlitecheck.Checker{}
	r.wg.Add(1)
	go r.loop(r.Tester.ctx)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if list, _, _ := r.Tests(r.ctx, "", "", 0, 1); len(list) == 1 && list[0].Result == Passed {
			break
		}
		if time.Now().After(end) {
			t.Fatal("nothing was tested")
		}
	}
}
