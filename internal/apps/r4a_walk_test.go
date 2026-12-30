package apps_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
)

// lostLink loses the answer of a way back's launch: it did start.
type lostLink struct{ apps.HostLink }

func (h lostLink) Run(ctx context.Context, argv []string, in []byte) ([]byte, error) {
	out, err := h.HostLink.Run(ctx, argv, in)
	if len(argv) > 2 && strings.Contains(argv[2], "launched-back-") {
		return nil, fmt.Errorf("%w: connection reset", apps.ErrNoAnswer)
	}
	return out, err
}

// The lock is held over the launch, but when only its answer is lost the
// record stays broken (an end) while the way back runs on the host.
func TestR4aPasswordAfterLostWayBack(t *testing.T) {
	c := &caddyRun{}
	var w *walk
	code := 0
	w = newR3aWalk(t, c, func(h *appstest.Host) apps.HostLink { return lostLink{h} })
	r3aNew(w)
	ctx := context.Background()
	env := r3aEnvID(w)
	v1, err := w.d.Store().Version(ctx, env, 1)
	if err != nil {
		t.Fatal(err)
	}
	v1.ID, v1.Number, v1.Sum, v1.Compose = 0, 2, "", v1.Compose+"\n"
	if v2, err := w.d.Store().AddVersion(ctx, env, v1); err != nil || v2.Number != 2 {
		t.Fatal(v2.Number, err)
	}
	d, err := w.d.Store().AddDeployment(ctx, env, apps.Deployment{Host: "app-1", From: 1, To: 2, State: apps.StateBroken, Code: "back_failed", Steps: []apps.Step{{State: apps.StateSwitching}}})
	if err != nil {
		t.Fatal(err)
	}
	w.try("POST", fmt.Sprintf("/v1/apps/deployments/%d/stop", d.ID), "")
	x, _ := w.d.Store().Deployment(ctx, d.ID)
	code = w.try("PUT", r3aEnv+"/domains/shop.example.test/password", `{"password":"long enough"}`)
	site := w.launchSite(1) // the way back runs on the host with this
	if code == 200 && !strings.Contains(site, "basic_auth") {
		t.Fatalf("the way back was started, its answer lost; the record says %s; password: %d; the way back then puts its open site there", x.State, code)
	}
}
