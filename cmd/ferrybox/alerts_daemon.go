package main

import (
	"os"

	"github.com/Phuzle/ferrybox/internal/alerts"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/sshm"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// newAlerts is the part that tells of what is wrong. It hears of hosts from
// health, of Docker from places, and of backups through the notifications
// (withNotifications).
func newAlerts(health *sshm.HealthChecker, places *docker.Places, pulls *pull.Puller) *alerts.Service {
	a := &alerts.Service{Docker: places, HasJob: pulls.HasJob, CheckHosts: health.CheckNow, Address: health.Address,
		Relay: os.Getenv("FERRYBOX_RELAY_URL")} // for a Relay of one's own; tests use a fake one
	health.Heard = a.HostChecks
	places.OnQuiet = a.DockerQuiet
	return a
}
