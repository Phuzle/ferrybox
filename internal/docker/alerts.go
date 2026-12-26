package docker

import (
	"context"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Alerts is the daemon service that finds what is wrong with Docker and its containers, tells of it, and keeps what happened.
type Alerts struct {
	Engine *Service
	// Control does it, and writes it to the timeline.
	Control *Control
	// Notify tells the user. nil: nobody is told.
	Notify notify.Poster
}

var (
	_ daemon.Service = (*Alerts)(nil)
	_ daemon.Router  = (*Alerts)(nil)
)

// Name implements daemon.Service.
func (x *Alerts) Name() string { return "docker-alerts" }

// Start implements daemon.Service.
func (x *Alerts) Start(context.Context, daemon.Host) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, nil
}

// Routes implements daemon.Router.
func (x *Alerts) Routes() []api.Route { return nil }
