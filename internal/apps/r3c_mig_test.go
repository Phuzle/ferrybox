package apps

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Phuzle/ferrybox/internal/db"
)

func TestR3CMigration2(t *testing.T) {
	ctx, file := context.Background(), filepath.Join(t.TempDir(), "f.db")
	r1 := db.NewRegistry()
	r1.Register(MigrationDomain, migrations[:1]...)
	d, err := db.OpenFile(ctx, file, r1)
	if err != nil {
		t.Fatal(err)
	}
	st := &Store{DB: d.DB}
	if _, err := st.CreateApp(ctx, App{Name: "shop", Title: "Shop", Source: SourceRef{Kind: SourceImage}, Services: []Service{{Name: "web", Kind: KindWeb, Port: 80}}}, "app-1"); err != nil {
		t.Logf("create on v1: %v", err)
	}
	d.Close()
	r2 := db.NewRegistry()
	r2.Register(MigrationDomain, migrations...)
	for i := range 2 {
		if d, err = db.OpenFile(ctx, file, r2); err != nil {
			t.Fatal(err)
		}
		st = &Store{DB: d.DB}
		e, err := st.Environment(ctx, "shop", "production")
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("stopped %v", e.Stopped)
		if e.Stopped != (i == 1) {
			t.Errorf("open %d: stopped is %v", i+1, e.Stopped)
		}
		if err := st.SetStopped(ctx, e.ID, true); err != nil {
			t.Fatal(err)
		}
		d.Close()
	}
}
