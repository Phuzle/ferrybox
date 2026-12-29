package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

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
}

// Name is the service's name in the daemon's log.
func (s *Service) Name() string { return "apps-backup" }

// Start opens the restores and marks those ferrybox stopped in.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.dir = filepath.Join(h.Workspace().Dir, "tmp", "apps-backup")
	s.m = &Manager{DB: h.DB().DB, Engine: &Engine{Run: Local{}}, Log: h.Logger(), Hosts: s.runner}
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

// Data finds a data service of an environment, as the current version runs it.
func (s *Service) Data(ctx context.Context, app, env, service string) (Data, error) {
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

// DataServices gives an environment's data services that run a database
// this part knows.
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
	vars, _, err := st.Variables(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	plain := map[string]string{}
	for _, x := range vars {
		if !x.Secret {
			plain[x.Name] = x.Value
		}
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
			Target: Target{Host: e.Hosts[0].Host, Kind: kind, Container: fmt.Sprintf(apps.DataContainer, app, env, svc.Name), Database: databaseOf(kind, plain)},
		})
	}
	return out, nil
}

// databaseOf is the database's name, from the variables the official images
// read.
func databaseOf(kind string, vars map[string]string) string {
	pick := func(names ...string) string {
		for _, n := range names {
			if v := vars[n]; v != "" {
				return v
			}
		}
		return ""
	}
	switch kind {
	case Postgres:
		if db := pick("POSTGRES_DB", "POSTGRES_USER"); db != "" {
			return db
		}
		return "postgres"
	case MySQL:
		return pick("MARIADB_DATABASE", "MYSQL_DATABASE")
	case MongoDB:
		return pick("MONGO_INITDB_DATABASE")
	}
	return ""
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
	db.SyncApp, db.Job, db.State = l.Tenant, l.Job, "ok"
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
		}
	}
	return db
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

// link is POST E/databases/{service}/link {schedule: Timing}: a Sync job
// that dumps the data service with its own tool, on its schedule.
func (s *Service) link(w http.ResponseWriter, r *http.Request) {
	ctx, app, env := r.Context(), r.PathValue("app"), r.PathValue("env")
	d, err := s.Data(ctx, app, env, r.PathValue("service"))
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Schedule pull.Timing `json:"schedule"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		fail(w, refuse("the body is not {\"schedule\": {...}}"))
		return
	}
	tenant, job := app+"-"+env, d.Service
	if !protocol.ValidName(tenant) || !protocol.ValidName(job) || !protocol.ValidSourceName(d.Service) {
		fail(w, refuse("%s or %s cannot be a Sync name (a-z, 0-9 and -)", tenant, job))
		return
	}
	if s.Pull == nil {
		fail(w, errors.New("Sync is not running"))
		return
	}
	if _, err := s.Pull.LinkJob(ctx, tenant, d.Target.Host, pull.Job{Job: job, Sources: []pull.Source{JobSource(d.Service, d.Target)}}, in.Schedule); err != nil {
		fail(w, refuse("%v", err))
		return
	}
	if err := SaveLink(ctx, s.m.DB, Link{EnvironmentID: d.Env, Service: d.Service, Tenant: tenant, Job: job}); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.database(ctx, d))
}
