package api

import (
	"context"

	"github.com/Phuzle/ferrybox/internal/sync/restore"
)

// StartBlockedTask starts a task that runs until it is cancelled.
func (s *Service) StartBlockedTask(kind, tenant, job, tag string) (Task, error) {
	return s.startTask(Task{Kind: kind, Tenant: tenant, Job: job, Tag: tag}, &source{},
		func(ctx context.Context) (*restore.Result, error) {
			<-ctx.Done()
			return &restore.Result{}, ctx.Err()
		})
}

var Attachment = attachment
