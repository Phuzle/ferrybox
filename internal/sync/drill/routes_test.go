package drill

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
)

// ask sends a request with the dashboard's session, and decodes the answer.
func (r *rig) ask(status int, method, path, body string) map[string]any {
	r.t.Helper()
	req, _ := http.NewRequest(method, "http://"+r.d.HTTPAddr()+path, strings.NewReader(body))
	resp, err := r.hc.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil || resp.StatusCode != status {
		r.t.Fatalf("%s %s: %d %s (%v), want %d", method, path, resp.StatusCode, b, err, status)
	}
	return out
}

func (r *rig) refused(status int, code, method, path, body string) map[string]any {
	r.t.Helper()
	out := r.ask(status, method, path, body)
	if out["code"] != code || out["error"] == "" {
		r.t.Errorf("%s %s %s: %v, want %s", method, path, body, out, code)
	}
	return out
}

// Every route needs the session, and a write the dashboard's own origin; an
// app's push token opens nothing.
func TestRoutesNeedTheSession(t *testing.T) {
	r := newRig(t)
	r.signIn()
	r.commit("app", "data", src{"files", "folder", map[string][]byte{"a": []byte("a")}})
	token, err := r.s.AddTenant(r.ctx, "pusher")
	if err != nil {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("{tenant}", "app", "{id}", "1")
	for _, route := range r.Routes() {
		if route.SocketOnly {
			t.Errorf("%s is socket-only", route.Pattern)
		}
		method, path, _ := strings.Cut(fill.Replace(route.Pattern), " ")
		do := func(hc *http.Client, base string, h map[string]string) int {
			req, _ := http.NewRequest(method, base+path, strings.NewReader(`{"tenant":"app","often":"each"}`))
			for k, v := range h {
				req.Header.Set(k, v)
			}
			resp, err := hc.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		dash := "http://" + r.d.HTTPAddr()
		if got := do(http.DefaultClient, dash, map[string]string{"Authorization": "Bearer " + token}); got != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", route.Pattern, got)
		}
		if got := do(http.DefaultClient, "http://"+r.Sync.ListenAddr(), map[string]string{"Authorization": "Bearer " + token}); got/100 != 4 {
			t.Errorf("%s on the push address: %d", route.Pattern, got)
		}
		if method == "GET" {
			continue
		}
		for _, h := range []map[string]string{{"Origin": "http://evil.example"}, {"Sec-Fetch-Site": "cross-site"}} {
			if got := do(r.hc, dash, h); got != http.StatusForbidden {
				t.Errorf("%s from %v: %d", route.Pattern, h, got)
			}
		}
	}
	if list, _, _ := r.Tests(r.ctx, "", "", 0, 10); len(list) != 0 {
		t.Errorf("a refused request started %+v", list)
	}
	if apps, _ := r.Apps(r.ctx); apps[0].Often != Off {
		t.Errorf("a refused request set %+v", apps[0])
	}
}

func TestAPI(t *testing.T) {
	r := newRig(t)
	r.signIn()
	const tests = "/v1/sync/tests"
	if out := r.ask(200, "GET", tests, ""); len(out["tests"].([]any)) != 0 || out["next"] != 0.0 {
		t.Errorf("empty: %v", out)
	}
	r.commit("photos", "data", src{"db", "sqlite", map[string][]byte{"photos.db": database(t, rows("photos", 10), "CREATE VIRTUAL TABLE f USING fts5(a)")}})
	for _, c := range []struct {
		status             int
		code, method, path string
		body               string
	}{
		{400, "bad_request", "POST", tests, ``},
		{400, "bad_request", "POST", tests, `{"tenant":"photos","path":"/etc"}`},
		{400, "bad_request", "POST", tests, `{}`},
		{400, "bad_request", "POST", tests, `{"tenant":"photos","job":"data","tag":"../x"}`},
		{404, "not_found", "POST", tests, `{"tenant":"nope"}`},
		{404, "not_found", "POST", tests, `{"tenant":"photos","job":"nope"}`},
		{404, "not_found", "POST", tests, `{"tenant":"photos","job":"data","tag":"t77"}`},
		{404, "not_found", "GET", tests + "/77", ""},
		{404, "not_found", "GET", tests + "/x", ""},
		{404, "not_found", "POST", tests + "/77/cancel", ""},
		{400, "bad_request", "GET", tests + "?limit=201", ""},
		{400, "bad_request", "GET", tests + "?before=x", ""},
		{400, "bad_request", "PUT", "/v1/sync/test-schedules/photos", `{"often":"hourly"}`},
		{404, "not_found", "PUT", "/v1/sync/test-schedules/nope", `{"often":"week"}`},
	} {
		r.refused(c.status, c.code, c.method, c.path, c.body)
	}
	r.set(func() { r.free = 5 })
	if out := r.refused(409, "no_space", "POST", tests, `{"tenant":"photos"}`); out["freeBytes"] != 5.0 || out["needBytes"].(float64) < 6<<30 {
		t.Errorf("no space: %v", out)
	}
	r.set(func() { r.free = 1 << 40 })

	first := r.ask(202, "POST", tests, `{"tenant":"photos","job":"","tag":""}`)["test"].(map[string]any)
	if first["state"] != "running" || first["trigger"] != "manual" || first["tag"] != "t1" || first["progress"] == nil || first["result"] != "" {
		t.Errorf("started: %v", first)
	}
	if _, has := first["ended"]; has {
		t.Error("a running test has an end")
	}
	id := int64(first["id"].(float64))
	r.ended(id)
	got := r.ask(200, "GET", fmt.Sprint(tests, "/", id), "")["test"].(map[string]any)
	db := got["databases"].([]any)[0].(map[string]any)
	table := func(i int) map[string]any { return db["tables"].([]any)[i].(map[string]any) }
	if got["result"] != "passed" || got["progress"] != nil || got["ended"] == nil || table(0)["rows"] != nil || table(0)["note"] == nil || table(1)["rows"] != 10.0 || table(1)["before"] != nil {
		t.Errorf("done: %v", got)
	}
	for _, k := range []string{"steps", "parts", "odd", "problems"} {
		if got[k] == nil {
			t.Errorf("%s is null", k)
		}
	}
	r.refused(409, "not_running", "POST", fmt.Sprint(tests, "/", id, "/cancel"), "")
	list := r.ask(200, "GET", tests+"?tenant=photos&limit=1", "")["tests"].([]any)
	if _, has := list[0].(map[string]any)["databases"]; has || len(list) != 1 {
		t.Errorf("list: %v", list)
	}

	app := r.ask(200, "PUT", "/v1/sync/test-schedules/photos", `{"often":"month"}`)
	if app["often"] != "month" || app["next"] == "" || app["due"] != false || app["last"] == nil {
		t.Errorf("schedule: %v", app)
	}
	all := r.ask(200, "GET", "/v1/sync/test-schedules", "")
	if len(all["apps"].([]any)) != 1 || all["running"] != nil {
		t.Errorf("schedules: %v", all)
	}

	r.Checker = &sqlitecheck.Checker{Program: r.exe, Args: []string{"sleep"}}
	second := r.ask(202, "POST", tests, `{"tenant":"photos"}`)["test"].(map[string]any)
	if out := r.refused(409, "test_running", "POST", tests, `{"tenant":"photos"}`); out["running"].(map[string]any)["id"] != second["id"] {
		t.Errorf("running: %v", out)
	}
	ended := r.ask(200, "POST", fmt.Sprintf("%s/%.0f/cancel", tests, second["id"]), "")["test"].(map[string]any)
	if ended["state"] != "cancelled" {
		t.Errorf("cancelled: %v", ended)
	}
	r.clean()
}
