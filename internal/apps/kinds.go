package apps

import (
	"context"
	"fmt"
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
