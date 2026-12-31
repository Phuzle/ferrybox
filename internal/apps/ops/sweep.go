package ops

import "context"

// Sweep deletes the secrets whose rows this database removed and whose
// deletion failed then (apps_secrets_gone), and nothing else: the secret
// store is shared by every workspace of a namespace, so an entry without a
// row here may well be another workspace's. It runs once when the daemon
// starts.
func (s *Service) Sweep(ctx context.Context) error {
	if s.Record == nil {
		return nil
	}
	return s.Record.SweepGoneSecrets(ctx)
}
