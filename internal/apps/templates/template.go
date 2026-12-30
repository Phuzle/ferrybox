// Package templates is the template source of Apps (part 6): it reads the
// templates inside the binary (the top-level templates folder) and those
// the user saved, checks them, and turns a template and its answers into a
// version's inputs and the app's first variables.
//
// A template is a compose file and a template.json. Answers never go into
// the compose file as text, with three exceptions that pass a strict check
// first (an image, a port, a URL path): every other answer becomes a
// variable, which compose reads from .env as ${NAME}. So no answer, with
// quotes, line breaks or ${…} in it, can change the file.
package templates

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	files "github.com/Phuzle/ferrybox/templates"
)

// Template is one template as the API shows it (GET /v1/apps/templates).
// Name, Title, What, Kinds and Questions are the shape the screens use.
type Template struct {
	// Kept: in the answer of Save as template only, the values the saved
	// files keep (preview: would keep).
	Kept []Kept `json:"kept,omitempty"`

	Name      string      `json:"name"`
	Title     string      `json:"title"`
	What      string      `json:"what"`
	Icon      string      `json:"icon,omitempty"`
	Kinds     []apps.Kind `json:"kinds"`
	Questions []Question  `json:"questions,omitempty"`
	// Services are its services with kind, port and the volumes they write
	// to; Parallel is false for every service that writes to one.
	Services []apps.Service `json:"services"`
	Backup   []Backup       `json:"backup,omitempty"`
	MemoryMB int            `json:"memory_mb,omitempty"`
	About    About          `json:"about"`
	// Saved: the user saved it from an app ("Save as template"); else it
	// comes with ferrybox.
	Saved bool `json:"saved,omitempty"`
	// Revision is "sha256:" over its two files: a new ferrybox with a
	// changed template gives apps made from it "a new version".
	Revision string `json:"revision"`
	// Compose is its compose file. Left out of lists.
	Compose string `json:"compose,omitempty"`

	spec  spec
	model composeFile
}

// Question is something the template asks. Its Name is the variable it
// becomes, as the compose file reads it: ${NAME}.
type Question struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Help    string `json:"help,omitempty"`
	Secret  bool   `json:"secret,omitempty"`
	Default string `json:"default,omitempty"`
	// MadeUp: ferrybox makes the value (letters and digits, Length long,
	// 32 if 0) unless one is given.
	MadeUp bool `json:"made_up,omitempty"`
	Length int  `json:"length,omitempty"`
	// Type is "" for a variable. TypeImage, TypePort and TypePath are
	// written into the compose file, after a strict check.
	Type string `json:"type,omitempty"`
	// Not lists answers the image refuses (MySQL's MYSQL_USER is not root),
	// case ignored.
	Not []string `json:"not,omitempty"`
}

// The question types that are written into the compose file. None of them
// can hold a quote, a space, a line break, a backslash or a $.
const (
	TypeImage = "image" // an image reference: ghcr.io/example/shop:1.4
	TypePort  = "port"  // 1 to 65535
	TypePath  = "path"  // a URL path: /health
)

// Backup is what to back up: a database dump of a data service (engine
// postgres, mysql or redis) or a named volume (engine volume).
type Backup struct {
	Service string `json:"service"`
	Engine  string `json:"engine"`
	Volume  string `json:"volume,omitempty"`
}

// About says where the project lives and under which licence. Logo is
// "none: <why>" when its licence does not allow ferrybox to show it.
type About struct {
	Docs    string `json:"docs,omitempty"`
	Image   string `json:"image,omitempty"`
	Source  string `json:"source,omitempty"`
	License string `json:"license,omitempty"`
	Logo    string `json:"logo,omitempty"`
}

// spec is template.json.
type spec struct {
	Title     string                              `json:"title"`
	What      string                              `json:"what"`
	Icon      string                              `json:"icon"`
	Services  map[string]specService              `json:"services"`
	Questions []Question                          `json:"questions"`
	Backup    []Backup                            `json:"backup"`
	MemoryMB  int                                 `json:"memory_mb"`
	Platforms map[string]map[apps.Platform]string `json:"platforms"`
	About     About                               `json:"about"`
	Saved     bool                                `json:"saved"`
}

type specService struct {
	Kind     apps.Kind `json:"kind"`
	Port     int       `json:"port,omitempty"`
	PortFrom string    `json:"port_from,omitempty"`
}

// composeFile is the part of a compose file a template may use.
type composeFile struct {
	Services map[string]composeService `json:"services"`
	Volumes  map[string]map[string]any `json:"volumes"`
}

type composeService struct {
	Image       string            `json:"image"`
	Volumes     []json.RawMessage `json:"volumes"`
	Healthcheck *struct {
		Test    json.RawMessage `json:"test"`
		Disable bool            `json:"disable"`
	} `json:"healthcheck"`
	keys []string
}

// A service's volume: "name:/path[:ro]" or {type, source, target, read_only}.
type mount struct {
	Source, Target string
	ReadOnly       bool
	Named          bool // a named volume of the file, not a host folder
}

var (
	namePattern     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	variablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,199}$`)
	// placeholder is ${NAME} in a compose file; $${ is an escaped $.
	placeholder = regexp.MustCompile(`\$\{([^}]*)\}`)
)

// All are the templates that come with ferrybox, sorted by name. They are
// read once from the binary; a broken one is a bug the tests catch, so it
// panics.
func All() []Template {
	all, err := loadFS(files.FS, false)
	if err != nil {
		panic("templates: " + err.Error())
	}
	return all
}

// Get gives the template that comes with ferrybox named name.
func Get(name string) (Template, bool) {
	for _, t := range All() {
		if t.Name == name {
			return t, true
		}
	}
	return Template{}, false
}

// loadFS reads every folder of fsys that has a template.json.
func loadFS(fsys fs.FS, saved bool) ([]Template, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var out []Template
	var broken []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasSuffix(e.Name(), ".old") {
			continue // not a template, or one being written
		}
		t, err := loadOne(fsys, e.Name(), saved)
		if errors.Is(err, errNoSpec) {
			continue
		}
		if err != nil {
			// One saved template that can't be read leaves the others
			// (T-116 should 10); ferrybox's own must all read.
			if !saved {
				return nil, err
			}
			broken = append(broken, fmt.Sprintf("%s: %v", e.Name(), err))
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(broken) > 0 {
		return out, &BrokenError{Broken: broken}
	}
	return out, nil
}

// BrokenError names the saved templates that can't be read; the others
// are given with it.
type BrokenError struct{ Broken []string }

func (b *BrokenError) Error() string {
	return "these saved templates can't be read: " + strings.Join(b.Broken, "; ")
}

var errNoSpec = fmt.Errorf("no template.json: %w", fs.ErrNotExist)

func loadOne(fsys fs.FS, name string, saved bool) (Template, error) {
	spec, err := fs.ReadFile(fsys, name+"/template.json")
	if errors.Is(err, fs.ErrNotExist) {
		return Template{}, errNoSpec
	}
	if err != nil {
		return Template{}, err
	}
	compose, err := fs.ReadFile(fsys, name+"/compose.yaml")
	if err != nil {
		return Template{}, fmt.Errorf("%s: %w", name, err)
	}
	t, err := Parse(name, compose, spec)
	if err != nil {
		return Template{}, err
	}
	if t.Saved != saved {
		return Template{}, fmt.Errorf("%s: saved is %v here", name, t.Saved)
	}
	return t, nil
}

// Parse reads a template from its two files and checks what any template
// must be: Check adds what one that comes with ferrybox must be too.
func Parse(name string, compose, specJSON []byte) (Template, error) {
	fail := func(format string, a ...any) (Template, error) {
		return Template{}, fmt.Errorf("template %s: %s", name, fmt.Sprintf(format, a...))
	}
	if !namePattern.MatchString(name) {
		return fail("the name must be lower-case letters, digits and -, a letter first")
	}
	var s spec
	dec := json.NewDecoder(bytes.NewReader(specJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return fail("template.json: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(compose, &top); err != nil {
		return fail("compose.yaml must be written as JSON: %v", err)
	}
	for k := range top {
		if k != "services" && k != "volumes" {
			return fail("compose.yaml: %q is not for templates (only services and volumes)", k)
		}
	}
	var m composeFile
	if err := json.Unmarshal(compose, &m); err != nil {
		return fail("compose.yaml: %v", err)
	}
	var raw struct {
		Services map[string]map[string]json.RawMessage `json:"services"`
	}
	_ = json.Unmarshal(compose, &raw)
	for n, svc := range m.Services {
		svc.keys = slices.Sorted(maps.Keys(raw.Services[n]))
		m.Services[n] = svc
	}
	if s.Title == "" || s.What == "" {
		return fail("template.json needs a title and a what")
	}
	if len(m.Services) == 0 {
		return fail("compose.yaml has no services")
	}

	t := Template{
		Name: name, Title: s.Title, What: s.What, Icon: s.Icon, Questions: s.Questions,
		Backup: s.Backup, MemoryMB: s.MemoryMB, About: s.About, Saved: s.Saved,
		Compose: string(compose), spec: s, model: m,
	}
	sum := sha256.New()
	sum.Write(compose)
	sum.Write([]byte{0})
	sum.Write(specJSON)
	t.Revision = "sha256:" + hex.EncodeToString(sum.Sum(nil))

	questions := map[string]Question{}
	for _, q := range s.Questions {
		switch {
		case !variablePattern.MatchString(q.Name):
			return fail("question %q: its name is a variable's: letters, digits and _, not a digit first", q.Name)
		case questions[q.Name].Name != "":
			return fail("question %s is there twice", q.Name)
		case q.Label == "":
			return fail("question %s has no label", q.Name)
		case q.Type != "" && q.Type != TypeImage && q.Type != TypePort && q.Type != TypePath:
			return fail("question %s: no type %q", q.Name, q.Type)
		case q.Type != "" && (q.Secret || q.MadeUp):
			return fail("question %s: a %s is written into the compose file, so it can't be secret or made up", q.Name, q.Type)
		case q.MadeUp && q.Default != "":
			return fail("question %s: a made-up value has no default", q.Name)
		case q.Length != 0 && (!q.MadeUp || q.Length < 16 || q.Length > 128):
			return fail("question %s: length is for made-up values, 16 to 128", q.Name)
		}
		if q.Default != "" {
			if _, err := q.check(q.Default); err != nil {
				return fail("question %s: its default: %v", q.Name, err)
			}
		}
		questions[q.Name] = q
	}

	// Every ${NAME} is a question, and every question is used.
	used := map[string]bool{}
	for _, match := range placeholder.FindAllStringSubmatchIndex(string(compose), -1) {
		if match[0] > 0 && compose[match[0]-1] == '$' {
			continue // $${…}: a $ for the container's shell
		}
		v := string(compose[match[2]:match[3]])
		if apps.IsDomainVariable(v) {
			continue // ferrybox fills it from the domain at each plan
		}
		if _, ok := questions[v]; !ok {
			return fail("compose.yaml reads ${%s}, which no question asks", v)
		}
		used[v] = true
	}
	for _, q := range s.Questions {
		if !used[q.Name] {
			return fail("question %s is not used in compose.yaml", q.Name)
		}
	}

	// Services: each one of the file has a kind; ports; volumes.
	for _, n := range slices.Sorted(maps.Keys(s.Services)) {
		if _, ok := m.Services[n]; !ok {
			return fail("template.json names a service %s that compose.yaml does not have", n)
		}
	}
	kinds := map[apps.Kind]bool{}
	for _, n := range slices.Sorted(maps.Keys(m.Services)) {
		cs := m.Services[n]
		ss, ok := s.Services[n]
		if !ok {
			return fail("service %s has no kind in template.json", n)
		}
		svc := apps.Service{Name: n, Kind: ss.Kind}
		switch ss.Kind {
		case apps.KindWeb:
			switch {
			case ss.PortFrom != "" && questions[ss.PortFrom].Type != TypePort:
				return fail("service %s: port_from must name a port question", n)
			case ss.PortFrom == "" && (ss.Port < 1 || ss.Port > 65535):
				return fail("web service %s needs a port", n)
			}
			svc.Port = ss.Port
		case apps.KindWorker, apps.KindJob, apps.KindData:
			if ss.Port != 0 || ss.PortFrom != "" {
				return fail("service %s: only a web service has a port", n)
			}
		default:
			return fail("service %s: no kind %q", n, ss.Kind)
		}
		kinds[ss.Kind] = true
		for _, k := range cs.keys {
			if refusedKeys[k] {
				return fail("service %s: %s is not for templates", n, k)
			}
		}
		if cs.Image == "" {
			return fail("service %s has no image", n)
		}
		for _, raw := range cs.Volumes {
			mt, err := parseMount(raw)
			if err != nil {
				return fail("service %s: %v", n, err)
			}
			if !mt.Named {
				return fail("service %s: a host folder (%s) is not for templates: use a named volume", n, mt.Source)
			}
			if _, ok := m.Volumes[mt.Source]; !ok {
				return fail("service %s uses the volume %s, which is not under volumes", n, mt.Source)
			}
			if !mt.ReadOnly && !slices.Contains(svc.Volumes, mt.Source) {
				svc.Volumes = append(svc.Volumes, mt.Source)
			}
		}
		// Two copies on one volume can damage it: a service that writes to
		// one is never parallel. Only web services run side by side.
		svc.Parallel = svc.Kind == apps.KindWeb && len(svc.Volumes) == 0
		// A service of a compose file: it gets what the file asks for.
		svc.Runtime = apps.RuntimeCompose
		t.Services = append(t.Services, svc)
	}
	for _, k := range []apps.Kind{apps.KindWeb, apps.KindWorker, apps.KindJob, apps.KindData} {
		if kinds[k] {
			t.Kinds = append(t.Kinds, k)
		}
	}
	for _, b := range s.Backup {
		if _, ok := m.Services[b.Service]; !ok {
			return fail("backup names a service %s that is not there", b.Service)
		}
		switch b.Engine {
		case "postgres", "mysql", "redis":
		case "volume":
			if _, ok := m.Volumes[b.Volume]; !ok {
				return fail("backup of service %s: no volume %q", b.Service, b.Volume)
			}
		default:
			return fail("backup of service %s: no engine %q (postgres, mysql, redis or volume)", b.Service, b.Engine)
		}
	}
	return t, nil
}

// refusedKeys are service keys a template never has: ferrybox sets the
// names, ports and networks itself, and builds or host access have no place
// in a template (see internal/apps' compose copy for the rules of a file).
var refusedKeys = map[string]bool{
	"build": true, "container_name": true, "ports": true, "networks": true, "network_mode": true,
	"privileged": true, "devices": true, "cap_add": true, "security_opt": true, "pid": true, "ipc": true,
	"uts": true, "userns_mode": true, "volumes_from": true, "env_file": true, "extends": true,
	"depends_on": true, "links": true, "restart": true, "deploy": true, "scale": true, "profiles": true,
	"cgroup_parent": true, "use_api_socket": true,
}

func parseMount(raw json.RawMessage) (mount, error) {
	var short string
	if json.Unmarshal(raw, &short) == nil {
		parts := strings.Split(short, ":")
		if len(parts) < 2 || len(parts) > 3 {
			return mount{}, fmt.Errorf("the volume %q is not name:/path", short)
		}
		m := mount{Source: parts[0], Target: parts[1]}
		if len(parts) == 3 {
			if parts[2] != "ro" && parts[2] != "rw" {
				return mount{}, fmt.Errorf("the volume %q: only ro or rw after the path", short)
			}
			m.ReadOnly = parts[2] == "ro"
		}
		m.Named = m.Source != "" && !strings.ContainsAny(m.Source[:1], "./~$")
		return m, nil
	}
	var long struct {
		Type     string `json:"type"`
		Source   string `json:"source"`
		Target   string `json:"target"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := json.Unmarshal(raw, &long); err != nil {
		return mount{}, fmt.Errorf("a volume makes no sense: %v", err)
	}
	return mount{Source: long.Source, Target: long.Target, ReadOnly: long.ReadOnly, Named: long.Type == "volume" && long.Source != ""}, nil
}

// Summary is the template for a list: without its compose file.
func (t Template) Summary() Template {
	t.Compose = ""
	return t
}
