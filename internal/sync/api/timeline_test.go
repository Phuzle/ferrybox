package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/api"
)

func TestTimelineLines(t *testing.T) {
	d := newDash(t)
	// A task's line comes right after its end.
	want := func(what string, lines ...string) {
		t.Helper()
		var got []string
		for end := time.Now().Add(5 * time.Second); len(got) < len(lines) && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			got = append(got, d.history.Take()...)
		}
		if !slices.Equal(got, lines) {
			t.Errorf("%s: %q, want %q", what, got, lines)
		}
	}
	d.want(201, "POST", "/v1/sync/tenants", `{"name":"acme"}`, nil)
	d.commit("acme", "app", "t1", map[string]string{"secret-name": "aa", "b": "bb"})
	d.want(200, "POST", "/v1/sync/tenants/acme/token", "", nil)
	d.want(200, "POST", "/v1/sync/tenants/acme/disable", "", nil)
	d.want(200, "POST", "/v1/sync/tenants/acme/enable", "", nil)
	want("an app", "change info acme: App added", "change info acme: New token (The old one no longer works)",
		"change info acme: App disabled", "change info acme: App enabled")

	keep := "/v1/sync/tenants/acme/jobs/app/retention"
	d.want(200, "PUT", keep, `{"keepDays":30,"keepLast":1}`, nil)
	d.history.Take()
	d.want(200, "PUT", keep, `{"keepDays":30}`, nil) // no change, no line
	d.want(200, "PUT", keep, `{"keepDays":0,"keepLast":5}`, nil)
	want("retention", "change info acme/app: Now kept for the last 5 backups (It was 30 days and at least the last 1)")

	out, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"to": filepath.Join(out, "new"), "path": ""})
	re := snaps + "/t1/restore"
	d.want(202, "POST", re+"?confirm="+d.confirm("POST", re, string(body)), string(body), nil)
	want("a restore", "restore ok acme/app: Restored (2 files)") // not where to
	d.want(202, "POST", snaps+"/t1/verify", "", nil)
	want("a check", "backup ok acme/app: Backup checked (2 files)")
	d.damage("acme", "aa")
	d.want(202, "POST", snaps+"/t1/verify", "", nil)
	want("damage", "backup failed acme/app: Backup check failed (1 damaged part)") // not which file

	d.want(200, "DELETE", snaps+"/t1?confirm="+d.confirm("DELETE", snaps+"/t1", ""), "", nil)
	d.want(200, "DELETE", "/v1/sync/tenants/acme?confirm="+d.confirm("DELETE", "/v1/sync/tenants/acme", ""), "", nil)
	want("removals", "change info acme/app: Backup removed (t1)", "change info acme: App removed (With its backups)")
}

// A backup that comes in gets its line once: a pull's own at the end of its
// run, by the puller; any other when it is stored.
func TestTimelineCommits(t *testing.T) {
	d := newDash(t)
	if err := d.st.AddPulledTenant(context.Background(), "acme"); err != nil {
		t.Fatal(err)
	}
	d.commit("acme", "app", "t0", map[string]string{"a": "aa"})
	row, err := d.st.FindSnapshot(context.Background(), "acme", "app", "t0")
	if err != nil {
		t.Fatal(err)
	}
	h, err := d.svc.PullHandler(&api.Pull{Tenant: "acme", Job: "app"})
	if err != nil {
		t.Fatal(err)
	}
	put := func(tag, phase string, status int) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"manifest": row.Manifest, "size": d.manifest})
		req := httptest.NewRequest("PUT", "/v1/acme/jobs/app/snapshots/"+tag, strings.NewReader(string(b)))
		req.Header.Set("Ferrybox-Protocol", "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.PullPhaseHeader, phase)
		w := httptest.NewRecorder()
		if h.ServeHTTP(w, req); w.Code != status {
			t.Fatalf("%s: %d %s", tag, w.Code, w.Body)
		}
	}
	d.history.Take()
	put("t1", api.PullPhaseBackup, http.StatusCreated)
	put("t2", "", http.StatusCreated)
	put("t2", "", http.StatusOK) // the client asks again
	ev := d.history.Events()
	if len(ev) != 1 || ev[0].Text != "Backed up" || ev[0].Detail != "2 bytes" || ev[0].Link != "/sync/snapshots/t2?app=acme&job=app" {
		t.Errorf("%+v", ev)
	}
}

// How long to keep the backups can change before the first one, when the job
// has no row yet. That gets its line, too.
func TestTimelineRetentionBeforeFirstBackup(t *testing.T) {
	d := newDash(t)
	d.svc.Pulled = func(_ context.Context, tenant, job string) (bool, error) { return tenant == "acme" && job == "db", nil }
	d.want(201, "POST", "/v1/sync/tenants", `{"name":"acme"}`, nil)
	d.history.Take()
	d.want(200, "PUT", "/v1/sync/tenants/acme/jobs/db/retention", `{"keepDays":0,"keepLast":5}`, nil)
	got := d.history.Take()
	if len(got) != 1 || !strings.HasPrefix(got[0], "change info acme/db: Now kept for the last 5 backups (It was ") {
		t.Errorf("%q", got)
	}
}
