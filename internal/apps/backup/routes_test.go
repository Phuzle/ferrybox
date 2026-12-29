package backup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type fakeResolver struct{}

func (fakeResolver) Data(_ context.Context, app, env, service string) (Data, error) {
	if app != "shop" || service != "db" || env != "production" && env != "staging" {
		return Data{}, ErrNotFound
	}
	return Data{Scope: "app:" + env, Service: "db", Target: Target{Kind: Postgres, Container: "shop_" + env + "_db", Database: map[string]string{"production": "shop", "staging": "shop2"}[env]}}, nil
}

func (r fakeResolver) DataServices(ctx context.Context, app, env string) ([]Data, error) {
	d, err := r.Data(ctx, app, env, "db")
	return []Data{d}, err
}

func (fakeResolver) Snapshot(_ context.Context, _ Data, tag string) (Opener, error) {
	if tag != "2026-12-29T03:00:00Z" {
		return nil, ErrNotFound
	}
	return opener(pgDump), nil
}

func TestRoutes(t *testing.T) {
	f := &fakePG{dbs: map[string]int64{"shop": 1, "shop2": 0}, free: 10 << 30}
	m := testManager(t, f)
	mux := http.NewServeMux()
	(&Routes{M: m, R: fakeResolver{}, TempDir: filepath.Join(t.TempDir(), "tmp")}).Register(mux)
	call := func(method, path string, want int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, want)
		}
		return v
	}
	base := "/v1/apps/shop/environments/production/databases/db/restore"
	call("POST", base, 400)
	call("POST", base+"?snapshot=nope", 404)
	call("POST", "/v1/apps/shop/environments/production/databases/cache/restore?snapshot=2026-12-29T03:00:00Z", 404)
	v := call("POST", base+"?snapshot=2026-12-29T03:00:00Z", 409)
	if v["code"] != "confirm_needed" || v["confirm"] == "" || !strings.HasSuffix(v["error"].(string), ".") {
		t.Fatal(v)
	}
	call("POST", base+"?snapshot=2026-12-29T03:00:00Z&confirm=wrong", 409)
	v = call("POST", base+"?snapshot=2026-12-29T03:00:00Z", 409)
	v = call("POST", base+"?snapshot=2026-12-29T03:00:00Z&confirm="+v["confirm"].(string), 202)
	id := int64(v["id"].(float64))
	r := waitState(t, m, id)
	path := base + "/" + jsonNum(id)
	if v = call("GET", path, 200); v["state"] != "ready" {
		t.Fatal(v)
	}
	call("GET", "/v1/apps/shop/environments/staging/databases/db/restore/"+jsonNum(id), 404)
	v = call("POST", path+"/swap", 409)
	if v = call("POST", path+"/swap?confirm="+v["confirm"].(string), 200); v["state"] != "swapped" {
		t.Fatal(v)
	}
	call("DELETE", path, 409)
	v = call("POST", path+"/back", 409)
	call("POST", path+"/back?confirm="+v["confirm"].(string), 200)
	// It was in use: throwing it away asks for a yes that says when.
	if v = call("DELETE", path, 409); !strings.Contains(v["warning"].(string), "in use from") {
		t.Fatal(v)
	}
	if v = call("DELETE", path+"?confirm="+v["confirm"].(string), 200); v["state"] != "thrown_away" {
		t.Fatal(v)
	}
	if _, ok := f.dbs[r.Aside]; ok || f.dbs["shop"] != 1 {
		t.Fatal(f.dbs)
	}
	if v = call("GET", base, 200); len(v["restores"].([]any)) != 1 {
		t.Fatal(v)
	}

	// Fill staging from production: a warning and a token first.
	fill := "/v1/apps/shop/environments/staging/fill-from/production"
	v = call("POST", fill, 409)
	if w := v["warning"].(string); !strings.HasSuffix(w, FillWarning) || !strings.Contains(w, "replaces the data in use") {
		t.Fatal(v)
	}
	if len(f.changes()) == 0 {
		t.Fatal("no changes so far?")
	}
	before := len(f.changes())
	v = call("POST", fill+"?confirm="+v["confirm"].(string), 202)
	r = waitState(t, m, int64(v["id"].(float64)))
	if r.State != StateReady || r.Target.Database != "shop2" || r.Snapshot != "from production" || len(f.changes()) <= before {
		t.Fatalf("%+v", r)
	}
	call("POST", "/v1/apps/shop/environments/production/fill-from/production", 400)
}

func jsonNum(n int64) string { b, _ := json.Marshal(n); return string(b) }
