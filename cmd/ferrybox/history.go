package main

import (
	"context"
	"errors"
	"strconv"

	"github.com/Phuzle/ferrybox/internal/apps/ops"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/keysapi"
	"github.com/Phuzle/ferrybox/internal/keys/rotate"
	"github.com/Phuzle/ferrybox/internal/monitor"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/serversetup"
	"github.com/Phuzle/ferrybox/internal/sshm"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/drill"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
	"github.com/Phuzle/ferrybox/internal/webterm"
)

// withHistory puts the history service first in services, so it starts
// before (and stops after) the services that hand it something, and hands
// it to each of them. A new service with something that ends gets a case
// here.
func withHistory(services []daemon.Service) []daemon.Service {
	h := &history.Service{Floor: pull.DefaultMinFree}
	for _, s := range services {
		switch s := s.(type) {
		case *sshm.Watcher:
			s.History = h
		case *sshm.HealthChecker:
			s.History = h
		case *sshm.Forwards:
			s.History = h
		case *keysapi.Service:
			s.History = h
		case *rotate.Service:
			s.History = h
		case *serversetup.Service:
			s.History = h
		case *webterm.Service:
			s.History = h
		case *ops.Service:
			s.History = h
		case *docker.Places:
			s.History = h
		case *monitor.Service:
			s.History = h
		case *aws.Watcher:
			s.History = h
		case *aws.Sessions:
			s.History = h
		case *syncapi.Service:
			s.History = h
			h.Usage = func(ctx context.Context) ([]history.AppSize, error) { return backupSizes(ctx, s) }
		case *pull.Puller:
			s.History = h
		case *drill.Tester:
			s.OnEnd = func(t drill.Test) { h.Record(testEvent(t)) }
		case *selfupdate.Updater:
			s.History = h
		}
	}
	return append([]daemon.Service{h}, services...)
}

// testEvent is the timeline's line for a test restore that ended. What it
// found can name tables, so that stays on the test's page.
func testEvent(t drill.Test) history.Event {
	e := history.Event{Kind: history.Restore, Object: t.Tenant + "/" + t.Job, Link: "/sync/tests/" + strconv.FormatInt(t.ID, 10)}
	switch {
	case t.State == drill.StateCancelled:
		e.Result, e.Text = history.Info, "Test restore cancelled"
	case t.State == drill.StateInterrupted:
		e.Result, e.Text = history.Info, "Test restore stopped with ferrybox"
	case t.State != drill.StateDone:
		e.Result, e.Text = history.Failed, "Test restore could not run"
	case t.Result == drill.Passed:
		e.Result, e.Text = history.OK, "Test restore passed"
	case t.Result == drill.Partial:
		e.Result, e.Text, e.Detail = history.OK, "Test restore passed in part", "Dumps were not loaded"
		for _, p := range t.Parts {
			if p.Result != drill.Passed && p.Result != drill.NotTested {
				e.Detail = "Not all of it could be tested"
			}
		}
	case t.Result == drill.OddResult:
		e.Result, e.Text = history.Info, "Test restore needs a look"
	case t.Result == drill.NotTested:
		e.Result, e.Text, e.Detail = history.Info, "Backup not tested", "Only checked that the bytes are intact"
	default:
		e.Result, e.Text = history.Failed, "Test restore failed"
	}
	return e
}

// backupSizes is what each app's backups take on this machine's disk.
func backupSizes(ctx context.Context, s *syncapi.Service) ([]history.AppSize, error) {
	st := s.Store()
	if st == nil {
		return nil, errors.New("sync is not running")
	}
	tenants, err := st.Tenants(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]history.AppSize, len(tenants))
	for i, t := range tenants {
		out[i] = history.AppSize{App: t.Name, Bytes: t.StoredBytes}
	}
	return out, nil
}
