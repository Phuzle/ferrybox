package sshm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Deleting an SSO session switches its tunnels off through AWSTunnels and
// SwitchTunnels; a tunnel whose profile is gone shows it and cannot be
// switched on until it gets another profile.
func TestForwardsAWSTunnels(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]bool{"dev": true, "dev-admin": true}
	fh := newForwardsHTTP(t, func(f *Forwards) {
		f.AWSProfileExists = func(p string) bool {
			mu.Lock()
			defer mu.Unlock()
			return profiles[p]
		}
	})
	ctx := context.Background()
	fh.add(AddForwardRequest{Host: "web", Kind: "L", Spec: fmt.Sprintf("%d:localhost:80", fh.port())})
	tunnel := fh.add(AddForwardRequest{Via: ViaSSM, Host: "dev", Instance: "i-0123456789abcdef0", Spec: fmt.Sprintf("%d:db:5432", fh.port()), Region: "eu-west-1"})

	list, err := fh.svc.AWSTunnels(ctx)
	if err != nil || len(list) != 1 || list[0].ID != tunnel || list[0].Profile != "dev" || list[0].Enabled || list[0].Title == "" {
		t.Fatalf("tunnels: %+v %v", list, err)
	}
	if err := fh.svc.SwitchTunnels(ctx, []int64{tunnel, 99}, true, "test on"); err != nil {
		t.Fatal(err)
	}
	if list, _ = fh.svc.AWSTunnels(ctx); !list[0].Enabled {
		t.Errorf("not switched on: %+v", list)
	}
	if err := fh.svc.SwitchTunnels(ctx, []int64{tunnel}, false, "its AWS profile went"); err != nil {
		t.Fatal(err)
	}
	if list, _ = fh.svc.AWSTunnels(ctx); list[0].Enabled || list[0].State != StateOff {
		t.Errorf("not switched off: %+v", list)
	}
	// The runner records why it stopped as it ends.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var hist HistoryResponse
		json.Unmarshal(fh.want(http.StatusOK, "GET", fmt.Sprintf("/v1/forwards/%d/history", tunnel), nil), &hist)
		if slices.ContainsFunc(hist.Entries, func(e HistoryEntry) bool { return strings.Contains(e.Reason, "its AWS profile went") }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("history lacks the reason: %+v", hist.Entries)
		}
		time.Sleep(20 * time.Millisecond)
	}

	mu.Lock()
	delete(profiles, "dev")
	mu.Unlock()
	var all ForwardsResponse
	json.Unmarshal(fh.want(http.StatusOK, "GET", "/v1/forwards", nil), &all)
	for _, f := range all.Forwards {
		if f.ProfileMissing != (f.ID == tunnel) {
			t.Errorf("forward %d: profileMissing %v", f.ID, f.ProfileMissing)
		}
	}
	if body := fh.want(http.StatusConflict, "POST", fmt.Sprintf("/v1/forwards/%d/on", tunnel), nil); !strings.Contains(string(body), "pick another profile") {
		t.Errorf("on with no profile: %s", body)
	}
	fh.want(http.StatusOK, "POST", fmt.Sprintf("/v1/forwards/%d/profile", tunnel), SetProfileRequest{Profile: "dev-admin"})
	fh.want(http.StatusOK, "POST", fmt.Sprintf("/v1/forwards/%d/on", tunnel), nil)
	fh.want(http.StatusOK, "POST", fmt.Sprintf("/v1/forwards/%d/off", tunnel), nil)
}
