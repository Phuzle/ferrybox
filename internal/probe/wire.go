// Package probe is what ferrybox and ferrybox-probe, the small program on a
// monitored server, say to each other. Both sides may be of different
// versions: fields are only added, and what one side does not know it skips.
package probe

import (
	"time"

	"github.com/Phuzle/ferrybox/internal/send"
)

// Protocol is the version of this package's types. ferrybox puts a new probe
// on the server when the one there speaks an older one.
const Protocol = 1

// Where the probe is on a server.
const (
	User        = "ferrybox-probe"
	Program     = "/usr/local/bin/ferrybox-probe"
	Unit        = "ferrybox-probe.service"
	UnitFile    = "/etc/systemd/system/ferrybox-probe.service"
	DataDir     = "/var/lib/ferrybox-probe" // 0755: figures that any user could read in /proc
	KeyDir      = "/etc/ferrybox-probe"     // root's: the probe's private key, encrypted by systemd where it can
	SeatsDir    = DataDir + "/seats"        // root's: a folder for each ferrybox that monitors this server
	Inbox       = DataDir + "/inbox"        // the same for a ferrybox that has no seat (before 0.6): all of those share it
	HealthTimer = "ferrybox-health.timer"   // the optional part that asks Docker for health checks, as root
)

// A seat is what one ferrybox has at a probe: a folder that belongs to its
// ssh user, for a sealed Config, and in the probe its own rules, channels and
// alerts. So several people can monitor one server, and none of them sees or
// changes what another one set. The figures and the events are the same for
// all. A seat's name is random and says nothing about who has it.
const (
	// SeatFile is the sealed Config's name in a seat's folder.
	SeatFile = "config"
	// SeatEnv says which seat asks `ferrybox-probe read`. It is no flag, as
	// an older probe refuses one that it does not know.
	SeatEnv = "FERRYBOX_SEAT"
	// MostSeats is how many a probe has.
	MostSeats = 8
)

// ValidSeat says whether s can be a seat's name.
func ValidSeat(s string) bool {
	if len(s) != 16 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// How `ferrybox-probe read` answers: one JSON object a line, a Line each. The
// first has Head, the last has End, so that a cut answer is known as one.
//
//	ferrybox-probe read [-since <unix seconds>] [-fine <unix seconds>] [-gzip]
//
// With SeatEnv the alerts and what the Head says of the Config are the seat's.
//
// since: samples of a minute after that, events and alerts too. fine: also
// samples of 15 seconds after that (at most a day is kept). It reads files
// only, needs no rights and changes nothing.
type Line struct {
	Head   *Head   `json:"head,omitempty"`
	Sample *Sample `json:"sample,omitempty"`
	Event  *Event  `json:"event,omitempty"`
	Alert  *Alert  `json:"alert,omitempty"`
	End    *End    `json:"end,omitempty"`
}

// Head is the server and the probe.
type Head struct {
	Protocol int       `json:"protocol"`
	Version  string    `json:"version"`
	Now      time.Time `json:"now"` // the server's clock
	// Alive is when the probe last wrote; older than two minutes: it does
	// not run.
	Alive   time.Time `json:"alive"`
	Started time.Time `json:"started"`
	Boot    time.Time `json:"boot"`
	BootID  string    `json:"boot_id"`
	OS      string    `json:"os"` // "Ubuntu 26.04 LTS"
	Kernel  string    `json:"kernel"`
	Arch    string    `json:"arch"`
	Cores   int       `json:"cores"`
	Memory  int64     `json:"memory"`
	Swap    int64     `json:"swap"`
	Disks   []Disk    `json:"disks"` // "/" first
	// Key is the public key that a Config is sealed to (X25519, base64).
	Key string `json:"key"`
	// Config is the ID of the Config it works by; "" for none. ConfigError
	// is why the last one was refused.
	Config      string `json:"config"`
	ConfigError string `json:"config_error,omitempty"`
	// Encrypted: its key is encrypted with one of this machine.
	Encrypted bool `json:"encrypted"`
	Health    bool `json:"health"` // the optional part is on
	// Tests: it sends the Config's Test.
	Tests bool `json:"tests,omitempty"`
	// Channels is how each channel did last, by ID.
	Channels map[string]ChannelState `json:"channels,omitempty"`
	// Own is what the probe itself uses.
	Own Own `json:"own"`
	// Seats: it has seats. Seat: who asks has one; if not, Config,
	// ConfigError, Channels and the alerts are those of the Inbox.
	Seats bool `json:"seats,omitempty"`
	Seat  bool `json:"seat,omitempty"`
	// Others are the other ferryboxes that monitor this server.
	Others []Other `json:"others,omitempty"`
}

// Other is another ferrybox at the same probe.
type Other struct {
	User string     `json:"user,omitempty"` // that it logs in as
	Seen *time.Time `json:"seen,omitempty"` // when it last came
	// Old: one without a seat. Nobody knows more about it, and there may be
	// several.
	Old bool `json:"old,omitempty"`
}

type Own struct {
	CPU    float64 `json:"cpu"` // percent of one core, over the last hour
	Memory int64   `json:"memory"`
	Disk   int64   `json:"disk"`
}

type Disk struct {
	Mount string `json:"mount"`
	Size  int64  `json:"size"`
	Used  int64  `json:"used"`
}

type ChannelState struct {
	Sent   *time.Time `json:"sent,omitempty"`
	Failed *time.Time `json:"failed,omitempty"` // since when, while it fails
	Error  string     `json:"error,omitempty"`
	Lost   int        `json:"lost,omitempty"`
}

// Sample is the average of Step seconds before At, with the highest of what
// has peaks. Rates are bytes a second. A time without a Sample was not
// measured.
type Sample struct {
	At     int64   `json:"t"`
	Step   int     `json:"s"` // 15 or 60
	CPU    float64 `json:"c"` // percent of all cores
	CPUMax float64 `json:"cm,omitempty"`
	Load   float64 `json:"l"`
	Memory int64   `json:"m"` // in use: total less MemAvailable
	Swap   int64   `json:"w,omitempty"`
	// Disks are used bytes, in the order of Head.Disks.
	Disks  []int64 `json:"d,omitempty"`
	Read   int64   `json:"r"`
	Write  int64   `json:"o"`
	NetIn  int64   `json:"i"`
	NetOut int64   `json:"e"`
	// Containers, by the first 12 characters of their ID.
	Containers map[string]Use `json:"k,omitempty"`
}

// Use is what a container uses.
type Use struct {
	CPU    float64 `json:"c"` // percent of all cores
	Memory int64   `json:"m"` // without what the kernel can take back
	Limit  int64   `json:"l,omitempty"`
}

// What happens on a server.
const (
	EventBoot      = "boot"       // started; From is when it was last seen before
	EventStart     = "start"      // the probe started, and the server did not
	EventOOM       = "oom"        // something was ended for lack of memory; Container "" is none, or not known
	EventNew       = "new"        // a container appeared
	EventGone      = "gone"       // a container disappeared
	EventUnhealthy = "unhealthy"  // only with the optional part
	EventHealthy   = "healthy"    //
	EventClock     = "clock"      // the clock jumped
	EventFreed     = "disk_freed" // more than 5% of a disk within a few minutes; Bytes
)

// Event has an ID that grows, so that none is taken twice.
type Event struct {
	ID        int64      `json:"id"`
	Kind      string     `json:"kind"`
	At        time.Time  `json:"at"`
	From      *time.Time `json:"from,omitempty"`
	Container string     `json:"container,omitempty"`
	Mount     string     `json:"mount,omitempty"` // disk_freed: which one
	Limit     int64      `json:"limit,omitempty"`
	Count     int        `json:"count,omitempty"` // new: how often it was started again, when it is not new
	Bytes     int64      `json:"bytes,omitempty"`
	Clean     bool       `json:"clean,omitempty"` // boot: it was shut down, not cut off
}

// Alert is one that the probe raised by a Rule. It comes again when it
// changes: when it was told, and when it ended.
type Alert struct {
	ID        string     `json:"id"` // the rule's, what it is about and when it began
	Rule      string     `json:"rule"`
	Kind      string     `json:"kind"`
	Container string     `json:"container,omitempty"`
	Mount     string     `json:"mount,omitempty"`
	Peer      string     `json:"peer,omitempty"`
	At        time.Time  `json:"at"`
	Ended     *time.Time `json:"ended,omitempty"`
	Changed   time.Time  `json:"changed"`
	Urgent    bool       `json:"urgent,omitempty"`
	// Value is the figure that raised it (percent, days, times), Worst the
	// worst since.
	Value float64 `json:"value,omitempty"`
	Worst float64 `json:"worst,omitempty"`
	Title string  `json:"title"`
	Body  string  `json:"body"`
	Told  []Told  `json:"told,omitempty"`
	// Quiet: not told, because of quiet hours or a snooze.
	Quiet bool `json:"quiet,omitempty"`
}

type Told struct {
	Channel string     `json:"channel"`
	At      *time.Time `json:"at,omitempty"`
	Error   string     `json:"error,omitempty"`
}

// End ends an answer. More: there was more than fits (4 MB); ask again since
// Next.
type End struct {
	Next int64 `json:"next"`
	More bool  `json:"more,omitempty"`
}

// Config is all that ferrybox tells a probe. It travels and stays on the
// server sealed to Head.Key (Seal, Open); the channels in it have secrets.
type Config struct {
	ID       string         `json:"id"` // of its contents, so that it is only sent when it changed
	Protocol int            `json:"protocol"`
	Made     time.Time      `json:"made"` // an older one than the last is refused
	Host     string         `json:"host"` // ferrybox's name for the server, for the texts
	Rules    []Rule         `json:"rules"`
	Channels []send.Channel `json:"channels"`
	Quiet    *Quiet         `json:"quiet,omitempty"`
	Snoozes  []Snooze       `json:"snoozes,omitempty"`
	// Names are the containers' names by the first 12 characters of the ID,
	// as of the last visit.
	Names map[string]string `json:"names,omitempty"`
	// Peers are other servers that this one checks, by a TCP connection to
	// their ssh port.
	Peers []Peer `json:"peers,omitempty"`
	// Alive makes Relay tell when this server goes silent. Channel is a
	// relay channel's ID.
	Alive *Alive `json:"alive,omitempty"`
	// Test asks for one message to a channel, so that the user sees that it
	// works from this server. It is sent once for each At. How it went is in
	// Head.Channels: Sent or Failed is after At then.
	Test *Test `json:"test,omitempty"`
}

type Test struct {
	At      time.Time `json:"at"`
	Channel string    `json:"channel"`
}

type Peer struct {
	Host    string `json:"host"`
	Address string `json:"address"` // host:port
}

type Alive struct {
	Channel string `json:"channel"`
	Name    string `json:"name"`  // the watch's
	After   int    `json:"after"` // seconds of silence
}

// Kinds of rules that a probe works by.
const (
	RuleDisk      = "disk"      // Value percent for Minutes
	RuleDiskSoon  = "disk_soon" // full within Days, at the pace of the last days
	RuleMemory    = "memory"    // Value percent for Minutes
	RuleCPU       = "cpu"       // Value percent for Minutes
	RuleOOM       = "oom"
	RuleRestart   = "restart"
	RuleContainer = "container" // gone without a new one for Minutes, or restarted Value times in Minutes
	RuleHealth    = "health"    // only with the optional part
	RulePeer      = "peer"      // a Peer does not answer for Minutes
)

type Rule struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Value    float64  `json:"value,omitempty"`
	Minutes  int      `json:"minutes,omitempty"`
	Days     int      `json:"days,omitempty"`
	Urgent   bool     `json:"urgent,omitempty"` // in quiet hours too
	Channels []string `json:"channels"`
}

// Quiet hours, by the user's clock: "22:00" to "07:30" in Zone. The server
// may have no time zones, so Offsets has the next changes too.
type Quiet struct {
	From    string   `json:"from"`
	To      string   `json:"to"`
	Offsets []Offset `json:"offsets"`
}

// Offset holds from At on: seconds east of UTC.
type Offset struct {
	At      time.Time `json:"at"`
	Seconds int       `json:"seconds"`
}

// Snooze: an alert of Rule about Container (or Mount, or Peer) is not told
// until then; without Until never.
type Snooze struct {
	Rule  string     `json:"rule"`
	About string     `json:"about,omitempty"`
	Until *time.Time `json:"until,omitempty"`
}
