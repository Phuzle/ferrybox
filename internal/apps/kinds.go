package apps

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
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

// variableNames are the names of an environment's variables, with those a
// new app brings (T-116 should 11: an app of one image gets them all).
func (e *Engine) variableNames(ctx context.Context, envID int64, newVars []VariableChange) ([]string, error) {
	set := map[string]bool{}
	if envID != 0 {
		vars, _, err := e.Store.Variables(ctx, envID)
		if err != nil {
			return nil, err
		}
		for _, v := range vars {
			set[v.Name] = true
		}
	}
	for _, v := range newVars {
		set[v.Name] = !v.Remove
	}
	var out []string
	for n, ok := range set {
		if ok {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

// unusedVariables says which variables no service of the file reads: they
// do not reach the app (T-116 should 11).
func unusedVariables(values []EnvEntry, used []string) []string {
	var out []string
	for _, x := range values {
		if !slices.Contains(used, x.Name) {
			out = append(out, fmt.Sprintf("No service of the file uses %s: write ${%s} where it should go, or it does not reach the app.", x.Name, x.Name))
		}
	}
	return out
}
