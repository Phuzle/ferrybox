package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Owned is a container that is ferrybox's: it carries the labels and is in
// the record.
type Owned struct {
	App     string    `json:"app"`
	Service string    `json:"service"`
	Kind    apps.Kind `json:"kind"`
	apps.Container
}

// Labels are a container's labels as Docker gives them.
type Labels map[string]string

// looked caches what the record says during one look at a host.
type looked struct {
	rec      Record
	apps     map[string]*apps.App
	versions map[string]*apps.Version
}

func newLooked(rec Record) *looked {
	return &looked{rec: rec, apps: map[string]*apps.App{}, versions: map[string]*apps.Version{}}
}

func (l *looked) app(ctx context.Context, name string) (*apps.App, error) {
	if a, ok := l.apps[name]; ok {
		return a, nil
	}
	a, err := l.rec.App(ctx, name)
	if err != nil && !errors.Is(err, ErrNotFound) && !isNotFound(err) {
		return nil, err
	}
	var p *apps.App
	if err == nil {
		p = &a
	}
	l.apps[name] = p
	return p, nil
}

func (l *looked) version(ctx context.Context, env int64, n int) (*apps.Version, error) {
	k := fmt.Sprintf("%d/%d", env, n)
	if v, ok := l.versions[k]; ok {
		return v, nil
	}
	v, err := l.rec.Version(ctx, env, n)
	if err != nil && !errors.Is(err, ErrNotFound) && !isNotFound(err) {
		return nil, err
	}
	var p *apps.Version
	if err == nil {
		p = &v
	}
	l.versions[k] = p
	return p, nil
}

// owned says whether the container name on host, with labels, is
// ferrybox's: the labels name an app, an environment that runs on this host,
// a version of it in the record and a service of that version, and the
// container has the name ferrybox gives that service. A data service has no
// version: it must be a data service of the app.
func (l *looked) owned(ctx context.Context, host, name string, labels Labels) (Owned, bool, error) {
	app, env, svc := labels[apps.LabelApp], labels[apps.LabelEnvironment], labels[apps.LabelService]
	if !nameRE.MatchString(app) || !nameRE.MatchString(env) || svc == "" {
		return Owned{}, false, nil
	}
	a, err := l.app(ctx, app)
	if a == nil || err != nil {
		return Owned{}, false, err
	}
	i := slices.IndexFunc(a.Environments, func(e apps.Environment) bool { return e.Name == env })
	if i < 0 {
		return Owned{}, false, nil
	}
	e := a.Environments[i]
	if !slices.ContainsFunc(e.Hosts, func(h apps.HostRef) bool { return h.Host == host }) {
		return Owned{}, false, nil // a copy on another host
	}
	o := Owned{App: app, Service: svc, Container: apps.Container{Host: host, Environment: env, Name: name}}
	ver, hasVersion := labels[apps.LabelVersion]
	if !hasVersion {
		j := slices.IndexFunc(a.Services, func(s apps.Service) bool { return s.Name == svc && s.Kind == apps.KindData })
		if j < 0 || name != fmt.Sprintf(apps.DataContainer, app, env, svc) {
			return Owned{}, false, nil
		}
		o.Kind = apps.KindData
		return o, true, nil
	}
	n, err := strconv.Atoi(ver)
	if err != nil || n <= 0 || strconv.Itoa(n) != ver {
		return Owned{}, false, nil
	}
	v, err := l.version(ctx, e.ID, n)
	if v == nil || err != nil {
		return Owned{}, false, err
	}
	j := slices.IndexFunc(v.Services, func(s apps.Service) bool { return s.Name == svc && s.Kind != apps.KindData })
	if j < 0 || name != fmt.Sprintf(apps.ContainerName, app, env, svc, n) {
		return Owned{}, false, nil
	}
	o.Kind, o.Version = v.Services[j].Kind, n
	return o, true, nil
}

// inspected is what `docker inspect` gives of a container, the parts read.
type inspected struct {
	Name   string `json:"Name"`
	Config struct {
		Labels Labels `json:"Labels"`
	} `json:"Config"`
	State struct {
		Status    string    `json:"Status"`
		StartedAt time.Time `json:"StartedAt"`
		Health    *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
}

// Containers gives the containers on host that are ferrybox's, sorted by
// name. Containers with ferrybox's labels that are not in the record are
// left out: copied labels, or what another installation left.
func (s *Service) Containers(ctx context.Context, host string) ([]Owned, error) {
	h, err := s.Link(ctx, host)
	if err != nil {
		return nil, err
	}
	return containers(ctx, h, newLooked(s.Record))
}

func containers(ctx context.Context, h Host, l *looked) ([]Owned, error) {
	out, err := h.Run(ctx, []string{"docker", "ps", "--all", "--quiet", "--no-trunc", "--filter", "label=" + apps.LabelApp}, nil)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return []Owned{}, nil
	}
	for _, id := range ids {
		if !hexID(id) {
			return nil, fmt.Errorf("docker ps gave %q, not a container id", id)
		}
	}
	out, err = h.Run(ctx, append([]string{"docker", "inspect", "--type", "container"}, ids...), nil)
	if err != nil {
		return nil, err
	}
	var all []inspected
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("docker inspect: %w", err)
	}
	owned := []Owned{}
	for _, c := range all {
		o, ok, err := l.owned(ctx, h.Host(), strings.TrimPrefix(c.Name, "/"), c.Config.Labels)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		o.State, o.Started = c.State.Status, c.State.StartedAt
		if c.State.Health != nil {
			o.Health = c.State.Health.Status
		}
		owned = append(owned, o)
	}
	slices.SortFunc(owned, func(a, b Owned) int { return strings.Compare(a.Name, b.Name) })
	return owned, nil
}

func hexID(s string) bool {
	if len(s) < 12 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// AppOf is the app a container belongs to, for Docker's container page:
// ok is false when it is not ferrybox's (no labels, copied labels, or not in
// the record).
func (s *Service) AppOf(ctx context.Context, host, name string, labels Labels) (Owned, bool, error) {
	return newLooked(s.Record).owned(ctx, host, name, labels)
}

// Fill puts the containers that run now into the services of list, from each
// host of their environments (Service.Containers is "read from the host when
// asked for"). A host that does not answer leaves its apps without
// containers; its name is in the error, and the rest are filled.
func (s *Service) Fill(ctx context.Context, list []apps.App) error {
	hosts := map[string]bool{}
	for _, a := range list {
		for _, e := range a.Environments {
			for _, h := range e.Hosts {
				hosts[h.Host] = true
			}
		}
	}
	var errs []error
	l := newLooked(s.Record)
	byApp := map[string][]Owned{}
	for _, host := range slices.Sorted(maps.Keys(hosts)) {
		h, err := s.Link(ctx, host)
		if err == nil {
			var cs []Owned
			if cs, err = containers(ctx, h, l); err == nil {
				for _, c := range cs {
					byApp[c.App] = append(byApp[c.App], c)
				}
				continue
			}
		}
		errs = append(errs, fmt.Errorf("%s: %w", host, err))
	}
	for i := range list {
		for j := range list[i].Services {
			sv := &list[i].Services[j]
			sv.Containers = nil
			for _, c := range byApp[list[i].Name] {
				if c.Service == sv.Name {
					sv.Containers = append(sv.Containers, c.Container)
				}
			}
		}
	}
	return errors.Join(errs...)
}

// ofService gives the environment's containers of one service on host,
// newest version first; ErrNotFound-like failure when there is none.
func (s *Service) ofService(ctx context.Context, h Host, e apps.Environment, service string) ([]Owned, error) {
	cs, err := containers(ctx, h, newLooked(s.Record))
	if err != nil {
		return nil, err
	}
	var out []Owned
	for _, c := range cs {
		if c.App == e.App && c.Environment == e.Name && c.Service == service {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, refuse(404, "not_found", "No container of %s runs in %s.", service, e.Name)
	}
	slices.SortStableFunc(out, func(a, b Owned) int { return b.Version - a.Version })
	return out, nil
}
