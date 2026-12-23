package pull

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

const aDraft = `{"connection": {"name": "web-prod", "host": "web-prod"}, "app": "shop", "runtime": "docker", "target": "shop-web",
	"job": "data", "sources": [{"kind": "folder", "name": "uploads", "path": "/app/uploads"}, {"kind": "postgres", "name": "main", "database": "shop"}],
	"schedule": {"kind": "weekly", "weekday": "sun", "at": "03:00", "alertAfter": 0}, "keepDays": 90}`

// draftRig is a daemon, a browser signed in to it, and the terminal's
// socket.
type draftRig struct {
	*clockRig
	hc     *http.Client
	socket *api.Client
}

func newDraftRig(t *testing.T) *draftRig {
	c := newClockRig(t)
	c.SSHHost = func(name string) (string, bool) { return "10.0.0.5", name == "web-prod" || name == "web-2" }
	return &draftRig{clockRig: c, hc: webtest.SignIn(t, c.d.DB().DB, c.d.HTTPAddr()),
		socket: api.NewSocketClient(daemon.Workspace{Dir: c.dir}.SocketPath())}
}

func (r *draftRig) forward(d time.Duration) {
	r.with(func() { r.at = r.at.Add(d) })
}

// browser sends a request as the dashboard does.
func (r *draftRig) browser(method, path, body string, want int, out any) {
	r.t.Helper()
	req, err := http.NewRequest(method, "http://"+r.d.HTTPAddr()+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	res, err := r.hc.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		r.t.Fatalf("%s %s %s: %d, want %d\n%s", method, path, body, res.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *draftRig) make(body string) (s DraftState) {
	r.t.Helper()
	r.browser("POST", "/v1/sync/drafts", body, http.StatusCreated, &s)
	return s
}

func (r *draftRig) state(id string) (s DraftState) {
	r.t.Helper()
	r.browser("GET", "/v1/sync/drafts/"+id, "", http.StatusOK, &s)
	return s
}

func (r *draftRig) terminal(method, path string) error {
	return r.socket.Do(r.ctx, method, "/v1/sync/approvals/"+path, nil, nil)
}

// rows counts what is set up.
func (r *draftRig) rows() string {
	r.t.Helper()
	var out []string
	for _, table := range []string{"sync_tenants", "sync_connections", "sync_pull_apps", "sync_pull_jobs", "sync_schedules", "sync_jobs", "sync_runs"} {
		var n int
		if err := r.st.db.QueryRowContext(r.ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, fmt.Sprint(n))
	}
	return strings.Join(out, " ")
}

const nothing = "0 0 0 0 0 0 0"

func TestDraftApproved(t *testing.T) {
	r := newDraftRig(t)
	s := r.make(aDraft)
	if s.State != DraftWaiting || s.Command != "ferrybox approve "+s.Code || s.Expires != "2026-06-01T00:15:00.000Z" || s.Draft.KeepLast != 7 {
		t.Errorf("%+v", s)
	}
	// It is text: nothing was made, and nothing runs.
	if err := r.step(r.ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(); got != nothing {
		t.Fatalf("a draft made %s", got)
	}

	var a Approval
	// However the code is typed.
	if err := r.socket.Get(r.ctx, "/v1/sync/approvals/"+strings.ToLower(strings.ReplaceAll(s.Code, "-", "")), &a); err != nil {
		t.Fatal(err)
	}
	if !a.NewApp || !a.NewConnection || a.Address != "10.0.0.5" || len(a.Draft.Sources) != 2 {
		t.Errorf("%+v", a)
	}
	if err := r.terminal("POST", s.Code+"/approve"); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(); got != "1 1 1 1 1 1 0" {
		t.Errorf("made %s", got)
	}
	if got := r.state(s.ID); got.State != DraftApproved || got.Code != "" || got.Command != "" {
		t.Errorf("%+v", got)
	}
	j, err := r.st.Job(r.ctx, "shop", "data")
	if err != nil || len(j.Sources) != 2 || j.MaxBytes != DefaultMaxBytes {
		t.Errorf("%+v %v", j, err)
	}
	jobs, err := r.Sync.Store().Jobs(r.ctx, "shop")
	if err != nil || len(jobs) != 1 || jobs[0].KeepDays != 90 || jobs[0].KeepLast != 7 {
		t.Errorf("%+v %v", jobs, err)
	}
	// The first backup is now, the next one on Sunday.
	if err := r.step(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.wg.Wait()
	runs, err := r.st.Runs(r.ctx, "shop", "data", 0, 10)
	if err != nil || len(runs) != 1 || runs[0].State != StateDone {
		t.Errorf("%+v %v", runs, err)
	}
	if sc, err := r.Schedule(r.ctx, "shop", "data"); err != nil || sc.Next != "2026-06-07T03:00:00.000Z" {
		t.Errorf("%+v %v", sc, err)
	}

	// A second job of the same app changes neither app nor connection.
	s = r.make(strings.Replace(aDraft, `"job": "data"`, `"job": "more"`, 1))
	if err := r.terminal("POST", s.Code+"/approve"); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(); got != "1 1 1 2 2 2 1" {
		t.Errorf("made %s", got)
	}
}

// HTTP cannot approve, whatever the browser sends, and only a signed-in
// page of the dashboard can make a draft.
func TestDraftHTTPCannotApprove(t *testing.T) {
	r := newDraftRig(t)
	s := r.make(aDraft)
	for _, x := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/v1/sync/approvals/" + s.Code, 404},
		{"POST", "/v1/sync/approvals/" + s.Code + "/approve", 404},
		{"POST", "/v1/sync/approvals/" + s.Code + "/refuse", 404},
		{"POST", "/v1/sync/approvals/" + s.Code + "/../" + s.Code + "/approve", 404},
		{"POST", "/v1/sync/drafts/" + s.ID + "/approve", 404},
		// A draft cannot change.
		{"PUT", "/v1/sync/drafts/" + s.ID, 405},
		{"PATCH", "/v1/sync/drafts/" + s.ID, 405},
		{"POST", "/v1/sync/drafts/" + s.ID, 405},
		// The parts stay on the socket too.
		{"POST", "/v1/sync/connections", 405},
		{"PUT", "/v1/sync/pulls/shop", 404},
		{"PUT", "/v1/sync/pulls/shop/jobs/data", 404},
	} {
		r.browser(x.method, x.path, aDraft, x.want, nil)
	}
	if got := r.state(s.ID); got.State != DraftWaiting || got.Code != s.Code || r.rows() != nothing {
		t.Errorf("%+v, %s", got, r.rows())
	}
	// Every route that answers is SocketOnly, also for one added later.
	for _, x := range r.Routes() {
		if strings.Contains(x.Pattern, "approv") && !x.SocketOnly {
			t.Errorf("%s is on HTTP", x.Pattern)
		}
	}

	url := "http://" + r.d.HTTPAddr() + "/v1/sync/drafts"
	res, err := http.Post(url, "application/json", strings.NewReader(aDraft))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("not signed in: %d", res.StatusCode)
	}
	req, _ := http.NewRequest("POST", url, strings.NewReader(aDraft))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if res, err = r.hc.Do(req); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || len(r.listDrafts()) != 1 {
		t.Errorf("another site's page: %d", res.StatusCode)
	}
}

func TestDraftCodeWorksOnce(t *testing.T) {
	r := newDraftRig(t)
	s := r.make(aDraft)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = r.terminal("POST", s.Code+"/approve") }()
	}
	wg.Wait()
	good := 0
	for _, err := range errs {
		if err == nil {
			good++
		} else if !strings.Contains(err.Error(), "no request with this code") {
			t.Error(err)
		}
	}
	if good != 1 {
		t.Errorf("approved %d times", good)
	}
	if err := r.terminal("GET", s.Code); err == nil {
		t.Error("the code still shows")
	}

	// No is an answer as well, and so is taking it back.
	s = r.make(strings.Replace(aDraft, `"job": "data"`, `"job": "b"`, 1))
	if err := r.terminal("POST", s.Code+"/refuse"); err != nil {
		t.Fatal(err)
	}
	if err := r.terminal("POST", s.Code+"/approve"); err == nil {
		t.Error("approved after no")
	}
	if got := r.state(s.ID); got.State != DraftRefused {
		t.Errorf("%+v", got)
	}
	s = r.make(strings.Replace(aDraft, `"job": "data"`, `"job": "c"`, 1))
	r.browser("DELETE", "/v1/sync/drafts/"+s.ID, "", 200, nil)
	r.browser("GET", "/v1/sync/drafts/"+s.ID, "", 404, nil)
	r.browser("DELETE", "/v1/sync/drafts/"+s.ID, "", 404, nil)
	if err := r.terminal("POST", s.Code+"/approve"); err == nil {
		t.Error("approved after it was taken back")
	}
	if got := r.rows(); got != "1 1 1 1 1 1 0" {
		t.Error(got)
	}
}

func TestDraftEnds(t *testing.T) {
	r := newDraftRig(t)
	s := r.make(aDraft)
	r.forward(draftFor - time.Millisecond)
	if got := r.state(s.ID); got.State != DraftWaiting {
		t.Fatalf("%+v", got)
	}
	r.forward(time.Millisecond)
	if err := r.terminal("POST", s.Code+"/approve"); err == nil || r.rows() != nothing {
		t.Errorf("approved after its time: %v", err)
	}
	if got := r.state(s.ID); got.State != DraftEnded || got.Code != "" {
		t.Errorf("%+v", got)
	}
	r.forward(draftKept)
	r.browser("GET", "/v1/sync/drafts/"+s.ID, "", 404, nil)

	// A clock set back does not give more time.
	s = r.make(aDraft)
	r.forward(-time.Hour)
	if err := r.terminal("POST", s.Code+"/approve"); err == nil {
		t.Error("approved with the clock set back")
	}
	// Nor is one kept over a restart.
	r.forward(time.Hour)
	s = r.make(aDraft)
	r.d.Shutdown(r.ctx)
	r.start(r.change)
	if len(r.listDrafts()) != 0 {
		t.Error("kept over a restart")
	}
}

func TestDraftsWaitingAreFew(t *testing.T) {
	r := newDraftRig(t)
	var all []DraftState
	codes := map[string]bool{}
	for range maxDrafts {
		s := r.make(aDraft)
		all, codes[s.Code] = append(all, s), true
	}
	if len(codes) != maxDrafts {
		t.Error("the same code twice")
	}
	var e struct{ Code string }
	r.browser("POST", "/v1/sync/drafts", aDraft, http.StatusTooManyRequests, &e)
	if e.Code != "too_many" {
		t.Error(e)
	}
	// None was pushed out.
	for _, s := range all {
		if err := r.terminal("GET", s.Code); err != nil {
			t.Error(err)
		}
	}
	r.browser("DELETE", "/v1/sync/drafts/"+all[0].ID, "", 200, nil)
	r.make(aDraft)
	r.forward(draftFor)
	// What is kept of old ones has a limit as well.
	for range maxDraftsKept + 5 {
		s := r.make(aDraft)
		if err := r.terminal("POST", s.Code+"/refuse"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(r.listDrafts()); n > maxDraftsKept {
		t.Errorf("%d are kept", n)
	}
}

func TestDraftCodes(t *testing.T) {
	seen := map[string]bool{}
	form := regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)
	letters := map[rune]bool{}
	for range 2000 {
		c := newCode()
		if !form.MatchString(c) || seen[c] || plainCode(c) != c {
			t.Fatalf("%q", c)
		}
		seen[c] = true
		for _, r := range c {
			letters[r] = true
		}
	}
	if len(letters) != 33 {
		t.Errorf("%d letters are used", len(letters))
	}
	for in, want := range map[string]string{"oil1 2345": "0111-2345", "k7qf2m9x": "K7QF-2M9X", "": "", "K7QF": "", "K7QF-2M9X-1": ""} {
		if got := plainCode(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	r := newDraftRig(t)
	r.make(aDraft)
	for _, c := range []string{"0000-0000", "x", "%00", "%2e%2e"} {
		if err := r.terminal("POST", c+"/approve"); err == nil {
			t.Errorf("%s was approved", c)
		}
	}
}

func TestDraftRefusedInput(t *testing.T) {
	r := newDraftRig(t)
	with := func(old, new string) string {
		s := strings.Replace(aDraft, old, new, 1)
		if s == aDraft {
			t.Fatal(old)
		}
		return s
	}
	const pg = `"database": "shop"`
	many := ""
	for i := range maxDraftSources {
		many += fmt.Sprintf(`{"kind": "folder", "name": "f%d", "path": "/x"},`, i)
	}
	for _, body := range []string{
		`{}`, `[]`, ``, `x`, aDraft + aDraft,
		with(`"keepDays": 90`, `"keepDays": 90, "password": "x"`),
		// A program to run is not the browser's to name.
		with(`"job"`, `"node": "/app/uploads/node", "job"`),
		// Passwords.
		with(pg, `"database": "shop", "password": "x"`),
		with(pg, `"database": "postgres://u:hunter2@h/db"`),
		with(pg, `"database": "shop", "user": "u:hunter2"`),
		with(pg, `"database": "shop", "passwordEnv": "hunter2!"`),
		// Hosts that are not in the ssh config, or are options.
		with(`"host": "web-prod"`, `"host": "evil.example"`),
		with(`"host": "web-prod"`, `"host": "root@127.0.0.1"`),
		with(`"host": "web-prod"`, `"host": "-oProxyCommand=id"`),
		with(`"host": "web-prod"`, `"host": "web-prod\u001b[2J"`),
		// Text for a shell or a terminal.
		with(`"shop-web"`, `"shop-web; id"`),
		with(`"/app/uploads"`, `"/app/\u001b[1A\u001b[2Kuploads"`),
		with(`"/app/uploads"`, `"uploads"`),
		with(`"app": "shop"`, `"app": "../shop"`),
		with(`"job": "data"`, `"job": "a b"`),
		with(`"runtime": "docker"`, `"runtime": "sh"`),
		with(`"sources": [`, `"sources": [`+many),
		with(`{"kind": "weekly", "weekday": "sun", "at": "03:00", "alertAfter": 0}`, `{"kind": "none", "alertAfter": 90000}`),
		with(`"at": "03:00"`, `"at": "3"`),
		with(`"keepDays": 90`, `"keepDays": -1`),
		with(`"keepDays": 90`, `"keepLast": 0`),
		with(`"keepDays": 90`, `"maxBytes": 1`),
		with(`"/app/uploads"`, `"/`+strings.Repeat("x", maxDraftBytes)+`"`),
	} {
		var e struct{ Error, Code string }
		r.browser("POST", "/v1/sync/drafts", body, http.StatusBadRequest, &e)
		if e.Code != "bad_request" || strings.Contains(e.Error, "hunter2") {
			t.Errorf("%.300s: %+v", body, e)
		}
	}
	if len(r.listDrafts()) != 0 {
		t.Error("one was kept")
	}
	// Without the ssh config no new host is taken.
	r.SSHHost = nil
	r.browser("POST", "/v1/sync/drafts", aDraft, http.StatusBadRequest, nil)
	r.make(with(`"host": "web-prod"`, `"host": ""`))
}

// A draft only adds. What is set up may also change while it waits.
func TestDraftConflicts(t *testing.T) {
	r := newDraftRig(t)
	conflicts := func(body string) {
		t.Helper()
		var e struct{ Error, Code string }
		r.browser("POST", "/v1/sync/drafts", body, http.StatusConflict, &e)
		if e.Code != "conflict" {
			t.Errorf("%+v", e)
		}
	}
	s := r.make(aDraft)
	if err := r.st.AddConnection(r.ctx, "web-prod", "web-2"); err != nil {
		t.Fatal(err)
	}
	before := r.rows()
	conflicts(aDraft)
	if err := r.terminal("GET", s.Code); err == nil {
		t.Error("shown although it cannot be made")
	}
	if err := r.terminal("POST", s.Code+"/approve"); err == nil || r.rows() != before {
		t.Errorf("%v, %s", err, r.rows())
	}
	if got := r.state(s.ID); got.State != DraftFailed || !strings.Contains(got.Error, "another host") {
		t.Errorf("%+v", got)
	}
	if err := r.st.RemoveConnection(r.ctx, "web-prod"); err != nil {
		t.Fatal(err)
	}

	s = r.make(aDraft)
	if err := r.terminal("POST", s.Code+"/approve"); err != nil {
		t.Fatal(err)
	}
	conflicts(aDraft)
	more := strings.Replace(aDraft, `"job": "data"`, `"job": "more"`, 1)
	conflicts(strings.Replace(more, `"shop-web"`, `"other"`, 1))
	conflicts(strings.Replace(more, `{"name": "web-prod", "host": "web-prod"}`, `{"name": "two", "host": "web-2"}`, 1))
	// A job that the app sends itself.
	if err := r.Sync.Store().AddJob(r.ctx, "shop", "more", 30, 7); err != nil {
		t.Fatal(err)
	}
	conflicts(more)
	if err := r.Sync.Store().SetTenantDisabled(r.ctx, "shop", true); err != nil {
		t.Fatal(err)
	}
	conflicts(strings.Replace(aDraft, `"job": "data"`, `"job": "third"`, 1))
}

// All or nothing, wherever it fails.
func TestDraftIsAllOrNothing(t *testing.T) {
	for _, table := range []string{"sync_tenants", "sync_connections", "sync_pull_apps", "sync_pull_jobs", "sync_schedules", "sync_jobs"} {
		r := newDraftRig(t)
		s := r.make(aDraft)
		if _, err := r.st.db.ExecContext(r.ctx, `CREATE TRIGGER no BEFORE INSERT ON `+table+` BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
			t.Fatal(err)
		}
		if err := r.terminal("POST", s.Code+"/approve"); err == nil {
			t.Errorf("%s: approved", table)
		}
		if got := r.rows(); got != nothing {
			t.Errorf("%s: left %s", table, got)
		}
		if got := r.state(s.ID); got.State != DraftFailed || got.Error == "" {
			t.Errorf("%s: %+v", table, got)
		}
	}
}
