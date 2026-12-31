package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/notify"
)

var _ EngineStore = (*Store)(nil)

// remote is the ssh for hosts: no questions (BatchMode), and a login whose
// other end went away (a Mac that slept) ends within a minute.
func (s *Daemon) remote() keys.Remote {
	r := keys.Remote{Args: []string{"-o", "BatchMode=yes"}}
	if s.Remote != nil {
		r = *s.Remote
	}
	r.Args = append(slices.Clone(r.Args), "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4")
	return r
}

// isUnlocked: r comes from the socket, or from a page the dashboard password
// unlocked.
func (s *Daemon) isUnlocked(r *http.Request) bool {
	return !api.ViaHTTP(r.Context()) || s.Unlocked != nil && s.Unlocked(r)
}

// HostLink is a login on host, for the parts that work there (logs,
// resources, restart, terminal, restore). nil before Start.
func (s *Daemon) HostLink(host string) HostLink {
	if s.store == nil {
		return nil
	}
	if s.Links != nil {
		return s.Links(host)
	}
	return SSHHost{Name: host, Remote: s.remote()}
}

// LinkRunner runs the engine's scripts through HostLinks: sh -c script.
type LinkRunner struct{ Links func(host string) HostLink }

func (r LinkRunner) Run(ctx context.Context, host, script string, stdin []byte) (string, error) {
	l := r.Links(host)
	if l == nil {
		return "", fmt.Errorf("%w: no login on %s", ErrLost, host)
	}
	out, err := l.Run(ctx, []string{"sh", "-c", script}, stdin)
	var re *RunError
	switch {
	case errors.As(err, &re):
		return string(out), &ScriptError{Code: strconv.Itoa(re.Code), Out: lastLine(string(out))}
	case errors.Is(err, ErrNoAnswer):
		return string(out), fmt.Errorf("%w: %w", ErrLost, err)
	}
	return string(out), err
}

// Engine is the engine; nil before Start.
func (s *Daemon) Engine() *Engine { return s.engine }

// startEngine makes the engine and has it read every deployment that did
// not end. Its stop waits for its workers.
func (s *Daemon) startEngine(ctx context.Context) (func(context.Context) error, error) {
	name, _ := os.Hostname()
	var runner Runner = SSHRunner{Remote: s.remote()}
	if s.Links != nil {
		runner = LinkRunner{Links: s.Links}
	}
	reg := s.Images()
	reg.Logins = s.imageLogin
	e := &Engine{Store: s.store, Runner: runner, Registry: reg, Events: daemonEvents{s},
		OwnerName: "ferrybox on " + cmpStr(name, "this computer"), Site: s.siteFile, Domains: s.checkDomains, Locks: &s.envLocks}
	s.hooks.mu.Lock()
	for _, src := range s.hooks.sources {
		e.AddSource(src)
	}
	s.engine = e
	s.hooks.mu.Unlock()
	open, err := s.store.Deployments(ctx, DeploymentFilter{Limit: MaxLimit})
	if err != nil {
		return nil, err
	}
	open = slices.DeleteFunc(open, func(d Deployment) bool { return IsEnd(d.State) })
	slices.Reverse(open) // oldest first: the queue keeps their order
	ectx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.engine.Start(ectx, open)
	return func(context.Context) error {
		cancel()
		s.engine.Wait()
		return nil
	}, nil
}

// daemonEvents tells open pages and the bell.
type daemonEvents struct{ s *Daemon }

func (e daemonEvents) Changed(kind string, id int64) { e.s.Changed(kind, id) }

func (e daemonEvents) Ended(d Deployment) {
	e.s.hooks.mu.Lock()
	f := e.s.hooks.ended
	e.s.hooks.mu.Unlock()
	if f != nil {
		f(d)
	}
	if e.s.Notify == nil {
		return
	}
	ev := notify.Event{Key: DeployKey(d.App, d.Environment), Link: fmt.Sprintf("/apps/%s/%s", d.App, d.Environment)}
	what := fmt.Sprintf("%s %s: version %d", d.App, d.Environment, d.To)
	switch d.State {
	case StateLive:
		ev.Kind, ev.Severity, ev.Title = notify.AppsDeployLive, notify.Success, what+" is live"
	case StateWentBack:
		ev.Kind, ev.Severity, ev.Title = notify.AppsDeployWentBack, notify.Warning, fmt.Sprintf("%s went back to version %d", what, d.From)
	case StateStopped:
		ev.Kind, ev.Title = notify.AppsDeployStopped, what+" stopped"
		ev.NoAlert = d.Code == CodeByUser || d.Code == CodeReplaced
	case StateBroken:
		ev.Kind, ev.Severity, ev.Title = notify.AppsDeployBroken, notify.Error, what+": going back failed, look at the host"
	default:
		ev.Kind, ev.Severity, ev.Title = notify.AppsDeployUnknown, notify.Warning, what+": ferrybox does not know how it went"
	}
	ev.Body = d.Error
	if err := e.s.Notify.Post(context.Background(), ev); err != nil && e.s.engine != nil {
		e.s.engine.log().Error("apps: notify", "err", err)
	}
}

// engineRoutes are the engine's (apps-api section 1, part 4).
func (s *Daemon) engineRoutes() []api.Route {
	return []api.Route{
		{Pattern: "POST /v1/apps/check", Handler: http.HandlerFunc(s.checkApp)},
		{Pattern: "POST /v1/apps", Handler: http.HandlerFunc(s.makeApp)},
		{Pattern: "PATCH /v1/apps/{app}", Handler: http.HandlerFunc(s.patchApp)},
		{Pattern: "DELETE /v1/apps/{app}", Handler: http.HandlerFunc(s.deleteApp)},
		{Pattern: "POST /v1/apps/{app}/environments", Handler: http.HandlerFunc(s.addEnvironment)},
		{Pattern: "DELETE /v1/apps/{app}/environments/{env}", Handler: http.HandlerFunc(s.deleteEnvironment)},
		{Pattern: "POST /v1/apps/{app}/environments/{env}/stop", Handler: http.HandlerFunc(s.stopEnvironment)},
		{Pattern: "POST /v1/apps/{app}/environments/{env}/start", Handler: http.HandlerFunc(s.startEnvironment)},
		{Pattern: "POST /v1/apps/{app}/environments/{env}/plan", Handler: http.HandlerFunc(s.planDeployment)},
		{Pattern: "POST /v1/apps/{app}/environments/{env}/deployments", Handler: http.HandlerFunc(s.startDeployment)},
		{Pattern: "GET /v1/apps/deployments/{id}/log", Handler: http.HandlerFunc(s.deploymentLog)},
		{Pattern: "POST /v1/apps/deployments/{id}/stop", Handler: http.HandlerFunc(s.stopDeployment)},
		{Pattern: "POST /v1/apps/deployments/{id}/take", Handler: http.HandlerFunc(s.takeDeployment)},
	}
}

// engineErr answers err with its status and code (ErrorAnswer).
// unlocked says whether r may send secret values: from the dashboard only a
// page the password unlocked may; else it answers 423.
func (s *Daemon) unlocked(w http.ResponseWriter, r *http.Request) bool {
	if s.isUnlocked(r) {
		return true
	}
	WriteError(w, http.StatusLocked, "locked", "To send passwords and keys, type your dashboard password.")
	return false
}

func engineErr(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "failed"
	var nl *NeedsLoginError
	switch {
	case errors.As(err, &nl):
		WriteJSON(w, http.StatusBadRequest, ErrorAnswer{Code: "image_login", Error: Sentence(nl.Error()), Registry: nl.Registry})
		return
	case errors.Is(err, ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, ErrBadName):
		status, code = http.StatusBadRequest, "bad_name"
	case errors.Is(err, ErrOneHost):
		status, code = http.StatusBadRequest, "one_host"
	case errors.Is(err, ErrNeedsLogin):
		status, code = http.StatusBadRequest, "image_login"
	case errors.Is(err, ErrLocked):
		status, code = http.StatusLocked, "locked"
	case errors.Is(err, ErrNoPlan):
		status, code = http.StatusConflict, "confirm_stale"
	case errors.Is(err, ErrChanged):
		status, code = http.StatusConflict, "changed"
	case errors.Is(err, ErrDeploying):
		status, code = http.StatusConflict, "deploying"
	case errors.Is(err, ErrOtherOwner):
		status, code = http.StatusConflict, "other_owner"
	case errors.Is(err, ErrExists):
		status, code = http.StatusConflict, "exists"
	case errors.Is(err, ErrLost), errors.Is(err, ErrNoAnswer):
		status, code = http.StatusBadGateway, "no_answer"
	}
	WriteError(w, status, code, err.Error())
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		badRequest(w, "the body makes no sense: "+err.Error())
		return false
	}
	return true
}

func (s *Daemon) checkApp(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r) {
		return
	}
	var n NewApp
	if !readBody(w, r, &n) {
		return
	}
	p, err := s.engine.PlanNew(r.Context(), n, s.isUnlocked(r))
	if err != nil {
		engineErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, p)
}

func (s *Daemon) makeApp(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r) {
		return
	}
	s.deploy(w, r)
}

// AppPatch is the body of PATCH A: what is given changes, the rest stays.
// Services are named; each takes effect with the next version.
type AppPatch struct {
	Title    *string        `json:"title"`
	Services []ServicePatch `json:"services"`
}

// ServicePatch changes one service of PATCH A.
type ServicePatch struct {
	Name     string `json:"name"`
	Kind     *Kind  `json:"kind"`
	Port     *int   `json:"port"`
	Parallel *bool  `json:"parallel"`
}

// patchApp: title, and per service kind, port and parallel (apps-api
// section 1). Answers the app.
func (s *Daemon) patchApp(w http.ResponseWriter, r *http.Request) {
	var p AppPatch
	if !readBody(w, r, &p) {
		return
	}
	ctx := r.Context()
	a, err := s.store.App(ctx, r.PathValue("app"))
	if err != nil {
		engineErr(w, err)
		return
	}
	if p.Title != nil {
		t := strings.TrimSpace(*p.Title)
		if len(t) > 100 || strings.ContainsAny(t, "\r\n\t") {
			badRequest(w, "A title is one line of at most 100 characters.")
			return
		}
		a.Title = cmpStr(t, a.Name)
		if err := s.store.UpdateApp(ctx, a); err != nil {
			engineErr(w, err)
			return
		}
	}
	if len(p.Services) > 0 {
		deployed, err := s.deployedOnce(ctx, a.Name)
		if err != nil {
			engineErr(w, err)
			return
		}
		services := slices.Clone(a.Services)
		for _, sp := range p.Services {
			i := slices.IndexFunc(services, func(x Service) bool { return x.Name == sp.Name })
			if i < 0 {
				WriteError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("%s has no service called %q.", a.Name, sp.Name))
				return
			}
			svc := &services[i]
			if sp.Kind != nil {
				switch *sp.Kind {
				case KindWeb, KindWorker, KindJob, KindData:
				default:
					WriteError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("%q is not a kind: web, worker, job or data.", *sp.Kind))
					return
				}
				if deployed && (svc.Kind == KindData) != (*sp.Kind == KindData) {
					WriteError(w, http.StatusConflict, "kind_fixed", kindChangeText(svc.Name, svc.Kind, *sp.Kind))
					return
				}
				svc.Kind = *sp.Kind
			}
			if sp.Port != nil {
				if *sp.Port < 0 || *sp.Port > 65535 {
					badRequest(w, "A port is a number from 1 to 65535.")
					return
				}
				svc.Port = *sp.Port
			}
			if sp.Parallel != nil {
				svc.Parallel = *sp.Parallel
			}
			if svc.Parallel && len(svc.Volumes) > 0 {
				badRequest(w, fmt.Sprintf("%s writes to a volume: two copies of it can't run side by side.", svc.Name))
				return
			}
			if svc.Kind != KindWeb {
				svc.Port = 0
			}
			if svc.Kind == KindData || svc.Kind == KindJob {
				svc.Parallel = false
			}
		}
		for i := range services {
			services[i].Containers = nil
		}
		if err := s.store.SetServices(ctx, a.Name, services); err != nil {
			engineErr(w, err)
			return
		}
	}
	a, err = s.store.App(ctx, a.Name)
	if err != nil {
		engineErr(w, err)
		return
	}
	s.Changed(ChangeApps, 0)
	WriteJSON(w, http.StatusOK, a)
}

func (s *Daemon) planDeployment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version       int             `json:"version"`
		KeepVariables bool            `json:"keep_variables"`
		CopyOf        json.RawMessage `json:"copy_of"`
	}
	if r.ContentLength != 0 && !readBody(w, r, &body) {
		return
	}
	if body.Version != 0 || body.CopyOf != nil {
		badRequest(w, "Going back to a version, and copying one, come with safe updates (part 10).")
		return
	}
	p, err := s.engine.PlanUpdate(r.Context(), r.PathValue("app"), r.PathValue("env"))
	if err != nil {
		engineErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, p)
}

func (s *Daemon) startDeployment(w http.ResponseWriter, r *http.Request) { s.deploy(w, r) }

// deploy starts what a plan's token allows: 202 with the deployment.
func (s *Daemon) deploy(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("confirm")
	if tok == "" {
		WriteError(w, http.StatusConflict, "confirm_needed", "Plan it first, and send the plan's token along (?confirm=).")
		return
	}
	// A token is good only on the route of what it plans: a new app's on
	// POST /v1/apps, an environment's on that environment's.
	app, env, isNew, ok := s.engine.Planned(tok)
	if ok && (isNew != (r.PathValue("app") == "") || !isNew && (app != r.PathValue("app") || env != r.PathValue("env"))) {
		ok = false
	}
	if !ok {
		engineErr(w, ErrNoPlan)
		return
	}
	d, err := s.engine.Deploy(r.Context(), tok)
	if err != nil {
		engineErr(w, err)
		return
	}
	WriteJSON(w, http.StatusAccepted, d)
}

func deploymentID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		badRequest(w, "a deployment is a number from 1")
		return 0, false
	}
	return id, true
}

func (s *Daemon) stopDeployment(w http.ResponseWriter, r *http.Request) {
	id, ok := deploymentID(w, r)
	if !ok {
		return
	}
	d, err := s.engine.Stop(r.Context(), id)
	if err != nil {
		engineErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}

// LogPartAnswer is a part of a deployment's log (apps-api section 10).
type LogPartAnswer struct {
	Text   string `json:"text"`
	Offset int64  `json:"offset"`
	Done   bool   `json:"done,omitempty"`
}

func (s *Daemon) deploymentLog(w http.ResponseWriter, r *http.Request) {
	id, ok := deploymentID(w, r)
	if !ok {
		return
	}
	var off int64
	if o := r.URL.Query().Get("offset"); o != "" {
		n, err := strconv.ParseInt(o, 10, 64)
		if err != nil || n < 0 {
			badRequest(w, "offset is a number from 0")
			return
		}
		off = n
	}
	d, err := s.store.Deployment(r.Context(), id)
	if err != nil {
		engineErr(w, err)
		return
	}
	part, err := s.logPart(r.Context(), d, off)
	if err != nil {
		engineErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, part)
}

// envOp is an environment's host and what an EnvOp needs, refused while a
// deployment of it has not ended.
func (s *Daemon) envOp(ctx context.Context, app, env string, volumes []string) (EnvOp, string, error) {
	en, err := s.store.Environment(ctx, app, env)
	if err != nil {
		return EnvOp{}, "", err
	}
	if len(en.Hosts) != 1 {
		return EnvOp{}, "", ErrOneHost
	}
	// Any deployment not ended, not only the newest: an unknown one behind
	// a stopped one may run on the host.
	ds, err := s.store.Deployments(ctx, DeploymentFilter{App: app, Environment: env, Limit: MaxLimit})
	if err != nil {
		return EnvOp{}, "", err
	}
	for _, d := range ds {
		if !IsEnd(d.State) {
			return EnvOp{}, "", fmt.Errorf("%w (deployment %d is %s)", ErrDeploying, d.ID, d.State)
		}
	}
	owner, err := s.store.Owner(ctx, s.engine.OwnerName)
	if err != nil {
		return EnvOp{}, "", err
	}
	return EnvOp{App: app, Environment: env, Owner: owner, Volumes: volumes}, en.Hosts[0].Host, nil
}

// confirmed is the confirm step: the first call answers 409 confirm_needed
// with a token for target, the second must send it.
func (s *Daemon) confirmed(w http.ResponseWriter, r *http.Request, target, what string) bool {
	tok := r.URL.Query().Get("confirm")
	if tok != "" {
		if ok, err := s.tokens.Take(time.Now(), tok, target); ok && err == nil {
			return true
		}
		WriteError(w, http.StatusConflict, "confirm_stale", "That token is not for this, or it is used or old: ask again.")
		return false
	}
	t, exp := s.tokens.Issue(time.Now(), target)
	WriteJSON(w, http.StatusConflict, ErrorAnswer{Error: Sentence(what), Code: "confirm_needed", Confirm: t, Expires: &exp})
	return false
}

func (s *Daemon) stopEnvironment(w http.ResponseWriter, r *http.Request) {
	app, env := r.PathValue("app"), r.PathValue("env")
	op, host, err := s.envOp(r.Context(), app, env, nil)
	if err != nil {
		engineErr(w, err)
		return
	}
	if !s.confirmed(w, r, fmt.Sprintf("stop %q %q host %q", app, env, host), fmt.Sprintf("This stops every container of %s %s on %s; data is kept.", app, env, host)) {
		return
	}
	if err := op.Stop(r.Context(), s.engine.Runner, host); err != nil {
		engineErr(w, err)
		return
	}
	s.markStopped(r.Context(), app, env, true)
	s.Changed(ChangeApps, 0)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Daemon) startEnvironment(w http.ResponseWriter, r *http.Request) {
	op, host, err := s.envOp(r.Context(), r.PathValue("app"), r.PathValue("env"), nil)
	if err != nil {
		engineErr(w, err)
		return
	}
	if err := op.Start(r.Context(), s.engine.Runner, host); err != nil {
		engineErr(w, err)
		return
	}
	s.markStopped(r.Context(), r.PathValue("app"), r.PathValue("env"), false)
	s.Changed(ChangeApps, 0)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Daemon) addEnvironment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		Host string `json:"host"`
	}
	if !readBody(w, r, &body) {
		return
	}
	en, err := s.store.AddEnvironment(r.Context(), r.PathValue("app"), body.Name, body.Host)
	if err != nil {
		engineErr(w, err)
		return
	}
	s.Changed(ChangeApps, 0)
	WriteJSON(w, http.StatusCreated, en)
}

// volumesAsked are the ?volume= names, checked.
// volumesAsked are the ?volume= of a delete, by their short name as the
// app's services name them (db-data, not shop_production_db-data). One the
// app does not have is a 400, never skipped (T-116 must 4).
func (s *Daemon) volumesAsked(w http.ResponseWriter, r *http.Request, app string) ([]string, bool) {
	v := slices.Compact(slices.Sorted(slices.Values(r.URL.Query()["volume"])))
	if len(v) == 0 {
		return nil, true
	}
	a, err := s.store.App(r.Context(), app)
	if err != nil {
		engineErr(w, err)
		return nil, false
	}
	var known []string
	for _, sv := range a.Services {
		known = append(known, sv.Volumes...)
	}
	for _, n := range v {
		if !slices.Contains(known, n) {
			badRequest(w, fmt.Sprintf("%s has no volume called %q: give a volume by its short name (%s).", app, n, cmpStr(strings.Join(slices.Compact(slices.Sorted(slices.Values(known))), ", "), "it has none")))
			return nil, false
		}
	}
	return v, true
}

// removeEnvironment removes env from its host, then from the record.
func (s *Daemon) removeEnvironment(ctx context.Context, op EnvOp, host string) error {
	if err := op.Delete(ctx, s.engine.Runner, host); err != nil {
		return err
	}
	return s.store.DeleteEnvironment(ctx, op.App, op.Environment)
}

func (s *Daemon) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	app, env := r.PathValue("app"), r.PathValue("env")
	vols, ok := s.volumesAsked(w, r, app)
	if !ok {
		return
	}
	op, host, err := s.envOp(r.Context(), app, env, vols)
	if err != nil {
		engineErr(w, err)
		return
	}
	target := fmt.Sprintf("delete %q %q host %q volumes %q", app, env, host, strings.Join(vols, ","))
	if !s.confirmed(w, r, target, fmt.Sprintf("This removes %s %s from %s: containers, network, files, site, and the volumes named (%s).", app, env, host, cmpStr(strings.Join(vols, ", "), "none"))) {
		return
	}
	if err := s.removeEnvironment(r.Context(), op, host); err != nil {
		engineErr(w, err)
		return
	}
	s.Changed(ChangeApps, 0)
	w.WriteHeader(http.StatusNoContent)
}

// takeDeployment is "take it as it is" for an unknown deployment: confirmed,
// it ends as stopped and the record takes the version the host serves.
func (s *Daemon) takeDeployment(w http.ResponseWriter, r *http.Request) {
	id, ok := deploymentID(w, r)
	if !ok {
		return
	}
	d, err := s.store.Deployment(r.Context(), id)
	if err != nil {
		engineErr(w, err)
		return
	}
	// What runs is read first and said before the yes; the token is for
	// that version, and the take checks it again under the host's lock.
	v, err := s.engine.TakeLook(r.Context(), id)
	if err != nil {
		engineErr(w, err)
		return
	}
	what := fmt.Sprintf("Version %d runs on %s: ferrybox takes it as the current one", v, d.Host)
	if v == 0 {
		what = fmt.Sprintf("No version of it runs on %s: ferrybox records none as current", d.Host)
	}
	if !s.confirmed(w, r, fmt.Sprintf("take %d run %q version %d", d.ID, d.Run, v), what+", and deployment "+strconv.FormatInt(d.ID, 10)+" ends. Nothing else on the host changes.") {
		return
	}
	d, err = s.engine.TakeAs(r.Context(), id, v)
	if err != nil {
		engineErr(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, d)
}

// hostGone says whether host does not answer now (a short try).
func (s *Daemon) hostGone(ctx context.Context, op EnvOp, host string) bool {
	// Asked without the host's lock: a deployment that holds it means the
	// host is there (busy), never gone.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := s.engine.Runner.Run(ctx, host, "echo ferrybox:here\n", nil)
	if err == nil {
		return !strings.Contains(out, "ferrybox:here")
	}
	return errors.Is(err, ErrLost) || errors.Is(err, ErrNoAnswer) || ctx.Err() != nil
}

func (s *Daemon) deleteApp(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("app")
	vols, ok := s.volumesAsked(w, r, name)
	if !ok {
		return
	}
	a, err := s.store.App(r.Context(), name)
	if err != nil {
		engineErr(w, err)
		return
	}
	type place struct {
		op   EnvOp
		host string
	}
	var places []place
	var where, gone []string
	for _, en := range a.Environments {
		op, host, err := s.envOp(r.Context(), name, en.Name, vols)
		if err != nil && !errors.Is(err, ErrDeploying) {
			engineErr(w, err)
			return
		}
		// A host that does not answer: the app can only be forgotten
		// (whatever its deployments are), never removed from there.
		if len(en.Hosts) == 1 {
			owner, oerr := s.store.Owner(r.Context(), s.engine.OwnerName)
			if oerr != nil {
				engineErr(w, oerr)
				return
			}
			if s.hostGone(r.Context(), EnvOp{App: name, Environment: en.Name, Owner: owner}, en.Hosts[0].Host) {
				gone = append(gone, en.Name+" on "+en.Hosts[0].Host)
				continue
			}
		}
		if err != nil {
			engineErr(w, err)
			return
		}
		places = append(places, place{op, host})
		where = append(where, en.Name+" on "+host)
	}
	if len(gone) > 0 {
		stays := []string{"its containers, volumes, files and site on " + strings.Join(gone, ", ")}
		if len(where) > 0 {
			stays = append(stays, "everything of "+strings.Join(where, ", ")+" (those hosts answer, but the app is forgotten as one)")
		}
		target := fmt.Sprintf("forget app %q gone %q", name, strings.Join(gone, ";"))
		tok := r.URL.Query().Get("confirm")
		if tok == "" {
			t, exp := s.tokens.Issue(time.Now(), target)
			WriteJSON(w, http.StatusConflict, ErrorAnswer{Code: "confirm_needed", Confirm: t, Expires: &exp, Forget: true, Stays: stays,
				Error: fmt.Sprintf("The host of %s does not answer. Forgetting the app removes only ferrybox's record of it and its secrets; on the host stay %s.", strings.Join(gone, ", "), stays[0])})
			return
		}
		if ok, err := s.tokens.Take(time.Now(), tok, target); !ok || err != nil {
			WriteJSON(w, http.StatusConflict, ErrorAnswer{Error: "That token is not for this, or it is used or old: ask again.", Code: "confirm_stale"})
			return
		}
		if err := s.engine.Forget(r.Context(), name); err != nil {
			engineErr(w, err)
			return
		}
		s.Changed(ChangeApps, 0)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	{
		target := fmt.Sprintf("delete app %q at %q volumes %q", name, strings.Join(where, ";"), strings.Join(vols, ","))
		if !s.confirmed(w, r, target, fmt.Sprintf("This removes %s everywhere (%s), and the volumes named (%s).", name, cmpStr(strings.Join(where, ", "), "nowhere"), cmpStr(strings.Join(vols, ", "), "none"))) {
			return
		}
		for _, p := range places {
			if err := p.op.Delete(r.Context(), s.engine.Runner, p.host); err != nil {
				engineErr(w, err)
				return
			}
		}
	}
	if err := s.store.DeleteApp(r.Context(), name); err != nil {
		engineErr(w, err)
		return
	}
	s.Changed(ChangeApps, 0)
	w.WriteHeader(http.StatusNoContent)
}
