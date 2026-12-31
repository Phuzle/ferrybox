package apps_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
)

// The lead's: Take on a real host with a real Caddy, with a site it refuses.
func TestLeadRealTake(t *testing.T) {
	name := os.Getenv("FERRYBOX_APPS_TEST_SERVER")
	if name == "" {
		t.Skip("no server")
	}
	r := newRealWalk(t, name)
	r.start()
	var hc proxy.HostCheck
	r.call("POST", "/v1/apps/hosts/walk-1/check", nil, nil, 200, &hc)
	var job proxy.Job
	r.call("POST", "/v1/apps/hosts/walk-1/on?confirm="+hc.Confirm, nil, nil, 202, &job)
	r.waitHost(true)
	app := map[string]any{"name": "shop", "host": "walk-1",
		"source":   map[string]any{"kind": "template", "template": "walkshop", "answers": map[string]string{"GREETING": "hello"}},
		"services": []map[string]any{{"name": "web", "kind": "web", "port": 80}, {"name": "db", "kind": "data"}},
		"domains":  []map[string]any{{"name": "shop.walk.test", "service": "web", "http": true}},
	}
	var p apps.Plan
	r.call("POST", "/v1/apps/check", app, unlocked, 200, &p)
	var d apps.Deployment
	r.call("POST", "/v1/apps?confirm="+p.Confirm, app, unlocked, 202, &d)
	r.waitState(d.ID, apps.StateLive, 5*time.Minute)
	r.waitUntil("the site", time.Minute, func() bool { return strings.Contains(r.site(), "Name: hello") })

	const file = "/opt/ferrybox/caddy/sites/shop.production.caddy"
	before := r.exec("cat " + file)
	var owner apps.Owner
	if err := json.Unmarshal([]byte(r.exec("cat /opt/ferrybox/owner")), &owner); err != nil {
		t.Fatal(err)
	}
	remote := r.remote
	op := apps.EnvOp{App: "shop", Environment: "production", Owner: owner}
	take := func(site string) bool {
		t.Helper()
		loaded, err := op.Adopt(context.Background(), apps.SSHRunner{Remote: remote}, "walk-1", 1, []byte(site), true)
		if err != nil {
			t.Fatalf("take: %v", err)
		}
		return loaded
	}
	if take("shop.walk.test:80 {\n\tno_such_directive\n}\n") {
		t.Error("Caddy took a broken site")
	}
	if now := r.exec("cat " + file); now != before {
		t.Errorf("the refused site stays: %q", now)
	}
	if left := r.exec("ls -a /opt/ferrybox/caddy/sites"); strings.Contains(left, ".was") || strings.Contains(left, ".new") {
		t.Errorf("left over: %s", left)
	}
	if !strings.Contains(r.site(), "Name: hello") {
		t.Errorf("does not serve: %q", r.site())
	}
	// A good one after it, with quotes and a $ as a hash has.
	good := strings.Replace(before, "{\n", "{\n\theader X-Lead `$2a$14$it's`\n", 1)
	if !take(good) {
		t.Error("a good site was not loaded")
	}
	if now := r.exec("cat " + file); now != good {
		t.Errorf("the site is not what was sent: %q", now)
	}
	if h := r.exec("curl -s -i -m 5 -H 'Host: shop.walk.test' http://127.0.0.1/"); !strings.Contains(h, "$2a$14$it's") {
		t.Errorf("the good site is not in use: %s", h)
	}
	var ask apps.ErrorAnswer
	r.call("DELETE", "/v1/apps/shop?volume=db-data", nil, nil, 409, &ask)
	r.call("DELETE", "/v1/apps/shop?volume=db-data&confirm="+ask.Confirm, nil, nil, 204, nil)
	r.call("DELETE", "/v1/apps/hosts/walk-1", nil, nil, 409, &ask)
	r.call("DELETE", "/v1/apps/hosts/walk-1?confirm="+ask.Confirm, nil, nil, 202, &job)
	r.waitHost(false)
}
