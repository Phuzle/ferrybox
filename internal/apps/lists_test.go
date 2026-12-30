package apps_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// T-116 must 3: no answer of Apps has null where a list goes. Every GET of
// a walked app, a refused plan and errors: a null is only allowed for a
// field that is one thing or none.
func TestNoNullLists(t *testing.T) {
	w := newWalk(t)
	revShop(t, w)
	one := []string{"to", "from_version", "deployment", "container", "expires", "known", "checked"}
	var nulls []string
	var look func(path string, v any)
	look = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				if e == nil && !slices.Contains(one, k) {
					nulls = append(nulls, path+"."+k)
				}
				look(path+"."+k, e)
			}
		case []any:
			for i, e := range x {
				look(fmt.Sprintf("%s[%d]", path, i), e)
			}
		}
	}
	check := func(what string, code int, body string) {
		var v any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Errorf("%s: %d not JSON: %.200s", what, code, body)
			return
		}
		look(what, v)
	}
	refused := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"API_KEY": "key-123456"}}}
	c, b := w.raw("POST", "/v1/apps/check", refused)
	check("refused check", c, b)
	var p apps.Plan
	_ = json.Unmarshal([]byte(b), &p)
	if p.Refused == "" || !strings.Contains(b, `"services": []`) {
		t.Errorf("a refused plan: %d %s", c, b)
	}
	for _, path := range []string{"/v1/apps", "/v1/apps/shop", "/v1/apps/hosts", "/v1/apps/domains", "/v1/apps/templates", "/v1/apps/commands",
		revE + "/variables", revE + "/variables/history", revE + "/versions", revE + "/databases", revE + "/databases/db/restores",
		revE + "/resources", revE + "/deployments", "/v1/apps/deployments/1", "/v1/apps/deployments/1/log", "/v1/apps/nothing"} {
		c, b := w.raw("GET", path, nil)
		if c == http.StatusMethodNotAllowed {
			continue
		}
		check("GET "+path, c, b)
	}
	c, b = w.raw("POST", revE+"/plan", map[string]any{})
	check("plan", c, b)
	if len(nulls) > 0 {
		t.Errorf("null where a list goes:\n%s", strings.Join(nulls, "\n"))
	}
}
