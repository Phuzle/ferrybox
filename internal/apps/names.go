package apps

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ErrBadName: a name breaks the rules of its kind. The message that wraps it
// says which rule.
var ErrBadName = errors.New("that name can't be used")

var (
	nameRE = regexp.MustCompile(NamePattern)
	// serviceRE is what compose allows for a service name, kept to what
	// Docker allows in a container name too.
	serviceRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
	// versionedRE is the end of a version's container name: _v7.
	versionedRE = regexp.MustCompile(`_v[0-9]+$`)
)

// CheckAppName says whether name can be a new app's name: NamePattern, and
// not one of ReservedNames (ErrReserved).
func CheckAppName(name string) error {
	if err := CheckEnvironmentName(name); err != nil {
		return err
	}
	if _, reserved := slices.BinarySearch(ReservedNames, name); reserved {
		return fmt.Errorf("%w: %q", ErrReserved, name)
	}
	return nil
}

// CheckEnvironmentName says whether name can be an environment's name.
func CheckEnvironmentName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("%w: %q: use 1 to 30 of a-z, 0-9 and -, starting with a letter", ErrBadName, name)
	}
	return nil
}

// CheckServiceName says whether name can be a service of kind. A data
// service's container is <app>_<env>_<service> and a version's is
// <app>_<env>_<service>_v<n>, so a data service named like web_v7 would
// take the name of web's version 7: it is refused.
func CheckServiceName(name string, kind Kind) error {
	if !serviceRE.MatchString(name) {
		return fmt.Errorf("%w: service %q: use a-z, 0-9, _, . and -", ErrBadName, name)
	}
	if kind == KindData && versionedRE.MatchString(name) {
		return fmt.Errorf("%w: data service %q ends like a version (_v7); rename it", ErrBadName, name)
	}
	switch kind {
	case KindWeb, KindWorker, KindJob, KindData:
	default:
		return fmt.Errorf("%w: service %q: kind %q is not web, worker, job or data", ErrBadName, name, kind)
	}
	return nil
}

// checkServices checks each service and that no name comes twice (compose
// names are case sensitive, Docker's container names are not).
func checkServices(services []Service) error {
	seen := map[string]bool{}
	for _, s := range services {
		if err := CheckServiceName(s.Name, s.Kind); err != nil {
			return err
		}
		k := strings.ToLower(s.Name)
		if seen[k] {
			return fmt.Errorf("%w: service %q comes twice", ErrBadName, s.Name)
		}
		seen[k] = true
	}
	return nil
}

// CheckRoutes says whether every literal path segment right under /v1/apps/
// in patterns (ServeMux patterns, "GET /v1/apps/hosts") is one of
// ReservedNames. Each part that adds routes there runs it in a test on its
// own routes.
func CheckRoutes(patterns []string) error {
	for _, s := range RouteSegments(patterns) {
		if _, ok := slices.BinarySearch(ReservedNames, s); !ok {
			return fmt.Errorf("route segment %q under /v1/apps/ is not in ReservedNames: an app of that name would be hidden", s)
		}
	}
	return nil
}

// RouteSegments gives the literal segments right under /v1/apps/ in
// patterns, sorted, each once.
func RouteSegments(patterns []string) []string {
	var out []string
	for _, p := range patterns {
		if _, path, ok := strings.Cut(p, " "); ok {
			p = path
		}
		rest, ok := strings.CutPrefix(p, "/v1/apps/")
		if !ok {
			continue
		}
		seg, _, _ := strings.Cut(rest, "/")
		if seg == "" || strings.HasPrefix(seg, "{") {
			continue
		}
		out = append(out, seg)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
