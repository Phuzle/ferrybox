package proxy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Phuzle/ferrybox/internal/serversetup"
)

// SetupService is the part of server setup that installing Docker uses;
// *serversetup.Service is one.
type SetupService interface {
	Look(ctx context.Context, host string) (serversetup.Look, error)
	Begin(ctx context.Context, host string, req serversetup.PlanRequest, token string) (serversetup.Run, *serversetup.Ask, error)
	Get(ctx context.Context, id string) (serversetup.Run, error)
}

// ServerSetupDocker installs Docker with server setup's own "docker" step:
// the same script, the same run with its log on the host's page. The user
// said yes to it in the plan of "Use this host for apps", which names it, so
// the setup's own token is asked for and used here at once.
type ServerSetupDocker struct {
	Setup SetupService
	// Poll is how often the run is read; 0 is 2 s.
	Poll time.Duration
}

// pluginDocker is server setup's step that installs Docker.
const pluginDocker = "docker"

func (d ServerSetupDocker) InstallDocker(ctx context.Context, host string, say func(string)) error {
	if _, err := d.Setup.Look(ctx, host); err != nil {
		return err
	}
	req := serversetup.PlanRequest{Steps: []serversetup.StepRequest{{ID: pluginDocker}}}
	_, ask, err := d.Setup.Begin(ctx, host, req, "")
	if err != nil {
		return err
	}
	if ask == nil {
		return errors.New("server setup started without a yes")
	}
	if ask.Confirm == "" {
		return fmt.Errorf("server setup cannot install Docker: %s", clean(ask.Error, 300))
	}
	run, ask, err := d.Setup.Begin(ctx, host, req, ask.Confirm)
	if err != nil {
		return err
	}
	if ask != nil {
		return fmt.Errorf("server setup cannot install Docker: %s", clean(ask.Error, 300))
	}
	say("Server setup installs Docker (run " + run.ID + ")")
	poll := d.Poll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for run.State == serversetup.RunRunning {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
		if run, err = d.Setup.Get(ctx, run.ID); err != nil {
			return err
		}
		for _, s := range run.Steps {
			if s.State == serversetup.StepRunning && s.Detail != "" {
				say(s.Detail)
			}
		}
	}
	if run.State != serversetup.RunDone {
		why := run.Error
		if why == "" {
			why = run.State
		}
		return fmt.Errorf("server setup could not install Docker: %s", clean(why, 300))
	}
	return nil
}
