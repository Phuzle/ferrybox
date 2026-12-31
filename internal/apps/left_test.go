package apps

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// What the helper removed on the host leaves the record too, and never a
// version that is live, waits, or is the one to go back to.
func TestVersionsLeft(t *testing.T) {
	ctx := context.Background()
	r := db.NewRegistry()
	r.Register(MigrationDomain, Migrations()...)
	sqlite, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), db.FileName), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlite.Close() })
	st := &Store{DB: sqlite.DB, Secrets: store.NewMemory()}
	dm := &Daemon{}
	dm.SetStore(st)
	pruned := 0
	dm.UsePrune(func(context.Context, string, string) error { pruned++; return nil })
	a, err := st.CreateApp(ctx, App{Name: "shop", Services: []Service{{Name: "web", Kind: KindWeb, Port: 80}}}, "app-1")
	if err != nil {
		t.Fatal(err)
	}
	env := a.Environments[0].ID
	place := func(n int) {
		t.Helper()
		v, err := st.AddVersion(ctx, env, Version{Compose: fmt.Sprint(n), Services: a.Services})
		if err != nil || v.Number != n {
			t.Fatal(v.Number, err)
		}
		if err := st.PlaceVersion(ctx, v.ID, "app-1"); err != nil {
			t.Fatal(err)
		}
	}
	for n := 1; n <= 8; n++ {
		place(n)
	}
	if err := st.SetCurrent(ctx, env, 8); err != nil {
		t.Fatal(err)
	}
	deployment := func(from, to int, s State) Deployment {
		t.Helper()
		d, err := st.AddDeployment(ctx, env, Deployment{Host: "app-1", From: from, To: to, State: s})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	expect := func(what string, want []int, prunes int) {
		t.Helper()
		got, err := st.VersionsOn(ctx, env, "app-1")
		if err != nil || !slices.Equal(got, want) || pruned != prunes {
			t.Fatalf("%s: on the host %v, pruned %d times (%v); want %v, %d", what, got, pruned, err, want, prunes)
		}
	}
	left := func(d Deployment, onHost ...int) {
		t.Helper()
		if err := dm.versionsLeft(ctx, d, onHost); err != nil {
			t.Fatal(err)
		}
	}
	all := []int{8, 7, 6, 5, 4, 3, 2, 1}

	deployment(2, 3, StateBroken)
	waits := deployment(8, 1, StateWaiting)
	d := deployment(5, 8, StateLive)
	left(d)
	expect("the host said nothing", all, 0)
	left(d, 1, 2, 3)
	expect("a list without the live version", all, 0)
	// 4 alone goes: 1 waits, 2 and 3 are of a broken one, 5 is the way back.
	left(d, 6, 7, 8)
	expect("spared", []int{8, 7, 6, 5, 3, 2, 1}, 1)

	waits.State = StateStopped
	if err := st.SaveDeployment(ctx, waits); err != nil {
		t.Fatal(err)
	}
	left(d, 6, 7, 8)
	expect("the waiting one ended", []int{8, 7, 6, 5, 3, 2}, 2)
}

// The host says which version folders it has.
func TestReadVersions(t *testing.T) {
	s := newSim(t)
	for _, n := range []int{2, 9, 10} {
		s.version(n)
	}
	s.write(s.env()+"/versions/9.new/x", "")
	rd, err := Read(context.Background(), s, "app-1", "shop", "production", 5, "run001", 0)
	slices.Sort(rd.Versions)
	if err != nil || !slices.Equal(rd.Versions, []int{2, 9, 10}) {
		t.Fatalf("%v %v", rd.Versions, err)
	}
	if rd, err = parseReading("ferrybox:units inactive inactive nosteps versions:\nferrybox:state\nferrybox:log 0\n"); err != nil || rd.Versions != nil {
		t.Fatalf("none: %v %v", rd.Versions, err)
	}
}
