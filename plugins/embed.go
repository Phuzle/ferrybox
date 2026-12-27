// Package plugins holds the server setup plugins: one folder each, with a
// plugin.json, a check.sh and an install.sh, embedded in the binary. How the
// scripts run on a server is in README.md.
package plugins

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"
)

//go:embed */plugin.json */*.sh
var files embed.FS

// order is how All lists the plugins, and the order in which they run: the
// base setup first.
var order = []string{
	"updates", "user", "firewall", "sshd", "auto-updates", "swap", "hostname", "timezone",
	"docker", "caddy", "tailscale", "node-pm2", "dokploy", "coolify",
}

// Plugin is a plugin.json.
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
	// Trusts says whose software or repository the plugin brings, if it is
	// not the system's own.
	Trusts string   `json:"trusts"`
	Notes  []string `json:"notes"`
	Base   bool     `json:"base"`
	// Optional: only done when asked for. The others are on by default.
	Optional bool `json:"optional"`
	// Guarded: install.sh makes its change under lib/guard.sh, which undoes
	// it unless it is told to keep it.
	Guarded bool `json:"guarded"`

	files map[string][]byte
	hash  string
}

// Port is a port that the plugin opens or listens on.
type Port struct {
	Port  int    `json:"port"`
	Proto string `json:"proto"`
	Why   string `json:"why"`
}

// Input is a value that a plugin asks for. The scripts get it as Env().
type Input struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Default  string   `json:"default"`
	Options  []string `json:"options"`
	Help     string   `json:"help"`
}

// Env is the name of the input's variable in the scripts.
func (i Input) Env() string { return "FB_" + strings.ToUpper(i.ID) }

var load = sync.OnceValue(func() []Plugin {
	all, err := loadAll(files, order)
	if err != nil {
		panic(err) // embedded files: the tests load them too
	}
	return all
})

// All are the plugins in the order they run in, the base setup first.
func All() []Plugin { return slices.Clone(load()) }

// Get finds a plugin by its id.
func Get(id string) (Plugin, bool) {
	for _, p := range load() {
		if p.ID == id {
			return p, true
		}
	}
	return Plugin{}, false
}

// Files are the names of the plugin's files, sorted: plugin.json, its scripts,
// and the shared scripts it uses, as lib/<name>.
func (p Plugin) Files() []string {
	names := make([]string, 0, len(p.files))
	for n := range p.files {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// File is the content of one of Files, or nil.
func (p Plugin) File(name string) []byte { return bytes.Clone(p.files[name]) }

// Hash is a SHA-256 (hex) over the names and contents of all of Files. It
// changes when anything that would run changes, and only then.
func (p Plugin) Hash() string { return p.hash }

// Hash is one hash over all plugins.
func Hash() string {
	h := sha256.New()
	for _, p := range load() {
		fmt.Fprintf(h, "%s %s\n", p.ID, p.Hash())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashFiles(p Plugin) string {
	h := sha256.New()
	for _, n := range p.Files() {
		fmt.Fprintf(h, "%s %d\n", n, len(p.files[n])) // the length, so that no two sets of files read the same
		h.Write(p.files[n])
	}
	return hex.EncodeToString(h.Sum(nil))
}

const libDir = "lib"

func loadAll(fsys fs.FS, order []string) ([]Plugin, error) {
	lib := map[string][]byte{}
	libs, err := fs.Glob(fsys, libDir+"/*.sh")
	if err != nil {
		return nil, err
	}
	for _, name := range libs {
		if lib[name], err = fs.ReadFile(fsys, name); err != nil {
			return nil, err
		}
	}
	dirs, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if d.IsDir() && d.Name() != libDir && !slices.Contains(order, d.Name()) {
			return nil, fmt.Errorf("plugins: %s is not in the order", d.Name())
		}
	}
	var all []Plugin
	for _, id := range order {
		p, err := loadOne(fsys, id, lib)
		if err != nil {
			return nil, fmt.Errorf("plugins: %s: %w", id, err)
		}
		all = append(all, p)
	}
	return all, checkTogether(all)
}

func loadOne(fsys fs.FS, id string, lib map[string][]byte) (Plugin, error) {
	b, err := fs.ReadFile(fsys, id+"/plugin.json")
	if err != nil {
		return Plugin{}, err
	}
	p, err := parse(b)
	if err != nil {
		return Plugin{}, fmt.Errorf("plugin.json: %w", err)
	}
	if p.ID != id {
		return Plugin{}, fmt.Errorf("plugin.json: the id is %q", p.ID)
	}
	p.files = map[string][]byte{"plugin.json": b}
	scripts, err := fs.Glob(fsys, id+"/*.sh")
	if err != nil {
		return Plugin{}, err
	}
	for _, name := range scripts {
		if b, err = fs.ReadFile(fsys, name); err != nil {
			return Plugin{}, err
		}
		p.files[strings.TrimPrefix(name, id+"/")] = b
	}
	for _, need := range []string{"check.sh", "install.sh"} {
		if len(p.files[need]) == 0 {
			return Plugin{}, fmt.Errorf("there is no %s", need)
		}
	}
	addLib(&p, lib)
	if _, guard := p.files["lib/guard.sh"]; guard != p.Guarded {
		return Plugin{}, fmt.Errorf("guarded is %t, but a script using lib/guard.sh: %t", p.Guarded, guard)
	}
	p.hash = hashFiles(p)
	return p, nil
}

var libUse = regexp.MustCompile(`lib/[a-z0-9-]+\.sh`)

// addLib adds the shared scripts that the plugin's scripts name, and those
// that these name.
func addLib(p *Plugin, lib map[string][]byte) {
	for {
		n := len(p.files)
		for _, name := range p.Files() {
			for _, use := range libUse.FindAllString(string(p.files[name]), -1) {
				if b, ok := lib[use]; ok {
					p.files[use] = b
				}
			}
		}
		if len(p.files) == n {
			return
		}
	}
}

var (
	idPattern      = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	inputPattern   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	versionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
)

// reserved ids would hide a variable that ferrybox itself gives the scripts.
var reserved = []string{"guard", "guard_seconds", "ssh_connection", "login_user"}

// parse reads a plugin.json: every field must be there and make sense, and
// no other may be.
func parse(b []byte) (Plugin, error) {
	var p Plugin
	if err := strict(b, &p); err != nil {
		return p, err
	}
	if err := complete(b, "id", "name", "version", "summary", "os", "needs", "conflicts", "ports", "inputs", "trusts", "notes", "base", "optional", "guarded"); err != nil {
		return p, err
	}
	line := func(what, s string) error {
		if strings.TrimSpace(s) != s || s == "" || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return fmt.Errorf("%s must be one plain line", what)
		}
		return nil
	}
	if !idPattern.MatchString(p.ID) || p.ID == libDir {
		return p, fmt.Errorf("bad id %q", p.ID)
	}
	if !versionPattern.MatchString(p.Version) {
		return p, fmt.Errorf("bad version %q", p.Version)
	}
	if err := errors.Join(line("name", p.Name), line("summary", p.Summary)); err != nil {
		return p, err
	}
	if p.Trusts != "" {
		if err := line("trusts", p.Trusts); err != nil {
			return p, err
		}
	}
	for _, n := range p.Notes {
		if err := line("a note", n); err != nil {
			return p, err
		}
	}
	if !p.Base && !p.Optional {
		return p, errors.New("an addon must be optional")
	}
	if len(p.OS) == 0 {
		return p, errors.New("os is empty")
	}
	for i, o := range p.OS {
		if o != "ubuntu" && o != "debian" || slices.Contains(p.OS[:i], o) {
			return p, fmt.Errorf("bad os %q", o)
		}
	}
	for _, port := range p.Ports {
		if port.Port < 1 || port.Port > 65535 || port.Proto != "tcp" && port.Proto != "udp" {
			return p, fmt.Errorf("bad port %d/%s", port.Port, port.Proto)
		}
		if err := line("a port's why", port.Why); err != nil {
			return p, err
		}
	}
	for i, in := range p.Inputs {
		if in.Options == nil {
			p.Inputs[i].Options = []string{} // [] in JSON, not null
		}
		if err := checkInput(in); err != nil {
			return p, fmt.Errorf("input %q: %w", in.ID, err)
		}
		if err := line("an input's label", in.Label); err != nil {
			return p, err
		}
		if slices.ContainsFunc(p.Inputs[:i], func(o Input) bool { return o.ID == in.ID }) {
			return p, fmt.Errorf("two inputs are %q", in.ID)
		}
	}
	return p, nil
}

func checkInput(in Input) error {
	if !inputPattern.MatchString(in.ID) {
		return errors.New("bad id")
	}
	if slices.Contains(reserved, in.ID) {
		return errors.New("ferrybox uses this name itself")
	}
	if strings.ContainsAny(in.Default+in.Help, "\r\n") {
		return errors.New("default and help must be one line")
	}
	switch in.Kind {
	case "text", "host", "email":
	case "bool":
		if in.Default != "" && in.Default != "true" && in.Default != "false" {
			return fmt.Errorf("bad default %q", in.Default)
		}
	case "select":
		if len(in.Options) == 0 || slices.Contains(in.Options, "") {
			return errors.New("a select needs options")
		}
		if in.Default != "" && !slices.Contains(in.Options, in.Default) {
			return fmt.Errorf("the default %q is no option", in.Default)
		}
		return nil
	default:
		return fmt.Errorf("bad kind %q", in.Kind)
	}
	if len(in.Options) != 0 {
		return errors.New("only a select has options")
	}
	return nil
}

// strict decodes exactly one JSON value without unknown fields.
func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("there is something after the end")
	}
	return nil
}

// complete checks that the object has every field, and that none is null.
func complete(b []byte, fields ...string) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	for _, f := range fields {
		if v, ok := m[f]; !ok || string(v) == "null" {
			return fmt.Errorf("%s is missing", f)
		}
	}
	return nil
}

// checkTogether checks what plugins say about each other.
func checkTogether(all []Plugin) error {
	at := map[string]int{}
	for i, p := range all {
		if _, twice := at[p.ID]; twice {
			return fmt.Errorf("plugins: %s is there twice", p.ID)
		}
		at[p.ID] = i
	}
	for i, p := range all {
		if p.Base && i > 0 && !all[i-1].Base {
			return fmt.Errorf("plugins: %s belongs to the base setup but comes after an addon", p.ID)
		}
		for _, n := range p.Needs {
			if j, ok := at[n]; !ok || j >= i {
				return fmt.Errorf("plugins: %s needs %s, which does not come before it", p.ID, n)
			}
		}
		for _, c := range p.Conflicts {
			if _, ok := at[c]; !ok || c == p.ID || slices.Contains(p.Needs, c) {
				return fmt.Errorf("plugins: %s has a bad conflict %s", p.ID, c)
			}
		}
	}
	return nil
}
