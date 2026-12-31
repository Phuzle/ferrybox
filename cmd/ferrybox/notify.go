package main

import (
	"github.com/Phuzle/ferrybox/internal/alerts"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/code"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/keysapi"
	"github.com/Phuzle/ferrybox/internal/monitor"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/serversetup"
	"github.com/Phuzle/ferrybox/internal/sshm"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/drill"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// withNotifications puts the notification service first in services, so it
// starts before (and stops after) the services that post to it, and hands
// it to each of them. A new service that posts gets a case here.
func withNotifications(services []daemon.Service) []daemon.Service {
	n := &notify.Service{Version: version}
	for _, s := range services {
		switch s := s.(type) {
		case *sshm.Askpass:
			s.Notify = n
		case *sshm.HealthChecker:
			s.Notify = n
		case *sshm.Forwards:
			s.Notify, s.Changes = n, n
		case *keysapi.Service:
			s.Notify = n
		case *serversetup.Service:
			s.Notify, s.Changes = n, n
		case *aws.Sessions:
			s.Notify = n
		case *syncapi.Service:
			s.Changes = n
		case *pull.Puller:
			s.Notify, s.Changes = n, n
		case *drill.Tester:
			s.Notify, s.Changes = n, n
		case *selfupdate.Updater:
			s.Notify = n
		case *docker.Places:
			s.Notify = n
		case *alerts.Service:
			s.Notify, n.Hook = n, s.Hook
		case *monitor.Service:
			s.Changes = n
		case *history.Service:
			s.Changes = n
		case *apps.Daemon:
			s.Notify, s.Changes = n, n
		case *code.Service:
			s.Notify = n
		}
	}
	return append([]daemon.Service{n}, services...)
}
