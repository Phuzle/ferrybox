package apps_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
)

// A domain that checks out while a deployment is being launched is marked
// "not loaded": the deployment's site was made before. Its live end must
// leave that mark, and take away one from before the site was made.
func TestLiveKeepsNotLoadedOfTheLaunch(t *testing.T) {
	const old, late = "Caddy did not answer.", "two.example.test checks out, but was not loaded yet."
	var w *walk
	var during atomic.Bool
	w = newR3aWalk(t, &caddyRun{}, func(h *appstest.Host) apps.HostLink {
		return hookLink{h, func(script string) {
			if during.Load() && strings.Contains(script, "ans nosystemd") {
				if err := w.d.Store().SetProxyError(context.Background(), r3aEnvID(w), late); err != nil {
					t.Error(err)
				}
			}
		}}
	})
	r3aNew(w)
	mark := func() string {
		time.Sleep(300 * time.Millisecond) // the end is saved first, the mark after it
		e, err := w.d.Store().Environment(context.Background(), "shop", "production")
		if err != nil {
			t.Fatal(err)
		}
		return e.ProxyError
	}
	deploy := func(value string, revision int) {
		t.Helper()
		w.call("PUT", r3aEnv+"/variables", map[string]any{"revision": revision, "changes": []map[string]any{{"name": "GREETING", "value": value}}}, nil, 200, nil)
		var plan apps.Plan
		var dep apps.Deployment
		w.call("POST", r3aEnv+"/plan", map[string]any{}, nil, 200, &plan)
		w.call("POST", r3aEnv+"/deployments?confirm="+plan.Confirm, nil, nil, 202, &dep)
		w.waitState(dep.ID, apps.StateLive)
	}
	if err := w.d.Store().SetProxyError(context.Background(), r3aEnvID(w), old); err != nil {
		t.Fatal(err)
	}
	deploy("one", 1)
	if m := mark(); m != "" {
		t.Errorf("the mark from before the deployment is still there: %q", m)
	}
	if err := w.d.Store().SetProxyError(context.Background(), r3aEnvID(w), old); err != nil {
		t.Fatal(err)
	}
	during.Store(true)
	deploy("two", 2)
	if m := mark(); m != late {
		t.Errorf("the domain was never loaded, and the mark says %q", m)
	}
}
