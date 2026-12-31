package backup

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// Code made by a statement pg_dump never writes, or no function at all.
func TestR3DCodeWarning(t *testing.T) {
	for name, s := range map[string]string{
		"DO makes a trigger": "DO $$ begin execute 'create function public.f() returns trigger language plpgsql as ''begin return new; end'''; end $$;\n",
		"a default":          "CREATE TABLE public.x (a integer DEFAULT pg_catalog.lo_export(16385, '/tmp/x'));\n",
		"prepared":           "PREPARE p AS SELECT 1;\n",
	} {
		d, err := Inspect(Postgres, strings.NewReader(strings.Replace(pgDump, "COPY public", s+"COPY public", 1)))
		t.Logf("%s: err=%v code=%v", name, err, d.Code)
		if err == nil && !d.Code {
			t.Errorf("%s: accepted without the warning", name)
		}
	}
}

func TestR3DExtensionSchema(t *testing.T) {
	d, err := Inspect(Postgres, strings.NewReader(strings.Replace(pgDump, "COPY public", "CREATE SCHEMA extensions;\nCREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA extensions;\nCOPY public", 1)))
	t.Logf("%v %v", d.ExtensionSchemas, err)
	if err != nil {
		t.Error("another schema than public is refused")
	}
}

func TestR3DLongName(t *testing.T) {
	db := strings.Repeat("a", 60)
	n := NamesFor(Target{Kind: MySQL, Container: "c", Database: db}, "abcd1234")
	t.Logf("%+v", n)
	if !strings.HasPrefix(n.Before, db+"_before_") {
		t.Error("swapped() does not know this as the old one")
	}
}

// The user's word is wrong; then the host is back: what do the next steps do?
func TestR3DWrongWord(t *testing.T) {
	old := SettleQuick
	SettleQuick = 100 * time.Millisecond
	defer func() { SettleQuick = old }()
	ctx := context.Background()
	f := &downPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	a := beginPG(t, m, "a", pgDump)
	f.cut = true
	if _, err := yes(t, ctx, m.Swap, a.ID); err != nil {
		t.Fatal(err)
	}
	r, err := yes(t, ctx, func(c context.Context, id int64, tok string) (Restore, error) { return m.Decide(c, id, false, tok) }, a.ID)
	t.Logf("said it did not (it did): %s %v", r.State, err)
	f.cut, f.down = false, false
	_, err = m.ThrowAway(ctx, a.ID, "")
	r, _ = m.Get(ctx, a.ID)
	t.Logf("throw away: %v -> %s; server %v", err, r.State, f.dbs)
	if len(f.dbs) != 2 || f.dbs["shop"] != 2 {
		t.Errorf("data lost: %v", f.dbs)
	}
	if err == nil || r.State != StateSwapped {
		t.Errorf("throw away of a copy in use: %v -> %s, want refused and swapped", err, r.State)
	}
	if r.State == StateReady {
		r, err = yes(t, ctx, m.Swap, a.ID)
		t.Logf("swap: %v -> %s; server %v", err, r.State, f.dbs)
	}
}

// A table whose rows are not known is not "no such table", nor 0.
func TestR3DUnknownRows(t *testing.T) {
	got := compare(Look{Tables: []Table{{Name: "a", Rows: 5}, {Name: "b", Rows: 7}}}, Look{About: true, Tables: []Table{{Name: "a", Rows: -1}}})
	want := []Compare{{Name: "a", Backup: 5, Now: -1, NowUnknown: true}, {Name: "b", Backup: 7, Now: -1}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("%+v", got)
	}
}

// The filter leaves out a CREATE SCHEMA the load made already, and only it.
func TestR3DMadeSchema(t *testing.T) {
	d := strings.Replace(pgDump, "COPY public", "CREATE SCHEMA extensions;\nCREATE SCHEMA other;\nCREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA extensions;\nCOPY public", 1)
	b, err := io.ReadAll(pgLoadFilter(strings.NewReader(d), "extensions"))
	if err != nil || strings.Contains(string(b), "CREATE SCHEMA extensions") || !strings.Contains(string(b), "CREATE SCHEMA other;") {
		t.Errorf("%v\n%s", err, b)
	}
	if _, err := Inspect(Postgres, strings.NewReader(strings.Replace(pgDump, "COPY public", "CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA nowhere;\nCOPY public", 1))); err == nil {
		t.Error("an extension in a schema nobody makes is accepted")
	}
}

// Decide with the host away: the app may have been left stopped, and the
// restore says so.
func TestR3DDecideSaysStart(t *testing.T) {
	old, oldAsk := SettleQuick, DecideAsk
	SettleQuick, DecideAsk = 100*time.Millisecond, 300*time.Millisecond
	defer func() { SettleQuick, DecideAsk = old, oldAsk }()
	ctx := context.Background()
	f := &downPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	a := beginPG(t, m, "a", pgDump)
	f.cut = true
	if _, err := yes(t, ctx, m.Swap, a.ID); err != nil {
		t.Fatal(err)
	}
	// As if it were an app's database (the fake host has no lock).
	if _, err := m.DB.ExecContext(ctx, `UPDATE apps_backup_restores SET target = json_set(target, '$.app', 'shop', '$.environment', 'production') WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	r, err := yes(t, ctx, func(c context.Context, id int64, tok string) (Restore, error) { return m.Decide(c, id, false, tok) }, a.ID)
	if err != nil || r.State != StateReady || !strings.Contains(r.Warning, AppMayBeStopped) {
		t.Errorf("%v %s %q", err, r.State, r.Warning)
	}
}
