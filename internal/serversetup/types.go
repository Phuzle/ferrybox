// Package serversetup turns a new server into a ready one, over ssh: a look
// (read-only), a plan that the user reads and says yes to, and a run that
// does exactly that plan with the scripts of package plugins.
//
// The steps run on the server in systemd units of their own, so a lost
// connection or a stopped ferrybox does not end one halfway; ferrybox follows
// their logs and attaches again. The two steps that could lock the user out
// (firewall and sshd) make their change under a guard on the server, which
// puts everything back unless ferrybox proves a new login and says so
// (plugins/README.md). ferrybox never counts a missing answer as a yes.
//
// Everything that comes back from a server is its word only: it is bounded,
// parsed strictly, and cleaned of control characters before it is kept,
// logged or shown.
package serversetup

import (
	"time"
)

// Look is what a server showed, read-only.
type Look struct {
	At      time.Time `json:"at"`
	OS      OS        `json:"os"`
	Arch    string    `json:"arch"`
	User    string    `json:"user"`
	Root    bool      `json:"root"`
	Sudo    string    `json:"sudo"` // none, password or free
	New     bool      `json:"new"`
	Reasons []string  `json:"reasons"`
	SSH     SSHFacts  `json:"ssh"`
	// Firewall is none, ufw, firewalld, nftables or unknown.
	Firewall string `json:"firewall"`
	// Listening are the ports with a service that others can reach, if no
	// firewall is in the way.
	Listening    []Listener        `json:"listening"`
	Docker       bool              `json:"docker"`
	SwapMB       int               `json:"swap_mb"`
	MemoryMB     int               `json:"memory_mb"`    // 0: not known
	DiskFreeMB   int               `json:"disk_free_mb"` // for the system and /var/lib, the smaller one
	Hostname     string            `json:"hostname"`
	Timezone     string            `json:"timezone"`
	RebootNeeded bool              `json:"reboot_needed"`
	Applied      []Applied         `json:"applied"`
	Steps        map[string]string `json:"steps"` // done, todo or unknown, by plugin
	// Blocked says why an addon does not fit on this server, by plugin.
	Blocked map[string]string `json:"blocked"`

	kept lookKept
}

// lookKept is what ferrybox keeps of a look for itself.
type lookKept struct {
	Address string `json:"address"` // where it looked, as ssh resolved it
	Machine string `json:"machine"` // a hash of the server's machine id
	Systemd bool   `json:"systemd"`
	User    string `json:"user"` // the user of an earlier setup
	SSHD    bool   `json:"sshd"` // its settings could be read

	Listened bool     `json:"listened"` // Listening could be read
	UFW      bool     `json:"ufw"`      // it is installed
	Closing  bool     `json:"closing"`  // it is on, and lets in only what a rule allows
	Allowed  []string `json:"allowed"`  // of Listening, by ufw's rules

	Room room `json:"room"`
}

// OS is the server's system.
type OS struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	Name      string `json:"name"`
	Supported bool   `json:"supported"`
	Why       string `json:"why"`
}

// SSHFacts are the settings of the server's sshd.
type SSHFacts struct {
	Ports []int `json:"ports"`
	// RootLogin is yes, prohibit-password or no; "" if ferrybox could not
	// read it.
	RootLogin     string `json:"root_login"`
	PasswordLogin bool   `json:"password_login"`
}

// Applied is a plugin that a setup put on the server before
// (/etc/ferrybox/setup.json).
type Applied struct {
	ID      string    `json:"id"`
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

// PlanRequest is what the user picked.
type PlanRequest struct {
	Steps []StepRequest `json:"steps"`
	// Key is the ferrybox key that the server's user logs in with; "" is
	// the one the host logs in with now.
	Key string `json:"key"`
}

// StepRequest is one plugin with its inputs.
type StepRequest struct {
	ID     string            `json:"id"`
	Inputs map[string]string `json:"inputs"`
}

// Plan is what a run would do.
type Plan struct {
	Hash  string     `json:"hash"`
	Host  string     `json:"host"`
	Steps []PlanStep `json:"steps"`
	After After      `json:"after"`
	// GuardSeconds is how long the server waits for ferrybox's word after a
	// guarded step, before it puts everything back.
	GuardSeconds int `json:"guard_seconds"`
	// Problems keep the plan from starting; Warnings do not.
	Warnings []string `json:"warnings"`
	Problems []string `json:"problems"`

	basis basis
}

// PlanStep is a step of a plan.
type PlanStep struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Version string   `json:"version"`
	State   string   `json:"state"` // done or todo
	Guarded bool     `json:"guarded"`
	Summary string   `json:"summary"`
	Ports   []Port   `json:"ports"`
	Trusts  string   `json:"trusts"`
	Notes   []string `json:"notes"`
}

// After is what becomes of the host in the ssh configuration: changed (one of
// ferrybox's), shown (the user's own: they change it), or "" when the login
// stays as it is.
type After struct {
	HostEntry string `json:"host_entry"`
	Lines     string `json:"lines"`
}

// Values of After.HostEntry.
const (
	EntryChanged = "changed"
	EntryShown   = "shown"
)

// Run states.
const (
	RunRunning   = "running"
	RunDone      = "done"
	RunFailed    = "failed"
	RunCancelled = "cancelled"
	RunUnknown   = "unknown" // a guarded step's end is not known
	// ferrybox lost the server, or was stopped. The step under way stays
	// running: on the server it goes on.
	RunInterrupted = "interrupted"
)

// Step states.
const (
	StepWaiting = "waiting"
	StepRunning = "running"
	StepDone    = "done"
	StepSkipped = "skipped" // it was done already
	StepFailed  = "failed"
	StepPutBack = "put_back" // the server undid it
	StepUnknown = "unknown"
)

// Run is a setup of a host.
type Run struct {
	ID    string `json:"id"`
	Host  string `json:"host"`
	State string `json:"state"`
	// GuardSeconds is the plan's.
	GuardSeconds int `json:"guard_seconds"`
	// Stopping: the user asked for a stop, and the step under way still ends.
	Stopping bool       `json:"stopping"`
	Started  time.Time  `json:"started"`
	Ended    *time.Time `json:"ended,omitempty"`
	Error    string     `json:"error"`
	Steps    []Step     `json:"steps"`
	After    After      `json:"after"`

	basis   basis
	heard   time.Time // when the server last answered
	proved  bool      // a login as the setup's user with only its key worked
	entered bool      // the host's entry is dealt with
	cancel  bool      // the user wants it to end
}

// Step is a step of a run.
type Step struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	State   string            `json:"state"`
	Guarded bool              `json:"guarded"`
	Started *time.Time        `json:"started,omitempty"`
	Ended   *time.Time        `json:"ended,omitempty"`
	Detail  string            `json:"detail"`
	Facts   map[string]string `json:"facts"`

	attempt int   // of the server's unit; 0: never started
	offset  int64 // how much of the server's log is here
	kept    int64 // the size of the log here at that point
}

func (s Step) over() bool { return s.State == StepDone || s.State == StepSkipped }

// basis is what a plan stands on. All of it goes into the plan's hash, and a
// run does what it says and nothing else.
type basis struct {
	Host    string `json:"host"`
	Address string `json:"address"` // host:port and the way there
	Login   string `json:"login"`   // the user that logs in before the setup
	// User logs in after it, with Key; both "" when no step needs that.
	User    string      `json:"user"`
	Key     string      `json:"key"`     // its id
	Public  string      `json:"public"`  // its public half, without the comment
	Entry   string      `json:"entry"`   // After.HostEntry
	Steps   []basisStep `json:"steps"`   // in the order they run
	Scripts string      `json:"scripts"` // hash of all their files
	// What the look said: a server that says something else now is not the
	// one the user read about.
	Machine  string `json:"machine"`
	OS       string `json:"os"`
	Root     bool   `json:"root"`
	Ports    []int  `json:"ports"`
	Firewall string `json:"firewall"`
	// Listening are the ports that had a service, Closes those of them that
	// the firewall step closes, as "80/tcp".
	Listening []string `json:"listening"`
	Closes    []string `json:"closes"`
}

type basisStep struct {
	ID      string            `json:"id"`
	Version string            `json:"version"`
	Hash    string            `json:"hash"`
	Guarded bool              `json:"guarded"`
	Inputs  map[string]string `json:"inputs"` // every input, defaults filled in
}

// login is the user that scripts are told about (FB_LOGIN_USER): the one that
// logs in after the setup, or does now. It may be root, whom they are not.
func (b basis) login() string {
	if b.User != "" {
		return b.User
	}
	return b.Login
}

func (b basis) has(id string) bool {
	for _, s := range b.Steps {
		if s.ID == id {
			return true
		}
	}
	return false
}
