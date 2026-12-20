package sshm

import (
	"context"
	"errors"
	"fmt"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
)

var _ aws.Tunnels = (*Forwards)(nil)

// AWSTunnels implements aws.Tunnels: the SSM forwards, with the AWS
// profile each runs as.
func (s *Forwards) AWSTunnels(ctx context.Context) ([]aws.Tunnel, error) {
	list, err := s.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := []aws.Tunnel{}
	for _, f := range list {
		if f.Via != ViaSSM {
			continue
		}
		out = append(out, aws.Tunnel{ID: f.ID, Title: forwardTitle(f.Forward), Profile: f.Host, State: f.State, Enabled: f.Enabled})
	}
	return out, nil
}

// SwitchTunnels implements aws.Tunnels: it switches the forwards on or off
// as the dashboard's switch does, why going in their history. A forward
// that is gone is skipped.
func (s *Forwards) SwitchTunnels(ctx context.Context, ids []int64, on bool, why string) error {
	st, ok := s.started()
	if !ok {
		return errors.New("forwards are not running yet")
	}
	for _, id := range ids {
		if on {
			s.retry(id, "switched on again: "+why)
		} else {
			s.stopFor(id, HistoryEntry{Event: HistStopped, Reason: "switched off: " + why}, false)
		}
		if _, err := st.SetEnabled(ctx, id, on); err != nil && !errors.Is(err, ErrForwardUnknown) {
			return fmt.Errorf("forward %d: %w", id, err)
		}
	}
	return s.Reload(ctx)
}
