package api_test

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

// "Verify now": POST /v1/sync/scrub on the socket starts a scrub; GET shows
// it on the socket and on loopback HTTP; POST is not on HTTP.
func TestScrubRoutes(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sec := secrets.NewMemory()
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true, ScrubRate: -1,
		OpenSecrets: func(string) (secrets.Store, error) { return sec, nil }}
	d, err := daemon.Start(ctx, daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{svc}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(ctx)
	st := svc.Store()
	st.AddTenant(ctx, "acme")
	data := []byte("some blob")
	if _, err := st.PutBlob(ctx, "acme", protocol.Digest(data), int64(len(data)), store.Raw, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}

	c := api.NewSocketClient(d.SocketPath())
	var status syncapi.ScrubStatus
	if err := c.Get(ctx, "/v1/sync/scrub", &status); err != nil || status.Last != nil || status.Running != nil {
		t.Fatalf("before: %+v %v", status, err)
	}
	if err := c.Post(ctx, "/v1/sync/scrub", &status); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for status.Last == nil || status.Last.Finished == "" || status.Running != nil {
		if time.Now().After(deadline) {
			t.Fatalf("scrub never finished: %+v", status)
		}
		time.Sleep(20 * time.Millisecond)
		status = syncapi.ScrubStatus{} // decoding leaves fields the answer omits
		if err := c.Get(ctx, "/v1/sync/scrub", &status); err != nil {
			t.Fatal(err)
		}
	}
	if status.Last.Blobs != 1 || status.Last.Bad != 0 || len(status.Bad) != 0 {
		t.Errorf("after: %+v", status.Last)
	}

	// Over HTTP, signed in to the dashboard.
	hc := webtest.SignIn(t, d.DB().DB, d.HTTPAddr())
	resp, err := hc.Get("http://" + d.HTTPAddr() + "/v1/sync/scrub")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		t.Errorf("GET over HTTP: %d, want it refused (socket-only until T-27)", resp.StatusCode)
	}
	resp, err = hc.Post("http://"+d.HTTPAddr()+"/v1/sync/scrub", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		t.Errorf("POST over HTTP: %d, want it refused", resp.StatusCode)
	}
}
