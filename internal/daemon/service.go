package daemon

import (
	"context"
	"log/slog"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/db"
)

// Service is something ferrybox serve runs alongside the API, such as the
// ferrybox ssh-agent. Start is called once the database is open and the API
// listeners are up; it must return promptly (start goroutines for long work)
// and give back a stop function, which Shutdown calls before the database
// closes. If Start fails, the daemon does not start.
type Service interface {
	Name() string
	Start(ctx context.Context, h Host) (stop func(context.Context) error, err error)
}

// Host is what a Service gets from the daemon.
type Host interface {
	Workspace() Workspace
	DB() *db.DB
	Logger() *slog.Logger
}

// Router is a Service that adds API routes. Routes is called after Start
// succeeds and before the API serves its first request.
type Router interface {
	Routes() []api.Route
}

// SettingsUser is a Service that uses a setting the dashboard can change
// (settings.go): it hears of a change without a restart.
type SettingsUser interface {
	SettingsChanged(Config)
}

type runningService struct {
	name string
	stop func(context.Context) error
}

// Workspace is the daemon's workspace.
func (d *Daemon) Workspace() Workspace { return d.ws }

// startServices starts each service in order. On failure, the ones already
// started are stopped by close (via Start's cleanup).
func (d *Daemon) startServices(ctx context.Context, services []Service) error {
	for _, s := range services {
		stop, err := s.Start(ctx, d)
		if err != nil {
			return &serviceError{name: s.Name(), err: err}
		}
		if stop == nil {
			stop = func(context.Context) error { return nil }
		}
		d.services = append(d.services, runningService{s.Name(), stop})
		if r, ok := s.(Router); ok {
			d.routes = append(d.routes, r.Routes()...)
		}
		if u, ok := s.(SettingsUser); ok {
			d.settingsUsers = append(d.settingsUsers, u)
		}
		d.log.Info("service started", "service", s.Name())
	}
	return nil
}

// stopServices stops the running services in reverse order.
func (d *Daemon) stopServices(ctx context.Context) []error {
	var errs []error
	for i := len(d.services) - 1; i >= 0; i-- {
		s := d.services[i]
		if err := s.stop(ctx); err != nil {
			errs = append(errs, &serviceError{name: s.name, err: err})
		} else if d.log != nil {
			d.log.Info("service stopped", "service", s.name)
		}
	}
	d.services = nil
	return errs
}

type serviceError struct {
	name string
	err  error
}

func (e *serviceError) Error() string { return "service " + e.name + ": " + e.err.Error() }
func (e *serviceError) Unwrap() error { return e.err }
