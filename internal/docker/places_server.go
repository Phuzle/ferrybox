package docker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProviderServer is the provider of a Docker on a server.
const ProviderServer = "server"

const (
	// watchedFor is how long after somebody asked for a server it is measured
	// every 10 seconds. Else it is once a minute.
	watchedFor = 60 * time.Second
	slowRound  = time.Minute
	slowPing   = 20 * time.Second
	// serverPing is what Docker gets to answer over the internet.
	serverPing = 8 * time.Second
	// againEvery is the least time between two logins that look why Docker
	// does not answer, and againSeldom while nobody looks at it here.
	againEvery  = time.Minute
	againSeldom = 5 * time.Minute
	// diskEvery is how often df runs there while somebody looks, and
	// diskSeldom while nobody does.
	diskEvery  = time.Minute
	diskSeldom = 5 * time.Minute
	diskLimit  = 30 * time.Second
	sumWithout = 5 * time.Minute  // a sum waits this long for a container
	diskStale  = 15 * time.Minute // what was read before says nothing
)

// server is the computer whose Docker a Service watches over ssh.
type server struct {
	host   string
	ssh    sshTool
	tunnel *tunnel
	// network is "" while this computer has none.
	network func() string

	mu     sync.Mutex
	asked  time.Time // when somebody last looked at this place
	diskAt time.Time // the last try
	readAt time.Time // the last answer
	disk   int64
	used   int64
}

func checkSSH(host string) string    { return "ssh gets in to " + host }
func checkServer(host string) string { return "Docker answers on " + host }

// look notes that somebody looks at this place. fresh says that nobody did.
func (v *server) look(now time.Time) (fresh bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	fresh = now.Sub(v.asked).Abs() > watchedFor
	v.asked = now
	return fresh
}

func (v *server) watched(now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return now.Sub(v.asked).Abs() <= watchedFor
}

// serverMonitor tells how the Docker of a server is. Only one goroutine uses
// it.
type serverMonitor struct {
	sv  *server
	now func() time.Time

	health Health
	client *Client
	fails  int

	lookedAt time.Time
	looked   serverLook
	lookErr  error
	kickedAt time.Time
}

func (m *serverMonitor) every() time.Duration {
	if m.health == Healthy && !m.sv.watched(m.now()) {
		return slowPing
	}
	return pingEvery
}

func (m *serverMonitor) place() place {
	return place{socket: m.sv.tunnel.local, provider: ProviderServer}
}

func (m *serverMonitor) leave() {
	if m.client != nil {
		m.client.Close()
		m.client = nil
	}
}

// look asks once. ok is false when there is nothing new to say.
func (m *serverMonitor) look(ctx context.Context) (verdict, bool) {
	host := m.sv.host
	v := verdict{place: m.place(), evidence: []Check{}}
	say := func(h Health, why string) (verdict, bool) {
		if ctx.Err() != nil {
			return verdict{}, false
		}
		m.health, v.health, v.why = h, h, why
		if h != Healthy {
			m.leave()
			v.client = nil
		}
		return v, true
	}
	check := func(name string, ok bool, detail string) { v.evidence = append(v.evidence, Check{name, ok, detail}) }

	way := m.sv.tunnel.state()
	if !way.up {
		if way.err == errAgain && (m.health == Healthy || m.health == Checking) {
			return verdict{}, false // it was asked for, and is back in a moment
		}
		if m.fails++; !way.tried || m.fails < failsToLeave && m.health == Healthy {
			return verdict{}, false // the first login goes on, or it is back in a second
		}
		if m.sv.network() == "" {
			check(checkSSH(host), false, "this computer has no network")
			return say(Unreachable, "This computer has no network, so "+host+" cannot be asked")
		}
		_, why := sshProblem(host, way.err)
		check(checkSSH(host), false, why)
		return say(Unreachable, why)
	}
	check(checkSSH(host), true, "since "+way.since.Format("15:04:05"))

	c := m.client
	if c == nil {
		c = NewClient(m.sv.tunnel.local)
	}
	pctx, cancel := context.WithTimeout(ctx, serverPing)
	start := time.Now()
	api, err := c.ping(pctx)
	cancel()
	if err == nil {
		m.fails, m.lookedAt = 0, time.Time{}
		check(checkServer(host), true, fmt.Sprintf("in %d ms", time.Since(start).Milliseconds()))
		if tooOld(api) {
			c.Close()
			return say(Fault, oldDocker(host, api))
		}
		m.client, v.client = c, c
		return say(Healthy, "")
	}
	c.Close()
	if ctx.Err() != nil {
		return verdict{}, false
	}
	m.fails++
	if m.fails < failsToLeave && (m.health == Healthy || m.health == Checking) {
		return verdict{}, false
	}
	check(checkServer(host), false, serverSilence(err))
	if m.sv.network() == "" {
		return say(Unreachable, "This computer has no network, so "+host+" cannot be asked")
	}

	every := againSeldom
	if m.sv.watched(m.now()) {
		every = againEvery
	}
	if m.now().Sub(m.lookedAt).Abs() >= every {
		m.looked, m.lookErr = m.sv.ssh.look(ctx, host)
		m.lookedAt = m.now()
	}
	if m.lookErr != nil {
		// The connection is no longer worth much either.
		m.again()
		_, why := sshProblem(host, m.lookErr)
		v.evidence[0] = Check{checkSSH(host), false, why}
		return say(Unreachable, why)
	}
	switch code, why := m.looked.problem(host); {
	case code == codeNoPermission:
		return say(NoPermission, why)
	case code == codeNoDocker && m.looked.client:
		return say(Stopped, why)
	case code == codeNoDocker:
		return say(Absent, why)
	case m.looked.answers:
		// It answers there, so it should here, unless it began just now.
		pctx, cancel := context.WithTimeout(ctx, serverPing)
		c := NewClient(m.sv.tunnel.local)
		_, err := c.ping(pctx)
		cancel()
		c.Close()
		if err == nil {
			m.lookedAt = time.Time{}
			return verdict{}, false // the next look sees it
		}
		return say(Fault, noForwarding(host))
	}
	// It should answer. A new connection may help, as when the socket was made
	// at another place.
	if m.sv.tunnel.aim(m.looked.socket) {
		m.kickedAt = time.Time{}
	}
	m.again()
	return say(Fault, "Docker runs on "+host+", but it does not answer")
}

// again has the connection made anew, but not all the time.
func (m *serverMonitor) again() {
	if m.now().Sub(m.kickedAt).Abs() >= 2*time.Minute {
		m.kickedAt = m.now()
		m.sv.tunnel.kick()
	}
}

func oldDocker(host, api string) string {
	return "Docker on " + host + " is too old for ferrybox: it speaks the API " + cleanText(cut(api, 20)) + ", and ferrybox needs 1.44 (Docker 25) or newer"
}

func noForwarding(host string) string {
	return "The ssh server on " + host + " does not let ferrybox reach Docker's socket. In its sshd_config, AllowStreamLocalForwarding must not be off, and DisableForwarding not on"
}

// serverSilence is pingProblem for the socket of a tunnel: what the other end
// did is not known from it.
func serverSilence(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("no answer in %d seconds", int(serverPing.Seconds()))
	}
	return "the connection was closed without an answer"
}

// adviseServer is Advise for a server.
func adviseServer(host string, st Status) Advice {
	on := " --on " + host
	switch st.Health {
	case Healthy:
		return Advice{"Nothing", "Nothing to do"}
	case Checking:
		return Advice{"Not known yet", "Ask again in a few seconds"}
	case Unreachable:
		return Advice{"Only what ferrybox sees. When the connection alone is broken, everything on " + host + " goes on",
			"ferrybox tries again by itself. To try at once: `ferrybox docker repair" + on + "`. To see what ssh says: `ssh " + host + "`"}
	case NoPermission:
		return Advice{"Only what ferrybox sees. The containers go on",
			"Let the user you log in as use Docker, on " + host + ": `sudo usermod -aG docker $USER`"}
	case Stopped:
		return Advice{"Every container on " + host + " is stopped", "Start Docker there: `sudo systemctl start docker`"}
	case Fault:
		return Advice{"Every container on " + host + ": it is not known which still run",
			"Look at Docker there: `ssh " + host + "`, then `docker ps` and `systemctl status docker`"}
	}
	return Advice{"There is no Docker on " + host, "Install Docker there. ferrybox looks again every minute"}
}

// diskDue says whether it is time for readDisk.
func (v *server) diskDue(now time.Time) bool {
	every := diskSeldom
	if v.watched(now) {
		every = diskEvery
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return now.Sub(v.diskAt).Abs() >= every-2*time.Second // the rounds are not that exact
}

// readDisk asks how full the disk with Docker's folder is: one short df. The
// last answer stays while the next one is awaited.
func (v *server) readDisk(ctx context.Context, root string, now time.Time) error {
	v.mu.Lock()
	v.diskAt = now
	v.mu.Unlock()
	if !plainPath.MatchString(root) {
		root = "/var/lib/docker"
	}
	ctx, cancel := context.WithTimeout(ctx, diskLimit)
	defer cancel()
	// Docker's folder is closed to most users. df then says nothing of it, but
	// of the disk that it is on.
	out, err := v.ssh.script(ctx, v.host, "df -Pk "+root+" 2>/dev/null || df -Pk /var/lib 2>/dev/null || df -Pk /")
	if err != nil {
		return err
	}
	size, used, ok := parseDF(out)
	if !ok {
		return errors.New("df gave no answer")
	}
	v.mu.Lock()
	v.disk, v.used, v.readAt = size, used, now
	v.mu.Unlock()
	return nil
}

func (v *server) room(now time.Time) (size, used int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if now.Sub(v.readAt).Abs() > diskStale {
		return 0, 0
	}
	return v.disk, v.used
}

// parseDF reads the last line of `df -Pk`, in bytes.
func parseDF(out string) (size, used int64, ok bool) {
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 6 || !strings.HasPrefix(f[len(f)-1], "/") {
			continue
		}
		all, err1 := strconv.ParseInt(f[1], 10, 64)
		some, err2 := strconv.ParseInt(f[2], 10, 64)
		if err1 == nil && err2 == nil && all > 0 {
			size, used, ok = all*1024, some*1024, true
		}
	}
	return size, used, ok
}

// serverMachine puts together what is known of the server: what Docker says of
// it, what its containers use, and its disk.
func (s *Service) serverMachine(at time.Time) {
	size, used := s.server.room(at)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil || s.about.CPUs == 0 || s.listAt.IsZero() {
		return
	}
	m := s.about
	m.ContainersOnly, m.Disk, m.DiskUsed = true, size, used
	missing := false
	for _, b := range s.boxes {
		if !b.running() {
			continue
		}
		if b.usage != nil {
			m.CPU += b.usage.CPU
			m.MemoryUsed += b.usage.Memory
		} else if b.c.State != StateRestarting {
			missing = true
		}
	}
	// Without all of them the sum would look like a sudden drop. A container
	// that can never be measured does not hold it up for good.
	if s.sumAt.IsZero() || !missing {
		s.sumAt = at
	}
	if missing && at.Sub(s.sumAt).Abs() < sumWithout {
		return
	}
	m.CPU = min(100, m.CPU/float64(m.CPUs))
	s.status.Machine, s.status.At = &m, at.UTC()
	if minute := at.Unix() / 60; minute != s.summed {
		s.summed = minute
		s.store.add(machineName, at, sample{cpu: m.CPU, memory: m.MemoryUsed})
	}
}
