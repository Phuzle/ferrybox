package serversetup

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Plugin is a setup step as package plugins describes it, with the files that
// run on the server.
type Plugin struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	Summary   string   `json:"summary"`
	OS        []string `json:"os"`
	Needs     []string `json:"needs"`
	Conflicts []string `json:"conflicts"`
	Ports     []Port   `json:"ports"`
	Inputs    []Input  `json:"inputs"`
	Trusts    string   `json:"trusts"`
	Notes     []string `json:"notes"`
	Base      bool     `json:"base"`
	// Optional: a base step that is not picked by itself, or an addon.
	Optional bool `json:"optional"`
	Guarded  bool `json:"guarded"`
	// Hash changes with anything in Files.
	Hash  string `json:"hash"`
	Files []File `json:"files"`
}

// File is one of a plugin's files.
type File struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Port is a port that a plugin opens or listens on.
type Port struct {
	Port  int    `json:"port"`
	Proto string `json:"proto"`
	Why   string `json:"why"`
}

// Input is a value that a plugin asks for.
type Input struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"` // text, host, email, select or bool
	Required bool     `json:"required"`
	Default  string   `json:"default"`
	Options  []string `json:"options"`
	Help     string   `json:"help"`
}

// Env is the variable the scripts get the input in.
func (i Input) Env() string { return "FB_" + strings.ToUpper(i.ID) }

func (p Plugin) file(name string) string {
	for _, f := range p.Files {
		if f.Name == name {
			return f.Text
		}
	}
	return ""
}

// Plugins ferrybox knows more about than their plugin.json says.
const (
	pluginUser     = "user"
	pluginFirewall = "firewall"
	pluginSSHD     = "sshd"

	inputName      = "name"       // the user's name
	inputPublicKey = "public_key" // the user's key, which ferrybox fills in
)

// catalog is the plugins in the order they run.
type catalog []Plugin

func (c catalog) get(id string) (Plugin, bool) {
	for _, p := range c {
		if p.ID == id {
			return p, true
		}
	}
	return Plugin{}, false
}

// scriptsHash is one hash over everything that would run for steps.
func (c catalog) scriptsHash(steps []basisStep) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q\n", runnerVersion())
	for _, s := range steps {
		p, _ := c.get(s.ID)
		fmt.Fprintf(h, "%q %q %q\n", p.ID, p.Version, p.Hash)
	}
	return hex.EncodeToString(h.Sum(nil))
}
