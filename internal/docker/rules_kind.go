package docker

import (
	"fmt"
	"strings"
	"time"
)

// RuleKind says when a rule does something.
type RuleKind string

const (
	// RuleSchedule stops containers at a time, and starts them again.
	RuleSchedule RuleKind = "schedule"
	// RuleThreshold does something about a container that uses much for long.
	RuleThreshold RuleKind = "threshold"
	// RuleIdle stops containers that do nothing.
	RuleIdle RuleKind = "idle"
	// RuleTests is RuleIdle for the containers marked as temporary. There is
	// one, and it is built in.
	RuleTests RuleKind = "tests"
	// RuleRepair repairs the connection to Docker. It is built in too.
	RuleRepair RuleKind = "repair"
)

// The IDs of the rules that are always there.
const (
	testsRule  = "tests"
	repairRule = "repair"
)

// RuleSettings are what a rule can be told. A kind takes only its own: the
// rest has to be left out.
type RuleSettings struct {
	// What the rule is about, for all but the built-in ones: one of the three.
	All       bool   `json:"all,omitempty"`
	Project   string `json:"project,omitempty"`
	Container string `json:"container,omitempty"`

	// Schedule. Days are those of the stop: daily, weekdays or weekends.
	// StopAt and StartAt are "22:00", by this computer's clock. Without
	// StartAt they stay off.
	Days    string `json:"days,omitempty"`
	StopAt  string `json:"stop_at,omitempty"`
	StartAt string `json:"start_at,omitempty"`

	// Threshold: Percent of its memory or cpu (Of) for Minutes, then Do: tell,
	// restart, stop, or limit it to Cores.
	Of      string  `json:"of,omitempty"`
	Percent int     `json:"percent,omitempty"`
	Minutes int     `json:"minutes,omitempty"`
	Do      string  `json:"do,omitempty"`
	Cores   float64 `json:"cores,omitempty"`

	// Idle and tests. LowMemory (tests only) also stops them when the machine
	// has little memory left.
	Hours     int  `json:"hours,omitempty"`
	LowMemory bool `json:"low_memory,omitempty"`

	// Cooldown is how many minutes pass before a rule does something to the
	// same container again (default 30). A schedule has none.
	Cooldown int `json:"cooldown,omitempty"`

	// Repair: only between these times. Both or neither; From can be later
	// than To, for the night.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// What a rule may do to a container.
const (
	doTell    = "tell"
	doRestart = "restart"
	doStop    = "stop"
	doLimit   = "limit"
)

const defaultCooldown = 30 // minutes

// builtInSettings are those of the built-in rules until the user changes them.
var builtInSettings = map[RuleKind]RuleSettings{
	RuleTests:  {Hours: 2, LowMemory: true, Cooldown: defaultCooldown},
	RuleRepair: {},
}

// check completes s, or says what is wrong with it for a rule of this kind.
func (s *RuleSettings) check(kind RuleKind) error {
	// own is what this kind takes: everything else must be empty.
	var own RuleSettings
	about := func() {
		own.All, own.Project, own.Container = s.All, s.Project, s.Container
		own.Cooldown = s.Cooldown
	}
	switch kind {
	case RuleSchedule:
		about()
		own.Cooldown = 0
		own.Days, own.StopAt, own.StartAt = s.Days, s.StopAt, s.StartAt
	case RuleThreshold:
		about()
		own.Of, own.Percent, own.Minutes, own.Do = s.Of, s.Percent, s.Minutes, s.Do
		if s.Do == doLimit {
			own.Cores = s.Cores
		}
	case RuleIdle:
		about()
		own.Hours = s.Hours
	case RuleTests:
		own.Hours, own.LowMemory, own.Cooldown = s.Hours, s.LowMemory, s.Cooldown
	case RuleRepair:
		own.From, own.To = s.From, s.To
	default:
		return ctlBad("There is no such kind of rule: use schedule, threshold or idle.")
	}
	if own != *s {
		return ctlBad("One of these settings is not for a rule of the kind %q.", kind)
	}
	if kind != RuleTests && kind != RuleRepair {
		n := 0
		for _, set := range []bool{s.All, s.Project != "", s.Container != ""} {
			if set {
				n++
			}
		}
		if n != 1 {
			return ctlBad(`Say what the rule is about: "project", "container", or "all": true.`)
		}
		if name := s.Project + s.Container; name != "" && !nameOrID.MatchString(name) {
			return ctlBad("That is not the name of a container or a project.")
		}
	}
	between := func(name string, v, low, high int) error {
		if v < low || v > high {
			return ctlBad("%s has to be from %d to %d.", name, low, high)
		}
		return nil
	}
	switch kind {
	case RuleSchedule:
		if s.Days == "" {
			s.Days = "daily"
		}
		if s.Days != "daily" && s.Days != "weekdays" && s.Days != "weekends" {
			return ctlBad("days is daily, weekdays or weekends.")
		}
		stop, ok := parseClock(s.StopAt)
		if !ok {
			return ctlBad(`stop_at is a time such as "22:00".`)
		}
		if s.StartAt != "" {
			start, ok := parseClock(s.StartAt)
			if !ok {
				return ctlBad(`start_at is a time such as "06:00".`)
			}
			if start == stop {
				return ctlBad("It cannot stop and start at the same time.")
			}
		}
		return nil
	case RuleThreshold:
		if s.Of != "memory" && s.Of != "cpu" {
			return ctlBad("of is memory or cpu.")
		}
		if err := between("percent", s.Percent, 10, 100); err != nil {
			return err
		}
		if err := between("minutes", s.Minutes, 1, 120); err != nil {
			return err
		}
		switch s.Do {
		case doTell, doRestart, doStop:
		case doLimit:
			// Less memory than it uses would end it.
			if s.Of != "cpu" {
				return ctlBad("A rule can only limit the CPU.")
			}
			if !(s.Cores >= 0.01 && s.Cores <= 1024) {
				return ctlBad("cores is how many it may use from then on: 0.01 or more.")
			}
		default:
			return ctlBad("do is tell, restart, stop or limit.")
		}
	case RuleIdle, RuleTests:
		if err := between("hours", s.Hours, 1, 72); err != nil {
			return err
		}
	case RuleRepair:
		if s.From == "" && s.To == "" {
			return nil
		}
		from, ok := parseClock(s.From)
		to, ok2 := parseClock(s.To)
		if !ok || !ok2 || from == to {
			return ctlBad(`from and to are two times such as "09:00" and "18:00", or neither.`)
		}
		return nil
	}
	if s.Cooldown == 0 {
		s.Cooldown = defaultCooldown
	}
	return between("cooldown", s.Cooldown, 1, 7*24*60)
}

// stops says whether the rule does to a container what a protected one is
// spared: everything but to tell.
func (s *RuleSettings) stops(kind RuleKind) bool { return kind != RuleRepair && s.Do != doTell }

// about says whether c is one of those the rule is about, protected or not.
func (s *RuleSettings) about(kind RuleKind, c *Container) bool {
	switch {
	case kind == RuleRepair:
		return false
	case kind == RuleTests:
		return c.Temporary
	case s.Project != "":
		return c.Project == s.Project
	case s.Container != "":
		return c.Name == s.Container
	}
	return s.All
}

func (s *RuleSettings) cooldown() time.Duration { return time.Duration(s.Cooldown) * time.Minute }

// who is what the rule is about, in a sentence.
func (s *RuleSettings) who(every string) string {
	if s.All {
		return every
	}
	return s.Project + s.Container
}

// text is the rule as a sentence.
func (s *RuleSettings) text(kind RuleKind) string {
	switch kind {
	case RuleSchedule:
		days := map[string]string{"daily": "every day", "weekdays": "on weekdays", "weekends": "at weekends"}[s.Days]
		t := fmt.Sprintf("Stop %s at %s %s", s.who("every container"), hourText(s.StopAt), days)
		if s.StartAt != "" {
			t += ", start it at " + hourText(s.StartAt)
		}
		return t
	case RuleThreshold:
		do := map[string]string{doTell: "tell me", doRestart: "restart it", doStop: "stop it", doLimit: "limit it to " + coresText(s.Cores)}[s.Do]
		return fmt.Sprintf("When %s uses %d%% of its %s for %d min, %s", s.who("any container"), s.Percent, s.ofText(), s.Minutes, do)
	case RuleIdle:
		return fmt.Sprintf("Stop %s after %d h without activity", s.who("every container"), s.Hours)
	case RuleTests:
		t := fmt.Sprintf("Stop test containers after %d h without activity", s.Hours)
		if s.LowMemory {
			t += ", or when memory is low"
		}
		return t
	}
	return "Repair the connection to Docker when it breaks"
}

func (s *RuleSettings) ofText() string {
	if s.Of == "cpu" {
		return "CPU"
	}
	return "memory"
}

// namesText is a list of containers in a sentence.
func namesText(names []string) string {
	switch n := len(names); {
	case n == 0:
		return "nothing"
	case n == 1:
		return names[0]
	case n > 6:
		return fmt.Sprintf("%d containers", n)
	default:
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
}
