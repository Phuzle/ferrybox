package api

import (
	"context"

	"github.com/Phuzle/ferrybox/internal/sync/restore"
)

// StartBlockedTask starts a task that runs until it is cancelled.
func (s *Service) StartBlockedTask(kind, tenant, job, tag string) (Task, error) {
	return s.startTask(Task{Kind: kind, Tenant: tenant, Job: job, Tag: tag}, &source{}, func() error { return nil },
		func(ctx context.Context) (*restore.Result, error) {
			<-ctx.Done()
			return &restore.Result{}, ctx.Err()
		})
}

// Removing claims a tenant, job or snapshot as a remove does while it runs.
func (s *Service) Removing(tenant, job, tag string) (release func(), err error) {
	return s.uses.remove(use{tenant: tenant, job: job, tag: tag})
}

var Attachment = attachment
