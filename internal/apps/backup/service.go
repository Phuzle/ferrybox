package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// Service is part 9 in the daemon: an app's data services, their Sync jobs,
// and restores with a button. It starts after apps.Daemon and Sync.
type Service struct {
	// Apps gives the apps record (apps.Daemon.Store).
	Apps func() *apps.Store
	Pull *pull.Puller
	// SyncStore gives Sync's store (syncapi.Service.Store).
	SyncStore func() *store.Store
	// Link gives the login on an app host (the engine's, part 4); nil until
	// it is wired, and then only databases on this machine can be restored.
	Link func(host string) (apps.HostLink, error)
	// Snapshots opens a dump of a data service in a snapshot; nil is
	// Sync's snapshots of the service's link (tests give their own).
	Snapshots func(ctx context.Context, d Data, tag string) (Opener, error)

	m   *Manager
	dir string
	// empty: whether a snapshot's dump has no tables, by its sync app, job
	// and tag (a snapshot never changes).
	empty sync.Map
}

// Name is the service's name in the daemon's log.
func (s *Service) Name() string { return "apps-backup" }

// Start opens the restores and marks those ferrybox stopped in.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.dir = filepath.Join(h.Workspace().Dir, "tmp", "apps-backup")
	// Dumps of a fill cut off by a stop (real people's data) go.
	if old, _ := filepath.Glob(filepath.Join(s.dir, "fill-*.dump")); len(old) > 0 {
		for _, f := range old {
			_ = os.Remove(f)
		}
	}
	s.m = &Manager{DB: h.DB().DB, Engine: &Engine{Run: Local{}}, Log: h.Logger(), Hosts: s.runner, Owner: s.owner, Gone: s.gone}
	if err := s.m.Start(ctx); err != nil {
		return nil, err
	}
	return func(context.Context) error { s.m.Stop(); return nil }, nil
}

// runner gives the Runner of an app host.
func (s *Service) runner(host string) Runner {
	if s.Link == nil {
		return failRunner{errors.New("ferrybox cannot reach app hosts yet")}
	}
	l, err := s.Link(host)
	if err != nil {
		return failRunner{err}
	}
	return FromHost(l)
}

// gone says whether t's environment or host was forgotten (only a sure
// "not found" counts).
func (s *Service) gone(ctx context.Context, t Target) bool {
	if s.Apps == nil || s.Apps() == nil {
		return false
	}
	st := s.Apps()
	if t.App != "" {
		if _, err := st.Environment(ctx, t.App, t.Environment); errors.Is(err, apps.ErrNotFound) {
			return true
		}
	}
	if t.Host != "" {
		if _, err := st.Host(ctx, t.Host); errors.Is(err, apps.ErrNotFound) {
			return true
		}
	}
	return false
}

// owner is this ferrybox's id, as the engine writes it to its hosts.
func (s *Service) owner() string {
	if s.Apps == nil || s.Apps() == nil {
		return ""
	}
	o, err := s.Apps().Owner(context.Background(), "")
	if err != nil {
		return ""
	}
	return o.ID
}

type failRunner struct{ err error }

func (f failRunner) Run(context.Context, []string, io.Reader, io.Writer) error { return f.err }

// Routes are the restore routes and the databases routes.
func (s *Service) Routes() []api.Route {
	rt := &Routes{M: s.m, R: s, TempDir: s.dir}
	var out []api.Route
	for i, h := range rt.handlers() {
		out = append(out, api.Route{Pattern: Patterns[i], Handler: h})
	}
	return append(out,
		api.Route{Pattern: DatabasesPattern, Handler: http.HandlerFunc(s.databases)},
		api.Route{Pattern: LinkPattern, Handler: http.HandlerFunc(s.link)},
	)
}

// The databases routes.
const (
	DatabasesPattern = "GET " + prefix + "/databases"
	LinkPattern      = "POST " + prefix + "/databases/{service}/link"
)

// Database is a data service and its backups in Sync (apps-api section 10).
type Database struct {
	Service   string     `json:"service"`
	Engine    string     `json:"engine"`
	Database  string     `json:"database,omitempty"`
	SyncApp   string     `json:"sync_app,omitempty"`
	Job       string     `json:"job,omitempty"`
	Schedule  string     `json:"schedule,omitempty"`
	State     string     `json:"state"` // ok, late, failed, off
	Why       string     `json:"why,omitempty"`
	Last      string     `json:"last,omitempty"`
	Size      int64      `json:"size,omitempty"`
	Snapshots []Snapshot `json:"snapshots"`
}

// Snapshot is one backup of a data service.
type Snapshot struct {
	Tag  string `json:"tag"`
	Made string `json:"made"`
	Size int64  `json:"size"`
}

// Engines by the name of an image (its last path part, before the tag).
var engines = map[string]string{"postgres": Postgres, "postgis": Postgres, "mysql": MySQL, "mariadb": MySQL, "mongo": MongoDB, "redis": Redis, "valkey": Redis}

// EngineOf says which kind of database an image runs; "" for none known.
func EngineOf(ref string) string {
	name := ref
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name, _, _ = strings.Cut(name, "@")
	name, _, _ = strings.Cut(name, ":")
	return engines[name]
}

func notFound(err error) error {
	if errors.Is(err, apps.ErrNotFound) {
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return err
}

// Data finds a data service of an environment, as the current version runs
// it, with the database it uses (as kept with its link, else asked of the
// container).
func (s *Service) Data(ctx context.Context, app, env, service string) (Data, error) {
	d, err := s.dataService(ctx, app, env, service)
	if err != nil {
		return d, err
	}
	picked := ""
	if l, err := LinkOf(ctx, s.m.DB, d.Env, d.Service); err == nil {
		picked = l.Database
	}
	d.Target.Database, err = s.engine(d.Target).FindDatabase(ctx, d.Target, picked)
	return d, err
}

func (s *Service) dataService(ctx context.Context, app, env, service string) (Data, error) {
	all, err := s.DataServices(ctx, app, env)
	if err != nil {
		return Data{}, err
	}
	for _, d := range all {
		if d.Service == service {
			return d, nil
		}
	}
	return Data{}, fmt.Errorf("%w: %s has no data service %q", ErrNotFound, env, service)
}

// engine is the Engine on t's host.
func (s *Service) engine(t Target) *Engine { return s.m.engine(t) }

// DataServices gives an environment's data services that run a database
// this part knows. Their Target has no database yet (Data finds it).
func (s *Service) DataServices(ctx context.Context, app, env string) ([]Data, error) {
	st := s.Apps()
	e, err := st.Environment(ctx, app, env)
	if err != nil {
		return nil, notFound(err)
	}
	if e.Current == 0 || len(e.Hosts) != 1 {
		return nil, nil
	}
	v, err := st.Version(ctx, e.ID, e.Current)
	if err != nil {
		return nil, notFound(err)
	}
	var out []Data
	for _, svc := range v.Services {
		if svc.Kind != apps.KindData {
			continue
		}
		kind := ""
		for _, img := range v.Images {
			if img.Service == svc.Name {
				kind = EngineOf(img.Ref)
			}
		}
		if kind == "" {
			continue
		}
		out = append(out, Data{
			Scope: fmt.Sprintf("app:%d", e.ID), Env: e.ID, Service: svc.Name,
			Target: Target{Host: e.Hosts[0].Host, Kind: kind, Container: fmt.Sprintf(apps.DataContainer, app, env, svc.Name), App: app, Environment: env},
		})
	}
	return out, nil
}

// dumpPath is where Sync keeps the dump of d in a snapshot of its job.
func dumpPath(d Data) string {
	return d.Service + "/" + dumpFileOf(d.Target)
}

func dumpFileOf(t Target) string {
	switch t.Kind {
	case MongoDB:
		return t.Database + ".archive"
	case Redis:
		return "dump.rdb"
	}
	return t.Database + ".sql"
}

// Snapshot opens the dump of d in a snapshot of its linked Sync job.
func (s *Service) Snapshot(ctx context.Context, d Data, tag string) (Opener, error) {
	if s.Snapshots != nil {
		return s.Snapshots(ctx, d, tag)
	}
	l, err := LinkOf(ctx, s.m.DB, d.Env, d.Service)
	if err != nil {
		return nil, fmt.Errorf("%w: %s has no backups in Sync yet", ErrNotFound, d.Service)
	}
	if !protocol.ValidTag(tag) {
		return nil, ErrNotFound
	}
	ref := restore.Ref{Tenant: l.Tenant, Job: l.Job, Tag: tag}
	open := func(ctx context.Context) (io.ReadCloser, error) {
		st := s.SyncStore()
		if st == nil {
			return nil, errors.New("Sync is not running")
		}
		keys, err := restore.LocalKeys(ctx, st)
		if err != nil {
			return nil, err
		}
		snap, err := restore.Open(ctx, restore.Local(st), ref, keys)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
		}
		if _, err := snap.Entry(dumpPath(d)); err != nil {
			return nil, refuse("the snapshot has no %s", dumpPath(d))
		}
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(snap.WriteFile(ctx, dumpPath(d), pw)) }()
		return pr, nil
	}
	return open, nil
}

// databases is GET E/databases.
func (s *Service) databases(w http.ResponseWriter, r *http.Request) {
	all, err := s.DataServices(r.Context(), r.PathValue("app"), r.PathValue("env"))
	if err != nil {
		fail(w, err)
		return
	}
	out := []Database{}
	for _, d := range all {
		out = append(out, s.database(r.Context(), d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"databases": out})
}

func (s *Service) database(ctx context.Context, d Data) Database {
	db := Database{Service: d.Service, Engine: d.Target.Kind, State: "off", Snapshots: []Snapshot{}}
	l, err := LinkOf(ctx, s.m.DB, d.Env, d.Service)
	if err != nil {
		db.Why = "Not backed up yet"
		return db
	}
	db.SyncApp, db.Job, db.Database, db.State = l.Tenant, l.Job, l.Database, "ok"
	if s.Pull != nil {
		if sc, err := s.Pull.Schedule(ctx, l.Tenant, l.Job); err == nil {
			db.Schedule, db.Last = timingText(sc.Timing), sc.LastGood
			switch {
			case sc.Failing:
				db.State, db.Why = "failed", "The last backup failed"
			case sc.Late:
				db.State, db.Why = "late", "No backup for longer than it should be"
			case sc.Paused:
				db.State, db.Why = "off", "The schedule is paused"
			}
		}
	}
	if st := s.SyncStore(); st != nil {
		if list, _, err := st.ListSnapshots(ctx, l.Tenant, l.Job, 20, ""); err == nil {
			for _, sn := range list {
				db.Snapshots = append(db.Snapshots, Snapshot{Tag: sn.Tag, Made: sn.Committed})
			}
			if len(list) > 0 && db.State != "failed" && s.emptyDump(ctx, d, l, list[0].Tag) {
				db.State, db.Why = "failed", "The newest backup has no tables, so there is nothing in it to restore. Look at the database before you need a backup"
			}
		}
	}
	return db
}

// emptyDump says whether the dump in a snapshot of d has no tables. Only a
// small one is read: a dump of more than a megabyte has some.
func (s *Service) emptyDump(ctx context.Context, d Data, l Link, tag string) bool {
	key := l.Tenant + "/" + l.Job + "@" + tag
	if v, ok := s.empty.Load(key); ok {
		return v.(bool)
	}
	d.Target.Database = l.Database
	open, err := s.Snapshot(ctx, d, tag)
	if err != nil {
		return false
	}
	r, err := open(ctx)
	if err != nil {
		return false
	}
	defer r.Close()
	const small = 1 << 20
	b, err := io.ReadAll(io.LimitReader(r, small+1))
	if err != nil {
		return false
	}
	empty := len(b) <= small && noTables(d.Target.Kind, b)
	s.empty.Store(key, empty)
	return empty
}

func timingText(t pull.Timing) string {
	switch {
	case t.Hours > 0:
		return fmt.Sprintf("every %d hours", t.Hours)
	case t.Weekday != "":
		return t.Weekday + " " + t.At
	case t.At != "":
		return "daily " + t.At
	}
	return t.Kind
}

// SyncName is the Sync app of an environment's backups: made of its id, so
// it never meets another environment's, nor one of an app made again.
func SyncName(env int64) string { return fmt.Sprintf("app-%d", env) }

// link is POST E/databases/{service}/link {schedule: Timing, database?}: a
// Sync job that dumps the data service with its own tool, on its schedule.
// The link is kept first, so a Sync job is never made without one; a Sync
// app or job ferrybox did not make is never taken over.
func (s *Service) link(w http.ResponseWriter, r *http.Request) {
	ctx, app, env := r.Context(), r.PathValue("app"), r.PathValue("env")
	var in struct {
		Schedule pull.Timing `json:"schedule"`
		Database string      `json:"database"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		fail(w, refuse("the body is not {\"schedule\": {...}}"))
		return
	}
	d, err := s.dataService(ctx, app, env, r.PathValue("service"))
	if err != nil {
		fail(w, err)
		return
	}
	if s.Pull == nil {
		fail(w, errors.New("Sync is not running"))
		return
	}
	tenant, job := SyncName(d.Env), d.Service
	if !protocol.ValidName(job) || !protocol.ValidSourceName(d.Service) {
		fail(w, refuse("the service name %s cannot be a Sync job's (a-z, 0-9 and - only)", d.Service))
		return
	}
	old, oerr := LinkOf(ctx, s.m.DB, d.Env, d.Service)
	picked := in.Database
	if picked == "" && oerr == nil {
		picked = old.Database
	}
	eng := s.engine(d.Target)
	if d.Target.Database, err = eng.FindDatabase(ctx, d.Target, picked); err != nil {
		fail(w, err)
		return
	}
	if d.Target.Kind != Redis {
		if l, err := eng.Look(ctx, d.Target, ""); err != nil {
			fail(w, err)
			return
		} else if len(l.Tables) == 0 {
			fail(w, refuse("the database %s has no tables, so a backup of it would be empty: pick the one the app uses", d.Target.Database))
			return
		}
	}
	ours, err := LinkedJobs(ctx, s.m.DB, d.Env)
	if err != nil {
		fail(w, err)
		return
	}
	if err := SaveLink(ctx, s.m.DB, Link{EnvironmentID: d.Env, Service: d.Service, Tenant: tenant, Job: job, Database: d.Target.Database}); err != nil {
		fail(w, err)
		return
	}
	if _, err := s.Pull.LinkJob(ctx, tenant, d.Target.Host, pull.Job{Job: job, Sources: []pull.Source{JobSource(d.Service, d.Target)}}, in.Schedule, ours); err != nil {
		if oerr != nil {
			_ = UnLink(ctx, s.m.DB, d.Env, d.Service)
		}
		fail(w, refuse("%v", err))
		return
	}
	writeJSON(w, http.StatusOK, s.database(ctx, d))
}

// Busy: restores and swaps hold a restart into a new version back.
func (s *Service) Busy() []string { return s.m.Busy() }
