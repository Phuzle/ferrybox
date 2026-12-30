package apps

import (
	"context"
	"fmt"
	"log/slog"
)

// KindChange is the sentence that refuses a version in which a service
// turns into a data service or stops being one (T-116 must 2): the data
// project keeps running its copy on the same volume, so the other copy
// would be a second database on it, or the service would be dropped. Empty
// when no service does; old is nil for a first version, where any kind is
// free.
func KindChange(old, new *Version) string {
	if old == nil || new == nil {
		return ""
	}
	kinds := map[string]Kind{}
	for _, s := range old.Services {
		kinds[s.Name] = s.Kind
	}
	for _, s := range new.Services {
		k, ok := kinds[s.Name]
		if !ok || (k == KindData) == (s.Kind == KindData) {
			continue
		}
		return kindChangeText(s.Name, k, s.Kind)
	}
	return ""
}

func kindChangeText(name string, from, to Kind) string {
	return fmt.Sprintf("%s was a %s service and is now %s: a service does not turn into a data service or stop being one after the first version. Give the new kind a service of its own name.", name, from, to)
}

// deployedOnce: app has had a deployment, in any environment. From then on
// a service's kind does not change from or to data.
func (s *Daemon) deployedOnce(ctx context.Context, app string) (bool, error) {
	ds, err := s.store.Deployments(ctx, DeploymentFilter{App: app, Limit: 1})
	return len(ds) > 0, err
}

// badService says what is wrong with a service as New app sends it: a kind
// that is not one, a port out of range (T-116, small).
func badService(s Service) string {
	switch s.Kind {
	case KindWeb, KindWorker, KindJob, KindData:
	default:
		return fmt.Sprintf("%q is not a kind of service: web, worker, job or data.", s.Kind)
	}
	if s.Port < 0 || s.Port > 65535 {
		return fmt.Sprintf("%s: a port is a number from 1 to 65535.", s.Name)
	}
	return ""
}

// markStopped records Stop and Start (T-116 should 17). The host did it
// already: a record that can't be written is logged, not answered.
func (s *Daemon) markStopped(ctx context.Context, app, env string, stopped bool) {
	id, err := s.store.EnvironmentID(ctx, app, env)
	if err == nil {
		err = s.store.SetStopped(context.WithoutCancel(ctx), id, stopped)
	}
	if err != nil {
		slog.Error("apps: record stop or start", "app", app, "environment", env, "err", err)
	}
}
