package pull

import "testing"

// The lead's review of T-119, item 4: LinkJob never takes over a backup.
func TestReviewLinkJob(t *testing.T) {
	r := newRig(t, nil)
	r.app("old-server", App{Tenant: "shop-production", Runtime: RuntimeHost}, "db", Source{Kind: KindPostgres, Name: "main", Database: "shop", Container: "shop_db_1"})
	src := func(c string) Job {
		return Job{Job: "db", Sources: []Source{{Kind: KindPostgres, Name: "db", Database: "shop", Container: c}}}
	}
	tm := Timing{Kind: NoTimes, AlertAfter: 48 * 3600}
	// The user's own backup, made on the Sync page.
	for _, ours := range [][]string{nil, {"db"}} {
		if _, err := r.LinkJob(r.ctx, "shop-production", "app-1", src("shop_production_db"), tm, ours); err == nil {
			t.Errorf("ours=%v: took over the user's own backup", ours)
		}
	}
	if a, _ := r.st.App(r.ctx, "shop-production"); a.Host != "old-server" {
		t.Errorf("changed: %+v", a)
	}
	// A fresh one, then the same again (a new schedule), then another
	// environment under the same name.
	if _, err := r.LinkJob(r.ctx, "app-7", "app-1", src("shop_production_db"), tm, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LinkJob(r.ctx, "app-7", "app-1", src("shop_production_db"), Timing{Kind: NoTimes, AlertAfter: 24 * 3600}, []string{"db"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LinkJob(r.ctx, "app-7", "app-2", src("shop-eu_production_db"), tm, nil); err == nil {
		t.Error("two environments in one job")
	}
	if _, err := r.LinkJob(r.ctx, "app-7", "app-2", src("shop-eu_production_db"), tm, []string{"db"}); err == nil {
		t.Error("moved to another host")
	}
	// A second data service of the same environment: a job of its own.
	cache := Job{Job: "cache", Sources: []Source{{Kind: KindRedis, Name: "cache", Container: "shop_production_cache"}}}
	if _, err := r.LinkJob(r.ctx, "app-7", "app-1", cache, tm, []string{"db"}); err != nil {
		t.Fatal(err)
	}
	// A connection of that name that leads elsewhere.
	if err := r.st.AddConnection(r.ctx, "app-3", "other-host"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LinkJob(r.ctx, "app-8", "app-3", src("x_production_db"), tm, nil); err == nil {
		t.Error("asked for host app-3, backs up from other-host")
	}
}
