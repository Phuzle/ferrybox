package docker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Place is one Docker that ferrybox looks after.
type Place struct {
	// At is what the other routes take as ?at=; "" is this computer.
	At     string `json:"at"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // local, server
	Status Status `json:"status"`
	// Containers are as last known when Docker does not answer.
	Containers PlaceCount `json:"containers"`
}

// PlaceCount counts containers. One that ended with exit code 0 is stopped,
// and no problem.
type PlaceCount struct {
	Running int `json:"running"`
	Stopped int `json:"stopped"`
	// Problems are the containers that keep restarting, are unhealthy, or have
	// an open alert.
	Problems int `json:"problems"`
}

// PlaceList is the body of GET /v1/docker/places: this computer first, then
// the servers by name.
type PlaceList struct {
	Places []Place `json:"places"`
}

// NewPlace is the body of POST /v1/docker/places.
type NewPlace struct {
	Host string `json:"host"`
}

// ConfirmPlace is the 409 body of a removal from the dashboard that was not
// confirmed yet.
type ConfirmPlace struct {
	Error   string    `json:"error"`
	Code    string    `json:"code"` // confirm_needed
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
	Place   Place     `json:"place"`
	// Projects were started from here with a compose file, which goes. They
	// stay on the server, and are then like any that was made there.
	Projects []string `json:"projects"`
}

func noPlace(at string) *ctlError {
	return ctlRefuse(http.StatusNotFound, "no_place", "ferrybox does not look after Docker on %s. Add it first.", short60(cleanText(at)))
}

// Routes implements daemon.Router: those of every part, for the place in
// ?at=, and
//
//	GET    /v1/docker/places        PlaceList
//	POST   /v1/docker/places        NewPlace: 201 with a Place once it was seen
//	                                to work; else 422 with a code of ssh,
//	                                needs_password, host_key, no_docker,
//	                                no_permission or old_docker
//	DELETE /v1/docker/places/{at}   204; over HTTP 409 with a ConfirmPlace first
//
// An unknown place is a 404 with code "no_place".
func (p *Places) Routes() []api.Route {
	var out []api.Route
	for _, r := range routesOf(p.Local()) {
		out = append(out, api.Route{Pattern: r.Pattern, Handler: p.dispatch(r.Pattern, r.Handler)})
	}
	on := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		out = append(out, api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := h(w, r); err != nil {
				p.Local().Control.answer(w, err)
			}
		})})
	}
	on("GET /v1/docker/places", func(w http.ResponseWriter, _ *http.Request) error {
		api.WriteJSON(w, http.StatusOK, p.List())
		return nil
	})
	on("POST /v1/docker/places", func(w http.ResponseWriter, r *http.Request) error {
		var q NewPlace
		if err := readControl(w, r, &q); err != nil {
			return err
		}
		place, err := p.Add(r.Context(), q.Host, asker(r))
		if err == nil {
			api.WriteJSON(w, http.StatusCreated, place)
		}
		return err
	})
	on("DELETE /v1/docker/places/{at}", func(w http.ResponseWriter, r *http.Request) error {
		ask, err := p.Remove(r.Context(), r.PathValue("at"), api.ViaHTTP(r.Context()), r.URL.Query().Get("confirm"), asker(r))
		switch {
		case err != nil:
			return err
		case ask != nil:
			api.WriteJSON(w, http.StatusConflict, ask)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
		return nil
	})
	return out
}

// dispatch hands a request to the part of the place it is for.
func (p *Places) dispatch(pattern string, local http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		at := r.URL.Query().Get("at")
		if at == "" {
			local.ServeHTTP(w, r)
			return
		}
		p.mu.Lock()
		s, broken := p.servers[at], p.broken[at]
		p.mu.Unlock()
		switch {
		case broken != nil:
			p.Local().Control.answer(w, ctlRefuse(http.StatusServiceUnavailable, "unavailable", "Docker on %s is not looked after: %v", at, broken))
			return
		case s == nil:
			p.Local().Control.answer(w, noPlace(at))
			return
		case s.routes[pattern] == nil:
			p.Local().Control.answer(w, ctlRefuse(http.StatusConflict, "not_supported", "ferrybox starts and stops Colima only on this computer."))
			return
		}
		s.Service.Asked()
		s.routes[pattern].ServeHTTP(w, r)
	})
}

// List is every place as it is now.
func (p *Places) List() PlaceList {
	out := PlaceList{Places: []Place{p.Local().place()}}
	for _, host := range p.Servers() {
		p.mu.Lock()
		s, broken := p.servers[host], p.broken[host]
		p.mu.Unlock()
		switch {
		case s != nil:
			out.Places = append(out.Places, s.place())
		case broken != nil:
			out.Places = append(out.Places, Place{At: host, Name: host, Kind: KindServer,
				Status: Status{Health: Fault, Kind: KindServer, Provider: ProviderServer, Why: broken.Error(), Evidence: []Check{}}})
		}
	}
	return out
}

func (x *Parts) place() Place {
	_, st := x.Service.Client()
	out := Place{At: x.At, Name: x.At, Kind: KindServer, Status: st}
	if x.At == "" {
		out.Name, out.Kind = localName(), KindLocal
	}
	alerted := x.Alerts.about()
	list := x.Service.Containers()
	if st.Health == Healthy && list.Health == Checking {
		out.Status.Health = Checking // its containers are not counted yet
	}
	for _, c := range list.Containers {
		if c.State == StateStopped {
			out.Containers.Stopped++
		} else {
			out.Containers.Running++
		}
		if c.State == StateRestarting || c.State == StateUnhealthy || alerted[c.Name] {
			out.Containers.Problems++
		}
	}
	return out
}

// about are the containers with an open alert.
func (x *Alerts) about() map[string]bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := map[string]bool{}
	for k := range x.open {
		if k.object != "" {
			out[k.object] = true
		}
	}
	return out
}

func cannotAdd(code, why string) *ctlError {
	return ctlRefuse(http.StatusUnprocessableEntity, code, "%s.", strings.TrimSuffix(why, "."))
}

// Add looks whether Docker on host can be used, and looks after it from then
// on. Nothing is changed there.
func (p *Places) Add(ctx context.Context, host, by string) (Place, error) {
	if err := sshm.ValidHost(host); err != nil {
		return Place{}, ctlBad("That is not the name of a server.")
	}
	if p.Known != nil && !p.Known(host) {
		return Place{}, cannotAdd(codeSSH, "There is no "+short60(cleanText(host))+" in your ssh settings. Add it under SSH first")
	}
	p.mu.Lock()
	switch {
	case p.stopped || p.servers == nil:
		p.mu.Unlock()
		return Place{}, ctlRefuse(http.StatusServiceUnavailable, "stopping", "ferrybox is stopping.")
	case p.servers[host] != nil || p.broken[host] != nil:
		p.mu.Unlock()
		return Place{}, ctlRefuse(http.StatusConflict, "exists", "ferrybox looks after Docker on %s already.", host)
	case p.adding[host]:
		p.mu.Unlock()
		return Place{}, ctlRefuse(http.StatusConflict, "busy", "%s is being added already.", host)
	case len(p.servers)+len(p.broken)+len(p.adding) >= mostServers:
		p.mu.Unlock()
		return Place{}, ctlRefuse(http.StatusConflict, "too_many", "ferrybox looks after at most %d servers.", mostServers)
	}
	p.adding[host] = true
	p.wg.Add(1)
	p.mu.Unlock()
	defer p.wg.Done()
	defer func() {
		p.mu.Lock()
		delete(p.adding, host)
		p.mu.Unlock()
	}()
	// It ends with the daemon too.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(p.ctx, cancel)()

	set, remote, err := p.try(ctx, host)
	if err != nil {
		return Place{}, err
	}
	row := placeRow{host: host, file: fileOf(host), socket: remote}
	drop := func() {
		set.hangUp()
		<-set.hungUp
	}
	if err := ctx.Err(); err != nil {
		drop()
		return Place{}, err
	}
	bg := context.WithoutCancel(ctx)
	_ = p.dropFiles(host) // one from before that could not be removed
	if err := p.store.add(bg, row, p.now()); err != nil {
		drop()
		return Place{}, ctlRefuse(http.StatusInternalServerError, "failed", "%s could not be saved: %v", host, err)
	}
	if err := p.open(bg, row, set); err != nil {
		_ = p.store.remove(bg, host)
		drop()
		return Place{}, ctlRefuse(http.StatusInternalServerError, "failed", "%s could not be added: %v", host, err)
	}
	x := p.At(host)
	if x == nil {
		return Place{}, noPlace(host)
	}
	x.Service.Asked()
	p.log.Info("docker: a server was added", "server", host)
	if p.History != nil {
		p.History.Record(history.Event{Kind: history.Docker, Object: host, Result: history.OK, Text: "Added Docker on " + host + " " + by, Link: atLink("/docker", host)})
	}
	for end := time.Now().Add(firstLook); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
		if !x.Service.Containers().At.IsZero() {
			break
		}
	}
	return x.place(), nil
}

// try connects to Docker on host, and says why that does not work.
func (p *Places) try(ctx context.Context, host string) (*placeSet, string, error) {
	fail := func(err error) (*placeSet, string, error) {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		code, why := sshProblem(host, err)
		return nil, "", cannotAdd(code, why)
	}
	look, err := p.tool().look(ctx, host)
	if err != nil {
		return fail(err)
	}
	if code, why := look.problem(host); code != "" {
		return nil, "", cannotAdd(code, why)
	}
	sv, hangUp, hungUp, err := p.connect(host, look.socket)
	if err != nil {
		return nil, "", ctlRefuse(http.StatusInternalServerError, "failed", "%v", err)
	}
	drop := func() { hangUp(); <-hungUp }
	for {
		st := sv.tunnel.state()
		if st.up {
			break
		}
		if st.tried || ctx.Err() != nil {
			drop()
			return fail(st.err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cl := NewClient(sv.tunnel.local)
	defer cl.Close()
	pctx, cancel := context.WithTimeout(ctx, 2*serverPing)
	defer cancel()
	version, err := cl.ping(pctx)
	switch {
	case err == nil && tooOld(version):
		drop()
		return nil, "", cannotAdd(codeOldDocker, oldDocker(host, version))
	case err != nil:
		drop()
		switch {
		case ctx.Err() != nil:
			return nil, "", ctx.Err()
		case look.answers:
			return nil, "", cannotAdd(codeSSH, noForwarding(host))
		}
		return nil, "", cannotAdd(codeNoDocker, "Docker is installed on "+host+", but it does not answer")
	}
	return &placeSet{server: sv, hangUp: hangUp, hungUp: hungUp}, look.socket, nil
}

// composeProjects are the projects whose compose files ferrybox has for a
// server, also when it could not be started.
func (p *Places) composeProjects(at string) []string {
	x := Compose{Control: &Control{ws: p.host.Workspace()}, ID: composeID(at)}
	return x.projects()
}

// Remove forgets a server and its history here. Nothing changes there. ask is
// for the dashboard, which confirms with a token.
func (p *Places) Remove(ctx context.Context, at string, ask bool, token, by string) (*ConfirmPlace, error) {
	if at == "" {
		return nil, ctlBad("This computer cannot be removed.")
	}
	p.mu.Lock()
	s, broken := p.servers[at], p.broken[at]
	p.mu.Unlock()
	if s == nil && broken == nil {
		return nil, noPlace(at)
	}
	if s != nil && slices.ContainsFunc(s.activity(), func(i activity.Item) bool { return i.State.Busy() }) {
		return nil, ctlRefuse(http.StatusConflict, "busy", "Something is still being done on %s. Wait for it, or cancel it.", at)
	}
	if ask {
		target := fmt.Sprintf("place %q", at)
		ok, err := p.tokens.Take(p.now(), token, target)
		if err != nil {
			return nil, err
		}
		if !ok {
			out := &ConfirmPlace{Code: "confirm_needed", Place: Place{At: at, Name: at, Kind: KindServer}, Projects: p.composeProjects(at)}
			if s != nil {
				out.Place = s.place()
			}
			files := ""
			if len(out.Projects) > 0 {
				files = " The compose files of " + strings.Join(out.Projects, ", ") + " go too, and ferrybox cannot change these projects after that."
			}
			out.Error = fmt.Sprintf("ferrybox forgets %s, with its charts, alerts and rules here. Nothing changes on %s.%s Send the request again with ?confirm=<token>.", at, at, files)
			out.Confirm, out.Expires = p.tokens.Issue(p.now(), target)
			return out, nil
		}
	}
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return nil, ctlRefuse(http.StatusServiceUnavailable, "stopping", "ferrybox is stopping.")
	}
	if p.servers[at] != s || p.broken[at] == nil && s == nil {
		p.mu.Unlock()
		return nil, noPlace(at) // somebody else was first
	}
	bg := context.WithoutCancel(ctx)
	if err := p.store.remove(bg, at); err != nil {
		p.mu.Unlock()
		return nil, ctlRefuse(http.StatusInternalServerError, "failed", "%s could not be removed: %v", at, err)
	}
	delete(p.servers, at)
	delete(p.broken, at)
	p.adding[at] = true // not again before this one is gone
	p.wg.Add(1)
	p.mu.Unlock()
	defer p.wg.Done()
	defer func() {
		p.mu.Lock()
		delete(p.adding, at)
		p.mu.Unlock()
	}()
	if s != nil {
		cctx, cancel := context.WithTimeout(bg, askFor)
		defer cancel()
		if err := s.close(cctx); err != nil && !errors.Is(err, context.Canceled) {
			p.log.Warn("docker: a server that was removed did not end well", "server", at, "err", err)
		}
	}
	if err := p.dropFiles(at); err != nil {
		p.log.Warn("docker: the history of a removed server is still there", "server", at, "err", err)
	}
	if err := os.RemoveAll(composeFolder(p.host.Workspace().Dir, composeID(at))); err != nil {
		p.log.Warn("docker: the compose files of a removed server are still there", "server", at, "err", err)
	}
	p.log.Info("docker: a server was removed", "server", at)
	if p.History != nil {
		p.History.Record(history.Event{Kind: history.Docker, Object: at, Result: history.OK, Text: "Removed Docker on " + at + " from ferrybox " + by,
			Detail: "nothing changed on the server", Link: "/docker"})
	}
	return nil, nil
}
