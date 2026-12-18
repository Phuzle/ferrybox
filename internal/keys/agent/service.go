package agent

import (
	"context"
	"fmt"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Service runs the agent inside `ferrybox serve` on
// Workspace.AgentSocketPath(), with the daemon's database and the
// workspace's secret store.
type Service struct {
	// Confirm is asked before each signature; nil allows every use.
	Confirm Confirmer
	// OpenStore opens the secret store for a workspace folder; nil means
	// keys.OpenStore. Tests use a memory store.
	OpenStore func(dir string) (store.Store, error)
}

var _ daemon.Service = (*Service)(nil)

// Name implements daemon.Service.
func (s *Service) Name() string { return "agent" }

// Start implements daemon.Service: it opens the keys and serves the agent
// in the background. The stop func closes the socket and every connection.
func (s *Service) Start(_ context.Context, h daemon.Host) (func(context.Context) error, error) {
	open := s.OpenStore
	if open == nil {
		open = keys.OpenStore
	}
	ws := h.Workspace()
	st, err := open(ws.Dir)
	if err != nil {
		return nil, fmt.Errorf("agent: secret store: %w", err)
	}
	if w := store.Warning(st); w != "" {
		h.Logger().Warn("agent: " + w)
	}
	m, err := keys.OpenManager(st, h.DB().DB)
	if err != nil {
		return nil, fmt.Errorf("agent: %w", err)
	}
	srv, err := Start(ws.AgentSocketPath(), New(m, s.Confirm, h.Logger()))
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		done := make(chan error, 1)
		go func() { done <- srv.Close() }()
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return fmt.Errorf("agent: stop: %w", ctx.Err())
		}
	}, nil
}
