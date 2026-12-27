package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
)

// Labels of the containers that ferrybox makes.
const (
	RunLabel       = "ferrybox.run"
	TemporaryLabel = "ferrybox.temporary"
)

const (
	maxRuns     = 4  // that go on at once
	keptRuns    = 20 // that ended, so that how can be read
	runLogLines = 20 // of a container that ended at once
	maxOptions  = 200
)

// Tests make these shorter.
var (
	// watchRun is how long a new container must run to count as running.
	watchRun  = 3 * time.Second
	watchStep = 250 * time.Millisecond
	// pullIdle is how long a download may be silent. Docker unpacks large
	// layers without a word.
	pullIdle = 10 * time.Minute
)

// RunRequest is the body of POST /v1/docker/run. A field it does not have is
// an error, so that nothing that was asked for is dropped in silence.
type RunRequest struct {
	Image string `json:"image"`
	Name  string `json:"name"` // "": Docker makes one up
	// Ports with host 0 get a free one. Without open, only this computer
	// reaches them.
	Ports     []Port            `json:"ports"`
	Env       map[string]string `json:"env"`
	Mounts    []RunMount        `json:"mounts"`
	Memory    int64             `json:"memory"`  // bytes; 0: no limit
	CPUs      float64           `json:"cpus"`    // cores; 0: no limit
	Restart   string            `json:"restart"` // no (default), on-failure, on-failure:3, unless-stopped, always
	Temporary bool              `json:"temporary"`
	// Command replaces the image's own.
	Command []string `json:"command"`
	Network string   `json:"network"`
}

// RunMount is a volume or a folder of this computer in the container.
type RunMount struct {
	Volume   string `json:"volume,omitempty"`
	Folder   string `json:"folder,omitempty"` // a whole path
	Target   string `json:"target"`           // where the container sees it
	ReadOnly bool   `json:"read_only,omitempty"`
}

// States of a Run.
const (
	RunPulling   = "pulling"
	RunCreating  = "creating"
	RunStarting  = "starting"
	RunWatching  = "watching"  // started; does it stay?
	RunRunning   = "running"   // the end: it runs
	RunEnded     = "ended"     // the end: it ran and ended at once, see exit
	RunFailed    = "failed"    // the end: it never ran
	RunCancelled = "cancelled" // the end: stopped while downloading
)

// Run is a new container on its way: the body of GET /v1/docker/runs/{id}.
type Run struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Image string `json:"image"`
	Name  string `json:"name"`
	// Container is its ID, while there is one.
	Container string `json:"container"`
	Ports     []Port `json:"ports"`
	// Pull is the download; nil when the image was here.
	Pull    *Pull      `json:"pull"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended"`
	// Cancellable: only while it downloads.
	Cancellable bool `json:"cancellable"`
	// Exit and Log are of a container that ended at once.
	Exit *int      `json:"exit"`
	Log  []LogLine `json:"log"`
	// Error says what went wrong, and Code what a page can do about it.
	Error    string   `json:"error,omitempty"`
	Code     string   `json:"code,omitempty"`
	FreePort int      `json:"free_port,omitempty"` // with port_taken
	Notes    []string `json:"notes"`
}

// Pull is how far a download is, over all layers that Docker has named so
// far: Total can still grow.
type Pull struct {
	Done       int64 `json:"done"`
	Total      int64 `json:"total"`
	LayersDone int   `json:"layers_done"`
	Layers     int   `json:"layers"`
}

// runJob is a Run and what is needed to do it. Its Run is guarded by
// Control.mu, and what is in it is replaced, never changed.
type runJob struct {
	Run
	by        string
	mounts    []RunMount // what it will use (Cleanup asks)
	cancel    context.CancelFunc
	cancelled bool
}

func (j *runJob) over() bool { return j.Ended != nil }

// runPlan is a checked request.
type runPlan struct {
	RunRequest
	here    bool // the image is
	retries int  // of on-failure
	real    []string
}

// imageRef is a registry, a path and a tag or digest. It has nothing in it
// that means something in a URL.
var (
	imageRef  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*(?::[0-9]{1,5})?(?:/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)*(?::[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127})?(?:@sha256:[a-f0-9]{64})?$`)
	newName   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{1,127}$`)
	onFailure = regexp.MustCompile(`^on-failure(?::([0-9]{1,4}))?$`)
)

// shape checks what can be checked without looking at anything.
func (q *runPlan) shape(host string) error {
	where := here(host)
	switch {
	case q.Image == "":
		return ctlBad("Which image? Such as postgres:17.")
	case len(q.Image) > 400 || !imageRef.MatchString(q.Image):
		return ctlBad("That is not the name of an image. It looks like postgres:17 or ghcr.io/someone/app:1.2.")
	case q.Name != "" && !newName.MatchString(q.Name):
		return ctlBad("A container's name has letters, digits, _ . and -, starts with a letter or digit, and is 2 to 128 long.")
	case len(q.Ports) > maxOptions || len(q.Env) > maxOptions || len(q.Mounts) > maxOptions || len(q.Command) > maxOptions:
		return ctlBad("That is more than %d of one kind.", maxOptions)
	case q.Memory < 0:
		return ctlBad("Memory is in bytes; 0 is no limit.")
	}
	q.Ports = slices.Clone(q.Ports)
	seen := map[portUse]bool{}
	for i := range q.Ports {
		p := &q.Ports[i]
		switch p.Protocol {
		case "":
			p.Protocol = "tcp"
		case "tcp", "udp":
		default:
			return ctlBad("A port is tcp or udp.")
		}
		if p.Container < 1 || p.Container > 65535 || p.Host < 0 || p.Host > 65535 {
			return ctlBad("Ports are from 1 to 65535.")
		}
		if use := (portUse{p.Host, p.Protocol}); p.Host != 0 && seen[use] {
			return ctlBad("Port %d of %s is there twice.", p.Host, where)
		} else {
			seen[use] = true
		}
	}
	for name, value := range q.Env {
		if name == "" || strings.ContainsAny(name, "=\x00\n") || strings.ContainsRune(value, 0) {
			return ctlBad("The name of a variable cannot be empty or have = in it.")
		}
	}
	for _, word := range q.Command {
		if strings.ContainsRune(word, 0) {
			return ctlBad("The command has a character that no command can have.")
		}
	}
	targets := map[string]bool{}
	for _, m := range q.Mounts {
		t := path.Clean(m.Target)
		switch {
		case (m.Volume == "") == (m.Folder == ""):
			return ctlBad("Each mount is either a volume or a folder.")
		case !path.IsAbs(m.Target) || t == "/" || strings.ContainsRune(t, 0):
			return ctlBad("Where the container sees a volume or folder is a whole path such as /data, and not /.")
		case targets[t]:
			return ctlBad("Two mounts are at %s.", t)
		case m.Volume != "" && !newName.MatchString(m.Volume):
			return ctlBad("A volume's name has letters, digits, _ . and -. For a folder of %s, give its whole path as folder.", where)
		}
		targets[t] = true
	}
	switch q.Restart {
	case "":
		q.Restart = "no"
	case "no", "unless-stopped", "always":
	default:
		m := onFailure.FindStringSubmatch(q.Restart)
		if m == nil {
			return ctlBad("The restart rule is no, on-failure, on-failure:3, unless-stopped or always.")
		}
		q.Restart = "on-failure"
		q.retries, _ = strconv.Atoi(m[1])
	}
	switch {
	case strings.EqualFold(q.Network, "host"):
		return errHostNetwork
	case q.Network != "" && !nameOrID.MatchString(q.Network):
		return ctlBad("That is not the name of a network.")
	case q.Network == "none" && len(q.Ports) > 0:
		return ctlBad("Without a network, a container has no ports.")
	}
	return nil
}

var errHostNetwork = ctlRefuse(http.StatusForbidden, "refused", "ferrybox does not run a container on the host's own network. Open the ports it needs instead.")

// needsUnlock says whether a session of the dashboard alone is not enough:
// the cookie for localhost is the same for every port, so another program
// here can have it.
func (q *runPlan) needsUnlock() bool {
	return slices.ContainsFunc(q.Mounts, func(m RunMount) bool { return m.Folder != "" }) ||
		slices.ContainsFunc(q.Ports, func(p Port) bool { return p.Open })
}

func errRunLocked(host string) *ctlError {
	return ctlRefuse(http.StatusLocked, "locked", "To use a folder of %s, or to open a port to other computers, type your dashboard password.", here(host))
}

// check looks at everything the run needs, before it starts and once more
// after a download, which can take long. open: a locked page does not ask.
func (c *Control) check(ctx context.Context, cl *Client, q *runPlan, open bool, own string) error {
	q.real = make([]string, len(q.Mounts))
	for i, m := range q.Mounts {
		var err error
		if m.Folder != "" {
			q.real[i], err = c.folderOf(cl, m.Folder)
		} else {
			err = c.volume(ctx, cl, m.Volume, open)
		}
		if err != nil {
			return err
		}
	}
	if q.Name != "" {
		b, err := ctlInspect(ctx, cl, q.Name)
		if err == nil && b.name() == q.Name {
			return errNameTaken(q.Name)
		}
		if err != nil && !IsNotFound(err) {
			return err
		}
	}
	if err := c.network(ctx, cl, q.Network); err != nil {
		return err
	}
	return c.choosePorts(ctx, cl, q, own)
}

func errNameTaken(name string) *ctlError {
	return ctlRefuse(http.StatusConflict, "name_taken", "There is a container %s already. Choose another name, or remove that one.", name)
}

// volume checks one that exists: a volume can be a folder of this computer in
// disguise. One that does not exist is made by Docker.
func (c *Control) volume(ctx context.Context, cl *Client, name string, open bool) error {
	var v struct{ Options map[string]string }
	err := cl.Get(ctx, "/volumes/"+url.PathEscape(name), nil, &v)
	if IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	dev := v.Options["device"]
	if !path.IsAbs(dev) || strings.HasPrefix(dev, "/dev/") && !strings.Contains(v.Options["o"], "bind") {
		return nil
	}
	if !open {
		return errRunLocked(c.Host)
	}
	_, err = c.folderOf(cl, dev)
	return err
}

func (c *Control) network(ctx context.Context, cl *Client, name string) error {
	if name == "" || name == "default" {
		return nil
	}
	var n struct{ Name, Driver string }
	err := cl.Get(ctx, "/networks/"+url.PathEscape(name), nil, &n)
	switch {
	case IsNotFound(err):
		return ctlRefuse(http.StatusBadRequest, "no_network", "There is no network %s.", name)
	case err != nil:
		return err
	case n.Driver == "host" || n.Name == "host": // by its ID
		return errHostNetwork
	}
	return nil
}

// choosePorts sees that each port of this computer is free, and finds one
// where none was asked for. own is the run it is for.
func (c *Control) choosePorts(ctx context.Context, cl *Client, q *runPlan, own string) error {
	if len(q.Ports) == 0 {
		return nil
	}
	used, err := publishedPorts(ctx, cl)
	if err != nil {
		return err
	}
	c.mu.Lock()
	for _, j := range c.runs {
		if !j.over() && j.ID != own {
			for _, p := range j.Ports {
				used[portUse{p.Host, p.Protocol}] = "a container that is being started"
			}
		}
	}
	c.mu.Unlock()
	for _, p := range q.Ports {
		if use := (portUse{p.Host, p.Protocol}); p.Host != 0 && used[use] == "" {
			if c.Host == "" && portBusy(ctx, use) {
				used[use] = "another program"
			}
		}
	}
	taken := func(p portUse) bool {
		return used[p] != "" || slices.ContainsFunc(q.Ports, func(o Port) bool { return o.Host == p.port && o.Protocol == p.proto })
	}
	for i, p := range q.Ports {
		if by := used[portUse{p.Host, p.Protocol}]; p.Host != 0 && by != "" {
			free := c.freePort(ctx, p.Host+1, p.Protocol, taken)
			e := ctlRefuse(http.StatusConflict, "port_taken", "Port %d of %s is used by %s.", p.Host, here(c.Host), by)
			if e.Port, e.FreePort = p.Host, free; free != 0 {
				e.Refusal.Error += fmt.Sprintf(" %d is free.", free)
			}
			return e
		}
		if p.Host == 0 {
			if q.Ports[i].Host = c.freePort(ctx, p.Container, p.Protocol, taken); q.Ports[i].Host == 0 {
				return ctlRefuse(http.StatusConflict, "port_taken", "ferrybox found no free port near %d. Choose one.", p.Container)
			}
		}
	}
	return nil
}

// run checks a request and starts it. open is whether folders and open ports
// are allowed.
func (c *Control) run(ctx context.Context, req RunRequest, open bool, by string) (Run, error) {
	q := &runPlan{RunRequest: req}
	if err := q.shape(c.Host); err != nil {
		return Run{}, err
	}
	// Before anything is looked up: what is on this computer is not for a
	// locked page either.
	if !open && q.needsUnlock() {
		return Run{}, errRunLocked(c.Host)
	}
	cl, err := c.client()
	if err != nil {
		return Run{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	if q.Memory > 0 || q.CPUs != 0 {
		r, err := roomOf(ctx, cl)
		if err == nil {
			err = r.fits(q.Memory, q.CPUs)
		}
		if err != nil {
			return Run{}, err
		}
	}
	if err := c.check(ctx, cl, q, open, ""); err != nil {
		return Run{}, err
	}
	if q.here, err = imageHere(ctx, cl, q.Image); err != nil {
		return Run{}, err
	}

	id := make([]byte, 8)
	rand.Read(id)
	j := &runJob{by: by, mounts: q.Mounts, Run: Run{ID: hex.EncodeToString(id), State: RunCreating, Image: q.Image, Name: q.Name,
		Ports: slices.Clone(q.Ports), Started: c.Now().UTC(), Log: []LogLine{}, Notes: []string{}}}
	if j.Ports == nil {
		j.Ports = []Port{}
	}
	if !q.here {
		j.State, j.Cancellable, j.Pull = RunPulling, true, &Pull{}
	}
	pull, cancelPull := context.WithCancel(c.ctx)
	j.cancel = cancelPull
	c.mu.Lock()
	defer c.mu.Unlock()
	going := 0
	for _, o := range c.runs {
		if !o.over() {
			going++
		}
	}
	if c.stopped || going >= maxRuns {
		cancelPull()
		if c.stopped {
			return Run{}, ctlRefuse(http.StatusServiceUnavailable, "stopping", "ferrybox is stopping.")
		}
		return Run{}, ctlRefuse(http.StatusTooManyRequests, "too_many", "%d containers are being started already. Wait for one of them.", maxRuns)
	}
	leave, err := c.turns.join("a container is being made from " + j.Image)
	if err != nil {
		cancelPull()
		return Run{}, err
	}
	c.runs = append(c.runs, j)
	c.forget()
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer leave()
		defer cancelPull()
		c.work(pull, cl, j, q)
	}()
	return j.Run, nil
}

// forget drops the oldest runs that ended. Callers hold mu.
func (c *Control) forget() {
	ended := 0
	for _, j := range c.runs {
		if j.over() {
			ended++
		}
	}
	c.runs = slices.DeleteFunc(c.runs, func(j *runJob) bool {
		if ended > keptRuns && j.over() {
			ended--
			return true
		}
		return false
	})
}

// set changes a run.
func (c *Control) set(j *runJob, change func(*Run)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change(&j.Run)
}

// work does a run. pull ends when the run is cancelled or ferrybox stops:
// past the download the run goes on, as a container that is half made is
// worse than a few seconds more.
func (c *Control) work(pull context.Context, cl *Client, j *runJob, q *runPlan) {
	base := context.WithoutCancel(pull)
	fail := func(err error) { c.finish(j, RunFailed, c.explain(err)) }
	if !q.here {
		err := c.pull(pull, cl, j)
		c.mu.Lock()
		cancelled := j.cancelled
		if err == nil && !cancelled {
			j.State, j.Cancellable = RunCreating, false
		}
		c.mu.Unlock()
		switch {
		case cancelled:
			c.finish(j, RunCancelled, nil)
			return
		case c.ctx.Err() != nil:
			fail(ctlRefuse(http.StatusServiceUnavailable, "stopping", "ferrybox was stopped before this ran."))
			return
		case err != nil:
			fail(err)
			return
		}
		ctx, cancel := context.WithTimeout(base, askFor)
		err = c.check(ctx, cl, q, true, j.ID) // it was open when it was asked for
		cancel()
		if err != nil {
			fail(err)
			return
		}
	}

	ctx, cancel := context.WithTimeout(base, 2*askFor)
	defer cancel()
	id, notes, err := c.create(ctx, cl, q)
	if err != nil {
		fail(c.explainRun(err, q))
		return
	}
	c.set(j, func(r *Run) { r.State, r.Container, r.Notes = RunStarting, id, notes })
	c.Engine.Refresh()

	ctx, cancel = context.WithTimeout(base, 4*askFor)
	defer cancel()
	if b, err := ctlInspect(ctx, cl, id); err == nil {
		c.set(j, func(r *Run) { r.Name = b.name() })
	}
	if err := cl.Do(ctx, http.MethodPost, "/containers/"+id+"/start", nil, nil, nil); err != nil {
		if c.dropUnstarted(base, cl, id) {
			c.set(j, func(r *Run) { r.Container = "" })
		}
		fail(c.explainRun(err, q))
		return
	}
	c.set(j, func(r *Run) { r.State = RunWatching })
	c.watch(base, cl, j, id)
}

// create makes the container.
func (c *Control) create(ctx context.Context, cl *Client, q *runPlan) (id string, notes []string, err error) {
	type mount struct {
		Type, Source, Target string
		ReadOnly             bool
	}
	type binding struct{ HostIp, HostPort string }
	type policy struct {
		Name              string
		MaximumRetryCount int
	}
	var body struct {
		Image        string
		Cmd          []string `json:",omitempty"`
		Env          []string
		Labels       map[string]string
		ExposedPorts map[string]struct{}
		HostConfig   struct {
			PortBindings  map[string][]binding
			Mounts        []mount
			Memory        int64
			NanoCpus      int64
			RestartPolicy policy
			NetworkMode   string `json:",omitempty"`
		}
	}
	body.Image, body.Cmd = q.Image, q.Command
	body.Labels = map[string]string{RunLabel: "1"}
	if q.Temporary {
		body.Labels[TemporaryLabel] = "1"
	}
	for _, name := range slices.Sorted(maps.Keys(q.Env)) {
		body.Env = append(body.Env, name+"="+q.Env[name])
	}
	h := &body.HostConfig
	body.ExposedPorts, h.PortBindings = map[string]struct{}{}, map[string][]binding{}
	for _, p := range q.Ports {
		ip, in := "127.0.0.1", fmt.Sprintf("%d/%s", p.Container, p.Protocol)
		if p.Open {
			ip = "0.0.0.0"
		}
		body.ExposedPorts[in] = struct{}{}
		h.PortBindings[in] = append(h.PortBindings[in], binding{ip, strconv.Itoa(p.Host)})
	}
	for i, m := range q.Mounts {
		// A mount of type bind is an error when Docker does not find the
		// folder. The older Binds would make an empty one.
		one := mount{Type: "volume", Source: m.Volume, Target: path.Clean(m.Target), ReadOnly: m.ReadOnly}
		if m.Folder != "" {
			one.Type, one.Source = "bind", q.real[i]
		}
		h.Mounts = append(h.Mounts, one)
	}
	// Docker adds as much swap as memory by itself.
	h.Memory, h.NanoCpus = q.Memory, int64(q.CPUs*1e9)
	h.RestartPolicy = policy{q.Restart, q.retries}
	if q.Network != "default" {
		h.NetworkMode = q.Network
	}
	var v url.Values
	if q.Name != "" {
		v = url.Values{"name": {q.Name}}
	}
	var made struct {
		ID       string `json:"Id"`
		Warnings []string
	}
	notes = []string{}
	if err := cl.Do(ctx, http.MethodPost, "/containers/create", v, body, &made); err != nil {
		return "", nil, err
	}
	if !nameOrID.MatchString(made.ID) {
		return "", nil, errors.New("it did not say which container it made")
	}
	for _, w := range made.Warnings {
		notes = append(notes, "Docker says: "+c.words(w))
	}
	return made.ID, notes, nil
}

// explainRun has better words for what often goes wrong.
func (c *Control) explainRun(err error, q *runPlan) error {
	var said *APIError
	if !errors.As(err, &said) {
		return err
	}
	switch text := strings.ToLower(said.Message); {
	case said.Status == http.StatusConflict && strings.Contains(text, "name"):
		return errNameTaken(q.Name)
	case strings.Contains(text, "bind source path does not exist") && c.Host != "":
		return ctlRefuse(http.StatusBadRequest, "no_folder", "There is no such folder on %s. Make it there first.", c.Host)
	case strings.Contains(text, "bind source path does not exist"):
		return ctlRefuse(http.StatusBadRequest, "folder_unseen", "Docker does not see this folder. It runs in a virtual machine that sees only the folders shared with it, usually those in your home folder.")
	case strings.Contains(text, "exec:") && (strings.Contains(text, "no such file") || strings.Contains(text, "not found")) && len(q.Command) > 0:
		return ctlRefuse(http.StatusBadRequest, "no_command", "This image has no program %s.", q.Command[0])
	case strings.Contains(text, "port is already allocated"), strings.Contains(text, "address already in use"), strings.Contains(text, "ports are not available"):
		return ctlRefuse(http.StatusConflict, "port_taken", "One of the ports was taken meanwhile. Choose another one.")
	}
	return err
}

// dropUnstarted removes a container that never ran, with the nameless volumes
// that were made for it. One that ran stays: what it wrote may be wanted.
func (c *Control) dropUnstarted(ctx context.Context, cl *Client, id string) bool {
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	b, err := ctlInspect(ctx, cl, id)
	if err == nil {
		if b.started() || b.state() != StateStopped {
			return false
		}
		err = cl.Do(ctx, http.MethodDelete, "/containers/"+id, url.Values{"v": {"1"}, "force": {"0"}}, nil, nil)
	}
	if err != nil && !IsNotFound(err) {
		c.log.Warn("docker: a container that did not start is left behind", "container", id, "err", c.explain(err).Refusal.Error)
		return false
	}
	return true
}

// watch looks whether a new container stays up.
func (c *Control) watch(base context.Context, cl *Client, j *runJob, id string) {
	ctx, cancel := context.WithTimeout(base, watchRun+askFor)
	defer cancel()
	for end := time.Now().Add(watchRun); ; {
		b, err := ctlInspect(ctx, cl, id)
		if IsNotFound(err) {
			c.finish(j, RunEnded, ctlRefuse(http.StatusGone, "gone", "It was started, and somebody removed it at once."))
			return
		}
		if err != nil {
			c.finish(j, RunRunning, nil, "It was started, but Docker does not say how it does: "+c.explain(err).Refusal.Error)
			return
		}
		if b.state() == StateStopped || b.state() == StateRestarting || b.RestartCount > 0 {
			c.endedAtOnce(ctx, cl, j, b)
			return
		}
		if time.Now().After(end) || c.ctx.Err() != nil {
			c.finish(j, RunRunning, nil)
			return
		}
		select {
		case <-time.After(watchStep):
		case <-c.ctx.Done():
		}
	}
}

// endedAtOnce is about a container that did not stay up. A command that is
// done is no error.
func (c *Control) endedAtOnce(ctx context.Context, cl *Client, j *runJob, b *ctlBox) {
	if logs, err := c.lastLines(ctx, cl, b, logsQuery{tail: runLogLines}); err == nil {
		c.set(j, func(r *Run) { r.Log = logs.Lines })
	}
	again := b.state() != StateStopped
	if exit := b.State.ExitCode; !again || b.state() == StateRestarting {
		c.set(j, func(r *Run) { r.Exit = &exit })
		if exit != 0 {
			text := fmt.Sprintf("It ended at once, with exit code %d.", exit)
			if again {
				text += " Docker starts it again and again."
			}
			c.finish(j, RunEnded, ctlRefuse(http.StatusOK, "ended", "%s", text))
			return
		}
	}
	if again {
		c.finish(j, RunEnded, ctlRefuse(http.StatusOK, "ended", "It ended at once, and Docker started it again."))
		return
	}
	c.finish(j, RunEnded, nil)
}

// finish ends a run. why is what went wrong.
func (c *Control) finish(j *runJob, state string, why *ctlError, notes ...string) {
	now := c.Now().UTC()
	c.mu.Lock()
	j.State, j.Ended, j.Cancellable = state, &now, false
	j.Notes = append(slices.Clone(j.Notes), notes...)
	if why != nil {
		j.Error, j.Code, j.FreePort = why.Refusal.Error, why.Code, why.FreePort
	}
	r := j.Run
	c.mu.Unlock()
	c.Engine.Refresh()

	name, detail := r.Name, r.Image
	if name == "" {
		name, detail = r.Image, ""
	}
	var err error
	if why != nil {
		err = why
	}
	switch state {
	case RunRunning:
		c.record(name, "Ran a new container", j.by, detail, nil)
	case RunEnded:
		c.record(name, "Ran a new container, which ended at once,", j.by, detail, err)
	case RunFailed:
		c.record(name, "Could not run a new container", j.by, detail, err)
	case RunCancelled:
		c.record(name, "Cancelled a new container", j.by, detail, nil)
	}
}

// getRun is the run with id.
func (c *Control) getRun(id string) (Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.runs {
		if j.ID == id {
			return j.Run, nil
		}
	}
	return Run{}, errNoRun
}

var (
	errNoRun  = ctlRefuse(http.StatusNotFound, "not_found", "ferrybox does not know this run. It forgets them when it starts again.")
	errTooFar = ctlRefuse(http.StatusConflict, "too_late", "This can only be cancelled while the image downloads.")
)

// cancelRun stops a run that still downloads.
func (c *Control) cancelRun(id string) (Run, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, j := range c.runs {
		if j.ID != id {
			continue
		}
		if !j.Cancellable {
			return Run{}, errTooFar
		}
		j.cancelled, j.Cancellable = true, false
		j.cancel()
		return j.Run, nil
	}
	return Run{}, errNoRun
}

// imageHere says whether Docker has the image.
func imageHere(ctx context.Context, cl *Client, image string) (bool, error) {
	err := cl.Get(ctx, "/images/"+image+"/json", nil, nil) // imageRef has nothing to escape
	if IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// splitImage takes the tag or digest off: without one, Docker would download
// every tag there is.
func splitImage(image string) (name, tag string) {
	name, digest, ok := strings.Cut(image, "@")
	if i := strings.LastIndexByte(name, ':'); i > strings.LastIndexByte(name, '/') {
		name, tag = name[:i], name[i+1:]
	}
	switch {
	case ok:
		return name, digest
	case tag == "":
		return name, "latest"
	}
	return name, tag
}

// pull downloads the run's image, without any sign-in.
func (c *Control) pull(ctx context.Context, cl *Client, j *runJob) error {
	name, tag := splitImage(j.Image)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silent := time.AfterFunc(pullIdle, cancel)
	defer silent.Stop()
	err := c.pullLayers(ctx, cl, j, url.Values{"fromImage": {name}, "tag": {tag}}, func() { silent.Reset(pullIdle) })
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return ctlRefuse(http.StatusGatewayTimeout, "timeout", "The download stood still, so it was given up.")
		}
		return c.explainPull(err, j.Image)
	}
	ctx, cancel = context.WithTimeout(ctx, askFor)
	defer cancel()
	here, err := imageHere(ctx, cl, j.Image)
	if err == nil && !here {
		err = ctlRefuse(http.StatusBadGateway, "docker", "Docker ended the download, but the image is not there.")
	}
	return err
}

func (c *Control) pullLayers(ctx context.Context, cl *Client, j *runJob, q url.Values, heard func()) error {
	body, err := cl.Stream(ctx, http.MethodPost, "/images/create", q, nil)
	if err != nil {
		return err
	}
	defer body.Close()
	type layer struct {
		done, total int64
		ready       bool
	}
	layers := map[string]*layer{}
	dec := json.NewDecoder(body)
	for {
		var m struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Detail struct {
				Current int64 `json:"current"`
				Total   int64 `json:"total"`
			} `json:"progressDetail"`
			Error string `json:"error"`
			Fault *struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&m); err == io.EOF {
			return nil
		} else if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("the download broke off: %w", plain(err))
		}
		heard()
		// Docker answered 200 long ago: what goes wrong is in here.
		if m.Fault != nil && m.Fault.Message != "" {
			m.Error = m.Fault.Message
		}
		if m.Error != "" {
			return &APIError{Status: http.StatusInternalServerError, Message: m.Error}
		}
		if m.ID == "" || strings.HasPrefix(m.Status, "Pulling from") {
			continue
		}
		l := layers[m.ID]
		if l == nil {
			l = &layer{}
			layers[m.ID] = l
		}
		switch m.Status {
		case "Downloading":
			l.done, l.total = max(l.done, m.Detail.Current), max(l.total, m.Detail.Total)
		case "Download complete", "Pull complete", "Already exists":
			l.done, l.ready = l.total, true
		}
		p := &Pull{Layers: len(layers)}
		for _, l := range layers {
			p.Done, p.Total = p.Done+min(l.done, max(l.total, l.done)), p.Total+max(l.total, l.done)
			if l.ready {
				p.LayersDone++
			}
		}
		c.set(j, func(r *Run) { r.Pull = p })
	}
}

// explainPull has plain words for what registries say.
func (c *Control) explainPull(err error, image string) error {
	var said *APIError
	if !errors.As(err, &said) {
		return err
	}
	has := func(words ...string) bool {
		text := strings.ToLower(said.Message)
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) })
	}
	switch {
	case has("toomanyrequests", "rate limit"):
		return ctlRefuse(http.StatusTooManyRequests, "image_rate", "The registry does not give out more images for now. Try again later.")
	case has("denied", "unauthorized", "authentication required", "authorization failed", "docker login", "no basic auth"):
		return ctlRefuse(http.StatusForbidden, "image_login", "Docker did not get %s: it does not exist, or its registry wants a sign-in, and ferrybox has none. Download it with docker pull in a terminal, then try again.", image)
	case has("no matching manifest", "no match for platform"):
		return ctlRefuse(http.StatusBadRequest, "image_arch", "There is no %s for the kind of processor that %s has.", image, here(c.Host))
	case has("manifest unknown", "not found", "does not exist"):
		return ctlRefuse(http.StatusNotFound, "image_unknown", "There is no image %s.", image)
	case has("no such host", "i/o timeout", "connection refused", "network is unreachable", "tls handshake timeout"):
		return ctlRefuse(http.StatusBadGateway, "image_offline", "Docker does not reach the registry: %s", c.words(said.Message))
	}
	return err
}

const runActivity = activity.KindDockerRun + ":"

// Activity implements activity.Source: the runs. Those that go on also hold
// an update back (selfupdate.ActivityBusy).
func (c *Control) Activity() []activity.Item {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []activity.Item{}
	for _, j := range c.runs {
		it := activity.Item{ID: runActivity + j.ID, Kind: activity.KindDockerRun, Ref: j.ID, Title: "Run " + j.Image,
			State: activity.Running, Started: j.Started, Updated: j.Started, Link: "/docker/containers", Actions: []string{}}
		if j.Container != "" && j.Name != "" {
			it.Link = containerLink(j.Name)
		}
		if j.Cancellable {
			it.Actions = append(it.Actions, activity.Cancel)
		}
		if j.Ended != nil {
			it.Updated = *j.Ended
		}
		switch j.State {
		case RunPulling:
			it.Detail = "Downloading"
			if p := j.Pull; p.Total > 0 {
				it.Detail = fmt.Sprintf("Downloading, %s of %s", bytesText(p.Done), bytesText(p.Total))
			}
		case RunCreating, RunStarting:
			it.Detail = "Starting it"
		case RunWatching:
			it.Detail = "Seeing whether it stays up"
		case RunRunning:
			it.State, it.Detail = activity.Done, j.Name+" runs"
		case RunCancelled:
			it.State = activity.Stopped
		case RunEnded:
			it.State, it.Detail = activity.Done, "It ran and ended"
			if j.Error != "" {
				it.State, it.Detail = activity.Failed, j.Error
			}
		case RunFailed:
			it.State, it.Detail = activity.Failed, j.Error
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source.
func (c *Control) Act(_ context.Context, id, action string) error {
	run, ok := strings.CutPrefix(id, runActivity)
	if !ok {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	if action != activity.Cancel {
		return fmt.Errorf("%w: %s", activity.ErrAction, action)
	}
	switch _, err := c.cancelRun(run); err {
	case nil:
		return nil
	case error(errNoRun):
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	default:
		return fmt.Errorf("%w: %v", activity.ErrAction, err)
	}
}
