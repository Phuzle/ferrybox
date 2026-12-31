package code

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// How often a source is asked for its newest commit; after errors it is
// asked less and less, down to once an hour.
const (
	lookEvery = time.Minute
	lookMost  = time.Hour
)

// wait is when an app's source is asked again.
type wait struct {
	fails int
	until time.Time
}

// seen is an environment's row of apps_code_seen.
type seen struct {
	revision, told, tried, problem string
	at                             time.Time
}

func readSeen(ctx context.Context, st *apps.Store, env int64) (seen, error) {
	var x seen
	var at string
	err := st.DB.QueryRowContext(ctx, `SELECT revision, told, tried, problem, seen_at FROM apps_code_seen WHERE environment_id = ?`, env).
		Scan(&x.revision, &x.told, &x.tried, &x.problem, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return seen{}, nil
	}
	x.at, _ = time.Parse(time.RFC3339Nano, at)
	return x, err
}

func (s *Service) saveSeen(ctx context.Context, st *apps.Store, env int64, x seen) error {
	_, err := st.DB.ExecContext(ctx, `INSERT INTO apps_code_seen (environment_id, revision, told, tried, problem, seen_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (environment_id) DO UPDATE SET revision = excluded.revision, told = excluded.told, tried = excluded.tried, problem = excluded.problem, seen_at = excluded.seen_at`,
		env, x.revision, x.told, x.tried, x.problem, s.now().UTC().Format(time.RFC3339Nano))
	return err
}

// lookNow has the next look come at once.
func (s *Service) lookNow() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Look asks each app's source once for its newest commit, and for a new one
// tells the user or deploys it, as the environment is set.
func (s *Service) Look(ctx context.Context) error {
	s.lookMu.Lock()
	defer s.lookMu.Unlock()
	st := s.Apps.Store()
	if st == nil {
		return nil
	}
	list, err := st.Apps(ctx, "")
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, a := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if a.Source.Kind != apps.SourceCode {
			continue
		}
		have[a.Name] = true
		w := s.looks[a.Name]
		if w == nil {
			w = &wait{}
			s.looks[a.Name] = w
		}
		if s.now().Before(w.until) {
			continue
		}
		commit, lookErr := s.src.Latest(ctx, a.Source)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if lookErr != nil {
			w.fails++
			w.until = s.now().Add(min(lookEvery<<min(w.fails, 6), lookMost))
		} else {
			*w = wait{}
		}
		for _, e := range a.Environments {
			if err := s.look(ctx, st, a, e, commit, lookErr); err != nil {
				return err
			}
		}
	}
	for name := range s.looks {
		if !have[name] {
			delete(s.looks, name)
		}
	}
	return nil
}

// look does what environment e of a needs for commit.
func (s *Service) look(ctx context.Context, st *apps.Store, a apps.App, e apps.Environment, commit string, lookErr error) error {
	if e.Current == 0 {
		return nil // never deployed: the first time is a person's
	}
	x, err := readSeen(ctx, st, e.ID)
	if err != nil {
		return err
	}
	was := x
	defer func() {
		if x.revision != was.revision || x.problem != was.problem {
			s.Apps.Changed(apps.ChangeApps, 0)
		}
	}()
	if lookErr != nil {
		x.problem = apps.Sentence(lookErr.Error())
		return s.saveSeen(ctx, st, e.ID, x)
	}
	x.revision, x.problem = commit, ""
	live, err := st.Version(ctx, e.ID, e.Current)
	if err != nil {
		return err
	}
	if live.From.Revision == commit {
		return s.saveSeen(ctx, st, e.ID, x)
	}
	why := ""
	if e.Updates == apps.UpdateDeploy {
		if x.tried == commit {
			return s.saveSeen(ctx, st, e.ID, withProblem(x, was.problem))
		}
		// Written down first: whatever happens now, it is tried once.
		x.tried = commit
		if err := s.saveSeen(ctx, st, e.ID, x); err != nil {
			return err
		}
		if why = s.deploy(ctx, st, a, e, live); why == "" {
			x.told = commit // its deployment tells how it went
			return s.saveSeen(ctx, st, e.ID, x)
		}
		x.problem = apps.Sentence("not deployed by itself: " + why)
	}
	if x.told != commit && s.Notify != nil {
		ev := notify.Event{Kind: notify.AppsVersionNew, Severity: notify.Info, Key: apps.NewVersionKey(a.Name, e.Name), Link: "/apps/" + a.Name + "/" + e.Name,
			Title: fmt.Sprintf("%s %s: a new commit on %s", a.Name, e.Name, a.Source.Branch), Body: "Commit " + short(commit) + " is not deployed. Look at its plan, then deploy it."}
		if why != "" {
			ev.Severity, ev.Body = notify.Warning, "Commit "+short(commit)+" waits for you: "+why+"."
		}
		if err := s.Notify.Post(ctx, ev); err != nil {
			return err
		}
	}
	x.told = commit
	return s.saveSeen(ctx, st, e.ID, x)
}

func withProblem(x seen, p string) seen { x.problem = p; return x }

func short(commit string) string { return commit[:min(len(commit), 7)] }

// deploy puts the source's newest commit online without a person, and says
// why it did not. It goes only from a live version to one with newer images
// and nothing else (apps.OnlyImages).
func (s *Service) deploy(ctx context.Context, st *apps.Store, a apps.App, e apps.Environment, live apps.Version) string {
	eng := s.Apps.Engine()
	if eng == nil {
		return "ferrybox is still starting"
	}
	if e.Stopped {
		return "the app is stopped"
	}
	if e.Deployment == nil || e.Deployment.State != apps.StateLive {
		return "the last deployment did not end live"
	}
	p, err := eng.PlanUpdate(ctx, a.Name, e.Name)
	switch {
	case err != nil:
		return trimDot(err.Error())
	case p.Refused != "":
		return trimDot(p.Refused)
	case p.To == nil || p.Confirm == "" || p.From != live.Number:
		return "the app changed meanwhile"
	}
	if why := apps.OnlyImages(&live, p.To); why != "" {
		return why
	}
	// The yes may be gone since the look began.
	now, err := st.Environment(ctx, a.Name, e.Name)
	if err != nil {
		return err.Error()
	}
	if now.ID != e.ID || now.Updates != apps.UpdateDeploy || now.Current != live.Number || now.Stopped {
		return "the app changed meanwhile"
	}
	if _, err := eng.DeployAs(ctx, p.Confirm, "source"); err != nil {
		return trimDot(err.Error())
	}
	return ""
}

func trimDot(s string) string {
	for len(s) > 0 && s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	return s
}

// ---- Routes

// SeenAt is what is known of an environment's newest commit.
type SeenAt struct {
	Updates apps.UpdateMode `json:"updates"`
	// Live is the commit that runs, New the newest one when it is another.
	Live    string     `json:"live,omitempty"`
	New     string     `json:"new,omitempty"`
	Problem string     `json:"problem,omitempty"`
	At      *time.Time `json:"at,omitempty"`
}

// getSeen: what is new at an environment's source, as the last look found it.
func (s *Service) getSeen(w http.ResponseWriter, r *http.Request) {
	st := s.store(w)
	if st == nil {
		return
	}
	e, err := st.Environment(r.Context(), r.PathValue("app"), r.PathValue("env"))
	if err != nil {
		writeErr(w, err)
		return
	}
	x, err := readSeen(r.Context(), st, e.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := SeenAt{Updates: e.Updates, Problem: x.problem}
	if e.Current > 0 {
		v, err := st.Version(r.Context(), e.ID, e.Current)
		if err != nil {
			writeErr(w, err)
			return
		}
		if v.From.Source.Kind == apps.SourceCode {
			out.Live = v.From.Revision
		}
		if x.revision != out.Live {
			out.New = x.revision
		}
	}
	if !x.at.IsZero() {
		out.At = &x.at
	}
	apps.WriteJSON(w, http.StatusOK, out)
}

// setUpdates is PATCH E: what a new commit does. "Deploy by itself" takes an
// unlocked page and a yes that names the source, the branch and the
// environment.
func (s *Service) setUpdates(w http.ResponseWriter, r *http.Request) {
	st := s.store(w)
	if st == nil {
		return
	}
	var body struct {
		Updates apps.UpdateMode `json:"updates"`
	}
	if !readBody(w, r, &body) {
		return
	}
	a, err := st.App(r.Context(), r.PathValue("app"))
	if err != nil {
		writeErr(w, err)
		return
	}
	e, err := st.Environment(r.Context(), a.Name, r.PathValue("env"))
	if err != nil {
		writeErr(w, err)
		return
	}
	switch body.Updates {
	case apps.UpdateTell:
	case apps.UpdateDeploy:
		if !s.unlocked(w, r, "To let ferrybox deploy by itself, type your dashboard password.") {
			return
		}
		if a.Source.Kind != apps.SourceCode {
			apps.WriteError(w, http.StatusConflict, "wrong_kind", a.Name+" does not come from code, so there are no new commits to deploy.")
			return
		}
		from := place(a.Source)
		target := fmt.Sprintf("deploy by itself: %d %q %q branch %q", e.ID, a.Source.Via, from, a.Source.Branch)
		if !s.confirmed(w, r, target, fmt.Sprintf("Deploy each new commit on %s of %s to %s %s without asking? Everyone who can push there can then change which version of its images runs. A commit that changes anything else in the compose file still waits for you.", a.Source.Branch, from, a.Name, e.Name)) {
			return
		}
		// What is new already was told of: it stays a person's.
		if x, err := readSeen(r.Context(), st, e.ID); err == nil && x.revision != "" {
			x.tried = x.revision
			if err := s.saveSeen(r.Context(), st, e.ID, x); err != nil {
				writeErr(w, err)
				return
			}
		}
	default:
		apps.WriteError(w, http.StatusBadRequest, "bad_request", `updates is "tell" or "deploy"`)
		return
	}
	if err := st.UpdateEnvironment(r.Context(), e.ID, body.Updates, e.Rehearsal); err != nil {
		writeErr(w, err)
		return
	}
	s.Apps.Changed(apps.ChangeApps, 0)
	if e, err = st.Environment(r.Context(), a.Name, e.Name); err != nil {
		writeErr(w, err)
		return
	}
	apps.WriteJSON(w, http.StatusOK, e)
}

func place(s apps.SourceRef) string {
	return s.Repo + s.Folder + s.URL // Clean leaves one of them
}
