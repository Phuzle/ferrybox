package api_test

import (
	"context"
	"testing"

	"github.com/Phuzle/ferrybox/internal/sync/api"
)

// A change that drops snapshots needs a confirm token for exactly that
// change; one that drops none does not.
func TestRetentionNeedsConfirm(t *testing.T) {
	d := newDash(t)
	d.add("acme")
	d.add("other")
	for _, tag := range []string{"t1", "t2", "t3"} {
		d.commit("acme", "app", tag, map[string]string{"a": tag})
		d.commit("acme", "db", tag, map[string]string{"a": tag})
		d.commit("other", "app", tag, map[string]string{"a": tag})
	}
	const ret = "/v1/sync/tenants/acme/jobs/app/retention"
	kept := func(days, last int) {
		t.Helper()
		var js struct{ Jobs []api.JobView }
		d.want(200, "GET", "/v1/sync/jobs?tenant=acme", "", &js)
		if j := js.Jobs[0]; j.Name != "app" || j.KeepDays != days || j.KeepLast != last {
			t.Errorf("retention is %d/%d, want %d/%d", j.KeepDays, j.KeepLast, days, last)
		}
	}

	// Nothing goes: at once.
	d.want(200, "PUT", ret, `{"keepDays":60}`, nil)
	d.want(200, "PUT", ret, `{"keepDays":30,"keepLast":1}`, nil) // lower, but the days keep them all
	d.want(200, "PUT", ret, `{"keepDays":0,"keepLast":3}`, nil)
	d.want(200, "PUT", ret, `{"keepDays":30,"keepLast":7}`, nil)

	var n struct {
		api.ConfirmNeeded
		Job                struct{ KeepDays, KeepLast int }
		KeepDays, KeepLast int
		Removes            struct {
			Count          int
			Oldest, Newest struct{ Tag, Committed string }
		}
	}
	const low = `{"keepDays":0,"keepLast":1}`
	d.want(409, "PUT", ret, low, &n)
	if n.Code != "confirm_needed" || n.Confirm == "" || n.Job.KeepDays != 30 || n.Job.KeepLast != 7 || n.KeepDays != 0 || n.KeepLast != 1 ||
		n.Removes.Count != 2 || n.Removes.Oldest.Tag != "t1" || n.Removes.Newest.Tag != "t2" || n.Removes.Oldest.Committed == "" {
		t.Errorf("confirm: %+v", n)
	}
	kept(30, 7)
	if gone, err := d.st.Prune(context.Background()); err != nil || gone != 0 {
		t.Fatalf("an unconfirmed change pruned %d (%v)", gone, err)
	}

	// A token is for that tenant, job and both values, and works once.
	for _, c := range [][2]string{
		{"/v1/sync/tenants/other/jobs/app/retention", low},
		{"/v1/sync/tenants/acme/jobs/db/retention", low},
		{ret, `{"keepDays":0,"keepLast":2}`},
	} {
		tok := d.confirm("PUT", ret, low)
		d.refused(409, "confirm_stale", "PUT", c[0]+"?confirm="+tok, c[1])
		d.refused(409, "confirm_stale", "PUT", ret+"?confirm="+tok, low) // spent by that
	}
	d.refused(409, "confirm_stale", "PUT", ret+"?confirm=made-up", low)
	d.want(200, "PUT", ret, `{"keepDays":0}`, nil) // 7 are kept: nothing goes
	tok := d.confirm("PUT", ret, `{"keepLast":2}`)
	d.want(200, "PUT", ret, `{"keepDays":30}`, nil)
	d.want(200, "PUT", ret, `{"keepDays":0}`, nil)
	d.want(200, "PUT", ret+"?confirm="+tok, `{"keepDays":0,"keepLast":2}`, nil) // the same values, both sent
	kept(0, 2)
	d.refused(409, "confirm_stale", "PUT", ret+"?confirm="+tok, low)
	if gone, err := d.st.Prune(context.Background()); err != nil || gone != 1 {
		t.Errorf("the confirmed change pruned %d (%v), want 1", gone, err)
	}
}

// Work and removals exclude each other, whichever comes first.
func TestUses(t *testing.T) {
	d := newDash(t)
	d.add("acme")
	for _, tag := range []string{"t1", "t2"} {
		d.commit("acme", "app", tag, map[string]string{"a": tag})
	}
	const acme = "/v1/sync/tenants/acme"

	// Work that is not a task, such as a pull run of a job, holds it.
	tok := d.confirm("DELETE", acme, "")
	release, err := d.svc.Hold("acme", "app", "a pull run")
	if err != nil {
		t.Fatal(err)
	}
	d.refused(409, "in_use", "DELETE", acme+"?confirm="+tok, "")
	d.refused(409, "in_use", "DELETE", snaps+"/t1", "")
	both, err := d.svc.Hold("acme", "app", "a pull run") // work does not exclude work
	if err != nil {
		t.Fatal(err)
	}
	release()
	release() // harmless
	d.refused(409, "in_use", "DELETE", acme, "")
	both()
	d.confirm("DELETE", acme, "")

	// A confirmed remove that finds work begun since is refused.
	tok = d.confirm("DELETE", acme, "")
	snapTok := d.confirm("DELETE", snaps+"/t2", "")
	task, err := d.svc.StartBlockedTask(api.TaskRestore, "acme", "app", "t2")
	if err != nil {
		t.Fatal(err)
	}
	d.refused(409, "in_use", "DELETE", acme+"?confirm="+tok, "")
	d.refused(409, "in_use", "DELETE", snaps+"/t2?confirm="+snapTok, "")
	d.want(200, "POST", "/v1/activity/sync-restore:"+task.ID+"/cancel", "", nil)
	d.ended(task.ID)

	// While the snapshot is being removed, nothing starts on it.
	release, err = d.svc.Removing("acme", "app", "t2")
	if err != nil {
		t.Fatal(err)
	}
	d.refused(409, "in_use", "POST", snaps+"/t2/verify", "")
	if _, err := d.svc.StartBlockedTask(api.TaskRestore, "acme", "app", "t2"); err == nil {
		t.Error("a restore started on a snapshot being removed")
	}
	var out struct{ Task api.Task }
	d.want(202, "POST", snaps+"/t1/verify", "", &out)
	d.ended(out.Task.ID)
	release()

	// Nor on a tenant.
	release, err = d.svc.Removing("acme", "", "")
	if err != nil {
		t.Fatal(err)
	}
	d.refused(409, "in_use", "POST", snaps+"/t2/verify", "")
	if _, err := d.svc.Hold("acme", "", "a pull run"); err == nil {
		t.Error("a run started on a tenant being removed")
	}
	if _, err := d.svc.Hold("other", "app", "a pull run"); err != nil {
		t.Errorf("another tenant: %v", err)
	}
	release()
	d.want(202, "POST", snaps+"/t2/verify", "", &out)
	d.ended(out.Task.ID)
}
