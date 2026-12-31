package templates

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// version is a version as ferrybox's compose copy (part 4) writes it:
// JSON, pinned, labelled, on the environment's network, external volumes,
// data services in their own file.
func version() apps.Version {
	digest := "sha256:" + strings.Repeat("b", 64)
	return apps.Version{
		App: "shop", Environment: "production", Number: 3,
		Compose: `{
  "name": "shop_production_v3",
  "services": {
    "web": {
      "image": "ghcr.io/example/shop@` + digest + `",
      "environment": {"DATABASE_URL": "postgres://app:${DB_PASSWORD}@db/app", "MODE": "${MODE:-live}", "LEVEL": "${LEVEL}"},
      "expose": ["8080"],
      "command": ["sh", "-c", "echo $${HOME}"],
      "labels": {"com.phuzle.ferrybox.app": "shop", "com.phuzle.ferrybox.version": "3", "team": "web"},
      "networks": {"env": {}},
      "restart": "unless-stopped",
      "healthcheck": {"test": ["CMD", "true"]}
    }
  },
  "networks": {"env": {"name": "fbx_shop_production", "external": true}}
}`,
		Written: []apps.WrittenFile{{Path: "data/compose.yaml", Content: `{
  "name": "shop_production_data",
  "services": {
    "db": {
      "image": "postgres@sha256:` + strings.Repeat("c", 64) + `",
      "environment": {"POSTGRES_PASSWORD": "${DB_PASSWORD}"},
      "volumes": [{"type": "volume", "source": "pgdata", "target": "/var/lib/postgresql/data"}],
      "labels": {"com.phuzle.ferrybox.app": "shop"},
      "restart": "unless-stopped",
      "healthcheck": {"test": ["CMD-SHELL", "pg_isready"]}
    }
  },
  "volumes": {"pgdata": {"name": "shop_production_pgdata", "external": true}}
}`}},
		Images: []apps.ImagePin{
			{Service: "web", Ref: "ghcr.io/example/shop:1.4", Digest: digest, Platform: apps.ARM64},
			{Service: "db", Ref: "postgres:17.12-alpine", Digest: "sha256:" + strings.Repeat("c", 64), Platform: apps.ARM64},
		},
		Services: []apps.Service{
			{Name: "web", Kind: apps.KindWeb, Port: 8080, Parallel: true},
			{Name: "db", Kind: apps.KindData, Volumes: []string{"pgdata"}},
		},
	}
}

var secretValue = strings.Join([]string{"never", "in", "a", "template"}, "-")

func variables() []apps.Variable {
	return []apps.Variable{
		// The store never gives a secret's value; if it did, it is not taken.
		{Name: "DB_PASSWORD", Secret: true, Set: true, Value: secretValue},
		{Name: "LEVEL", Value: "debug"},
		{Name: "UNUSED", Value: "x"},
	}
}

func TestFromVersion(t *testing.T) {
	// DB_PASSWORD was made up by the app's template: it is made up anew.
	f, err := FromVersion(version(), variables(), SaveRequest{Name: "my-shop", Title: "My shop", madeUp: []string{"DB_PASSWORD"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{f.Compose, f.Spec} {
		s := string(b)
		for _, bad := range []string{secretValue, "com.phuzle.ferrybox", "unless-stopped", "fbx_shop_production", "shop_production_pgdata", "@sha256:"} {
			if strings.Contains(s, bad) {
				t.Errorf("the template holds %q:\n%s", bad, s)
			}
		}
	}
	tp, err := Parse("my-shop", f.Compose, f.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if !tp.Saved || len(tp.Services) != 2 || !strings.Contains(tp.Compose, `"ghcr.io/example/shop:1.4"`) || !strings.Contains(tp.Compose, `"team": "web"`) || !strings.Contains(tp.Compose, "$${HOME}") {
		t.Fatalf("template:\n%s\n%s", f.Compose, f.Spec)
	}
	qs := map[string]Question{}
	for _, q := range tp.Questions {
		qs[q.Name] = q
	}
	if q := qs["DB_PASSWORD"]; !q.Secret || !q.MadeUp || q.Default != "" {
		t.Errorf("DB_PASSWORD: %+v", q)
	}
	if qs["LEVEL"].Default != "debug" || qs["MODE"].Default != "live" || len(qs) != 3 {
		t.Errorf("questions %+v", qs)
	}
	for _, s := range tp.Services {
		if s.Name == "db" && (s.Parallel || len(s.Volumes) != 1) {
			t.Errorf("db: %+v", s)
		}
		if s.Name == "web" && (s.Port != 8080 || !s.Parallel) {
			t.Errorf("web: %+v", s)
		}
	}
	filled, err := tp.Fill(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v := value(filled.Variables, "DB_PASSWORD"); v == secretValue || len(v) != 32 {
		t.Fatalf("a new app's password: %q", v)
	}
}

func TestFromVersionRefuses(t *testing.T) {
	for name, req := range map[string]SaveRequest{
		"ferrybox's own": {Name: "n8n", Title: "x"},
		"bad name":       {Name: "My Shop", Title: "x"},
		"no title":       {Name: "my-shop"},
	} {
		if _, err := FromVersion(version(), variables(), req); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	v := version()
	v.Compose = strings.Replace(v.Compose, `"${LEVEL}"`, `"${LEVEL:+on}"`, 1)
	if _, err := FromVersion(v, variables(), SaveRequest{Name: "my-shop", Title: "x"}); err == nil {
		t.Error("${X:+…} was taken")
	}
	v = version()
	v.Compose = strings.Replace(v.Compose, `"expose"`, `"volumes": ["/srv:/srv"], "expose"`, 1)
	if _, err := FromVersion(v, variables(), SaveRequest{Name: "my-shop", Title: "x"}); err == nil || !strings.Contains(err.Error(), "host folder") {
		t.Errorf("a host folder: %v", err)
	}
}

type fakeStore struct{ v apps.Version }

func (f fakeStore) EnvironmentID(context.Context, string, string) (int64, error) { return 7, nil }
func (f fakeStore) Environment(_ context.Context, app, env string) (apps.Environment, error) {
	return apps.Environment{ID: 7, App: app, Name: env, Current: f.v.Number}, nil
}
func (f fakeStore) Version(_ context.Context, id int64, n int) (apps.Version, error) {
	if id != 7 || n != f.v.Number {
		return apps.Version{}, os.ErrNotExist
	}
	return f.v, nil
}
func (f fakeStore) Variables(context.Context, int64) ([]apps.Variable, int, error) {
	return variables(), 4, nil
}

func TestSaveAndLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "templates")
	if saved, err := LoadDir(dir); err != nil || len(saved) != 0 {
		t.Fatalf("no folder: %v %v", saved, err)
	}
	tp, err := Save(context.Background(), fakeStore{version()}, dir, "shop", "production", SaveRequest{Name: "my-shop", Title: "My shop"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tp.What, "version 3") {
		t.Errorf("what: %q", tp.What)
	}
	// Saved again: refused without replace (T-116 should 9), then replaced,
	// nothing left behind.
	if _, err := Save(context.Background(), fakeStore{version()}, dir, "shop", "production", SaveRequest{Name: "my-shop", Title: "My shop 2"}); !errors.As(err, new(TakenError)) {
		t.Fatalf("a taken name: %v", err)
	}
	if _, err := Save(context.Background(), fakeStore{version()}, dir, "shop", "production", SaveRequest{Name: "my-shop", Title: "My shop 2", Replace: true}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("folder holds %v", entries)
	}
	for _, file := range []string{"compose.yaml", "template.json"} {
		fi, err := os.Stat(filepath.Join(dir, "my-shop", file))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", file, fi, err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "my-shop", file))
		if strings.Contains(string(b), secretValue) {
			t.Fatalf("%s holds the secret", file)
		}
	}
	s := Source{Saved: func() ([]Template, error) { return LoadDir(dir) }}
	got, err := s.Find("my-shop")
	if err != nil || got.Title != "My shop 2" {
		t.Fatalf("Find: %+v %v", got.Title, err)
	}
	list, _ := s.List()
	if len(list) != len(want)+1 || !list[len(list)-1].Saved {
		t.Fatalf("list of %d", len(list))
	}
	if _, err := s.Fetch(context.Background(), apps.SourceRef{Template: "my-shop"}); err != nil {
		t.Fatal(err)
	}
	// No live version: nothing to save.
	v := version()
	v.Number = 0
	if _, err := Save(context.Background(), fakeStore{v}, dir, "shop", "production", SaveRequest{Name: "x", Title: "x"}); err == nil {
		t.Fatal("saved without a live version")
	}
}
