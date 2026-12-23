package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// A pull's handler lets its client add backups to its own app, and nothing
// else: the server it runs on may be hostile.
func TestPullHandlerIsBoundToItsApp(t *testing.T) {
	svc := startDaemon(t)
	ctx := context.Background()
	for _, n := range []string{"shop", "other"} {
		if err := svc.Store().AddPulledTenant(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Store().AddPulledTenant(ctx, "shop"); err == nil {
		t.Error("made shop twice")
	}
	free := int64(1 << 40)
	var refused []string
	stopped := make(chan struct{}, 10)
	p := &api.Pull{Tenant: "shop", Job: "data", MaxBytes: 64 << 10, MinFree: 1 << 30,
		Free:      func() (int64, error) { return free, nil },
		OnRefused: func(w string) { refused = append(refused, w) },
		OnStop:    func() { stopped <- struct{}{} }}
	h, err := svc.PullHandler(p)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, phase string, body []byte, hdr ...string) (int, string) {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Ferrybox-Protocol", "1")
		req.Header.Set(api.PullPhaseHeader, phase)
		for i := 0; i < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	put := func(tenant string, blob []byte) (int, string) {
		b, _ := json.Marshal(len(blob))
		return do("PUT", "/v1/"+tenant+"/blobs/"+protocol.Digest(blob), "backup", blob,
			"Content-Type", "application/octet-stream", "Content-Length", string(b), "Ferrybox-Blob-Size", string(b))
	}

	blob := []byte("hello")
	if code, body := put("shop", blob); code != http.StatusCreated {
		t.Fatalf("own blob: %d %s", code, body)
	}
	if code, _ := do("GET", "/v1/", "", nil); code != http.StatusOK {
		t.Errorf("capabilities: %d", code)
	}
	for _, c := range [][2]string{
		{"GET", "/v1/shop/blobs/" + protocol.Digest(blob)},
		{"HEAD", "/v1/shop/blobs/" + protocol.Digest(blob)},
		{"GET", "/v1/shop/jobs/data/snapshots"},
		{"GET", "/v1/shop/jobs/data/snapshots/latest"},
		{"PUT", "/v1/shop/jobs/another/snapshots/t1"}, // in the backup phase: its own job only
		{"PUT", "/v1/other/jobs/data/snapshots/t1"},
		{"POST", "/v1/other/blobs/missing"},
		{"PUT", "/v1/other/blobs/" + protocol.Digest(blob)},
		{"GET", "/v1/receipt-keys"},
		{"DELETE", "/v1/shop/jobs/data/snapshots/t1"},
	} {
		n := len(refused)
		if code, body := do(c[0], c[1], "backup", nil); code != http.StatusForbidden || len(refused) != n+1 {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
	}
	if p.Stopped() != nil {
		t.Errorf("stopped early: %v", p.Stopped())
	}

	// The disk gets too full: nothing more is taken, also once there is room.
	free = 1<<30 + 100
	if code, body := put("shop", []byte("second")); code != http.StatusForbidden || !strings.Contains(body, "PULL_STOPPED") {
		t.Errorf("disk full: %d %s", code, body)
	}
	free = 1 << 40
	if code, _ := put("shop", []byte("third")); code != http.StatusForbidden {
		t.Errorf("after the stop: %d", code)
	}
	<-stopped
	var lim *api.PullLimitError
	if !errors.As(p.Stopped(), &lim) || !lim.Disk || len(stopped) > 0 {
		t.Errorf("%v", p.Stopped())
	}

	// Many tiny blobs count as a disk block each.
	p = &api.Pull{Tenant: "shop", Job: "data", MaxBytes: 64 << 10}
	if h, err = svc.PullHandler(p); err != nil {
		t.Fatal(err)
	}
	n := 0
	for ; n < 100; n++ {
		if code, _ := put("shop", []byte{'x', byte(n)}); code != http.StatusCreated {
			break
		}
	}
	if n != 16 || !errors.As(p.Stopped(), &lim) || lim.Disk {
		t.Errorf("%d tiny blobs fit in 64 KiB: %v", n, p.Stopped())
	}

	// A disabled app is refused, and a removed one.
	svc.Store().SetTenantDisabled(ctx, "other", true)
	for tenant, want := range map[string]string{"other": "disabled", "gone": "removed"} {
		if h, err = svc.PullHandler(&api.Pull{Tenant: tenant}); err != nil {
			t.Fatal(err)
		}
		if code, body := put(tenant, blob); code != http.StatusForbidden || !strings.Contains(body, want) {
			t.Errorf("%s: %d %s", tenant, code, body)
		}
	}
}
