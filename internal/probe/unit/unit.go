// Package unit is how the probe gets on a server and off it again: the
// systemd units and the scripts that ferrybox runs there over ssh. It is all
// text; internal/monitor runs it.
//
// In order: CheckScript as the ssh user, dist.Binary's data written to
// Upload in a new private folder, InstallScript as root, and later PutConfig
// as the ssh user, or RemoveScript as root. A script goes to `sh -s` on
// standard input (`sudo -n sh -s`), whole: one that arrives cut does nothing.
package unit

import (
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// Folders and files besides those that package probe names.
const (
	Data         = probe.DataDir + "/data" // the probe's own; what is around it is root's
	RunDir       = "/run/ferrybox-probe"   // in memory, there while it runs
	HealthDir    = "/run/ferrybox-health"
	HealthUnit   = "ferrybox-health.service"
	DockerSocket = "/run/docker.sock"
	Credential   = "key" // the private key's name for systemd
)

// Upload is the program's name in the upload folder. It is dist.Binary's data
// as it is, still gzipped, and the sum is that of this file.
const Upload = "ferrybox-probe.gz"

// Install is what InstallScript needs to know.
type Install struct {
	Dir     string // the upload folder, on the server; the caller removes it afterwards
	SHA256  string // of Upload, hex
	SSHUser string // who ferrybox logs in as: the inbox becomes theirs
	Health  bool   // with the part that asks Docker for health checks, as root
	// Seat is the ferrybox's own (probe.ValidSeat). "": it leaves its Config
	// in the Inbox, as before there were seats.
	Seat string
	// Keep leaves the program that is there as it is, and goes on running:
	// others use it, and it is not older. Dir and SHA256 are not needed then.
	Keep bool
	// Shared: the Config in the Inbox is this ferrybox's own, from when it had
	// no seat, and goes.
	Shared bool
}

// InstallScript installs or updates the probe, or switches Health, and starts
// it. It runs as root and answers when the probe runs and `ferrybox-probe
// read` works. If anything fails, the server is as before: the older probe
// runs again, or there is none. The key, the Config and the figures survive
// an update. So do the other ferryboxes' seats.
//
// Standard output has a line for each step that begins (StepOf). A failure
// ends with 1, and the last line of standard error says why, for people.
func InstallScript(in Install) string {
	return script(installText,
		"dir", in.Dir, "sum", in.SHA256, "ssh_user", in.SSHUser, "health", onOff(in.Health), "seat", in.Seat, "keep", onOff(in.Keep), "shared", onOff(in.Shared),
		"most_seats", strconv.Itoa(probe.MostSeats))
}

// RemoveScript stops the probe and removes its program, units, user, key,
// settings and figures. It runs as root, and is also right when only a part
// is there or nothing. StepOf works for it too.
func RemoveScript() string { return script(removeText, "seat", "", "shared", "") }

// LeaveScript takes a ferrybox's seat away, as root. When nobody else uses the
// probe, it is RemoveScript; else StepStays is its last step. shared: this one
// had no seat, and the Config in the Inbox is its own.
func LeaveScript(seat string, shared bool) string {
	return script(removeText, "seat", seat, "shared", onOff(shared))
}

// CheckScript only looks, as the ssh user. ParseCheck reads its answer.
func CheckScript() string { return script(checkText) }

// NoPlace is the exit code of PutConfig when this user cannot leave one there.
const NoPlace = 3

// PutConfigAt is PutConfig for a ferrybox with a seat.
func PutConfigAt(seat string) string {
	folder := probe.SeatsDir + "/" + seat
	return putText(folder, folder+"/"+probe.SeatFile)
}

// PutConfig is a command for the ssh user: it takes what probe.Seal made from
// standard input and leaves it in the inbox. The probe looks there every 15
// seconds; Head.Config or Head.ConfigError says what became of it.
func PutConfig() string { return putText(probe.Inbox, probe.InboxFile) }

// The steps of InstallScript and RemoveScript.
const (
	StepCopy   = "copy"   // the program is copied and its sum checked
	StepUser   = "user"   // its user, key and folders
	StepStart  = "start"  // the units, and the start with its limits
	StepStop   = "stop"   // remove: it stops
	StepRemove = "remove" // remove: everything goes
	StepStays  = "stays"  // leave: others use it, so it stays
)

const stepMark = "ferrybox-step "

// StepOf says which step a line of standard output begins.
func StepOf(line string) (step string, ok bool) {
	return strings.CutPrefix(strings.TrimSpace(line), stepMark)
}

// File is something that InstallScript puts on a server.
type File struct{ Path, What string }

// Files is all that InstallScript adds, for people to read before their yes.
func Files(health bool) []File { return files(health) }

// Found is what CheckScript saw.
type Found struct {
	OS      string // "Ubuntu 24.04.4 LTS"
	Arch    string // as Go names it: amd64, arm64; others as uname does
	Kernel  string
	Systemd int    // its version; 0: the server does not run systemd
	Root    string // root, free (sudo without a password), password (sudo asks), none
	Docker  bool   // Docker's socket is there: Health makes sense
	// Reason is why the probe cannot run here: "" (it can), no_systemd, os,
	// arch, old_kernel.
	Reason string

	Installed string // the installed probe's version; "" is none
	Running   bool
	Health    bool // the health part is installed
	// Leftovers: no program, but something of a probe is there. Installing
	// and removing both put that right.
	Leftovers bool
}

func onOff(b bool) string {
	if b {
		return "1"
	}
	return ""
}

// quote makes any text one word for sh.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
