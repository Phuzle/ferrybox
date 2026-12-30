package apps_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

const r3E = "/v1/apps/shop/environments/production"

func r3shop(t *testing.T, w *walk) apps.Deployment {
	newApp := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"GREETING": "hello", "API_KEY": "key-123456-abcdefghij"}}}
	var plan apps.Plan
	newApp["services"] = []map[string]any{{"name": "web", "kind": "web", "port": 8080}, {"name": "db", "kind": "data"}}
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	var dep apps.Deployment
	w.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)
	return dep
}

func r3log(w *walk, dep apps.Deployment, log *string) {
	w.host.On([]string{"sh", "-c"}, func(argv []string, _ []byte) ([]byte, error) {
		if !strings.Contains(argv[2], "ferrybox:units") {
			return nil, fmt.Errorf("no answer")
		}
		var off int
		for _, l := range strings.Split(argv[2], "\n") {
			if i := strings.Index(l, `[ "$n" -le `); i >= 0 {
				fmt.Sscan(l[i+len(`[ "$n" -le `):], &off)
			}
		}
		m := idRE.FindStringSubmatch(argv[2])
		b, _ := json.Marshal(apps.HostState{Format: apps.HostStateFormat, App: "shop", Environment: "production", Deployment: dep.ID, Run: m[2], State: apps.StateLive})
		s := (*log)[min(off, len(*log)):]
		return []byte("ferrybox:units inactive inactive\nferrybox:state " + string(b) + "\nferrybox:log " + fmt.Sprint(len(*log)) + "\n" + s[:min(len(s), apps.LogPart)]), nil
	})
}

// A line longer than one part, not the first of the log: reading goes on.
func TestR3CLongLine(t *testing.T) {
	w := newWalk(t)
	dep := r3shop(t, w)
	log := "first\n" + strings.Repeat("x", 3*apps.LogPart) + "\nlast\n"
	r3log(w, dep, &log)
	off, all := int64(0), ""
	for i := 0; i < 20; i++ {
		var part apps.LogPartAnswer
		w.call("GET", fmt.Sprintf("/v1/apps/deployments/%d/log?offset=%d", dep.ID, off), nil, nil, 200, &part)
		all += part.Text
		t.Logf("offset %d -> %d done %v text %d bytes", off, part.Offset, part.Done, len(part.Text))
		if part.Done {
			break
		}
		if part.Offset == off {
			t.Fatalf("stuck at offset %d: the rest of the log never shows", off)
		}
		off = part.Offset
	}
	if !strings.Contains(all, "last") {
		t.Error("the end of the log is missing")
	}
}

// Old secret revisions are pruned: is the old deployment's log still readable?
func TestR3CPrunedLog(t *testing.T) {
	w := newWalk(t)
	dep := r3shop(t, w)
	log := "hello\n"
	r3log(w, dep, &log)
	var vars struct{ Revision int }
	w.call("GET", r3E+"/variables", nil, nil, 200, &vars)
	for i := 0; i < 30; i++ {
		w.call("PUT", r3E+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": "API_KEY", "value": fmt.Sprintf("newkey-%d", i), "secret": true}}}, unlocked, 200, &vars)
	}
	// Version 2 with the new values goes live; version 1 leaves the host.
	c, b := w.raw("GET", fmt.Sprintf("/v1/apps/deployments/%d/log", dep.ID), nil)
	t.Logf("log while version 1 is live: %d %s", c, b)
	if c != 200 || !strings.Contains(b, "hello") {
		t.Errorf("the old deployment's log can't be read: %d %s", c, b)
	}
}

// ${FERRYBOX_DOMAIN} of a new app: filled from the domain as typed, before
// it is checked.
func TestR3CDomainAsTyped(t *testing.T) {
	compose := `{"services":{"web":{"image":"registry.example.com/example/web:2","expose":["80"],"environment":{"H":"${FERRYBOX_DOMAIN}","U":"${FERRYBOX_URL}"}}}}`
	for _, name := range []string{"Shop.Example.TEST", `a.test","privileged":true,"x":"`} {
		w := newWalk(t)
		n := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "compose", "compose": compose},
			"services": []map[string]any{{"name": "web", "kind": "web", "port": 80}}, "domains": []map[string]any{{"name": name, "service": "web"}}}
		c, b := w.raw("POST", "/v1/apps/check", n)
		var p apps.Plan
		_ = json.Unmarshal([]byte(b), &p)
		t.Logf("%q: %d refused %q", name, c, p.Refused)
		if p.To != nil {
			t.Logf("compose %s; domains %+v", p.To.Compose, p.Domains)
			if strings.Contains(p.To.Compose, "Shop.Example.TEST") {
				t.Error("the raw spelling goes into the app; the next plan writes another")
			}
		}
	}
}
