package docker

import (
	"context"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Rules is the daemon service that does what the user's rules say, by itself.
type Rules struct {
	Engine *Service
	// Control does it, and writes it to the timeline.
	Control *Control
	// Notify tells the user. nil: nobody is told.
	Notify notify.Poster
}

var (
	_ daemon.Service = (*Rules)(nil)
	_ daemon.Router  = (*Rules)(nil)
)

// Name implements daemon.Service.
func (x *Rules) Name() string { return "docker-rules" }

// Start implements daemon.Service.
func (x *Rules) Start(context.Context, daemon.Host) (func(context.Context) error, error) {
	return func(context.Context) error { return nil }, nil
}

// Routes implements daemon.Router.
func (x *Rules) Routes() []api.Route { return nil }
