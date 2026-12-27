package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// atOnce is how many questions Docker gets at the same time.
	atOnce     = 4
	atOnceFar  = 10 // of a server: there it is the way that takes long
	farLonger  = 6  // times as long as this computer's Docker may take
	statsLimit = 5 * time.Second
	listLimit  = 10 * time.Second
	// What costs Docker something: the sizes of containers and logs.
	sizesEvery = 15 * time.Minute
	sizesFirst = 30 * time.Second
	sizesLimit = 3 * time.Minute
	// Events come in bursts, as when a project starts: they are gathered,
	// and the list is read at most this often for them.
	gather      = 200 * time.Millisecond
	listAtMost  = 2 * time.Second
	listSeldom  = 10 * time.Second // of a server that nobody looks at
	eventsAgain = 2 * time.Second
	// leastApart is the least time between two readings that make a rate.
	leastApart = time.Second
	// The whole list is dear: Docker 29 takes some 5 ms of CPU time for each
	// container in it, stopped ones too, and a hundred times less for one's
	// counters. So it is read once, then only the containers that events name,
	// and the whole again now and then in case one was missed; more often
	// while there are no events.
	wholeEvery = 5 * time.Minute
	blindEvery = 30 * time.Second
	// manyChanged is when the whole list is less trouble than naming them.
	manyChanged = 50
)

// box is one container as the service knows it.
type box struct {
	c     Container // without what view adds
	setup *Setup
	// needs are the Compose services it depends on.
	needs []string
	// listed is Docker's own word for the state, to see a change.
	listed string
	prev   *reading
	usage  *Usage
}

// running says whether it has something to measure.
func (b *box) running() bool {
	return b.c.State == StateRunning || b.c.State == StateUnhealthy || b.c.State == StatePaused
}

// listed is a container in Docker's list.
type listed struct {
	ID      string `json:"Id"`
	Names   []string
	Image   string
	Created int64
	State   string
	Status  string
	Labels  map[string]string
	SizeRw  int64
	Ports   []struct {
		IP          string
		PrivatePort int
		PublicPort  int
		Type        string
	}
}

func (l listed) name() string {
	for _, n := range l.Names {
		// With the old links, a container also has names below another's.
		if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
			return n
		}
	}
	return l.ID[:min(12, len(l.ID))]
}

// state is the dashboard's word for a state of Docker's.
func state(docker, status string) string {
	switch docker {
	case "running":
		if strings.Contains(status, "(unhealthy)") {
			return StateUnhealthy
		}
		return StateRunning
	case "restarting":
		return StateRestarting
	case "paused":
		return StatePaused
	}
	return StateStopped // exited, created, dead, removing
}

func (l listed) ports() []Port {
	out := []Port{}
	for _, p := range l.Ports {
		out = addPort(out, p.IP, p.PublicPort, p.PrivatePort, p.Type)
	}
	return sortPorts(out)
}

// addPort adds a port once: Docker names it for IPv4 and for IPv6.
func addPort(ports []Port, ip string, host, container int, protocol string) []Port {
	open := host != 0 && !loopback(ip)
	for i, p := range ports {
		if p.Host == host && p.Container == container && p.Protocol == protocol {
			ports[i].Open = p.Open || open
			return ports
		}
	}
	return append(ports, Port{Host: host, Container: container, Protocol: protocol, Open: open})
}

func sortPorts(ports []Port) []Port {
	slices.SortFunc(ports, func(a, b Port) int {
		return cmp.Or(cmp.Compare(a.Container, b.Container), cmp.Compare(a.Host, b.Host), strings.Compare(a.Protocol, b.Protocol))
	})
	return ports
}

func loopback(ip string) bool {
	a := net.ParseIP(ip)
	return a != nil && a.IsLoopback()
}

// inspected is what is read of a container's setup.
type inspected struct {
	Created      time.Time
	Path         string
	Args         []string
	RestartCount int
	State        struct {
		StartedAt  time.Time
		FinishedAt time.Time
		ExitCode   int
		OOMKilled  bool
	}
	Config struct {
		Image      string
		Env        []string
		WorkingDir string
		User       string
	}
	HostConfig struct {
		NetworkMode   string
		RestartPolicy struct{ Name string }
		Memory        int64
		NanoCpus      int64
		CpuQuota      int64
		CpuPeriod     int64
		LogConfig     struct {
			Type   string
			Config map[string]string
		}
		PortBindings map[string][]struct{ HostIp, HostPort string }
	}
	Mounts []struct {
		Type, Name, Source, Destination string
		RW                              bool
	}
	NetworkSettings struct {
		Networks map[string]struct{ IPAddress string }
	}
}

// ports are the ports a stopped container has when it runs.
func (in inspected) ports() []Port {
	out := []Port{}
	for port, binds := range in.HostConfig.PortBindings {
		n, protocol, _ := strings.Cut(port, "/")
		container, err := strconv.Atoi(n)
		if err != nil {
			continue
		}
		for _, b := range binds {
			host, _ := strconv.Atoi(b.HostPort) // "" is any free one
			out = addPort(out, b.HostIp, host, container, cmp.Or(protocol, "tcp"))
		}
	}
	return sortPorts(out)
}

// logCap is the most a container's log can take, 0 when it can grow for ever.
func (in inspected) logCap() int64 {
	size, files := int64(0), int64(1)
	switch in.HostConfig.LogConfig.Type {
	case "json-file":
	case "local":
		size, files = 20<<20, 5
	default:
		return 0
	}
	if v := parseSize(in.HostConfig.LogConfig.Config["max-size"]); v > 0 {
		size = v
	}
	if n, err := strconv.ParseInt(in.HostConfig.LogConfig.Config["max-file"], 10, 64); err == nil && n > 0 {
		files = n
	}
	return size * files
}

// parseSize reads Docker's "10m".
func parseSize(s string) int64 {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "b")
	unit := int64(1)
	if n := len(s); n > 0 {
		if i := strings.IndexByte("kmgt", s[n-1]); i >= 0 {
			unit, s = 1<<(10*(i+1)), s[:n-1]
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0
	}
	return int64(f * float64(unit))
}

// stats is what is read of a container's counters.
type stats struct {
	Read     time.Time `json:"read"`
	CPUStats struct {
		CPUUsage struct {
			Total uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
	} `json:"cpu_stats"`
	MemoryStats struct {
		Usage int64 `json:"usage"`
		Stats struct {
			InactiveFile      int64 `json:"inactive_file"`       // cgroup v2
			TotalInactiveFile int64 `json:"total_inactive_file"` // v1
		} `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		In  uint64 `json:"rx_bytes"`
		Out uint64 `json:"tx_bytes"`
	} `json:"networks"`
	Blkio struct {
		Bytes []struct {
			Op    string `json:"op"`
			Value uint64 `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
}

// reading is one container's counters at one time.
type reading struct {
	at                   time.Time // by Docker's clock
	cpu                  uint64    // nanoseconds
	memory               int64
	in, out, read, wrote uint64
}

func (s stats) reading() reading {
	r := reading{at: s.Read, cpu: s.CPUStats.CPUUsage.Total, memory: s.MemoryStats.Usage}
	// What the kernel keeps of files it can drop at once is not in use.
	idle := s.MemoryStats.Stats.InactiveFile
	if idle == 0 {
		idle = s.MemoryStats.Stats.TotalInactiveFile
	}
	if idle < r.memory {
		r.memory -= idle
	}
	for _, n := range s.Networks { // none with the host's network
		r.in += n.In
		r.out += n.Out
	}
	for _, b := range s.Blkio.Bytes {
		switch strings.ToLower(b.Op) {
		case "read":
			r.read += b.Value
		case "write":
			r.wrote += b.Value
		}
	}
	return r
}

// take makes a usage of r and the reading before it. ok is false when there
// is none to compare with: it is the first, or the container started again.
func (b *box) take(r reading, at time.Time) bool {
	prev := b.prev
	if prev == nil || r.cpu < prev.cpu || r.at.Before(prev.at) {
		b.prev, b.usage = &r, nil
		return false
	}
	secs := r.at.Sub(prev.at).Seconds()
	if secs < leastApart.Seconds() {
		return false
	}
	// One counter can start again alone, as when a network is taken away.
	rate := func(now, before uint64) float64 {
		if now < before {
			return 0
		}
		return float64(now-before) / secs
	}
	b.usage = &Usage{At: at, CPU: rate(r.cpu, prev.cpu) / 1e9 * 100, Memory: r.memory,
		NetIn: rate(r.in, prev.in), NetOut: rate(r.out, prev.out),
		DiskRead: rate(r.read, prev.read), DiskWrite: rate(r.wrote, prev.wrote)}
	b.prev = &r
	return true
}

const (
	labelProject = "com.docker.compose.project"
	labelService = "com.docker.compose.service"
	labelNeeds   = "com.docker.compose.depends_on"
)

// newBox puts together what Docker says of a container.
func newBox(l listed, in inspected) *box {
	b := &box{listed: l.State, c: Container{
		ID: l.ID, Name: l.name(), Image: l.Image, Project: l.Labels[labelProject], Service: l.Labels[labelService],
		Since: in.State.StartedAt, Restarts: in.RestartCount, Restart: cmp.Or(in.HostConfig.RestartPolicy.Name, "no"),
		DependsOn: []string{}, MemLimit: in.HostConfig.Memory, LogCap: in.logCap(),
	}}
	b.update(l)
	b.c.OOMKilled = in.State.OOMKilled && !b.running()
	if strings.HasPrefix(l.Image, "sha256:") && in.Config.Image != "" {
		b.c.Image = in.Config.Image // its tag went to a newer one
	}
	if b.c.State == StateStopped {
		b.c.Ports = in.ports()
		b.c.Since = in.State.FinishedAt
		if l.State == "created" || b.c.Since.Year() <= 1 {
			b.c.Since = in.Created
		} else {
			b.c.Exit = &in.State.ExitCode
		}
	}
	switch h := in.HostConfig; {
	case h.NanoCpus > 0:
		b.c.CPULimit = float64(h.NanoCpus) / 1e9
	case h.CpuQuota > 0:
		b.c.CPULimit = float64(h.CpuQuota) / float64(cmp.Or(h.CpuPeriod, 100000))
	}
	for need := range strings.SplitSeq(l.Labels[labelNeeds], ",") {
		if need, _, _ = strings.Cut(need, ":"); need != "" {
			b.needs = append(b.needs, need)
		}
	}
	b.c.Temporary, b.c.tests = isTemporary(l.Labels), testMarkOf(l.Labels, b.c.Image)
	b.setup = newSetup(in)
	return b
}

// isTemporary says whether labels are those of a test container.
func isTemporary(labels map[string]string) bool {
	_, session := labels["org.testcontainers.session-id"]
	mark := labels[TemporaryLabel]
	return session || labels[labelTests] == "true" || mark != "" && mark != "false" && mark != "0"
}

// update takes what the list alone tells, for a container that is otherwise
// as it was.
func (b *box) update(l listed) {
	b.c.Name = l.name()
	b.c.State = state(l.State, l.Status)
	if b.c.State != StateStopped {
		b.c.Ports = l.ports()
	}
}

// readChanged reads the containers that events named, or all of them when
// that was asked for, and inspects what is new or changed.
func (s *Service) readChanged(ctx context.Context, c *Client) error {
	s.mu.Lock()
	whole := s.dirtyAll || len(s.stale) > manyChanged
	var ids []string
	for id := range s.stale {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	switch {
	case whole:
		return s.readList(ctx, c, nil)
	case len(ids) == 0:
		return nil // read meanwhile
	}
	return s.readList(ctx, c, ids)
}

// readList reads the containers with these IDs, or all of them for nil.
func (s *Service) readList(ctx context.Context, c *Client, ids []string) error {
	ctx, cancel := context.WithTimeout(ctx, s.allow(listLimit))
	defer cancel()
	s.mu.Lock()
	stale, dirty, all := s.stale, s.dirty, s.dirtyAll
	was := make(map[string]string, len(s.boxes)) // Docker's word for the state
	for id, b := range s.boxes {
		was[id] = b.listed
	}
	s.stale, s.dirty, s.dirtyAll = map[string]bool{}, map[string]bool{}, false
	s.mu.Unlock()
	again := func() { // not read: still to be done
		s.mu.Lock()
		for id := range stale {
			s.stale[id] = true
		}
		for id := range dirty {
			s.dirty[id] = true
		}
		s.dirtyAll = s.dirtyAll || all
		s.mu.Unlock()
	}

	q := url.Values{"all": {"1"}}
	if ids != nil {
		filter, _ := json.Marshal(map[string][]string{"id": ids})
		q.Set("filters", string(filter))
	}
	var list []listed
	if err := c.Get(ctx, "/containers/json", q, &list); err != nil {
		again()
		return err
	}
	fresh, failed := make([]*box, len(list)), make([]bool, len(list))
	s.each(len(list), func(i int) {
		l := list[i]
		if word, ok := was[l.ID]; ok && !all && !dirty[l.ID] && word == l.State {
			return
		}
		var in inspected
		if err := c.Get(ctx, "/containers/"+l.ID+"/json", nil, &in); err != nil {
			failed[i] = true
			return
		}
		fresh[i] = newBox(l, in)
	})
	if err := ctx.Err(); err != nil {
		again()
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	boxes := make(map[string]*box, len(list))
	if ids != nil {
		boxes = maps.Clone(s.boxes)
		for _, id := range ids {
			delete(boxes, id) // comes back, unless it is gone
		}
	}
	for i, l := range list {
		if failed[i] {
			s.stale[l.ID], s.dirty[l.ID] = true, true
			s.ask()
		}
		b, was := fresh[i], s.boxes[l.ID]
		switch {
		case b != nil && was != nil:
			b.c.Written, b.c.LogSize = was.c.Written, was.c.LogSize
			if b.c.Since.Equal(was.c.Since) && b.running() {
				b.prev, b.usage = was.prev, was.usage
			}
		case b == nil && was != nil:
			b = was
			b.update(l)
		case b == nil:
			continue // gone between the two questions
		}
		if !b.running() {
			b.prev, b.usage = nil, nil
		}
		boxes[l.ID] = b
	}
	s.boxes, s.listAt = boxes, s.now()
	return nil
}

// allow is how long something may take that takes d at most here. Each answer
// of a server on the other side of the world can take a second or two.
func (s *Service) allow(d time.Duration) time.Duration {
	if s.server != nil {
		return farLonger * d
	}
	return d
}

// each is the function each, with more at a time for a server.
func (s *Service) each(n int, do func(int)) {
	if s.server != nil {
		eachOf(atOnceFar, n, do)
		return
	}
	each(n, do)
}

// each runs do for 0 to n-1, atOnce at a time.
func each(n int, do func(int)) { eachOf(atOnce, n, do) }

func eachOf(most, n int, do func(int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(most, n) {
		wg.Go(func() {
			for i := range next {
				do(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

// readStats reads the counters of the running containers, or with first only
// of those that have none yet, for the next round to compare with.
func (s *Service) readStats(ctx context.Context, c *Client, first bool) {
	at := s.now()
	s.mu.Lock()
	var ids []string
	for id, b := range s.boxes {
		if b.running() && (!first || b.prev == nil) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	// one-shot: without it Docker waits a second to make a rate of its own.
	q := url.Values{"stream": {"false"}, "one-shot": {"true"}}
	s.each(len(ids), func(i int) {
		ctx, cancel := context.WithTimeout(ctx, s.allow(statsLimit))
		defer cancel()
		var st stats
		if err := c.Get(ctx, "/containers/"+ids[i]+"/stats", q, &st); IsNotFound(err) || err == nil && st.Read.Year() <= 1 {
			s.changed(ids[i], true) // it ended, unseen
			return
		} else if err != nil {
			return // if it is Docker, health tells
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		b, r := s.boxes[ids[i]], st.reading()
		if b == nil || !b.running() {
			return
		}
		if b.prev != nil && r.cpu < b.prev.cpu {
			s.stale[ids[i]], s.dirty[ids[i]] = true, true // it started again, unseen
			s.ask()
		}
		var from time.Time
		if s.server != nil && b.usage != nil {
			from = b.usage.At
		}
		if b.take(r, at) {
			s.store.addSpan(b.c.Name, from, at, sample{cpu: b.usage.CPU, memory: b.usage.Memory, in: b.usage.NetIn, out: b.usage.NetOut})
			s.peaks[b.c.Name] = max(s.peaks[b.c.Name], b.usage.Memory)
		}
	})
}

// connected reads once what does not change while Docker runs.
func (s *Service) connected(ctx context.Context, c *Client) {
	ctx, cancel := context.WithTimeout(ctx, s.allow(listLimit))
	defer cancel()
	var v struct{ Version, Arch string }
	var info struct {
		NCPU          int
		MemTotal      int64
		DockerRootDir string
	}
	if err := c.Get(ctx, "/version", nil, &v); err != nil {
		s.log.Debug("docker: cannot read its version", "err", err)
	}
	if err := c.Get(ctx, "/info", nil, &info); err != nil {
		s.log.Debug("docker: cannot read what it runs on", "err", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Version = v.Version
	s.about = Machine{CPUs: info.NCPU, Memory: info.MemTotal, Arch: arch(v.Arch)}
	s.root, s.counts = info.DockerRootDir, cpuCount{}
	s.dirtyAll = true // events were missed
}

// readMachine measures what Docker runs on.
func (s *Service) readMachine(ctx context.Context, at time.Time) {
	ctx, cancel := context.WithTimeout(ctx, machineLimit)
	defer cancel()
	s.mu.Lock()
	p, about, root, before := s.place, s.about, s.root, s.counts
	s.mu.Unlock()
	l, err := s.sys.readLoad(ctx, p, root, before == cpuCount{})
	if err != nil {
		s.log.Debug("docker: the machine it runs on was not measured", "err", err)
		return
	}
	last := l.counts[len(l.counts)-1]
	if len(l.counts) > 1 {
		before = l.counts[0]
	}
	percent, ok := share(before, last)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.place != p {
		return
	}
	s.counts = last
	if !ok {
		s.counts = cpuCount{} // it started again: two readings next time
		return
	}
	m := about
	if m.Memory == 0 {
		m.Memory = l.total
	}
	m.CPU, m.MemoryUsed, m.Disk, m.DiskUsed = percent, max(0, l.total-l.free), l.disk, l.used
	s.status.Machine, s.status.At = &m, at.UTC()
	s.store.add(machineName, at, sample{cpu: percent, memory: m.MemoryUsed})
}

// readSizes reads how much each container wrote, and its log. Docker walks
// through every container's files for it.
func (s *Service) readSizes(ctx context.Context, c *Client) {
	ctx, cancel := context.WithTimeout(ctx, sizesLimit)
	defer cancel()
	s.mu.Lock()
	p, root := s.place, s.root
	s.mu.Unlock()
	var list []listed
	if err := c.Get(ctx, "/containers/json", url.Values{"all": {"1"}, "size": {"1"}}, &list); err != nil {
		s.log.Debug("docker: the containers' sizes were not read", "err", err)
		return
	}
	var logs map[string]int64
	if s.server == nil { // on a server they are root's
		logs = s.sys.logSizes(ctx, p, root)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range list {
		if b := s.boxes[l.ID]; b != nil {
			b.c.Written, b.c.LogSize = l.SizeRw, logs[l.ID]
		}
	}
}

// fromInside takes the containers as read through the virtual machine while
// Docker does not answer here: their states are true, the rest is as it was.
func (s *Service) fromInside(rows []vmRow, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	boxes := make(map[string]*box, len(rows))
	for _, r := range rows {
		b := s.boxes[r.ID]
		if b == nil {
			b = &box{c: Container{ID: r.ID, Name: r.Names, Image: r.Image, Project: r.label(labelProject), Service: r.label(labelService),
				Ports: []Port{}, DependsOn: []string{}}}
		}
		now := state(r.State, r.Status)
		if stopped := now == StateStopped; stopped != (b.c.State == StateStopped) || b.c.Since.IsZero() {
			b.c.Since, b.c.Exit = at, nil // about: ferrybox did not see it happen
			if stopped {
				b.c.Exit = r.exit()
			}
		}
		b.c.State, b.listed = now, r.State
		b.prev = nil
		if !b.running() {
			b.usage = nil
		}
		boxes[r.ID] = b
	}
	s.boxes, s.listAt = boxes, at
}

// changed has one container read again, and inspected too with setup.
func (s *Service) changed(id string, setup bool) {
	s.mu.Lock()
	s.stale[id] = true
	if setup {
		s.dirty[id] = true
	}
	s.mu.Unlock()
	s.ask()
}

// follow reads Docker's events, and has the containers they name read again.
// It closes open when the first ones can come, and ends with ctx.
func (s *Service) follow(ctx context.Context, c *Client, open chan<- struct{}) {
	following := func(n int) {
		s.mu.Lock()
		s.following += n
		s.mu.Unlock()
	}
	filter, _ := json.Marshal(map[string][]string{"type": {"container"},
		// Not the exec ones: every health check makes three. kill is someone
		// asking a container to stop.
		"event": {"create", "start", "kill", "die", "pause", "unpause", "destroy", "rename", "update", "health_status", "oom"}})
	since := ""
	for ctx.Err() == nil {
		q := url.Values{"filters": {string(filter)}}
		if since != "" {
			q.Set("since", since)
		}
		body, err := c.Stream(ctx, "GET", "/events", q, nil)
		if err == nil {
			following(1)
			if open != nil {
				close(open)
				open = nil
			}
			since = s.events(body, since)
			body.Close()
			following(-1)
		}
		select {
		case <-ctx.Done():
		case <-time.After(eventsAgain):
		}
	}
}

// pastFor is how far back Docker is asked for containers that ended for
// memory. It remembers its last 256 events of all kinds.
const pastFor = 24 * time.Hour

// recall tells of the containers that ended for memory before ferrybox was
// connected, as far as Docker remembers.
func (s *Service) recall(ctx context.Context, c *Client) {
	if len(s.heard) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, s.allow(statsLimit))
	defer cancel()
	now := s.now()
	filter, _ := json.Marshal(map[string][]string{"type": {"container"}, "event": {"oom"}})
	body, err := c.Stream(ctx, "GET", "/events", url.Values{"filters": {string(filter)},
		"since": {strconv.FormatInt(now.Add(-pastFor).Unix(), 10)}, "until": {strconv.FormatInt(now.Unix(), 10)}}, nil)
	if err != nil {
		return
	}
	defer body.Close()
	dec := json.NewDecoder(io.LimitReader(body, maxAnswer))
	for {
		var e struct {
			Action string
			Actor  struct {
				ID         string
				Attributes struct{ Name string }
			}
			TimeNano int64 `json:"timeNano"`
		}
		if dec.Decode(&e) != nil {
			return
		}
		if e.Action != "oom" || e.TimeNano <= 0 {
			continue
		}
		for _, do := range s.heard {
			do(Event{At: time.Unix(0, e.TimeNano).UTC(), Action: e.Action, ID: e.Actor.ID, Name: e.Actor.Attributes.Name, Past: true})
		}
	}
}

// events reads the stream to its end, and gives back where to go on.
func (s *Service) events(body io.Reader, since string) string {
	dec := json.NewDecoder(body)
	for {
		var e struct {
			Action string
			Actor  struct {
				ID         string
				Attributes struct{ Name, ExitCode string }
			}
			TimeNano int64 `json:"timeNano"`
		}
		if dec.Decode(&e) != nil {
			return since
		}
		if e.TimeNano > 0 {
			next := e.TimeNano + 1
			since = fmt.Sprintf("%d.%09d", next/1e9, next%1e9)
		}
		s.changed(e.Actor.ID, !strings.HasPrefix(e.Action, "health_status"))
		if len(s.heard) == 0 {
			continue
		}
		ev := Event{At: time.Unix(0, e.TimeNano).UTC(), Action: e.Action, ID: e.Actor.ID, Name: e.Actor.Attributes.Name}
		if n, err := strconv.Atoi(e.Actor.Attributes.ExitCode); err == nil {
			ev.Exit = &n
		}
		for _, do := range s.heard {
			do(ev)
		}
	}
}

// collect is the loop that keeps the containers and the machine up to date.
func (s *Service) collect(ctx context.Context) {
	var (
		client   *Client
		epoch    int
		stop     = func() {}
		listAt   time.Time // the last list
		wholeAt  time.Time // the last whole one
		minute   int64     // the last machine reading
		sizesDue time.Time
		waiting  <-chan time.Time // for the rest of a burst of events
		side     sync.WaitGroup   // what may take longer than a round
		busy     = make(chan struct{}, 1)
	)
	defer side.Wait()
	defer func() { stop() }()
	aside := func(do func()) bool {
		select {
		case busy <- struct{}{}:
		default:
			return false // the last one still goes on
		}
		side.Go(func() { defer func() { <-busy }(); do() })
		return true
	}
	list := func(whole bool) {
		listAt = time.Now()
		read := s.readChanged
		if whole {
			wholeAt = listAt
			read = func(ctx context.Context, c *Client) error { return s.readList(ctx, c, nil) }
		}
		if err := read(ctx, client); err != nil && ctx.Err() == nil {
			s.log.Debug("docker: the containers were not read", "err", err)
			wholeAt = time.Time{} // all of them with the next round
		}
		s.readStats(ctx, client, true)
	}
	tick := time.NewTimer(s.untilNext(s.now()))
	defer tick.Stop()
	for {
		round := false
		select {
		case <-ctx.Done():
			return
		case <-s.turned:
		case <-s.asked:
			if waiting == nil {
				most := listAtMost
				if s.slow(s.now()) {
					most = listSeldom
				}
				waiting = time.After(max(gather, most-time.Since(listAt)))
			}
			continue
		case <-waiting:
			waiting = nil
			if client != nil {
				list(false)
			}
			continue
		case <-tick.C:
			round = true
		case <-s.hurry:
			round = true
		}
		c, now := s.usable()
		if now != epoch {
			stop()
			stop = func() {}
			client, epoch = c, now
			if client != nil {
				s.connected(ctx, client)
				ectx, cancel := context.WithCancel(ctx)
				stop = cancel
				open := make(chan struct{})
				side.Go(func() { s.follow(ectx, c, open) })
				// The list comes after the events begin, so that nothing falls
				// in between.
				select {
				case <-open:
				case <-time.After(eventsAgain):
				case <-ctx.Done():
				}
				list(true)
				s.recall(ctx, client)
				sizesDue, minute = time.Now().Add(sizesFirst), 0
			}
		}
		if client != nil && (round || minute == 0) {
			at := s.now()
			if round {
				known := s.current(at)
				if since := time.Since(wholeAt); since > wholeEvery || since > blindEvery && !known {
					list(true)
				}
				s.readStats(ctx, client, false)
			}
			if s.server != nil {
				minute = 1 // no round out of turn for the machine
				s.mu.Lock()
				root := s.root
				s.mu.Unlock()
				if s.server.diskDue(at) {
					aside(func() {
						if err := s.server.readDisk(ctx, root, at); err != nil && ctx.Err() == nil {
							s.log.Debug("docker: the server's disk was not measured", "err", err)
						}
					})
				}
				s.serverMachine(at)
			} else if m := at.Unix() / 60; m != minute && aside(func() { s.readMachine(ctx, at) }) {
				minute = m
			}
			// What containers wrote costs Docker much to find: on a server only
			// while somebody looks.
			if time.Now().After(sizesDue) && (s.server == nil || s.server.watched(at)) && aside(func() { s.readSizes(ctx, c) }) {
				sizesDue = time.Now().Add(sizesEvery)
			}
		}
		if round {
			s.tellRound(s.now())
			tick.Reset(s.untilNext(s.now()))
		}
	}
}

// current says whether events keep the list true, and if so, notes that it is
// as of at.
func (s *Service) current(at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Events alone make no list: the first one may still be to be read.
	if s.following > 0 && s.client != nil && !s.listAt.IsZero() {
		s.listAt = at
	}
	return s.following > 0
}

// slow says whether this is a server that nobody looks at now.
func (s *Service) slow(now time.Time) bool { return s.server != nil && !s.server.watched(now) }

// Asked notes that somebody looks at this place, on a page or in a terminal.
// A server is measured often only then, and at once when nobody did before.
func (s *Service) Asked() {
	if s.server != nil && s.server.look(s.now()) && s.hurry != nil {
		wake(s.hurry)
	}
}

// untilNext is the time to the next round. The slow ones come at the end of
// each minute, just before it is written.
func (s *Service) untilNext(now time.Time) time.Duration {
	if !s.slow(now) {
		return untilRound(now)
	}
	d := slowRound - time.Duration((now.UnixNano()+int64(slotLength/2))%int64(slowRound))
	if d < slotLength {
		d += slowRound
	}
	return d
}

// untilRound is the time to the next round. Rounds are in the middle of the
// history's 10 seconds, so that one that comes a little late or early still
// falls into its own.
func untilRound(now time.Time) time.Duration {
	const mid = slotLength / 2
	d := slotLength - (time.Duration(now.UnixNano())+slotLength-mid)%slotLength
	if d < slotLength/4 {
		d += slotLength // the timer was a little early for this one
	}
	return d
}
