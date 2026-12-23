package main

import (
	"context"
	"errors"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/keysapi"
	"github.com/Phuzle/ferrybox/internal/keys/rotate"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/sshm"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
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
		case *aws.Watcher:
			s.History = h
		case *aws.Sessions:
			s.History = h
		case *syncapi.Service:
			s.History = h
			h.Usage = func(ctx context.Context) ([]history.AppSize, error) { return backupSizes(ctx, s) }
		case *pull.Puller:
			s.History = h
		case *selfupdate.Updater:
			s.History = h
		}
	}
	return append([]daemon.Service{h}, services...)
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
