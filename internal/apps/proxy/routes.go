package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Service is part 5 in the daemon: the hosts and domains routes, on the
// apps store, and a look at certificates every few hours.
type Service struct {
	// Apps is the apps record: *apps.Daemon.
	Apps Record
	// Setup installs Docker when a host has none (server setup).
	Setup SetupService
	// Unlocked: the dashboard password was typed (webterm); site passwords
	// come in only then.
	Unlocked func(r *http.Request) bool
	// SSHHosts are the hosts of the ssh configuration, for the hosts list.
	SSHHosts func() []string
	// Run, Resolver: nil is ssh with the user's configuration, and the
	// system's resolver. Tests give fakes.
	Run      Runner
	Resolver Resolver
	Dial     func(ctx context.Context, network, address string) (net.Conn, error)
	// Addresses are the public addresses ferrybox reaches a host by: its ssh
	// HostName, resolved; none through a jump host or a proxy command. The
	// host's own public addresses, and one typed on its page, are added.
	Addresses func(ctx context.Context, host string) ([]netip.Addr, error)
	// Internal: Caddy's own authority for every site (tests, private
	// networks).
	Internal bool
	// CertEvery is how often certificates are read; 0 is 6 hours, <0 never.
	CertEvery time.Duration
	Now       func() time.Time

	ctx    context.Context
	hosts  *Hosts
	caddy  *Caddy
	tokens confirm.Tokens
	mu     sync.Mutex
	// Loads per environment ("app/env"): gen counts builds, applied is the
	// newest build the host has, pending are changes under way that every
	// build includes. A failed load is in the record (ProxyError: "not
	// loaded yet").
	gen     map[string]int
	applied map[string]int
	pending map[string]map[int]func(*apps.Site)
}

// Record is what the service needs of the apps daemon.
type Record interface {
	Store() *apps.Store
	Changed(kind string, id int64)
}

// OwnerName is this installation's name in owner files, as the engine has
// it.
var OwnerName = "ferrybox on " + thisComputer()

func thisComputer() string {
	if n, err := os.Hostname(); err == nil && n != "" {
		return clean(n, 60)
	}
	return "this computer"
}

func (s *Service) Name() string { return "apps-proxy" }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Start sets up the parts and the look at certificates.
func (s *Service) Start(ctx context.Context, _ daemon.Host) (func(context.Context) error, error) {
	s.setup(ctx)
	if s.CertEvery >= 0 {
		every := s.CertEvery
		if every == 0 {
			every = 6 * time.Hour
		}
		go func() {
			// The first look soon after a start, not a whole period later.
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(time.Minute, every)):
				s.refreshCerts(ctx)
			}
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.refreshCerts(ctx)
				}
			}
		}()
	}
	return nil, nil
}

func (s *Service) setup(ctx context.Context) {
	s.ctx = ctx
	if s.Run == nil {
		s.Run = SSH{Remote: keys.Remote{Args: []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}}}
	}
	if s.Resolver == nil {
		s.Resolver = net.DefaultResolver
	}
	s.gen, s.applied = map[string]int{}, map[string]int{}
	s.pending = map[string]map[int]func(*apps.Site){}
	owner := func(ctx context.Context) (apps.Owner, error) { return s.Apps.Store().Owner(ctx, OwnerName) }
	s.caddy = &Caddy{Run: s.Run, Owner: owner, Password: s.password, Addresses: s.Addresses, Served: s.served,
		Checker: &Checker{Resolver: s.Resolver, Dial: s.Dial}, Now: s.Now}
	s.hosts = &Hosts{Run: s.Run, Owner: owner, Tokens: &s.tokens, Options: Options{Internal: s.Internal}, Now: s.Now,
		Apps: s.appsOn, Done: s.jobDone, Changed: func() { s.Apps.Changed(apps.ChangeHosts, 0) }}
	if s.Setup != nil {
		s.hosts.Docker = ServerSetupDocker{Setup: s.Setup}
	}
	if d, ok := s.Apps.(interface {
		UseCaddy(apps.SiteMaker, apps.DomainChecker)
	}); ok {
		d.UseCaddy(s.deploymentSite, s.planDomains)
	}
}

// deploymentSite is the site file a deployment takes to the host: the
// environment's domains, to the containers of v, the version going live.
// nil when the environment has no domain.
func (s *Service) deploymentSite(ctx context.Context, app, env string, v apps.Version) ([]byte, error) {
	e, err := s.Apps.Store().Environment(ctx, app, env)
	if err != nil {
		return nil, err
	}
	if len(e.Domains) == 0 {
		return nil, nil
	}
	host := hostOf(e)
	for i, d := range e.Domains {
		// A domain never checked is checked now, and so is one whose check
		// was not good in a new app's plan (the record may be there by now).
		// The check is kept, so it serves from its first version.
		if !d.HTTP && (d.DNS.Checked.IsZero() || e.Current == 0 && d.DNS.State != CheckOK) {
			d.DNS = s.check(ctx, host, d)
			if err := s.Apps.Store().SetDomainCheck(ctx, d.Name, d.DNS); err != nil {
				return nil, err
			}
			e.Domains[i] = d
		}
	}
	// A change on its way to Caddy (a password being loaded) is the
	// record's only once Caddy has it: the deployment takes it too, or its
	// switch would undo it.
	site := s.siteOf(app, e, v)
	key := app + "/" + env
	s.mu.Lock()
	for _, k := range slices.Sorted(maps.Keys(s.pending[key])) {
		s.pending[key][k](&site)
	}
	s.mu.Unlock()
	_, content, err := s.caddy.SiteFile(ctx, site)
	return content, err
}

// planDomains checks a new app's domains for its plan: the host takes apps,
// names, redirects and services, then DNS for the plan to show. The app keeps
// that check; the first deployment checks again what was not good.
func (s *Service) planDomains(ctx context.Context, host string, ds []apps.Domain, web []string) ([]apps.Domain, error) {
	if h, err := s.Apps.Store().Host(ctx, host); err != nil || !h.On {
		return nil, ErrNoProxy
	}
	in := make([]Domain, 0, len(ds))
	for _, d := range ds {
		in = append(in, Domain{Name: d.Name, Service: d.Service, RedirectTo: d.RedirectTo, HTTP: d.HTTP})
	}
	checked, err := CheckDomains(in, web)
	if err != nil {
		return nil, err
	}
	out := make([]apps.Domain, 0, len(checked))
	for _, c := range checked {
		d := apps.Domain{Name: c.Name, Service: c.Service, RedirectTo: c.RedirectTo, HTTP: c.HTTP}
		if _, _, err := s.Apps.Store().DomainID(ctx, d.Name); err == nil {
			return nil, fmt.Errorf("%w: %s is used by another app", apps.ErrTaken, d.Name)
		}
		d.DNS = s.check(ctx, host, d)
		out = append(out, d)
	}
	return out, nil
}

// Routes of part 5 (apps-api.md section 1). All on HTTP behind the
// dashboard session; the site password only on an unlocked page.
func (s *Service) Routes() []api.Route {
	const E = "/v1/apps/{app}/environments/{env}"
	return []api.Route{
		{Pattern: "GET /v1/apps/hosts", Handler: http.HandlerFunc(s.listHosts)},
		{Pattern: "POST /v1/apps/hosts/{host}/check", Handler: http.HandlerFunc(s.checkHost)},
		{Pattern: "POST /v1/apps/hosts/{host}/look", Handler: http.HandlerFunc(s.lookHost)},
		{Pattern: "POST /v1/apps/hosts/{host}/on", Handler: http.HandlerFunc(s.hostOn)},
		{Pattern: "DELETE /v1/apps/hosts/{host}", Handler: http.HandlerFunc(s.hostOff)},
		{Pattern: "PUT /v1/apps/hosts/{host}/address", Handler: http.HandlerFunc(s.setAddress)},
		{Pattern: "GET /v1/apps/domains", Handler: http.HandlerFunc(s.listDomains)},
		{Pattern: "POST " + E + "/domains", Handler: http.HandlerFunc(s.addDomain)},
		{Pattern: "POST " + E + "/domains/{name}/check", Handler: http.HandlerFunc(s.recheck)},
		{Pattern: "POST " + E + "/domains/load", Handler: http.HandlerFunc(s.loadAgain)},
		{Pattern: "PUT " + E + "/domains/{name}/password", Handler: http.HandlerFunc(s.setPassword)},
		{Pattern: "DELETE " + E + "/domains/{name}", Handler: http.HandlerFunc(s.deleteDomain)},
	}
}

// ---- answers

type errorAnswer struct {
	Error   string     `json:"error"`
	Code    string     `json:"code"`
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
}

// fail answers an error: kind is the machine word (always one), msg a
// sentence for people.
func fail(w http.ResponseWriter, code int, kind, msg string) {
	if kind == "" {
		kind = "failed"
	}
	apps.WriteJSON(w, code, errorAnswer{Error: apps.Sentence(msg), Code: kind})
}

func (s *Service) answerErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, apps.ErrNotFound):
		fail(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, apps.ErrDeploying):
		fail(w, http.StatusConflict, "deploying", err.Error())
	case errors.Is(err, apps.ErrTaken):
		fail(w, http.StatusConflict, "taken", err.Error())
	case errors.Is(err, ErrBadName), errors.Is(err, apps.ErrBadName), errors.Is(err, ErrBadHost):
		fail(w, http.StatusBadRequest, "bad", err.Error())
	case errors.Is(err, ErrRunning), errors.Is(err, ErrBusy):
		fail(w, http.StatusConflict, "busy", err.Error())
	case errors.Is(err, ErrNoProxy), errors.Is(err, ErrStopped):
		fail(w, http.StatusConflict, "no_proxy", err.Error())
	case errors.Is(err, ErrRefused):
		fail(w, http.StatusUnprocessableEntity, "refused", err.Error())
	default:
		fail(w, http.StatusBadGateway, "", clean(err.Error(), 400))
	}
}

func readBody(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%w: the body is not the JSON this route takes", ErrBadName)
	}
	return nil
}

// ---- hosts

// HostRow is one host in GET /v1/apps/hosts: the record, and its running or
// last job since ferrybox started.
type HostRow struct {
	apps.Host
	// Unreachable says, as a sentence, that a host in use for apps did not
	// answer the last look; "" when it did, or none has ended yet.
	Unreachable string `json:"unreachable,omitempty"`
	Job         *Job   `json:"job,omitempty"`
}

// looker is what *apps.Daemon knows of whether hosts answer.
type looker interface {
	HostAway(host string) string
	LookAt(ctx context.Context, host string) string
}

// lookHost is "Try again": it looks at the host now and answers its row.
func (s *Service) lookHost(w http.ResponseWriter, r *http.Request) {
	h, err := s.Apps.Store().Host(r.Context(), r.PathValue("host"))
	if err != nil {
		s.answerErr(w, err)
		return
	}
	if !h.On {
		fail(w, http.StatusConflict, "no_proxy", ErrNoProxy.Error())
		return
	}
	row := HostRow{Host: h, Job: s.hosts.JobOf(h.Host)}
	if l, ok := s.Apps.(looker); ok {
		row.Unreachable = l.LookAt(r.Context(), h.Host)
	}
	apps.WriteJSON(w, http.StatusOK, row)
}

func (s *Service) listHosts(w http.ResponseWriter, r *http.Request) {
	list, err := s.Apps.Store().Hosts(r.Context())
	if err != nil {
		s.answerErr(w, err)
		return
	}
	rows := []HostRow{}
	seen := map[string]bool{}
	for _, h := range list {
		seen[h.Host] = true
		row := HostRow{Host: h, Job: s.hosts.JobOf(h.Host)}
		// Only hosts in use: ferrybox leaves the others alone.
		if l, ok := s.Apps.(looker); ok && h.On {
			row.Unreachable = l.HostAway(h.Host)
		}
		rows = append(rows, row)
	}
	if s.SSHHosts != nil {
		for _, name := range s.SSHHosts() {
			if !seen[name] && hostPattern.MatchString(name) {
				seen[name] = true
				rows = append(rows, HostRow{Host: apps.Host{Host: name}, Job: s.hosts.JobOf(name)})
			}
		}
	}
	slices.SortFunc(rows, func(a, b HostRow) int {
		if a.Host.Host < b.Host.Host {
			return -1
		}
		if a.Host.Host > b.Host.Host {
			return 1
		}
		return 0
	})
	apps.WriteJSON(w, http.StatusOK, struct {
		Hosts []HostRow `json:"hosts"`
	}{rows})
}

// HostCheck is the answer of POST /v1/apps/hosts/{host}/check (apps-api.md
// section 10): what was found, what will be done, and the token in this 200.
type HostCheck struct {
	Host    string      `json:"host"`
	Action  string      `json:"action"`
	Checks  []CheckItem `json:"checks"`
	Will    []string    `json:"will"`
	Notes   []string    `json:"notes,omitempty"`
	Refused string      `json:"refused,omitempty"`
	Confirm string      `json:"confirm,omitempty"`
	Expires *time.Time  `json:"expires,omitempty"`
}

// CheckItem is one thing found: Ok is true, false, or "fix" (ferrybox does
// it in the job).
type CheckItem struct {
	Name   string `json:"name"`
	Ok     any    `json:"ok"`
	Detail string `json:"detail"`
}

func hostCheck(p HostPlan) HostCheck {
	l := p.Look
	c := HostCheck{Host: p.Host, Action: p.Action, Notes: p.Notes, Refused: p.Refused, Confirm: p.Confirm, Expires: p.Expires, Will: []string{}}
	owner := CheckItem{Name: "owner", Ok: true, Detail: "No other ferrybox manages this host"}
	switch {
	case l.Owner != nil && !l.Ours:
		owner.Ok, owner.Detail = false, "Managed by another ferrybox: "+l.Owner.Name
	case l.Ours:
		owner.Detail = "This ferrybox manages this host"
	}
	ports := CheckItem{Name: "ports", Ok: true, Detail: "Ports 80 and 443 are free for Caddy"}
	if len(l.Holders) > 0 {
		ports.Ok, ports.Detail = false, l.Holders[0]
	} else if l.CaddyOurs {
		ports.Detail = "ferrybox's Caddy has ports 80 and 443"
	}
	docker := CheckItem{Name: "docker", Ok: true, Detail: "Docker " + l.Docker}
	if l.Docker == "" {
		docker.Ok, docker.Detail = "fix", "Docker is not installed; server setup installs it"
	}
	caddy := CheckItem{Name: "caddy", Ok: true, Detail: "ferrybox's Caddy runs"}
	switch {
	case l.Caddy != "" && !l.CaddyOurs:
		caddy.Ok, caddy.Detail = false, "A container named "+apps.CaddyName+" is not ferrybox's"
	case l.Caddy != "running" || !l.CaddyOurs:
		caddy.Ok, caddy.Detail = "fix", "Caddy is started in the job"
	}
	system := CheckItem{Name: "system", Ok: true, Detail: string(l.Platform) + ", systemd"}
	if !l.Systemd || !l.Tools || l.Platform == "" {
		system.Ok, system.Detail = false, "Needs systemd, flock and tar on amd64 or arm64"
	}
	c.Checks = []CheckItem{owner, ports, docker, caddy, system}
	if p.Action == "off" {
		c.Checks = []CheckItem{owner}
	}
	for _, st := range p.Steps {
		if !st.Done {
			c.Will = append(c.Will, st.Text)
		}
	}
	return c
}

func (s *Service) checkHost(w http.ResponseWriter, r *http.Request) {
	p, err := s.hosts.Plan(r.Context(), r.PathValue("host"))
	if err != nil {
		s.answerErr(w, err)
		return
	}
	apps.WriteJSON(w, http.StatusOK, hostCheck(p))
}

func (s *Service) hostOn(w http.ResponseWriter, r *http.Request) {
	j, again, err := s.hosts.On(r.Context(), s.ctx, r.PathValue("host"), r.URL.Query().Get("confirm"))
	s.jobAnswer(w, j, again, err)
}

func (s *Service) hostOff(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("confirm")
	if token == "" {
		token = "-" // a missing token gets the plan with a new one, as a wrong one does
	}
	j, again, err := s.hosts.Off(r.Context(), s.ctx, r.PathValue("host"), token)
	s.jobAnswer(w, j, again, err)
}

func (s *Service) jobAnswer(w http.ResponseWriter, j *Job, again *HostPlan, err error) {
	switch {
	case err != nil:
		s.answerErr(w, err)
	case again != nil:
		// The token was not good for what would happen now: the plan as it
		// is, with a new token (none when refused).
		c := hostCheck(*again)
		apps.WriteJSON(w, http.StatusConflict, struct {
			Error string `json:"error"`
			Code  string `json:"code"`
			HostCheck
		}{"Read what will be done, then confirm it.", "confirm_needed", c})
	default:
		apps.WriteJSON(w, http.StatusAccepted, j)
	}
}

func (s *Service) appsOn(ctx context.Context, host string) (int, error) {
	h, err := s.Apps.Store().Host(ctx, host)
	if errors.Is(err, apps.ErrNotFound) {
		list, err := s.Apps.Store().Apps(ctx, host)
		return len(list), err
	}
	return h.Apps, err
}

func (s *Service) jobDone(ctx context.Context, j Job) {
	if j.State != JobDone {
		return
	}
	h := apps.Host{Host: j.Host, On: j.Action == "on", Platform: j.Platform, Proxy: j.Proxy}
	if err := s.Apps.Store().SaveHost(ctx, h); err != nil {
		// The job is done on the host; the record says so at the next look.
		_ = err
	}
}

// ---- domains

// DomainRow is a domain in GET /v1/apps/domains.
type DomainRow struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	Host        string `json:"host"`
	apps.Domain
	Advice string `json:"advice,omitempty"`
	// NotLoaded: the last change of the environment did not reach Caddy
	// (why); the host serves an older site until it is loaded again.
	NotLoaded string `json:"not_loaded,omitempty"`
}

// served: the domain's check was ok once, so Caddy keeps serving it
// whatever a later check says (a DNS timeout, a restart); only removing it
// ends that.
func (s *Service) served(ctx context.Context, domain string) (bool, error) {
	_, once, err := s.Apps.Store().DomainCheck(ctx, domain)
	return once, err
}

func (s *Service) listDomains(w http.ResponseWriter, r *http.Request) {
	list, err := s.Apps.Store().Apps(r.Context(), "")
	if err != nil {
		s.answerErr(w, err)
		return
	}
	rows := []DomainRow{}
	for _, a := range list {
		for _, e := range a.Environments {
			notLoaded := ""
			if len(e.Domains) > 0 {
				if full, err := s.Apps.Store().Environment(r.Context(), a.Name, e.Name); err == nil {
					notLoaded = full.ProxyError
				}
			}
			for _, d := range e.Domains {
				rows = append(rows, DomainRow{App: a.Name, Environment: e.Name, Host: hostOf(e), Domain: d, Advice: advice(d), NotLoaded: notLoaded})
			}
		}
	}
	apps.WriteJSON(w, http.StatusOK, struct {
		Domains []DomainRow `json:"domains"`
	}{rows})
}

func hostOf(e apps.Environment) string {
	if len(e.Hosts) == 1 {
		return e.Hosts[0].Host
	}
	return ""
}

func advice(d apps.Domain) string {
	if d.RedirectTo != "" && d.DNS.State == "" {
		return ""
	}
	return Advice(d.DNS)
}

// env is the environment of the route, with its app.
func (s *Service) env(r *http.Request) (apps.App, apps.Environment, error) {
	a, err := s.Apps.Store().App(r.Context(), r.PathValue("app"))
	if err != nil {
		return apps.App{}, apps.Environment{}, err
	}
	for _, e := range a.Environments {
		if e.Name == r.PathValue("env") {
			return a, e, nil
		}
	}
	return apps.App{}, apps.Environment{}, fmt.Errorf("%w: environment %q", apps.ErrNotFound, clean(r.PathValue("env"), 40))
}

// deploying: a deployment of the environment has not ended, any of them,
// not only the newest (unknown counts: it may still run on the host).
func (s *Service) deploying(ctx context.Context, a apps.App, e apps.Environment) error {
	list, err := s.Apps.Store().Deployments(ctx, apps.DeploymentFilter{App: a.Name, Environment: e.Name, Limit: apps.MaxLimit})
	if err != nil {
		return err
	}
	for _, d := range list {
		if !apps.IsEnd(d.State) {
			return fmt.Errorf("%w (deployment %d): domains can change when it has ended", apps.ErrDeploying, d.ID)
		}
	}
	return nil
}

// quiet holds the environment (the daemon's lock, which a deployment takes
// to be made and to build its launch) and checks that no deployment of it
// runs; the unlock is for when the change is loaded. On an error nothing
// is held.
func (s *Service) quiet(ctx context.Context, a apps.App, e apps.Environment) (unlock func(), err error) {
	unlock = func() {}
	if l, ok := s.Apps.(interface {
		LockEnvironment(app, env string, wait time.Duration) (func(), bool)
	}); ok {
		// A deployment being made or launched holds it: that is "deploying"
		// too (and its launch may call back here, so never wait for long).
		var got bool
		if unlock, got = l.LockEnvironment(a.Name, e.Name, 3*time.Second); !got {
			return nil, fmt.Errorf("%w: a deployment of it is starting; domains can change when it has ended", apps.ErrDeploying)
		}
	}
	if err := s.deploying(ctx, a, e); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// DomainRequest is the body of POST E/domains.
type DomainRequest struct {
	Name       string `json:"name"`
	Service    string `json:"service,omitempty"`
	RedirectTo string `json:"redirect_to,omitempty"`
	HTTP       bool   `json:"http,omitempty"`
}

func webServices(a apps.App) []string {
	var out []string
	for _, svc := range a.Services {
		if svc.Kind == apps.KindWeb {
			out = append(out, svc.Name)
		}
	}
	return out
}

func (s *Service) addDomain(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req DomainRequest
	if err := readBody(r, &req); err != nil {
		s.answerErr(w, err)
		return
	}
	a, e, err := s.env(r)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	if err := s.deploying(ctx, a, e); err != nil {
		s.answerErr(w, err)
		return
	}
	host := hostOf(e)
	if h, err := s.Apps.Store().Host(ctx, host); err != nil || !h.On {
		fail(w, http.StatusConflict, "no_proxy", ErrNoProxy.Error())
		return
	}
	// The new one with those there, checked together: names, redirects
	// within the environment, services.
	all := []Domain{}
	for _, d := range e.Domains {
		all = append(all, Domain{Name: d.Name, Service: d.Service, RedirectTo: d.RedirectTo, HTTP: d.HTTP})
	}
	all = append(all, Domain{Name: req.Name, Service: req.Service, RedirectTo: req.RedirectTo, HTTP: req.HTTP})
	checked, err := CheckDomains(all, webServices(a))
	if err != nil {
		s.answerErr(w, err)
		return
	}
	nd := checked[len(checked)-1]
	d := apps.Domain{Name: nd.Name, Service: nd.Service, RedirectTo: nd.RedirectTo, HTTP: nd.HTTP}
	d.DNS = s.check(ctx, host, d)
	// The check takes seconds: a deployment may have started meanwhile, and
	// its switch writes the site file with what the record has.
	unlock, err := s.quiet(ctx, a, e)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	defer unlock()
	if _, err := s.Apps.Store().AddDomain(ctx, e.ID, d); err != nil {
		s.answerErr(w, err)
		return
	}
	s.Apps.Changed(apps.ChangeDomains, 0)
	if err := s.reload(ctx, a.Name, e.Name, nil); err != nil {
		s.answerErr(w, err)
		return
	}
	apps.WriteJSON(w, http.StatusCreated, DomainRow{App: a.Name, Environment: e.Name, Host: host, Domain: d, Advice: advice(d)})
}

// check runs the DNS and port check.
func (s *Service) check(ctx context.Context, host string, d apps.Domain) apps.DomainCheck {
	dc, err := s.caddy.CheckDomain(ctx, apps.HostRef{Host: host}, d.Name, d.HTTP)
	if err != nil && dc.State == "" {
		dc = apps.DomainCheck{State: CheckUnchecked, Checked: s.now().UTC()}
	}
	return dc
}

func (s *Service) domainOf(r *http.Request) (apps.App, apps.Environment, apps.Domain, error) {
	a, e, err := s.env(r)
	if err != nil {
		return a, e, apps.Domain{}, err
	}
	for _, d := range e.Domains {
		if d.Name == r.PathValue("name") {
			return a, e, d, nil
		}
	}
	return a, e, apps.Domain{}, fmt.Errorf("%w: domain %q in this environment", apps.ErrNotFound, clean(r.PathValue("name"), 260))
}

func (s *Service) recheck(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, e, d, err := s.domainOf(r)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	served, err := s.served(ctx, d.Name)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	d.DNS = s.check(ctx, hostOf(e), d)
	if err := s.Apps.Store().SetDomainCheck(ctx, d.Name, d.DNS); err != nil {
		s.answerErr(w, err)
		return
	}
	s.Apps.Changed(apps.ChangeDomains, 0)
	row := DomainRow{App: a.Name, Environment: e.Name, Host: hostOf(e), Domain: d, Advice: advice(d)}
	full, err := s.Apps.Store().Environment(ctx, a.Name, e.Name)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	row.NotLoaded = full.ProxyError
	// The first ok goes into Caddy's config now (a domain once served never
	// goes out of it by a check); so does one still not loaded.
	if !d.HTTP && d.DNS.State == CheckOK && (!served || full.ProxyError != "") {
		unlock, err := s.quiet(ctx, a, e)
		if err != nil {
			// A deployment is starting: it stays "not loaded", and the next
			// check (or "load again") loads it.
			msg := d.Name + " checks out, but was not loaded yet: " + err.Error() + ". Check it again, or load again."
			if err := s.Apps.Store().SetProxyError(ctx, full.ID, clean(msg, 300)); err != nil {
				s.answerErr(w, err)
				return
			}
			s.Apps.Changed(apps.ChangeDomains, 0)
			row.NotLoaded = msg
		} else {
			err := s.reload(ctx, a.Name, e.Name, nil)
			unlock()
			if err != nil {
				s.answerErr(w, err)
				return
			}
			row.NotLoaded = ""
		}
	}
	apps.WriteJSON(w, http.StatusOK, row)
}

// PasswordRequest is the body of PUT E/domains/{name}/password. An empty
// password takes the password away.
type PasswordRequest struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func (s *Service) setPassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if api.ViaHTTP(ctx) && (s.Unlocked == nil || !s.Unlocked(r)) {
		fail(w, http.StatusLocked, "locked", "type the dashboard password first")
		return
	}
	var req PasswordRequest
	if err := readBody(r, &req); err != nil {
		s.answerErr(w, err)
		return
	}
	a, e, d, err := s.domainOf(r)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	if d.RedirectTo != "" {
		fail(w, http.StatusBadRequest, "bad", "this domain sends visitors on: put the password on "+d.RedirectTo)
		return
	}
	unlock, err := s.quiet(ctx, a, e)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	defer unlock()
	var p Password
	if req.Password != "" {
		if req.User == "" {
			req.User = a.Name // the screens say so (T-116 should 15)
		}
		if p, err = NewPassword(req.User, req.Password); err != nil {
			s.answerErr(w, err)
			return
		}
	}
	id, _, err := s.Apps.Store().DomainID(ctx, d.Name)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	inst, err := s.Apps.Store().Installation(ctx)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	secretID := apps.AuthSecretID(inst, id)
	// The secret store, never inside a transaction of the database. The
	// record says "on" only once Caddy has the password; until then a
	// failed load leaves it as it was.
	sec := s.Apps.Store().Secrets
	on := req.Password != ""
	if on {
		b, _ := json.Marshal(p)
		if err := sec.Delete(secretID); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			s.answerErr(w, err)
			return
		}
		if err := sec.Put(secretID, b); err != nil {
			s.answerErr(w, err)
			return
		}
	}
	name := d.Name
	err = s.reload(ctx, a.Name, e.Name, func(site *apps.Site) {
		for i := range site.Domains {
			if site.Domains[i].Name == name {
				site.Domains[i].Password = on
			}
		}
	})
	if err != nil {
		if on && !d.Password {
			sec.Delete(secretID) // never there without the record saying so
		}
		s.answerErr(w, err)
		return
	}
	if err := s.Apps.Store().SetDomainPassword(ctx, d.Name, on); err != nil {
		s.answerErr(w, err)
		return
	}
	if !on {
		if err := sec.Delete(secretID); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			s.answerErr(w, err)
			return
		}
	}
	s.Apps.Changed(apps.ChangeDomains, 0)
	d.Password = on
	w.Header().Set("Cache-Control", "no-store")
	apps.WriteJSON(w, http.StatusOK, DomainRow{App: a.Name, Environment: e.Name, Host: hostOf(e), Domain: d})
}

func (s *Service) deleteDomain(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, e, d, err := s.domainOf(r)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	unlock, err := s.quiet(ctx, a, e)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	defer unlock()
	target := fmt.Sprintf("apps-domain-remove %q %q %q", a.Name, e.Name, d.Name)
	if ok, _ := s.tokens.Take(s.now(), r.URL.Query().Get("confirm"), target); !ok {
		t, exp := s.tokens.Issue(s.now(), target)
		apps.WriteJSON(w, http.StatusConflict, errorAnswer{Error: "Remove " + d.Name + "? Caddy stops serving it.", Code: "confirm_needed", Confirm: t, Expires: &exp})
		return
	}
	for _, o := range e.Domains {
		if o.RedirectTo == d.Name {
			fail(w, http.StatusConflict, "in_use", o.Name+" sends visitors to "+d.Name+": remove that first")
			return
		}
	}
	// Caddy first: the record keeps the domain until Caddy no longer serves
	// it, so a failed load can be tried again.
	name := d.Name
	err = s.reload(ctx, a.Name, e.Name, func(site *apps.Site) {
		site.Domains = slices.DeleteFunc(site.Domains, func(d apps.Domain) bool { return d.Name == name })
	})
	if err != nil {
		s.answerErr(w, err)
		return
	}
	// Nothing serves (no current version), but a site file may be on the
	// host: a first deployment that went back, a take with nothing running.
	// Then the record has no site to build, and the file goes.
	if e.Current == 0 && len(e.Hosts) > 0 {
		if err := s.caddy.Load(ctx, apps.HostRef{Host: hostOf(e)}, map[string][]byte{a.Name + "." + e.Name + ".caddy": nil}); err != nil && !errors.Is(err, ErrNoProxy) {
			s.answerErr(w, err)
			return
		}
	}
	if err := s.Apps.Store().DeleteDomain(ctx, d.Name); err != nil {
		s.answerErr(w, err)
		return
	}
	s.Apps.Changed(apps.ChangeDomains, 0)
	w.WriteHeader(http.StatusNoContent)
}

// reload writes the environment's site file from the record, with change
// (a change under way that the record has only once Caddy has it), and has
// Caddy load it. Before the first deployment there is nothing to serve: the
// engine writes the site file at the switch.
//
// Two changes at once: each build includes every change under way, and a
// load that the host got after a newer one is sent again, built anew, so
// the host always ends with the newest. A failed load marks the
// environment "not loaded yet" until one succeeds.
func (s *Service) reload(ctx context.Context, app, env string, change func(*apps.Site)) error {
	key := app + "/" + env
	s.mu.Lock()
	s.gen[key]++
	id := s.gen[key]
	if change != nil {
		if s.pending[key] == nil {
			s.pending[key] = map[int]func(*apps.Site){}
		}
		s.pending[key][id] = change
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending[key], id)
		s.mu.Unlock()
	}()
	for range 5 {
		s.mu.Lock()
		s.gen[key]++
		build := s.gen[key]
		changes := make([]func(*apps.Site), 0, len(s.pending[key]))
		for _, k := range slices.Sorted(maps.Keys(s.pending[key])) {
			changes = append(changes, s.pending[key][k])
		}
		s.mu.Unlock()
		envID, err := s.loadOnce(ctx, app, env, changes)
		if err != nil {
			if envID != 0 {
				s.Apps.Store().SetProxyError(context.WithoutCancel(ctx), envID, clean(err.Error(), 300))
				s.Apps.Changed(apps.ChangeDomains, 0)
			}
			return err
		}
		s.mu.Lock()
		overtaken := s.applied[key] > build
		if !overtaken {
			s.applied[key] = build
		}
		s.mu.Unlock()
		if !overtaken {
			if envID != 0 {
				if err := s.Apps.Store().SetProxyError(ctx, envID, ""); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return fmt.Errorf("%w: Caddy's config of %s %s changed too often at once; load it again", ErrBusy, app, env)
}

// loadOnce builds and loads the site once; it gives the environment's id
// (0 when it could not be read, or there is nothing to load yet).
func (s *Service) loadOnce(ctx context.Context, app, env string, changes []func(*apps.Site)) (int64, error) {
	e, err := s.Apps.Store().Environment(ctx, app, env)
	if err != nil {
		return 0, err
	}
	if e.Current == 0 {
		return 0, nil
	}
	site, err := s.Site(ctx, app, e)
	if err != nil {
		return e.ID, err
	}
	for _, c := range changes {
		c(&site)
	}
	name, content, err := s.caddy.SiteFile(ctx, site)
	if err != nil {
		return e.ID, err
	}
	return e.ID, s.caddy.Load(ctx, apps.HostRef{Host: hostOf(e)}, map[string][]byte{name: content})
}

// loadAgain is POST E/domains/load: the environment's site from the record,
// after a load that failed.
func (s *Service) loadAgain(w http.ResponseWriter, r *http.Request) {
	a, e, err := s.env(r)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	unlock, err := s.quiet(r.Context(), a, e)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	defer unlock()
	if err := s.reload(r.Context(), a.Name, e.Name, nil); err != nil {
		s.answerErr(w, err)
		return
	}
	s.Apps.Changed(apps.ChangeDomains, 0)
	apps.WriteJSON(w, http.StatusOK, struct {
		Loaded bool `json:"loaded"`
	}{true})
}

// AddressRequest is the body of PUT /v1/apps/hosts/{host}/address: the
// host's public address when ferrybox can't see it (behind NAT, a jump host
// or a tunnel); "" forgets it.
type AddressRequest struct {
	Address string `json:"address"`
}

// setAddress keeps a typed public address on the host itself, in
// apps.ServerRoot/address, so every ssh name of the host has it.
func (s *Service) setAddress(w http.ResponseWriter, r *http.Request) {
	host := r.PathValue("host")
	if !hostPattern.MatchString(host) {
		s.answerErr(w, ErrBadHost)
		return
	}
	var req AddressRequest
	if err := readBody(r, &req); err != nil {
		s.answerErr(w, err)
		return
	}
	script, err := addressFileScript(req.Address)
	if err != nil {
		s.answerErr(w, err)
		return
	}
	if h, err := s.Apps.Store().Host(r.Context(), host); err != nil || !h.On {
		fail(w, http.StatusConflict, "no_proxy", ErrNoProxy.Error())
		return
	}
	if _, err := s.hosts.script(r.Context(), host, script, nil); err != nil {
		s.answerErr(w, err)
		return
	}
	s.Apps.Changed(apps.ChangeHosts, 0)
	apps.WriteJSON(w, http.StatusOK, req)
}

// Site is what Caddy serves for an environment now: its domains with their
// last checks (from the record), and the web services of its current
// version.
func (s *Service) Site(ctx context.Context, app string, e apps.Environment) (apps.Site, error) {
	v, err := s.Apps.Store().Version(ctx, e.ID, e.Current)
	if err != nil {
		return apps.Site{}, err
	}
	return s.siteOf(app, e, v), nil
}

// siteOf is what Caddy serves for e when v is live.
func (s *Service) siteOf(app string, e apps.Environment, v apps.Version) apps.Site {
	site := apps.Site{App: app, Environment: e.Name, Upstreams: map[string][]string{}}
	for _, svc := range v.Services {
		if svc.Kind == apps.KindWeb && svc.Port > 0 {
			site.Upstreams[svc.Name] = []string{fmt.Sprintf(apps.ContainerName, app, e.Name, svc.Name, v.Number) + ":" + strconv.Itoa(svc.Port)}
		}
	}
	site.Domains = append(site.Domains, e.Domains...)
	return site
}

// password reads a domain's password from the secret store.
func (s *Service) password(ctx context.Context, domain string) (*Password, error) {
	id, _, err := s.Apps.Store().DomainID(ctx, domain)
	if err != nil {
		return nil, err
	}
	inst, err := s.Apps.Store().Installation(ctx)
	if err != nil {
		return nil, err
	}
	b, err := s.Apps.Store().Secrets.Get(apps.AuthSecretID(inst, id))
	if errors.Is(err, secrets.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Password
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("the stored password of %s is unreadable; set it again", domain)
	}
	return &p, p.check()
}

// ---- certificates

// refreshCerts reads the certificates of every host that takes apps, keeps
// them and sends the alerts they call for.
func (s *Service) refreshCerts(ctx context.Context) {
	st := s.Apps.Store()
	if st == nil {
		return
	}
	hosts, err := st.Hosts(ctx)
	if err != nil {
		return
	}
	for _, h := range hosts {
		if !h.On {
			continue
		}
		all, err := s.caddy.Certificates(ctx, apps.HostRef{Host: h.Host})
		if err != nil {
			continue
		}
		// Caddy keeps certificates of domains that are gone: no alerts for
		// those.
		var certs []apps.Certificate
		for _, c := range all {
			if _, _, err := st.DomainID(ctx, c.Domain); err == nil {
				certs = append(certs, c)
				if !c.NotAfter.IsZero() {
					st.SaveCertificate(ctx, c)
				}
			}
		}
		if d, ok := s.Apps.(*apps.Daemon); ok && d.Notify != nil {
			for _, a := range Alerts(certs, s.now()) {
				d.Notify.Post(ctx, notify.Event{Kind: notify.Kind(a.Kind), Severity: notify.Warning, Title: a.Title, Body: a.Body,
					Key: a.Key, Link: "/apps/domains"})
			}
		}
	}
	s.Apps.Changed(apps.ChangeDomains, 0)
}
