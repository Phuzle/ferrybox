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
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Owned is a container that is ferrybox's: it carries the labels and is in
// the record.
type Owned struct {
	// ID is Docker's id: what ops acts on, never the name.
	ID      string    `json:"-"`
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
	if err != nil && !errors.Is(err, apps.ErrNotFound) {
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
	if err != nil && !errors.Is(err, apps.ErrNotFound) {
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

// listed is one line of `docker ps` with psFormat: every value JSON-quoted,
// so a label can't break a line or make another.
type listed struct {
	ID          string `json:"id"`
	Names       string `json:"names"`
	State       string `json:"state"`
	Status      string `json:"status"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	Service     string `json:"service"`
	Version     string `json:"version"`
}

// psFormat makes `docker ps` give what owned needs, one JSON object a line.
var psFormat = `{"id":{{json .ID}},"names":{{json .Names}},"state":{{json .State}},"status":{{json .Status}},` +
	`"app":{{json (.Label "` + apps.LabelApp + `")}},"environment":{{json (.Label "` + apps.LabelEnvironment + `")}},` +
	`"service":{{json (.Label "` + apps.LabelService + `")}},"version":{{json (.Label "` + apps.LabelVersion + `")}}}`

// Containers gives the containers on host that are ferrybox's, sorted by
// name. Containers with ferrybox's labels that are not in the record are
// left out: copied labels, or what another installation left.
func (s *Service) Containers(ctx context.Context, host string) ([]Owned, error) {
	h, err := s.link(ctx, host)
	if err != nil {
		return nil, err
	}
	return containers(ctx, h, newLooked(s.Record))
}

// containers reads the host's labelled containers with one `docker ps`; a
// container that goes meanwhile is simply not there. When they started
// comes from `docker inspect`, and is left out when that fails (one of them
// went between the two).
func containers(ctx context.Context, h Host, l *looked) ([]Owned, error) {
	out, err := h.Run(ctx, []string{"docker", "ps", "--all", "--no-trunc", "--filter", "label=" + apps.LabelApp, "--format", psFormat}, nil)
	if err != nil {
		return nil, err
	}
	owned := []Owned{}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c listed
		if err := json.Unmarshal([]byte(line), &c); err != nil || !hexID(c.ID) {
			return nil, errors.New("docker ps gave a line ferrybox can't read")
		}
		lb := Labels{apps.LabelApp: c.App, apps.LabelEnvironment: c.Environment, apps.LabelService: c.Service}
		if c.Version != "" {
			lb[apps.LabelVersion] = c.Version
		}
		o, ok, err := l.owned(ctx, h.Host(), c.Names, lb)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		o.ID, o.State, o.Health = c.ID, c.State, healthOf(c.Status)
		owned = append(owned, o)
	}
	if len(owned) > 0 {
		ids := make([]string, len(owned))
		for i, o := range owned {
			ids[i] = o.ID
		}
		// stdout holds the ones still there even when one went.
		b, _ := h.Run(ctx, append([]string{"docker", "inspect", "--type", "container", "--format", "{{.Id}} {{.State.StartedAt}}"}, ids...), nil)
		started := map[string]time.Time{}
		for _, line := range strings.Split(string(b), "\n") {
			id, at, _ := strings.Cut(strings.TrimSpace(line), " ")
			if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
				started[id] = t
			}
		}
		for i := range owned {
			owned[i].Started = started[owned[i].ID]
		}
	}
	slices.SortFunc(owned, func(a, b Owned) int { return strings.Compare(a.Name, b.Name) })
	return owned, nil
}

// healthOf reads the health from docker ps's status: "Up 2 minutes
// (healthy)".
func healthOf(status string) string {
	switch {
	case strings.HasSuffix(status, "(healthy)"):
		return "healthy"
	case strings.HasSuffix(status, "(unhealthy)"):
		return "unhealthy"
	case strings.HasSuffix(status, "(health: starting)"):
		return "starting"
	}
	return ""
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
	// Every host at once: one that does not answer only leaves its own apps
	// without containers.
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		errs  []error
		byApp = map[string][]Owned{}
	)
	for _, host := range slices.Sorted(maps.Keys(hosts)) {
		wg.Go(func() {
			h, err := s.link(ctx, host)
			var cs []Owned
			if err == nil {
				cs, err = containers(ctx, h, newLooked(s.Record))
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", host, err))
				return
			}
			for _, c := range cs {
				byApp[c.App] = append(byApp[c.App], c)
			}
		})
	}
	wg.Wait()
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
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
