package api_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history/historytest"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

// changes records the change events.
type changes struct {
	mu   sync.Mutex
	list []string
}

func (c *changes) Changed(ch notify.Change) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, ch.Kind)
}

// take returns the kinds sent since the last call.
func (c *changes) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.list
	c.list = nil
	return out
}

// dash is a daemon with the sync service and a browser signed in to it.
type dash struct {
	t       *testing.T
	svc     *api.Service
	st      *store.Store
	base    string
	hc      *http.Client
	dir     string // workspace
	changes *changes
	history *historytest.Log
	// manifest is the size of the last commit's manifest.
	manifest int
}

func newDash(t *testing.T) *dash {
	t.Helper()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	// Log everything, for the token leak test.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"log_level": "debug"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sec := secrets.NewMemory()
	ch, hist := &changes{}, &historytest.Log{}
	svc := &api.Service{Addr: "127.0.0.1:0", NoMaintenance: true, ScrubRate: -1, Changes: ch, History: hist,
		OpenSecrets: func(string) (secrets.Store, error) { return sec, nil }}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{svc, &activity.Registry{Sources: []activity.Source{svc}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Shutdown(context.Background()) })
	return &dash{t: t, svc: svc, st: svc.Store(), base: "http://" + d.HTTPAddr(),
		hc: webtest.SignIn(t, d.DB().DB, d.HTTPAddr()), dir: dir, changes: ch, history: hist}
}

func (d *dash) raw(method, path, body string) (*http.Response, []byte, error) {
	d.t.Helper()
	req, err := http.NewRequest(method, d.base+path, strings.NewReader(body))
	if err != nil {
		d.t.Fatal(err)
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp, b, err
}

// want sends a request, checks its status and decodes the answer into out.
func (d *dash) want(status int, method, path, body string, out any) {
	d.t.Helper()
	resp, b, err := d.raw(method, path, body)
	if err != nil || resp.StatusCode != status {
		d.t.Fatalf("%s %s: %d %s (%v), want %d", method, path, resp.StatusCode, b, err, status)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			d.t.Fatalf("%s %s: %v in %s", method, path, err, b)
		}
	}
}

// refused checks that a request is answered status with code.
func (d *dash) refused(status int, code, method, path, body string) {
	d.t.Helper()
	var e struct{ Error, Code string }
	d.want(status, method, path, body, &e)
	if e.Code != code || e.Error == "" {
		d.t.Errorf("%s %s: code %q (%s), want %q", method, path, e.Code, e.Error, code)
	}
}

// confirm sends a request without a token and returns the one it answers.
func (d *dash) confirm(method, path, body string) string {
	d.t.Helper()
	var n api.ConfirmNeeded
	d.want(http.StatusConflict, method, path, body, &n)
	if n.Code != "confirm_needed" || n.Confirm == "" || !n.Expires.After(time.Now()) {
		d.t.Fatalf("%s %s: %+v, want a confirm token", method, path, n)
	}
	return n.Confirm
}

// commit stores a snapshot of a folder source "files" straight in the
// store. A name ending in "/" is a folder, a value "-> x" a symlink to x.
func (d *dash) commit(tenant, job, tag string, files map[string]string) {
	d.t.Helper()
	ctx := context.Background()
	put := func(b []byte) string {
		dg := protocol.Digest(b)
		if _, err := d.st.PutBlob(ctx, tenant, dg, int64(len(b)), store.Raw, bytes.NewReader(b)); err != nil {
			d.t.Fatal(err)
		}
		return dg
	}
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: chunk.ID,
		Created: "2026-12-18T10:00:00Z", Client: protocol.Client{Name: "manage-test", Version: "1"},
		Sources: []protocol.Source{{Name: "files", Kind: "folder"}},
		Entries: []protocol.Entry{{Path: "files", Type: "dir"}}}
	for n, data := range files {
		e := protocol.Entry{Path: "files/" + n, Type: "file", Mode: ptr(uint32(0o644)), Blobs: []protocol.BlobRef{}}
		if target, ok := strings.CutPrefix(data, "-> "); ok {
			e = protocol.Entry{Path: e.Path, Type: "symlink", Target: &target}
		} else if dir, ok := strings.CutSuffix(e.Path, "/"); ok {
			e = protocol.Entry{Path: dir, Type: "dir"}
		} else {
			e.Size = ptr(int64(len(data)))
			if data != "" {
				e.Blobs = append(e.Blobs, protocol.BlobRef{Digest: put([]byte(data)), Size: *e.Size})
			}
		}
		m.Entries = append(m.Entries, e)
	}
	slices.SortFunc(m.Entries, func(a, b protocol.Entry) int { return strings.Compare(a.Path, b.Path) })
	b, err := m.Encode()
	if err != nil {
		d.t.Fatal(err)
	}
	d.manifest = len(b)
	if _, _, err := d.st.Commit(ctx, tenant, job, tag, put(b), int64(len(b))); err != nil {
		d.t.Fatal(err)
	}
}

func (d *dash) add(tenant string) {
	d.t.Helper()
	if _, err := d.st.AddTenant(context.Background(), tenant); err != nil {
		d.t.Fatal(err)
	}
}

// damage overwrites the stored file of a blob with content data.
func (d *dash) damage(tenant, data string) {
	d.t.Helper()
	h := strings.TrimPrefix(protocol.Digest([]byte(data)), "sha256:")
	p := filepath.Join(d.dir, "sync", "tenants", tenant, "blobs", "sha256", h[:2], h+".zst")
	if _, err := os.Stat(p); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("damaged"), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

// ended waits for a task to end.
func (d *dash) ended(id string) api.Task {
	d.t.Helper()
	for range 500 {
		var out struct{ Task api.Task }
		d.want(200, "GET", "/v1/sync/tasks/"+id, "", &out)
		if out.Task.State != api.TaskRunning {
			return out.Task
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.t.Fatal("the task did not end")
	return api.Task{}
}

const snaps = "/v1/sync/tenants/acme/jobs/app/snapshots"

type tenantsAnswer struct {
	Tenants []api.TenantView
	Push    api.PushInfo
}

// Every management route needs the dashboard session, and none is on the
// push API's listener, with a tenant's token or without.
func TestManagementNeedsSession(t *testing.T) {
	d := newDash(t)
	token, err := d.st.AddTenant(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("{tenant}", "acme", "{job}", "app", "{tag}", "t1", "{id}", "x")
	for _, r := range d.svc.Routes() {
		if r.SocketOnly {
			t.Errorf("%s is socket-only", r.Pattern)
		}
		method, path, _ := strings.Cut(fill.Replace(r.Pattern), " ")
		for _, base := range []string{d.base, "http://" + d.svc.ListenAddr()} {
			req, _ := http.NewRequest(method, base+path, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if base == d.base && resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s without a session: %d", r.Pattern, resp.StatusCode)
			}
			if base != d.base && resp.StatusCode/100 != 4 {
				t.Errorf("%s on the push API: %d", r.Pattern, resp.StatusCode)
			}
		}
	}
	// A write from another origin is refused even with the session.
	req, _ := http.NewRequest("POST", d.base+"/v1/sync/tenants", strings.NewReader(`{"name":"evil"}`))
	req.Header.Set("Origin", "http://evil.example")
	resp, err := d.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin create: %d", resp.StatusCode)
	}
}

func TestManageTenants(t *testing.T) {
	d := newDash(t)
	var list tenantsAnswer
	d.want(200, "GET", "/v1/sync/tenants", "", &list)
	if list.Tenants == nil || len(list.Tenants) != 0 || len(list.Push.ReceiptKeys) != 1 || list.Push.URL != "http://"+d.svc.ListenAddr() {
		t.Errorf("empty: %+v", list)
	}
	d.refused(400, "name_invalid", "POST", "/v1/sync/tenants", `{"name":"Not OK"}`)
	d.refused(400, "bad_request", "POST", "/v1/sync/tenants", `{"nom":"acme"}`)
	d.refused(400, "bad_request", "POST", "/v1/sync/tenants", ``)
	d.changes.take()
	var made api.TokenResponse
	d.want(201, "POST", "/v1/sync/tenants", `{"name":"acme"}`, &made)
	if made.Tenant.Name != "acme" || made.Tenant.Health != api.HealthEmpty || !strings.HasPrefix(made.Token, store.TokenPrefix) {
		t.Errorf("made: %+v", made.Tenant)
	}
	if got := d.changes.take(); !slices.Contains(got, api.ChangeTenants) {
		t.Errorf("events after a create: %v", got)
	}
	d.refused(409, "tenant_exists", "POST", "/v1/sync/tenants", `{"name":"acme"}`)

	// The token works on the push API; a new one replaces it at once.
	auth := func(token string) error {
		_, _, err := d.st.Authenticate(context.Background(), token)
		return err
	}
	if err := auth(made.Token); err != nil {
		t.Error(err)
	}
	var again api.TokenResponse
	d.want(200, "POST", "/v1/sync/tenants/acme/token", "", &again)
	if auth(made.Token) == nil || auth(again.Token) != nil {
		t.Error("the new token did not replace the old one")
	}
	d.refused(404, "tenant_unknown", "POST", "/v1/sync/tenants/nope/token", "")

	var one struct {
		Tenant api.TenantView
		Jobs   []api.JobView
	}
	d.want(200, "POST", "/v1/sync/tenants/acme/disable", "", &one)
	if _, disabled, _ := d.st.Authenticate(context.Background(), again.Token); !disabled || !one.Tenant.Disabled {
		t.Error("not disabled")
	}
	d.want(200, "POST", "/v1/sync/tenants/acme/enable", "", &one)
	if one.Tenant.Disabled {
		t.Error("not enabled")
	}
	d.refused(404, "tenant_unknown", "GET", "/v1/sync/tenants/nope", "")

	d.commit("acme", "app", "t1", map[string]string{"a": "aa"})
	if got := d.changes.take(); !slices.Contains(got, api.ChangeSnapshots) {
		t.Errorf("events after a commit: %v", got)
	}
	d.want(200, "GET", "/v1/sync/tenants/acme", "", &one)
	if one.Tenant.Health != api.HealthOK || one.Tenant.LastBackup == "" || one.Tenant.StoredBytes == 0 ||
		len(one.Jobs) != 1 || one.Jobs[0].Newest != "t1" || one.Jobs[0].Health != api.HealthOK {
		t.Errorf("with a snapshot: %+v", one)
	}

	// Retention: one or both, within bounds.
	ret := "/v1/sync/tenants/acme/jobs/app/retention"
	var job struct{ Job api.JobView }
	d.want(200, "PUT", ret, `{"keepDays":5}`, &job)
	d.want(200, "PUT", ret, `{"keepLast":2}`, &job)
	if job.Job.KeepDays != 5 || job.Job.KeepLast != 2 {
		t.Errorf("retention: %+v", job)
	}
	for _, body := range []string{`{}`, `{"keepDays":-1}`, `{"keepLast":0}`, `{"keepDays":200000}`} {
		d.refused(400, "bad_request", "PUT", ret, body)
	}
	d.refused(404, "job_unknown", "PUT", "/v1/sync/tenants/acme/jobs/nope/retention", `{"keepLast":2}`)
	var js struct{ Jobs []api.JobView }
	d.want(200, "GET", "/v1/sync/jobs", "", &js)
	if len(js.Jobs) != 1 || js.Jobs[0].KeepLast != 2 {
		t.Errorf("jobs: %+v", js)
	}
	d.refused(404, "tenant_unknown", "GET", "/v1/sync/jobs?tenant=nope", "")
}

// A token is in the answer that made it and nowhere else: not in any other
// answer, the log, the database or the workspace's files.
func TestTokensDoNotLeak(t *testing.T) {
	d := newDash(t)
	var a, b api.TokenResponse
	d.want(201, "POST", "/v1/sync/tenants", `{"name":"acme"}`, &a)
	d.want(200, "POST", "/v1/sync/tenants/acme/token", "", &b)
	d.commit("acme", "app", "t1", map[string]string{"a": "aa"})
	var v struct{ Task api.Task }
	d.want(202, "POST", snaps+"/t1/verify", "", &v)
	d.ended(v.Task.ID)

	hash := func(tok string) []byte { return []byte(strings.TrimPrefix(protocol.Digest([]byte(tok)), "sha256:")) }
	check := func(where string, data []byte) {
		t.Helper()
		for _, tok := range []string{a.Token, b.Token} {
			if bytes.Contains(data, []byte(strings.TrimPrefix(tok, store.TokenPrefix))) {
				t.Errorf("a token is in %s", where)
			}
			if bytes.Contains(data, hash(tok)) {
				t.Errorf("a token's hash is in %s", where)
			}
		}
	}
	fill := strings.NewReplacer("{tenant}", "acme", "{job}", "app", "{tag}", "t1", "{id}", v.Task.ID)
	for _, r := range d.svc.Routes() {
		if method, path, _ := strings.Cut(fill.Replace(r.Pattern), " "); method == "GET" {
			_, body, _ := d.raw(method, path, "")
			check(r.Pattern, body)
		}
	}
	for _, path := range []string{"/v1/activity", "/v1/status"} {
		_, body, _ := d.raw("GET", path, "")
		check(path, body)
	}
	_, body, _ := d.raw("DELETE", "/v1/sync/tenants/acme", "")
	check("the confirm answer", body)
	logged := false
	filepath.WalkDir(d.dir, func(p string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			data, _ := os.ReadFile(p)
			check(p, data)
			logged = logged || (strings.HasSuffix(p, ".log") && len(data) > 0)
		}
		return nil
	})
	if !logged {
		t.Error("no log was checked")
	}
}

// Removing takes a one-use token for exactly that thing.
func TestRemoveNeedsConfirm(t *testing.T) {
	d := newDash(t)
	d.add("acme")
	d.add("other")
	for _, tag := range []string{"t1", "t2", "t3"} {
		d.commit("acme", "app", tag, map[string]string{"a": tag})
	}
	d.commit("other", "app", "t1", map[string]string{"a": "x"})
	const acme = "/v1/sync/tenants/acme"
	exists := func(path string) bool {
		resp, _, _ := d.raw("GET", path, "")
		return resp.StatusCode == 200
	}

	tok := d.confirm("DELETE", snaps+"/t3", "")
	d.refused(409, "confirm_stale", "DELETE", snaps+"/t2?confirm="+tok, "") // another snapshot
	d.refused(409, "confirm_stale", "DELETE", snaps+"/t3?confirm="+tok, "") // spent by that
	d.refused(409, "confirm_stale", "DELETE", snaps+"/t3?confirm=made-up", "")
	tok = d.confirm("DELETE", snaps+"/t3", "")
	d.refused(409, "confirm_stale", "DELETE", acme+"?confirm="+tok, "") // a snapshot's token for its tenant
	if !exists(snaps+"/t2") || !exists(snaps+"/t3") {
		t.Fatal("a refused remove removed something")
	}
	d.refused(400, "bad_request", "DELETE", snaps+"/latest", "")

	// The tag holds other content than when it was confirmed.
	tok = d.confirm("DELETE", snaps+"/t3", "")
	row, err := d.st.FindSnapshot(context.Background(), "acme", "app", "t3")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.st.RemoveSnapshot(context.Background(), "acme", "app", "t3", row.Manifest); err != nil {
		t.Fatal(err)
	}
	d.commit("acme", "app", "t3", map[string]string{"a": "something else"})
	d.refused(409, "confirm_stale", "DELETE", snaps+"/t3?confirm="+tok, "")

	d.changes.take()
	tok = d.confirm("DELETE", snaps+"/t3", "")
	d.want(200, "DELETE", snaps+"/t3?confirm="+tok, "", nil)
	d.refused(404, "snapshot_unknown", "DELETE", snaps+"/t3?confirm="+tok, "")
	var det api.SnapshotDetail
	d.want(200, "GET", snaps+"/latest", "", &det)
	if det.Tag != "t2" || !det.Newest || det.Previous != "t1" {
		t.Errorf("latest after removing it: %+v", det)
	}
	if got := d.changes.take(); !slices.Contains(got, api.ChangeSnapshots) {
		t.Errorf("events: %v", got)
	}

	// Not while a task reads it.
	task, err := d.svc.StartBlockedTask(api.TaskRestore, "acme", "app", "t2")
	if err != nil {
		t.Fatal(err)
	}
	d.refused(409, "in_use", "DELETE", snaps+"/t2", "")
	d.refused(409, "in_use", "DELETE", acme, "")
	d.confirm("DELETE", snaps+"/t1", "")
	d.want(200, "POST", "/v1/activity/"+url.PathEscape("sync-restore:"+task.ID)+"/cancel", "", nil)
	d.ended(task.ID)

	// The tenant goes with everything it stored; the other one stays.
	tok = d.confirm("DELETE", acme, "")
	d.refused(409, "confirm_stale", "DELETE", "/v1/sync/tenants/other?confirm="+tok, "")
	tok = d.confirm("DELETE", acme, "")
	d.want(200, "DELETE", acme+"?confirm="+tok, "", nil)
	d.refused(404, "tenant_unknown", "GET", acme, "")
	ents, _ := os.ReadDir(filepath.Join(d.dir, "sync", "tenants"))
	if len(ents) != 1 || ents[0].Name() != "other" {
		t.Errorf("tenant folders left: %v", ents)
	}
	// A token for a removed tenant is no good for a new one of that name.
	tok = d.confirm("DELETE", "/v1/sync/tenants/other", "")
	other, _ := d.st.Tenant(context.Background(), "other")
	if err := d.st.RemoveTenant(context.Background(), "other", other.Created); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second))) // created_at has seconds
	d.add("other")
	d.refused(409, "confirm_stale", "DELETE", "/v1/sync/tenants/other?confirm="+tok, "")
}

func TestSnapshotPages(t *testing.T) {
	d := newDash(t)
	d.add("acme")
	d.commit("acme", "app", "t1", map[string]string{"a": "one", "b": "gone", "same": "s"})
	files := map[string]string{"a": "two!", "same": "s", "z/deep/x": "12345", "z/y": "1", "link": "-> a", "empty/": ""}
	d.commit("acme", "app", "t2", files)
	d.commit("acme", "app", "t3", files)

	type page struct {
		Snapshots []api.SnapshotView
		Next      string
	}
	var p page
	d.want(200, "GET", snaps+"?limit=2", "", &p)
	if len(p.Snapshots) != 2 || p.Snapshots[0].Tag != "t3" || p.Next != "t2" || p.Snapshots[0].Files != 4 {
		t.Errorf("page 1: %+v", p)
	}
	p = page{}
	d.want(200, "GET", snaps+"?limit=2&after=t2", "", &p)
	if len(p.Snapshots) != 1 || p.Snapshots[0].Tag != "t1" || p.Next != "" {
		t.Errorf("page 2: %+v", p)
	}
	d.refused(404, "snapshot_unknown", "GET", snaps+"?after=nope", "")
	d.refused(400, "bad_request", "GET", snaps+"?limit=0", "")
	d.refused(404, "job_unknown", "GET", "/v1/sync/tenants/acme/jobs/nope/snapshots", "")
	d.refused(404, "tenant_unknown", "GET", "/v1/sync/tenants/nope/jobs/app/snapshots", "")

	var det api.SnapshotDetail
	d.want(200, "GET", snaps+"/t2", "", &det)
	if det.Newest || det.Previous != "t1" || det.Symlinks != 1 || det.Dirs != 2 || det.Client.Name != "manage-test" || det.Labels == nil {
		t.Errorf("detail: %+v", det)
	}

	type listing struct {
		Total   int
		Entries []struct {
			Name, Path, Type, Target string
			Size, Files, Bytes       *int64
		}
	}
	ls := func(query string) (listing, string) {
		t.Helper()
		var l listing
		d.want(200, "GET", snaps+"/t2/files"+query, "", &l)
		var names []string
		for _, e := range l.Entries {
			names = append(names, e.Type+":"+e.Path)
		}
		return l, strings.Join(names, " ")
	}
	if _, got := ls(""); got != "dir:files" {
		t.Errorf("top: %s", got)
	}
	l, got := ls("?path=files")
	if got != "dir:files/empty dir:files/z file:files/a symlink:files/link file:files/same" {
		t.Errorf("files: %s", got)
	}
	if z := l.Entries[1]; *z.Files != 2 || *z.Bytes != 6 || *l.Entries[0].Files != 0 || l.Entries[3].Target != "a" {
		t.Errorf("counts: %+v", l.Entries)
	}
	if l, got := ls("?path=files&offset=1&limit=2"); got != "dir:files/z file:files/a" || l.Total != 5 {
		t.Errorf("page: %s of %d", got, l.Total)
	}
	if l, got := ls("?path=files&offset=99"); got != "" || l.Entries == nil {
		t.Errorf("past the end: %q", got)
	}
	if _, got := ls("?path=files/z"); got != "dir:files/z/deep file:files/z/y" { // z is not in the manifest
		t.Errorf("implied: %s", got)
	}
	d.refused(400, "bad_request", "GET", snaps+"/t2/files?path=files/a", "")
	for _, bad := range []string{"files/nope", "../../etc", "/etc", "files/", "file"} {
		d.refused(404, "path_unknown", "GET", snaps+"/t2/files?path="+url.QueryEscape(bad), "")
	}

	type diff struct {
		From, To                       string
		Total, Added, Removed, Changed int
		Changes                        []struct{ Op, Path string }
	}
	var df diff
	d.want(200, "GET", snaps+"/t2/diff", "", &df)
	if df.From != "t1" || df.To != "t2" || df.Changed != 1 || df.Removed != 1 || df.Added != 4 || df.Total != 6 || len(df.Changes) != 6 {
		t.Errorf("diff: %+v", df)
	}
	df = diff{}
	d.want(200, "GET", snaps+"/latest/diff?from=t1&offset=5&limit=5", "", &df)
	if df.To != "t3" || df.Total != 6 || len(df.Changes) != 1 {
		t.Errorf("diff page: %+v", df)
	}
	df = diff{}
	d.want(200, "GET", snaps+"/t3/diff", "", &df)
	if df.Total != 0 || df.Changes == nil {
		t.Errorf("no difference: %+v", df)
	}
	d.refused(404, "snapshot_unknown", "GET", snaps+"/t1/diff", "")
}

func TestDownload(t *testing.T) {
	d := newDash(t)
	d.add("acme")
	html := "<script>alert(1)</script>"
	d.commit("acme", "app", "t1", map[string]string{"x.html": html, "none": "", "link": "-> x.html", "d/one": "1", "d/two": "22",
		"big1": strings.Repeat("a", 100_000), "big2": strings.Repeat("b", 100_000)})
	dl := snaps + "/t1/download"

	headers := func(resp *http.Response, typ, name string) {
		t.Helper()
		h := resp.Header
		disp, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
		if err != nil || disp != "attachment" || params["filename"] != name {
			t.Errorf("Content-Disposition %q, want attachment %q", h.Get("Content-Disposition"), name)
		}
		if h.Get("Content-Type") != typ || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("headers: %v", h)
		}
	}
	resp, body, err := d.raw("GET", dl+"?path=files/x.html", "")
	if err != nil || resp.StatusCode != 200 || string(body) != html || resp.ContentLength != int64(len(html)) {
		t.Errorf("file: %d %q %v", resp.StatusCode, body, err)
	}
	headers(resp, "application/octet-stream", "x.html")
	resp, body, _ = d.raw("GET", dl+"?path=files/none", "")
	if resp.StatusCode != 200 || len(body) != 0 {
		t.Errorf("empty file: %d %q", resp.StatusCode, body)
	}
	headers(resp, "application/octet-stream", "none")
	resp, body, _ = d.raw("HEAD", dl+"?path=files/x.html", "")
	if resp.StatusCode != 200 || len(body) != 0 || resp.ContentLength != int64(len(html)) {
		t.Errorf("HEAD: %d %d", resp.StatusCode, resp.ContentLength)
	}

	names := func(b []byte) string {
		t.Helper()
		var out []string
		tr := tar.NewReader(bytes.NewReader(b))
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				return strings.Join(out, " ")
			}
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, h.Name)
		}
	}
	resp, body, _ = d.raw("GET", dl+"?path=files/d", "")
	headers(resp, "application/x-tar", "acme-app-t1-d.tar")
	if got := names(body); got != "d/ d/one d/two" {
		t.Errorf("folder: %s", got)
	}
	resp, body, _ = d.raw("GET", dl, "")
	headers(resp, "application/x-tar", "acme-app-t1.tar")
	if got := names(body); !strings.HasPrefix(got, "files/ files/big1 files/big2 files/d/ files/d/one") {
		t.Errorf("all: %s", got)
	}
	d.refused(400, "bad_request", "GET", dl+"?path=files/link", "")
	d.refused(404, "path_unknown", "GET", dl+"?path=../../../etc/passwd", "")

	// Damage: an error answer before anything is sent, a cut connection after.
	d.damage("acme", strings.Repeat("b", 100_000))
	d.refused(422, "snapshot_damaged", "GET", dl+"?path=files/big2", "")
	if resp, _, err := d.raw("GET", dl, ""); resp.StatusCode != 200 || err == nil {
		t.Errorf("a damaged tar looked complete: %d", resp.StatusCode)
	}
}

func TestAttachment(t *testing.T) {
	for name, want := range map[string]string{
		"a.txt":                    "a.txt",
		`q"uo\te.txt`:              `q"uo_te.txt`,
		"a\r\nSet-Cookie: x=1.txt": "a__Set-Cookie: x=1.txt",
		"exe\u202etxt.sh":          "exe_txt.sh",
		"bild ü.png":               "bild ü.png",
		"\x00":                     "_",
	} {
		v := api.Attachment(name)
		disp, params, err := mime.ParseMediaType(v)
		if err != nil || disp != "attachment" || params["filename"] != want || strings.ContainsAny(v, "\r\n") {
			t.Errorf("%q: %q, file name %q, want %q (%v)", name, v, params["filename"], want, err)
		}
	}
}

func TestRestoreRoute(t *testing.T) {
	d := newDash(t)
	d.add("acme")
	d.commit("acme", "app", "t1", map[string]string{"a": "aa", "d/one": "1", "link": "-> /etc/passwd"})
	d.commit("acme", "app", "t2", map[string]string{"a": "bb"})
	out, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	re := snaps + "/t1/restore"
	body := func(to, path string) string {
		b, _ := json.Marshal(map[string]string{"to": to, "path": path})
		return string(b)
	}
	to := filepath.Join(out, "new")

	// Where it may not go.
	os.Mkdir(filepath.Join(out, "there"), 0o755)
	os.Symlink(filepath.Join(out, "nowhere"), filepath.Join(out, "dangling"))
	os.Symlink(d.dir, filepath.Join(out, "ws"))
	os.WriteFile(filepath.Join(out, "file"), []byte("mine"), 0o600)
	for _, p := range []string{"there", "dangling", "file"} {
		d.refused(409, "destination_exists", "POST", re, body(filepath.Join(out, p), ""))
	}
	d.refused(409, "destination_exists", "POST", re, body("/", ""))
	for _, p := range []string{"", "relative/new", "~", out + "/missing/new", out + "/file/new", out + "/ws/new", d.dir + "/new",
		filepath.Join(d.dir, "sync", "new"), out + "/nul\x00"} {
		d.refused(400, "destination_invalid", "POST", re, body(p, ""))
	}
	d.refused(404, "path_unknown", "POST", re, body(to, "../x"))
	d.refused(400, "bad_request", "POST", snaps+"/latest/restore", body(to, ""))

	// The token is for this snapshot, path and destination, once.
	tok := d.confirm("POST", re, body(to, ""))
	d.refused(409, "confirm_stale", "POST", re+"?confirm="+tok, body(to+"2", ""))
	tok = d.confirm("POST", re, body(to, ""))
	d.refused(409, "confirm_stale", "POST", re+"?confirm="+tok, body(to, "files/d"))
	tok = d.confirm("POST", re, body(to, ""))
	d.refused(409, "confirm_stale", "POST", snaps+"/t2/restore?confirm="+tok, body(to, ""))
	if _, err := os.Lstat(to); err == nil {
		t.Fatal("a refused restore made its folder")
	}
	tok = d.confirm("POST", re, body(to, ""))
	d.changes.take()
	var started struct{ Task api.Task }
	d.want(202, "POST", re+"?confirm="+tok, body(to, ""), &started)
	task := d.ended(started.Task.ID)
	if task.State != api.TaskDone || task.To != to || task.Result.Files != 2 || task.DoneBytes != 3 || task.TotalBytes != 3 || task.Ended == nil {
		t.Errorf("task: %+v %+v", task, task.Result)
	}
	if b, _ := os.ReadFile(filepath.Join(to, "files", "a")); string(b) != "aa" {
		t.Errorf("restored %q", b)
	}
	if got, _ := os.Readlink(filepath.Join(to, "files", "link")); got != "/etc/passwd" {
		t.Errorf("link: %q", got)
	}
	if got := d.changes.take(); !slices.Contains(got, api.ChangeTasks) {
		t.Errorf("events: %v", got)
	}
	d.refused(409, "destination_exists", "POST", re+"?confirm="+tok, body(to, ""))

	// The folder appears between the confirm and the restore.
	raced := filepath.Join(out, "raced")
	tok = d.confirm("POST", re, body(raced, ""))
	os.Mkdir(raced, 0o755)
	d.refused(409, "destination_exists", "POST", re+"?confirm="+tok, body(raced, ""))
	if ents, _ := os.ReadDir(raced); len(ents) != 0 {
		t.Errorf("wrote into an existing folder: %v", ents)
	}

	// Part of it.
	part := filepath.Join(out, "part")
	tok = d.confirm("POST", re, body(part, "files/d"))
	d.want(202, "POST", re+"?confirm="+tok, body(part, "files/d"), &started)
	if task := d.ended(started.Task.ID); task.State != api.TaskDone || task.Path != "files/d" {
		t.Errorf("part: %+v", task)
	}
	if b, _ := os.ReadFile(filepath.Join(part, "d", "one")); string(b) != "1" {
		t.Errorf("part: %q", b)
	}

	// Damage is reported, and the rest restored.
	d.damage("acme", "aa")
	bad := filepath.Join(out, "bad")
	tok = d.confirm("POST", re, body(bad, ""))
	d.want(202, "POST", re+"?confirm="+tok, body(bad, ""), &started)
	if task := d.ended(started.Task.ID); task.State != api.TaskFailed || task.ProblemCount != 1 || task.Error == "" || task.Result.Files != 1 {
		t.Errorf("damaged: %+v %+v", task, task.Result)
	}
	var acts activity.Response
	d.want(200, "GET", "/v1/activity", "", &acts)
	if len(acts.Items) != 3 || acts.Items[0].State != activity.Failed || acts.Items[0].Kind != activity.KindSyncRestore ||
		acts.Items[0].Title != "Restore acme/app@t1" || acts.Items[0].Link != "/sync/tasks/"+started.Task.ID {
		t.Errorf("activity: %+v", acts)
	}
}

// Verify finds damage, and the lists then show it.
func TestVerifyRoute(t *testing.T) {
	d := newDash(t)
	d.add("acme")
	d.commit("acme", "app", "t1", map[string]string{"a": "aa", "b": "bb"})
	d.commit("acme", "app", "t2", map[string]string{"b": "bb"})
	verify := func() api.Task {
		t.Helper()
		var v struct{ Task api.Task }
		d.want(202, "POST", snaps+"/t1/verify", "", &v)
		return d.ended(v.Task.ID)
	}
	if task := verify(); task.State != api.TaskDone || task.Result.Blobs != 2 || task.DoneBytes != 4 {
		t.Errorf("intact: %+v", task)
	}
	d.damage("acme", "aa")
	d.changes.take()
	if task := verify(); task.State != api.TaskFailed || task.ProblemCount != 1 || task.Result.Problems[0].Path != "files/a" {
		t.Errorf("damaged: %+v", task)
	}
	if got := d.changes.take(); !slices.Contains(got, api.ChangeSnapshots) {
		t.Errorf("events: %v", got)
	}
	var p struct{ Snapshots []api.SnapshotView }
	d.want(200, "GET", snaps, "", &p)
	if p.Snapshots[0].Damaged || !p.Snapshots[1].Damaged {
		t.Errorf("snapshots: %+v", p)
	}
	var list tenantsAnswer
	d.want(200, "GET", "/v1/sync/tenants", "", &list)
	if list.Tenants[0].Health != api.HealthDamaged || list.Tenants[0].DamagedSnapshots != 1 {
		t.Errorf("tenant: %+v", list.Tenants[0])
	}

	// A snapshot whose manifest is damaged can still be listed and removed.
	row, _ := d.st.FindSnapshot(context.Background(), "acme", "app", "t2")
	h := strings.TrimPrefix(row.Manifest, "sha256:")
	os.WriteFile(filepath.Join(d.dir, "sync", "tenants", "acme", "blobs", "sha256", h[:2], h+".zst"), []byte("x"), 0o600)
	d.refused(422, "snapshot_damaged", "GET", snaps+"/t2", "")
	d.refused(422, "snapshot_damaged", "POST", snaps+"/t2/verify", "")
	d.want(200, "GET", snaps, "", &p)
	if !p.Snapshots[0].Damaged {
		t.Errorf("a damaged manifest is not shown: %+v", p)
	}
	d.want(200, "DELETE", snaps+"/t2?confirm="+d.confirm("DELETE", snaps+"/t2", ""), "", nil)
}

func TestTasks(t *testing.T) {
	d := newDash(t)
	var first api.Task
	for i := range api.MaxTasks {
		task, err := d.svc.StartBlockedTask(api.TaskVerify, "acme", "app", fmt.Sprint("t", i))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = task
		}
	}
	// The same verify again is the one that runs; another task is one too many.
	if again, err := d.svc.StartBlockedTask(api.TaskVerify, "acme", "app", "t0"); err != nil || again.ID != first.ID {
		t.Errorf("again: %+v %v", again, err)
	}
	if _, err := d.svc.StartBlockedTask(api.TaskRestore, "acme", "app", "t0"); err == nil {
		t.Error("no limit on tasks")
	}
	// Each has an activity item that opens its page (a link notify knows).
	var acts activity.Response
	d.want(200, "GET", "/v1/activity", "", &acts)
	if len(acts.Items) != api.MaxTasks {
		t.Errorf("activity: %+v", acts)
	}
	for _, it := range acts.Items {
		if it.Link != "/sync/tasks/"+it.Ref || notify.Page(notify.Event{Link: it.Link}) != it.Link {
			t.Errorf("activity link of %s: %q", it.ID, it.Link)
		}
	}
	id := url.PathEscape("sync-verify:" + first.ID)
	d.want(409, "POST", "/v1/activity/"+id+"/retry", "", nil)
	d.want(200, "POST", "/v1/activity/"+id+"/cancel", "", nil)
	if task := d.ended(first.ID); task.State != api.TaskCancelled || task.Error != "" {
		t.Errorf("cancelled: %+v", task)
	}
	d.want(409, "POST", "/v1/activity/"+id+"/cancel", "", nil)
	d.want(200, "POST", "/v1/activity/"+id+"/dismiss", "", nil)
	d.refused(404, "task_unknown", "GET", "/v1/sync/tasks/nope", "")
	// The rest end with the daemon (Shutdown would hang on them).
}
