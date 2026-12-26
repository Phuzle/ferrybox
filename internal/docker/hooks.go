package docker

import (
	"time"
)

// Snapshot is Docker at the end of a round, whether it answers or not: every
// 10 seconds, or every minute for a server that nobody looks at.
type Snapshot struct {
	At     time.Time
	Status Status
	// Containers are by name. They are as of At only while Status.Health is
	// Healthy; otherwise they are the last known.
	Containers []Container
}

// Event is one of Docker's events about a container, as it came.
type Event struct {
	At time.Time
	// Action is Docker's: start, die, oom, destroy, "health_status: healthy".
	Action string
	ID     string
	Name   string
	// Exit is the exit code of a die, nil when Docker did not say.
	Exit *int
	// Past: it is one that Docker still remembered when ferrybox connected.
	// Only oom comes that way.
	Past bool
}

// OnRound has do called with each Snapshot, from the goroutine that collects:
// it must not wait for anything. Call it before Start.
func (s *Service) OnRound(do func(Snapshot)) { s.rounds = append(s.rounds, do) }

// OnEvent has do called with each Event, like OnRound. Events can be missed
// while Docker does not answer. Call it before Start.
func (s *Service) OnEvent(do func(Event)) { s.heard = append(s.heard, do) }

// tellRound calls who listens to rounds.
func (s *Service) tellRound(at time.Time) {
	if len(s.rounds) == 0 {
		return
	}
	s.mu.Lock()
	st := s.statusLocked()
	s.mu.Unlock()
	snap := Snapshot{At: at, Status: st, Containers: s.Containers().Containers}
	for _, do := range s.rounds {
		do(snap)
	}
}

// Room that is running low, for alerts and for rules: the same everywhere.
const (
	lowMemoryLeft = 0.20 // of the machine's
	lowDiskLeft   = 0.10
)

// memoryLow says whether the machine has little memory left for all
// containers together; false when it was not measured.
func (m *Machine) memoryLow() bool {
	return m != nil && m.Memory > 0 && float64(m.Memory-m.MemoryUsed) < lowMemoryLeft*float64(m.Memory)
}

// diskLow is memoryLow for the disk.
func (m *Machine) diskLow() bool {
	return m != nil && m.Disk > 0 && float64(m.Disk-m.DiskUsed) < lowDiskLeft*float64(m.Disk)
}
