package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// The files of a project in its folder.
const (
	composeFile   = "compose.yaml"
	composeDotenv = ".env"
	composePorts  = "compose.ports.yaml" // ports for this computer only
	composeAbout  = "ferrybox.json"
	composeTemp   = ".check-*"
)

// More labels of docker compose (see collect.go).
const (
	labelFolder = "com.docker.compose.project.working_dir"
	labelFiles  = "com.docker.compose.project.config_files"
	labelOneOff = "com.docker.compose.oneoff"
)

// Compose is the daemon service that starts whole projects from a compose
// file, and looks after the ones it started. There is one for each Docker:
// all it does goes through that of its Control.
//
// docker compose does the work. It reads the files, too: this only asks it.
type Compose struct {
	// Control has the Docker, and the rules of what a container never gets.
	Control *Control
	// ID is the folder of this Docker's projects in the workspace; "" is
	// this computer's.
	ID string
	// Server is the name of the server that this Docker is on; "" is this
	// computer. Folders and files of this computer are not on a server.
	Server string

	ctx  context.Context // ends when the daemon stops
	stop context.CancelFunc
	wg   sync.WaitGroup
	// find finds docker compose; nil: findCompose.
	find func(ctx context.Context, home string) (composeProgram, error)
	// runs is docker compose in tests; nil: the real one.
	runs   func(ctx context.Context, r composeRun) ([]byte, error)
	tokens confirm.Tokens

	finding sync.Mutex
	found   composeProgram

	mu      sync.Mutex
	stopped bool
	jobs    []*composeJob // oldest first; only the last can go on
}

var (
	_ daemon.Service  = (*Compose)(nil)
	_ daemon.Router   = (*Compose)(nil)
	_ activity.Source = (*Compose)(nil)
)

// WithCompose gives each place its own Compose (Places.With).
func WithCompose(p *Parts) []daemon.Service {
	return []daemon.Service{&Compose{Control: p.Control, ID: composeID(p.At), Server: p.At}}
}

// composeID is the folder of a place's projects: like its database, not its
// name, which is the user's.
func composeID(host string) string {
	if host == "" {
		return ""
	}
	return strings.TrimSuffix(fileOf(host), ".db")
}

// Name implements daemon.Service.
func (x *Compose) Name() string { return "docker-compose" }

// Start implements daemon.Service. Its Control has to be started first.
func (x *Compose) Start(ctx context.Context, _ daemon.Host) (func(context.Context) error, error) {
	x.ctx, x.stop = context.WithCancel(context.WithoutCancel(ctx))
	x.sweep()
	return func(ctx context.Context) error {
		x.mu.Lock()
		x.stopped = true
		x.mu.Unlock()
		x.stop()
		done := make(chan struct{})
		go func() { x.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("docker: %w", ctx.Err())
		}
	}, nil
}

// where is this Docker's computer in words.
func (x *Compose) where() string {
	if x.Server != "" {
		return x.Server
	}
	return "this computer"
}

// root has a folder for each project.
func (x *Compose) root() string {
	id := x.ID
	if id == "" {
		id = "local"
	}
	return filepath.Join(x.Control.ws.Dir, "docker", "compose", id)
}

func (x *Compose) home(project string) string { return filepath.Join(x.root(), project) }

// has says whether ferrybox has the files of a project.
func (x *Compose) has(project string) bool {
	if !composeName.MatchString(project) {
		return false
	}
	_, err := os.Stat(filepath.Join(x.home(project), composeAbout))
	return err == nil
}

// sweep removes what a check left behind when ferrybox was killed.
func (x *Compose) sweep() {
	entries, _ := os.ReadDir(x.root())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), strings.TrimSuffix(composeTemp, "*")) {
			os.RemoveAll(filepath.Join(x.root(), e.Name()))
		}
	}
}

// composeNotes is composeAbout: what ferrybox knows beside the files.
type composeNotes struct {
	Made      time.Time `json:"made"`
	Changed   time.Time `json:"changed"`
	Profiles  []string  `json:"profiles"`
	OpenPorts bool      `json:"open_ports"`
	Services  []string  `json:"services"` // that are on
	Files     []string  `json:"files"`    // beside the compose file and .env
}

// composeSaved is a project as it is on the disk.
type composeSaved struct {
	composeNotes
	name, file, env string
	files           map[string]string
}

func errNoProject(name string) *ctlError {
	return ctlRefuse(http.StatusNotFound, "not_found", "ferrybox has no compose file of a project %s.", name)
}

func (x *Compose) notes(name string) (composeNotes, error) {
	var n composeNotes
	if !composeName.MatchString(name) {
		return n, ctlBad("That is not the name of a project.")
	}
	b, err := os.ReadFile(filepath.Join(x.home(name), composeAbout))
	if errors.Is(err, fs.ErrNotExist) {
		return n, errNoProject(name)
	}
	if err == nil {
		err = json.Unmarshal(b, &n)
	}
	if err != nil {
		x.Control.log.Error("docker: reading a project's files", "project", name, "err", err)
		return n, ctlRefuse(http.StatusInternalServerError, "internal", "The files of %s could not be read. ferrybox's log says why.", name)
	}
	n.Profiles, n.Services, n.Files = orEmpty(n.Profiles), orEmpty(n.Services), orEmpty(n.Files)
	return n, nil
}

// load reads a project's files.
func (x *Compose) load(name string) (composeSaved, error) {
	n, err := x.notes(name)
	if err != nil {
		return composeSaved{}, err
	}
	s := composeSaved{composeNotes: n, name: name, files: map[string]string{}}
	read := func(file string) string {
		b, e := os.ReadFile(filepath.Join(x.home(name), filepath.FromSlash(file)))
		if e != nil && err == nil {
			err = e
		}
		return string(b)
	}
	s.file, s.env = read(composeFile), read(composeDotenv)
	for _, f := range n.Files {
		s.files[f] = read(f)
	}
	if err != nil {
		x.Control.log.Error("docker: reading a project's files", "project", name, "err", err)
		return s, ctlRefuse(http.StatusInternalServerError, "internal", "The files of %s could not be read. ferrybox's log says why.", name)
	}
	return s, nil
}

// request is the project as it is, to do it again.
func (s composeSaved) request() ComposeRequest {
	q := ComposeRequest{Name: s.name, File: s.file, Env: s.env, Profiles: s.Profiles, OpenPorts: s.OpenPorts, Edit: true, Files: []ComposeTextFile{}}
	for _, f := range s.Files {
		q.Files = append(q.Files, ComposeTextFile{Name: f, Text: s.files[f]})
	}
	return q
}

// ComposeList is the body of GET /v1/docker/compose.
type ComposeList struct {
	Program  ComposeProgram        `json:"program"`
	Projects []ComposeProjectShort `json:"projects"`
	// Others are projects that were made elsewhere.
	Others []ComposeOther `json:"others"`
	// Job is the one that goes on now.
	Job string `json:"job,omitempty"`
}

// ComposeProjectShort is a project that ferrybox started.
type ComposeProjectShort struct {
	Name string `json:"name"`
	composeNotes
	// Containers is how many it has now; -1 while Docker does not answer.
	Containers int `json:"containers"`
}

// ComposeOther is a project of docker compose that ferrybox did not start.
type ComposeOther struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
	// Files are the compose files, whole paths.
	Files []string `json:"files"`
}

func (x *Compose) list(ctx context.Context) ComposeList {
	out := ComposeList{Projects: []ComposeProjectShort{}, Others: []ComposeOther{}}
	if p, err := x.program(ctx); err != nil {
		out.Program = ComposeProgram{Why: x.Control.explain(err).Refusal.Error, Install: composeInstall()}
	} else {
		out.Program = ComposeProgram{OK: true, Version: p.version, Path: p.path}
	}
	see := composeSeen{}
	known := false
	if cl, err := x.Control.client(); err == nil {
		ctx, cancel := context.WithTimeout(ctx, askFor)
		see, err = x.sees(ctx, cl)
		cancel()
		known = err == nil
	}
	entries, _ := os.ReadDir(x.root()) // sorted; none yet is no error
	for _, e := range entries {
		n, err := x.notes(e.Name())
		if err != nil || !e.IsDir() {
			continue
		}
		p := ComposeProjectShort{Name: e.Name(), composeNotes: n, Containers: -1}
		if known {
			p.Containers = len(see.of(p.Name))
		}
		out.Projects = append(out.Projects, p)
	}
	for _, name := range see.projectNames() {
		if _, other := see.elsewhere(name, x.home(name)); !other {
			continue
		}
		o := ComposeOther{Name: name, Files: []string{}}
		for _, b := range see.of(name) {
			o.Folder = b.Labels[labelFolder]
			if f := b.Labels[labelFiles]; f != "" {
				o.Files = strings.Split(f, ",")
			}
			if o.Folder != "" {
				break
			}
		}
		out.Others = append(out.Others, o)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if j := x.going(); j != nil {
		out.Job = j.ID
	}
	return out
}

// ComposeProject is a project with its files. Values that look secret are
// left out, and Hidden says how many lines have one.
type ComposeProject struct {
	Name string `json:"name"`
	composeNotes
	File   string            `json:"file"`
	Env    string            `json:"env"`
	Files  []ComposeTextFile `json:"files"`
	Hidden int               `json:"hidden"`
	Folder string            `json:"folder"`
}

// project is one with its files. show: with every value.
func (x *Compose) project(name string, show bool) (ComposeProject, error) {
	s, err := x.load(name)
	if err != nil {
		return ComposeProject{}, err
	}
	out := ComposeProject{Name: name, composeNotes: s.composeNotes, Files: []ComposeTextFile{}, Folder: x.home(name)}
	hide := func(text string, env bool) string {
		if show {
			return text
		}
		text, n := shownText(text, env)
		out.Hidden += n
		return text
	}
	out.File, out.Env = hide(s.file, false), hide(s.env, true)
	for _, f := range s.composeNotes.Files {
		out.Files = append(out.Files, ComposeTextFile{Name: f, Text: hide(s.files[f], isEnvFile(f))})
	}
	return out, nil
}

// composeBox is a container in Docker's list.
type composeBox struct {
	ID      string `json:"Id"`
	Names   []string
	Image   string
	ImageID string
	State   string
	Status  string
	Labels  map[string]string
	Ports   []struct {
		PublicPort int
		Type       string
	}
}

func (b composeBox) name() string {
	if len(b.Names) == 0 {
		return b.ID
	}
	return strings.TrimPrefix(b.Names[0], "/")
}

func (b composeBox) service() string { return b.Labels[labelService] }

type portHolder struct{ name, project string }

// composeSeen is what Docker has now.
type composeSeen struct {
	boxes    []composeBox
	names    map[string]string // the project of a container, by its name
	ports    map[portUse]portHolder
	projects map[string]bool
}

// of are the containers of a project, without those of docker compose run.
func (s composeSeen) of(project string) []composeBox {
	var out []composeBox
	for _, b := range s.boxes {
		if b.Labels[labelProject] == project && b.Labels[labelOneOff] != "True" {
			out = append(out, b)
		}
	}
	return out
}

func (s composeSeen) projectNames() []string {
	out := make([]string, 0, len(s.projects))
	for n := range s.projects {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// elsewhere says whether a project has containers that were not made from the
// folder home, and where from.
func (s composeSeen) elsewhere(project, home string) (from string, other bool) {
	for _, b := range s.of(project) {
		dir := b.Labels[labelFolder]
		if dir != "" && samePath(realPath(dir), realPath(home)) {
			continue
		}
		if dir != "" {
			from = ", in " + dir
		}
		return from, true
	}
	return "", false
}

// sees asks Docker what is there.
func (x *Compose) sees(ctx context.Context, cl *Client) (composeSeen, error) {
	s := composeSeen{names: map[string]string{}, ports: map[portUse]portHolder{}, projects: map[string]bool{}}
	if err := cl.Get(ctx, "/containers/json", url.Values{"all": {"1"}}, &s.boxes); err != nil {
		return s, err
	}
	for _, b := range s.boxes {
		project := b.Labels[labelProject]
		if project != "" && b.Labels[labelOneOff] != "True" {
			s.projects[project] = true
		}
		s.names[b.name()] = project
		for _, p := range b.Ports {
			if p.PublicPort > 0 {
				s.ports[portUse{p.PublicPort, p.Type}] = portHolder{b.name(), project}
			}
		}
	}
	return s, nil
}

// labelled is what Docker has of a project beside its containers.
func (x *Compose) labelled(ctx context.Context, cl *Client, project string) (volumes, networks []string, err error) {
	filter, _ := json.Marshal(map[string][]string{"label": {labelProject + "=" + project}})
	q := url.Values{"filters": {string(filter)}}
	var v struct{ Volumes []struct{ Name string } }
	if err := cl.Get(ctx, "/volumes", q, &v); err != nil {
		return nil, nil, err
	}
	var n []struct{ Name string }
	if err := cl.Get(ctx, "/networks", q, &n); err != nil {
		return nil, nil, err
	}
	for _, one := range v.Volumes {
		volumes = append(volumes, one.Name)
	}
	for _, one := range n {
		networks = append(networks, one.Name)
	}
	slices.Sort(volumes)
	slices.Sort(networks)
	return volumes, networks, nil
}
