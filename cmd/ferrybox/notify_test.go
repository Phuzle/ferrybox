package main

import (
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys/keysapi"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestWithNotifications(t *testing.T) {
	ask, health, fwd, ks := &sshm.Askpass{}, &sshm.HealthChecker{}, &sshm.Forwards{}, &keysapi.Service{}
	got := withNotifications([]daemon.Service{&sshm.Watcher{}, health, ask, fwd, ks})
	n, ok := got[0].(*notify.Service)
	if !ok || len(got) != 6 {
		t.Fatalf("services = %T…, %d", got[0], len(got))
	}
	if ask.Notify != n || health.Notify != n || fwd.Notify != n || ks.Notify != n {
		t.Error("a poster was not handed the notification service")
	}
}
