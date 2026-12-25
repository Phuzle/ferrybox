package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/exec"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// Defaults of Service.
const (
	DefaultHealthTTL    = 30 * time.Second
	DefaultViewTTL      = 3 * time.Second
	DefaultCheckTimeout = 5 * time.Second
	DefaultWorkers      = 4
)

// Service is the daemon service behind the dashboard's Contexts tab: the
// kubeconfig's contexts (kubectl config view, cached ViewTTL) with their
// health, checked in the background (at most Workers at once, cached
// HealthTTL), and switching the current context.
type Service struct {
	// Paths default to DefaultPaths(). The daemon (under launchd) has no
	// $KUBECONFIG, so it reads ~/.kube/config.
	Paths Paths
	// KubectlPath finds kubectl at each use ("" = not installed); nil means
	// exec.LookPath.
	KubectlPath func() string
	// Env is kubectl's environment (aws on its PATH); nil means this
	// process's.
	Env          func() []string
	Now          func() time.Time
	HealthTTL    time.Duration
	ViewTTL      time.Duration
	CheckTimeout time.Duration
	Workers      int

	once   sync.Once
	sem    chan struct{}
	mu     sync.Mutex
	ctx    context.Context
	log    *slog.Logger
	view   *View
	viewAt time.Time
	health map[string]*healthEntry

	confirms confirm.Tokens
	removing sync.Mutex // one removal at a time
}

type healthEntry struct {
	server  string // the server it was checked against
	h       Health
	running bool
}

// Name implements daemon.Service.
func (s *Service) Name() string { return "kube" }

func (s *Service) defaults() {
	s.once.Do(func() {
		if s.Paths.Home == "" {
			if p, err := DefaultPaths(); err == nil {
				s.Paths = p
			}
		}
		if s.Now == nil {
			s.Now = time.Now
		}
		if s.HealthTTL <= 0 {
			s.HealthTTL = DefaultHealthTTL
		}
		if s.ViewTTL <= 0 {
			s.ViewTTL = DefaultViewTTL
		}
		if s.CheckTimeout <= 0 {
			s.CheckTimeout = DefaultCheckTimeout
		}
		if s.Workers <= 0 {
			s.Workers = DefaultWorkers
		}
		s.sem = make(chan struct{}, s.Workers)
		s.health = map[string]*healthEntry{}
		if s.ctx == nil {
			s.ctx = context.Background()
		}
		if s.log == nil {
			s.log = slog.New(slog.DiscardHandler)
		}
	})
}

// Start implements daemon.Service. Nothing runs until a screen asks.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.ctx, s.log = ctx, h.Logger().With("service", s.Name())
	s.mu.Unlock()
	s.defaults()
	return func(context.Context) error { cancel(); return nil }, nil
}

// Kubectl is kubectl as the service runs it; Path is "" when it is not
// installed.
func (s *Service) Kubectl() Kubectl {
	s.defaults()
	k := Kubectl{}
	if s.KubectlPath != nil {
		k.Path = s.KubectlPath()
	} else if p, err := exec.LookPath("kubectl"); err == nil {
		k.Path = p
	}
	if s.Env != nil {
		k.Env = s.Env()
	}
	k.Config = s.Paths.Env
	return k
}

// File is the kubeconfig file ferrybox writes.
func (s *Service) File() string {
	s.defaults()
	return s.Paths.ConfigFile()
}

// Forget drops the cached view (after the kubeconfig changed).
func (s *Service) Forget() {
	s.defaults()
	s.mu.Lock()
	s.view = nil
	s.mu.Unlock()
}

// View is the kubeconfig's contexts, without health; cached ViewTTL.
func (s *Service) View(ctx context.Context, fresh bool) (View, error) {
	s.defaults()
	s.mu.Lock()
	if v := s.view; v != nil && !fresh && s.Now().Sub(s.viewAt) < s.ViewTTL {
		s.mu.Unlock()
		return *v, nil
	}
	s.mu.Unlock()
	v, err := s.Kubectl().View(ctx)
	if err != nil {
		return View{}, err
	}
	s.mu.Lock()
	s.view, s.viewAt = &v, s.Now()
	s.mu.Unlock()
	return v, nil
}

// Lookup is context name, from the cached view (read again when stale).
func (s *Service) Lookup(ctx context.Context, name string) (Context, bool) {
	v, err := s.View(ctx, false)
	if err != nil {
		return Context{}, false
	}
	return v.Find(name)
}

// Contexts is the view with each context's health: the cached result,
// HealthChecking while a check runs. A context not checked within
// HealthTTL (every one with recheck) gets a check started in the
// background.
func (s *Service) Contexts(ctx context.Context, recheck bool) (View, error) {
	v, err := s.View(ctx, recheck)
	if err != nil {
		return v, err
	}
	k := s.Kubectl()
	now := s.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := View{Current: v.Current, Contexts: make([]Context, len(v.Contexts))}
	for i, c := range v.Contexts {
		e := s.health[c.Name]
		if e == nil || e.server != c.Server {
			e = &healthEntry{server: c.Server}
			s.health[c.Name] = e
		}
		stale := e.h.Checked.IsZero() || now.Sub(e.h.Checked) >= s.HealthTTL
		if !e.running && (stale || recheck) {
			e.running = true
			go s.check(k, c.Name, e)
		}
		c.Health = e.h
		if e.running {
			c.Health = Health{State: HealthChecking, Checked: e.h.Checked}
		}
		out.Contexts[i] = c
	}
	// Forget contexts no longer in the kubeconfig.
	for name, e := range s.health {
		if _, ok := v.Find(name); !ok && !e.running {
			delete(s.health, name)
		}
	}
	return out, nil
}

// check runs one /readyz check, at most Workers at once.
func (s *Service) check(k Kubectl, name string, e *healthEntry) {
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		s.mu.Lock()
		e.running = false
		s.mu.Unlock()
		return
	}
	h := k.Ready(ctx, name, s.CheckTimeout)
	<-s.sem
	h.Checked = s.Now().UTC()
	s.mu.Lock()
	e.h, e.running = h, false
	s.mu.Unlock()
}

// UseContext makes name the current context.
func (s *Service) UseContext(ctx context.Context, name string) error {
	if err := ValidContext(name); err != nil {
		return err
	}
	v, err := s.View(ctx, true)
	if err != nil {
		return err
	}
	if _, ok := v.Find(name); !ok {
		return errUnknown(name)
	}
	err = s.Kubectl().UseContext(ctx, name)
	s.Forget()
	return err
}

type errUnknown string

func (e errUnknown) Error() string { return "no context " + string(e) + " in the kubeconfig" }

// Routes implements daemon.Router: on HTTP behind the dashboard session
// too. They read the kubeconfig; POST /v1/kube/current changes only its
// current-context, and DELETE /v1/kube/contexts/{name} removes a context
// after a backup of the file (409 with a confirm token first).
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/kube/contexts", Handler: http.HandlerFunc(s.handleContexts)},
		{Pattern: "POST /v1/kube/current", Handler: http.HandlerFunc(s.handleUse)},
		{Pattern: "DELETE /v1/kube/contexts/{name}", Handler: http.HandlerFunc(s.handleRemove)},
	}
}

// ContextsResponse is the answer to GET /v1/kube/contexts.
type ContextsResponse struct {
	File string `json:"file"`
	// Kubectl is false when kubectl is not installed (Install says how).
	Kubectl  bool      `json:"kubectl"`
	Install  string    `json:"install,omitempty"`
	Current  string    `json:"current,omitempty"`
	Contexts []Context `json:"contexts"`
}

// UseRequest is the body of POST /v1/kube/current, and UseResponse its
// answer.
type UseRequest struct {
	Context string `json:"context"`
}

type UseResponse struct {
	Current string `json:"current"`
}

func apiError(w http.ResponseWriter, code int, err error) {
	api.WriteJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Service) handleContexts(w http.ResponseWriter, r *http.Request) {
	resp := ContextsResponse{File: s.File(), Contexts: []Context{}}
	if s.Kubectl().Path == "" {
		resp.Install = Install
		api.WriteJSON(w, http.StatusOK, resp)
		return
	}
	resp.Kubectl = true
	v, err := s.Contexts(r.Context(), r.URL.Query().Get("refresh") == "1")
	if err != nil {
		apiError(w, http.StatusBadGateway, err)
		return
	}
	resp.Current, resp.Contexts = v.Current, v.Contexts
	api.WriteJSON(w, http.StatusOK, resp)
}

func (s *Service) handleUse(w http.ResponseWriter, r *http.Request) {
	var req UseRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		apiError(w, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return
	}
	if err := ValidContext(req.Context); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	if s.Kubectl().Path == "" {
		apiError(w, http.StatusServiceUnavailable, ErrNoKubectl)
		return
	}
	if err := s.UseContext(r.Context(), req.Context); err != nil {
		code := http.StatusBadGateway
		var unknown errUnknown
		if errors.As(err, &unknown) {
			code = http.StatusNotFound
		}
		apiError(w, code, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, UseResponse{Current: req.Context})
}

// RemoveConfirm is the 409 body of a first DELETE /v1/kube/contexts/{name}:
// what goes, and the token that confirms it.
type RemoveConfirm struct {
	Error     string    `json:"error"`
	Confirm   string    `json:"confirm"`
	Expires   time.Time `json:"expires"`
	File      string    `json:"file"`
	BackupDir string    `json:"backup_dir"`
	Removal
}

// RemoveResult is what a removal did.
type RemoveResult struct {
	File string `json:"file"`
	// Backup is the copy of the file from before.
	Backup string `json:"backup"`
	Removal
}

// handleRemove takes a context out of the kubeconfig, the way back from
// adding a cluster to it. The first request answers 409 with a token bound
// to what it shows; the second backs the file up and has kubectl remove the
// context, and the cluster and user that no other context uses.
func (s *Service) handleRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidContext(name); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	if s.Kubectl().Path == "" {
		apiError(w, http.StatusServiceUnavailable, ErrNoKubectl)
		return
	}
	s.removing.Lock()
	defer s.removing.Unlock()
	v, err := s.View(r.Context(), true)
	if err != nil {
		apiError(w, http.StatusBadGateway, err)
		return
	}
	what, ok := v.Removal(name)
	if !ok {
		apiError(w, http.StatusNotFound, errUnknown(name))
		return
	}
	file := s.File()
	target := fmt.Sprintf("%q %+q", file, []string{what.Context, what.Cluster, what.User, fmt.Sprint(what.Current)})
	ok, err = s.confirms.Take(s.Now(), r.URL.Query().Get("confirm"), target)
	if err != nil {
		apiError(w, http.StatusConflict, err)
		return
	}
	if !ok {
		token, expires := s.confirms.Issue(s.Now(), target)
		api.WriteJSON(w, http.StatusConflict, RemoveConfirm{
			Error: fmt.Sprintf("this backs up %s into %s and removes the context %s from it. Send the request again with ?confirm=<token>.",
				file, BackupDir(file), name),
			Confirm: token, Expires: expires, File: file, BackupDir: BackupDir(file), Removal: what,
		})
		return
	}
	backup, err := Backup(file, s.Now())
	if err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return
	}
	err = s.Kubectl().Remove(r.Context(), what)
	s.Forget()
	if err != nil {
		if backup != "" {
			err = fmt.Errorf("%w; the file from before is in %s", err, backup)
		}
		apiError(w, http.StatusBadGateway, err)
		return
	}
	s.mu.Lock()
	log := s.log
	s.mu.Unlock()
	log.Info("removed a context from the kubeconfig", "context", name, "file", file, "backup", backup)
	api.WriteJSON(w, http.StatusOK, RemoveResult{File: file, Backup: backup, Removal: what})
}
