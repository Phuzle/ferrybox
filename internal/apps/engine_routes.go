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

// remote is the ssh the engine and HostLinks use: Remote, or the system ssh
// that never asks (a host must be known and its key in place).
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

// HostLink is a login on host, for the parts that work there (logs,
// resources, restart, terminal, restore). nil before Start.
func (s *Daemon) HostLink(host string) HostLink {
	if s.store == nil {
		return nil
	}
	return SSHHost{Name: host, Remote: s.remote()}
}

// Engine is the engine; nil before Start.
func (s *Daemon) Engine() *Engine { return s.engine }

// startEngine makes the engine and has it read every deployment that did
// not end. Its stop waits for its workers.
func (s *Daemon) startEngine(ctx context.Context) (func(context.Context) error, error) {
	name, _ := os.Hostname()
	s.engine = &Engine{Store: s.store, Runner: SSHRunner{Remote: s.remote()}, Registry: &Registry{}, Events: daemonEvents{s},
		OwnerName: "ferrybox on " + cmpStr(name, "this computer")}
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

// refusal is an error answer with a code: confirm_needed carries a token.
type refusal struct {
	Error   string     `json:"error"`
	Code    string     `json:"code,omitempty"`
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
	// Forget: the confirm removes only ferrybox's record (the host does
	// not answer); Stays lists what stays on the host.
	Forget bool     `json:"forget,omitempty"`
	Stays  []string `json:"stays,omitempty"`
}

// unlocked says whether r may send secret values: from the dashboard only a
// page the password unlocked may; else it answers 423.
func (s *Daemon) unlocked(w http.ResponseWriter, r *http.Request) bool {
	if !api.ViaHTTP(r.Context()) || s.Unlocked != nil && s.Unlocked(r) {
		return true
	}
	api.WriteJSON(w, http.StatusLocked, refusal{Error: "To send passwords and keys, type your dashboard password.", Code: "locked"})
	return false
}

func engineErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrBadName), errors.Is(err, ErrOneHost):
		code = http.StatusBadRequest
	case errors.Is(err, ErrNoPlan), errors.Is(err, ErrChanged), errors.Is(err, ErrDeploying), errors.Is(err, ErrOtherOwner), errors.Is(err, ErrExists):
		code = http.StatusConflict
	case errors.Is(err, ErrLost), errors.Is(err, ErrNoAnswer):
		code = http.StatusBadGateway
	}
	api.WriteJSON(w, code, refusal{Error: err.Error()})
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
	p, err := s.engine.PlanNew(r.Context(), n)
	if err != nil {
		engineErr(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, p)
}

func (s *Daemon) makeApp(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r) {
		return
	}
	s.deploy(w, r)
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
	api.WriteJSON(w, http.StatusOK, p)
}

func (s *Daemon) startDeployment(w http.ResponseWriter, r *http.Request) { s.deploy(w, r) }

// deploy starts what a plan's token allows: 202 with the deployment.
func (s *Daemon) deploy(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("confirm")
	if tok == "" {
		api.WriteJSON(w, http.StatusConflict, refusal{Error: "Plan it first, and send the plan's token along (?confirm=).", Code: "confirm_needed"})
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
	api.WriteJSON(w, http.StatusAccepted, d)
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
	api.WriteJSON(w, http.StatusOK, d)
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
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	rd, err := Read(ctx, s.engine.Runner, d.Host, d.App, d.Environment, d.ID, d.Run, off)
	if err != nil {
		engineErr(w, err)
		return
	}
	// The log ends with the failed app's last lines: its secrets are hidden.
	h, err := s.deploymentHider(r.Context(), d)
	if err != nil {
		engineErr(w, err)
		return
	}
	next := off + int64(len(rd.Log))
	api.WriteJSON(w, http.StatusOK, LogPartAnswer{Text: h.Hide(strings.ToValidUTF8(rd.Log, "\uFFFD")), Offset: next, Done: IsEnd(d.State) && next >= rd.LogSize})
}

// deploymentHider hides the secrets of d's version and of now. A value cut
// in two by a log part's edge is not hidden: parts end at a line's end
// where they can.
func (s *Daemon) deploymentHider(ctx context.Context, d Deployment) (Hider, error) {
	envID, err := s.store.EnvironmentID(ctx, d.App, d.Environment)
	if err != nil {
		return Hider{}, err
	}
	var revs []int
	for _, n := range []int{d.To, d.From} {
		if v, err := s.store.Version(ctx, envID, n); err == nil {
			revs = append(revs, v.Variables)
		}
	}
	return SecretHider(ctx, s.store, envID, revs...)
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
	ds, err := s.store.Deployments(ctx, DeploymentFilter{App: app, Environment: env, Limit: 1})
	if err != nil {
		return EnvOp{}, "", err
	}
	if len(ds) > 0 && !IsEnd(ds[0].State) {
		return EnvOp{}, "", fmt.Errorf("%w (deployment %d is %s)", ErrDeploying, ds[0].ID, ds[0].State)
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
		api.WriteJSON(w, http.StatusConflict, refusal{Error: "That token is not for this, or it is used or old: ask again.", Code: "confirm_stale"})
		return false
	}
	t, exp := s.tokens.Issue(time.Now(), target)
	api.WriteJSON(w, http.StatusConflict, refusal{Error: what, Code: "confirm_needed", Confirm: t, Expires: &exp})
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
	api.WriteJSON(w, http.StatusCreated, en)
}

// volumesAsked are the ?volume= names, checked.
func volumesAsked(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	v := slices.Sorted(slices.Values(r.URL.Query()["volume"]))
	for _, n := range v {
		if !serviceNamePattern.MatchString(n) {
			badRequest(w, fmt.Sprintf("%q can't be a volume's name", n))
			return nil, false
		}
	}
	return slices.Compact(v), true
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
	vols, ok := volumesAsked(w, r)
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
	if !s.confirmed(w, r, fmt.Sprintf("take %d run %q", d.ID, d.Run), fmt.Sprintf("This ends deployment %d as it is: ferrybox reads which version %s serves and records that. Nothing on the host changes.", d.ID, d.Host)) {
		return
	}
	d, err = s.engine.Take(r.Context(), id)
	if err != nil {
		engineErr(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, d)
}

// hostGone says whether host does not answer now (a short try).
func (s *Daemon) hostGone(ctx context.Context, op EnvOp, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := op.run(ctx, s.engine.Runner, host, "ans ok\n")
	return err != nil && (errors.Is(err, ErrLost) || errors.Is(err, ErrNoAnswer) || ctx.Err() != nil)
}

func (s *Daemon) deleteApp(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("app")
	vols, ok := volumesAsked(w, r)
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
			api.WriteJSON(w, http.StatusConflict, refusal{Code: "confirm_needed", Confirm: t, Expires: &exp, Forget: true, Stays: stays,
				Error: fmt.Sprintf("The host of %s does not answer. Forgetting the app removes only ferrybox's record of it and its secrets; on the host stay %s.", strings.Join(gone, ", "), stays[0])})
			return
		}
		if ok, err := s.tokens.Take(time.Now(), tok, target); !ok || err != nil {
			api.WriteJSON(w, http.StatusConflict, refusal{Error: "That token is not for this, or it is used or old: ask again.", Code: "confirm_stale"})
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
