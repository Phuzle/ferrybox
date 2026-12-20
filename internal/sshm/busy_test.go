package sshm

import (
	"slices"
	"testing"
)

func TestHealthCheckerBusy(t *testing.T) {
	hc := &HealthChecker{}
	if got := hc.Busy(); len(got) != 0 {
		t.Fatalf("idle: %q", got)
	}
	hc.startLogin("vps")
	if got := hc.Busy(); !slices.Equal(got, []string{"login check of vps"}) {
		t.Errorf("Busy = %q", got)
	}
	hc.endLogin("vps", HandshakeResult{})
	if got := hc.Busy(); len(got) != 0 {
		t.Errorf("after: %q", got)
	}
}
