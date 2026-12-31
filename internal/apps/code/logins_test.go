package code

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
)

const goodToken = "made-up-token-1"

// host stands in for the daemon that starts the services.
type host struct {
	dir string
	db  *db.DB
	log *slog.Logger
}

func (h host) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.dir} }
func (h host) DB() *db.DB                  { return h.db }
func (h host) Logger() *slog.Logger        { return h.log }

// backend is what the API needs besides the routes; no test asks it.
type backend struct{ api.Backend }

// rig is the part in a daemon of its own: its real routes on the dashboard's
// handler, an in-memory secret store, a registry with a password.
type rig struct {
	t       *testing.T
	apps    *apps.Daemon
	svc     *Service
	secrets store.Store
	http    http.Handler
	open    bool // the page is unlocked
	posted  []notify.Event
	log     *bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, secrets: store.NewMemory(), open: true, log: &bytes.Buffer{}}
	reg := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if u, p, _ := q.BasicAuth(); u != "ana" || p != goodToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			http.Error(w, "auth", http.StatusUnauthorized)
		}
	}))
	t.Cleanup(reg.Close)
	dir := t.TempDir()
	d, err := db.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	r.apps = &apps.Daemon{
		OpenSecrets: func(string) (store.Store, error) { return r.secrets, nil },
		Registry:    &apps.Registry{HTTP: reg.Client(), Base: map[string]string{"registry.example.test": reg.URL}},
		Links:       func(string) apps.HostLink { return nil },
	}
	r.svc = New(r.apps, nil)
	r.svc.quiet = true // the test looks at the end dates itself
	r.svc.Unlocked = func(*http.Request) bool { return r.open }
	h := host{dir, d, slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	r.start(r.apps, h)
	r.start(r.svc, h)
	r.http = api.NewHTTPHandler(backend{}, append(r.apps.Routes(), r.svc.Routes()...)...)
	r.svc.Notify = notify.PostFunc(func(_ context.Context, e notify.Event) error {
		r.posted = append(r.posted, e)
		return nil
	})
	return r
}

func (r *rig) start(s daemon.Service, h daemon.Host) {
	r.t.Helper()
	stop, err := s.Start(context.Background(), h)
	if err != nil {
		r.t.Fatal(err)
	}
	if stop != nil {
		r.t.Cleanup(func() { _ = stop(context.Background()) })
	}
}

// call sends body and gives the status and the answer.
func (r *rig) call(method, path string, body any) (int, string) {
	r.t.Helper()
	b, _ := json.Marshal(body)
	q := httptest.NewRequest(method, path, bytes.NewReader(b))
	w := httptest.NewRecorder()
	r.http.ServeHTTP(w, q)
	out := &bytes.Buffer{}
	if json.Compact(out, w.Body.Bytes()) != nil {
		return w.Code, w.Body.String()
	}
	return w.Code, out.String()
}

func (r *rig) want(status int, method, path string, body any, has ...string) string {
	r.t.Helper()
	got, out := r.call(method, path, body)
	if got != status {
		r.t.Fatalf("%s %s: %d %s, want %d", method, path, got, out, status)
	}
	for _, h := range has {
		if !strings.Contains(out, h) {
			r.t.Fatalf("%s %s: %s has no %q", method, path, out, h)
		}
	}
	return out
}

func confirmOf(t *testing.T, out string) string {
	t.Helper()
	var a apps.ErrorAnswer
	if err := json.Unmarshal([]byte(out), &a); err != nil || a.Confirm == "" {
		t.Fatalf("no confirm in %s", out)
	}
	return a.Confirm
}

const logins = "/v1/apps/registry-logins"

func TestLogins(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	body := map[string]any{"registry": "https://Registry.example.test/", "username": "ana", "token": goodToken, "expires": "2099-01-31"}
	r.want(200, "GET", logins, nil, `"logins":[]`)

	r.open = false
	r.want(423, "POST", logins, body, `"locked"`)
	r.open = true
	r.want(201, "POST", logins, body, `"registry":"registry.example.test"`, `"state":"ok"`)

	// The token is in the secret store and nowhere else: not in an answer,
	// the database or the log.
	inst, _ := r.apps.Store().Installation(ctx)
	if b, err := r.secrets.Get(LoginSecretID(inst, 1)); err != nil || string(b) != goodToken {
		t.Fatalf("the secret store has no token: %v", err)
	}
	if l, ok, err := r.svc.Login(ctx, "registry.example.test"); err != nil || !ok || l.Password != goodToken {
		t.Fatalf("Login: %v %v", ok, err)
	}
	if _, ok, err := r.svc.Login(ctx, "other.example.test"); ok || err != nil {
		t.Fatalf("a login for another registry: %v %v", ok, err)
	}
	all := r.want(200, "GET", logins, nil)
	all += dump(t, r.apps.Store()) + r.log.String()
	if strings.Contains(all, goodToken) {
		t.Fatal("the token shows")
	}

	// Another one for the same registry: only when asked to, and then the
	// old token goes.
	r.want(409, "POST", logins, body, `"exists"`)
	body["replace"] = true
	r.want(201, "POST", logins, body, `"id":2`)
	if _, err := r.secrets.Get(LoginSecretID(inst, 1)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the old token stays: %v", err)
	}

	// Removed after a yes; the token goes with it.
	out := r.want(409, "DELETE", logins+"/2", nil, `"confirm_needed"`)
	r.want(409, "DELETE", logins+"/2?confirm=wrong", nil, `"confirm_stale"`)
	out = r.want(409, "DELETE", logins+"/2", nil)
	r.want(204, "DELETE", logins+"/2?confirm="+confirmOf(t, out), nil)
	if _, err := r.secrets.Get(LoginSecretID(inst, 2)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the token stays: %v", err)
	}
	r.want(404, "DELETE", logins+"/2", nil)
	if _, ok, _ := r.svc.Login(ctx, "registry.example.test"); ok {
		t.Error("a login that was removed is given")
	}
}

func TestLoginRefused(t *testing.T) {
	r := newRig(t)
	body := func(k, v string) map[string]any {
		m := map[string]any{"registry": "registry.example.test", "username": "ana", "token": goodToken}
		m[k] = v
		return m
	}
	for _, c := range []struct {
		status int
		body   map[string]any
		code   string
	}{
		{400, body("token", "another-made-up"), "login_refused"},
		{400, body("registry", "-o"), "bad_request"},
		{400, body("username", "a:b"), "bad_request"},
		{400, body("username", ""), "bad_request"},
		{400, body("token", "a\nb"), "bad_request"},
		{400, body("expires", "soon"), "bad_request"},
		{400, body("expires", "2020-01-01"), "bad_request"},
		{400, body("tokn", "typo-made-up"), "bad_request"},
	} {
		out := r.want(c.status, "POST", logins, c.body, c.code)
		for _, k := range []string{"token", "tokn"} {
			if v, _ := c.body[k].(string); v != "" && strings.Contains(out, v) {
				t.Errorf("the answer repeats the token: %s", out)
			}
		}
	}
	r.want(200, "GET", logins, nil, `"logins":[]`)

	// A secret store that takes nothing leaves no record.
	r.apps.Store().Secrets = noStore{}
	r.want(500, "POST", logins, body("username", "ana"))
	r.want(200, "GET", logins, nil, `"logins":[]`)
}

type noStore struct{ store.Store }

func (noStore) Put(string, []byte) error { return errors.New("closed") }

// 14 days before the end, and at the end: once each.
func TestLoginEnds(t *testing.T) {
	r := newRig(t)
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	r.svc.Now = func() time.Time { return at }
	r.want(201, "POST", logins, map[string]any{"registry": "registry.example.test", "username": "ana", "token": goodToken, "expires": "2026-03-31"})
	for _, c := range []struct {
		day, state string
		alerts     int
	}{{"2026-03-17", "ok", 0}, {"2026-03-18", "soon", 1}, {"2026-03-20", "soon", 1}, {"2026-03-31", "soon", 1}, {"2026-04-01", "ended", 2}, {"2026-04-02", "ended", 2}} {
		at, _ = time.Parse(time.DateOnly, c.day)
		at = at.Add(12 * time.Hour)
		if err := r.svc.tellEnds(context.Background()); err != nil {
			t.Fatal(err)
		}
		r.want(200, "GET", logins, nil, fmt.Sprintf(`"state":%q`, c.state))
		if len(r.posted) != c.alerts {
			t.Fatalf("%s: %d alerts, want %d", c.day, len(r.posted), c.alerts)
		}
	}
	for _, e := range r.posted {
		if e.Kind != notify.AppsLoginExpiring || e.Key != "login:1" || !strings.Contains(e.Title, "registry.example.test") || strings.Contains(e.Title+e.Body, goodToken) {
			t.Errorf("%+v", e)
		}
	}
}

// dump gives every text of every table.
func dump(t *testing.T, st *apps.Store) string {
	t.Helper()
	rows, err := st.DB.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	var b strings.Builder
	for _, n := range names {
		rows, err := st.DB.Query(`SELECT * FROM "` + n + `"`)
		if err != nil {
			continue
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			v := make([]any, len(cols))
			for i := range v {
				v[i] = new(any)
			}
			_ = rows.Scan(v...)
			for _, x := range v {
				fmt.Fprintf(&b, "%s ", *x.(*any))
			}
		}
		rows.Close()
	}
	return b.String()
}
