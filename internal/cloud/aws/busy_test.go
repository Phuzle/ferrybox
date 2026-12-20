package aws

import (
	"slices"
	"testing"
)

func TestWatcherBusy(t *testing.T) {
	w := &Watcher{}
	if got := w.Busy(); len(got) != 0 {
		t.Fatalf("idle: %q", got)
	}
	w.logins = map[string]*loginState{"lyzr": {Running: true}, "old": {Running: false}, "acme": {Running: true}}
	if got := w.Busy(); !slices.Equal(got, []string{"AWS sign-in for acme", "AWS sign-in for lyzr"}) {
		t.Errorf("Busy = %q", got)
	}
}
