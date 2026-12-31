package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/confirm"
)

// EngineStore is what the engine needs of the store (T-113's Store).
type EngineStore interface {
	App(ctx context.Context, name string) (App, error)
	CreateApp(ctx context.Context, a App, host string) (App, error)
	SetServices(ctx context.Context, app string, services []Service) error
	Environment(ctx context.Context, app, env string) (Environment, error)
	EnvironmentID(ctx context.Context, app, env string) (int64, error)
	SetCurrent(ctx context.Context, environment int64, number int) error
	Versions(ctx context.Context, environment int64) ([]Version, error)
	Version(ctx context.Context, environment int64, number int) (Version, error)
	AddVersion(ctx context.Context, environment int64, v Version) (Version, error)
	PlaceVersion(ctx context.Context, version int64, host string) error
	AddDeployment(ctx context.Context, environment int64, d Deployment) (Deployment, error)
	SaveDeployment(ctx context.Context, d Deployment) error
	Deployment(ctx context.Context, id int64) (Deployment, error)
	Variables(ctx context.Context, environment int64) ([]Variable, int, error)
	Values(ctx context.Context, environment int64, revision int) ([]EnvEntry, error)
	Owner(ctx context.Context, name string) (Owner, error)
	Deployments(ctx context.Context, f DeploymentFilter) ([]Deployment, error)
	DeleteApp(ctx context.Context, name string) error
	SaveVariables(ctx context.Context, environment int64, revision int, changes []VariableChange) (int, error)
	AddDomain(ctx context.Context, environment int64, d Domain) (int64, error)
}

// Filler is a Source that asks questions (templates): Fill turns a new
// app's answers into the first variables and gives the SourceRef to keep,
// whose Answers hold no secret and no made-up value. A secret answer is
// taken only when unlocked (else ErrLocked).
type Filler interface {
	Fill(ctx context.Context, ref SourceRef, unlocked bool) (SourceRef, []VariableChange, error)
}

// ErrLocked: a secret came from a page the dashboard password has not
// unlocked (423).
var ErrLocked = errors.New("Unlock the page with the dashboard password first: this sends a secret.")

var errNoCaddy = errors.New("Domains need Caddy, and ferrybox has none here.")

// SiteMaker makes Caddy's site file of an environment for the version
// going live (part 5): nil content when the environment has no domain.
type SiteMaker func(ctx context.Context, app, env string, v Version) ([]byte, error)

// DomainChecker checks a new app's domains on host before the plan: names,
// redirects, services (web is the app's web services), and DNS. An error is
// a sentence for the plan's Refused.
type DomainChecker func(ctx context.Context, host string, ds []Domain, web []string) ([]Domain, error)

// EngineEvents is how the engine tells the rest of ferrybox: changes for
// open pages, and a deployment's end (or loss) for the bell.
type EngineEvents interface {
	Changed(kind string, id int64)
	Ended(d Deployment)
}

// Engine plans and runs deployments. Each host has one worker at a time,
// fed by the Queue; the helper on the host does the work and ferrybox only
// starts it and reads how it goes.
type Engine struct {
	Store    EngineStore
	Runner   Runner
	Registry *Registry
	// Sources by kind; image and compose are added when missing. Others
	// come with AddSource, also while the engine runs.
	Sources map[SourceKind]Source
	// Site makes the site file each deployment takes to the host, so Caddy
	// serves the version that goes live (and the old one on the way back).
	// nil: no Caddy (the helper leaves the site as it is).
	Site SiteMaker
	// Locks are the daemon's per-environment locks (nil: none).
	Locks *EnvLocks
	// Domains checks a new app's domains in its plan. nil: a new app with
	// domains is refused (no Caddy).
	Domains DomainChecker
	Events  EngineEvents
	// OwnerName names this installation in the owner file.
	OwnerName string
	// Poll is how often a running deployment is read (1 s), Retry how often
	// a host that does not answer is tried again (30 s), GiveUp how long
	// before a deployment whose helper never started is stopped (10 min).
	Poll, Retry, GiveUp time.Duration
	// HealthSeconds for every deployment (120 when 0).
	HealthSeconds int
	Log           *slog.Logger
	Now           func() time.Time

	tokens  confirm.Tokens
	queue   Queue
	mu      sync.Mutex
	pending map[string]*planned
	workers map[string]bool
	// marks is, per deployment, the environment's "not loaded yet" when its
	// site was first made: its live end takes away only that one.
	marks map[int64]string
	ctx   context.Context
	wg    sync.WaitGroup
}

// planned is a plan with what its deployment needs, kept for its token.
type planned struct {
	plan    Plan
	target  string
	app     App // for a new app; ID 0
	envID   int64
	version Version
	vars    []VariableChange // a new app's first variables
	domains []Domain         // and its domains
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

// AddSource adds (or replaces) the source of its kind.
func (e *Engine) AddSource(s Source) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Sources == nil {
		e.Sources = map[SourceKind]Source{}
	}
	e.Sources[s.Kind()] = s
}

func (e *Engine) source(k SourceKind) (Source, error) {
	e.mu.Lock()
	s, ok := e.Sources[k]
	e.mu.Unlock()
	if ok {
		return s, nil
	}
	switch k {
	case SourceImage:
		return ImageSource{Registry: e.Registry}, nil
	case SourceCompose:
		return ComposeSource{}, nil
	}
	return nil, fmt.Errorf("ferrybox can't take apps from %q yet", k)
}

// NewApp is the body of POST /v1/apps/check.
type NewApp struct {
	Name   string    `json:"name"`
	Title  string    `json:"title"`
	Host   string    `json:"host"`
	Source SourceRef `json:"source"`
	// Variables are saved with the app, as its first revision. Secret
	// values come only from an unlocked page.
	Variables []VariableChange `json:"variables,omitempty"`
	// Services set kind and port per service of the source (the screens'
	// second step); every service of the file must be there when it is
	// given. Domains are saved with the app and checked in the plan.
	Services []NewService `json:"services,omitempty"`
	Domains  []NewDomain  `json:"domains,omitempty"`
}

// NewService is a service's kind and port in a new app.
type NewService struct {
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	Port int    `json:"port,omitempty"`
}

// NewDomain is a new app's domain: to a service, or a redirect to another.
type NewDomain struct {
	Name       string `json:"name"`
	Service    string `json:"service,omitempty"`
	RedirectTo string `json:"redirect_to,omitempty"`
	HTTP       bool   `json:"http,omitempty"`
}

// PlanNew plans a new app: its production and first version on host.
// Nothing is made; the plan's token allows exactly this. unlocked: the
// request comes from a page the dashboard password unlocked (or the
// socket); secret values and answers are taken only then.
func (e *Engine) PlanNew(ctx context.Context, n NewApp, unlocked bool) (Plan, error) {
	if n.Host == "" {
		return Plan{}, ErrOneHost
	}
	for _, v := range n.Variables {
		if v.Secret && v.Value != "" && !unlocked {
			return Plan{}, ErrLocked
		}
	}
	if err := CheckAppName(n.Name); err != nil {
		return Plan{App: n.Name, Environment: DefaultEnvironment, Host: n.Host, Refused: err.Error()}, nil
	}
	if _, err := e.Store.App(ctx, n.Name); err == nil {
		return Plan{App: n.Name, Environment: DefaultEnvironment, Host: n.Host, Refused: fmt.Sprintf("There is an app called %s already.", n.Name)}, nil
	}
	vars := n.Variables
	if src, err := e.source(n.Source.Kind); err == nil {
		if f, ok := src.(Filler); ok {
			ref, filled, err := f.Fill(ctx, n.Source, unlocked)
			if errors.Is(err, ErrLocked) {
				return Plan{}, err
			}
			if err != nil {
				return Plan{App: n.Name, Environment: DefaultEnvironment, Host: n.Host, Refused: Sentence(err.Error())}, nil
			}
			n.Source = ref
			vars = mergeVariables(filled, n.Variables)
		}
	}
	a := App{Name: n.Name, Title: cmpStr(n.Title, n.Name), Source: n.Source}
	for _, s := range n.Services {
		if why := badService(Service{Name: s.Name, Kind: s.Kind, Port: s.Port}); why != "" {
			return Plan{App: n.Name, Environment: DefaultEnvironment, Host: n.Host, Refused: why}, nil
		}
		a.Services = append(a.Services, Service{Name: s.Name, Kind: s.Kind, Port: s.Port})
	}
	en := Environment{Name: DefaultEnvironment, Hosts: []HostRef{{Host: n.Host}}}
	for _, d := range n.Domains {
		en.Domains = append(en.Domains, Domain{Name: d.Name, Service: d.Service, RedirectTo: d.RedirectTo, HTTP: d.HTTP})
	}
	return e.plan(ctx, a, en, 0, nil, vars)
}

// mergeVariables: the template's variables, then the ones given by name.
func mergeVariables(first, given []VariableChange) []VariableChange {
	out := slices.Clone(first)
	for _, g := range given {
		i := slices.IndexFunc(out, func(x VariableChange) bool { return x.Name == g.Name })
		if i >= 0 {
			out[i] = g
		} else {
			out = append(out, g)
		}
	}
	return out
}

// PlanUpdate plans a deployment of the newest version at the app's source.
func (e *Engine) PlanUpdate(ctx context.Context, app, env string) (Plan, error) {
	a, err := e.Store.App(ctx, app)
	if err != nil {
		return Plan{}, err
	}
	en, err := e.Store.Environment(ctx, app, env)
	if err != nil {
		return Plan{}, err
	}
	if len(en.Hosts) != 1 {
		return Plan{}, ErrOneHost
	}
	var cur *Version
	if en.Current > 0 {
		v, err := e.Store.Version(ctx, en.ID, en.Current)
		if err != nil {
			return Plan{}, err
		}
		cur = &v
	}
	return e.plan(ctx, a, en, en.ID, cur, nil)
}

func (e *Engine) plan(ctx context.Context, a App, en Environment, envID int64, cur *Version, newVars []VariableChange) (Plan, error) {
	host := en.Hosts[0].Host
	p := Plan{App: a.Name, Environment: en.Name, Host: host, From: en.Current}
	refuse := func(format string, args ...any) (Plan, error) {
		p.Refused = fmt.Sprintf(format, args...)
		return p, nil
	}
	brokenWarning := ""
	if envID != 0 {
		u, err := e.unresolved(ctx, a.Name, en.Name, 0)
		if err != nil {
			return Plan{}, err
		}
		if u != nil && u.State == StateUnknown {
			return refuse("%s", unresolvedText(*u))
		}
		if u != nil {
			brokenWarning = brokenText(*u)
		}
	}
	src, err := e.source(a.Source.Kind)
	if err != nil {
		return refuse("%v", err)
	}
	in, err := src.Fetch(ctx, a.Source)
	if err != nil {
		if errors.Is(err, ErrNeedsLogin) {
			return Plan{}, err
		}
		return refuse("The source could not be read: %v", err)
	}
	services := a.Services
	if len(services) == 0 {
		services = in.Services
	} else if envID == 0 {
		// A new app's kinds and ports as the screens set them: every
		// service of the source, none it does not have.
		given := map[string]Service{}
		for _, s := range services {
			given[s.Name] = s
		}
		if len(in.Services) > 0 {
			merged := []Service{}
			for _, s := range in.Services {
				g, ok := given[s.Name]
				if !ok {
					return refuse("Every service of the file runs: leaving %s out comes later.", s.Name)
				}
				s.Kind, s.Port = g.Kind, g.Port
				merged = append(merged, s)
				delete(given, s.Name)
			}
			for name := range given {
				return refuse("The source has no service called %s.", name)
			}
			services = merged
		}
	}
	if a.Source.Kind == SourceImage {
		// An app of one image gets every variable (T-116 should 11).
		names, err := e.variableNames(ctx, envID, newVars)
		if err != nil {
			return Plan{}, err
		}
		services = slices.Clone(services)
		for i := range services {
			if services[i].Kind != KindData {
				services[i].Env = names
			}
		}
	}
	in.Compose = FillDomain(in.Compose, services, en.Domains)
	if err := CheckComposeText(in.Compose); err != nil {
		return refuse("%v", err)
	}
	compose, err := withEnv(in.Compose, services)
	if err != nil {
		return refuse("%v", err)
	}
	roomOut, err := e.Runner.Run(ctx, host, roomScript, nil)
	if err != nil {
		return Plan{}, fmt.Errorf("%s: %w", host, err)
	}
	room, platform := parseRoom(roomOut)
	if platform == "" {
		return refuse("ferrybox does not know the processor of %s.", host)
	}
	script, err := ComposeConfigScript(a.Name, en.Name)
	if err != nil {
		return refuse("%v", err)
	}
	model, err := e.Runner.Run(ctx, host, script, []byte(compose))
	if err != nil {
		return refuse("docker compose on %s did not read the file: %v", host, err)
	}
	pins, size, warnings, err := PinImages(ctx, e.Registry, []byte(model), platform)
	if err != nil {
		if errors.Is(err, ErrNeedsLogin) {
			return Plan{}, err
		}
		return refuse("%v", err)
	}
	number := 1
	if envID != 0 {
		vs, err := e.Store.Versions(ctx, envID)
		if err != nil {
			return Plan{}, err
		}
		for _, v := range vs {
			number = max(number, v.Number+1)
		}
	}
	c, err := Copy(ComposeInput{App: a.Name, Environment: en.Name, Version: number, Model: []byte(model), Services: services, Images: pins})
	if err != nil {
		return refuse("%v", err)
	}
	if len(c.Refused) > 0 {
		p.Warnings = append(warnings, c.Warnings...)
		return refuse("%s", strings.Join(c.Refused, " "))
	}
	p.Warnings = append(warnings, c.Warnings...)
	if envID == 0 {
		// Every service is new: web services may run beside their old copy
		// unless they write to a named volume.
		for i, s := range c.Services {
			c.Services[i].Parallel = s.Kind == KindWeb && len(s.Volumes) == 0
		}
		if len(in.Services) == 0 {
			names := map[string]bool{}
			for _, s := range c.Services {
				names[s.Name] = true
			}
			for _, s := range services {
				if !names[s.Name] {
					return refuse("The source has no service called %s.", s.Name)
				}
			}
		}
	}
	if envID == 0 && len(en.Domains) > 0 {
		if e.Domains == nil {
			return refuse("%v", errNoCaddy)
		}
		var web []string
		for _, s := range c.Services {
			if s.Kind == KindWeb {
				web = append(web, s.Name)
			}
		}
		ds, err := e.Domains(ctx, host, en.Domains, web)
		if err != nil {
			return refuse("%s", Sentence(err.Error()))
		}
		p.Domains = ds
	}
	if brokenWarning != "" {
		p.Warnings = append([]string{brokenWarning}, p.Warnings...)
	}
	var images []ImagePin
	for _, s := range c.Services {
		if pin, ok := pins[s.Name]; ok {
			images = append(images, pin)
		}
	}
	v := Version{App: a.Name, Environment: en.Name, Number: number, Compose: c.Version, Changed: c.Changed, Images: images,
		Services: c.Services, From: VersionFrom{Source: a.Source, Revision: in.Revision}}
	if c.Data != "" {
		v.Written = append(v.Written, WrittenFile{Path: DataFile, Content: c.Data})
	}
	var values, old []EnvEntry
	// Plain variables now and at the live version's revision; a name not
	// known to be plain shows no value (DiffVariables).
	plain, oldPlain := map[string]bool{}, map[string]bool{}
	for _, x := range newVars {
		if !x.Remove {
			values = append(values, EnvEntry{Name: x.Name, Value: x.Value})
			plain[x.Name] = !x.Secret
		}
	}
	if len(values) > 0 {
		v.Variables = 1
	}
	if envID != 0 {
		vars, rev, err := e.Store.Variables(ctx, envID)
		if err != nil {
			return Plan{}, err
		}
		for _, x := range vars {
			plain[x.Name] = !x.Secret
			// Not changed since the live version's revision: plain then too.
			if cur != nil && !x.Secret && x.Revision <= cur.Variables {
				oldPlain[x.Name] = true
			}
		}
		v.Variables = rev
		if values, err = e.Store.Values(ctx, envID, rev); err != nil {
			return Plan{}, err
		}
		if cur != nil {
			if old, err = e.Store.Values(ctx, envID, cur.Variables); err != nil {
				return Plan{}, err
			}
		}
	}
	have := map[string]bool{}
	for _, x := range values {
		have[x.Name] = true
		if err := CheckVariableName(x.Name); err != nil {
			return refuse("%v.", err)
		}
		if err := CheckValue(x.Value); err != nil {
			return refuse("The value of %s can't be sent: %v.", x.Name, err)
		}
	}
	var missing []string
	for _, r := range c.Required {
		if !have[r] {
			missing = append(missing, r)
		}
	}
	p.Variables = DiffVariables(old, values, oldPlain, plain)
	p.Reads = slices.DeleteFunc(slices.Clone(c.Variables), IsDomainVariable)
	if a.Source.Kind != SourceImage {
		p.Warnings = append(p.Warnings, unusedVariables(values, c.Variables)...)
	}
	if why := KindChange(cur, &v); why != "" {
		return refuse("%s", why)
	}
	p.Services, p.Gap = CompareVersions(cur, &v)
	for _, s := range p.Services {
		if s.Kind == KindData && s.Change != "same" && s.Change != "new" {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s is a data service: a deployment leaves it as it is on the host.", s.Service))
		}
	}
	room.DiskNeeded = 2*size + 256<<20
	p.Room = room
	if room.DiskFree < room.DiskNeeded {
		return refuse("%s has %d MB free on its disk; this needs %d MB.", host, room.DiskFree>>20, room.DiskNeeded>>20)
	}
	sum, _ := VersionSums(v)
	v.Sum = sum
	p.To = &v
	if len(missing) > 0 {
		// Refused with what it would be, so that New app can ask for them
		// (T-116 should 13).
		p.Missing = missing
		return refuse("The file needs the variable %s, and it has no value.", strings.Join(missing, ", "))
	}
	target := fmt.Sprintf("deploy %q %q host %q from %d to %d sum %q", a.Name, en.Name, host, en.Current, number, sum)
	if envID == 0 {
		target = "new app " + target
	}
	tok, exp := e.tokens.Issue(e.now(), target)
	p.Confirm, p.Expires = tok, &exp
	e.mu.Lock()
	if e.pending == nil {
		e.pending = map[string]*planned{}
	}
	for k, old := range e.pending {
		if old.plan.Expires != nil && old.plan.Expires.Before(e.now()) {
			delete(e.pending, k)
		}
	}
	e.pending[tok] = &planned{plan: p, target: target, app: a, envID: envID, version: v, vars: newVars, domains: p.Domains}
	e.mu.Unlock()
	return p, nil
}

// unresolved gives the deployment of an environment that left it in a state
// nobody knows (unknown or broken) and that nothing after it resolved: the
// newest deployment that ran and is not stopped (stopped ones never touched
// the live version). before > 0 looks only at deployments older than it.
func (e *Engine) unresolved(ctx context.Context, app, env string, before int64) (*Deployment, error) {
	ds, err := e.Store.Deployments(ctx, DeploymentFilter{App: app, Environment: env, Limit: 50})
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		if before > 0 && d.ID >= before || d.State == StateWaiting || d.State == StateStopped || stoppedLost(d) {
			continue
		}
		if d.State == StateUnknown || d.State == StateBroken {
			return &d, nil
		}
		return nil, nil
	}
	return nil, nil
}

// unresolvedText is why an unknown deployment refuses a plan, and the ways out.
func unresolvedText(d Deployment) string {
	return fmt.Sprintf("Deployment %d of this environment is unknown (%s): nobody knows what runs. Stop it (it brings the old version back), take it as it is, or look on the host.",
		d.ID, cmpStr(d.Code, "no code"))
}

// brokenText warns a plan made after a broken deployment.
func brokenText(d Deployment) string {
	return fmt.Sprintf("Deployment %d of this environment is broken: what runs on the host is not known for sure. This deployment stops every other version of the environment when it switches.", d.ID)
}

// launched says whether d may have changed the environment on its host:
// waiting ones and stopped ones that never began did not (the helper's
// back mode counts the same way, by the steps file).
func launched(d Deployment) bool {
	return d.State != StateWaiting && (d.State != StateStopped || len(d.Steps) > 0)
}

// lostLaunch says whether d is a launch that never got an answer: nothing
// of it was ever read from the host.
// stoppedLost: a lost launch the user stopped (Stop): unknown, as it may
// have run, until it is taken as it is.
func stoppedLost(d Deployment) bool {
	return d.State == StateUnknown && d.Code == CodeNoAnswer && d.Known == StateStopped && d.Ended != nil
}

// stoppedLostUntil is when no launch of a stopped lost one can run any more.
func stoppedLostUntil(d Deployment) time.Time { return d.Ended.Add(LaunchTimeout + LateMargin) }

func lostLaunch(d Deployment) bool {
	return d.State == StateUnknown && d.Code == CodeNoAnswer && d.Heard == nil && len(d.Steps) == 0 &&
		(d.Known == StateWaiting || d.Known == "")
}

// Planned says what a plan's token is for, without taking it.
func (e *Engine) Planned(token string) (app, env string, isNew, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.pending[token]
	if p == nil {
		return "", "", false, false
	}
	return p.plan.App, p.plan.Environment, p.envID == 0, true
}

// ErrNoPlan is a confirm token that allows nothing (any more).
var ErrNoPlan = errors.New("the plan is gone: plan again")

// Deploy starts the deployment a plan's token allows: for a new app, it
// makes the app first. It answers at once with the deployment, waiting.
func (e *Engine) Deploy(ctx context.Context, token string) (Deployment, error) {
	return e.DeployAs(ctx, token, "user")
}

// DeployAs is Deploy, saying why (Deployment.Why).
func (e *Engine) DeployAs(ctx context.Context, token, why string) (Deployment, error) {
	e.mu.Lock()
	p := e.pending[token]
	delete(e.pending, token)
	e.mu.Unlock()
	if p == nil {
		return Deployment{}, ErrNoPlan
	}
	if ok, err := e.tokens.Take(e.now(), token, p.target); !ok || err != nil {
		return Deployment{}, ErrNoPlan
	}
	envID := p.envID
	host := p.plan.Host
	if envID != 0 {
		// A site change in the middle holds the environment: the deployment
		// is made after it, and its launch takes the site it loaded.
		defer e.Locks.Lock(p.plan.App, p.plan.Environment)()
		u, err := e.unresolved(ctx, p.plan.App, p.plan.Environment, 0)
		if err != nil {
			return Deployment{}, err
		}
		if u != nil && u.State == StateUnknown {
			return Deployment{}, fmt.Errorf("%w: %s", ErrChanged, unresolvedText(*u))
		}
	}
	// A new app is all or nothing (T-116 should 6): if its variables, a
	// domain, the version or the deployment can't be saved, the record and
	// its secrets go again, and the name is free.
	made, done := false, false
	defer func() {
		if made && !done {
			if err := e.Store.DeleteApp(context.WithoutCancel(ctx), p.app.Name); err != nil {
				e.log().Error("apps: remove a half-made app", "app", p.app.Name, "err", err)
			}
			e.changed("apps", 0)
		}
	}()
	if envID == 0 {
		a := p.app
		a.Services = p.version.Services
		if _, err := e.Store.CreateApp(ctx, a, host); err != nil {
			return Deployment{}, err
		}
		made = true
		id, err := e.Store.EnvironmentID(ctx, a.Name, DefaultEnvironment)
		if err != nil {
			return Deployment{}, err
		}
		envID = id
		if len(p.vars) > 0 {
			rev, err := e.Store.SaveVariables(ctx, envID, 0, p.vars)
			if err != nil {
				return Deployment{}, err
			}
			if rev != p.version.Variables {
				return Deployment{}, fmt.Errorf("%w: the variables' revision is %d", ErrChanged, rev)
			}
		}
		for _, dm := range p.domains {
			if _, err := e.Store.AddDomain(ctx, envID, Domain{Name: dm.Name, Service: dm.Service, RedirectTo: dm.RedirectTo, HTTP: dm.HTTP}); err != nil {
				return Deployment{}, err
			}
		}
		e.changed("apps", 0)
		if len(p.domains) > 0 {
			e.changed(ChangeDomains, 0)
		}
	}
	v, err := e.Store.AddVersion(ctx, envID, p.version)
	if err != nil {
		return Deployment{}, err
	}
	if v.Number != p.version.Number {
		return Deployment{}, fmt.Errorf("%w: another version was made since the plan", ErrChanged)
	}
	d, err := e.Store.AddDeployment(ctx, envID, Deployment{Host: host, From: p.plan.From, To: v.Number, Why: why})
	if err != nil {
		return Deployment{}, err
	}
	for _, old := range e.queue.Add(host, Queued{ID: d.ID, App: d.App, Environment: d.Environment}) {
		e.endWaiting(ctx, old, CodeReplaced, "A newer deployment took its place.")
	}
	done = true
	e.changed("apps.deployment", d.ID)
	e.kick(host)
	return d, nil
}

// Start lets the engine run deployments until ctx ends, and first reads the
// host of every deployment that did not end (ferrybox stopped or lost the
// host in the middle).
func (e *Engine) Start(ctx context.Context, open []Deployment) {
	e.mu.Lock()
	e.ctx = ctx
	e.mu.Unlock()
	for _, d := range open {
		if IsEnd(d.State) {
			continue
		}
		if d.State == StateWaiting || lostLaunch(d) {
			// Maybe launched, maybe not: a launch asked again starts the
			// helper once, then it is followed. Production first, as ever.
			e.queue.Add(d.Host, Queued{ID: d.ID, App: d.App, Environment: d.Environment})
			e.kick(d.Host)
			continue
		}
		e.queue.Running(d.Host, d.ID)
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.follow(ctx, d)
			e.queue.Done(d.Host, d.ID)
			e.kick(d.Host)
		}()
	}
}

// Wait waits for the workers after ctx ended.
func (e *Engine) Wait() { e.wg.Wait() }

func (e *Engine) kick(host string) {
	e.mu.Lock()
	ctx := e.ctx
	if ctx == nil || e.workers[host] {
		e.mu.Unlock()
		return
	}
	if e.workers == nil {
		e.workers = map[string]bool{}
	}
	e.workers[host] = true
	e.mu.Unlock()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for {
			// The queue is asked and the worker let go under one lock, so a
			// deployment added just then finds no worker and kicks one.
			e.mu.Lock()
			q, ok := e.queue.Next(host)
			if !ok || ctx.Err() != nil {
				delete(e.workers, host)
				e.mu.Unlock()
				return
			}
			e.mu.Unlock()
			e.run(ctx, q.ID)
			e.queue.Done(host, q.ID)
		}
	}()
}

// run launches the helper of a waiting deployment and follows it.
func (e *Engine) run(ctx context.Context, id int64) {
	d, err := e.Store.Deployment(ctx, id)
	if err != nil || d.State != StateWaiting && !lostLaunch(d) {
		return
	}
	// While it waited, another deployment may have moved the live version,
	// or left the environment in a state nobody knows: what was planned is
	// not what would run.
	en, err := e.Store.Environment(ctx, d.App, d.Environment)
	if err != nil {
		e.end(ctx, d, StateStopped, "", err.Error())
		return
	}
	if en.Current != d.From {
		e.end(ctx, d, StateStopped, CodeReplaced, fmt.Sprintf("While it waited, version %d became live instead of %d: plan again.", en.Current, d.From))
		return
	}
	// A broken one that ended after this was planned: the plan never showed
	// its warning. An unknown one: nobody knows what runs.
	if u, err := e.unresolved(ctx, d.App, d.Environment, d.ID); err != nil || u != nil && (u.State == StateUnknown || u.Ended == nil || u.Ended.After(d.Started)) {
		msg := "the deployments could not be read"
		if u != nil {
			msg = unresolvedText(*u)
		}
		e.end(ctx, d, StateStopped, CodeReplaced, "While it waited: "+msg)
		return
	}
	unlock := e.Locks.Lock(d.App, d.Environment)
	l, err := e.launchOf(ctx, d, false)
	unlock()
	if err != nil {
		e.end(ctx, d, StateStopped, "", err.Error())
		return
	}
	giveUp := e.now().Add(cmpDur(e.GiveUp, 10*time.Minute))
	told := d.State == StateUnknown // rung before ferrybox started again
	for {
		res, err := l.Start(ctx, e.Runner, d.Host)
		if err == nil && !res.Started {
			e.end(ctx, d, StateStopped, res.Code, res.Error)
			return
		}
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, ErrLost) {
			e.end(ctx, d, StateStopped, "", err.Error())
			return
		}
		// Lost: the helper may or may not run, and may even have ended.
		// The launch is asked again until the host answers (it starts the
		// helper once); after GiveUp the deployment is unknown, never an
		// end, and the bell rings once.
		if !told && e.now().After(giveUp) {
			told = true
			d.Known, d.State, d.Code, d.Error = d.State, StateUnknown, CodeNoAnswer, "The host does not answer. ferrybox keeps trying, and reads how it went when it answers."
			e.save(ctx, d)
			e.ended(d)
		}
		sleep(ctx, cmpDur(e.Retry, 30*time.Second))
		// Stopped (or forgotten) meanwhile: no more launches, and the host's
		// queue is let go. A stopped lost launch stays unknown, but is
		// stopped all the same.
		if x, err := e.Store.Deployment(ctx, id); err != nil && ctx.Err() == nil || err == nil && (IsEnd(x.State) || stoppedLost(x)) {
			return
		}
	}
	e.follow(ctx, d)
}

// launchOf makes the helper's launch for d.
func (e *Engine) launchOf(ctx context.Context, d Deployment, back bool) (Launch, error) {
	envID, err := e.Store.EnvironmentID(ctx, d.App, d.Environment)
	if err != nil {
		return Launch{}, err
	}
	owner, err := e.Store.Owner(ctx, e.OwnerName)
	if err != nil {
		return Launch{}, err
	}
	v, err := e.Store.Version(ctx, envID, d.To)
	if err != nil {
		return Launch{}, err
	}
	l := Launch{App: d.App, Environment: d.Environment, Deployment: d.ID, Run: d.Run, Back: back, From: d.From, To: d.To, Owner: owner,
		HealthSeconds: e.HealthSeconds}
	if !back {
		l.DiskNeeded, l.MemNeeded = e.roomNeeded(ctx, v)
	}
	for _, p := range v.Images {
		l.Images = append(l.Images, PinnedRef(p))
	}
	for _, s := range v.Services {
		l.Volumes = append(l.Volumes, s.Volumes...)
		if s.Kind == KindJob {
			l.Jobs = append(l.Jobs, s.Name)
		}
	}
	slices.Sort(l.Volumes)
	l.Volumes = slices.Compact(l.Volumes)
	if back {
		// The site of FROM as the record has it now (domains and passwords
		// may have changed since the switch); none: the site stays.
		if e.Site != nil && d.From > 0 {
			fv, err := e.Store.Version(ctx, envID, d.From)
			if err != nil {
				return Launch{}, err
			}
			if l.Site, err = e.Site(ctx, d.App, d.Environment, fv); err != nil {
				return Launch{}, fmt.Errorf("Caddy's site file could not be made: %w", err)
			}
		}
		return l, nil
	}
	values, err := e.Store.Values(ctx, envID, v.Variables)
	if err != nil {
		return Launch{}, err
	}
	env, err := WriteEnv(values)
	if err != nil {
		return Launch{}, err
	}
	l.Version = &VersionFiles{Sum: v.Sum, Compose: v.Compose, Env: env}
	if l.Login, err = e.Registry.dockerLogins(ctx, v.Images); err != nil {
		return Launch{}, err
	}
	if e.Site != nil {
		// Caddy's site for the version that goes live; the helper keeps the
		// one that serves now for the way back. The mark first: one that
		// comes later is of a change this site may lack.
		e.keepMark(ctx, d)
		if l.Site, err = e.Site(ctx, d.App, d.Environment, v); err != nil {
			return Launch{}, fmt.Errorf("Caddy's site file could not be made: %w", err)
		}
	}
	if dc := dataCompose(&v); dc != "" {
		l.Data = &DataFiles{Compose: dc, Env: env}
	}
	l.Plan, _ = json.Marshal(struct {
		Deployment int64     `json:"deployment"`
		From       int       `json:"from"`
		To         int       `json:"to"`
		Services   []Service `json:"services"`
		Images     []string  `json:"images"`
	}{d.ID, d.From, d.To, v.Services, l.Images})
	return l, nil
}

// roomNeeded is what the helper checks the host has free: twice the images'
// packed size and 256 MB on the disk (as the plan says), and 64 MB of memory
// for each service's extra copy. An image the registry does not answer for
// now counts as nothing: the plan already checked it.
func (e *Engine) roomNeeded(ctx context.Context, v Version) (disk, mem int64) {
	seen := map[string]bool{}
	for _, p := range v.Images {
		if seen[p.Digest] || e.Registry == nil {
			continue
		}
		seen[p.Digest] = true
		if info, err := e.Registry.Inspect(ctx, p.Ref); err == nil {
			disk += info.Platforms[p.Platform].Size
		}
	}
	return 2*disk + 256<<20, int64(max(len(v.Services), 1)) * 64 << 20
}

// follow reads the deployment on its host until it ends or is lost for
// good (unknown with helper_gone or other_writer). A host that does not
// answer makes it unknown (no_answer) and is tried again.
func (e *Engine) follow(ctx context.Context, d Deployment) {
	var lastSave time.Time
	var lostSince time.Time
	told := d.State == StateUnknown && d.Code == CodeNoAnswer // rung before ferrybox started again
	for ctx.Err() == nil {
		rctx, cancel := context.WithTimeout(ctx, readTimeout)
		rd, err := Read(rctx, e.Runner, d.Host, d.App, d.Environment, d.ID, d.Run, 0)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if _, err := e.Store.Deployment(ctx, d.ID); errors.Is(err, ErrNotFound) {
				return // the app was forgotten
			}
			if lostSince.IsZero() {
				lostSince = e.now()
			}
			if d.State != StateUnknown {
				d.Known, d.State, d.Code, d.Error = d.State, StateUnknown, CodeNoAnswer, "The host does not answer. It goes on alone; ferrybox reads how it went when it answers."
				e.save(ctx, d)
			}
			if !told && e.now().Sub(lostSince) > 10*time.Minute {
				told = true
				e.ended(d)
			}
			sleep(ctx, cmpDur(e.Retry, 30*time.Second))
			continue
		}
		lostSince = time.Time{}
		o := Judge(d, rd)
		// Stopped, but the host's current link is not what the record says
		// (a launch whose answer was lost ran after all): it ends, and says
		// so with other_writer, which Take accepts. Planning again alone
		// would never help.
		if o.State == StateStopped && o.Host != nil && o.Host.Current != d.From {
			o.Code = CodeOtherWriter
			o.Error = fmt.Sprintf("Version %d serves on the host, not %d as ferrybox's record says. Take it as it is, or look on the host.", o.Host.Current, d.From)
		}
		now := e.now()
		d.Heard = &now
		was, wasCode := d.State, d.Code
		d.State, d.Known = o.State, o.Known
		if o.State != StateUnknown {
			d.Known = ""
		}
		d.Code, d.Error = o.Code, o.Error
		if o.Host != nil {
			d.Steps = o.Host.Steps
		}
		if IsEnd(o.State) {
			e.end(ctx, d, o.State, o.Code, o.Error)
			return
		}
		if o.State == StateUnknown {
			e.save(ctx, d)
			if was != StateUnknown || wasCode != d.Code {
				e.ended(d) // once, not again at each start of ferrybox
			}
			return
		}
		if was != d.State || now.Sub(lastSave) >= time.Second {
			e.save(ctx, d)
			lastSave = now
		}
		sleep(ctx, cmpDur(e.Poll, time.Second))
	}
}

func (e *Engine) save(ctx context.Context, d Deployment) {
	if err := e.Store.SaveDeployment(context.WithoutCancel(ctx), d); err != nil {
		e.log().Error("apps: save deployment", "id", d.ID, "err", err)
	}
	e.changed("apps.deployment", d.ID)
}

// end records an end; live moves the environment's current version.
func (e *Engine) end(ctx context.Context, d Deployment, s State, code, msg string) {
	if ctx.Err() != nil {
		return // ferrybox stops: the deployment is read again at the next start
	}
	ctx = context.WithoutCancel(ctx)
	now := e.now()
	d.State, d.Code, d.Error, d.Known = s, code, msg, ""
	if d.Ended == nil {
		d.Ended = &now
	}
	if s == StateLive {
		d.Code, d.Error = "", ""
	}
	e.save(ctx, d)
	defer e.dropMark(d.ID)
	// Only live and went_back say which version serves; stopped never
	// touched it, and broken is for a person to look at.
	if envID, err := e.Store.EnvironmentID(ctx, d.App, d.Environment); err == nil && (s == StateLive || s == StateWentBack) {
		cur := d.From
		if s == StateLive {
			cur = d.To
			if v, err := e.Store.Version(ctx, envID, d.To); err == nil {
				_ = e.Store.PlaceVersion(ctx, v.ID, d.Host)
			}
		}
		if err := e.Store.SetCurrent(ctx, envID, cur); err != nil {
			e.log().Error("apps: set current", "id", d.ID, "err", err)
		}
		// Live: the helper loaded the site of what serves now, built from
		// the record, so "not loaded yet" of an earlier change is over. Not
		// for went_back: the site put back may be from before that change.
		// A mark that came after the site was made stays (a domain checked
		// as ok during the launch), and so does one from before a restart
		// of ferrybox: the next check or "load again" loads it.
		if s == StateLive {
			if e.markIsOld(ctx, d) {
				e.proxyError(ctx, envID, "")
			}
			e.endOlderUnknown(ctx, d)
		}
	}
	e.changed("apps", 0)
	e.ended(d)
}

func (e *Engine) endWaiting(ctx context.Context, id int64, code, msg string) {
	d, err := e.Store.Deployment(ctx, id)
	if err != nil || IsEnd(d.State) || ctx.Err() != nil {
		return
	}
	now := e.now()
	d.State, d.Code, d.Error, d.Ended = StateStopped, code, msg, &now
	e.save(ctx, d)
	e.ended(d)
}

// Stop is POST …/deployments/{id}/stop: waiting, it ends as stopped; running,
// the helper is asked to stop (before the switch: stopped; during it: it
// goes back); broken, or unknown with helper_gone, a new helper brings the
// old version back.
func (e *Engine) Stop(ctx context.Context, id int64) (Deployment, error) {
	d, err := e.Store.Deployment(ctx, id)
	if err != nil {
		return Deployment{}, err
	}
	switch {
	case d.State == StateWaiting && e.queue.Remove(id):
		e.endWaiting(ctx, id, CodeByUser, "Stopped by the user.")
	case lostLaunch(d):
		// Its launch never got an answer; one still on its way is refused by
		// the host after its end time, and ferrybox sends no more. It may
		// have run: it stays unknown (no site change, no start), but a plan
		// may go on; once no launch can come, it can be taken as it is.
		e.queue.Remove(id)
		now := e.now()
		d.Known, d.Ended = StateStopped, &now
		d.Error = fmt.Sprintf("Stopped by the user: ferrybox sends it no more. A launch sent before may still reach the host until %s UTC; after that, take it as it is.",
			stoppedLostUntil(d).UTC().Format("15:04"))
		e.save(ctx, d)
		e.changed("apps", 0)
	case stoppedLost(d):
		return d, nil
	case d.State == StateBroken || d.State == StateUnknown && (d.Code == CodeHelperGone || d.Code == CodeOtherWriter):
		if d.Code == CodeOtherWriter {
			return d, fmt.Errorf("%w: another deployment wrote on the host", ErrChanged)
		}
		if busy, ok := e.queue.Busy(d.Host); ok && busy != id {
			return d, fmt.Errorf("%w (deployment %d runs on %s): try again when it ends", ErrDeploying, busy, d.Host)
		}
		// Going back from an older deployment would undo what came after.
		// Only those that may have changed the host count, as the helper
		// counts.
		ds, err := e.Store.Deployments(ctx, DeploymentFilter{App: d.App, Environment: d.Environment, Limit: 50})
		if err != nil {
			return d, err
		}
		if i := slices.IndexFunc(ds, func(x Deployment) bool { return x.ID == d.ID || launched(x) }); i < 0 || ds[i].ID != d.ID {
			return d, fmt.Errorf("%w: a newer deployment of this environment came after this one, and only the newest can go back", ErrChanged)
		}
		// "switching" is saved before the launch goes, under the lock: until
		// then the record says broken (ended), and a site change would be
		// answered, then undone by the way back's site. A launch whose answer
		// is lost may run: it stays switching, and following it asks the host
		// how it went. Only a launch refused for sure puts the record back.
		unlock := e.Locks.Lock(d.App, d.Environment)
		l, err := e.launchOf(ctx, d, true)
		if err != nil {
			unlock()
			return d, err
		}
		was := d
		d.State, d.Code, d.Error, d.Ended = StateSwitching, "", "", nil
		e.save(ctx, d)
		unlock()
		res, err := l.Start(ctx, e.Runner, d.Host)
		lost := errors.Is(err, ErrLost) || errors.Is(err, ErrNoAnswer)
		if err != nil && !lost || err == nil && !res.Started {
			e.save(ctx, was)
			if err == nil {
				err = errors.New(res.Error)
			}
			return was, err
		}
		e.queue.Running(d.Host, d.ID)
		e.mu.Lock()
		bctx := e.ctx
		e.mu.Unlock()
		if bctx == nil {
			bctx = context.WithoutCancel(ctx)
		}
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.follow(bctx, d)
			e.queue.Done(d.Host, d.ID)
			e.kick(d.Host)
		}()
	case IsEnd(d.State):
		return d, nil
	default:
		if err := AskStop(ctx, e.Runner, d.Host, d.App, d.Environment, d.ID); err != nil {
			return d, err
		}
	}
	return e.Store.Deployment(ctx, id)
}

// Take is "take it as it is" for an unknown deployment whose helper ended
// (other_writer, helper_gone): under the host's lock, with no helper of it
// running, the record takes the version the host's current link names, and
// the deployment ends as stopped, saying so.
func (e *Engine) Take(ctx context.Context, id int64) (Deployment, error) {
	v, err := e.TakeLook(ctx, id)
	if err != nil {
		return Deployment{}, err
	}
	return e.TakeAs(ctx, id, v)
}

// takeable gives d and its EnvOp when d can be taken as it is.
func (e *Engine) takeable(ctx context.Context, id int64) (Deployment, EnvOp, error) {
	d, err := e.Store.Deployment(ctx, id)
	if err != nil {
		return Deployment{}, EnvOp{}, err
	}
	// Unknown after its helper ended, a lost launch the user stopped, or
	// stopped because the host serves another version than the record says.
	if !(d.State == StateUnknown && (d.Code == CodeOtherWriter || d.Code == CodeHelperGone) || stoppedLost(d) || d.State == StateStopped && d.Code == CodeOtherWriter) {
		return d, EnvOp{}, fmt.Errorf("%w: only a deployment that is unknown after its helper ended, or that found another version serving, can be taken as it is", ErrChanged)
	}
	if stoppedLost(d) && e.now().Before(stoppedLostUntil(d)) {
		return d, EnvOp{}, fmt.Errorf("%w: a launch sent before may still reach the host until %s UTC; take it after that", ErrDeploying, stoppedLostUntil(d).UTC().Format("15:04"))
	}
	if busy, ok := e.queue.Busy(d.Host); ok {
		return d, EnvOp{}, fmt.Errorf("%w (deployment %d runs on %s)", ErrDeploying, busy, d.Host)
	}
	owner, err := e.Store.Owner(ctx, e.OwnerName)
	if err != nil {
		return d, EnvOp{}, err
	}
	return d, EnvOp{App: d.App, Environment: d.Environment, Owner: owner, Units: []string{Unit(d.ID, d.Run, false), Unit(d.ID, d.Run, true)}}, nil
}

// TakeLook says which version runs on the host for an unknown deployment:
// what Take would record, for the user to see before the yes. Two versions
// at once, or one ferrybox has no record of, can't be taken.
func (e *Engine) TakeLook(ctx context.Context, id int64) (int, error) {
	d, op, err := e.takeable(ctx, id)
	if err != nil {
		return 0, err
	}
	vs, err := op.Running(ctx, e.Runner, d.Host)
	if err != nil {
		return 0, err
	}
	if len(vs) > 1 {
		return 0, fmt.Errorf("%w: versions %s run at once on %s: stop the environment first, then take it", ErrChanged, strings.Trim(fmt.Sprint(vs), "[]"), d.Host)
	}
	if len(vs) == 0 {
		return 0, nil
	}
	envID, err := e.Store.EnvironmentID(ctx, d.App, d.Environment)
	if err != nil {
		return 0, err
	}
	if _, err := e.Store.Version(ctx, envID, vs[0]); err != nil {
		return 0, fmt.Errorf("%w: the host runs version %d, which ferrybox has no record of: look on the host", ErrChanged, vs[0])
	}
	return vs[0], nil
}

// TakeAs is "take it as it is" once the user saw that version v runs (0:
// none): under the host's lock, with no helper of it running and still v
// running, the host's current link and the record name v, and the
// deployment ends as stopped, saying so.
func (e *Engine) TakeAs(ctx context.Context, id int64, v int) (Deployment, error) {
	d, op, err := e.takeable(ctx, id)
	if err != nil {
		return d, err
	}
	envID, err := e.Store.EnvironmentID(ctx, d.App, d.Environment)
	if err != nil {
		return d, err
	}
	// Caddy's site goes with it: the one of the version that runs, from the
	// record; none when nothing runs (or no site can be made).
	unlock := e.Locks.Lock(d.App, d.Environment)
	defer unlock()
	var site []byte
	var siteErr error
	before, _ := e.Store.Environment(ctx, d.App, d.Environment) // its mark, as in keepMark
	if v > 0 && e.Site != nil {
		fv, err := e.Store.Version(ctx, envID, v)
		if err != nil {
			return d, err
		}
		site, siteErr = e.Site(ctx, d.App, d.Environment, fv)
	}
	loaded, err := op.Adopt(ctx, e.Runner, d.Host, v, site, siteErr == nil)
	if err != nil {
		return d, err
	}
	if err := e.Store.SetCurrent(ctx, envID, v); err != nil {
		return d, err
	}
	msg := fmt.Sprintf("Taken as it is: version %d runs on the host, and is the current one now.", v)
	if v == 0 {
		msg = "Taken as it is: no version of it runs on the host."
	}
	switch {
	case siteErr != nil:
		e.proxyError(ctx, envID, "Caddy's site could not be made after the take: "+siteErr.Error())
		msg += " Caddy's site was not loaded: load it again."
	case !loaded:
		e.proxyError(ctx, envID, "Caddy did not take the site after the take. Load it again.")
		msg += " Caddy's site was not loaded: load it again."
	default:
		if now, err := e.Store.Environment(ctx, d.App, d.Environment); err == nil && now.ProxyError == before.ProxyError {
			e.proxyError(ctx, envID, "")
		}
	}
	e.end(ctx, d, StateStopped, CodeByUser, msg)
	return e.Store.Deployment(ctx, id)
}

// Forget removes an app from the record only, for a host that is gone: its
// deployments leave the queue (one being followed stops when its record is
// gone), then the record and its secrets go. What is on the host stays.
func (e *Engine) Forget(ctx context.Context, app string) error {
	ds, err := e.Store.Deployments(ctx, DeploymentFilter{App: app, Limit: MaxLimit})
	if err != nil {
		return err
	}
	for _, d := range ds {
		if !IsEnd(d.State) {
			e.queue.Remove(d.ID)
		}
	}
	return e.Store.DeleteApp(ctx, app)
}

// endOlderUnknown ends the environment's unknown deployments older than d,
// which went live: the helper refuses a launch of theirs once d began, and
// what they did on the host came before d. So nothing stays blocked.
func (e *Engine) endOlderUnknown(ctx context.Context, d Deployment) {
	ds, err := e.Store.Deployments(ctx, DeploymentFilter{App: d.App, Environment: d.Environment, Limit: MaxLimit})
	if err != nil {
		e.log().Error("apps: older deployments", "id", d.ID, "err", err)
		return
	}
	for _, x := range ds {
		if x.ID < d.ID && x.State == StateUnknown {
			e.queue.Remove(x.ID)
			e.end(ctx, x, StateStopped, CodeReplaced, fmt.Sprintf("Deployment %d went live after this one: whatever this one did on the host came before it, and it ends here.", d.ID))
		}
	}
}

// keepMark remembers the environment's "not loaded yet" as it is before d's
// site is made. Only the first of a launch that is sent again: the host may
// have taken that one.
func (e *Engine) keepMark(ctx context.Context, d Deployment) {
	env, err := e.Store.Environment(ctx, d.App, d.Environment)
	if err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.marks == nil {
		e.marks = map[int64]string{}
	}
	if _, ok := e.marks[d.ID]; !ok {
		e.marks[d.ID] = env.ProxyError
	}
}

// markIsOld: the environment's mark is the one from before d's site was made.
func (e *Engine) markIsOld(ctx context.Context, d Deployment) bool {
	env, err := e.Store.Environment(ctx, d.App, d.Environment)
	if err != nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	m, ok := e.marks[d.ID]
	return ok && m == env.ProxyError
}

func (e *Engine) dropMark(id int64) {
	e.mu.Lock()
	delete(e.marks, id)
	e.mu.Unlock()
}

// proxyError sets the environment's "not loaded yet" ("" clears it), when
// the store keeps one.
func (e *Engine) proxyError(ctx context.Context, envID int64, msg string) {
	if ps, ok := e.Store.(interface {
		SetProxyError(ctx context.Context, environment int64, msg string) error
	}); ok {
		if err := ps.SetProxyError(context.WithoutCancel(ctx), envID, msg); err != nil {
			e.log().Error("apps: proxy error", "environment", envID, "err", err)
		}
	}
}

func (e *Engine) changed(kind string, id int64) {
	if e.Events != nil {
		e.Events.Changed(kind, id)
	}
}

func (e *Engine) ended(d Deployment) {
	if e.Events != nil {
		e.Events.Ended(d)
	}
}

func cmpDur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
