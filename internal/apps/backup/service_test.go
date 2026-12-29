package backup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

func TestRoutesAreReserved(t *testing.T) {
	s := &Service{}
	var patterns []string
	for _, r := range s.Routes() {
		patterns = append(patterns, r.Pattern)
	}
	if err := apps.CheckRoutes(patterns); err != nil {
		t.Fatal(err)
	}
	if len(patterns) != len(Patterns)+2 {
		t.Fatal(patterns)
	}
}

func TestEngineOf(t *testing.T) {
	for ref, want := range map[string]string{
		"postgres:17-alpine": Postgres, "docker.io/library/mariadb:11.8": MySQL, "mysql@sha256:ab": MySQL, "mongo": MongoDB,
		"ghcr.io/example/redis:8": Redis, "valkey/valkey:8": Redis, "ghcr.io/example/shop:1": "", "postgis/postgis:16-3.4": Postgres,
	} {
		if got := EngineOf(ref); got != want {
			t.Errorf("%s: %q", ref, got)
		}
	}
}

func TestDataServices(t *testing.T) {
	ctx := context.Background()
	st := appstest.Store(t)
	a, err := st.CreateApp(ctx, apps.App{Name: "shop", Source: apps.SourceRef{Kind: apps.SourceImage, Image: "ghcr.io/example/shop:1"},
		Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 8080}, {Name: "db", Kind: apps.KindData}, {Name: "cache", Kind: apps.KindData}, {Name: "queue", Kind: apps.KindData}}}, "app-1")
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.EnvironmentID(ctx, "shop", "production")
	if err != nil {
		t.Fatal(err)
	}
	reg := db.NewRegistry()
	reg.Register(MigrationDomain, Migrations()...)
	d, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), "b.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := &Service{Apps: func() *apps.Store { return st }, m: &Manager{DB: d.DB, Engine: &Engine{Run: &fakePG{dbs: map[string]int64{"shop": 3, "other": 1}, free: 10 << 30}}, Tokens: &confirm.Tokens{}}}

	// Not deployed yet: nothing to back up.
	if list, err := s.DataServices(ctx, "shop", "production"); err != nil || len(list) != 0 {
		t.Fatalf("%v %v", list, err)
	}
	v, err := st.AddVersion(ctx, env, apps.Version{Compose: "services: {}\n", Services: a.Services, From: apps.VersionFrom{Source: a.Source, Revision: "1"},
		Images: []apps.ImagePin{{Service: "web", Ref: "ghcr.io/example/shop:1"}, {Service: "db", Ref: "postgres:17"}, {Service: "cache", Ref: "redis:8-alpine"}, {Service: "queue", Ref: "rabbitmq:4"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetCurrent(ctx, env, v.Number); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveVariables(ctx, env, 0, []apps.VariableChange{{Name: "POSTGRES_PASSWORD", Value: "x", Secret: true}}); err != nil {
		t.Fatal(err)
	}
	list, err := s.DataServices(ctx, "shop", "production")
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	// The database is asked of the container (POSTGRES_DB there), not
	// taken from ferrybox's record.
	want := Target{Host: "app-1", Kind: Postgres, Container: "shop_production_db", Database: "shop", App: "shop", Environment: "production"}
	if got, err := s.Data(ctx, "shop", "production", "db"); err != nil || got.Target != want || got.Env != env {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.Data(ctx, "shop", "production", "queue"); err == nil {
		t.Fatal("rabbitmq is not a database here")
	}
	if _, err := s.Data(ctx, "shop", "staging", "db"); err == nil {
		t.Fatal("no staging")
	}

	// GET E/databases: not linked to Sync yet.
	mux := http.NewServeMux()
	var routes []api.Route
	routes = append(routes, s.Routes()...)
	for _, r := range routes {
		mux.Handle(r.Pattern, r.Handler)
	}
	s.SyncStore = nilStore
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/apps/shop/environments/production/databases", nil))
	var got struct{ Databases []Database }
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != 200 || len(got.Databases) != 2 || got.Databases[0].State != "off" || got.Databases[0].Snapshots == nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	// A link is kept both ways.
	if err := SaveLink(ctx, d.DB, Link{EnvironmentID: env, Service: "db", Tenant: "shop-production", Job: "db"}); err != nil {
		t.Fatal(err)
	}
	if l, err := LinkOfJob(ctx, d.DB, "shop-production", "db"); err != nil || l.Service != "db" || l.EnvironmentID != env {
		t.Fatalf("%+v %v", l, err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/apps/shop/environments/production/databases", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Databases[1].Service != "db" || got.Databases[1].State != "ok" || got.Databases[1].SyncApp != "shop-production" {
		t.Fatalf("%s", rec.Body)
	}
	// A restore of a service without backups in Sync.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/apps/shop/environments/production/databases/cache/restore?snapshot=x", nil))
	var e ErrorBody
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != 404 || e.Code != "not_found" || e.Error == "" || e.Error[0] < 'A' || e.Error[0] > 'Z' {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestSentence(t *testing.T) {
	for in, want := range map[string]string{"": "Something went wrong.", "the dump is cut off": "The dump is cut off.", "Done.": "Done.", "why?": "Why?"} {
		if got := sentence(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func nilStore() *store.Store { return nil }
