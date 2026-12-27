// Package monitor puts ferrybox-probe, a small program that measures, on
// servers, fetches its figures over ssh, keeps them, and hands them to the
// dashboard, the command line and the alerts.
//
// A server's word is not trusted: what it sends is limited in size and
// number, figures that cannot be are refused, and texts are cleaned.
package monitor

import (
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// State is how it goes with a monitored server.
type State string

const (
	StateOff      State = "off"      // not monitored; its history is kept
	StateStarting State = "starting" // no figures yet
	StateOK       State = "ok"
	StateQuiet    State = "quiet"    // it does not answer, or cannot be asked: see Host.Code
	StatePassword State = "password" // ssh wants a passphrase or a password
	StateStopped  State = "stopped"  // the server answers, but the probe does not run
	StateOutdated State = "outdated" // the probe is too old to talk to
	// StateLeft: the figures come, but this ferrybox has no seat at the
	// probe: its alert rules do not get there (CodeNoSeat), or another one can
	// overwrite them (CodeShared). Switching on gives it one.
	StateLeft State = "left"
)

// Codes: why a server cannot be monitored (Check), or is not heard from
// (Host). The first four are ssh's, as for Docker's servers.
const (
	CodeSSH      = "ssh"
	CodePassword = "needs_password"
	CodeHostKey  = "host_key"
	CodeUnknown  = "unknown_host" // not in the ssh settings

	CodeOS        = "os"
	CodeArch      = "arch"
	CodeOldKernel = "old_kernel"
	CodeNoSystemd = "no_systemd"
	CodeNoRoot    = "no_root"
	CodeNoProbe   = "no_probe" // this build of ferrybox has none
	CodeSame      = "same"     // it is monitored under another name already

	CodeNoNetwork = "no_network" // this computer has none
	CodeStopped   = "stopped"    // the probe does not run
	CodeMissing   = "missing"    // the probe is not on the server any more
	CodeOldProbe  = "old_probe"
	CodeOther     = "other_server" // its name leads to another server than before
	CodeGarbage   = "garbage"      // the answer makes no sense
	CodeHere      = "here"         // its figures cannot be saved on this computer
	CodeNoSeat    = "no_seat"      // the probe does not take this ferrybox's alert rules
	CodeShared    = "shared"       // it takes them, but they are not kept apart from others'
)

// Host is one server: how it goes, and its last figures.
type Host struct {
	Host  string `json:"host"`
	State State  `json:"state"`
	// Since is when monitoring was switched on, Off when it was switched off.
	Since time.Time  `json:"since"`
	Off   *time.Time `json:"off,omitempty"`
	// Heard is when it last answered with a probe that ran, by this
	// computer's clock. The figures are from Now.At.
	Heard   *time.Time `json:"heard"`
	OS      string     `json:"os"`
	Cores   int        `json:"cores"`
	Version string     `json:"version"` // of the probe there
	// Outdated: this ferrybox brings a newer probe, Latest.
	Outdated  bool   `json:"outdated"`
	Latest    string `json:"latest,omitempty"`
	Encrypted bool   `json:"encrypted"` // its key is encrypted with one of that machine
	Health    bool   `json:"health"`    // the part that asks for health checks is on
	// Own is what the probe itself uses.
	Own *probe.Own `json:"own"`
	// Now are the last figures; nil before there are any.
	Now        *Now        `json:"now"`
	Containers []Container `json:"containers"`
	// Reason is why the figures are not the newest, Code the same for a
	// program, and Fix what to do, as sentences. "" when all is well.
	Reason string `json:"reason"`
	Code   string `json:"code,omitempty"`
	Fix    string `json:"fix"`
	// Others are the other ferryboxes that monitor this server with the same
	// probe, each with its own rules and channels.
	Others []Other `json:"others,omitempty"`
	// Next is when it is asked again.
	Next *time.Time `json:"next,omitempty"`
	// Job: something is being done there now, see GET .../job.
	Job bool `json:"job,omitempty"`
}

// Other is another ferrybox at the same probe: a colleague's, or one of the
// same person.
type Other struct {
	// User is who it logs in as on the server, "" when that is not known.
	User string `json:"user,omitempty"`
	// Seen is when it last came, by this computer's clock; null: not known.
	Seen *time.Time `json:"seen"`
	// Old: a version that does not know seats, or several of them.
	Old bool `json:"old,omitempty"`
}

// Now are figures of one moment. Rates are bytes a second, CPU is percent of
// all cores.
type Now struct {
	At          time.Time `json:"at"`
	CPU         float64   `json:"cpu"`
	Load        float64   `json:"load"`
	Memory      int64     `json:"memory"`
	MemoryTotal int64     `json:"memory_total"`
	Swap        int64     `json:"swap"`
	SwapTotal   int64     `json:"swap_total"`
	Disks       []Disk    `json:"disks"` // "/" first
	Read        int64     `json:"read"`
	Write       int64     `json:"write"`
	NetIn       int64     `json:"net_in"`
	NetOut      int64     `json:"net_out"`
}

// Disk is one file system. PerDay is what it gained in a day lately, null
// before there are three days to compare; it can be less than 0. FullInDays
// is null when it does not fill up, or not within ten years.
type Disk struct {
	Mount      string   `json:"mount"`
	Size       int64    `json:"size"`
	Used       int64    `json:"used"`
	PerDay     *int64   `json:"per_day"`
	FullInDays *float64 `json:"full_in_days"`
}

// Container is one container by its last figures.
type Container struct {
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`
	Memory int64   `json:"memory"`
	Limit  int64   `json:"limit"` // 0: none
	// Kills is how often it was ended for lack of memory in the last 24
	// hours.
	Kills   int  `json:"kills"`
	Running bool `json:"running"`
}

// Report is what a visit brought. All times are by this computer's clock: a
// server's clock that is wrong is put right.
type Report struct {
	At   time.Time
	Head probe.Head
	// Events and Alerts are those since the last visit. After a crash of
	// ferrybox some can come again: Event.ID with its time, and Alert.ID
	// with Changed, tell them apart.
	Events []probe.Event
	Alerts []probe.Alert
	// Names are the containers' names by the first 12 characters of the ID.
	// Empty when the ssh user may not ask Docker.
	Names map[string]string
	// Late: it could not be reached before, and this was collected later.
	Late bool
}

// Check is what a look at a server says. Nothing is changed by it.
type Check struct {
	Can    bool   `json:"can"`
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	OS     string `json:"os"`
	Kernel string `json:"kernel"`
	Arch   string `json:"arch"`
	// Systemd is its version, 0 for none.
	Systemd int `json:"systemd"`
	// Root is how the install gets to be root: "root" (it logs in as it),
	// "free" (sudo asks nothing), "password" (sudo asks, so ferrybox will),
	// "none".
	Root string `json:"root"`
	User string `json:"user"`
	// Docker: containers can run there. Names: this user may ask for their
	// names, else they are shown by their ID.
	Docker bool `json:"docker"`
	Names  bool `json:"names"`
	// Installed is the version of a probe that is there already, Health
	// whether it has the part for health checks.
	Installed string `json:"installed,omitempty"`
	Health    bool   `json:"health,omitempty"`
	// Others are the other ferryboxes that monitor it with that probe. Joins:
	// switching on leaves the program there as it is, and only adds a seat
	// for this ferrybox.
	Others []Other `json:"others,omitempty"`
	Joins  bool    `json:"joins,omitempty"`
	// Size is the program's, in bytes.
	Size  int64  `json:"size"`
	Files []File `json:"files"`
}

// File is something that switching on puts on the server.
type File struct {
	Path string `json:"path"`
	What string `json:"what"`
}

// SwitchOn is the body of POST /v1/monitor/{host}.
type SwitchOn struct {
	// Health also puts the part there that asks Docker, as root, for health
	// checks, or takes it away. Left out: as it is, off at first.
	Health *bool `json:"health,omitempty"`
}

// Kinds and states of a Job.
const (
	JobOn     = "on"
	JobOff    = "off"
	JobUpdate = "update"

	StepWaiting = "waiting"
	StepRunning = "running"
	StepDone    = "done"
	StepFailed  = "failed"
)

// Job is a switching on or off, as it goes.
type Job struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	Steps []Step    `json:"steps"`
	State string    `json:"state"` // running, done, failed
	Error string    `json:"error"`
	Code  string    `json:"code,omitempty"`
	Began time.Time `json:"began"`
	// Ended is null while it runs.
	Ended *time.Time `json:"ended"`
	// Prompt is there while ferrybox waits for the user's sudo password.
	// Answer it at POST /v1/prompts/{id}/answer.
	Prompt *Prompt `json:"prompt,omitempty"`
}

type Step struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	State string `json:"state"`
}

type Prompt struct {
	ID      string    `json:"id"`
	Text    string    `json:"text"`
	Expires time.Time `json:"expires"`
}

// Confirm is the 409 body of a switching off from the dashboard that was not
// confirmed yet.
type Confirm struct {
	Error   string    `json:"error"`
	Code    string    `json:"code"` // confirm_needed
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
	Host    Host      `json:"host"`
}

// Refusal is the body of an error.
type Refusal struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// History is a range of the past: values Step seconds apart from From on,
// null where nobody measured. A container has only CPU, Memory and Limit.
type History struct {
	From   time.Time  `json:"from"`
	Step   int64      `json:"step"`
	CPU    []*float64 `json:"cpu"`
	CPUMax []*float64 `json:"cpu_max,omitempty"` // the highest within each step
	Load   []*float64 `json:"load,omitempty"`
	Memory []*float64 `json:"memory"`
	Swap   []*float64 `json:"swap,omitempty"`
	Disk   []*float64 `json:"disk,omitempty"` // of "/"
	Read   []*float64 `json:"read,omitempty"`
	Write  []*float64 `json:"write,omitempty"`
	NetIn  []*float64 `json:"net_in,omitempty"`
	NetOut []*float64 `json:"net_out,omitempty"`
}

// Kinds of Events that are ferrybox's own; the others are probe.Event*.
const (
	EventSilent    = "silent"    // the server did not answer
	EventLater     = "later"     // it did not answer, and its figures were collected later
	EventStopped   = "stopped"   // the probe did not run
	EventRestarted = "restarted" // a container was started again, Count times
	EventReplaced  = "replaced"  // containers went, and new ones with the same names came
)

// Event is what happened on a server, once or several times.
type Event struct {
	ID   string    `json:"id"`
	Kind string    `json:"kind"`
	At   time.Time `json:"at"` // when it began; the last time, if there are Times
	// Ended is null for what goes on, and for what has no length.
	Ended *time.Time `json:"ended"`
	// Open: it goes on.
	Open bool `json:"open,omitempty"`
	// Times are all of them, newest first, when there are more than one.
	Times     []time.Time `json:"times"`
	Container string      `json:"container,omitempty"`
	// Containers are the names when it was about several at a time.
	Containers []string `json:"containers,omitempty"`
	Limit      int64    `json:"limit,omitempty"`
	Bytes      int64    `json:"bytes,omitempty"`
	Mount      string   `json:"mount,omitempty"` // disk_freed: which one
	Count      int      `json:"count,omitempty"` // restarted: how often
	Clean      bool     `json:"clean,omitempty"` // boot: it was shut down, not cut off
}

// HostList is the body of GET /v1/monitor.
type HostList struct {
	Hosts []Host `json:"hosts"`
}

// EventList is the body of GET /v1/monitor/{host}/events.
type EventList struct {
	Events []Event `json:"events"`
}
