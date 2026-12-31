package apps

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// The engine's routes on the real store, with a host that answers as the
// helper would.
func TestDaemonEngineRoutes(t *testing.T) {
	r := db.NewRegistry()
	r.Register(MigrationDomain, Migrations()...)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), db.FileName), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	st := &Store{DB: d.DB, Secrets: store.NewMemory()}

	srv, _ := fakeRegistry(t)
	host := &fakeHost{model: reviewModel}
	live := false
	host.state = func(id int64, run string) (bool, *HostState) {
		if live {
			return false, hostState(Deployment{ID: id, Run: run}, StateLive)
		}
		return true, nil
	}
	dm := &Daemon{}
	dm.SetStore(st)
	dm.engine = &Engine{Store: st, Runner: host, Registry: &Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL}},
		Events: daemonEvents{dm}, OwnerName: "test", Poll: time.Millisecond, Retry: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); dm.engine.Wait() })
	dm.engine.Start(ctx, nil)
	mux := http.NewServeMux()
	for _, rt := range dm.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	call := func(method, path, body string, want int, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}

	var p Plan
	call("POST", "/v1/apps/check", `{"name":"shop","host":"app-1","source":{"kind":"compose","compose":"x"}}`, 200, &p)
	if p.Confirm == "" || p.Refused != "" {
		t.Fatalf("%+v", p)
	}
	call("POST", "/v1/apps/check", `{"name":"x$(id)","host":"app-1","source":{"kind":"compose","compose":"x"}}`, 200, &p)
	if p.Refused == "" {
		t.Fatal("a bad name was planned")
	}
	call("POST", "/v1/apps/check", `{"name":"shop","host":"app-1","source":{"kind":"compose","compose":"x"}}`, 200, &p)
	// A new app's token is good only on POST /v1/apps.
	call("POST", "/v1/apps/shop/environments/production/deployments?confirm="+p.Confirm, "", 409, nil)
	call("POST", "/v1/apps", "", 409, nil)
	var dep Deployment
	call("POST", "/v1/apps?confirm="+p.Confirm, "", 202, &dep)
	waitFor(t, "the launch", func() bool { host.mu.Lock(); defer host.mu.Unlock(); return len(host.launches) == 1 })
	host.mu.Lock()
	live = true
	host.mu.Unlock()
	waitFor(t, "live", func() bool { x, _ := st.Deployment(ctx, dep.ID); return x.State == StateLive })
	var part LogPartAnswer
	call("GET", "/v1/apps/deployments/1/log?offset=0", "", 200, &part)
	if !part.Done {
		t.Fatalf("%+v", part)
	}
	if en, _ := st.Environment(ctx, "shop", "production"); en.Current != 1 {
		t.Fatalf("current %d", en.Current)
	}

	// Stop of an environment is confirmed: the token comes in a 409.
	var ref ErrorAnswer
	call("POST", "/v1/apps/shop/environments/production/stop", "", 409, &ref)
	if ref.Code != "confirm_needed" || ref.Confirm == "" {
		t.Fatalf("%+v", ref)
	}
	call("POST", "/v1/apps/shop/environments/production/stop?confirm=nope", "", 409, nil)
	call("POST", "/v1/apps/shop/environments/production/stop?confirm="+ref.Confirm, "", 204, nil)
	call("POST", "/v1/apps/shop/environments/production/start", "", 204, nil)
	call("POST", "/v1/apps/shop/environments/production/plan", `{"version":1}`, 400, nil)

	// Delete: the volumes named are in what the token allows.
	call("DELETE", "/v1/apps/shop?volume=data", "", 409, &ref)
	call("DELETE", "/v1/apps/shop?confirm="+ref.Confirm, "", 409, nil)
	call("DELETE", "/v1/apps/shop?volume=data", "", 409, &ref)
	call("DELETE", "/v1/apps/shop?volume=data&confirm="+ref.Confirm, "", 204, nil)
	if _, err := st.App(ctx, "shop"); err == nil {
		t.Fatal("the app is still in the record")
	}
}
