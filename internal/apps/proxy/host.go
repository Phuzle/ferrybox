package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// "Use this host for apps" is a plan, a yes and a job, as server setup is:
// ferrybox looks at the host (changing nothing), shows what it will do, and
// does exactly that after the yes. It is refused while something that is not
// ferrybox's holds port 80 or 443, or another ferrybox owns the host.
// Switching off is refused while an app runs there.

// DefaultImage is Caddy's image on every host.
const DefaultImage = "caddy:2.10-alpine"

// DockerSetup installs Docker on a host with server setup, which shows the
// run on the host's page with its own log. See ServerSetupDocker.
type DockerSetup interface {
	InstallDocker(ctx context.Context, host string, say func(string)) error
}

// Hosts switches hosts on and off for apps.
type Hosts struct {
	Run    Runner
	Owner  func(ctx context.Context) (apps.Owner, error)
	Docker DockerSetup
	Tokens *confirm.Tokens
	// Image is Caddy's image; "" is DefaultImage.
	Image string
	// Options are the Caddyfile's (CheckToken is filled in).
	Options Options
	// Apps counts the environments that run on host (part 4's table).
	Apps func(ctx context.Context, host string) (int, error)
	// Done is told when a job ends, so the store keeps apps_hosts.
	Done func(ctx context.Context, j Job)
	// Changed is told when a job moves (change "apps.hosts").
	Changed func()
	Now     func() time.Time

	mu   sync.Mutex
	jobs map[string]*Job
}

// HostLook is what a host showed, read-only.
type HostLook struct {
	// Owner is the owner file's content; nil: there is none.
	Owner *apps.Owner `json:"owner,omitempty"`
	Ours  bool        `json:"ours"` // the owner file is this ferrybox's
	// Docker is Docker's version; "" when it is not there.
	Docker string `json:"docker,omitempty"`
	// Caddy is the state of the container apps.CaddyName ("" none);
	// CaddyOurs it carries ferrybox's label; CaddyImage its image.
	Caddy      string `json:"caddy,omitempty"`
	CaddyOurs  bool   `json:"caddy_ours"`
	CaddyImage string `json:"caddy_image,omitempty"`
	// Holders are what holds port 80 or 443 and is not ferrybox's Caddy.
	Holders  []string      `json:"holders,omitempty"`
	Platform apps.Platform `json:"platform,omitempty"`
	Systemd  bool          `json:"systemd"`
	Tools    bool          `json:"tools"` // flock and tar are there
	// DockerStopped: docker is installed but its daemon does not answer.
	DockerStopped bool `json:"docker_stopped,omitempty"`
	// NoPorts: the host has no ss, so what holds 80 and 443 is not known.
	NoPorts bool `json:"ports_unknown,omitempty"`
	// Folders: Caddy's folders and lock, and the helper's, are all there.
	Folders bool `json:"folders"`
	// Networks are ferrybox's environment networks; Missing those Caddy
	// is not on.
	Networks []string `json:"networks,omitempty"`
	Missing  []string `json:"missing,omitempty"`
	// Counted: the apps on the host could be counted (Docker answered);
	// Present are their site files, folders and containers.
	Counted bool     `json:"counted"`
	Present []string `json:"present,omitempty"`
}

// Steps of the job.
const (
	StepOwner  = "owner"
	StepDocker = "docker"
	StepCaddy  = "caddy"
	StepHelper = "helper"
	StepStop   = "stop"   // switching off: Caddy's container goes
	StepForget = "forget" // switching off: the owner file goes
)

// HostPlan is what switching a host on or off will do.
type HostPlan struct {
	Host   string     `json:"host"`
	Action string     `json:"action"` // on, off
	Look   HostLook   `json:"look"`
	Steps  []PlanStep `json:"steps"`
	// Refused says why it cannot be done; Confirm is then empty.
	Refused  string     `json:"refused,omitempty"`
	Notes    []string   `json:"notes,omitempty"`
	Confirm  string     `json:"confirm,omitempty"`
	Expires  *time.Time `json:"expires,omitempty"`
	hash     string
	owner    apps.Owner
	caddyfil []byte
}

// PlanStep is one step: what it does, and whether it is done already.
type PlanStep struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// Job states.
const (
	JobRunning = "running"
	JobDone    = "done"
	JobFailed  = "failed"
)

// Job is switching a host on or off.
type Job struct {
	Host     string        `json:"host"`
	Action   string        `json:"action"`
	State    string        `json:"state"`
	Steps    []JobStep     `json:"steps"`
	Error    string        `json:"error,omitempty"`
	Started  time.Time     `json:"started"`
	Ended    *time.Time    `json:"ended,omitempty"`
	Platform apps.Platform `json:"platform,omitempty"`
	Proxy    string        `json:"proxy,omitempty"` // Caddy's version when on
}

// JobStep is a step of a job.
type JobStep struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	State  string `json:"state"` // waiting, running, done, skipped, failed
	Detail string `json:"detail,omitempty"`
}

// Errors of Hosts.
var (
	ErrRunning = errors.New("a job on this host is running already")
	ErrBadHost = errors.New("bad host name")
)

func (h *Hosts) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Hosts) image() string {
	if h.Image != "" {
		return h.Image
	}
	return DefaultImage
}

var (
	hostPattern  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:-]{0,127}$`)
	ownerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{7,63}$`)
	imagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}(:[A-Za-z0-9._-]{1,64})?(@sha256:[a-f0-9]{64})?$`)
)

// Look reads what Use this host needs to know. It changes nothing.
func (h *Hosts) Look(ctx context.Context, host string) (HostLook, error) {
	if !hostPattern.MatchString(host) {
		return HostLook{}, ErrBadHost
	}
	out, status, err := h.Run.Run(ctx, host, lookScript, nil)
	if err != nil {
		return HostLook{}, fmt.Errorf("ferrybox could not look at %s: %w", host, err)
	}
	if status != 0 {
		return HostLook{}, fmt.Errorf("ferrybox could not look at %s (status %d)", host, status)
	}
	o, err := h.Owner(ctx)
	if err != nil {
		return HostLook{}, err
	}
	return parseLook(out, o), nil
}

// lookScript reads, as root, the owner file, Docker, ferrybox's Caddy and
// its networks, what listens on 80 and 443, the processor, systemd, the
// tools and folders the helper needs, and what of apps is on the host. One
// "key value" line each.
const lookScript = `[ -f ` + apps.OwnerFile + ` ] && printf 'owner %s\n' "$(head -c 4096 ` + apps.OwnerFile + ` | base64 | tr -d '\n')"
printf 'arch %s\n' "$(uname -m)"
[ -d /run/systemd/system ] && echo 'systemd yes'
command -v flock >/dev/null 2>&1 && command -v tar >/dev/null 2>&1 && echo 'tools yes'
[ -d ` + apps.CaddySites + ` ] && [ -d ` + apps.CaddyDir + `/data ] && [ -d ` + apps.CaddyDir + `/run ] && [ -f ` + apps.CaddyDir + `/.lock ] && [ -d ` + apps.ServerRoot + `/bin ] && [ -f ` + apps.HostLock + ` ] && echo 'folders yes'
for f in ` + apps.CaddySites + `/*.caddy; do [ -f "$f" ] && printf 'present site %s\n' "${f##*/}"; done
for f in ` + apps.AppsDir + `/*/; do [ -d "$f" ] && f=${f%/} && printf 'present folder %s\n' "${f##*/}"; done
counted=
if command -v docker >/dev/null 2>&1; then
	if v=$(docker version -f '{{.Server.Version}}' 2>/dev/null); then
		printf 'docker %s\n' "$v"
		docker inspect -f 'caddy {{.State.Status}} {{index .Config.Labels "` + apps.LabelProxy + `"}}|{{.Config.Image}}' ` + apps.CaddyName + ` 2>/dev/null
		docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}caddynet {{$k}}{{println}}{{end}}' ` + apps.CaddyName + ` 2>/dev/null
		docker network ls --filter label=` + apps.LabelApp + ` --format 'net {{.Name}}' 2>/dev/null
		for p in 80 443; do
			docker ps --filter "publish=$p" --format "published $p {{.Names}}" 2>/dev/null
		done
		docker ps -a --filter label=` + apps.LabelApp + ` --format 'present container {{.Names}}' 2>/dev/null && counted=yes
	else
		echo 'docker-stopped yes'
	fi
else
	counted=yes
fi
[ -n "$counted" ] && echo 'counted yes'
if command -v ss >/dev/null 2>&1; then
	ss -Hltnp 2>/dev/null | awk '{print "listen tcp", $4, $6}'
	ss -Hlunp 2>/dev/null | awk '{print "listen udp", $4, $6}'
else
	echo 'no-ss yes'
fi
exit 0
`

var procPattern = regexp.MustCompile(`users:\(\("([^"]{1,64})"`)

func parseLook(out string, me apps.Owner) HostLook {
	var l HostLook
	published := map[string]bool{} // names of containers that publish 80 or 443
	var caddyNets []string
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch k {
		case "owner":
			b, err := base64.StdEncoding.DecodeString(v)
			var o apps.Owner
			if err == nil && json.Unmarshal(b, &o) == nil && o.ID != "" {
				o.ID, o.Name = clean(o.ID, 64), clean(o.Name, 80)
				l.Owner = &o
				l.Ours = o.ID == me.ID
			} else {
				l.Owner = &apps.Owner{ID: "?", Name: "an unreadable owner file"}
			}
		case "arch":
			switch v {
			case "x86_64", "amd64":
				l.Platform = apps.AMD64
			case "aarch64", "arm64":
				l.Platform = apps.ARM64
			}
		case "systemd":
			l.Systemd = true
		case "docker-stopped":
			l.DockerStopped = true
		case "no-ss":
			l.NoPorts = true
		case "folders":
			l.Folders = true
		case "counted":
			l.Counted = true
		case "present":
			kind, name, _ := strings.Cut(v, " ")
			if len(l.Present) < 50 {
				l.Present = append(l.Present, clean(kind+" "+name, 120))
			}
		case "caddynet":
			caddyNets = append(caddyNets, v)
		case "net":
			if networkPattern.MatchString(v) && !slices.Contains(l.Networks, v) {
				l.Networks = append(l.Networks, v)
			}
		case "tools":
			l.Tools = true
		case "docker":
			l.Docker = clean(v, 40)
		case "caddy":
			state, rest, _ := strings.Cut(v, " ")
			label, image, _ := strings.Cut(rest, "|")
			l.Caddy, l.CaddyOurs, l.CaddyImage = clean(state, 20), label == "caddy", clean(image, 200)
		case "published":
			_, name, _ := strings.Cut(v, " ")
			published[name] = true
		case "listen":
			f := strings.Fields(v)
			if len(f) < 2 {
				continue
			}
			port := f[1][strings.LastIndex(f[1], ":")+1:]
			if port != "80" && port != "443" {
				continue
			}
			proc := "a program"
			if len(f) > 2 {
				if m := procPattern.FindStringSubmatch(f[2]); m != nil {
					proc = clean(m[1], 64)
				}
			}
			if proc == "docker-proxy" {
				continue // a container's port: judged by "published"
			}
			holder := fmt.Sprintf("%s listens on port %s (%s)", proc, port, f[0])
			if !slices.Contains(l.Holders, holder) {
				l.Holders = append(l.Holders, holder)
			}
		}
	}
	slices.Sort(l.Networks)
	if l.Caddy != "" {
		for _, n := range l.Networks {
			if !slices.Contains(caddyNets, n) {
				l.Missing = append(l.Missing, n)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(published)) {
		if name == apps.CaddyName && l.CaddyOurs {
			continue
		}
		l.Holders = append(l.Holders, fmt.Sprintf("the container %s publishes port 80 or 443", clean(name, 64)))
	}
	return l
}

// Plan is what switching host on will do, with a token for exactly that.
func (h *Hosts) Plan(ctx context.Context, host string) (HostPlan, error) {
	p, err := h.planOn(ctx, host)
	if err != nil {
		return HostPlan{}, err
	}
	h.issue(&p)
	return p, nil
}

func (h *Hosts) planOn(ctx context.Context, host string) (HostPlan, error) {
	o, err := h.Owner(ctx)
	if err != nil {
		return HostPlan{}, err
	}
	if !ownerPattern.MatchString(o.ID) {
		return HostPlan{}, fmt.Errorf("proxy: bad owner id")
	}
	if !imagePattern.MatchString(h.image()) {
		return HostPlan{}, fmt.Errorf("proxy: bad image %q", h.image())
	}
	l, err := h.Look(ctx, host)
	if err != nil {
		return HostPlan{}, err
	}
	opts := h.Options
	opts.CheckToken = CheckToken(o)
	cf, err := Caddyfile(opts)
	if err != nil {
		return HostPlan{}, err
	}
	p := HostPlan{Host: host, Action: "on", Look: l, owner: o, caddyfil: cf}
	p.Steps = []PlanStep{
		{ID: StepOwner, Text: "Write " + apps.OwnerFile + ": this host is managed by " + o.Name, Done: l.Ours},
		{ID: StepDocker, Text: "Install Docker with server setup", Done: l.Docker != ""},
		{ID: StepCaddy, Text: "Start Caddy (" + h.image() + ") in the container " + apps.CaddyName + " on ports 80 and 443", Done: l.Caddy == "running" && l.CaddyOurs && l.CaddyImage == h.image() && len(l.Missing) == 0},
		{ID: StepHelper, Text: "Make the folders for apps and the helper in " + apps.ServerRoot, Done: l.Folders},
	}
	switch {
	case l.Owner != nil && !l.Ours:
		p.Refused = fmt.Sprintf("this host is managed by another ferrybox (%s). Switch it off there first", l.Owner.Name)
	case l.Caddy != "" && !l.CaddyOurs:
		p.Refused = "a container named " + apps.CaddyName + " is there and is not ferrybox's. Rename or remove it"
	case len(l.Holders) > 0:
		p.Refused = "ports 80 and 443 must be free for Caddy: " + strings.Join(l.Holders, "; ") + ". Stop it, or use another host"
	case !l.Systemd:
		p.Refused = "this host has no systemd; the apps helper needs it"
	case !l.Tools:
		p.Refused = "this host lacks flock or tar"
	case l.Platform == "":
		p.Refused = "ferrybox runs apps on amd64 and arm64 hosts only"
	case l.DockerStopped:
		p.Refused = "Docker is installed but does not run on this host. Start it yourself (the containers it has start with it), then look again"
	case l.Docker == "" && h.Docker == nil:
		p.Refused = "Docker is not on this host; install it with server setup first"
	}
	if len(l.Missing) > 0 {
		p.Notes = append(p.Notes, "Caddy is joined again to the apps' networks: "+strings.Join(l.Missing, ", ")+".")
	}
	if l.NoPorts {
		p.Notes = append(p.Notes, "This host has no ss, so ferrybox could not see what holds ports 80 and 443. If something does, Caddy will not start.")
	}
	if l.Docker == "" && !l.DockerStopped {
		p.Notes = append(p.Notes, "Docker comes from Docker's own apt repository, as server setup installs it.")
	}
	p.Notes = append(p.Notes, "Caddy gets certificates for your domains by itself, after each domain's DNS check passes.")
	p.hash = planHash(p)
	return p, nil
}

func planHash(p HostPlan) string {
	b, _ := json.Marshal(struct {
		P HostPlan
		C []byte
		O apps.Owner
	}{p, p.caddyfil, p.owner})
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:12])
}

func (h *Hosts) target(p HostPlan) string {
	return fmt.Sprintf("apps-host %s %q %s", p.Action, p.Host, p.hash)
}

func (h *Hosts) issue(p *HostPlan) {
	if p.Refused != "" {
		return
	}
	t, exp := h.Tokens.Issue(h.now(), h.target(*p))
	p.Confirm, p.Expires = t, &exp
}

// On switches host on, if token is good for exactly the plan it has now.
// Else it starts nothing and gives that plan with a new token.
func (h *Hosts) On(ctx context.Context, jobCtx context.Context, host, token string) (*Job, *HostPlan, error) {
	p, err := h.planOn(ctx, host)
	if err != nil {
		return nil, nil, err
	}
	return h.start(jobCtx, p, token)
}

func (h *Hosts) start(jobCtx context.Context, p HostPlan, token string) (*Job, *HostPlan, error) {
	if p.Refused != "" {
		h.Tokens.Take(h.now(), token, "")
		return nil, &p, nil
	}
	if ok, _ := h.Tokens.Take(h.now(), token, h.target(p)); !ok {
		h.issue(&p)
		return nil, &p, nil
	}
	h.mu.Lock()
	if h.jobs == nil {
		h.jobs = map[string]*Job{}
	}
	if j := h.jobs[p.Host]; j != nil && j.State == JobRunning {
		h.mu.Unlock()
		return nil, nil, ErrRunning
	}
	j := &Job{Host: p.Host, Action: p.Action, State: JobRunning, Started: h.now().UTC(), Platform: p.Look.Platform}
	for _, s := range p.Steps {
		st := "waiting"
		if s.Done {
			st = "skipped"
		}
		j.Steps = append(j.Steps, JobStep{ID: s.ID, Text: s.Text, State: st})
	}
	h.jobs[p.Host] = j
	view := *j
	view.Steps = slices.Clone(j.Steps)
	h.mu.Unlock()
	h.changed()
	go h.work(jobCtx, j, p)
	return &view, nil, nil
}

// JobOf is the host's running or last job; nil: none since ferrybox
// started.
func (h *Hosts) JobOf(host string) *Job {
	h.mu.Lock()
	defer h.mu.Unlock()
	j := h.jobs[host]
	if j == nil {
		return nil
	}
	v := *j
	v.Steps = slices.Clone(j.Steps)
	return &v
}

func (h *Hosts) changed() {
	if h.Changed != nil {
		h.Changed()
	}
}

func (h *Hosts) set(j *Job, i int, state, detail string) {
	h.mu.Lock()
	j.Steps[i].State, j.Steps[i].Detail = state, clean(detail, 300)
	h.mu.Unlock()
	h.changed()
}

func (h *Hosts) work(ctx context.Context, j *Job, p HostPlan) {
	var err error
	for i, s := range j.Steps {
		if s.State == "skipped" && s.ID != StepCaddy {
			continue
		}
		if s.State == "skipped" {
			// Caddy runs as it should; its Caddyfile is still written again,
			// so a changed option arrives.
			s.ID = "caddyfile"
		}
		h.set(j, i, "running", "")
		var detail string
		detail, err = h.step(ctx, j, p, s.ID, func(d string) { h.set(j, i, "running", d) })
		if err != nil {
			h.set(j, i, "failed", err.Error())
			break
		}
		state := "done"
		if s.State == "skipped" {
			state = "skipped"
		}
		h.set(j, i, state, detail)
	}
	h.mu.Lock()
	now := h.now().UTC()
	v := *j
	v.Steps = slices.Clone(j.Steps)
	h.mu.Unlock()
	v.Ended, v.State = &now, JobDone
	if err != nil {
		v.State, v.Error = JobFailed, clean(err.Error(), 300)
	}
	// The store first, so that a job seen as ended is in it.
	if h.Done != nil {
		h.Done(context.WithoutCancel(ctx), v)
	}
	h.mu.Lock()
	j.Ended, j.State, j.Error = v.Ended, v.State, v.Error
	h.mu.Unlock()
	h.changed()
}

func (h *Hosts) step(ctx context.Context, j *Job, p HostPlan, id string, say func(string)) (string, error) {
	switch id {
	case StepOwner:
		b, _ := json.Marshal(p.owner)
		script, err := ownerScript(p.owner.ID)
		if err != nil {
			return "", err
		}
		return h.script(ctx, p.Host, script, map[string][]byte{"owner": append(b, '\n')})
	case StepDocker:
		if err := h.Docker.InstallDocker(ctx, p.Host, say); err != nil {
			return "", err
		}
		return "Docker is installed", nil
	case StepCaddy, "caddyfile":
		script, err := caddyScript(h.image())
		if err != nil {
			return "", err
		}
		out, err := h.script(ctx, p.Host, script, map[string][]byte{"Caddyfile": p.caddyfil})
		if err != nil {
			return "", err
		}
		h.mu.Lock()
		j.Proxy = Version(strings.TrimPrefix(out, "Caddy "))
		h.mu.Unlock()
		return out, nil
	case StepHelper:
		return h.script(ctx, p.Host, helperScript, nil)
	case StepStop:
		return h.script(ctx, p.Host, stopScript, nil)
	case StepForget:
		script, err := forgetScript(p.owner.ID)
		if err != nil {
			return "", err
		}
		return h.script(ctx, p.Host, script, nil)
	}
	return "", fmt.Errorf("proxy: no step %q", id)
}

// script runs a step's script with files on stdin. Its last "fbx ok ..."
// line is the step's detail; "fbx fail ..." its error.
func (h *Hosts) script(ctx context.Context, host, script string, files map[string][]byte) (string, error) {
	var in []byte
	if files != nil {
		var err error
		if in, err = packFiles(files); err != nil {
			return "", err
		}
	}
	out, status, err := h.Run.Run(ctx, host, script, in)
	if err != nil {
		return "", err
	}
	word, rest, _ := strings.Cut(lastSaid(out), " ")
	if status == 0 && word == "ok" {
		return clean(rest, 200), nil
	}
	if word == "fail" {
		return "", errors.New(clean(rest, 300))
	}
	return "", fmt.Errorf("the step ended with status %d: %s", status, clean(lastLine(out), 200))
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

const scriptHead = `set -u
say() { printf 'fbx %s\n' "$*"; }
fail() { say fail "$*"; exit 1; }
unpack() { st=$(mktemp -d) || fail cannot make a folder; tar -x -C "$st" -f - --no-same-owner --no-same-permissions 2>/dev/null || fail the files did not arrive whole; }
`

// ownerScript writes the owner file, unless another ferrybox's is there.
func ownerScript(id string) (string, error) {
	needle, err := ownerNeedle(id)
	if err != nil {
		return "", err
	}
	return scriptHead + `umask 022
mkdir -p ` + apps.ServerRoot + ` && chmod 0755 ` + apps.ServerRoot + ` || fail cannot make ` + apps.ServerRoot + `
unpack
if [ -f ` + apps.OwnerFile + ` ] && ! grep -qF ` + needle + ` ` + apps.OwnerFile + `; then
	rm -rf "$st"; fail another ferrybox manages this host now
fi
install -m 0644 "$st/owner" ` + apps.OwnerFile + `.tmp && mv -f ` + apps.OwnerFile + `.tmp ` + apps.OwnerFile + ` || { rm -rf "$st"; fail cannot write the owner file; }
rm -rf "$st"
say ok the owner file is written
`, nil
}

// ownerNeedle is what the owner file of id holds, checked and quoted for a
// script.
func ownerNeedle(id string) (string, error) {
	if !ownerPattern.MatchString(id) {
		return "", fmt.Errorf("proxy: bad owner id")
	}
	return remotesh.Quote(`"id":"` + id + `"`), nil
}

// caddyScript writes Caddy's folders and Caddyfile, and starts ferrybox's
// Caddy container, or has a running one load the Caddyfile, under Caddy's
// lock. A Caddyfile that Caddy refuses is not kept: the old one comes back.
// A new container is joined to every network the old one was on and to
// every network of ferrybox's apps, so the sites keep reaching their
// services. A stale admin socket is removed at each start, so a restarted
// Caddy can listen again.
func caddyScript(image string) (string, error) {
	if !imagePattern.MatchString(image) {
		return "", fmt.Errorf("proxy: bad image %q", image)
	}
	d := apps.CaddyDir
	return scriptHead + `umask 077
d=` + d + `
img=` + remotesh.Quote(image) + `
mkdir -p "$d/sites" "$d/data" "$d/config" "$d/run" || fail cannot make Caddy\'s folders
chmod 0755 "$d" && chmod 0700 "$d/sites" "$d/data" "$d/config" "$d/run" && touch "$d/.lock" && chmod 0600 "$d/.lock" || fail cannot set Caddy\'s folders
exec 9>>"$d/.lock"
flock -w 120 9 || fail another change of Caddy\'s config is under way, try again
trap '' HUP PIPE
unpack
install -m 0644 "$st/Caddyfile" "$d/Caddyfile.new" || { rm -rf "$st"; fail cannot write the Caddyfile; }
rm -rf "$st"
docker image inspect "$img" >/dev/null 2>&1 || docker pull -q "$img" >/dev/null || { rm -f "$d/Caddyfile.new"; fail cannot pull $img; }
state=$(docker inspect -f '{{.State.Status}} {{index .Config.Labels "` + apps.LabelProxy + `"}} {{.Config.Image}}' ` + apps.CaddyName + ` 2>/dev/null)
case "$state" in
""|*" caddy "*) ;;
*) rm -f "$d/Caddyfile.new"; fail a container named ` + apps.CaddyName + ` is not ferrybox\'s ;;
esac
nets=
[ -n "$state" ] && nets=$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' ` + apps.CaddyName + ` 2>/dev/null)
nets="$nets $(docker network ls --filter label=` + apps.LabelApp + ` --format '{{.Name}}' 2>/dev/null | tr '\n' ' ')"
rm -f "$d/Caddyfile.old"
[ -f "$d/Caddyfile" ] && { cp -p "$d/Caddyfile" "$d/Caddyfile.old" || { rm -f "$d/Caddyfile.new"; fail cannot keep a copy of the Caddyfile, is the disk full?; }; }
back() { [ -f "$d/Caddyfile.old" ] && mv -f "$d/Caddyfile.old" "$d/Caddyfile"; }
if [ "$state" = "running caddy $img" ]; then
	out=$(docker exec ` + apps.CaddyName + ` caddy validate --config /etc/caddy/Caddyfile.new --adapter caddyfile 2>&1) || { rm -f "$d/Caddyfile.new" "$d/Caddyfile.old"; fail Caddy refused the Caddyfile, the old one runs on: $(printf '%s' "$out" | tail -n 1); }
	mv -f "$d/Caddyfile.new" "$d/Caddyfile" || fail cannot write the Caddyfile
	out=$(docker exec ` + apps.CaddyName + ` caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile --address unix//run/caddy/admin.sock 2>&1) || { back; fail Caddy refused the Caddyfile, the old one runs on: $(printf '%s' "$out" | tail -n 1); }
else
	mv -f "$d/Caddyfile.new" "$d/Caddyfile" || fail cannot write the Caddyfile
	if [ -n "$state" ]; then docker rm -f ` + apps.CaddyName + ` >/dev/null || { back; fail cannot remove the old Caddy container; }; fi
	docker run -d --name ` + apps.CaddyName + ` --restart unless-stopped \
		--label ` + apps.LabelProxy + `=caddy \
		--log-opt max-size=10m --log-opt max-file=5 \
		-p 80:80 -p 443:443 -p 443:443/udp \
		-v "$d":/etc/caddy:ro -v "$d/data":/data -v "$d/config":/config -v "$d/run":/run/caddy \
		"$img" sh -c 'rm -f /run/caddy/admin.sock; exec caddy run --config /etc/caddy/Caddyfile --adapter caddyfile' >/dev/null || { back; fail cannot start Caddy; }
fi
for n in $nets; do
	case "$n" in fbx_?*_?*) ;; *) continue ;; esac
	case "$n" in *[!a-z0-9_-]*) continue ;; esac
	out=$(docker network connect "$n" ` + apps.CaddyName + ` 2>&1) || case "$out" in *"already exists"*) ;; *) fail Caddy could not join the network $n: $(printf '%s' "$out" | tail -n 1) ;; esac
done
i=0
until [ -S "$d/run/admin.sock" ] && docker exec ` + apps.CaddyName + ` wget -q -O /dev/null --header 'Host: localhost' http://127.0.0.1` + CheckPath + ` 2>/dev/null; do
	i=$((i+1))
	if [ $i -gt 60 ]; then
		why=$(docker logs --tail 1 ` + apps.CaddyName + ` 2>&1)
		back
		fail Caddy did not start, the old Caddyfile is back for its next start: $why
	fi
	sleep 0.5
done
rm -f "$d/Caddyfile.old"
say ok Caddy $(docker exec ` + apps.CaddyName + ` caddy version 2>/dev/null | cut -d ' ' -f 1)
`, nil
}

const helperScript = scriptHead + `umask 077
mkdir -p ` + apps.ServerRoot + `/bin ` + apps.AppsDir + ` || fail cannot make the folders
chmod 0755 ` + apps.ServerRoot + `/bin && chmod 0700 ` + apps.AppsDir + ` && touch ` + apps.HostLock + ` && chmod 0600 ` + apps.HostLock + ` || fail cannot set the folders
command -v systemd-run >/dev/null 2>&1 || fail systemd-run is missing
say ok the folders are there
`

// Off plans switching host off, with a token; with a good token it starts
// the job.
func (h *Hosts) Off(ctx context.Context, jobCtx context.Context, host, token string) (*Job, *HostPlan, error) {
	o, err := h.Owner(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !ownerPattern.MatchString(o.ID) {
		return nil, nil, fmt.Errorf("proxy: bad owner id")
	}
	l, err := h.Look(ctx, host)
	if err != nil {
		return nil, nil, err
	}
	p := HostPlan{Host: host, Action: "off", Look: l, owner: o}
	p.Steps = []PlanStep{
		{ID: StepStop, Text: "Stop and remove the container " + apps.CaddyName, Done: l.Caddy == ""},
		{ID: StepForget, Text: "Remove " + apps.OwnerFile, Done: l.Owner == nil},
	}
	p.Notes = []string{"Docker stays, and so do Caddy's certificates in " + apps.CaddyDir + ": switching on again needs no new ones."}
	n := 0
	if h.Apps != nil {
		if n, err = h.Apps(ctx, host); err != nil {
			return nil, nil, err
		}
	}
	switch {
	case l.Owner != nil && !l.Ours:
		p.Refused = fmt.Sprintf("this host is managed by another ferrybox (%s)", l.Owner.Name)
	case n > 0:
		p.Refused = fmt.Sprintf("%d app environments run on this host. Remove them first", n)
	case len(l.Present) > 0:
		// Counted on the host itself: it may be on under another ssh name.
		p.Refused = "apps are still on this host (" + strings.Join(l.Present, ", ") + "). Remove them first"
	case !l.Counted:
		p.Refused = "ferrybox could not count the apps on this host (Docker does not answer). Start Docker, then look again"
	case l.Caddy != "" && !l.CaddyOurs:
		p.Steps[0].Done = true // not ours: left alone
	}
	p.hash = planHash(p)
	if token == "" {
		h.issue(&p)
		return nil, &p, nil
	}
	return h.start(jobCtx, p, token)
}

const stopScript = scriptHead + `if command -v docker >/dev/null 2>&1; then
	docker version >/dev/null 2>&1 || fail Docker does not answer on this host, so Caddy was not stopped: it would start again with Docker
	case "$(docker inspect -f '{{index .Config.Labels "` + apps.LabelProxy + `"}}' ` + apps.CaddyName + ` 2>/dev/null)" in
	caddy) docker rm -f ` + apps.CaddyName + ` >/dev/null || fail cannot remove Caddy\'s container ;;
	"") ;;
	*) fail the container ` + apps.CaddyName + ` is not ferrybox\'s ;;
	esac
fi
say ok Caddy is stopped
`

func forgetScript(id string) (string, error) {
	needle, err := ownerNeedle(id)
	if err != nil {
		return "", err
	}
	return scriptHead + `if [ -f ` + apps.OwnerFile + ` ]; then
	grep -qF ` + needle + ` ` + apps.OwnerFile + ` || fail another ferrybox manages this host now
	rm -f ` + apps.OwnerFile + ` || fail cannot remove the owner file
fi
say ok the owner file is removed
`, nil
}

// Version is Caddy's version as "v2.10.2".
func Version(s string) string {
	s = strings.TrimSpace(s)
	if v, _, ok := strings.Cut(s, " "); ok {
		s = v
	}
	if !strings.HasPrefix(s, "v") {
		return ""
	}
	if _, err := strconv.Atoi(strings.Split(strings.TrimPrefix(s, "v"), ".")[0]); err != nil {
		return ""
	}
	return clean(s, 40)
}
