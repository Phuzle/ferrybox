package apps

import (
	"context"
	"errors"
	"slices"
)

// versionsLeft records which versions left d's host, once d ended. The
// helper there keeps the last KeepVersions folders (tidy) and spares the
// live version and both of its deployment; what it removed can't be gone
// back to, so its variables' secrets need not stay (part 8's Prune, which
// keeps the last 20 revisions anyway). onHost are the folders the host
// said it has; without them nothing is recorded.
//
// The record keeps a version, whatever the host says, while it is live, or
// a deployment may still take it there or bring it back: d, one that has
// not ended, and one that broke.
func (s *Daemon) versionsLeft(ctx context.Context, d Deployment, onHost []int) error {
	e, err := s.store.Environment(ctx, d.App, d.Environment)
	if err != nil {
		return err
	}
	if len(onHost) == 0 || e.Current > 0 && !slices.Contains(onHost, e.Current) {
		return nil // not a list to go by
	}
	keep := append([]int{e.Current, d.From, d.To}, onHost...)
	ds, err := s.store.Deployments(ctx, DeploymentFilter{App: d.App, Environment: d.Environment, Limit: MaxLimit})
	if err != nil {
		return err
	}
	for _, x := range ds { // newest first
		if !IsEnd(x.State) || x.State == StateBroken {
			keep = append(keep, x.From, x.To)
		}
	}
	placed, err := s.store.VersionsOn(ctx, e.ID, d.Host)
	if err != nil {
		return err
	}
	var errs []error
	for _, n := range placed {
		if slices.Contains(keep, n) {
			continue
		}
		v, err := s.store.Version(ctx, e.ID, n)
		if err == nil {
			err = s.RemoveVersion(ctx, d.App, d.Environment, v.ID, d.Host)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
