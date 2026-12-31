package apps_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// NEW: the deployment log hides with a hider of its own, from any offset.
func TestR2BDeploymentLog(t *testing.T) {
	w := newWalk(t)
	const key = "key-123456-abcdefghij"
	newApp := map[string]any{"name": "shop", "host": "app-1", "source": map[string]any{"kind": "template", "template": "shopkit", "answers": map[string]string{"GREETING": "hello", "API_KEY": key}}}
	var plan apps.Plan
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	newApp["services"] = []map[string]any{{"name": "web", "kind": "web", "port": 8080}, {"name": "db", "kind": "data"}}
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	var dep apps.Deployment
	w.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)
	const E = "/v1/apps/shop/environments/production"
	var vars struct {
		Revision int `json:"revision"`
	}
	set := func(name, value string) {
		w.call("GET", E+"/variables", nil, nil, 200, &vars)
		w.call("PUT", E+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": name, "value": value, "secret": true}}}, unlocked, 200, &vars)
	}
	set("PEM", "BEGIN\nabcdefgh-one\nabcdefgh-two\nEND")
	set("QUOTED", `pa"ss\word-1`)

	log := "  | the app says " + key + "\n  | abcdefgh-one\n  | {\"p\":\"pa\\\"ss\\\\word-1\"}\n"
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
		return []byte("ferrybox:units inactive inactive\nferrybox:state " + string(b) + "\nferrybox:log " + fmt.Sprint(len(log)) + "\n" + log[min(off, len(log)):]), nil
	})
	// All on a page that is not unlocked.
	var part apps.LogPartAnswer
	at := func(off int) string {
		w.call("GET", fmt.Sprintf("/v1/apps/deployments/%d/log?offset=%d", dep.ID, off), nil, nil, 200, &part)
		return part.Text
	}
	whole := at(0)
	t.Logf("offset 0: %q", whole)
	if strings.Contains(whole, key) {
		t.Error("the plain value shows")
	}
	if strings.Contains(whole, "abcdefgh-one") {
		t.Error("a line of a multi-line secret shows")
	}
	if strings.Contains(whole, `word-1`) {
		t.Error("the JSON form shows")
	}
	if s := at(strings.Index(log, key) + 1); strings.Contains(s, key[1:]) {
		t.Errorf("offset one byte into the secret shows the rest: %q", s)
	}
	// The secret is removed: the old log shows it.
	w.call("GET", E+"/variables", nil, nil, 200, &vars)
	w.call("PUT", E+"/variables", map[string]any{"revision": vars.Revision, "changes": []map[string]any{{"name": "API_KEY", "remove": true}}}, unlocked, 200, &vars)
	if strings.Contains(at(0), key) {
		t.Error("after the variable was removed the old log shows its value")
	}
}
