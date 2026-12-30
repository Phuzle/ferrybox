package pull

import "testing"

// Port of the lead's TestReviewLinkJobOverwrites (every step of it).
func TestReviewLinkJobOverwrites(t *testing.T) {
	r := newRig(t, nil)
	r.app("old-server", App{Tenant: "shop-production", Runtime: RuntimeHost}, "db", Source{Kind: KindPostgres, Name: "main", Database: "shop", Container: "shop_db_1"})
	src := func(c string) Job {
		return Job{Job: "db", Sources: []Source{{Kind: KindPostgres, Name: "db", Database: "shop", Container: c}}}
	}
	tm := Timing{Kind: NoTimes, AlertAfter: 48 * 3600}
	_, err := r.LinkJob(r.ctx, "shop-production", "app-1", src("shop_production_db"), tm, nil)
	a, _ := r.st.App(r.ctx, "shop-production")
	j, _ := r.st.Job(r.ctx, "shop-production", "db")
	if err == nil || a.Host != "old-server" || len(j.Sources) != 1 || j.Sources[0].Container != "shop_db_1" {
		t.Errorf("the user's own backup was changed: %v %+v %+v", err, a, j)
	}
	if _, err := r.LinkJob(r.ctx, "shop-eu-production", "app-1", src("shop_eu-production_db"), tm, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LinkJob(r.ctx, "shop-eu-production", "app-2", src("shop-eu_production_db"), tm, nil); err == nil {
		t.Error("one job for two apps")
	}
	if j, _ = r.st.Job(r.ctx, "shop-eu-production", "db"); j.Sources[0].Container != "shop_eu-production_db" {
		t.Errorf("%+v", j)
	}
	if err := r.st.AddConnection(r.ctx, "app-3", "other-host"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LinkJob(r.ctx, "x-production", "app-3", src("x_production_db"), tm, nil); err == nil {
		t.Error("asked for host app-3, backs up from other-host")
	}
}

// NEW: the first link fails after the Sync app was made (here: a schedule
// that is not one). service.go then removes the link, so ours is empty.
func TestR2BLinkJobStuck(t *testing.T) {
	r := newRig(t, nil)
	j := Job{Job: "db", Sources: []Source{{Kind: KindPostgres, Name: "db", Database: "shop", Container: "c"}}}
	_, err := r.LinkJob(r.ctx, "app-7", "app-1", j, Timing{Kind: "nonsense"}, nil)
	t.Logf("first: %v", err)
	if err == nil {
		t.Skip("accepted")
	}
	if _, err := r.LinkJob(r.ctx, "app-7", "app-1", j, Timing{Kind: NoTimes, AlertAfter: 48 * 3600}, nil); err != nil {
		t.Errorf("again, with a good schedule: %v", err)
	}
}
