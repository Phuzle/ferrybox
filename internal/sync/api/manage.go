package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// The kinds of notify.Change the service sends.
const (
	ChangeTenants   = "sync.tenants"
	ChangeSnapshots = "sync.snapshots"
	ChangeTasks     = "sync.tasks"
	ChangeScrub     = "sync.scrub"
)

// Limits of the management routes.
const (
	// MaxOpens caps the snapshots being opened at once: a manifest can be
	// 64 MiB of JSON. More wait.
	MaxOpens = 4
	// MaxSnapshotDownloads caps the dashboard's downloads running at once.
	MaxSnapshotDownloads = 4
	// maxKeepDays and maxKeepLast bound retention: days beyond this would
	// overflow the time arithmetic.
	maxKeepDays = 36500
	maxKeepLast = 100_000
	// pageMax and pageDefault bound the file and diff pages.
	pageMax     = 1000
	pageDefault = 200
	snapDefault = 100
)

// manager is the part of Service behind the dashboard's Sync screens: the
// management routes, and the restores and verifies they start (tasks.go).
// Its zero value answers 503 until start.
type manager struct {
	workspace string
	confirms  confirm.Tokens
	uses      uses
	retention sync.Mutex // one retention change at a time
	opens     chan struct{}
	downloads chan struct{}

	taskMu    sync.Mutex
	tasks     map[string]*task
	taskEvent time.Time // when ChangeTasks was last sent for progress
}

func (m *manager) start(workspace string) {
	m.workspace = workspace
	m.opens = make(chan struct{}, MaxOpens)
	m.downloads = make(chan struct{}, MaxSnapshotDownloads)
	m.taskMu.Lock()
	m.tasks = map[string]*task{}
	m.taskMu.Unlock()
}

func (s *Service) emit(kind string) {
	if s.Changes != nil {
		s.Changes.Changed(notify.Change{Kind: kind})
	}
}

func (s *Service) storeChanged(c store.Changed) {
	switch c {
	case store.ChangedTenants:
		s.emit(ChangeTenants)
	case store.ChangedSnapshots:
		s.emit(ChangeSnapshots)
	}
}

// Routes implements daemon.Router: what the dashboard's Sync screens use,
// on HTTP behind the dashboard session and on the socket. None of it is on
// the push API's listener. Removing a tenant or snapshot, restoring, and
// a retention change that drops snapshots answer 409 with a one-use confirm
// token first, on the socket too.
//
//	GET    /v1/sync/tenants                    every tenant, with its health
//	POST   /v1/sync/tenants                    {"name"}; the answer has the token, once
//	GET    /v1/sync/tenants/{tenant}           one, with its jobs
//	DELETE /v1/sync/tenants/{tenant}           ?confirm=: it and all its data
//	POST   /v1/sync/tenants/{tenant}/token     a new token, in this answer only
//	POST   /v1/sync/tenants/{tenant}/enable    also /disable
//	GET    /v1/sync/jobs                       every job; ?tenant=
//	PUT    …/jobs/{job}/retention              {"keepDays", "keepLast"}, ?confirm=; a pulled job may have no backup yet
//	GET    …/jobs/{job}/snapshots              ?limit=&after=<tag>, newest first
//	GET    …/snapshots/{tag}                   one; "latest" works for GETs
//	DELETE …/snapshots/{tag}                   ?confirm=
//	GET    …/snapshots/{tag}/files             ?path=&offset=&limit=: one folder
//	GET    …/snapshots/{tag}/diff              ?from=<tag>&offset=&limit=
//	GET    …/snapshots/{tag}/download          ?path=: a file, or a folder as a tar
//	POST   …/snapshots/{tag}/verify            202 with a Task
//	POST   …/snapshots/{tag}/restore           {"to", "path"}, ?confirm=: 202 with a Task
//	GET    /v1/sync/tasks, /v1/sync/tasks/{id} restores and verifies
//	GET    /v1/sync/scrub                      ScrubStatus
//	POST   /v1/sync/scrub                      start a scrub now; 202 with ScrubStatus
func (s *Service) Routes() []api.Route {
	const (
		tenant = "/v1/sync/tenants/{tenant}"
		job    = tenant + "/jobs/{job}"
		snaps  = job + "/snapshots"
		snap   = snaps + "/{tag}"
	)
	plain := func(pattern string, h http.HandlerFunc) api.Route { return api.Route{Pattern: pattern, Handler: h} }
	route := func(pattern string, h func(*call) error) api.Route {
		return plain(pattern, func(w http.ResponseWriter, r *http.Request) {
			st := s.Store()
			if st == nil {
				s.fail(w, errNotRunning)
				return
			}
			if err := h(&call{w: w, r: r, st: st}); err != nil {
				s.fail(w, err)
			}
		})
	}
	return []api.Route{
		route("GET /v1/sync/tenants", s.serveTenants),
		route("POST /v1/sync/tenants", s.serveAddTenant),
		route("GET "+tenant, s.serveTenant),
		route("DELETE "+tenant, s.serveRemoveTenant),
		route("POST "+tenant+"/token", s.serveNewToken),
		route("POST "+tenant+"/enable", func(c *call) error { return s.serveSwitch(c, false) }),
		route("POST "+tenant+"/disable", func(c *call) error { return s.serveSwitch(c, true) }),
		route("GET /v1/sync/jobs", s.serveJobs),
		route("PUT "+job+"/retention", s.serveRetention),
		route("GET "+snaps, s.serveSnapshots),
		route("GET "+snap, s.serveSnapshot),
		route("DELETE "+snap, s.serveRemoveSnapshot),
		route("GET "+snap+"/files", s.serveFiles),
		route("GET "+snap+"/diff", s.serveDiff),
		route("GET "+snap+"/download", s.serveDownload),
		route("POST "+snap+"/verify", s.serveVerify),
		route("POST "+snap+"/restore", s.serveRestore),
		route("GET /v1/sync/tasks", s.serveTasks),
		route("GET /v1/sync/tasks/{id}", s.serveTask),
		plain("GET /v1/sync/scrub", s.handleScrubStatus),
		plain("POST /v1/sync/scrub", s.handleScrubNow),
	}
}

// call is one request to a management route.
type call struct {
	w  http.ResponseWriter
	r  *http.Request
	st *store.Store
}

func (c *call) ctx() context.Context { return c.r.Context() }

func (c *call) json(status int, v any) error {
	api.WriteJSON(c.w, status, v)
	return nil
}

// decode reads a small JSON body into v.
func (c *call) decode(v any) error {
	dec := json.NewDecoder(io.LimitReader(c.r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest("the body is not the JSON this route takes")
	}
	return nil
}

// number reads an integer query parameter from min to max.
func (c *call) number(name string, def, min, max int) (int, error) {
	v := c.r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		return 0, badRequest("%s is a number from %d to %d", name, min, max)
	}
	return n, nil
}

// page reads offset and limit.
func (c *call) page() (offset, limit int, err error) {
	if offset, err = c.number("offset", 0, 0, 1<<30); err != nil {
		return 0, 0, err
	}
	limit, err = c.number("limit", pageDefault, 1, pageMax)
	return offset, limit, err
}

func cut[T any](list []T, offset, limit int) []T {
	offset = min(offset, len(list))
	return append([]T{}, list[offset:min(offset+limit, len(list))]...)
}

// apiErr is the body of an error answer: api.Error with a code.
type apiErr struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// refusal is an error with its HTTP status and code.
type refusal struct {
	status int
	apiErr
}

func (e *refusal) Error() string { return e.apiErr.Error }

func refuse(status int, code, format string, a ...any) error {
	return &refusal{status, apiErr{fmt.Sprintf(format, a...), code}}
}

func badRequest(format string, a ...any) error {
	return refuse(http.StatusBadRequest, "bad_request", format, a...)
}

var errNotRunning = refuse(http.StatusServiceUnavailable, "unavailable", "sync is not running")

// fail answers with err.
func (s *Service) fail(w http.ResponseWriter, err error) {
	var ref *refusal
	out := func(status int, code string) { api.WriteJSON(w, status, apiErr{err.Error(), code}) }
	switch e, ok := store.AsError(err); {
	case errors.As(err, &ref):
		if ref.status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "5")
		}
		api.WriteJSON(w, ref.status, ref.apiErr)
	case ok:
		api.WriteJSON(w, e.Status, apiErr{e.Message, strings.ToLower(e.Code)})
	case errors.Is(err, store.ErrTenantUnknown):
		out(http.StatusNotFound, "tenant_unknown")
	case errors.Is(err, store.ErrTenantExists):
		out(http.StatusConflict, "tenant_exists")
	case errors.Is(err, confirm.ErrStale):
		out(http.StatusConflict, "confirm_stale")
	case errors.Is(err, restore.ErrNoEntry):
		out(http.StatusNotFound, "path_unknown")
	case errors.Is(err, restore.ErrNotFolder), errors.Is(err, restore.ErrNotFile):
		out(http.StatusBadRequest, "bad_request")
	case errors.Is(err, context.Canceled):
		out(http.StatusServiceUnavailable, "unavailable") // the browser went away
	default:
		s.mu.Lock()
		log := s.log
		s.mu.Unlock()
		if log != nil {
			log.Error("sync: management API", "err", err)
		}
		out(http.StatusInternalServerError, "internal")
	}
}

// ConfirmNeeded is the start of the 409 body of a change that was not
// confirmed yet.
type ConfirmNeeded struct {
	Error   string    `json:"error"`
	Code    string    `json:"code"`
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
}

// confirmed reports whether the request carries a good token for target.
// Without a token it answers 409 with what body makes of a new one.
func (s *Service) confirmed(c *call, target, what string, body func(ConfirmNeeded) any) (bool, error) {
	now := time.Now()
	ok, err := s.confirms.Take(now, c.r.URL.Query().Get("confirm"), target)
	if ok || err != nil {
		return ok, err
	}
	token, expires := s.confirms.Issue(now, target)
	return false, c.json(http.StatusConflict, body(ConfirmNeeded{
		Error: what + " Send the request again with ?confirm=<token>.", Code: "confirm_needed",
		Confirm: token, Expires: expires}))
}

// Health of a tenant or job.
const (
	HealthOK      = "ok"
	HealthEmpty   = "empty"   // no snapshot yet
	HealthDamaged = "damaged" // a snapshot cannot be fully restored
	HealthLate    = "late"    // no good backup for too long (Service.Late)
)

func health(snapshots, damaged int, late bool) string {
	switch {
	case damaged > 0:
		return HealthDamaged
	case late:
		return HealthLate
	case snapshots == 0:
		return HealthEmpty
	}
	return HealthOK
}

// TenantView is a tenant as the dashboard lists it.
type TenantView struct {
	store.Tenant
	// LastBackup is when its newest snapshot was committed.
	LastBackup       string `json:"lastBackup,omitempty"`
	Health           string `json:"health"`
	DamagedSnapshots int    `json:"damagedSnapshots"`
}

// JobView is a job as the dashboard lists it.
type JobView struct {
	store.JobInfo
	Health           string `json:"health"`
	DamagedSnapshots int    `json:"damagedSnapshots"`
}

// SnapshotView is a snapshot as the dashboard lists it.
type SnapshotView struct {
	store.SnapshotRow
	Damaged bool `json:"damaged"`
}

// PushInfo is what a client needs next to its token.
type PushInfo struct {
	// URL is the push API's address for a client on this machine.
	URL         string             `json:"url"`
	ReceiptKeys []store.ReceiptKey `json:"receiptKeys"`
}

// LocalPushHost turns the address the push API listens on into one a
// client on this machine can use: a wildcard host becomes 127.0.0.1 (or
// [::1]).
func LocalPushHost(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}

func (s *Service) push(c *call) (PushInfo, error) {
	keys, err := c.st.ReceiptKeys(c.ctx())
	if keys == nil {
		keys = []store.ReceiptKey{}
	}
	return PushInfo{URL: "http://" + LocalPushHost(s.ListenAddr()), ReceiptKeys: keys}, err
}

// damage is the damaged snapshots, as "tenant/job" -> tags.
func damage(c *call) (map[string]map[string]bool, error) {
	list, err := c.st.DamagedSnapshots(c.ctx())
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]bool{}
	for _, d := range list {
		k := d.Tenant + "/" + d.Job
		if out[k] == nil {
			out[k] = map[string]bool{}
		}
		out[k][d.Tag] = true
	}
	return out, nil
}

// jobs lists tenant's jobs, or every one when tenant is "".
func (s *Service) jobs(c *call, tenant string) ([]JobView, error) {
	list, err := c.st.Jobs(c.ctx(), tenant)
	if err != nil {
		return nil, err
	}
	bad, err := damage(c)
	if err != nil {
		return nil, err
	}
	late, err := s.late(c.ctx())
	if err != nil {
		return nil, err
	}
	out := make([]JobView, len(list))
	for i, j := range list {
		k := j.Tenant + "/" + j.Name
		n := len(bad[k])
		out[i] = JobView{JobInfo: j, Health: health(j.Snapshots, n, late[k]), DamagedSnapshots: n}
	}
	return out, nil
}

// late is the late jobs, as "tenant/job".
func (s *Service) late(ctx context.Context) (map[string]bool, error) {
	if s.Late == nil {
		return nil, nil
	}
	return s.Late(ctx)
}

// tenantView is t for the dashboard. late may name jobs that jobs lacks:
// ones with no backup yet.
func tenantView(t store.Tenant, jobs []JobView, late map[string]bool) TenantView {
	v := TenantView{Tenant: t}
	var last time.Time
	for _, j := range jobs {
		if j.Tenant != t.Name {
			continue
		}
		v.DamagedSnapshots += j.DamagedSnapshots
		// Compared as times: the text drops trailing zeros.
		if at, err := time.Parse(time.RFC3339Nano, j.NewestAt); err == nil && at.After(last) {
			last, v.LastBackup = at, j.NewestAt
		}
	}
	isLate := false
	for k := range late {
		isLate = isLate || strings.HasPrefix(k, t.Name+"/")
	}
	v.Health = health(int(t.Snapshots), v.DamagedSnapshots, isLate)
	return v
}

// tenant is the tenant the path names, with its jobs.
func (s *Service) tenant(c *call) (TenantView, []JobView, error) {
	t, err := c.st.Tenant(c.ctx(), c.r.PathValue("tenant"))
	if err != nil {
		return TenantView{}, nil, err
	}
	js, err := s.jobs(c, t.Name)
	if err != nil {
		return TenantView{}, nil, err
	}
	late, err := s.late(c.ctx())
	return tenantView(t, js, late), js, err
}

func (s *Service) serveTenants(c *call) error {
	list, err := c.st.Tenants(c.ctx())
	if err != nil {
		return err
	}
	js, err := s.jobs(c, "")
	if err != nil {
		return err
	}
	late, err := s.late(c.ctx())
	if err != nil {
		return err
	}
	push, err := s.push(c)
	if err != nil {
		return err
	}
	out := struct {
		Tenants []TenantView `json:"tenants"`
		Push    PushInfo     `json:"push"`
	}{make([]TenantView, len(list)), push}
	for i, t := range list {
		out.Tenants[i] = tenantView(t, js, late)
	}
	return c.json(http.StatusOK, out)
}

func (s *Service) serveTenant(c *call) error {
	t, js, err := s.tenant(c)
	if err != nil {
		return err
	}
	push, err := s.push(c)
	if err != nil {
		return err
	}
	return c.json(http.StatusOK, struct {
		Tenant TenantView `json:"tenant"`
		Jobs   []JobView  `json:"jobs"`
		Push   PushInfo   `json:"push"`
	}{t, js, push})
}

// TokenResponse answers a new tenant and a new token: the only answers
// that carry one. The store keeps its hash.
type TokenResponse struct {
	Tenant TenantView `json:"tenant"`
	Token  string     `json:"token"`
	Push   PushInfo   `json:"push"`
}

func (s *Service) serveAddTenant(c *call) error {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.decode(&req); err != nil {
		return err
	}
	if !protocol.ValidName(req.Name) {
		return refuse(http.StatusBadRequest, "name_invalid",
			"%q is not a valid name: 1 to 63 of a-z, 0-9 and -, starting with a letter or digit", req.Name)
	}
	token, err := c.st.AddTenant(c.ctx(), req.Name)
	if err != nil {
		return err
	}
	s.recordChange(req.Name, "App added", "")
	c.r.SetPathValue("tenant", req.Name)
	return s.token(c, http.StatusCreated, token)
}

func (s *Service) serveNewToken(c *call) error {
	token, err := c.st.ResetToken(c.ctx(), c.r.PathValue("tenant"))
	if err != nil {
		return err
	}
	s.recordChange(c.r.PathValue("tenant"), "New token", "The old one no longer works")
	return s.token(c, http.StatusOK, token)
}

func (s *Service) token(c *call, status int, token string) error {
	t, _, err := s.tenant(c)
	if err != nil {
		return err
	}
	push, err := s.push(c)
	if err != nil {
		return err
	}
	return c.json(status, TokenResponse{Tenant: t, Token: token, Push: push})
}

func (s *Service) serveSwitch(c *call, disabled bool) error {
	if err := c.st.SetTenantDisabled(c.ctx(), c.r.PathValue("tenant"), disabled); err != nil {
		return err
	}
	if disabled {
		s.recordChange(c.r.PathValue("tenant"), "App disabled", "")
	} else {
		s.recordChange(c.r.PathValue("tenant"), "App enabled", "")
	}
	t, _, err := s.tenant(c)
	if err != nil {
		return err
	}
	return c.json(http.StatusOK, map[string]any{"tenant": t})
}

func (s *Service) serveRemoveTenant(c *call) error {
	t, _, err := s.tenant(c)
	if err != nil {
		return err
	}
	target := use{tenant: t.Name}
	if err := s.uses.free(target); err != nil {
		return err
	}
	ok, err := s.confirmed(c, fmt.Sprintf("tenant %q %q", t.Name, t.Created),
		fmt.Sprintf("This deletes %s with its token, %d jobs and %d snapshots.", t.Name, t.Jobs, t.Snapshots),
		func(n ConfirmNeeded) any {
			return struct {
				ConfirmNeeded
				Tenant TenantView `json:"tenant"`
			}{n, t}
		})
	if err != nil || !ok {
		return err
	}
	release, err := s.uses.remove(target)
	if err != nil {
		return err
	}
	defer release()
	// Once begun, a browser that goes away does not stop it half way.
	if err := c.st.RemoveTenant(context.WithoutCancel(c.ctx()), t.Name, t.Created); err != nil {
		return err
	}
	s.recordChange(t.Name, "App removed", "With its backups")
	return c.json(http.StatusOK, struct{}{})
}

func (s *Service) serveJobs(c *call) error {
	tenant := c.r.URL.Query().Get("tenant")
	if tenant != "" {
		if _, err := c.st.Tenant(c.ctx(), tenant); err != nil {
			return err
		}
	}
	js, err := s.jobs(c, tenant)
	if err != nil {
		return err
	}
	return c.json(http.StatusOK, map[string]any{"jobs": js})
}

// job is the job the path names.
func (s *Service) job(c *call) (JobView, error) {
	_, js, err := s.tenant(c)
	if err != nil {
		return JobView{}, err
	}
	for _, j := range js {
		if j.Name == c.r.PathValue("job") {
			return j, nil
		}
	}
	return JobView{}, refuse(http.StatusNotFound, "job_unknown", "%s has no job %q", c.r.PathValue("tenant"), c.r.PathValue("job"))
}

func (s *Service) serveRetention(c *call) error {
	var req struct {
		KeepDays *int `json:"keepDays"`
		KeepLast *int `json:"keepLast"`
	}
	if err := c.decode(&req); err != nil {
		return err
	}
	if req.KeepDays == nil && req.KeepLast == nil {
		return badRequest("send keepDays, keepLast or both")
	}
	// What a change drops depends on the values it replaces.
	s.retention.Lock()
	defer s.retention.Unlock()
	j, err := s.job(c)
	fresh := false // it has no backup yet, and so no row
	if e := (*refusal)(nil); errors.As(err, &e) && e.Code == "job_unknown" && s.Pulled != nil {
		tenant, job := c.r.PathValue("tenant"), c.r.PathValue("job")
		var perr error
		if fresh, perr = s.Pulled(c.ctx(), tenant, job); perr != nil {
			return perr
		}
		if fresh {
			j = JobView{JobInfo: store.JobInfo{Tenant: tenant, Name: job, KeepDays: store.DefaultKeepDays, KeepLast: store.DefaultKeepLast}}
			err = nil
		}
	}
	if err != nil {
		return err
	}
	old := j
	if req.KeepDays != nil {
		j.KeepDays = *req.KeepDays
	}
	if req.KeepLast != nil {
		j.KeepLast = *req.KeepLast
	}
	if j.KeepDays < 0 || j.KeepDays > maxKeepDays || j.KeepLast < 1 || j.KeepLast > maxKeepLast {
		return badRequest("keepDays is 0 to %d and keepLast 1 to %d", maxKeepDays, maxKeepLast)
	}
	if fresh {
		if err := c.st.AddJob(c.ctx(), j.Tenant, j.Name, j.KeepDays, j.KeepLast); err != nil {
			return err
		}
		s.recordKept(old, j)
		if j, err = s.job(c); err != nil {
			return err
		}
		return c.json(http.StatusOK, map[string]any{"job": j})
	}
	drops, err := c.st.RetentionDrops(c.ctx(), j.Tenant, j.Name, j.KeepDays, j.KeepLast)
	if err != nil {
		return err
	}
	if drops.Count > 0 {
		ok, err := s.confirmed(c, fmt.Sprintf("retention %q %q %q %d %d", j.Tenant, j.Name, j.Created, j.KeepDays, j.KeepLast),
			fmt.Sprintf("This deletes %d snapshots of %s/%s at the next daily clean-up.", drops.Count, j.Tenant, j.Name),
			func(n ConfirmNeeded) any {
				return struct {
					ConfirmNeeded
					Job      JobView     `json:"job"` // as it is now
					KeepDays int         `json:"keepDays"`
					KeepLast int         `json:"keepLast"`
					Removes  store.Drops `json:"removes"`
				}{n, old, j.KeepDays, j.KeepLast, drops}
			})
		if err != nil || !ok {
			return err
		}
	}
	if err := c.st.SetRetention(c.ctx(), j.Tenant, j.Name, j.KeepDays, j.KeepLast); err != nil {
		return err
	}
	s.recordKept(old, j)
	return c.json(http.StatusOK, map[string]any{"job": j})
}

func (s *Service) recordKept(old, j JobView) {
	if j.KeepDays != old.KeepDays || j.KeepLast != old.KeepLast {
		s.recordChange(j.Tenant+"/"+j.Name, "Now kept for "+keeps(j.KeepDays, j.KeepLast), "It was "+keeps(old.KeepDays, old.KeepLast))
	}
}

func (s *Service) serveSnapshots(c *call) error {
	limit, err := c.number("limit", snapDefault, 1, store.ListMaxResults)
	if err != nil {
		return err
	}
	tenant, job := c.r.PathValue("tenant"), c.r.PathValue("job")
	if _, err := c.st.Tenant(c.ctx(), tenant); err != nil {
		return err
	}
	rows, next, err := c.st.SnapshotPage(c.ctx(), tenant, job, limit, c.r.URL.Query().Get("after"))
	if err != nil {
		return err
	}
	bad, err := damage(c)
	if err != nil {
		return err
	}
	out := struct {
		Snapshots []SnapshotView `json:"snapshots"`
		Next      string         `json:"next,omitempty"`
	}{make([]SnapshotView, len(rows)), next}
	for i, r := range rows {
		out.Snapshots[i] = SnapshotView{r, bad[tenant+"/"+job][r.Tag]}
	}
	return c.json(http.StatusOK, out)
}

// snapRef is the snapshot a request is about.
type snapRef struct {
	tenant, job string
	SnapshotView
}

func (r snapRef) String() string { return r.tenant + "/" + r.job + "@" + r.Tag }

// row finds the snapshot the path names, without reading its manifest (it
// may be damaged). Only a GET may say "latest": a change is for a
// snapshot the user saw.
func (s *Service) row(c *call) (snapRef, error) {
	tag := c.r.PathValue("tag")
	if tag == "latest" && c.r.Method != http.MethodGet && c.r.Method != http.MethodHead {
		return snapRef{}, badRequest("name the snapshot by its tag, not latest")
	}
	return findSnapshot(c, tag)
}

func findSnapshot(c *call, tag string) (snapRef, error) {
	ref := snapRef{tenant: c.r.PathValue("tenant"), job: c.r.PathValue("job")}
	var err error
	if ref.SnapshotRow, err = c.st.FindSnapshot(c.ctx(), ref.tenant, ref.job, tag); err != nil {
		return ref, err
	}
	bad, err := damage(c)
	ref.Damaged = bad[ref.tenant+"/"+ref.job][ref.Tag]
	return ref, err
}

// neighbours says whether ref is its job's newest snapshot, and which tag
// came before it ("" for the oldest).
func neighbours(c *call, ref snapRef) (newest bool, previous string, err error) {
	latest, err := c.st.FindSnapshot(c.ctx(), ref.tenant, ref.job, "latest")
	if err != nil {
		return false, "", err
	}
	before, _, err := c.st.SnapshotPage(c.ctx(), ref.tenant, ref.job, 1, ref.Tag)
	if err != nil {
		return false, "", err
	}
	if len(before) > 0 {
		previous = before[0].Tag
	}
	return latest.Tag == ref.Tag, previous, nil
}

// source reads the store, counting the content read and remembering an
// error that is the machine's (a busy database, a locked keychain), not
// the snapshot's.
type source struct {
	restore.Source
	read    func(n int) // may be nil
	machine error
}

func (s *source) Snapshot(ctx context.Context, tenant, job, tag string) ([]byte, error) {
	b, err := s.Source.Snapshot(ctx, tenant, job, tag)
	if err != nil {
		s.machine = err
	}
	return b, err
}

func (s *source) Blob(ctx context.Context, tenant, digest string) ([]byte, error) {
	b, err := s.Source.Blob(ctx, tenant, digest)
	if err != nil && !blobGone(err) {
		s.machine = err
	}
	if err == nil && s.read != nil {
		s.read(len(b))
	}
	return b, err
}

// blobGone says err is about the blob: damaged, or no longer stored.
func blobGone(err error) bool {
	e, ok := store.AsError(err)
	return errors.Is(err, store.ErrBlobDamaged) || (ok && e.Code == "BLOB_UNKNOWN")
}

// open opens and verifies ref's snapshot (restore.Open) with this store's
// own receipt keys.
func (s *Service) open(c *call, ref snapRef) (*restore.Snapshot, *source, error) {
	select {
	case s.opens <- struct{}{}:
		defer func() { <-s.opens }()
	case <-c.ctx().Done():
		return nil, nil, c.ctx().Err()
	}
	keys, err := restore.LocalKeys(c.ctx(), c.st)
	if err != nil {
		return nil, nil, err
	}
	src := &source{Source: restore.Local(c.st)}
	snap, err := restore.Open(c.ctx(), src, restore.Ref{Tenant: ref.tenant, Job: ref.job, Tag: ref.Tag}, keys)
	switch {
	case err == nil:
		return snap, src, nil
	case src.machine != nil:
		return nil, nil, src.machine
	}
	return nil, nil, refuse(http.StatusUnprocessableEntity, "snapshot_damaged", "%v", err)
}

// find is row, then open.
func (s *Service) find(c *call) (snapRef, *restore.Snapshot, *source, error) {
	ref, err := s.row(c)
	if err != nil {
		return ref, nil, nil, err
	}
	snap, src, err := s.open(c, ref)
	return ref, snap, src, err
}

// SnapshotDetail is one snapshot with what its manifest says about it.
type SnapshotDetail struct {
	SnapshotView
	Tenant   string            `json:"tenant"`
	Job      string            `json:"job"`
	Newest   bool              `json:"newest"`
	Previous string            `json:"previous,omitempty"`
	Created  string            `json:"created"`
	Client   protocol.Client   `json:"client"`
	Labels   map[string]string `json:"labels"`
	Sources  []protocol.Source `json:"sources"`
	Dirs     int               `json:"dirs"`
	Symlinks int               `json:"symlinks"`
}

func (s *Service) serveSnapshot(c *call) error {
	ref, snap, _, err := s.find(c)
	if err != nil {
		return err
	}
	m := snap.Manifest
	out := SnapshotDetail{SnapshotView: ref.SnapshotView, Tenant: ref.tenant, Job: ref.job,
		Created: m.Created, Client: m.Client, Labels: m.Labels, Sources: m.Sources}
	if out.Labels == nil {
		out.Labels = map[string]string{}
	}
	_, out.Dirs, out.Symlinks, _ = count(snap)
	if out.Newest, out.Previous, err = neighbours(c, ref); err != nil {
		return err
	}
	return c.json(http.StatusOK, out)
}

// count is what a snapshot (or a Sub of one) holds.
func count(snap *restore.Snapshot) (files, dirs, symlinks int, bytes int64) {
	for _, e := range snap.Manifest.Entries {
		switch e.Type {
		case "file":
			files++
			bytes += *e.Size
		case "dir":
			dirs++
		case "symlink":
			symlinks++
		}
	}
	return files, dirs, symlinks, bytes
}

func (s *Service) serveRemoveSnapshot(c *call) error {
	ref, err := s.row(c)
	if err != nil {
		return err
	}
	target := use{tenant: ref.tenant, job: ref.job, tag: ref.Tag}
	if err := s.uses.free(target); err != nil {
		return err
	}
	newest, previous, err := neighbours(c, ref)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("This deletes the snapshot %s.", ref)
	if newest && previous == "" {
		what = fmt.Sprintf("This deletes the snapshot %s, the only one of its job.", ref)
	}
	ok, err := s.confirmed(c, fmt.Sprintf("snapshot %q %q %q %q", ref.tenant, ref.job, ref.Tag, ref.Manifest), what,
		func(n ConfirmNeeded) any {
			return struct {
				ConfirmNeeded
				Snapshot SnapshotView `json:"snapshot"`
				Newest   bool         `json:"newest"`
				Only     bool         `json:"only"`
			}{n, ref.SnapshotView, newest, newest && previous == ""}
		})
	if err != nil || !ok {
		return err
	}
	release, err := s.uses.remove(target)
	if err != nil {
		return err
	}
	defer release()
	if err := c.st.RemoveSnapshot(c.ctx(), ref.tenant, ref.job, ref.Tag, ref.Manifest); err != nil {
		return err
	}
	s.recordChange(ref.tenant+"/"+ref.job, "Backup removed", ref.Tag)
	return c.json(http.StatusOK, struct{}{})
}

func (s *Service) serveFiles(c *call) error {
	offset, limit, err := c.page()
	if err != nil {
		return err
	}
	_, snap, _, err := s.find(c)
	if err != nil {
		return err
	}
	path := c.r.URL.Query().Get("path")
	items, err := snap.List(path)
	if err != nil {
		return err
	}
	return c.json(http.StatusOK, struct {
		Path    string         `json:"path"`
		Total   int            `json:"total"`
		Offset  int            `json:"offset"`
		Entries []restore.Item `json:"entries"`
	}{path, len(items), offset, cut(items, offset, limit)})
}

func (s *Service) serveDiff(c *call) error {
	offset, limit, err := c.page()
	if err != nil {
		return err
	}
	to, err := s.row(c)
	if err != nil {
		return err
	}
	tag := c.r.URL.Query().Get("from")
	if tag == "" {
		if _, tag, err = neighbours(c, to); err != nil {
			return err
		}
		if tag == "" {
			return refuse(http.StatusNotFound, "snapshot_unknown", "%s is the oldest snapshot of its job: there is none before it", to)
		}
	}
	from, err := findSnapshot(c, tag)
	if err != nil {
		return err
	}
	a, _, err := s.open(c, from)
	if err != nil {
		return err
	}
	b, _, err := s.open(c, to)
	if err != nil {
		return err
	}
	out := struct {
		From    string           `json:"from"`
		To      string           `json:"to"`
		Total   int              `json:"total"`
		Added   int              `json:"added"`
		Removed int              `json:"removed"`
		Changed int              `json:"changed"`
		Offset  int              `json:"offset"`
		Changes []restore.Change `json:"changes"`
	}{From: from.Tag, To: to.Tag, Offset: offset}
	changes := restore.Diff(a.Manifest, b.Manifest)
	for _, ch := range changes {
		switch ch.Op {
		case "+":
			out.Added++
		case "-":
			out.Removed++
		default:
			out.Changed++
		}
	}
	out.Total, out.Changes = len(changes), cut(changes, offset, limit)
	return c.json(http.StatusOK, out)
}
