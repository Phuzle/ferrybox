package apps_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

const revE = "/v1/apps/shop/environments/production"

func (w *walk) raw(method, path string, body any) (int, string) {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("X-Walk-Unlocked", "yes")
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

func revShop(t *testing.T, w *walk) {
	newApp := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"GREETING": "hello", "API_KEY": "key-123456"}},
		"services": []map[string]any{{"name": "web", "kind": "web", "port": 8080}, {"name": "db", "kind": "data"}},
		"domains":  []map[string]any{{"name": "shop.example.test", "service": "web", "http": true}}}
	var plan apps.Plan
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	var dep apps.Deployment
	w.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)
}

func TestRev116KindChange(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	c, b := w.raw("PATCH", "/v1/apps/shop", map[string]any{"services": []map[string]any{{"name": "db", "kind": "worker", "parallel": true}}})
	t.Logf("patch: %d %s", c, b)
	if c != http.StatusConflict || !strings.Contains(b, "kind_fixed") {
		t.Errorf("data to worker after the first version: %d %s", c, b)
	}
	c, b = w.raw("POST", revE+"/plan", map[string]any{})
	var p apps.Plan
	_ = json.Unmarshal([]byte(b), &p)
	t.Logf("plan %d refused=%q warnings=%q changes=%+v", c, p.Refused, p.Warnings, p.Services)
	if p.To != nil {
		t.Logf("version compose: %s\nwritten %v", p.To.Compose, p.To.Written)
	}
	if p.Refused == "" && p.To != nil && strings.Contains(p.To.Compose, "db-data") {
		t.Error("the version file now runs db on the data volume; the data project still runs its own")
	}
}

func TestRev116WebToData(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	c, b := w.raw("PATCH", "/v1/apps/shop", map[string]any{"services": []map[string]any{{"name": "web", "kind": "data"}, {"name": "db", "kind": "worker"}}})
	t.Logf("patch: %d %s", c, b)
	if c != http.StatusConflict || !strings.Contains(b, "kind_fixed") {
		t.Errorf("web to data after the first version: %d %s", c, b)
	}
	c, b = w.raw("POST", revE+"/plan", map[string]any{})
	t.Logf("plan: %d %s", c, b)
	c, b = w.raw("PATCH", "/v1/apps/shop", map[string]any{"title": strings.Repeat("x\n", 5000)})
	t.Logf("long title: %d %d bytes", c, len(b))
	if c != http.StatusBadRequest {
		t.Errorf("a title of 10000 bytes: %d", c)
	}
}

func TestRev116RefusedPlan(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	n := map[string]any{"name": "two", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"API_KEY": "key-123456"}},
		"domains": []map[string]any{{"name": "shop.example.test", "service": "web", "http": true}}}
	c, b := w.raw("POST", "/v1/apps/check", n)
	t.Logf("domain taken: %d %s", c, b)
	delete(n, "domains")
	for _, sv := range [][]map[string]any{
		{{"name": "web", "kind": "web", "port": 99999}, {"name": "db", "kind": "data"}},
		{{"name": "web", "kind": "banana", "port": 80}, {"name": "db", "kind": "data"}},
		{{"name": "web", "kind": "web", "port": 80}},
	} {
		n["services"] = sv
		c, b := w.raw("POST", "/v1/apps/check", n)
		var p apps.Plan
		_ = json.Unmarshal([]byte(b), &p)
		sv := "nil"
		if p.To != nil {
			sv = fmt.Sprintf("%+v", p.To.Services)
		}
		t.Logf("%v: %d refused=%q %s", n["services"], c, p.Refused, sv)
		if p.Refused == "" {
			t.Errorf("%v is not refused", n["services"])
		}
	}
	n["name"], n["title"] = "shop", ""
	c, b = w.raw("POST", "/v1/apps/check", n)
	t.Logf("name taken: %d %s", c, b)
	// An app whose template is changed, then list.
	c, b = w.raw("GET", "/v1/apps/shop", nil)
	t.Logf("app: %s", b)
	for _, p := range []string{"/v1/apps/hosts", "/v1/apps/domains", revE + "/variables", revE + "/variables/history", revE + "/versions", revE + "/databases", revE + "/databases/db/restores", revE + "/resources", "/v1/apps/deployments/1", revE + "/deployments", "/v1/apps/commands"} {
		c, b = w.raw("GET", p, nil)
		if len(b) > 1800 {
			b = b[:1800]
		}
		t.Logf("GET %s: %d %s", p, c, b)
	}
}

func TestRev116Delete(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	var e apps.ErrorAnswer
	// The full name is not a volume of the app: 400, not skipped.
	w.call("DELETE", "/v1/apps/shop?volume=shop_production_db-data", nil, unlocked, 400, &e)
	if !strings.Contains(e.Error, "db-data") {
		t.Errorf("the 400 does not name the short name: %q", e.Error)
	}
	path := "/v1/apps/shop?volume=db-data"
	w.call("DELETE", path, nil, unlocked, 409, &e)
	n := len(w.host.Calls())
	w.call("DELETE", path+"&confirm="+e.Confirm, nil, unlocked, 204, nil)
	removed := false
	for _, c := range w.host.Calls()[n:] {
		if len(c) > 2 {
			for l := range strings.Lines(c[2]) {
				if strings.Contains(l, "db-data") || strings.Contains(l, "docker volume") {
					t.Log(strings.TrimSpace(l))
				}
				if strings.Contains(l, "db-data") {
					removed = true
				}
			}
		}
	}
	if !removed {
		t.Error("the delete's script does not name the volume")
	}
}

func TestRev116DeleteDown(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	w.host.SetDown(true)
	c, b := w.raw("DELETE", "/v1/apps/shop?volume=db-data", nil)
	t.Logf("%d %s", c, b)
	var e apps.ErrorAnswer
	_ = json.Unmarshal([]byte(b), &e)
	if c != http.StatusConflict || !e.Forget || len(e.Stays) == 0 || e.Confirm == "" {
		t.Fatalf("host away: the answer must say forget and what stays: %d %s", c, b)
	}
}

func TestRev116Stop(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	var e apps.ErrorAnswer
	w.call("POST", revE+"/stop", nil, unlocked, 409, &e)
	c, b := w.raw("POST", revE+"/stop?confirm="+e.Confirm, nil)
	t.Logf("stop %d %q", c, b)
	c, b = w.raw("GET", "/v1/apps/shop", nil)
	var a apps.App
	_ = json.Unmarshal([]byte(b), &a)
	t.Logf("after stop: current %d deployment %+v", a.Environments[0].Current, a.Environments[0].Deployment)
}

type noSet struct{ store.Store }

func (noSet) Put(string, []byte) error { return errors.New("the store is locked") }

func TestRev116HalfMade(t *testing.T) {
	w := newWalk(t)
	n := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"API_KEY": "key-123456"}}}
	var p apps.Plan
	w.call("POST", "/v1/apps/check", n, unlocked, 200, &p)
	old := w.d.Store().Secrets
	w.d.Store().Secrets = noSet{old}
	c, b := w.raw("POST", "/v1/apps?confirm="+p.Confirm, n)
	t.Logf("create: %d %s", c, b)
	w.d.Store().Secrets = old
	// All or nothing: the name is free again, and nothing of it is left.
	w.call("GET", "/v1/apps/shop", nil, nil, 404, nil)
	c, b = w.raw("POST", "/v1/apps/check", n)
	t.Logf("again: %d %s", c, b)
	_ = json.Unmarshal([]byte(b), &p)
	if c != 200 || p.Refused != "" {
		t.Fatalf("the name is not free again: %d %s", c, b)
	}
	w.call("POST", "/v1/apps?confirm="+p.Confirm, n, unlocked, 202, nil)
	c, b = w.raw("GET", revE+"/variables", nil)
	t.Logf("variables: %d %s", c, b)
	c, b = w.raw("POST", revE+"/plan", map[string]any{})
	_ = json.Unmarshal([]byte(b), &p)
	t.Logf("a later deploy: %d refused=%q warnings=%q confirm=%v", c, p.Refused, p.Warnings, p.Confirm != "")
}

func TestRev116WebToDataDeploy(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	w.raw("PATCH", "/v1/apps/shop", map[string]any{"services": []map[string]any{{"name": "web", "kind": "data"}, {"name": "db", "kind": "worker"}}})
	var p apps.Plan
	w.call("POST", revE+"/plan", map[string]any{}, nil, 200, &p)
	c, b := w.raw("POST", revE+"/deployments?confirm="+p.Confirm, nil)
	t.Logf("deploy: %d %s", c, b)
	var dep apps.Deployment
	_ = json.Unmarshal([]byte(b), &dep)
	waitFor(t, "the end", func() bool {
		w.call("GET", fmt.Sprintf("/v1/apps/deployments/%d", dep.ID), nil, nil, 200, &dep)
		return apps.IsEnd(dep.State)
	})
	t.Logf("ended %s %s %s", dep.State, dep.Code, dep.Error)
}

// T-116 should 11: a variable no service of the file reads is said.
func TestRev116UnusedVariable(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	var vars struct {
		Revision int `json:"revision"`
	}
	w.call("GET", revE+"/variables", nil, nil, 200, &vars)
	w.call("PUT", revE+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": "EXTRA", "value": "x"}}}, unlocked, 200, &vars)
	var p apps.Plan
	w.call("POST", revE+"/plan", map[string]any{}, nil, 200, &p)
	if !slices.ContainsFunc(p.Warnings, func(s string) bool { return strings.Contains(s, "EXTRA") }) {
		t.Errorf("no word on EXTRA: %q", p.Warnings)
	}
}
