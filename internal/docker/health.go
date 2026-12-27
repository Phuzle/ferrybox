package docker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"
)

const (
	pingEvery = 5 * time.Second
	pingLimit = 3 * time.Second
	// failsToLeave: one slow answer is no alarm.
	failsToLeave = 2
	// absentEvery is how often a computer without Docker is looked at again.
	absentEvery = time.Minute
	// insideEvery is how often Docker is asked inside the virtual machine
	// while it does not answer here.
	insideEvery = 30 * time.Second
	insideLimit = 15 * time.Second
	// startTime is what a virtual machine gets to bring up Docker and the way
	// to it, before that counts as broken.
	startTime = 90 * time.Second
)

// Names of the checks in Status.Evidence.
const (
	checkPing   = "Docker answers on this computer"
	checkVM     = "The virtual machine runs"
	checkInside = "Docker answers inside the virtual machine"
)

// verdict is what a look found.
type verdict struct {
	health   Health
	why      string
	evidence []Check
	place    place
	client   *Client // nil unless healthy
	// inside are the containers as just read through the virtual machine;
	// nil when they were not.
	inside []vmRow
}

// monitor finds Docker and tells how it is. Only one goroutine uses it.
type monitor struct {
	sys *system
	now func() time.Time

	health Health
	place  place
	client *Client
	fails  int

	// Docker in the virtual machine answeredOf last answered here at answered.
	answeredOf string
	answered   time.Time

	// The last answer from inside the virtual machine in insideOf.
	insideOf  string
	insideAt  time.Time
	insideErr error
}

// look asks once. ok is false when there is nothing new to say: a first
// failure, or ctx is over.
func (m *monitor) look(ctx context.Context) (v verdict, ok bool) {
	places := []place{m.place}
	if m.health != Healthy || m.fails > 0 {
		if places = m.sys.places(); len(places) == 0 {
			m.leave()
			m.health = Absent
			why := "ferrybox found no Docker on this computer"
			if m.sys.contained() {
				why = "ferrybox runs in a container, and can only watch Docker from outside"
			}
			return verdict{health: Absent, why: why}, true
		}
	}
	errs := make([]error, len(places))
	for i, p := range places {
		took, err := m.ping(ctx, p)
		if err == nil {
			m.health, m.fails, m.insideOf = Healthy, 0, ""
			m.answeredOf, m.answered = p.lima, m.now()
			return verdict{health: Healthy, place: p, client: m.client,
				evidence: []Check{{checkPing, true, fmt.Sprintf("in %d ms", took.Milliseconds())}}}, true
		}
		errs[i] = err
	}
	if ctx.Err() != nil {
		return verdict{}, false
	}
	m.fails++
	if m.fails < failsToLeave && (m.health == Healthy || m.health == Checking) {
		return verdict{}, false
	}
	// The one to talk about is the one whose machine runs, else the first.
	at := 0
	for i, p := range places {
		if p.lima == "" {
			continue
		}
		if up, _, _ := m.sys.vmUp(ctx, p); up {
			at = i
			break
		}
	}
	v = m.diagnose(ctx, places[at], errs[at])
	if ctx.Err() != nil {
		return verdict{}, false
	}
	m.leave()
	m.health, m.place = v.health, v.place
	return v, true
}

func (m *monitor) leave() {
	if m.client != nil {
		m.client.Close()
		m.client = nil
	}
	m.place = place{}
}

// ping asks p, and keeps the client of one that answers.
func (m *monitor) ping(ctx context.Context, p place) (time.Duration, error) {
	c := m.client
	if c == nil || c.Socket() != p.socket {
		c = NewClient(p.socket)
	}
	ctx, cancel := context.WithTimeout(ctx, pingLimit)
	defer cancel()
	start := time.Now()
	if err := c.Ping(ctx); err != nil {
		c.Close() // a connection over a dead tunnel is of no more use
		return 0, err
	}
	if c != m.client {
		m.leave()
		m.client = c
	}
	m.place = p
	return time.Since(start), nil
}

// diagnose tells apart why p does not answer.
func (m *monitor) diagnose(ctx context.Context, p place, ping error) verdict {
	v := verdict{place: p, evidence: []Check{{checkPing, false, pingProblem(ping)}}}
	say := func(h Health, why string) verdict {
		v.health, v.why = h, why
		return v
	}
	if p.lima == "" {
		switch {
		case errors.Is(ping, fs.ErrPermission):
			return say(Fault, "This user may not use Docker's socket")
		case errors.Is(ping, syscall.ECONNREFUSED), errors.Is(ping, fs.ErrNotExist):
			return say(Stopped, "Docker is not running")
		}
		return say(Fault, "Docker's socket is there, but Docker does not answer")
	}

	up, since, detail := m.sys.vmUp(ctx, p)
	v.evidence = append(v.evidence, Check{checkVM, up, detail})
	if !up {
		return say(Stopped, "The virtual machine that Docker runs in is not running")
	}
	// Once it has answered, it was ready, and what is wrong now is no start.
	ready := m.answeredOf == p.lima && m.answered.After(since)
	if age := m.now().Sub(since); !ready && age >= 0 && age < startTime {
		return say(Stopped, "The virtual machine that Docker runs in has just started, and Docker is not ready yet")
	}
	if m.insideOf != p.lima || m.now().Sub(m.insideAt).Abs() >= insideEvery {
		ctx, cancel := context.WithTimeout(ctx, insideLimit)
		defer cancel()
		v.inside, m.insideErr = m.sys.vmContainers(ctx, p)
		m.insideOf, m.insideAt = p.lima, m.now()
	}
	if m.insideErr == nil {
		v.evidence = append(v.evidence, Check{checkInside, true, "asked over ssh"})
		return say(Unreachable, "Docker runs in its virtual machine, but the connection from this computer to it is broken. Containers go on")
	}
	v.evidence = append(v.evidence, Check{checkInside, false, m.insideErr.Error()})
	if sshFailed(m.insideErr) {
		return say(Fault, "The virtual machine runs, but it cannot be reached, so it cannot be told how Docker is")
	}
	return say(Fault, "The virtual machine runs, but Docker inside it does not answer")
}

// pingProblem is why a ping failed, for people.
func pingProblem(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return fmt.Sprintf("no answer in %d seconds", int(pingLimit.Seconds()))
	case errors.Is(err, syscall.ECONNREFUSED):
		return "nothing listens on its socket"
	case errors.Is(err, fs.ErrNotExist):
		return "its socket is not there"
	case errors.Is(err, fs.ErrPermission):
		return "no permission to use its socket"
	}
	return err.Error()
}

// Advice is what follows from a status, for people and agents.
type Advice struct {
	Affected string `json:"affected"`
	Next     string `json:"next"`
}

// Advise says what st means for the containers, and what to do next.
func Advise(st Status) Advice { return AdviseFor("", st) }

// AdviseFor is Advise for the Docker of a place.
func AdviseFor(host string, st Status) Advice {
	if host != "" {
		return adviseServer(host, st)
	}
	colima := st.Provider == ProviderColima
	switch st.Health {
	case Healthy:
		return Advice{"Nothing", "Nothing to do"}
	case Checking:
		return Advice{"Not known yet", "Ask again in a few seconds"}
	case Unreachable:
		return Advice{"The docker command and everything that uses Docker's socket on this computer. Containers go on, but their ports can be cut off too",
			"Repair it with `ferrybox docker repair`. No container is restarted. To look first: `" + st.colimaCommand("ssh") + " -- docker ps`"}
	case Stopped:
		a := Advice{"Every container is stopped", "Start Docker"}
		if colima {
			a.Next = "Run `" + st.machineCommand("start") + "`. If it is starting already, wait a minute"
		}
		return a
	case Fault:
		if colima {
			return Advice{"Every container: it is not known which still run",
				"Look at Docker inside the virtual machine with `" + st.colimaCommand("ssh") + " -- systemctl status docker`. If that does not help, `" + st.machineCommand("restart") + "` starts it anew and stops every container"}
		}
		return Advice{"Every container: it is not known which still run",
			"Check that this user may use Docker (`docker ps`) and that Docker runs (`systemctl status docker` on Linux)"}
	}
	return Advice{"Nothing: there is no Docker that ferrybox knows of",
		"Install Docker or Colima. ferrybox looks again every minute, for Colima, $DOCKER_HOST and /var/run/docker.sock"}
}
