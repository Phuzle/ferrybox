package apps_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

func TestR4CDomainForms(t *testing.T) {
	for _, form := range []string{"${FERRYBOX_DOMAIN}", "${FERRYBOX_DOMAIN:?set a domain}", "${FERRYBOX_DOMAIN:-fallback.test}", "$FERRYBOX_DOMAIN", "$${FERRYBOX_DOMAIN}"} {
		w := newWalk(t)
		compose := fmt.Sprintf(`{"services":{"web":{"image":"registry.example.com/example/web:2","expose":["80"],"environment":{"H":%q}}}}`, form)
		c, b := w.raw("POST", "/v1/apps/check", map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "compose", "compose": compose},
			"services": []map[string]any{{"name": "web", "kind": "web", "port": 80}}, "domains": []map[string]any{{"name": "shop.example.test", "service": "web"}}})
		var p apps.Plan
		_ = json.Unmarshal([]byte(b), &p)
		h := ""
		if p.To != nil {
			for _, l := range strings.Split(p.To.Compose, "\n") {
				if strings.Contains(l, `"H"`) {
					h = strings.TrimSpace(l)
				}
			}
		}
		t.Logf("%-36s %d refused=%q missing=%v reads=%v  %s", form, c, p.Refused, p.Missing, p.Reads, h)
		want := `"H": "${FERRYBOX_DOMAIN:-shop.example.test}"`
		if form == "$${FERRYBOX_DOMAIN}" {
			want = `"H": "$${FERRYBOX_DOMAIN}"`
		}
		if c != 200 || p.Refused != "" || !strings.Contains(h, want) {
			t.Errorf("%s: %d %q %s, want %s", form, c, p.Refused, h, want)
		}
	}
}

// An app that has the variable already: what happens to it now?
func TestR4COldVariable(t *testing.T) {
	w := newWalk(t)
	r3shop(t, w)
	var v struct{ Revision int }
	w.call("GET", r3E+"/variables", nil, nil, 200, &v)
	for _, ch := range []map[string]any{{"name": "FERRYBOX_URL", "value": "https://x"}, {"name": "FERRYBOX_URL", "remove": true}} {
		c, b := w.raw("PUT", r3E+"/variables", map[string]any{"revision": v.Revision, "changes": []map[string]any{ch}})
		_ = json.Unmarshal([]byte(b), &v)
		t.Logf("PUT %v: %d %.200s", ch, c, b)
		if set := ch["remove"] == nil; set && c != 400 || !set && c != 200 {
			t.Errorf("PUT %v: %d, want 400 to set and 200 to remove", ch, c)
		}
		c, b = w.raw("POST", r3E+"/plan", map[string]any{})
		var p apps.Plan
		_ = json.Unmarshal([]byte(b), &p)
		t.Logf("plan: %d refused=%q", c, p.Refused)
	}
}
