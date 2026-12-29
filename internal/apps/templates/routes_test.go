package templates

import (
	"encoding/json"
	"github.com/Phuzle/ferrybox/internal/apps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutePatterns(t *testing.T) {
	if err := apps.CheckRoutes(Patterns); err != nil {
		t.Fatal(err)
	}
	if got := (&Service{}).Routes(); len(got) != len(Patterns) {
		t.Fatalf("%d routes", len(got))
	}
}

func TestRoutes(t *testing.T) {
	mux := http.NewServeMux()
	NewHandlers(t.TempDir(), fakeStore{version()}).Register(mux)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	w := do("GET", "/v1/apps/templates", "")
	var list struct {
		Templates []Template `json:"templates"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Templates) != len(want) || list.Templates[0].Compose != "" {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/v1/apps/templates/n8n", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"compose"`) {
		t.Fatalf("get: %d", w.Code)
	}
	if w := do("GET", "/v1/apps/templates/nope", ""); w.Code != 404 || !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatalf("nope: %d %s", w.Code, w.Body)
	}
	w = do("POST", "/v1/apps/shop/environments/production/save-template", `{"name":"my-shop","title":"My shop"}`)
	if w.Code != 201 || strings.Contains(w.Body.String(), secretValue) {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if w := do("GET", "/v1/apps/templates", ""); !strings.Contains(w.Body.String(), `"my-shop"`) {
		t.Fatal("the saved template is not listed")
	}
	if w := do("POST", "/v1/apps/shop/environments/production/save-template", `{"name":"n8n","title":"x"}`); w.Code != 400 {
		t.Fatalf("ferrybox's own name: %d", w.Code)
	}
}
