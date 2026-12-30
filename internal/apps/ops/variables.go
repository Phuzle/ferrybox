package ops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// KeepRevisions is how many of the newest secret revisions of an
// environment stay for undo. Every revision that a version still on a host
// was made with stays too (apps-api section 4).
const KeepRevisions = 20

// NextDeployment is what an answer that changed variables says.
const NextDeployment = "Saved. It takes effect with the next deployment."

const (
	maxChanges = 500
	maxReveal  = 200
)

// Variables is the body of GET …/variables, and of a change or an undo.
type Variables struct {
	Revision  int             `json:"revision"`
	Variables []apps.Variable `json:"variables"`
	// Live is the revision the running version was made with (0: nothing
	// runs yet). When it is older than Revision, the next deployment
	// brings the change.
	Live int `json:"live_revision"`
	// Next says when a change takes effect; set when something changed.
	Next string `json:"next,omitempty"`
}

// Revision is one revision in the history, and whether undo can go back to
// it (its secrets are still kept).
type Revision struct {
	apps.VariableRevision
	Undo bool `json:"undo"`
}

// History is the body of GET …/variables/history, newest first.
type History struct {
	Revisions []Revision `json:"revisions"`
}

// lookup is the environment named in r's path.
func (s *Service) lookup(r *http.Request) (apps.Environment, error) {
	app, env := r.PathValue("app"), r.PathValue("env")
	if !nameRE.MatchString(app) || !nameRE.MatchString(env) {
		return apps.Environment{}, refuse(http.StatusNotFound, "not_found", "No such app or environment.")
	}
	return s.Record.Environment(r.Context(), app, env)
}

func (s *Service) variables(ctx context.Context, e apps.Environment) (Variables, error) {
	vars, rev, err := s.Record.Variables(ctx, e.ID)
	if err != nil {
		return Variables{}, err
	}
	out := Variables{Revision: rev, Variables: vars}
	if e.Current > 0 {
		if v, err := s.Record.Version(ctx, e.ID, e.Current); err == nil {
			out.Live = v.Variables
		}
	}
	return out, nil
}

func (s *Service) serveVariables(w http.ResponseWriter, r *http.Request) error {
	e, err := s.lookup(r)
	if err != nil {
		return err
	}
	out, err := s.variables(r.Context(), e)
	if err != nil {
		return err
	}
	apps.WriteJSON(w, http.StatusOK, out)
	return nil
}

// serveSaveVariables applies {revision, changes}. A change with a secret
// value needs an unlocked page. 409 when revision is not the current one.
func (s *Service) serveSaveVariables(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Revision int                   `json:"revision"`
		Changes  []apps.VariableChange `json:"changes"`
	}
	if err := decode(w, r, &req); err != nil {
		return err
	}
	if len(req.Changes) == 0 || len(req.Changes) > maxChanges {
		return refuse(http.StatusBadRequest, "bad_request", "Send 1 to %d changes.", maxChanges)
	}
	// A name the plan would refuse is refused when saved; removing one is
	// always allowed, so an app that has it can go on (T-122 third).
	for _, c := range req.Changes {
		if c.Remove {
			continue
		}
		if err := apps.CheckVariableName(c.Name); err != nil {
			return refuse(http.StatusBadRequest, "bad_request", "%s", sentenceOf(err))
		}
	}
	if slices.ContainsFunc(req.Changes, func(c apps.VariableChange) bool { return c.Secret && c.Value != "" }) && !s.unlocked(r) {
		return errLocked
	}
	e, err := s.lookup(r)
	if err != nil {
		return err
	}
	return s.save(w, r, e, req.Revision, req.Changes, "Changed variables")
}

// save saves changes at revision and answers the variables after.
func (s *Service) save(w http.ResponseWriter, r *http.Request, e apps.Environment, revision int, changes []apps.VariableChange, what string) error {
	ctx := r.Context()
	next, err := s.Record.SaveVariables(ctx, e.ID, revision, changes)
	if err != nil {
		return err
	}
	if next != revision {
		if err := s.Prune(ctx, e.App, e.Name); err != nil {
			s.logger().Warn("apps: could not drop old secret revisions", "app", e.App, "environment", e.Name, "error", fmt.Sprintf("%T", err))
		}
		var names []string
		for _, c := range changes {
			n := c.Name
			if c.Secret {
				n += " (secret)"
			}
			names = append(names, n)
		}
		s.logger().Info("apps: variables changed", "app", e.App, "environment", e.Name, "revision", next)
		s.record(history.Event{Kind: history.Change, Object: e.App + "/" + e.Name, Result: history.Info,
			Text: what, Detail: shorten(strings.Join(names, ", ")), Link: appLink(e.App, e.Name)})
		s.changed(apps.ChangeVariables, e.ID)
	}
	out, err := s.variables(ctx, e)
	if err != nil {
		return err
	}
	if next != revision {
		out.Next = NextDeployment
	}
	apps.WriteJSON(w, http.StatusOK, out)
	return nil
}

func shorten(s string) string {
	if len(s) <= 200 {
		return s
	}
	cut := 200
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

// serveHistory answers the revisions with what changed (no secret values).
func (s *Service) serveHistory(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	e, err := s.lookup(r)
	if err != nil {
		return err
	}
	revs, err := s.Record.VariableHistory(ctx, e.ID)
	if err != nil {
		return err
	}
	kept, err := s.keptRevisions(ctx, e.ID)
	if err != nil {
		return err
	}
	out := History{Revisions: []Revision{}}
	for _, rv := range revs {
		out.Revisions = append(out.Revisions, Revision{rv, rv.Revision < e.Variables && canGoBack(revs, rv.Revision, kept)})
	}
	apps.WriteJSON(w, http.StatusOK, out)
	return nil
}

// at gives which variables there are at revision to, and whether each is a
// secret, from the history (newest first).
func at(revs []apps.VariableRevision, to int) map[string]bool {
	return apps.SecretsAt(revs, to)
}

// envSecretPrefix is what every secret id of env's revisions starts with:
// apps.EnvSecretID without the revision.
func (s *Service) envSecretPrefix(ctx context.Context, env int64) (string, error) {
	inst, err := s.Record.Installation(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(apps.EnvSecretID(inst, env, 0), "0"), nil
}

// keptRevisions gives the revisions of an environment whose secrets the
// store has (one List); nil when there is no secret store.
func (s *Service) keptRevisions(ctx context.Context, env int64) (map[int]bool, error) {
	if s.Secrets == nil {
		return nil, nil
	}
	prefix, err := s.envSecretPrefix(ctx, env)
	if err != nil {
		return nil, err
	}
	ids, err := s.Secrets.List()
	if err != nil {
		return nil, err
	}
	kept := map[int]bool{}
	for _, id := range ids {
		if rest, ok := strings.CutPrefix(id, prefix); ok {
			if n, err := strconv.Atoi(rest); err == nil {
				kept[n] = true
			}
		}
	}
	return kept, nil
}

// canGoBack says whether the secrets of revision to are still kept, or it
// had none. kept nil: no secret store, nothing to lose.
func canGoBack(revs []apps.VariableRevision, to int, kept map[int]bool) bool {
	if to == 0 || kept == nil || kept[to] {
		return true
	}
	for _, sec := range at(revs, to) {
		if sec {
			return false
		}
	}
	return true
}

// serveUndo makes a new revision equal to {to}. 409 when {revision}, the
// current one, moved; 410 when to's secrets are no longer kept.
func (s *Service) serveUndo(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var req struct {
		Revision int `json:"revision"`
		To       int `json:"to"`
	}
	if err := decode(w, r, &req); err != nil {
		return err
	}
	e, err := s.lookup(r)
	if err != nil {
		return err
	}
	if req.Revision != e.Variables {
		return fmt.Errorf("%w: the variables are at revision %d, not %d", apps.ErrChanged, e.Variables, req.Revision)
	}
	if req.To < 0 || req.To >= e.Variables {
		return refuse(http.StatusBadRequest, "bad_request", "Go back to an older revision than %d.", e.Variables)
	}
	revs, err := s.Record.VariableHistory(ctx, e.ID)
	if err != nil {
		return err
	}
	kept, err := s.keptRevisions(ctx, e.ID)
	if err != nil {
		return err
	}
	if !canGoBack(revs, req.To, kept) {
		return refuse(http.StatusGone, "too_old", "Revision %d is too old to go back to: its secrets are no longer kept.", req.To)
	}
	changes, err := s.undoChanges(ctx, e, revs, req.To)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		out, err := s.variables(ctx, e)
		if err != nil {
			return err
		}
		apps.WriteJSON(w, http.StatusOK, out)
		return nil
	}
	return s.save(w, r, e, req.Revision, changes, fmt.Sprintf("Went back to the variables of revision %d", req.To))
}

// undoChanges are the changes from the current revision to revision to. A
// name that was a secret in any revision after to comes back as a secret,
// with the old value: undo never turns a secret into a plain variable, whose
// value every page shows, also not one removed since (T-122 must 7).
func (s *Service) undoChanges(ctx context.Context, e apps.Environment, revs []apps.VariableRevision, to int) ([]apps.VariableChange, error) {
	want := map[string]string{}
	if to > 0 {
		vals, err := s.Record.Values(ctx, e.ID, to)
		if err != nil {
			return nil, err
		}
		for _, v := range vals {
			want[v.Name] = v.Value
		}
	}
	wantSecret := at(revs, to)
	have := map[string]string{}
	vals, err := s.Record.Values(ctx, e.ID, e.Variables)
	if err != nil {
		return nil, err
	}
	for _, v := range vals {
		have[v.Name] = v.Value
	}
	haveSecret := at(revs, e.Variables)
	laterSecret := map[string]bool{}
	for _, r := range revs {
		for _, d := range r.Changes {
			if r.Revision > to && d.Secret {
				laterSecret[d.Name] = true
			}
		}
	}
	var changes []apps.VariableChange
	for _, n := range slices.Sorted(maps.Keys(have)) {
		if _, ok := want[n]; !ok {
			changes = append(changes, apps.VariableChange{Name: n, Remove: true})
		}
	}
	for _, n := range slices.Sorted(maps.Keys(want)) {
		v, ok := have[n]
		secret := wantSecret[n] || haveSecret[n] || laterSecret[n]
		if !ok || v != want[n] || haveSecret[n] != secret {
			changes = append(changes, apps.VariableChange{Name: n, Value: want[n], Secret: secret})
		}
	}
	return changes, nil
}

// serveReveal answers the current values of the secrets named: the only
// answer with secret values, on an unlocked page.
func (s *Service) serveReveal(w http.ResponseWriter, r *http.Request) error {
	if !s.unlocked(r) {
		return errLocked
	}
	var req struct {
		Names []string `json:"names"`
	}
	if err := decode(w, r, &req); err != nil {
		return err
	}
	if len(req.Names) == 0 || len(req.Names) > maxReveal {
		return refuse(http.StatusBadRequest, "bad_request", "Name 1 to %d variables.", maxReveal)
	}
	e, err := s.lookup(r)
	if err != nil {
		return err
	}
	out, err := s.Record.Reveal(r.Context(), e.ID, req.Names)
	if err != nil {
		return err
	}
	s.record(history.Event{Kind: history.Change, Object: e.App + "/" + e.Name, Result: history.Info,
		Text: "Showed secret variables", Detail: shorten(strings.Join(slices.Sorted(maps.Keys(out.Values)), ", ")), Link: appLink(e.App, e.Name)})
	w.Header().Set("Cache-Control", "no-store")
	apps.WriteJSON(w, http.StatusOK, out)
	return nil
}

// Prune drops the secret revisions of an environment that are no longer
// needed: it keeps the newest KeepRevisions, every revision that a version
// still on one of its hosts was made with, that of the live version, and
// those of versions newer than every one placed (about to be deployed). It
// never drops the current revision or one made meanwhile. The engine calls
// it too, after a version leaves a host.
func (s *Service) Prune(ctx context.Context, app, env string) error {
	if s.Secrets == nil {
		return nil
	}
	e, err := s.Record.Environment(ctx, app, env)
	if err != nil {
		return err
	}
	keep := map[int]bool{}
	placed := map[int]bool{e.Current: true}
	newest := e.Current
	for _, h := range e.Hosts {
		ns, err := s.Record.VersionsOn(ctx, e.ID, h.Host)
		if err != nil {
			return err // keep everything when in doubt
		}
		for _, n := range ns {
			placed[n] = true
			newest = max(newest, n)
		}
	}
	versions, err := s.Record.Versions(ctx, e.ID)
	if err != nil {
		return err
	}
	for _, v := range versions {
		if placed[v.Number] || v.Number > newest {
			keep[v.Variables] = true
		}
	}
	prefix, err := s.envSecretPrefix(ctx, e.ID)
	if err != nil {
		return err
	}
	ids, err := s.Secrets.List()
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		rest, ok := strings.CutPrefix(id, prefix)
		if !ok {
			continue
		}
		n, err := strconv.Atoi(rest)
		if err != nil || keep[n] || n > e.Variables-KeepRevisions {
			continue
		}
		if err := s.Secrets.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sentenceOf is err's text as a sentence: a capital first, a stop last.
func sentenceOf(err error) string {
	t := strings.TrimSpace(err.Error())
	if t == "" {
		return "The name can't be a variable."
	}
	t = strings.ToUpper(t[:1]) + t[1:]
	if !strings.HasSuffix(t, ".") {
		t += "."
	}
	return t
}
