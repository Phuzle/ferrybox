package docker

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime/metrics"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// Detail is the body of GET /v1/docker/containers/{name}.
type Detail struct {
	Container
	// Health and At are as in Containers.
	Health Health    `json:"health"`
	At     time.Time `json:"at"`
	// Setup is nil for a container that was only seen through the virtual
	// machine, while Docker did not answer.
	Setup *Setup `json:"setup"`
}

// Setup is how a container was made. What looks secret is left out.
type Setup struct {
	Created  time.Time `json:"created"`
	Command  []string  `json:"command"`
	Folder   string    `json:"folder,omitempty"` // the working directory
	User     string    `json:"user,omitempty"`
	Env      []EnvVar  `json:"env"`
	Mounts   []Mount   `json:"mounts"`
	Networks []Network `json:"networks"`
}

// Mount is a folder or volume in a container.
type Mount struct {
	Type     string `json:"type"` // bind, volume, tmpfs
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// Network is a network that a container is in.
type Network struct {
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
}

func newSetup(in inspected) *Setup {
	s := &Setup{Created: in.Created, Command: HideArgs(append([]string{in.Path}, in.Args...)), Folder: in.Config.WorkingDir, User: in.Config.User,
		Env: HideEnv(in.Config.Env), Mounts: []Mount{}, Networks: []Network{}}
	for _, m := range in.Mounts {
		source := m.Source
		if m.Name != "" {
			source = m.Name // a volume's folder is Docker's business
		}
		s.Mounts = append(s.Mounts, Mount{Type: m.Type, Source: source, Target: m.Destination, ReadOnly: !m.RW})
	}
	for name, n := range in.NetworkSettings.Networks {
		s.Networks = append(s.Networks, Network{Name: name, Address: n.IPAddress})
	}
	slices.SortFunc(s.Mounts, func(a, b Mount) int { return strings.Compare(a.Target, b.Target) })
	slices.SortFunc(s.Networks, func(a, b Network) int { return strings.Compare(a.Name, b.Name) })
	return s
}

// OwnUsage is the body of GET /v1/docker/usage: what ferrybox itself takes,
// all of it and not only for Docker.
type OwnUsage struct {
	At     time.Time `json:"at"`
	CPU    float64   `json:"cpu"`    // percent of one core, over the last minute
	Memory int64     `json:"memory"` // bytes
	// History is what the usage history takes of the disk, in bytes.
	History int64 `json:"history"`
}

// own measures ferrybox itself.
type own struct {
	at     time.Time
	used   time.Duration
	cpu    float64
	sizeAt time.Time
	size   int64
}

func (o *own) measure(now time.Time) {
	used, ok := cpuTime()
	if !ok {
		return
	}
	if d := now.Sub(o.at); !o.at.IsZero() && d > 0 {
		o.cpu = 100 * float64(used-o.used) / float64(d)
	}
	o.at, o.used = now, used
}

// ownMemory is what this process has in memory.
func ownMemory() int64 {
	if b, err := os.ReadFile("/proc/self/statm"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 1 {
			if pages, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				return pages * int64(os.Getpagesize())
			}
		}
	}
	// Elsewhere what Go has from the system and did not give back, which is
	// nearly all of it.
	m := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(m)
	return int64(m[0].Value.Uint64() - m[1].Value.Uint64())
}

// sizeEvery is how long the size of the history is remembered.
const sizeEvery = 10 * time.Minute

func (s *Service) ownUsage(ctx context.Context) (OwnUsage, error) {
	s.mu.Lock()
	o := s.own
	s.mu.Unlock()
	now := s.now()
	if o.sizeAt.IsZero() || now.Sub(o.sizeAt).Abs() > sizeEvery {
		size, err := s.store.size(ctx)
		if err != nil {
			return OwnUsage{}, err
		}
		s.mu.Lock()
		s.own.size, s.own.sizeAt = size, now
		o = s.own
		s.mu.Unlock()
	}
	return OwnUsage{At: now.UTC(), CPU: round2(o.cpu), Memory: ownMemory(), History: o.size}, nil
}

// statusLocked is a copy of the status to give away.
func (s *Service) statusLocked() Status {
	st := s.status
	st.Evidence = append([]Check{}, st.Evidence...)
	if st.Health == "" {
		st.Health = Checking // not started yet
	}
	if st.Kind == "" {
		st.Kind = KindLocal
	}
	if st.Machine != nil {
		m := *st.Machine
		m.CPU = round2(m.CPU)
		st.Machine = &m
	}
	return st
}

// view is b as it is shown.
func (s *Service) view(b *box) Container {
	c := b.c
	c.DependsOn = []string{}
	for _, need := range b.needs {
		for _, o := range s.boxes {
			if o.c.Project == c.Project && o.c.Service == need {
				c.DependsOn = append(c.DependsOn, o.c.Name)
			}
		}
	}
	slices.Sort(c.DependsOn)
	if b.usage != nil {
		u := *b.usage
		u.At = u.At.UTC()
		u.CPU, u.NetIn, u.NetOut, u.DiskRead, u.DiskWrite = round2(u.CPU), round2(u.NetIn), round2(u.NetOut), round2(u.DiskRead), round2(u.DiskWrite)
		c.Usage = &u
	}
	c.MemPeak = s.peaks[c.Name]
	c.Protected = s.protects(&c)
	// All of the machine is no limit. Docker cannot take one away, so that is
	// what "no limit" becomes.
	if m := s.about; m.Memory > 0 && c.MemLimit >= m.Memory {
		c.MemLimit = 0
	}
	if m := s.about; m.CPUs > 0 && c.CPULimit >= float64(m.CPUs) {
		c.CPULimit = 0
	}
	if s.status.Health == Stopped {
		// Nothing runs without the machine it runs in.
		c.State, c.Usage = StateStopped, nil
	}
	return c
}

// listHealth is the health for who shows containers. Docker can answer some
// seconds before its first list is read, longer on a server far away: until
// then nobody knows what runs there, and "healthy" with none would be wrong.
func (s *Service) listHealth() Health {
	h := s.statusLocked().Health
	if h == Healthy && s.listAt.IsZero() {
		return Checking
	}
	return h
}

// Containers is the list as it is now, by name.
func (s *Service) Containers() Containers {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Containers{Health: s.listHealth(), At: s.listAt.UTC(), Containers: make([]Container, 0, len(s.boxes))}
	for _, b := range s.boxes {
		out.Containers = append(out.Containers, s.view(b))
	}
	slices.SortFunc(out.Containers, func(a, b Container) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// errNoContainer is for a name that Docker does not have.
var errNoContainer = errors.New("there is no container with that name")

// find is the container with this name, or whose ID begins with it.
func (s *Service) find(name string) (Detail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var hit *box
	for id, b := range s.boxes {
		if b.c.Name == name {
			hit = b
			break
		}
		if len(name) >= 12 && strings.HasPrefix(id, name) {
			hit = b
		}
	}
	if hit == nil {
		return Detail{}, errNoContainer
	}
	return Detail{Container: s.view(hit), Health: s.statusLocked().Health, At: s.listAt.UTC(), Setup: hit.setup}, nil
}

// engineRoutes only read: on HTTP behind the dashboard session, and on the
// socket.
//
//	GET /v1/docker                              Status
//	GET /v1/docker/containers                   Containers
//	GET /v1/docker/containers/{name}            Detail
//	GET /v1/docker/history                      ?range=1h|24h|7d|30d|1y, Series of the machine
//	GET /v1/docker/containers/{name}/history    the same, of one container
//	GET /v1/docker/usage                        OwnUsage
func (s *Service) engineRoutes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/docker", Handler: s.answer(func(*http.Request) (any, error) {
			_, st := s.Client()
			return st, nil
		})},
		{Pattern: "GET /v1/docker/containers", Handler: s.answer(func(*http.Request) (any, error) { return s.Containers(), nil })},
		{Pattern: "GET /v1/docker/containers/{name}", Handler: s.answer(func(r *http.Request) (any, error) { return s.find(r.PathValue("name")) })},
		{Pattern: "GET /v1/docker/history", Handler: s.answer(s.serveHistory)},
		{Pattern: "GET /v1/docker/containers/{name}/history", Handler: s.answer(s.serveHistory)},
		{Pattern: "GET /v1/docker/usage", Handler: s.answer(func(r *http.Request) (any, error) { return s.ownUsage(r.Context()) })},
	}
}

var errRange = errors.New("range: use " + Ranges())

func (s *Service) serveHistory(r *http.Request) (any, error) {
	p := spans[1]
	if v := r.URL.Query().Get("range"); v != "" {
		var ok bool
		if p, ok = spanNamed(v); !ok {
			return nil, errRange
		}
	}
	name := r.PathValue("name")
	if name == "" {
		return s.store.series(r.Context(), machineName, p)
	}
	out, err := s.store.series(r.Context(), name, p)
	if errors.Is(err, errNoSeries) {
		// By its ID; or one that never ran, which has an empty history.
		d, ferr := s.find(name)
		if ferr != nil {
			return nil, err
		}
		if out, err = s.store.series(r.Context(), d.Name, p); errors.Is(err, errNoSeries) {
			return s.store.empty(p), nil
		}
	}
	return out, err
}

func (s *Service) answer(do func(*http.Request) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.store == nil {
			api.WriteJSON(w, http.StatusServiceUnavailable, api.Error{Error: errOff.Error()})
			return
		}
		v, err := do(r)
		code := http.StatusInternalServerError
		switch {
		case err == nil:
			api.WriteJSON(w, http.StatusOK, v)
			return
		case errors.Is(err, errNoContainer), errors.Is(err, errNoSeries):
			code = http.StatusNotFound
		case errors.Is(err, errRange):
			code = http.StatusBadRequest
		}
		api.WriteJSON(w, code, api.Error{Error: err.Error()})
	})
}
