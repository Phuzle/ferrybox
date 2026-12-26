package docker

import (
	"context"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// Cleanup is the daemon service that finds what Docker keeps and nothing uses, and frees it when asked.
type Cleanup struct {
	Engine *Service
	// Control does it, and writes it to the timeline.
	Control *Control
}

var (
	_ daemon.Service = (*Cleanup)(nil)
	_ daemon.Router  = (*Cleanup)(nil)
)

// Name implements daemon.Service.
func (x *Cleanup) Name() string { return "docker-cleanup" }

// Start implements daemon.Service.
func (x *Cleanup) Start(context.Context, daemon.Host) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, nil
}

// Routes implements daemon.Router.
func (x *Cleanup) Routes() []api.Route { return nil }
