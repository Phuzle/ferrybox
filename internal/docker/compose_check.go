package docker

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ComposeRequest is a project: the body of POST /v1/docker/compose/check and
// …/up.
type ComposeRequest struct {
	// Name of the project; "": the file's own, or a suggested one.
	Name string `json:"name"`
	File string `json:"file"`
	// Env is the .env file, and Files the others beside the compose file:
	// what env_file names, and files that a container sees.
	Env   string            `json:"env"`
	Files []ComposeTextFile `json:"files"`
	// Values are written into the .env file.
	Values map[string]string `json:"values"`
	// Profiles that are on; null: what COMPOSE_PROFILES in .env says.
	Profiles []string `json:"profiles"`
	// OpenPorts leaves the ports as the file has them. Else only this
	// computer reaches them.
	OpenPorts bool `json:"open_ports"`
	// Edit changes a project that ferrybox has. A line that was shown with a
	// hidden value and still is so keeps the value.
	Edit bool `json:"edit"`
}

// ComposeTextFile is a file beside the compose file.
type ComposeTextFile struct {
	Name string `json:"name"` // api.env, nginx/default.conf
	Text string `json:"text"`
}

// ComposePlan is what a project will be. Nothing was made for it.
type ComposePlan struct {
	Name string `json:"name"`
	// NameFrom is asked, file, or suggested.
	NameFrom string `json:"name_from"`
	// OK: it can be started, with Confirm. Locked: the dashboard's password
	// first, and then it is checked again, as some of it was not looked at.
	OK      bool       `json:"ok"`
	Locked  bool       `json:"locked,omitempty"`
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`

	// Errors are in the file, Refused is what ferrybox does not do or what
	// is taken, and Missing are files.
	Errors   []ComposeProblem  `json:"errors"`
	Refused  []ComposeProblem  `json:"refused"`
	Missing  []ComposeMissing  `json:"missing"`
	Warnings []ComposeProblem  `json:"warnings"`
	Vars     []ComposeVariable `json:"variables"`

	Services []ComposeService `json:"services"`
	Profiles []ComposeProfile `json:"profiles"`
	Volumes  []ComposeVolume  `json:"volumes"`
	Networks []string         `json:"networks"`
	// AsksOpen: the file opens ports to other computers.
	AsksOpen bool `json:"asks_open"`
}

// ComposeMissing is a file that the project needs and ferrybox does not have.
type ComposeMissing struct {
	Path     string   `json:"path"`
	For      string   `json:"for"` // env_file, file, folder, build
	Services []string `json:"services"`
	// CanAdd: it can come with the request. Else Text says what to do.
	CanAdd bool   `json:"can_add"`
	Line   int    `json:"line,omitempty"`
	Text   string `json:"text"`
}

// ComposeVariable is a ${VARIABLE} of the file.
type ComposeVariable struct {
	Name string `json:"name"`
	// Set: it has a value, or the file has one for when it has none
	// (Default, left out when it looks secret).
	Set      bool   `json:"set"`
	Default  string `json:"default,omitempty"`
	Required bool   `json:"required"`
	Secret   bool   `json:"secret"`
}

// ComposeProfile is a group of services that is on or off.
type ComposeProfile struct {
	Name     string   `json:"name"`
	On       bool     `json:"on"`
	Services []string `json:"services"`
}

// ComposeVolume is a named volume.
type ComposeVolume struct {
	Name string `json:"name"`
	// Exists: it is there already, and what is in it is used.
	Exists bool `json:"exists"`
}

// ComposeService is a service as it will be.
type ComposeService struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	Here  bool   `json:"here"` // the image is
	// On: its profile is, or it has none.
	On       bool     `json:"on"`
	Profiles []string `json:"profiles"`
	// Containers are their names; more than one with replicas.
	Containers []string       `json:"containers"`
	Command    []string       `json:"command"`
	Ports      []ComposePort  `json:"ports"`
	Mounts     []ComposeMount `json:"mounts"`
	Memory     int64          `json:"memory"`
	CPUs       float64        `json:"cpus"`
	Restart    string         `json:"restart"`
	// Once: it does one thing and ends, and others wait for that.
	Once   bool     `json:"once"`
	Health bool     `json:"health"` // has a check of its own
	Needs  []string `json:"needs"`
}

// ComposePort is a Port; Range is instead of Host where the file gives several.
type ComposePort struct {
	Port
	Range string `json:"range,omitempty"`
}

// ComposeMount is a volume, folder, file or tmpfs in a container.
type ComposeMount struct {
	Type     string `json:"type"` // volume, folder, file, tmpfs, image
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// composeNumber reads what docker compose writes as a number or as text.
type composeNumber float64

func (n *composeNumber) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	*n = composeNumber(f)
	return err
}

// composeModel is what docker compose makes of the files.
type composeModel struct {
	Name     string
	Services map[string]json.RawMessage
	Networks map[string]struct {
		Name       string
		Driver     string
		DriverOpts map[string]string `json:"driver_opts"`
		External   bool
	}
	Volumes map[string]struct {
		Name       string
		Driver     string
		DriverOpts map[string]string `json:"driver_opts"`
		External   bool
	}
	Configs, Secrets map[string]struct{ File string }
}

type composeLimits struct {
	Memory, CPUs composeNumber
}

type composeFileRef struct{ Source, Target string }

type composeSvc struct {
	Image         string
	ContainerName string `json:"container_name"`
	Command       []string
	Profiles      []string
	Restart       string
	Build         json.RawMessage
	MemLimit      composeNumber `json:"mem_limit"`
	CPUs          composeNumber `json:"cpus"`
	Scale         *int
	Deploy        struct {
		Mode      string
		Replicas  *int
		Resources struct{ Limits composeLimits }
	}
	EnvFile []struct {
		Path     string
		Required *bool
	} `json:"env_file"`
	DependsOn map[string]struct {
		Condition string
		Required  *bool
	} `json:"depends_on"`
	Healthcheck *struct{ Disable bool }
	Ports       []struct {
		HostIP    string `json:"host_ip"`
		Target    int
		Published string
		Protocol  string
	}
	Volumes []struct {
		Type, Source, Target string
		ReadOnly             bool `json:"read_only"`
		Bind                 struct{ Propagation string }
	}
	Configs, Secrets []composeFileRef
	Networks         map[string]json.RawMessage
	NetworkMode      string   `json:"network_mode"`
	CapAdd           []string `json:"cap_add"`
	SecurityOpt      []string `json:"security_opt"`
	PostStart        []struct{ Privileged bool }
	PreStop          []struct{ Privileged bool }
}

// composeKnown are the parts of a service that do nothing to this computer.
// What is not here is refused: something new in docker compose could.
var composeKnown = map[string]bool{}

func init() {
	for _, k := range strings.Fields(`annotations attach blkio_config build cap_add cap_drop cgroup command configs container_name cpu_count cpu_percent
		cpu_period cpu_quota cpu_rt_period cpu_rt_runtime cpu_shares cpuset cpus depends_on deploy develop dns dns_opt dns_search domainname
		entrypoint env_file environment expose external_links extra_hosts group_add healthcheck hostname image init ipc isolation labels links
		logging mac_address mem_limit mem_reservation mem_swappiness memswap_limit network_mode networks oom_kill_disable oom_score_adj pid
		pids_limit platform ports post_start pre_stop profiles pull_policy read_only restart scale secrets security_opt shm_size stdin_open
		stop_grace_period stop_signal storage_opt sysctls tmpfs tty ulimits user userns_mode uts volumes working_dir`) {
		composeKnown[k] = true
	}
}

// defaultCaps are what every container has anyway.
var defaultCaps = strings.Fields(`CHOWN DAC_OVERRIDE FSETID FOWNER MKNOD NET_RAW SETGID SETUID SETFCAP SETPCAP NET_BIND_SERVICE SYS_CHROOT KILL AUDIT_WRITE`)

var (
	composeName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	fileName    = regexp.MustCompile(`^[A-Za-z0-9_.@+-][A-Za-z0-9_.@+ -]{0,99}$`)
	varName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,199}$`)
)

const (
	maxComposeText  = 200 << 10
	maxComposeFiles = 30
)

// composeCheck is a check while it goes on, and what a start needs of it.
type composeCheck struct {
	x      *Compose
	cl     *Client
	req    ComposeRequest
	open   bool   // folders and open ports are allowed
	dir    string // where the files are for now
	plan   ComposePlan
	model  composeModel
	on     map[string]*composeSvc
	all    map[string]*composeSvc
	ports  bool // composePorts is there
	needs  bool // the password
	files  map[string]string
	images []string // of the services that are on
	// binds are the services that see a file of the project, by its name.
	binds map[string][]string
	mark  string // what a token is for
}

// cleanRequest checks what can be checked without looking at anything, and
// puts hidden values back.
func (x *Compose) cleanRequest(q *ComposeRequest) error {
	size := len(q.File) + len(q.Env)
	seen := map[string]bool{}
	for i := range q.Files {
		name, ok := composePath(q.Files[i].Name)
		switch {
		case !ok:
			return ctlBad("%q cannot be the name of a file here. It is a name such as api.env or nginx/default.conf.", short60(q.Files[i].Name))
		case seen[name]:
			return ctlBad("There are two files %s.", name)
		}
		q.Files[i].Name, seen[name] = name, true
		size += len(q.Files[i].Text)
	}
	switch {
	case strings.TrimSpace(q.File) == "":
		return ctlBad("There is no compose file: paste it, or choose one.")
	case size > maxComposeText || len(q.Files) > maxComposeFiles || len(q.Values) > maxOptions || len(q.Profiles) > maxOptions:
		return ctlRefuse(http.StatusRequestEntityTooLarge, "too_big", "That is too much for one project: 200 KB in %d files at most.", maxComposeFiles)
	case q.Name != "" && !composeName.MatchString(q.Name):
		return ctlBad("A project's name has small letters, digits, - and _, and starts with a letter or digit.")
	case strings.ContainsRune(q.Env, 0):
		return ctlBad("The .env file is not a text file.")
	}
	for n, v := range q.Values {
		if !varName.MatchString(n) || strings.ContainsRune(v, 0) {
			return ctlBad("That is not the name of a variable.")
		}
	}
	for _, p := range q.Profiles {
		if !nameOrID.MatchString(p) {
			return ctlBad("That is not the name of a profile.")
		}
	}
	if !q.Edit {
		return nil
	}
	was, err := x.load(q.Name)
	if err != nil {
		return err
	}
	back := func(file, now, old string, env bool) (string, error) {
		text, line := keepHidden(now, old, env)
		if line > 0 {
			e := ctlBad("Line %d of %s has a hidden value (%s) and was changed. Write the value, or show the values first.", line, file, Hidden)
			e.Code = "hidden_changed"
			return "", e
		}
		return text, nil
	}
	if q.File, err = back("the compose file", q.File, was.file, false); err != nil {
		return err
	}
	if q.Env, err = back(".env", q.Env, was.env, true); err != nil {
		return err
	}
	for i, f := range q.Files {
		if q.Files[i].Text, err = back(f.Name, f.Text, was.files[f.Name], isEnvFile(f.Name)); err != nil {
			return err
		}
	}
	return nil
}

// composePath is the name of a file beside the compose file, cleaned.
func composePath(name string) (string, bool) {
	name = path.Clean(strings.TrimSpace(name))
	parts := strings.Split(name, "/")
	if len(parts) > 5 || slices.Contains([]string{composeFile, composeDotenv, composePorts, composeAbout}, strings.ToLower(parts[0])) {
		return "", false
	}
	for _, p := range parts {
		if !fileName.MatchString(p) || p == "." || p == ".." {
			return "", false
		}
	}
	return name, true
}

// isEnvFile says whether a file is read like .env.
func isEnvFile(name string) bool {
	base := strings.ToLower(path.Base(name))
	return strings.HasSuffix(base, ".env") || strings.HasPrefix(base, ".env") || strings.HasPrefix(base, "env.") || base == "env"
}

// writeFiles puts the project's files into dir.
func (k *composeCheck) writeFiles() error {
	k.files = map[string]string{composeFile: k.req.File, composeDotenv: withValues(k.req.Env, k.req.Values)}
	for _, f := range k.req.Files {
		k.files[f.Name] = f.Text
	}
	for name, text := range k.files {
		file := filepath.Join(k.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (k *composeCheck) socket() string { return k.cl.Socket() }

// errComposeSaid ends a check early: the plan says why.
var errComposeSaid = errors.New("the plan says why")

// config asks docker compose for something of the files. What it does not like
// becomes an error of the plan.
func (k *composeCheck) config(ctx context.Context, profiles []string, args ...string) ([]byte, error) {
	out, err := k.x.runCompose(ctx, k.socket(), composeRun{dir: k.dir, name: k.plan.Name, profiles: profiles, ports: k.ports, args: append([]string{"config"}, args...)})
	var no *composeError
	if errors.As(err, &no) {
		k.errored(no.said)
		return nil, errComposeSaid
	}
	return out, err
}

func (k *composeCheck) errored(said string) {
	file := composeFile
	if strings.Contains(said, composeDotenv+":") || strings.Contains(said, "/"+composeDotenv) {
		file = composeDotenv
	}
	for name := range k.files {
		if name != composeFile && name != composeDotenv && strings.Contains(said, filepath.Join(k.dir, name)) {
			file = name
		}
	}
	p := composeSays(said, k.dir, file, k.files[file])
	p.Text = k.x.Control.words(p.Text)
	k.plan.Errors = append(k.plan.Errors, p)
}

func (k *composeCheck) line(keys ...string) int { return lineOf(k.req.File, keys...) }

func (k *composeCheck) refuse(service, key, format string, a ...any) {
	k.plan.Refused = append(k.plan.Refused, ComposeProblem{Service: service, Line: k.line("services", service, key), Code: "refused", Text: fmt.Sprintf(format, a...)})
}

// refuseErr takes over why something of Control's was refused.
func (k *composeCheck) refuseErr(service string, line int, err error) {
	e := k.x.Control.explain(err)
	k.plan.Refused = append(k.plan.Refused, ComposeProblem{Service: service, Line: line, Text: e.Refusal.Error, Code: e.Code, Port: e.Port, FreePort: e.FreePort})
}

func (k *composeCheck) warn(service string, line int, format string, a ...any) {
	k.plan.Warnings = append(k.plan.Warnings, ComposeProblem{Service: service, Line: line, Text: fmt.Sprintf(format, a...)})
}

// check says what a project will be. open: folders and open ports are allowed.
// The files stay in the folder of the check, which the caller removes or uses.
func (x *Compose) check(ctx context.Context, req ComposeRequest, open bool) (*composeCheck, error) {
	k := &composeCheck{x: x, req: req, open: open, binds: map[string][]string{}, on: map[string]*composeSvc{}, all: map[string]*composeSvc{}}
	k.plan = ComposePlan{Name: req.Name, NameFrom: "asked", Errors: []ComposeProblem{}, Refused: []ComposeProblem{}, Missing: []ComposeMissing{}, Warnings: []ComposeProblem{},
		Vars: []ComposeVariable{}, Services: []ComposeService{}, Profiles: []ComposeProfile{}, Volumes: []ComposeVolume{}, Networks: []string{}}
	if err := x.cleanRequest(&k.req); err != nil {
		return nil, err
	}
	var err error
	if k.cl, err = x.Control.client(); err != nil {
		return nil, err
	}
	if _, err := x.program(ctx); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(x.root(), 0o700); err != nil {
		return nil, err
	}
	if k.dir, err = os.MkdirTemp(x.root(), composeTemp); err != nil {
		return nil, err
	}
	if err = k.writeFiles(); err == nil {
		err = k.look(ctx)
	}
	if err != nil && !errors.Is(err, errComposeSaid) {
		os.RemoveAll(k.dir)
		return nil, err
	}
	k.settle()
	return k, nil
}

// settle says whether it can be started, and what a token for it is for.
func (k *composeCheck) settle() {
	p := &k.plan
	missing := slices.ContainsFunc(p.Vars, func(v ComposeVariable) bool { return v.Required && !v.Set })
	p.OK = len(p.Errors) == 0 && len(p.Refused) == 0 && len(p.Missing) == 0 && !missing && len(p.Services) > 0
	p.Locked = k.needs && !k.open
	shown, _ := json.Marshal(p)
	asked, _ := json.Marshal(k.req)
	sum := sha256.Sum256(append(shown, asked...))
	k.mark = "compose " + hex.EncodeToString(sum[:])
	p.OK = p.OK && !p.Locked
}

func (k *composeCheck) look(ctx context.Context) error {
	if p := composeFollows(k.req.File); p != nil {
		k.plan.Errors = append(k.plan.Errors, *p)
		return errComposeSaid
	}
	if err := k.variables(ctx); err != nil {
		return err
	}
	for _, v := range k.plan.Vars {
		if v.Required && !v.Set {
			return errComposeSaid // docker compose reads no further without it
		}
	}
	if err := k.read(ctx); err != nil {
		return err
	}
	see, err := k.x.sees(ctx, k.cl)
	if err != nil {
		return err
	}
	if k.plan.NameFrom == "suggested" {
		// Its name is in the names of all it makes, so it is read again.
		k.plan.Name = k.suggest(see)
		if err := k.read(ctx); err != nil {
			return err
		}
	}
	k.taken(see)
	names := slices.Sorted(maps.Keys(k.on))
	for _, name := range names {
		k.service(name, k.on[name])
	}
	if err := k.networks(ctx); err != nil {
		return err
	}
	if err := k.volumes(ctx, see); err != nil {
		return err
	}
	if err := k.hostPorts(ctx, see); err != nil {
		return err
	}
	if err := k.rest(ctx); err != nil {
		return err
	}
	if len(k.plan.Missing) == 0 && len(k.plan.Refused) == 0 {
		// Everything once more, with what is in the env files.
		if _, err := k.config(ctx, k.profilesOn(), "--quiet"); err != nil {
			return err
		}
	}
	return nil
}

// variables finds the ${VARIABLES} of the file, and which have a value.
func (k *composeCheck) variables(ctx context.Context) error {
	out, err := k.config(ctx, nil, "--no-env-resolution", "--variables", "--format", "json")
	if err != nil {
		return err
	}
	var vars map[string]struct {
		Name, DefaultValue, PresenceValue string
		Required                          bool
	}
	if len(strings.TrimSpace(string(out))) > 0 {
		if err := json.Unmarshal(out, &vars); err != nil {
			return ctlRefuse(http.StatusBadGateway, "no_compose", "ferrybox does not understand what docker compose says about the variables.")
		}
	}
	have, err := k.x.dotenvNames(ctx, k.dir)
	var no *composeError
	if errors.As(err, &no) {
		p := composeSays(no.said, k.dir, composeDotenv, "")
		// Its lines are those of .env, whose values are not for a message.
		p.Text = "This is not how a .env file is written: it has a NAME=value on each line."
		k.plan.Errors = append(k.plan.Errors, p)
		return errComposeSaid
	}
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		v := vars[name]
		one := ComposeVariable{Name: name, Required: v.Required, Secret: SecretName(name), Default: v.DefaultValue}
		_, set := have[name]
		one.Set = have[name] != "" || set && !v.Required || v.DefaultValue != "" || v.PresenceValue != ""
		if one.Secret || HideText(one.Default) != one.Default {
			one.Default = ""
		}
		k.plan.Vars = append(k.plan.Vars, one)
	}
	if k.req.Profiles == nil {
		k.req.Profiles = []string{}
		for p := range strings.SplitSeq(have["COMPOSE_PROFILES"], ",") {
			if p = strings.TrimSpace(p); p != "" {
				k.req.Profiles = append(k.req.Profiles, p)
			}
		}
	}
	return nil
}

func (k *composeCheck) profilesOn() []string { return k.req.Profiles }

// read asks docker compose for the services, all of them, and marks those
// that are on.
func (k *composeCheck) read(ctx context.Context) error {
	k.ports = false
	out, err := k.config(ctx, []string{"*"}, "--no-env-resolution", "--format", "json")
	if err != nil {
		return err
	}
	if err := k.decode(out); err != nil {
		return err
	}
	if !k.req.OpenPorts {
		if err := k.closePorts(); err != nil {
			return err
		}
		if k.ports {
			if out, err = k.config(ctx, []string{"*"}, "--no-env-resolution", "--format", "json"); err != nil {
				return err
			}
			if err := k.decode(out); err != nil {
				return err
			}
		}
	}
	if k.plan.Name == "" {
		k.plan.Name, k.plan.NameFrom = k.model.Name, "file"
		if k.model.Name == strings.TrimLeft(strings.ToLower(filepath.Base(k.dir)), "._-") {
			k.plan.Name, k.plan.NameFrom = "", "suggested"
		}
	}
	// Docker compose itself says which are on: it also sees a service that
	// needs one that is not.
	names, err := k.config(ctx, k.profilesOn(), "--no-env-resolution", "--services")
	if err != nil {
		return err
	}
	k.on = map[string]*composeSvc{}
	for name := range strings.FieldsSeq(string(names)) {
		if s := k.all[name]; s != nil {
			k.on[name] = s
		}
	}
	if len(k.on) == 0 {
		text := "No service is on. Switch on a profile."
		if len(k.all) == 0 {
			text = "The file has no services."
		}
		k.plan.Errors = append(k.plan.Errors, ComposeProblem{File: composeFile, Text: text})
		if len(k.all) == 0 {
			return errComposeSaid
		}
	}
	groups := map[string][]string{}
	for name, s := range k.all {
		for _, p := range s.Profiles {
			groups[p] = append(groups[p], name)
		}
	}
	k.plan.Profiles = []ComposeProfile{}
	for _, p := range slices.Sorted(maps.Keys(groups)) {
		slices.Sort(groups[p])
		k.plan.Profiles = append(k.plan.Profiles, ComposeProfile{Name: p, On: slices.Contains(k.req.Profiles, p) || slices.Contains(k.req.Profiles, "*"), Services: groups[p]})
	}
	return nil
}

func (k *composeCheck) decode(out []byte) error {
	k.model, k.all = composeModel{}, map[string]*composeSvc{}
	bad := func(error) error {
		return ctlRefuse(http.StatusBadGateway, "no_compose", "ferrybox does not understand what docker compose makes of this file.")
	}
	if err := json.Unmarshal(out, &k.model); err != nil {
		return bad(err)
	}
	for name, raw := range k.model.Services {
		s := &composeSvc{}
		if err := json.Unmarshal(raw, s); err != nil {
			return bad(err)
		}
		k.all[name] = s
	}
	return nil
}

func openTo(ip string) bool {
	switch strings.Trim(ip, "[]") {
	case "127.0.0.1", "::1", "localhost":
		return false
	}
	return true
}

// closePorts writes composePorts: the same ports, for this computer only.
func (k *composeCheck) closePorts() error {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(k.all)) {
		s := k.all[name]
		open := false
		var ports []map[string]any
		for _, p := range s.Ports {
			if openTo(p.HostIP) {
				open, p.HostIP = true, "127.0.0.1"
			}
			one := map[string]any{"target": p.Target, "host_ip": p.HostIP, "protocol": p.Protocol}
			if p.Published != "" {
				one["published"] = p.Published
			}
			ports = append(ports, one)
		}
		if !open {
			continue
		}
		key, _ := json.Marshal(name) // JSON is YAML
		list, _ := json.Marshal(ports)
		fmt.Fprintf(&b, "  %s:\n    ports: !override %s\n", key, list)
	}
	if b.Len() == 0 {
		return nil
	}
	k.ports, k.plan.AsksOpen = true, true
	text := "# Written by ferrybox: only this computer reaches the ports.\nservices:\n" + b.String()
	return os.WriteFile(filepath.Join(k.dir, composePorts), []byte(text), 0o600)
}

// suggest makes up a name: what the first service that others connect to runs.
func (k *composeCheck) suggest(see composeSeen) string {
	image := ""
	for _, name := range slices.Sorted(maps.Keys(k.on)) {
		if s := k.on[name]; image == "" || len(s.Ports) > 0 {
			if image = s.Image; len(s.Ports) > 0 {
				break
			}
		}
	}
	base, _ := splitImage(image)
	base = regexp.MustCompile(`[^a-z0-9_-]+`).ReplaceAllString(strings.ToLower(path.Base(base)), "-")
	if base = strings.Trim(base, "-_"); base == "" || len(base) > 50 || !composeName.MatchString(base) {
		base = "project"
	}
	name := base
	for n := 2; see.projects[name] || k.x.has(name); n++ {
		name = fmt.Sprintf("%s-%d", base, n)
	}
	return name
}

// taken says whether the project's name is another one's.
func (k *composeCheck) taken(see composeSeen) {
	name := k.plan.Name
	mine := k.x.has(name)
	refuse := func(format string, a ...any) {
		k.plan.Refused = append(k.plan.Refused, ComposeProblem{Line: k.line("name"), Code: "name_taken", Text: fmt.Sprintf(format, a...)})
	}
	switch {
	case k.req.Edit:
	case mine:
		refuse("There is a project %s already, started from here. Edit that one, or choose another name.", name)
		return
	}
	if from, other := see.elsewhere(name, k.x.home(name)); other {
		refuse("There is a project %s already, made elsewhere%s. Choose another name.", name, from)
	}
}

// service looks at a service that is on: what ferrybox does not do, and the
// files it needs.
func (k *composeCheck) service(name string, s *composeSvc) {
	var keys map[string]json.RawMessage
	if json.Unmarshal(k.model.Services[name], &keys) != nil {
		k.refuse(name, "", "ferrybox does not understand this service.")
		return
	}
	is := func(key string) string {
		var v string
		_ = json.Unmarshal(keys[key], &v)
		return v
	}
	const takesOver = "it could take over this computer"
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		v := string(keys[key])
		if v == "null" || v == "[]" || v == "{}" || v == `""` || v == "false" || strings.HasPrefix(key, "x-") {
			continue
		}
		switch key {
		case "privileged", "devices", "device_cgroup_rules", "volumes_from", "cgroup_parent", "runtime", "credential_spec":
			k.refuse(name, key, "ferrybox never runs a container with %s: %s.", key, k.words(takesOver))
		case "use_api_socket":
			k.refuse(name, key, "use_api_socket gives the container Docker itself, and with it this computer. ferrybox does not do that.")
		case "provider":
			k.refuse(name, key, "provider runs a program on this computer, not a container. ferrybox does not do that.")
		case "pid", "ipc", "uts", "userns_mode", "cgroup":
			if m := is(key); m != "private" && m != "shareable" && m != "none" && !strings.HasPrefix(m, "service:") {
				k.refuse(name, key, "ferrybox does not run a container with %s: %s.", key+": "+m, k.words(takesOver))
			}
		case "network_mode":
			if m := s.NetworkMode; m == "host" {
				k.refuse(name, key, "%s", errHostNetwork.Refusal.Error)
			} else if m != "none" && m != "bridge" && !strings.HasPrefix(m, "service:") {
				k.refuse(name, key, "ferrybox does not run a container in the network of another one (%s).", m)
			}
		case "cap_add":
			for _, c := range s.CapAdd {
				if !slices.Contains(defaultCaps, strings.TrimPrefix(strings.ToUpper(c), "CAP_")) {
					k.refuse(name, key, "ferrybox never runs a container with cap_add %s: %s.", c, k.words(takesOver))
				}
			}
		case "security_opt":
			for _, o := range s.SecurityOpt {
				if o != "no-new-privileges" && o != "no-new-privileges:true" && o != "no-new-privileges=true" {
					k.refuse(name, key, "security_opt %s takes away what keeps a container apart from %s. ferrybox does not do that.", o, k.x.where())
				}
			}
		case "post_start", "pre_stop":
			if strings.Contains(strings.ReplaceAll(v, " ", ""), `"privileged":true`) {
				k.refuse(name, key, "ferrybox never runs a command with privileged: %s.", k.words(takesOver))
			}
		case "build":
			if s.Image == "" {
				k.missing("build", ".", name, k.line("services", name, "build"), false,
					fmt.Sprintf("%s is built from its source code, which ferrybox does not have. Build it in a terminal with docker compose build, and give the service an image: with the name of what was built.", name))
			}
		default:
			if !composeKnown[key] {
				k.refuse(name, key, "ferrybox does not know %s, so it cannot say what it does to this computer.", key)
			}
		}
	}
	for _, f := range s.EnvFile {
		rel, inside := k.inside(f.Path)
		_, have := k.files[rel]
		line := k.line("services", name, "env_file")
		switch {
		case inside && have:
		case !inside:
			k.refuse(name, "env_file", "env_file %s is somewhere else on this computer, where ferrybox does not look. Add the file here, and write its name only.", f.Path)
		case f.Required != nil && !*f.Required:
			k.warn(name, line, "%s is not here. The file says that %s also works without it.", rel, name)
		default:
			k.missing("env_file", rel, name, line, true, fmt.Sprintf("%s takes variables from %s.", name, rel))
		}
	}
	for _, v := range s.Volumes {
		line := cmp.Or(lineWithin(k.req.File, k.line("services", name, "volumes"), v.Target), k.line("services", name))
		if !path.IsAbs(v.Target) {
			// docker compose takes a:/a for a disk of Windows.
			k.refuse(name, "volumes", "%s is not a place in a container: that is a whole path such as /data. The name of a volume has two letters or more.", v.Target)
			continue
		}
		switch v.Type {
		case "volume", "tmpfs", "image":
		case "bind":
			if v.Bind.Propagation != "" && v.Bind.Propagation != "rprivate" && v.Bind.Propagation != "private" {
				k.refuse(name, "volumes", "ferrybox does not share a folder both ways (propagation %s).", v.Bind.Propagation)
				continue
			}
			k.bind(name, line, v.Source, v.Target, v.ReadOnly)
		default:
			k.refuse(name, "volumes", "ferrybox does not know mounts of the kind %s.", v.Type)
		}
	}
	for what, refs := range map[string][]composeFileRef{"configs": s.Configs, "secrets": s.Secrets} {
		from := k.model.Configs
		if what == "secrets" {
			from = k.model.Secrets
		}
		for _, r := range refs {
			if f := from[r.Source].File; f != "" {
				k.bind(name, k.line(what, r.Source), f, cmp.Or(r.Target, r.Source), true)
			}
		}
	}
}

func (k *composeCheck) words(s string) string {
	return strings.ReplaceAll(s, "this computer", k.x.where())
}

func lineWithin(text string, start int, word string) int {
	if start == 0 || word == "" {
		return 0
	}
	return lineWith(text, word, start)
}

// inside says whether a path is beside the compose file, and what it is called
// there.
func (k *composeCheck) inside(file string) (string, bool) {
	for _, d := range []string{k.dir, realPath(k.dir)} {
		if rel, err := filepath.Rel(d, file); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}

func (k *composeCheck) missing(what, file, service string, line int, canAdd bool, text string) {
	if _, ok := composePath(file); canAdd && !ok {
		canAdd = false
		text += " ferrybox cannot keep a file of this name."
	}
	for i := range k.plan.Missing {
		if m := &k.plan.Missing[i]; m.For == what && m.Path == file && what != "build" {
			if !slices.Contains(m.Services, service) {
				m.Services = append(m.Services, service)
			}
			return
		}
	}
	k.plan.Missing = append(k.plan.Missing, ComposeMissing{Path: file, For: what, Services: []string{service}, CanAdd: canAdd, Line: line, Text: text})
}

// bind looks at a file or folder that a container shall see.
func (k *composeCheck) bind(service string, line int, source, target string, readOnly bool) {
	rel, inside := k.inside(source)
	if inside {
		_, have := k.files[rel]
		switch {
		case rel == composeFile || rel == composeDotenv || rel == "." || rel == composePorts || rel == composeAbout:
			k.refuse(service, "volumes", "ferrybox does not give a container the project's own folder. Use a volume, or the whole path of a folder.")
		case have && k.x.Server != "":
			k.plan.Missing = append(k.plan.Missing, ComposeMissing{Path: rel, For: "file", Services: []string{service}, Line: line,
				Text: fmt.Sprintf("%s wants to see the file %s, which is here and not on %s. Write what is in it under configs: with content: instead.", service, rel, k.x.Server)})
		case have:
			k.binds[rel] = append(k.binds[rel], service)
		case k.x.Server != "":
			k.missing("folder", rel, service, line, false, fmt.Sprintf("%s wants to see %s, which would be next to the compose file. On %s there is no such folder. Use a volume, or configs: with content: for a file.", service, rel, k.x.Server))
		case path.Ext(rel) != "" && path.Ext(target) != "" || readOnly && path.Ext(rel) != "":
			k.missing("file", rel, service, line, true, fmt.Sprintf("%s wants to see the file %s, which is next to the compose file.", service, rel))
		default:
			k.missing("folder", rel, service, line, false, fmt.Sprintf("%s wants to see the folder %s next to the compose file, and ferrybox has only the file. Write the folder's whole path instead, or use a volume.", service, rel))
		}
		return
	}
	if k.x.Server != "" {
		k.plan.Refused = append(k.plan.Refused, ComposeProblem{Service: service, Line: line, Code: "refused",
			Text: fmt.Sprintf("%s wants to see the folder %s of %s. ferrybox cannot look at what is in a folder there, so it does not hand it out. Use a volume.", service, source, k.x.Server)})
		return
	}
	k.needs = true
	if !k.open {
		return // what is on this computer is not for a locked page
	}
	if _, err := k.x.Control.folder(k.cl, source); err != nil {
		k.refuseErr(service, line, err)
		return
	}
	can := "read and change"
	if readOnly {
		can = "read"
	}
	k.warn(service, line, "%s can %s what is in %s.", service, can, source)
}

// networks looks at the ones that services which are on use.
func (k *composeCheck) networks(ctx context.Context) error {
	used := map[string]string{}
	for name, s := range k.on {
		for n := range s.Networks {
			used[n] = name
		}
	}
	for _, key := range slices.Sorted(maps.Keys(used)) {
		n := k.model.Networks[key]
		line := k.line("networks", key)
		refuse := func(format string, a ...any) {
			k.plan.Refused = append(k.plan.Refused, ComposeProblem{Line: line, Code: "refused", Text: fmt.Sprintf(format, a...)})
		}
		switch {
		case n.Driver == "host" || n.Name == "host":
			refuse("%s", errHostNetwork.Refusal.Error)
			continue
		case n.Driver != "" && n.Driver != "bridge" && n.Driver != "overlay" && n.Driver != "none":
			refuse("The network %s has the driver %s, which puts containers beside %s in its own network. ferrybox does not do that.", key, n.Driver, k.x.where())
			continue
		case len(n.DriverOpts) > 0:
			k.needs = true
			k.warn("", line, "The network %s has options of its own (driver_opts), which can open ports to other computers.", key)
		}
		if n.External {
			if err := k.x.Control.network(ctx, k.cl, n.Name); err != nil {
				if k.x.Control.explain(err).status >= 500 {
					return err
				}
				k.refuseErr("", line, err)
			}
			continue
		}
		k.plan.Networks = append(k.plan.Networks, n.Name)
	}
	return nil
}

// volumes looks at the named ones that services which are on use.
func (k *composeCheck) volumes(ctx context.Context, see composeSeen) error {
	used := map[string]bool{}
	for _, s := range k.on {
		for _, v := range s.Volumes {
			if v.Type == "volume" && v.Source != "" {
				used[v.Source] = true
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(used)) {
		v := k.model.Volumes[key]
		line := k.line("volumes", key)
		refuse := func(format string, a ...any) {
			k.plan.Refused = append(k.plan.Refused, ComposeProblem{Line: line, Code: "refused", Text: fmt.Sprintf(format, a...)})
		}
		// A volume can be a folder of this computer in disguise.
		if dev := v.DriverOpts["device"]; path.IsAbs(dev) || filepath.IsAbs(dev) || strings.Contains(v.DriverOpts["o"], "bind") {
			if k.x.Server != "" {
				refuse("The volume %s is the folder %s of %s. ferrybox cannot look at what is in a folder there, so it does not hand it out.", key, dev, k.x.Server)
				continue
			}
			k.needs = true
			if k.open {
				if strings.HasPrefix(dev, "/dev/") {
					refuse("The volume %s is a disk of this computer (%s). ferrybox does not hand it out.", key, dev)
				} else if _, err := k.x.Control.folder(k.cl, dev); err != nil {
					k.refuseErr("", line, err)
				} else {
					k.warn("", line, "The volume %s is the folder %s.", key, dev)
				}
			}
			continue
		}
		var there struct{ Options, Labels map[string]string }
		err := k.cl.Get(ctx, "/volumes/"+url.PathEscape(v.Name), nil, &there)
		switch {
		case IsNotFound(err) && v.External:
			refuse("There is no volume %s. The file says that it is there already (external).", v.Name)
			continue
		case IsNotFound(err):
			k.plan.Volumes = append(k.plan.Volumes, ComposeVolume{Name: v.Name})
			continue
		case err != nil:
			return err
		}
		if err := k.x.Control.volume(ctx, k.cl, v.Name, k.open); err != nil {
			e := k.x.Control.explain(err)
			switch {
			case e.Code == "locked":
				k.needs = true
			case e.status >= 500:
				return err
			default:
				k.refuseErr("", line, err)
			}
			continue
		}
		k.plan.Volumes = append(k.plan.Volumes, ComposeVolume{Name: v.Name, Exists: true})
		if !k.req.Edit {
			k.warn("", line, "The volume %s is there already, and what is in it is used.", v.Name)
		}
	}
	return nil
}

// hostPorts looks whether the ports are free.
func (k *composeCheck) hostPorts(ctx context.Context, see composeSeen) error {
	mine := map[portUse]string{}
	taken := func(p portUse) bool { return mine[p] != "" || see.ports[p].name != "" }
	for _, name := range slices.Sorted(maps.Keys(k.on)) {
		s := k.on[name]
		line := k.line("services", name, "ports")
		for _, p := range s.Ports {
			if openTo(p.HostIP) {
				k.plan.AsksOpen, k.needs = true, true
			}
			port, err := strconv.Atoi(p.Published)
			if err != nil || port == 0 {
				continue // a free one, or several to choose from
			}
			use := portUse{port, cmp.Or(p.Protocol, "tcp")}
			by := ""
			switch {
			case mine[use] != "":
				by = "the service " + mine[use] + " of this file"
			case see.ports[use].project == k.plan.Name && k.req.Edit:
			case see.ports[use].name != "":
				by = "the container " + see.ports[use].name
			case k.x.Server == "" && portBusy(ctx, use):
				by = "another program"
			}
			mine[use] = name
			if by == "" {
				continue
			}
			free := 0
			if k.x.Server == "" {
				free = freePort(ctx, port+1, use.proto, taken)
			}
			text := fmt.Sprintf("Port %d of %s is used by %s.", port, k.x.where(), by)
			if free != 0 {
				text += fmt.Sprintf(" %d is free.", free)
			}
			k.plan.Refused = append(k.plan.Refused, ComposeProblem{Service: name, Line: lineWithin(k.req.File, line, p.Published), Code: "port_taken", Text: text, Port: port, FreePort: free})
		}
	}
	return nil
}

// rest fills in the services: names, images and limits.
func (k *composeCheck) rest(ctx context.Context) error {
	room, err := roomOf(ctx, k.cl)
	if err != nil {
		return err
	}
	see, err := k.x.sees(ctx, k.cl)
	if err != nil {
		return err
	}
	once := map[string]bool{}
	for _, s := range k.all {
		for n, d := range s.DependsOn {
			if d.Condition == "service_completed_successfully" {
				once[n] = true
			}
		}
	}
	here := map[string]bool{}
	names := map[string]string{} // of containers, of this file
	var free []string            // without a memory limit
	for _, name := range slices.Sorted(maps.Keys(k.all)) {
		s := k.all[name]
		out := ComposeService{Name: name, Image: s.Image, On: k.on[name] != nil, Profiles: orEmpty(s.Profiles), Containers: []string{}, Ports: []ComposePort{}, Mounts: []ComposeMount{},
			Command: []string{}, Restart: cmp.Or(s.Restart, "no"), Once: once[name], Health: s.Healthcheck != nil && !s.Healthcheck.Disable, Needs: slices.Sorted(maps.Keys(s.DependsOn)),
			Memory: int64(max(s.MemLimit, s.Deploy.Resources.Limits.Memory)), CPUs: float64(max(s.CPUs, s.Deploy.Resources.Limits.CPUs))}
		if out.Needs == nil {
			out.Needs = []string{}
		}
		for i := range s.Command {
			s.Command[i] = strings.ReplaceAll(s.Command[i], "$$", "$")
		}
		out.Command = HideArgs(s.Command)
		for _, p := range s.Ports {
			one := ComposePort{Port: Port{Container: p.Target, Protocol: cmp.Or(p.Protocol, "tcp"), Open: openTo(p.HostIP)}}
			if one.Host, err = strconv.Atoi(p.Published); err != nil {
				one.Host, one.Range = 0, p.Published
			}
			out.Ports = append(out.Ports, one)
		}
		for _, v := range s.Volumes {
			m := ComposeMount{Type: v.Type, Source: v.Source, Target: v.Target, ReadOnly: v.ReadOnly}
			switch v.Type {
			case "bind":
				m.Type = "folder"
				if rel, inside := k.inside(v.Source); inside {
					m.Source, m.Type = rel, "file"
				}
			case "volume":
				if n := k.model.Volumes[v.Source].Name; n != "" {
					m.Source = n
				}
			}
			out.Mounts = append(out.Mounts, m)
		}
		n := 1
		if s.Scale != nil {
			n = *s.Scale
		} else if s.Deploy.Replicas != nil {
			n = *s.Deploy.Replicas
		}
		for i := range min(n, 100) {
			c := s.ContainerName
			if c == "" {
				c = fmt.Sprintf("%s-%s-%d", k.plan.Name, name, i+1)
			}
			out.Containers = append(out.Containers, c)
			if !out.On {
				continue
			}
			line := cmp.Or(k.line("services", name, "container_name"), k.line("services", name))
			if other, ok := see.names[c]; ok && (other != k.plan.Name || !k.req.Edit) {
				if !slices.ContainsFunc(k.plan.Refused, func(p ComposeProblem) bool { return p.Code == "name_taken" && p.Service == "" }) {
					k.refuseErr(name, line, errNameTaken(c))
				}
			} else if names[c] != "" {
				k.refuse(name, "container_name", "%s and %s have the same container_name %s.", names[c], name, c)
			}
			names[c] = name
		}
		if s.Image != "" && imageRef.MatchString(s.Image) {
			if _, ok := here[s.Image]; !ok {
				if here[s.Image], err = imageHere(ctx, k.cl, s.Image); err != nil {
					return err
				}
			}
			out.Here = here[s.Image]
			if out.On && !slices.Contains(k.images, s.Image) {
				k.images = append(k.images, s.Image)
			}
		} else if s.Image != "" && out.On {
			k.refuse(name, "image", "%s is not the name of an image. It looks like postgres:17 or ghcr.io/someone/app:1.2.", s.Image)
		}
		if out.On {
			if err := room.fits(out.Memory, out.CPUs); err != nil {
				k.refuseErr(name, k.line("services", name), err)
			}
			if len(s.Build) > 0 && string(s.Build) != "null" && s.Image != "" {
				k.warn(name, k.line("services", name, "build"), "ferrybox does not build %s. It uses the image %s as it is.", name, s.Image)
			}
			if out.Memory == 0 && !out.Once {
				free = append(free, name)
			}
		}
		k.plan.Services = append(k.plan.Services, out)
	}
	if len(free) > 0 {
		k.warn("", 0, "Without a memory limit, one of these can take all there is: %s. mem_limit sets one.", strings.Join(free, ", "))
	}
	return nil
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
