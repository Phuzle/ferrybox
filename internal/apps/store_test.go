package apps_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
	kstore "github.com/Phuzle/ferrybox/internal/keys/store"
)

var ctx = context.Background()

func newApp(t *testing.T, st *apps.Store, name string) apps.App {
	t.Helper()
	a, err := st.CreateApp(ctx, apps.App{Name: name, Source: apps.SourceRef{Kind: apps.SourceImage, Image: "ghcr.io/example/shop:1"},
		Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 8080, Parallel: true}, {Name: "db", Kind: apps.KindData, Volumes: []string{"data"}}}},
		"app-1")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCreateApp(t *testing.T) {
	st := appstest.Store(t)
	a := newApp(t, st, "shop")
	if a.Title != "shop" || len(a.Services) != 2 || len(a.Environments) != 1 {
		t.Fatalf("%+v", a)
	}
	e := a.Environments[0]
	if e.Name != apps.DefaultEnvironment || len(e.Hosts) != 1 || e.Hosts[0].Host != "app-1" || e.Updates != apps.UpdateTell {
		t.Fatalf("%+v", e)
	}
	if _, err := st.CreateApp(ctx, apps.App{Name: "shop"}, "app-1"); !errors.Is(err, apps.ErrTaken) {
		t.Errorf("same name again: %v", err)
	}
	if _, err := st.CreateApp(ctx, apps.App{Name: "other"}, ""); !errors.Is(err, apps.ErrOneHost) {
		t.Errorf("no host: %v", err)
	}
	if _, err := st.App(ctx, "nope"); !errors.Is(err, apps.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if _, err := st.AddEnvironment(ctx, "shop", "staging", "app-2"); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]int{"": 1, "app-1": 1, "app-2": 1, "app-3": 0} {
		list, err := st.Apps(ctx, host)
		if err != nil || len(list) != want {
			t.Errorf("Apps(%q) = %d apps, %v; want %d", host, len(list), err, want)
		}
	}
}

func TestNames(t *testing.T) {
	for _, c := range []struct {
		name string
		kind apps.Kind
		ok   bool
	}{
		{"web", apps.KindWeb, true},
		{"web_v7", apps.KindWeb, true}, // its containers are web_v7_v1...: no clash
		{"web_v7", apps.KindData, false},
		{"db_v12", apps.KindData, false},
		{"db_v", apps.KindData, true},
		{"db_version", apps.KindData, true},
		{"-x", apps.KindWeb, false},
		{"a b", apps.KindWeb, false},
		{"web", "cron", false},
	} {
		err := apps.CheckServiceName(c.name, c.kind)
		if (err == nil) != c.ok {
			t.Errorf("CheckServiceName(%q, %s) = %v", c.name, c.kind, err)
		}
	}
	for _, n := range apps.ReservedNames {
		if err := apps.CheckAppName(n); !errors.Is(err, apps.ErrReserved) {
			t.Errorf("CheckAppName(%q) = %v", n, err)
		}
	}
	for _, n := range []string{"Shop", "shop_eu", "1shop", "", strings.Repeat("a", 31)} {
		if err := apps.CheckAppName(n); !errors.Is(err, apps.ErrBadName) {
			t.Errorf("CheckAppName(%q) = %v", n, err)
		}
	}
	st := appstest.Store(t)
	_, err := st.CreateApp(ctx, apps.App{Name: "shop", Services: []apps.Service{{Name: "web_v7", Kind: apps.KindData}}}, "app-1")
	if !errors.Is(err, apps.ErrBadName) {
		t.Errorf("data service web_v7: %v", err)
	}
	_, err = st.CreateApp(ctx, apps.App{Name: "hosts"}, "app-1")
	if !errors.Is(err, apps.ErrReserved) {
		t.Errorf("app hosts: %v", err)
	}
}

// The agreed routes under /v1/apps/ (apps-api section 1), as each part
// will add them. The dashboard's own: /apps/new.
var agreedRoutes = []string{
	"GET /v1/apps", "POST /v1/apps/check", "POST /v1/apps", "GET /v1/apps/{app}", "PATCH /v1/apps/{app}", "DELETE /v1/apps/{app}",
	"POST /v1/apps/{app}/environments", "PATCH /v1/apps/{app}/environments/{env}", "DELETE /v1/apps/{app}/environments/{env}",
	"POST /v1/apps/{app}/environments/{env}/stop", "POST /v1/apps/{app}/environments/{env}/start",
	"GET /v1/apps/{app}/environments/{env}/versions", "GET /v1/apps/{app}/environments/{env}/versions/{n}",
	"POST /v1/apps/{app}/environments/{env}/plan", "POST /v1/apps/{app}/environments/{env}/deployments",
	"GET /v1/apps/deployments", "GET /v1/apps/deployments/{id}", "GET /v1/apps/deployments/{id}/log",
	"POST /v1/apps/deployments/{id}/stop", "POST /v1/apps/deployments/{id}/take",
	"GET /v1/apps/hosts", "POST /v1/apps/hosts/{host}/check", "POST /v1/apps/hosts/{host}/look", "POST /v1/apps/hosts/{host}/on", "DELETE /v1/apps/hosts/{host}",
	"GET /v1/apps/domains", "GET /v1/apps/templates", "GET /v1/apps/templates/{name}",
	"GET /v1/apps/code/gh/repos", "POST /v1/apps/code/folder/check",
	"GET /v1/apps/github", "POST /v1/apps/github/manifest", "GET /v1/apps/github/callback", "GET /v1/apps/github/repos",
	"POST /v1/apps/registry-logins", "DELETE /v1/apps/registry-logins/{id}",
	"GET /v1/apps/builds/{id}", "GET /v1/apps/builds/{id}/log", "POST /v1/apps/builds/{id}/cancel",
}

var dashboardSegments = []string{"new"}

func TestReservedNamesMatchRoutes(t *testing.T) {
	var d apps.Daemon
	var ours []string
	for _, r := range d.Routes() {
		ours = append(ours, r.Pattern)
		if !slices.Contains(agreedRoutes, r.Pattern) {
			t.Errorf("route %q is not one of apps-api section 1", r.Pattern)
		}
	}
	if err := apps.CheckRoutes(ours); err != nil {
		t.Error(err)
	}
	got := append(apps.RouteSegments(agreedRoutes), dashboardSegments...)
	slices.Sort(got)
	if !slices.Equal(got, apps.ReservedNames) {
		t.Errorf("segments of the routes %v, ReservedNames %v", got, apps.ReservedNames)
	}
	if err := apps.CheckRoutes([]string{"GET /v1/apps/backups"}); err == nil {
		t.Error("a segment not in ReservedNames passed")
	}
}

func TestVersionNeverChanges(t *testing.T) {
	st := appstest.Store(t)
	a := newApp(t, st, "shop")
	env := a.Environments[0].ID
	v := apps.Version{Compose: "services:\n  web:\n    image: ghcr.io/example/shop@sha256:aa\n",
		Images:   []apps.ImagePin{{Service: "web", Ref: "ghcr.io/example/shop:1", Digest: "sha256:aa", Platform: apps.AMD64}},
		Services: a.Services, From: apps.VersionFrom{Source: a.Source, Revision: "1"}}
	v1, err := st.AddVersion(ctx, env, v)
	if err != nil {
		t.Fatal(err)
	}
	if v1.Number != 1 || !strings.HasPrefix(v1.Sum, "sha256:") || v1.Compose != v.Compose || len(v1.Images) != 1 {
		t.Fatalf("%+v", v1)
	}
	again, err := st.AddVersion(ctx, env, v)
	if err != nil || again.Number != 1 || again.ID != v1.ID {
		t.Fatalf("the same version again gave %+v, %v", again, err)
	}
	v.Variables = 3
	v2, err := st.AddVersion(ctx, env, v)
	if err != nil || v2.Number != 2 || v2.CodeSum != v1.CodeSum || v2.Sum == v1.Sum {
		t.Fatalf("new variables gave %+v, %v", v2, err)
	}

	// The table refuses a change, whatever the column.
	for _, set := range []string{"compose = 'x'", "number = 9", "variables_revision = 0", "sum = 'x'", "images = '[]'"} {
		if _, err := st.DB.ExecContext(ctx, "UPDATE apps_versions SET "+set+" WHERE id = ?", v1.ID); err == nil ||
			!strings.Contains(err.Error(), "never changed") {
			t.Errorf("UPDATE %s: %v", set, err)
		}
	}
	got, err := st.Version(ctx, env, 1)
	if err != nil || !reflect.DeepEqual(got, v1) {
		t.Errorf("version 1 is now %+v, %v", got, err)
	}
	// And the store has no method that would.
	allowed := []string{"AddVersion", "PlaceVersion", "RemoveVersion", "Version", "Versions", "VersionsOn"}
	typ := reflect.TypeFor[*apps.Store]()
	for i := range typ.NumMethod() {
		if m := typ.Method(i).Name; strings.Contains(m, "Version") && !slices.Contains(allowed, m) {
			t.Errorf("Store.%s: a version is only ever added", m)
		}
	}
	list, err := st.Versions(ctx, env)
	if err != nil || len(list) != 2 || list[0].Number != 2 || list[0].Compose != "" {
		t.Errorf("Versions = %+v, %v", list, err)
	}
	if err := st.PlaceVersion(ctx, v1.ID, "app-1"); err != nil {
		t.Fatal(err)
	}
	st.PlaceVersion(ctx, v2.ID, "app-1")
	st.RemoveVersion(ctx, v1.ID, "app-1")
	if on, err := st.VersionsOn(ctx, env, "app-1"); err != nil || !slices.Equal(on, []int{2}) {
		t.Errorf("VersionsOn = %v, %v", on, err)
	}
}

func TestDeletedEnvironmentIDNeverAgain(t *testing.T) {
	st := appstest.Store(t)
	a := newApp(t, st, "shop")
	seen := map[int64]bool{a.Environments[0].ID: true}
	for i := range 3 {
		e, err := st.AddEnvironment(ctx, "shop", "staging", "app-1")
		if err != nil {
			t.Fatal(err)
		}
		if seen[e.ID] {
			t.Fatalf("round %d: environment id %d given again", i, e.ID)
		}
		seen[e.ID] = true
		if _, err := st.SaveVariables(ctx, e.ID, 0, []apps.VariableChange{{Name: "TOKEN", Value: "x", Secret: true}}); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteEnvironment(ctx, "shop", "staging"); err != nil {
			t.Fatal(err)
		}
		ids, _ := st.Secrets.List()
		for _, id := range ids {
			if inst, _ := st.Installation(ctx); id == apps.EnvSecretID(inst, e.ID, 1) {
				t.Errorf("secret %s outlived its environment", id)
			}
		}
	}
	// The same for apps, as a whole.
	if err := st.DeleteApp(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	b := newApp(t, st, "shop")
	if b.ID == a.ID || seen[b.Environments[0].ID] {
		t.Errorf("app %d (was %d), environment %d given again", b.ID, a.ID, b.Environments[0].ID)
	}
}

func TestOneHost(t *testing.T) {
	st := appstest.Store(t)
	env := newApp(t, st, "shop").Environments[0].ID
	for _, hosts := range [][]apps.HostRef{nil, {{Host: "app-1"}, {Host: "app-2"}}, {{Host: ""}}} {
		if err := st.SetHosts(ctx, env, hosts); !errors.Is(err, apps.ErrOneHost) {
			t.Errorf("SetHosts(%v) = %v", hosts, err)
		}
	}
	if err := st.SetHosts(ctx, env, []apps.HostRef{{Host: "app-2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO apps_environment_hosts (environment_id, host) VALUES (?, 'app-3')`, env); err == nil {
		t.Error("the table took a second host")
	}
	e, _ := st.Environment(ctx, "shop", "production")
	if len(e.Hosts) != 1 || e.Hosts[0].Host != "app-2" {
		t.Errorf("hosts %v", e.Hosts)
	}
}

// fakeSecret is made at run time, so no secret is in the repo.
func fakeSecret() string {
	var b [12]byte
	rand.Read(b[:])
	return strings.Join([]string{"sk", "test", hex.EncodeToString(b[:])}, "-")
}

func TestSecretInNoAnswerAndNoTable(t *testing.T) {
	st := appstest.Store(t)
	a := newApp(t, st, "shop")
	env := a.Environments[0].ID
	secret, secret2 := fakeSecret(), fakeSecret()
	rev, err := st.SaveVariables(ctx, env, 0, []apps.VariableChange{
		{Name: "DATABASE_PASSWORD", Value: secret, Secret: true}, {Name: "MODE", Value: "live"}})
	if err != nil || rev != 1 {
		t.Fatal(rev, err)
	}
	rev, err = st.SaveVariables(ctx, env, rev, []apps.VariableChange{{Name: "DATABASE_PASSWORD", Value: secret2, Secret: true}})
	if err != nil || rev != 2 {
		t.Fatal(rev, err)
	}
	v, err := st.AddVersion(ctx, env, apps.Version{Compose: "services: {}\n", Variables: rev})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.AddDeployment(ctx, env, apps.Deployment{Host: "app-1", To: v.Number, Why: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddDomain(ctx, env, apps.Domain{Name: "shop.example.com", Service: "web"}); err != nil {
		t.Fatal(err)
	}

	// It is there for .env and the reveal ...
	vals, err := st.Values(ctx, env, 1)
	if err != nil || len(vals) != 2 || vals[0].Value != secret || vals[1].Value != "live" {
		t.Fatalf("Values(1) = %v, %v", len(vals), err)
	}
	r, err := st.Reveal(ctx, env, []string{"DATABASE_PASSWORD", "MODE"})
	if err != nil || r.Values["DATABASE_PASSWORD"] != secret2 || len(r.Values) != 1 {
		t.Fatalf("Reveal: %v", err)
	}

	// ... and nowhere else.
	seen := map[string]bool{} // where the plain value was found: the scans do see values
	look := func(where string, b []byte) {
		t.Helper()
		if strings.Contains(string(b), "live") {
			seen[strings.Fields(where)[0]] = true
		}
		for _, s := range []string{secret, secret2} {
			if strings.Contains(string(b), s) {
				t.Errorf("a secret value is in %s", where)
			}
		}
	}
	var daemon apps.Daemon
	daemon.SetStore(st)
	mux := http.NewServeMux()
	for _, rt := range daemon.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, path := range []string{"/v1/apps", "/v1/apps?host=app-1", "/v1/apps/shop", "/v1/apps/shop/environments/production/versions",
		"/v1/apps/shop/environments/production/versions/1", "/v1/apps/deployments", fmt.Sprintf("/v1/apps/deployments/%d", d.ID)} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Errorf("GET %s: %d %s", path, res.StatusCode, b)
		}
		look("GET "+path, b)
	}
	vars, _, err := st.Variables(ctx, env)
	if err != nil {
		t.Fatal(err)
	}
	hist, err := st.VariableHistory(ctx, env)
	if err != nil || len(hist) != 2 {
		t.Fatalf("history %v, %v", hist, err)
	}
	for name, x := range map[string]any{"Variables": vars, "VariableHistory": hist, "Values in JSON": vals} {
		b, _ := json.Marshal(x)
		look(name, b)
	}

	// Every row of every table, and the database's files.
	tables, err := st.DB.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var n string
		tables.Scan(&n)
		names = append(names, n)
	}
	tables.Close()
	for _, n := range names {
		rows, err := st.DB.QueryContext(ctx, `SELECT * FROM "`+n+`"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			look("table "+n, fmt.Appendf(nil, "%s", vals))
		}
		rows.Close()
	}
	var seq int
	var schema, file string
	if err := st.DB.QueryRowContext(ctx, `PRAGMA database_list`).Scan(&seq, &schema, &file); err != nil {
		t.Fatal(err)
	}
	st.DB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	for _, f := range []string{file, file + "-wal"} {
		if b, err := os.ReadFile(f); err == nil {
			look("file "+f, b)
		}
	}
	for _, where := range []string{"Variables", "table", "file"} {
		if !seen[where] {
			t.Errorf("the plain value was not found by %s: the look is blind", where)
		}
	}
}

func TestVariables(t *testing.T) {
	st := appstest.Store(t)
	env := newApp(t, st, "shop").Environments[0].ID
	token := fakeSecret()
	rev, err := st.SaveVariables(ctx, env, 0, []apps.VariableChange{{Name: "A", Value: "1"}, {Name: "TOKEN", Value: token, Secret: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveVariables(ctx, env, 0, []apps.VariableChange{{Name: "A", Value: "2"}}); !errors.Is(err, apps.ErrChanged) {
		t.Errorf("an old revision: %v", err)
	}
	if same, err := st.SaveVariables(ctx, env, rev, []apps.VariableChange{{Name: "A", Value: "1"}}); err != nil || same != rev {
		t.Errorf("no change gave revision %d, %v", same, err)
	}
	for _, bad := range []string{"1A", "A-B", ""} {
		if _, err := st.SaveVariables(ctx, env, rev, []apps.VariableChange{{Name: bad, Value: "x"}}); !errors.Is(err, apps.ErrBadName) {
			t.Errorf("name %q: %v", bad, err)
		}
	}
	// TOKEN becomes plain, A goes, B comes.
	rev2, err := st.SaveVariables(ctx, env, rev, []apps.VariableChange{{Name: "TOKEN", Value: "open"}, {Name: "A", Remove: true}, {Name: "B", Value: "x y $z"}})
	if err != nil || rev2 != 2 {
		t.Fatal(rev2, err)
	}
	vars, r, _ := st.Variables(ctx, env)
	if r != 2 || len(vars) != 2 || vars[0].Name != "B" || vars[1].Name != "TOKEN" || vars[1].Secret || vars[1].Value != "open" {
		t.Errorf("variables %+v at %d", vars, r)
	}
	old, err := st.Values(ctx, env, 1)
	if err != nil || len(old) != 2 || old[0] != (apps.EnvEntry{Name: "A", Value: "1"}) || old[1] != (apps.EnvEntry{Name: "TOKEN", Value: token}) {
		t.Errorf("Values(1) %v, %v", old, err)
	}
	now, err := st.Values(ctx, env, 2)
	if err != nil || len(now) != 2 || now[0].Value != "x y $z" || now[1].Value != "open" {
		t.Errorf("Values(2) %v, %v", now, err)
	}
	hist, _ := st.VariableHistory(ctx, env)
	if len(hist) != 2 || hist[0].Revision != 2 || len(hist[0].Changes) != 3 {
		t.Fatalf("history %+v", hist)
	}
	for _, c := range hist[0].Changes {
		if c.Name == "TOKEN" && (c.Old != "" || c.New != "open" || c.Secret) {
			t.Errorf("TOKEN's change %+v", c)
		}
	}
}

func TestDeployments(t *testing.T) {
	st := appstest.Store(t)
	a := newApp(t, st, "shop")
	env := a.Environments[0].ID
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	d, err := st.AddDeployment(ctx, env, apps.Deployment{Host: "app-1", To: 1, Why: "user", Started: t0})
	if err != nil {
		t.Fatal(err)
	}
	if d.State != apps.StateWaiting || len(d.Run) != 16 || d.App != "shop" || d.Environment != "production" || !d.Started.Equal(t0) {
		t.Fatalf("%+v", d)
	}
	end := t0.Add(time.Minute)
	d.State, d.Ended = apps.StateLive, &end
	d.Steps = []apps.Step{{State: apps.StateChecking, Started: t0, Ended: &end}, {State: apps.StateSwitching, Service: "web", Started: t0}}
	if err := st.SaveDeployment(ctx, d); err != nil {
		t.Fatal(err)
	}
	got, err := st.Deployment(ctx, d.ID)
	if err != nil || got.State != apps.StateLive || len(got.Steps) != 2 || got.Steps[1].Service != "web" || !got.Ended.Equal(end) {
		t.Fatalf("%+v, %v", got, err)
	}
	st.AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 2})
	list, err := st.Deployments(ctx, apps.DeploymentFilter{App: "shop", Limit: 1})
	if err != nil || len(list) != 1 || list[0].To != 2 {
		t.Errorf("%+v, %v", list, err)
	}
	e, _ := st.Environment(ctx, "shop", "production")
	if e.Deployment == nil || e.Deployment.To != 2 {
		t.Errorf("last deployment %+v", e.Deployment)
	}
	if _, err := st.Deployment(ctx, 99); !errors.Is(err, apps.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestDomainsHostsOwner(t *testing.T) {
	st := appstest.Store(t)
	env := newApp(t, st, "shop").Environments[0].ID
	id, err := st.AddDomain(ctx, env, apps.Domain{Name: "shop.example.com", Service: "web"})
	if err != nil {
		t.Fatal(err)
	}
	st.AddDomain(ctx, env, apps.Domain{Name: "www.example.com", RedirectTo: "shop.example.com"})
	if _, err := st.AddDomain(ctx, env, apps.Domain{Name: "shop.example.com", Service: "web"}); !errors.Is(err, apps.ErrTaken) {
		t.Errorf("twice: %v", err)
	}
	if _, err := st.AddDomain(ctx, env, apps.Domain{Name: "Bad_Name", Service: "web"}); !errors.Is(err, apps.ErrBadName) {
		t.Errorf("bad: %v", err)
	}
	inst, _ := st.Installation(ctx)
	st.Secrets.Put(apps.AuthSecretID(inst, id), []byte("hash"))
	st.SetDomainPassword(ctx, "shop.example.com", true)
	nb := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	st.SaveCertificate(ctx, apps.Certificate{Domain: "shop.example.com", Issuer: "test", NotBefore: nb, NotAfter: nb.AddDate(0, 3, 0)})
	e, _ := st.Environment(ctx, "shop", "production")
	if len(e.Domains) != 2 || !e.Domains[0].Password || e.Domains[0].Cert == nil || e.Domains[0].Cert.Issuer != "test" {
		t.Fatalf("%+v", e.Domains)
	}
	if err := st.DeleteDomain(ctx, "shop.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Secrets.Get(apps.AuthSecretID(inst, id)); err == nil {
		t.Error("the password hash outlived its domain")
	}

	if err := st.SaveHost(ctx, apps.Host{Host: "app-1", On: true, Platform: apps.ARM64, Proxy: "2.10"}); err != nil {
		t.Fatal(err)
	}
	h, err := st.Host(ctx, "app-1")
	if err != nil || !h.On || h.Since == nil || h.Apps != 1 || h.Platform != apps.ARM64 {
		t.Fatalf("%+v, %v", h, err)
	}
	st.SaveHost(ctx, apps.Host{Host: "app-1", On: false})
	if h, _ := st.Host(ctx, "app-1"); h.On {
		t.Error("still on")
	}

	o, err := st.Owner(ctx, "ferrybox on a laptop")
	if err != nil || len(o.ID) != 32 {
		t.Fatal(o, err)
	}
	if again, _ := st.Owner(ctx, "other"); again != o {
		t.Errorf("owner changed: %+v", again)
	}
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO apps_owner (id, name) VALUES ('x', 'y')`); err == nil {
		t.Error("a second owner")
	}
}

func TestCertificatesGoWithTheirDomain(t *testing.T) {
	st := appstest.Store(t)
	a := newApp(t, st, "shop")
	staging, err := st.AddEnvironment(ctx, "shop", "staging", "app-1")
	if err != nil {
		t.Fatal(err)
	}
	nb := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for env, name := range map[int64]string{a.Environments[0].ID: "shop.example.com", staging.ID: "staging.example.com"} {
		if _, err := st.AddDomain(ctx, env, apps.Domain{Name: name, Service: "web"}); err != nil {
			t.Fatal(err)
		}
		st.SaveCertificate(ctx, apps.Certificate{Domain: name, NotBefore: nb, NotAfter: nb})
	}
	count := func() (n int) {
		st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM apps_certificates`).Scan(&n)
		return n
	}
	if err := st.DeleteEnvironment(ctx, "shop", "staging"); err != nil || count() != 1 {
		t.Errorf("after DeleteEnvironment: %d certificates, %v", count(), err)
	}
	if err := st.DeleteApp(ctx, "shop"); err != nil || count() != 0 {
		t.Errorf("after DeleteApp: %d certificates, %v", count(), err)
	}
}

func TestHistoryHidesValuesOfLaterSecrets(t *testing.T) {
	st := appstest.Store(t)
	env := newApp(t, st, "shop").Environments[0].ID
	value := fakeSecret()
	r1, _ := st.SaveVariables(ctx, env, 0, []apps.VariableChange{{Name: "KEY", Value: value}, {Name: "MODE", Value: "live"}})
	r2, _ := st.SaveVariables(ctx, env, r1, []apps.VariableChange{{Name: "KEY", Value: value, Secret: true}})
	if _, err := st.SaveVariables(ctx, env, r2, []apps.VariableChange{{Name: "KEY", Value: "plain-now"}}); err != nil {
		t.Fatal(err)
	}
	hist, _ := st.VariableHistory(ctx, env)
	b, _ := json.Marshal(hist)
	if strings.Contains(string(b), value) {
		t.Error("history gives a value that was secret at a later revision")
	}
	if !strings.Contains(string(b), "plain-now") || !strings.Contains(string(b), "live") {
		t.Errorf("history hides plain values it may show: %s", b)
	}
	if vals, err := st.Values(ctx, env, r1); err != nil || vals[0].Value != value {
		t.Errorf("Values(%d) from the table: %v", r1, err)
	}
}

// Two workspaces share one secret store (the Keychain goes by namespace)
// and both have environment 1: their entries never meet.
func TestSecretIDsCarryTheInstallation(t *testing.T) {
	a, b := appstest.Store(t), appstest.Store(t)
	b.Secrets = a.Secrets
	envA, envB := newApp(t, a, "shop").Environments[0].ID, newApp(t, b, "shop").Environments[0].ID
	if envA != envB {
		t.Fatalf("environments %d and %d: the test needs the same id", envA, envB)
	}
	ia, _ := a.Installation(ctx)
	ib, _ := b.Installation(ctx)
	if ia == ib || len(ia) != 32 {
		t.Fatalf("installations %q and %q", ia, ib)
	}
	if o, _ := a.Owner(ctx, "ferrybox on a laptop"); o.ID != ia || o.Name != "ferrybox on a laptop" {
		t.Errorf("owner %+v: the installation is the owner's id, and the name is kept", o)
	}
	va, vb := fakeSecret(), fakeSecret()
	if _, err := a.SaveVariables(ctx, envA, 0, []apps.VariableChange{{Name: "TOKEN", Value: va, Secret: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SaveVariables(ctx, envB, 0, []apps.VariableChange{{Name: "TOKEN", Value: vb, Secret: true}}); err != nil {
		t.Fatal(err)
	}
	ids, _ := a.Secrets.List()
	want := []string{apps.EnvSecretID(ia, envA, 1), apps.EnvSecretID(ib, envB, 1)}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Errorf("secret ids %v, want %v", ids, want)
	}
	if err := a.DeleteEnvironment(ctx, "shop", "production"); err != nil {
		t.Fatal(err)
	}
	if r, err := b.Reveal(ctx, envB, []string{"TOKEN"}); err != nil || r.Values["TOKEN"] != vb {
		t.Errorf("the other workspace lost its secret: %v", err)
	}
}

// failDelete is a secret store whose Delete fails while fail is set.
type failDelete struct {
	kstore.Store
	fail *bool
}

func (f failDelete) Delete(id string) error {
	if *f.fail {
		return kstore.ErrUnavailable
	}
	return f.Store.Delete(id)
}

func TestGoneSecrets(t *testing.T) {
	st := appstest.Store(t)
	a := newApp(t, st, "shop")
	env := a.Environments[0].ID
	dom, _ := st.AddDomain(ctx, env, apps.Domain{Name: "shop.example.com", Service: "web"})
	inst, _ := st.Installation(ctx)
	st.Secrets.Put(apps.AuthSecretID(inst, dom), []byte("hash"))
	r, _ := st.SaveVariables(ctx, env, 0, []apps.VariableChange{{Name: "TOKEN", Value: fakeSecret(), Secret: true}})
	st.SaveVariables(ctx, env, r, []apps.VariableChange{{Name: "MODE", Value: "live"}})
	// Not this database's: a sweep must never touch them.
	other := []string{"app-env:" + strings.Repeat("0", 32) + ":1:1", "app-auth:" + strings.Repeat("0", 32) + ":1"}
	for _, id := range other {
		st.Secrets.Put(id, []byte("{}"))
	}

	fail := true
	st.Secrets = failDelete{st.Secrets, &fail}
	if err := st.DeleteEnvironment(ctx, "shop", "production"); err == nil {
		t.Error("a failed delete in the secret store was not reported")
	}
	gone, err := st.GoneSecrets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{apps.EnvSecretID(inst, env, 1), apps.EnvSecretID(inst, env, 2), apps.EnvSecretID(inst, env, 3), apps.AuthSecretID(inst, dom)} {
		if !slices.Contains(gone, id) {
			t.Errorf("%s is not listed as gone: %v", id, gone)
		}
	}
	fail = false
	if err := st.SweepGoneSecrets(ctx); err != nil {
		t.Fatal(err)
	}
	if gone, _ := st.GoneSecrets(ctx); len(gone) != 0 {
		t.Errorf("still listed after the sweep: %v", gone)
	}
	ids, _ := st.Secrets.List()
	slices.Sort(other)
	if !slices.Equal(ids, other) {
		t.Errorf("after the sweep the store has %v, want only %v", ids, other)
	}
}

func TestDomainCheckKept(t *testing.T) {
	st := appstest.Store(t)
	env := newApp(t, st, "shop").Environments[0].ID
	st.AddDomain(ctx, env, apps.Domain{Name: "shop.example.com", Service: "web"})
	c, once, err := st.DomainCheck(ctx, "shop.example.com")
	if err != nil || c.State != "unchecked" || once {
		t.Fatalf("new domain: %+v %v %v", c, once, err)
	}
	at := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for _, step := range []struct {
		state string
		once  bool
	}{{"missing", false}, {"ok", true}, {"wrong", true}, {"unchecked", true}} {
		want := apps.DomainCheck{State: step.state, Want: apps.Record{Name: "shop.example.com", Type: "A", Values: []string{"203.0.113.7"}},
			Have: []string{"198.51.100.1"}, Ports: true, Checked: at}
		if err := st.SetDomainCheck(ctx, "shop.example.com", want); err != nil {
			t.Fatal(err)
		}
		c, once, err := st.DomainCheck(ctx, "shop.example.com")
		if err != nil || !reflect.DeepEqual(c, want) || once != step.once {
			t.Errorf("after %s: %+v ok once %v, %v", step.state, c, once, err)
		}
	}
	e, _ := st.Environment(ctx, "shop", "production")
	if e.Domains[0].DNS.State != "unchecked" || !e.Domains[0].DNS.Checked.Equal(at) {
		t.Errorf("the environment shows %+v", e.Domains[0].DNS)
	}
	// Removed and added again: a new domain, never ok yet.
	st.DeleteDomain(ctx, "shop.example.com")
	st.AddDomain(ctx, env, apps.Domain{Name: "shop.example.com", Service: "web"})
	if _, once, _ := st.DomainCheck(ctx, "shop.example.com"); once {
		t.Error("ok once outlived the domain")
	}
	// Added with the check of a new app's plan: kept with it.
	for _, state := range []string{"ok", "missing"} {
		want := apps.DomainCheck{State: state, Ports: true, Checked: at}
		if _, err := st.AddDomain(ctx, env, apps.Domain{Name: state + ".example.com", Service: "web", DNS: want}); err != nil {
			t.Fatal(err)
		}
		if c, once, err := st.DomainCheck(ctx, state+".example.com"); err != nil || !reflect.DeepEqual(c, want) || once != (state == "ok") {
			t.Errorf("added with %s: %+v ok once %v, %v", state, c, once, err)
		}
	}
	if err := st.SetDomainCheck(ctx, "nope.example.com", apps.DomainCheck{State: "ok"}); !errors.Is(err, apps.ErrNotFound) {
		t.Errorf("missing domain: %v", err)
	}
}

func TestProxyErrorAndClosed(t *testing.T) {
	st := appstest.Store(t)
	env := newApp(t, st, "shop").Environments[0].ID
	if e, _ := st.Environment(ctx, "shop", "production"); e.ProxyError != "" {
		t.Fatalf("new environment: %q", e.ProxyError)
	}
	if err := st.SetProxyError(ctx, env, "caddy refused the config"); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.Environment(ctx, "shop", "production"); e.ProxyError != "caddy refused the config" {
		t.Errorf("after a failed load: %q", e.ProxyError)
	}
	var isNull bool
	st.SetProxyError(ctx, env, "")
	st.DB.QueryRowContext(ctx, `SELECT proxy_error IS NULL FROM apps_environments WHERE id = ?`, env).Scan(&isNull)
	if e, _ := st.Environment(ctx, "shop", "production"); e.ProxyError != "" || !isNull {
		t.Errorf("after a load that worked: %q, NULL %v", e.ProxyError, isNull)
	}
	if err := st.SetProxyError(ctx, 999, "x"); !errors.Is(err, apps.ErrNotFound) {
		t.Errorf("missing environment: %v", err)
	}

	st.AddDomain(ctx, env, apps.Domain{Name: "shop.example.com", Service: "web"})
	want := apps.DomainCheck{State: "ok", Closed: []string{"203.0.113.7:443"}}
	st.SetDomainCheck(ctx, "shop.example.com", want)
	if c, _, err := st.DomainCheck(ctx, "shop.example.com"); err != nil || !slices.Equal(c.Closed, want.Closed) {
		t.Errorf("closed %v, %v", c.Closed, err)
	}
}
