// Package github is ferrybox's own GitHub App: private, made from a
// manifest on the user's account, with leave to read code and to set commit
// statuses in the repos the user picks, and nothing else. It asks GitHub;
// GitHub never calls it (no webhook).
package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/code"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Service is the App in the daemon. Make it with New.
type Service struct {
	Apps *apps.Daemon
	// Unlocked says whether a request from the dashboard comes from a page
	// the password unlocked (webterm's). nil: none is.
	Unlocked func(*http.Request) bool
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// API is GitHub's API; "" is the real one. Tests put a fake there.
	API  string
	HTTP *http.Client

	tokens confirm.Tokens
	log    *slog.Logger
	wg     sync.WaitGroup // commit statuses on their way
	stop   context.Context
	retry  time.Duration // between tries of a status; tests make it short

	mu     sync.Mutex
	begun  []begun            // makes that were begun and not ended
	given  map[string]granted // tokens GitHub gave
	asked  map[string]answer  // answers with an ETag
	saving sync.Mutex         // one App is made at a time
}

var _ code.App = (*Service)(nil)

// New gives the service, which hears of each deployment that ended.
func New(d *apps.Daemon) *Service {
	s := &Service{Apps: d, given: map[string]granted{}, asked: map[string]answer{}, retry: 20 * time.Second, log: slog.New(slog.DiscardHandler), stop: context.Background()}
	d.UseEnded(s.ended)
	return s
}

// Name is the service's name in the daemon's log.
func (s *Service) Name() string { return "apps-github" }

// Start comes before the engine's: from then on deployments end.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.log = h.Logger()
	var cancel context.CancelFunc
	s.stop, cancel = context.WithCancel(context.WithoutCancel(ctx))
	return func(context.Context) error {
		cancel()
		s.wg.Wait()
		return nil
	}, nil
}

// Routes are on HTTP, behind the dashboard session; none gives a secret.
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/apps/github", Handler: http.HandlerFunc(s.get)},
		{Pattern: "POST /v1/apps/github/manifest", Handler: http.HandlerFunc(s.begin)},
		{Pattern: "POST /v1/apps/github/callback", Handler: http.HandlerFunc(s.callback)},
		{Pattern: "GET /v1/apps/github/repos", Handler: http.HandlerFunc(s.listRepos)},
		{Pattern: "DELETE /v1/apps/github", Handler: http.HandlerFunc(s.forget)},
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// KeySecretID is the secret store id of the App's private key.
func KeySecretID(installation string) string { return "app-github:" + installation }

// app is the App's record.
type app struct {
	ID    int64
	Slug  string
	Name  string
	Owner string
	Org   bool
}

// errNoApp: there is no App yet.
var errNoApp = errors.New("ferrybox has no GitHub App: make it under Code and images")

func (s *Service) app(ctx context.Context) (app, error) {
	st := s.Apps.Store()
	if st == nil {
		return app{}, errors.New("ferrybox is still starting: try again")
	}
	var a app
	err := st.DB.QueryRowContext(ctx, `SELECT app_id, slug, name, owner, org FROM apps_github WHERE id = 1`).Scan(&a.ID, &a.Slug, &a.Name, &a.Owner, &a.Org)
	if errors.Is(err, sql.ErrNoRows) {
		return app{}, errNoApp
	}
	return a, err
}

// key gives the App's private key, for signing only.
func (s *Service) key(ctx context.Context) ([]byte, error) {
	st := s.Apps.Store()
	inst, err := st.Installation(ctx)
	if err != nil {
		return nil, err
	}
	b, err := st.Secrets.Get(KeySecretID(inst))
	if errors.Is(err, store.ErrNotFound) {
		return nil, errors.New("the GitHub App's key is not in this Mac's secret store any more: remove the App here and make a new one")
	}
	return b, err
}

// save keeps the App and its key, both or none.
func (s *Service) save(ctx context.Context, a app, key []byte) error {
	st := s.Apps.Store()
	inst, err := st.Installation(ctx)
	if err != nil {
		return err
	}
	id := KeySecretID(inst)
	// A key without a record is what a killed ferrybox left.
	if err := st.Secrets.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err := st.Secrets.Put(id, key); err != nil {
		return fmt.Errorf("the secret store did not take the key: %w", err)
	}
	_, err = st.DB.ExecContext(ctx, `INSERT INTO apps_github (id, app_id, slug, name, owner, org, made_at) VALUES (1, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Slug, a.Name, a.Owner, a.Org, s.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		_ = st.Secrets.Delete(id)
	}
	return err
}

// ---- Routes

// Installation is an account that gave the App repos.
type Installation struct {
	ID      int64  `json:"id"`
	Account string `json:"account"`
	All     bool   `json:"all,omitempty"` // every repo, also later ones
}

// Status is GET /v1/apps/github: never with a secret.
type Status struct {
	Made  bool   `json:"made"`
	Name  string `json:"name,omitempty"`
	Owner string `json:"owner,omitempty"`
	// URL is the App's settings on GitHub, InstallURL where repos are picked.
	URL           string         `json:"url,omitempty"`
	InstallURL    string         `json:"install_url,omitempty"`
	Installations []Installation `json:"installations"`
	Problem       string         `json:"problem,omitempty"` // GitHub could not be asked, in words
}

func (a app) settings() string {
	if a.Org {
		return "https://github.com/organizations/" + a.Owner + "/settings/apps/" + a.Slug
	}
	return "https://github.com/settings/apps/" + a.Slug
}

func (s *Service) status(ctx context.Context) (Status, error) {
	a, err := s.app(ctx)
	if errors.Is(err, errNoApp) {
		return Status{Installations: []Installation{}}, nil
	}
	if err != nil {
		return Status{}, err
	}
	out := Status{Made: true, Name: a.Name, Owner: a.Owner, URL: a.settings(), InstallURL: "https://github.com/apps/" + a.Slug + "/installations/new", Installations: []Installation{}}
	list, err := s.installations(ctx, a)
	if err != nil {
		out.Problem = apps.Sentence(err.Error())
	}
	for _, x := range list {
		out.Installations = append(out.Installations, Installation{ID: x.ID, Account: x.Account.Login, All: x.Selection == "all"})
	}
	return out, nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	out, err := s.status(r.Context())
	if err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	apps.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) listRepos(w http.ResponseWriter, r *http.Request) {
	repos, more, err := s.repos(r.Context())
	switch {
	case errors.Is(err, errNoApp):
		apps.WriteError(w, http.StatusConflict, "no_app", err.Error())
	case err != nil:
		apps.WriteError(w, http.StatusBadGateway, "no_answer", err.Error())
	default:
		apps.WriteJSON(w, http.StatusOK, struct {
			Repos []code.Repo `json:"repos"`
			More  bool        `json:"more,omitempty"`
		}{repos, more})
	}
}

// forget drops the key and the record here. The App on GitHub is the user's
// to delete: ferrybox may not.
func (s *Service) forget(w http.ResponseWriter, r *http.Request) {
	a, err := s.app(r.Context())
	if errors.Is(err, errNoApp) {
		apps.WriteError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	st := s.Apps.Store()
	list, err := st.Apps(r.Context(), "")
	if err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	for _, x := range list {
		if x.Source.Via == apps.ViaApp {
			apps.WriteError(w, http.StatusConflict, "in_use", x.Name+" gets its code through the GitHub App. Change its source first, under its Settings.")
			return
		}
	}
	target := fmt.Sprintf("forget the GitHub App %d", a.ID)
	what := fmt.Sprintf("Remove the GitHub App %s from ferrybox? Its key is deleted here. The App itself stays on GitHub until you delete it there: %s", a.Name, a.settings())
	tok := r.URL.Query().Get("confirm")
	if tok == "" {
		t, exp := s.tokens.Issue(s.now(), target)
		apps.WriteJSON(w, http.StatusConflict, apps.ErrorAnswer{Error: what, Code: "confirm_needed", Confirm: t, Expires: &exp})
		return
	}
	if ok, err := s.tokens.Take(s.now(), tok, target); !ok || err != nil {
		apps.WriteError(w, http.StatusConflict, "confirm_stale", "That token is not for this, or it is used or old: ask again.")
		return
	}
	inst, err := st.Installation(r.Context())
	if err == nil {
		err = st.Secrets.Delete(KeySecretID(inst)) // first: a record without a key says so, a key without a record is forgotten
		if errors.Is(err, store.ErrNotFound) {
			err = nil
		}
	}
	if err == nil {
		_, err = st.DB.ExecContext(r.Context(), `DELETE FROM apps_github WHERE id = 1`)
	}
	if err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	s.mu.Lock()
	clear(s.given)
	clear(s.asked)
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// unlocked answers 423 unless r comes from an unlocked page or the socket.
func (s *Service) unlocked(w http.ResponseWriter, r *http.Request) bool {
	if !api.ViaHTTP(r.Context()) || s.Unlocked != nil && s.Unlocked(r) {
		return true
	}
	apps.WriteError(w, http.StatusLocked, "locked", "To make the GitHub App, type your dashboard password: ferrybox keeps its key.")
	return false
}

// readBody reads a request's JSON. The error never repeats what was sent.
func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apps.WriteError(w, http.StatusBadRequest, "bad_request", "the request makes no sense")
		return false
	}
	return true
}

// login is a GitHub account's name, slug an App's.
var (
	login = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	slug  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,99})$`)
)
