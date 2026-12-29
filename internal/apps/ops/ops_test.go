package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

type backend struct{}

func (backend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// rig is a Service on a fake record and one fake host, with everything it
// says kept: answers, log, activity lines, changes.
type rig struct {
	t        *testing.T
	st       *apps.Store
	envID    int64
	made     int // versions made, for a compose text of their own
	host     *fakeHost
	s        *Service
	socket   http.Handler
	web      http.Handler
	unlocked bool
	terms    *fakeTerms

	mu      sync.Mutex
	logs    bytes.Buffer
	said    strings.Builder // every answer's body
	events  []history.Event
	changes []string
}

func (r *rig) Record(e history.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

var (
	webSvc = apps.Service{Name: "web", Kind: apps.KindWeb, Port: 8080}
	dbSvc  = apps.Service{Name: "db", Kind: apps.KindData}
)

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, host: newFakeHost("app-1"), terms: &fakeTerms{}}
	r.host.docker(
		container{cid(1), "shop_production_web_v1", "running", labels("shop", "production", "web", "1")},
		container{cid(2), "shop_production_db", "running", labels("shop", "production", "db", "")},
	)
	r.host.answer("sh -c "+restartScript, "ferrybox:ok\n")
	reg := db.NewRegistry()
	reg.Register(apps.MigrationDomain, apps.Migrations()...)
	reg.Register(MigrationDomain, Migrations()...)
	conn, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), db.FileName), reg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	r.st = &apps.Store{DB: conn.DB, Secrets: store.NewMemory()}
	ctx := context.Background()
	if _, err := r.st.CreateApp(ctx, apps.App{Name: "shop", Services: []apps.Service{webSvc, dbSvc}}, "app-1"); err != nil {
		t.Fatal(err)
	}
	if r.envID, err = r.st.EnvironmentID(ctx, "shop", "production"); err != nil {
		t.Fatal(err)
	}
	r.addVersion(0, true)
	r.setCurrent(1)
	r.s = &Service{
		Record:  r.st,
		Secrets: r.st.Secrets,
		Link: func(_ context.Context, host string) (Host, error) {
			if host == r.host.name {
				return r.host, nil
			}
			return nil, fmt.Errorf("%s: no answer", host)
		},
		Unlocked:  func(*http.Request) bool { return r.unlocked },
		Terminals: r.terms,
		Changed: func(kind string, id int64) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.changes = append(r.changes, fmt.Sprintf("%s:%d", kind, id))
		},
		History: r,
		DB:      conn.DB,
	}
	r.s.log = slog.New(slog.NewTextHandler(&lockedWriter{r: r}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.socket = api.NewHandler(backend{}, r.s.Routes()...)
	r.web = api.NewHTTPHandler(backend{}, r.s.Routes()...)
	return r
}

// inst is the installation part of this rig's secret ids.
func (r *rig) inst() string {
	r.t.Helper()
	id, err := r.st.Installation(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

// addVersion makes the environment's next version, made with the variables
// at revision, and places it on the host when placed.
func (r *rig) addVersion(revision int, placed bool) int {
	r.t.Helper()
	r.made++
	ctx := context.Background()
	v, err := r.st.AddVersion(ctx, r.envID, apps.Version{Compose: fmt.Sprintf("version %d", r.made), Services: []apps.Service{webSvc}, Variables: revision})
	if err != nil {
		r.t.Fatal(err)
	}
	if placed {
		if err := r.st.PlaceVersion(ctx, v.ID, "app-1"); err != nil {
			r.t.Fatal(err)
		}
	}
	return v.Number
}

func (r *rig) setCurrent(n int) {
	r.t.Helper()
	if err := r.st.SetCurrent(context.Background(), r.envID, n); err != nil {
		r.t.Fatal(err)
	}
}

type lockedWriter struct{ r *rig }

func (w *lockedWriter) Write(b []byte) (int, error) {
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	return w.r.logs.Write(b)
}

// do sends a request to h and keeps what came back.
func (r *rig) do(h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	r.t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			r.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	r.mu.Lock()
	r.said.WriteString(w.Body.String())
	r.mu.Unlock()
	return w
}

func (r *rig) want(w *httptest.ResponseRecorder, code int) {
	r.t.Helper()
	if w.Code != code {
		r.t.Fatalf("status %d, want %d: %s", w.Code, code, w.Body)
	}
}

func decodeAs[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	return v
}

// everything is all that the rig said anywhere but in a reveal.
func (r *rig) everything() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	b.WriteString(r.said.String())
	b.WriteString(r.logs.String())
	for _, e := range r.events {
		fmt.Fprintf(&b, "%+v\n", e)
	}
	b.WriteString(strings.Join(r.changes, "\n"))
	return b.String()
}

type fakeTerms struct {
	mu     sync.Mutex
	remote []string
}

func (f *fakeTerms) OpenRemote(w http.ResponseWriter, _ *http.Request, host, remote string, cols, rows int) {
	f.mu.Lock()
	f.remote = append(f.remote, host+": "+remote)
	f.mu.Unlock()
	api.WriteJSON(w, http.StatusCreated, map[string]any{"id": "t1", "host": host})
}

const env = "/v1/apps/shop/environments/production"

// A container that carries ferrybox's labels but is not in its record is
// never shown or touched: a copy on another host, under another name, of a
// version or service the record does not have, or of an unknown app.
func TestCopiedLabelRefused(t *testing.T) {
	r := newRig(t)
	other := newFakeHost("app-2")
	r.host.docker(
		container{cid(1), "shop_production_web_v1", "running", labels("shop", "production", "web", "1")},
		container{cid(2), "shop_production_db", "running", labels("shop", "production", "db", "")},
		container{cid(3), "evil", "running", labels("shop", "production", "web", "1")},
		container{cid(4), "shop_production_web_v9", "running", labels("shop", "production", "web", "9")},
		container{cid(5), "shop_production_worker_v1", "running", labels("shop", "production", "worker", "1")},
		container{cid(6), "blog_production_web_v1", "running", labels("blog", "production", "web", "1")},
		container{cid(7), "shop_production_db2", "running", labels("shop", "production", "db", "")},
		container{cid(8), "shop_production_web_v01", "running", labels("shop", "production", "web", "01")},
		container{cid(9), "shop_staging_web_v1", "running", labels("shop", "staging", "web", "1")},
	)
	other.docker(container{cid(1), "shop_production_web_v1", "running", labels("shop", "production", "web", "1")})
	ctx := context.Background()

	got, err := r.s.Containers(ctx, "app-1")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range got {
		names = append(names, c.Name)
	}
	if want := []string{"shop_production_db", "shop_production_web_v1"}; !slices.Equal(names, want) {
		t.Fatalf("containers %v, want %v", names, want)
	}
	if got[1].App != "shop" || got[1].Service != "web" || got[1].Version != 1 || got[1].Kind != apps.KindWeb || got[0].Kind != apps.KindData {
		t.Fatalf("containers %+v", got)
	}

	// The same labels on a host where the environment does not run.
	cs, err := containers(ctx, other, newLooked(r.st))
	if err != nil || len(cs) != 0 {
		t.Fatalf("on app-2: %v %v, want none", cs, err)
	}
	if _, ok, _ := r.s.AppOf(ctx, "app-2", "shop_production_web_v1", labels("shop", "production", "web", "1")); ok {
		t.Fatal("AppOf took a copy on another host")
	}
	if _, ok, _ := r.s.AppOf(ctx, "app-1", "evil", labels("shop", "production", "web", "1")); ok {
		t.Fatal("AppOf took a copied label under another name")
	}
	if o, ok, _ := r.s.AppOf(ctx, "app-1", "shop_production_web_v1", labels("shop", "production", "web", "1")); !ok || o.App != "shop" {
		t.Fatal("AppOf refused ferrybox's own container")
	}

	// Fill puts only the owned ones into the app's services.
	a, _ := r.st.App(ctx, "shop")
	list := []apps.App{a}
	if err := r.s.Fill(ctx, list); err != nil {
		t.Fatal(err)
	}
	filled := map[string][]string{}
	for _, sv := range list[0].Services {
		for _, c := range sv.Containers {
			filled[sv.Name] = append(filled[sv.Name], c.Name)
		}
	}
	if !slices.Equal(filled["web"], []string{"shop_production_web_v1"}) || !slices.Equal(filled["db"], []string{"shop_production_db"}) || len(filled) != 2 {
		t.Fatalf("filled %+v", list[0].Services)
	}

	// A restart touches only what is owned; a service with only copies is
	// not found.
	r.want(r.do(r.socket, "POST", env+"/services/web/restart", nil), http.StatusOK)
	r.want(r.do(r.socket, "POST", env+"/services/worker/restart", nil), http.StatusNotFound)
	for _, c := range r.host.ran("sh -c " + restartScript) {
		if !slices.Equal(c, []string{"sh", "-c", restartScript, "sh", r.inst(), cid(1)}) {
			t.Fatalf("ran %v", c)
		}
	}
	if n := len(r.host.ran("sh -c " + restartScript)); n != 1 {
		t.Fatalf("%d restarts, want 1", n)
	}
	// Nor can a terminal be opened in one.
	r.unlocked = true
	r.want(r.do(r.web, "POST", env+"/terminal", map[string]any{"service": "worker"}), http.StatusNotFound)
	if len(r.terms.remote) != 0 {
		t.Fatalf("opened %v", r.terms.remote)
	}
}

// secretValue is made at runtime, so no file holds a key-like value.
var secretValue = strings.Join([]string{"sk", "test", "fake", "d0n7", "5h0w", "m3"}, "-")

// A secret value is in no answer (but the reveal), log line, activity line,
// change or error: on save, a stale save, undo, history, a bad name, and
// the service's own log on the page.
func TestSecretInNoLogEventOrError(t *testing.T) {
	r := newRig(t)
	secret := secretValue

	// Over HTTP a secret value needs an unlocked page.
	w := r.do(r.web, "PUT", env+"/variables", map[string]any{"revision": 0, "changes": []apps.VariableChange{{Name: "API_KEY", Value: secret, Secret: true}}})
	r.want(w, http.StatusLocked)
	r.unlocked = true
	w = r.do(r.web, "PUT", env+"/variables", map[string]any{"revision": 0, "changes": []apps.VariableChange{
		{Name: "API_KEY", Value: secret, Secret: true}, {Name: "PORT", Value: "8080"}}})
	r.want(w, http.StatusOK)
	got := decodeAs[Variables](t, w)
	if got.Revision != 1 || got.Next != NextDeployment || got.Live != 0 || len(got.Variables) != 2 {
		t.Fatalf("answer %+v", got)
	}
	// A stale revision, a bad name holding the secret's value nearby, and a
	// plain change.
	r.want(r.do(r.web, "PUT", env+"/variables", map[string]any{"revision": 0, "changes": []apps.VariableChange{{Name: "API_KEY", Value: secret + "x", Secret: true}}}), http.StatusConflict)
	r.want(r.do(r.web, "PUT", env+"/variables", map[string]any{"revision": 1, "changes": []apps.VariableChange{{Name: "BAD NAME", Value: secret, Secret: true}}}), http.StatusBadRequest)
	r.want(r.do(r.web, "PUT", env+"/variables", map[string]any{"revision": 1, "changes": []apps.VariableChange{{Name: "API_KEY", Value: "another-" + secret, Secret: true}}}), http.StatusOK)
	r.want(r.do(r.web, "GET", env+"/variables", nil), http.StatusOK)
	r.want(r.do(r.web, "GET", env+"/variables/history", nil), http.StatusOK)
	w = r.do(r.web, "POST", env+"/variables/undo", map[string]any{"revision": 2, "to": 1})
	r.want(w, http.StatusOK)
	if got := decodeAs[Variables](t, w); got.Revision != 3 || got.Next != NextDeployment {
		t.Fatalf("undo %+v", got)
	}
	r.want(r.do(r.web, "POST", env+"/variables/undo", map[string]any{"revision": 2, "to": 1}), http.StatusConflict)

	// The app prints its own secret: the page shows it hidden.
	r.host.stream = "2026-12-29T10:00:00.000000001Z starting with key " + secret + "\n2026-12-29T10:00:01Z ready\n"
	w = r.do(r.web, "GET", env+"/logs?service=web", nil)
	r.want(w, http.StatusOK)
	if !strings.Contains(w.Body.String(), "starting with key "+Hidden) || !strings.Contains(w.Body.String(), "event: end") {
		t.Fatalf("log stream: %s", w.Body)
	}

	all := r.everything()
	if strings.Contains(all, secret) {
		t.Fatalf("a secret value got out:\n%s", all)
	}
	if !strings.Contains(all, "API_KEY (secret)") {
		t.Fatalf("no activity line names the change:\n%s", all)
	}
	if !slices.Contains(r.changes, fmt.Sprintf("apps.variables:%d", r.envID)) {
		t.Fatalf("changes %v", r.changes)
	}

	// The reveal gives it, on an unlocked page only, and is not cached.
	r.unlocked = false
	r.want(r.do(r.web, "POST", env+"/variables/reveal", map[string]any{"names": []string{"API_KEY"}}), http.StatusLocked)
	r.unlocked = true
	w = r.do(r.web, "POST", env+"/variables/reveal", map[string]any{"names": []string{"API_KEY"}})
	r.want(w, http.StatusOK)
	if rv := decodeAs[apps.VariableReveal](t, w); rv.Values["API_KEY"] != secret || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("reveal %+v", rv)
	}
}

// Old secret revisions stay for every version still on the host, and for
// the newest KeepRevisions; others go. Undo can go back to a kept one, and
// says when one is too old.
func TestOldSecretsKeptForKeptVersions(t *testing.T) {
	r := newRig(t)
	put := func(rev int, value string) {
		t.Helper()
		r.want(r.do(r.socket, "PUT", env+"/variables", map[string]any{"revision": rev, "changes": []apps.VariableChange{
			{Name: "DB_PASSWORD", Value: value, Secret: true}, {Name: "MODE", Value: fmt.Sprintf("mode-%d", rev+1)}}}), http.StatusOK)
	}
	for i := 1; i <= 10; i++ {
		put(i-1, fmt.Sprintf("v%d-%s", i, secretValue))
	}
	// Version 2 was made with revision 5 and has left the host; version 3,
	// live, with revision 3 is on it; version 4, made with revision 10, waits
	// to be deployed.
	r.addVersion(5, false)
	r.addVersion(3, true)
	r.setCurrent(3)
	r.addVersion(10, false)
	for i := 11; i <= 30; i++ {
		put(i-1, fmt.Sprintf("v%d-%s", i, secretValue))
	}
	if err := r.s.Prune(context.Background(), "shop", "production"); err != nil {
		t.Fatal(err)
	}
	ids, _ := r.st.Secrets.List()
	var kept []int
	for _, id := range ids {
		var n int
		fmt.Sscanf(id, strings.TrimSuffix(apps.EnvSecretID(r.inst(), r.envID, 0), "0")+"%d", &n)
		kept = append(kept, n)
	}
	slices.Sort(kept)
	want := []int{3, 10}
	for n := 30 - KeepRevisions + 1; n <= 30; n++ {
		want = append(want, n)
	}
	if !slices.Equal(kept, want) {
		t.Fatalf("kept %v, want %v", kept, want)
	}

	// History says which ones undo can reach.
	w := r.do(r.socket, "GET", env+"/variables/history", nil)
	r.want(w, http.StatusOK)
	undo := map[int]bool{}
	for _, rv := range decodeAs[History](t, w).Revisions {
		undo[rv.Revision] = rv.Undo
	}
	if !undo[3] || undo[5] || !undo[10] || undo[9] || undo[30] || !undo[29] {
		t.Fatalf("undo %v", undo)
	}

	// Back to revision 3, the running version's: its values come back, the
	// secret one too.
	w = r.do(r.socket, "POST", env+"/variables/undo", map[string]any{"revision": 30, "to": 3})
	r.want(w, http.StatusOK)
	ctx := context.Background()
	back, _ := r.st.Values(ctx, r.envID, 31)
	then, _ := r.st.Values(ctx, r.envID, 3)
	if !slices.Equal(back, then) || then[0].Value != "v3-"+secretValue {
		t.Fatalf("after undo %v, want %v", back, then)
	}
	r.want(r.do(r.socket, "POST", env+"/variables/undo", map[string]any{"revision": 31, "to": 5}), http.StatusGone)
	r.want(r.do(r.socket, "POST", env+"/variables/undo", map[string]any{"revision": 31, "to": 31}), http.StatusBadRequest)
	if strings.Contains(r.everything(), secretValue) {
		t.Fatal("a secret value got out")
	}
}

// Undo of a removal and of a secret that became plain gives back what was.
func TestUndoKinds(t *testing.T) {
	r := newRig(t)
	put := func(rev int, cs ...apps.VariableChange) {
		t.Helper()
		r.want(r.do(r.socket, "PUT", env+"/variables", map[string]any{"revision": rev, "changes": cs}), http.StatusOK)
	}
	put(0, apps.VariableChange{Name: "A", Value: "1"}, apps.VariableChange{Name: "S", Value: "s3cr3t-value", Secret: true})
	put(1, apps.VariableChange{Name: "A", Remove: true}, apps.VariableChange{Name: "S", Value: "now-plain"}, apps.VariableChange{Name: "B", Value: "2"})
	r.want(r.do(r.socket, "POST", env+"/variables/undo", map[string]any{"revision": 2, "to": 1}), http.StatusOK)
	vars, rev, _ := r.st.Variables(context.Background(), r.envID)
	if rev != 3 || len(vars) != 2 || vars[0].Name != "A" || vars[0].Value != "1" || vars[1].Name != "S" || !vars[1].Secret {
		t.Fatalf("after undo rev %d %+v", rev, vars)
	}
	// Back to nothing at all.
	r.want(r.do(r.socket, "POST", env+"/variables/undo", map[string]any{"revision": 3, "to": 0}), http.StatusOK)
	if vars, _, _ := r.st.Variables(context.Background(), r.envID); len(vars) != 0 {
		t.Fatalf("after undo to 0: %+v", vars)
	}
}

// A command runs in the live version's container through webterm, every
// word quoted for the host's shell, on an unlocked page only; the activity
// line does not say which command.
func TestTerminal(t *testing.T) {
	r := newRig(t)
	body := map[string]any{"service": "web", "command": []string{"sh", "-c", "echo 'hi'; rm -rf /tmp/x"}, "cols": 80, "rows": 24}
	r.want(r.do(r.web, "POST", env+"/terminal", body), http.StatusLocked)
	r.unlocked = true
	r.want(r.do(r.web, "POST", env+"/terminal", body), http.StatusCreated)
	r.want(r.do(r.web, "POST", env+"/terminal", map[string]any{"service": "db"}), http.StatusCreated)
	up := Quote(AsRoot) + " "
	want := []string{
		`app-1: ` + up + `'docker' 'exec' '--interactive' '--tty' '` + cid(1) + `' 'sh' '-c' 'echo '\''hi'\''; rm -rf /tmp/x'`,
		`app-1: ` + up + `'docker' 'exec' '--interactive' '--tty' '` + cid(2) + `' 'sh'`,
	}
	if !slices.Equal(r.terms.remote, want) {
		t.Fatalf("opened\n%s\nwant\n%s", strings.Join(r.terms.remote, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(r.everything(), "rm -rf /tmp") {
		t.Fatal("the command is in a log or activity line")
	}
	r.want(r.do(r.web, "POST", env+"/terminal", map[string]any{"service": "web", "command": slices.Repeat([]string{"x"}, 65)}), http.StatusBadRequest)
	r.s.Terminals = nil
	r.want(r.do(r.web, "POST", env+"/terminal", map[string]any{"service": "web"}), http.StatusNotImplemented)
}

func TestSavedCommands(t *testing.T) {
	r := newRig(t)
	path := "/v1/apps/shop/settings/commands"
	w := r.do(r.socket, "GET", path, nil)
	r.want(w, http.StatusOK)
	if got := decodeAs[Commands](t, w); len(got.Commands) != 0 {
		t.Fatalf("got %+v", got)
	}
	cs := []SavedCommand{{Name: "Migrate", Service: "web", Command: []string{"php", "artisan", "migrate"}},
		{Name: "Clear cache", Service: "web", Command: []string{"php", "artisan", "cache:clear"}}}
	r.want(r.do(r.socket, "PUT", path, Commands{cs}), http.StatusOK)
	w = r.do(r.socket, "GET", path, nil)
	if got := decodeAs[Commands](t, w); !slices.EqualFunc(got.Commands, cs, func(a, b SavedCommand) bool {
		return a.Name == b.Name && a.Service == b.Service && slices.Equal(a.Command, b.Command)
	}) {
		t.Fatalf("got %+v", got)
	}
	for _, bad := range [][]SavedCommand{
		{{Name: "x", Service: "nope", Command: []string{"ls"}}},
		{{Name: "", Service: "web", Command: []string{"ls"}}},
		{{Name: "x", Service: "web"}},
		{{Name: "x", Service: "web", Command: []string{"ls"}}, {Name: "X", Service: "web", Command: []string{"ls"}}},
	} {
		r.want(r.do(r.socket, "PUT", path, Commands{bad}), http.StatusBadRequest)
	}
	r.want(r.do(r.socket, "GET", "/v1/apps/blog/settings/commands", nil), http.StatusNotFound)
}

func TestResources(t *testing.T) {
	r := newRig(t)
	r.host.answer("docker stats", `{"ID":"`+cid(1)+`","CPUPerc":"12.50%","MemUsage":"64MiB / 1GiB"}`+"\n"+
		`{"ID":"`+cid(2)+`","CPUPerc":"0.00%","MemUsage":"1.5GiB / 7.6GiB"}`+"\n")
	w := r.do(r.web, "GET", env+"/resources", nil)
	r.want(w, http.StatusOK)
	got := decodeAs[Resources](t, w)
	if len(got.Containers) != 2 || got.Containers[1].Memory != 64<<20 || got.Containers[1].MemoryLimit != 1<<30 || got.Containers[1].CPU != 12.5 ||
		got.Containers[0].Memory != 3<<29 {
		t.Fatalf("got %+v", got)
	}
	if bytesOf("512kB") != 512000 || bytesOf("0B") != 0 || bytesOf("junk") != 0 {
		t.Fatal("bytesOf")
	}
}

// Logs: lines in events with the last time as id; a reconnect asks Docker
// for what came after it; a long line is cut.
func TestLogs(t *testing.T) {
	r := newRig(t)
	r.host.stream = "2026-12-29T10:00:00Z one\n2026-12-29T10:00:01Z " + strings.Repeat("a", maxLine+10) + "\n"
	w := r.do(r.web, "GET", env+"/logs?service=web", nil)
	r.want(w, http.StatusOK)
	if w.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatal(w.Header())
	}
	b := w.Body.String()
	if !strings.Contains(b, "event: start\ndata: {\"name\":\"shop_production_web_v1\",\"state\":\"running\"}") ||
		!strings.Contains(b, "id: 2026-12-29T10:00:01Z") || !strings.Contains(b, `"cut":true`) {
		t.Fatalf("stream: %.400s", b)
	}
	req := httptest.NewRequest("GET", env+"/logs?service=web", nil)
	req.Header.Set("Last-Event-ID", "2026-12-29T10:00:00Z")
	w = httptest.NewRecorder()
	r.web.ServeHTTP(w, req)
	r.want(w, http.StatusOK)
	calls := r.host.ran("sh -c")
	last := calls[len(calls)-1]
	if !slices.Equal(last[4:], []string{"1000", "2026-12-29T10:00:00Z", cid(1), heartbeat}) {
		t.Fatalf("argv %q", last)
	}
	if strings.Contains(w.Body.String(), `"one"`) {
		t.Fatal("a line seen before came again")
	}
	r.want(r.do(r.web, "GET", env+"/logs", nil), http.StatusBadRequest)
	r.want(r.do(r.web, "GET", env+"/logs?service=nope", nil), http.StatusNotFound)
}

// The host does not answer: a clear error, nothing of the link's own text.
func TestHostDown(t *testing.T) {
	r := newRig(t)
	r.host.on("docker ps", func([]string) ([]byte, error) { return nil, errors.New("ssh: secret-ish detail " + secretValue) })
	w := r.do(r.web, "GET", env+"/resources", nil)
	r.want(w, http.StatusBadGateway)
	if strings.Contains(r.everything(), secretValue) {
		t.Fatal("the link's error text got out")
	}
	r.want(r.do(r.web, "GET", "/v1/apps/nope/environments/production/variables", nil), http.StatusNotFound)
	r.want(r.do(r.web, "GET", "/v1/apps/Bad_Name/environments/production/variables", nil), http.StatusNotFound)
}

// The routes live in one ServeMux with every other part's routes of
// apps-api section 1 (A/commands moved, see CommandsPath).
func TestRoutesFitTogether(t *testing.T) {
	others := []string{
		"GET /v1/apps", "POST /v1/apps/check", "POST /v1/apps", "GET /v1/apps/{app}", "PATCH /v1/apps/{app}", "DELETE /v1/apps/{app}",
		"POST /v1/apps/{app}/environments", "PATCH /v1/apps/{app}/environments/{env}", "DELETE /v1/apps/{app}/environments/{env}",
		"POST /v1/apps/{app}/environments/{env}/stop", "POST /v1/apps/{app}/environments/{env}/start",
		"GET /v1/apps/{app}/environments/{env}/versions", "GET /v1/apps/{app}/environments/{env}/versions/{n}",
		"POST /v1/apps/{app}/environments/{env}/plan", "POST /v1/apps/{app}/environments/{env}/deployments",
		"GET /v1/apps/deployments", "GET /v1/apps/deployments/{id}", "GET /v1/apps/deployments/{id}/log", "POST /v1/apps/deployments/{id}/stop",
		"GET /v1/apps/hosts", "POST /v1/apps/hosts/{host}/check", "POST /v1/apps/hosts/{host}", "DELETE /v1/apps/hosts/{host}",
		"GET /v1/apps/domains", "POST /v1/apps/{app}/environments/{env}/domains", "POST /v1/apps/{app}/environments/{env}/domains/{name}/check",
		"PUT /v1/apps/{app}/environments/{env}/domains/{name}/password", "DELETE /v1/apps/{app}/environments/{env}/domains/{name}",
		"GET /v1/apps/templates", "GET /v1/apps/templates/{name}", "POST /v1/apps/{app}/environments/{env}/save-template",
		"GET /v1/apps/{app}/environments/{env}/databases", "POST /v1/apps/{app}/environments/{env}/databases/{service}/link",
		"POST /v1/apps/{app}/environments/{env}/databases/{service}/restore", "POST /v1/apps/{app}/environments/{env}/databases/{service}/restore/{id}/swap",
		"POST /v1/apps/{app}/environments/{env}/fill-from/{from}", "GET /v1/apps/code/gh/repos", "POST /v1/apps/code/folder/check",
		"GET /v1/apps/github", "POST /v1/apps/github/manifest", "GET /v1/apps/github/callback", "GET /v1/apps/github/repos",
		"PUT /v1/apps/{app}/source", "POST /v1/apps/registry-logins", "DELETE /v1/apps/registry-logins/{id}",
		"GET /v1/apps/builds/{id}", "GET /v1/apps/builds/{id}/log", "POST /v1/apps/builds/{id}/cancel",
	}
	// Pairwise: other parts' clashes among themselves are theirs.
	try := func(a, b string) (err any) {
		defer func() { err = recover() }()
		mux := http.NewServeMux()
		mux.HandleFunc(a, func(http.ResponseWriter, *http.Request) {})
		mux.HandleFunc(b, func(http.ResponseWriter, *http.Request) {})
		return nil
	}
	mine := (&Service{}).Routes()
	for i, rt := range mine {
		if rt.SocketOnly {
			t.Errorf("%s is socket only", rt.Pattern)
		}
		_, path, _ := strings.Cut(rt.Pattern, " ")
		if !strings.HasPrefix(path, "/v1/apps/{app}/") {
			t.Errorf("%s adds a literal segment under /v1/apps/", rt.Pattern)
		}
		for _, p := range others {
			if err := try(rt.Pattern, p); err != nil {
				t.Error(err)
			}
		}
		for _, o := range mine[i+1:] {
			if err := try(rt.Pattern, o.Pattern); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestQuote(t *testing.T) {
	if got := Quote([]string{"a b", "it's", "$HOME", ""}); got != `'a b' 'it'\''s' '$HOME' ''` {
		t.Fatal(got)
	}
}

// The sweep deletes only what this database listed as gone; an entry with
// no row that it did not list (another workspace's) stays.
func TestSweep(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	inst := r.inst()
	listed := apps.EnvSecretID(inst, r.envID+99, 1)
	other := []string{apps.EnvSecretID(inst, r.envID+98, 1), apps.EnvSecretID("another0installation", 1, 1), "ssh-key:1"}
	for _, id := range append([]string{listed}, other...) {
		if err := r.st.Secrets.Put(id, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.st.DB.ExecContext(ctx, `INSERT INTO apps_secrets_gone (id) VALUES (?)`, listed); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	ids, _ := r.st.Secrets.List()
	slices.Sort(other)
	if !slices.Equal(ids, other) {
		t.Fatalf("left %v, want %v", ids, other)
	}
	if gone, _ := r.st.GoneSecrets(ctx); len(gone) != 0 {
		t.Fatalf("still listed: %v", gone)
	}
}

// Started after the apps service, it takes the record from it; without a
// way to reach hosts, host routes say so.
func TestStartFromApps(t *testing.T) {
	r := newRig(t)
	s := &Service{DB: r.st.DB}
	if _, err := s.Start(context.Background(), fakeDaemonHost{}); err == nil {
		t.Fatal("started without a record")
	}
	r.s.Link = nil
	r.want(r.do(r.web, "GET", env+"/resources", nil), http.StatusServiceUnavailable)
}

// quietHost streams nothing until its context is done.
type quietHost struct{ *fakeHost }

func (quietHost) Stream(ctx context.Context, _ []string, _ io.Writer) error {
	<-ctx.Done()
	return ctx.Err()
}

// An open log ends when the daemon stops (review 118, point 8).
func TestLogEndsWhenDaemonCloses(t *testing.T) {
	r := newRig(t)
	closing := make(chan struct{})
	r.s.closing = closing
	r.s.Link = func(context.Context, string) (Host, error) { return quietHost{r.host}, nil }
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		r.web.ServeHTTP(w, httptest.NewRequest("GET", env+"/logs?service=web", nil))
		done <- w.Code
	}()
	time.Sleep(100 * time.Millisecond)
	close(closing)
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Fatal(code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the log did not end when the daemon closed")
	}
}

// Restart takes the host's lock as deployments do and does not wait: a
// deployment there, or another owner, is a 409 and nothing restarts.
func TestRestartLock(t *testing.T) {
	for answer, code := range map[string]int{"ferrybox:busy": http.StatusConflict, "ferrybox:owner": http.StatusConflict,
		"ferrybox:noroot": http.StatusBadGateway, "ferrybox:failed": http.StatusBadGateway, "": http.StatusBadGateway} {
		r := newRig(t)
		r.host.answer("sh -c "+restartScript, answer+"\n")
		w := r.do(r.web, "POST", env+"/services/web/restart", nil)
		r.want(w, code)
		if answer == "ferrybox:busy" && !strings.Contains(w.Body.String(), `"deploying"`) {
			t.Fatalf("busy: %s", w.Body)
		}
	}
	if !strings.Contains(restartScript, `exec 9>"$top/apps/.lock"`) || !strings.Contains(restartScript, "flock -n 9 || ans busy") {
		t.Fatal("the restart does not take the host's lock as deployments do")
	}
}

// HiderFor is one hider for live logs and deployment logs: the versions
// named count too.
func TestHiderFor(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.want(r.do(r.socket, "PUT", env+"/variables", map[string]any{"revision": 0, "changes": []apps.VariableChange{{Name: "K", Value: "first-" + secretValue, Secret: true}}}), http.StatusOK)
	r.addVersion(1, false)
	r.want(r.do(r.socket, "PUT", env+"/variables", map[string]any{"revision": 1, "changes": []apps.VariableChange{{Name: "K", Value: "second-" + secretValue, Secret: true}}}), http.StatusOK)
	e, _ := r.st.Environment(ctx, "shop", "production")
	h, err := HiderFor(ctx, r.st, e, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.Hide("a first-" + secretValue + " b second-" + secretValue); got != "a "+Hidden+" b "+Hidden {
		t.Fatal(got)
	}
	if _, err := HiderFor(ctx, r.st, e, 9); err == nil {
		t.Fatal("a version not in the record gave a hider")
	}
	if (Hider{}).Hide("x") != "x" {
		t.Fatal("zero Hider")
	}
}
