package docker

import (
	"fmt"
	"net/http"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// maxRules is more than anyone needs, and few enough for each round.
const maxRules = 100

// RuleList is the body of GET /v1/docker/rules: the user's own with the newest
// first, then the built-in ones. While Health is not healthy, rules about
// containers wait.
type RuleList struct {
	Health Health `json:"health"`
	Rules  []Rule `json:"rules"`
}

// NewRule is the body of POST /v1/docker/rules, and of …/preview without On.
type NewRule struct {
	Kind     RuleKind     `json:"kind"`
	Settings RuleSettings `json:"settings"`
	// On is true unless it is said to be false.
	On *bool `json:"on,omitempty"`
}

// RuleChange is the body of PATCH /v1/docker/rules/{id}. Settings are all of
// them, not only what changes.
type RuleChange struct {
	On       *bool         `json:"on,omitempty"`
	Settings *RuleSettings `json:"settings,omitempty"`
}

// Protection is the body of PUT /v1/docker/containers/{name}/protected, and
// with Name its answer.
type Protection struct {
	Name      string `json:"name,omitempty"`
	Protected *bool  `json:"protected"`
}

// ruleRoutes are on the socket and, behind the dashboard's session, on HTTP.
//
//	GET    /v1/docker/rules                          RuleList
//	POST   /v1/docker/rules                          NewRule: 201 with a RuleDetail
//	POST   /v1/docker/rules/preview                  NewRule: Preview. It does nothing
//	GET    /v1/docker/rules/{id}                     RuleDetail; "tests" and "repair" are built in
//	PATCH  /v1/docker/rules/{id}                     RuleChange: RuleDetail
//	DELETE /v1/docker/rules/{id}                     204; not a built-in one
//	PUT    /v1/docker/containers/{name}/protected    Protection, both ways
//
// Errors are a Refusal, as Control's are.
func (x *Rules) ruleRoutes() []api.Route {
	on := func(pattern string, h func(w http.ResponseWriter, r *http.Request) (int, any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code, v, err := h(w, r)
			switch {
			case err != nil:
				x.Control.answer(w, err)
			case v == nil:
				w.WriteHeader(code)
			default:
				api.WriteJSON(w, code, v)
			}
		})}
	}
	return []api.Route{
		on("GET /v1/docker/rules", func(http.ResponseWriter, *http.Request) (int, any, error) { return http.StatusOK, x.list(), nil }),
		on("POST /v1/docker/rules", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var q NewRule
			if err := readControl(w, r, &q); err != nil {
				return 0, nil, err
			}
			d, err := x.add(q)
			return http.StatusCreated, d, err
		}),
		on("POST /v1/docker/rules/preview", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var q NewRule
			if err := readControl(w, r, &q); err != nil {
				return 0, nil, err
			}
			if err := q.Settings.check(q.Kind); err != nil {
				return 0, nil, err
			}
			p, err := x.preview(r.Context(), q.Kind, q.Settings)
			return http.StatusOK, p, err
		}),
		on("GET /v1/docker/rules/{id}", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			d, err := x.detail(r.PathValue("id"))
			return http.StatusOK, d, err
		}),
		on("PATCH /v1/docker/rules/{id}", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var q RuleChange
			if err := readControl(w, r, &q); err != nil {
				return 0, nil, err
			}
			d, err := x.change(r.PathValue("id"), q)
			return http.StatusOK, d, err
		}),
		on("DELETE /v1/docker/rules/{id}", func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
			return http.StatusNoContent, nil, x.remove(r.PathValue("id"))
		}),
		on("PUT /v1/docker/containers/{name}/protected", func(w http.ResponseWriter, r *http.Request) (int, any, error) {
			var q Protection
			if err := readControl(w, r, &q); err != nil {
				return 0, nil, err
			}
			if q.Protected == nil || q.Name != "" {
				return 0, nil, ctlBad(`Say {"protected": true} or false.`)
			}
			p, err := x.protect(r.PathValue("name"), *q.Protected)
			return http.StatusOK, p, err
		}),
	}
}

func (x *Rules) list() RuleList {
	_, st := x.Engine.Client()
	x.mu.Lock()
	defer x.mu.Unlock()
	out := RuleList{Health: st.Health, Rules: []Rule{}}
	for _, r := range x.sorted() {
		out.Rules = append(out.Rules, r.view())
	}
	return out
}

func noRule(id string) error {
	return ctlRefuse(http.StatusNotFound, "not_found", "There is no rule %s.", short60(id))
}

func (x *Rules) detail(id string) (RuleDetail, error) {
	x.mu.Lock()
	r := x.rules[id]
	if r == nil {
		x.mu.Unlock()
		return RuleDetail{}, noRule(id)
	}
	d := RuleDetail{Rule: r.view()}
	x.mu.Unlock()
	var err error
	d.Log, err = x.db.log(id)
	return d, err
}

// canWork refuses a rule that could never do anything, or not what it says.
func (x *Rules) canWork(kind RuleKind, s *RuleSettings) error {
	if kind == RuleTests || kind == RuleRepair || !s.stops(kind) {
		return nil
	}
	var kept []string
	for _, c := range x.Engine.Containers().Containers {
		if !s.about(kind, &c) {
			continue
		}
		if !c.Protected {
			kept = nil
			break
		}
		kept = append(kept, c.Name)
	}
	if len(kept) > 0 {
		are := "is"
		if len(kept) > 1 {
			are = "are"
		}
		return ctlRefuse(http.StatusConflict, "protected", "%s %s protected, so a rule cannot stop, restart or limit it.", namesText(kept), are)
	}
	if _, st := x.Engine.Client(); s.Do == doLimit && st.Machine != nil && s.Cores >= float64(st.Machine.CPUs) {
		return ctlBad("Docker's machine has %s: a limit has to be less.", coresText(float64(st.Machine.CPUs)))
	}
	return nil
}

func (x *Rules) add(q NewRule) (RuleDetail, error) {
	if q.Kind == RuleTests || q.Kind == RuleRepair {
		return RuleDetail{}, ctlBad("The rule %q is there already: turn it on or change it.", q.Kind)
	}
	if err := q.Settings.check(q.Kind); err != nil {
		return RuleDetail{}, err
	}
	if err := x.canWork(q.Kind, &q.Settings); err != nil {
		return RuleDetail{}, err
	}
	now := x.now()
	r := &rule{id: newRuleID(), kind: q.Kind, on: q.On == nil || *q.On, set: q.Settings, made: now, state: ruleState{Handled: now}}
	x.saving.Lock()
	defer x.saving.Unlock()
	x.mu.Lock()
	many := len(x.rules) >= maxRules
	x.mu.Unlock()
	if many {
		return RuleDetail{}, ctlRefuse(http.StatusConflict, "too_many", "There are %d rules already. Delete one first.", maxRules)
	}
	if err := x.db.save(r); err != nil {
		return RuleDetail{}, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.rules[r.id] = r
	x.log.Info("docker: a new rule", "rule", r.id, "is", r.set.text(r.kind), "on", r.on)
	return RuleDetail{Rule: r.view(), Log: []Did{}}, nil
}

func (x *Rules) change(id string, q RuleChange) (RuleDetail, error) {
	if q.On == nil && q.Settings == nil {
		return RuleDetail{}, ctlBad(`Say what to change: "on" or "settings".`)
	}
	x.mu.Lock()
	r := x.rules[id]
	x.mu.Unlock()
	if r == nil {
		return RuleDetail{}, noRule(id)
	}
	if q.Settings != nil {
		if err := q.Settings.check(r.kind); err != nil {
			return RuleDetail{}, err
		}
		if err := x.canWork(r.kind, q.Settings); err != nil {
			return RuleDetail{}, err
		}
	}
	if err := x.put(r, q); err != nil {
		return RuleDetail{}, err
	}
	return x.detail(id)
}

// put changes a rule. What it does now ends, and what was before now is not
// made up for.
func (x *Rules) put(r *rule, q RuleChange) error {
	x.saving.Lock()
	defer x.saving.Unlock()
	now := x.now()
	x.mu.Lock()
	if x.rules[r.id] != r {
		x.mu.Unlock()
		return noRule(r.id)
	}
	next := *r
	if q.On != nil {
		next.on = *q.On
	}
	if q.Settings != nil {
		next.set = *q.Settings
	}
	if next.on == r.on && next.set == r.set {
		x.mu.Unlock()
		return nil
	}
	next.state = ruleState{Handled: now}
	if r.stop != nil {
		r.stop()
	}
	x.mu.Unlock()
	if err := x.db.save(&next); err != nil {
		return err
	}
	x.mu.Lock()
	turned := next.on && !r.on
	r.on, r.set, r.state, r.again = next.on, next.set, next.state, time.Time{}
	for _, b := range x.watch.boxes {
		delete(b.full, r.id)
	}
	// What it stopped stays with it, unless the time to start it has passed
	// meanwhile, or it does not start anything any more.
	var free []string
	for name, b := range r.stopped {
		if r.set.StartAt == "" || turned && !r.set.offUntil(b.period.In(x.zone())).After(now) {
			delete(r.stopped, name)
			free = append(free, name)
		}
	}
	x.log.Info("docker: a rule was changed", "rule", r.id, "is", r.set.text(r.kind), "on", r.on)
	x.mu.Unlock()
	for _, name := range free {
		if err := x.db.release(r.id, name); err != nil {
			return err
		}
	}
	return nil
}

func (x *Rules) remove(id string) error {
	x.saving.Lock()
	defer x.saving.Unlock()
	x.mu.Lock()
	r := x.rules[id]
	switch {
	case r == nil:
		x.mu.Unlock()
		return noRule(id)
	case r.builtIn():
		x.mu.Unlock()
		return ctlRefuse(http.StatusConflict, "built_in", "This rule is part of ferrybox. Turn it off instead.")
	}
	if r.stop != nil {
		r.stop()
	}
	x.mu.Unlock()
	if err := x.db.remove(id); err != nil {
		return err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.rules, id)
	for k := range x.acted {
		if k.rule == id {
			delete(x.acted, k)
		}
	}
	x.log.Info("docker: a rule was deleted", "rule", id, "was", r.set.text(r.kind))
	return nil
}

// protect says that no rule touches a container, or that they may. It is kept
// by name, for the next container that has it.
func (x *Rules) protect(ref string, on bool) (Protection, error) {
	d, err := x.Engine.find(ref)
	if err != nil {
		return Protection{}, ctlRefuse(http.StatusNotFound, "not_found", "There is no container %s.", short60(ref))
	}
	if err := x.db.protect(d.Name, on); err != nil {
		return Protection{}, fmt.Errorf("could not save it: %w", err)
	}
	x.Engine.protect(d.Name, on)
	x.log.Info("docker: protection was changed", "container", d.Name, "protected", on)
	return Protection{Name: d.Name, Protected: &on}, nil
}

// spared are the protected containers that the rule is about.
func spared(kind RuleKind, s *RuleSettings, all []Container) []string {
	out := []string{}
	if !s.stops(kind) {
		return out
	}
	for i := range all {
		if s.about(kind, &all[i]) && all[i].Protected {
			out = append(out, all[i].Name)
		}
	}
	return out
}
