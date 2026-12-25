// Package keysapi serves /v1/keys: the dashboard's Keys screen over the
// keys package, with no key logic of its own.
//
// What it never does: return or log private key material or a passphrase.
// Exporting a private key stays in the CLI (`ferrybox keys export`) in v0.1,
// and there is no route for it. Requests that carry a passphrase are not
// logged with their bodies; responses carry keys.Key, which holds only
// public data.
package keysapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

const (
	// MaxBody caps a JSON request; MaxUpload a key file in an import (a
	// 4096-bit RSA key in PEM is about 3.3 KiB).
	MaxBody   = 96 << 10
	MaxUpload = 64 << 10

	// ConfirmFor is how long a remove confirmation token stays good.
	ConfirmFor = 2 * time.Minute
	// keepJobs is how long a finished job is kept; maxJobs caps them.
	keepJobs = time.Hour
	maxJobs  = 100
	// MaxRunning caps install and uninstall jobs running at once; more
	// get 429.
	MaxRunning = 8
	// maxConfirms caps remove tokens not yet used or expired: past it,
	// the one that expires first is dropped.
	maxConfirms = 64
)

// Job states.
const (
	JobRunning = "running"
	JobWaiting = "waiting-for-you" // ssh waits on a question held for the user (GET /v1/prompts)
	JobDone    = "done"
	JobFailed  = "failed"
)

// Service is the daemon service behind /v1/keys.
type Service struct {
	// OpenStore opens the secret store; nil means keys.OpenStore.
	OpenStore func(dir string) (store.Store, error)
	// Manager, when set, is used instead of opening one (tests).
	Manager *keys.Manager
	// Askpass holds ssh's questions during install and uninstall; nil
	// means ssh gets none it could ask (it fails instead).
	Askpass *sshm.Askpass
	// Notify gets key.installed and key.install_failed; nil sends none.
	Notify notify.Poster
	// History, when set, gets a timeline line for each install and
	// uninstall.
	History history.Recorder
	// Remote is how install and uninstall reach servers (tests set SSH and
	// Args).
	Remote keys.Remote
	// Now is the clock (tests); nil means time.Now.
	Now func() time.Time

	m        *keys.Manager
	log      *slog.Logger
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	mu       sync.Mutex
	jobs     map[string]*job
	confirms map[string]confirmation // by token
	// hostConfirms are the tokens of uninstall and forget from the
	// dashboard, apart from the removals' so one cannot push out the other.
	hostConfirms confirm.Tokens
}

var (
	_ daemon.Service = (*Service)(nil)
	_ daemon.Router  = (*Service)(nil)
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "keys-api" }

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.m = s.Manager
	if s.m == nil {
		open := s.OpenStore
		if open == nil {
			open = keys.OpenStore
		}
		st, err := open(h.Workspace().Dir)
		if err != nil {
			return nil, fmt.Errorf("keys api: %w", err)
		}
		if s.m, err = keys.OpenManager(st, h.DB().DB); err != nil {
			return nil, fmt.Errorf("keys api: %w", err)
		}
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	s.log = h.Logger().With("service", s.Name())
	s.ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	s.jobs = map[string]*job{}
	s.confirms = map[string]confirmation{}
	return func(stopCtx context.Context) error {
		s.cancel() // ends running jobs' ssh
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}, nil
}

// Routes implements daemon.Router. Like the rest of /v1 they are on the
// HTTP address behind the dashboard password (the Keys screen uses them),
// as T-45's notification routes are.
//
//	GET    /v1/keys                    {"keys": [...], "ssh_dir": [keys in ~/.ssh not imported], "secret_store": "keychain"|"file"}
//	                                   (hidden keys included, with "hidden": true: the dashboard leaves them out)
//	POST   /v1/keys                    new key: {"name", "type", "bits", "comment", "passphrase", "file"}
//	POST   /v1/keys/import             {"data", "pub", "filename", "name", "comment", "passphrase"}
//	GET    /v1/keys/{ref}              one key
//	GET    /v1/keys/{ref}/pub          {"public_key": "<authorized_keys line>"}
//	POST   /v1/keys/{ref}/install      {"host"} -> 202 a Job
//	POST   /v1/keys/{ref}/uninstall    {"host", "force"} -> 202 a Job; from the dashboard 409 with a confirm
//	                                   token first, as it can cut a login: again with ?confirm=<token>
//	POST   /v1/keys/{ref}/forget       {"host"} -> the key, without that host on its list; 409 with a token first.
//	                                   Nothing is changed on the host: for one that is gone
//	DELETE /v1/keys/{ref}              409 with a confirm token; again with ?confirm=<token> -> 204
//	POST   /v1/keys/hide               {"key": name|id|fingerprint|~/.ssh file} -> the keys.HiddenKey
//	POST   /v1/keys/unhide             {"key": ...} -> the hide it removed; 404 if not hidden
//	GET    /v1/key-jobs, /v1/key-jobs/{id}
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/keys", Handler: http.HandlerFunc(s.serveList)},
		{Pattern: "POST /v1/keys", Handler: http.HandlerFunc(s.serveNew)},
		{Pattern: "POST /v1/keys/import", Handler: http.HandlerFunc(s.serveImport)},
		{Pattern: "POST /v1/keys/hide", Handler: http.HandlerFunc(s.serveHide)},
		{Pattern: "POST /v1/keys/unhide", Handler: http.HandlerFunc(s.serveHide)},
		{Pattern: "GET /v1/keys/{ref}", Handler: http.HandlerFunc(s.serveShow)},
		{Pattern: "GET /v1/keys/{ref}/pub", Handler: http.HandlerFunc(s.servePub)},
		{Pattern: "POST /v1/keys/{ref}/install", Handler: http.HandlerFunc(s.serveInstall)},
		{Pattern: "POST /v1/keys/{ref}/uninstall", Handler: http.HandlerFunc(s.serveInstall)},
		{Pattern: "POST /v1/keys/{ref}/forget", Handler: http.HandlerFunc(s.serveForget)},
		{Pattern: "DELETE /v1/keys/{ref}", Handler: http.HandlerFunc(s.serveRemove)},
		{Pattern: "GET /v1/key-jobs", Handler: http.HandlerFunc(s.serveJobs)},
		{Pattern: "GET /v1/key-jobs/{id}", Handler: http.HandlerFunc(s.serveJob)},
	}
}

// fail answers with err as JSON. Errors from the keys package never hold
// key material.
func fail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		code = http.StatusRequestEntityTooLarge
		err = fmt.Errorf("the request is larger than %d bytes", tooBig.Limit)
	case errors.Is(err, keys.ErrNotFound), errors.Is(err, keys.ErrNotHidden):
		code = http.StatusNotFound
	case errors.Is(err, keys.ErrExists), errors.Is(err, keys.ErrNameTaken), errors.Is(err, keys.ErrAmbiguous), errors.Is(err, keys.ErrRotating):
		code = http.StatusConflict
	case errors.Is(err, keys.ErrPassphraseNeeded), errors.Is(err, keys.ErrWrongPassphrase), errors.Is(err, keys.ErrUnsupported),
		errors.Is(err, keys.ErrWeakKey), errors.Is(err, keys.ErrBadDestination), errors.Is(err, keys.ErrNotAKey), errors.Is(err, keys.ErrInvalidName),
		errors.Is(err, errBadRequest):
		code = http.StatusBadRequest
	}
	api.WriteJSON(w, code, api.Error{Error: err.Error()})
}

var errBadRequest = errors.New("bad request")

func badRequest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errBadRequest, fmt.Sprintf(format, args...))
}

// decode reads a JSON body of at most MaxBody bytes into v.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		// The decoder's message can quote the body; say only where it failed.
		return badRequest("the body is not the JSON this route takes")
	}
	return nil
}

func withHosts(k keys.Key) keys.Key {
	if k.Hosts == nil {
		k.Hosts = []string{}
	}
	return k
}

// ListResponse is the body of GET /v1/keys.
type ListResponse struct {
	Keys []keys.Key `json:"keys"`
	// SSHDir are the keys in ~/.ssh that are not in ferrybox yet.
	SSHDir []keys.FoundKey `json:"ssh_dir"`
	// SecretStore is where the private keys "in the store" are:
	// "keychain", "file" (0600 files in the workspace, not encrypted) or
	// "memory" (tests). The Keys screen names it.
	SecretStore string `json:"secret_store"`
}

func (s *Service) serveList(w http.ResponseWriter, r *http.Request) {
	list, err := s.m.List()
	if err != nil {
		fail(w, err)
		return
	}
	found, err := s.m.Found()
	if err != nil {
		fail(w, err)
		return
	}
	out := ListResponse{Keys: make([]keys.Key, 0, len(list)), SSHDir: []keys.FoundKey{}, SecretStore: s.m.Store.Backend()}
	for _, k := range list {
		out.Keys = append(out.Keys, withHosts(k))
	}
	for _, f := range found {
		if f.Imported == "" {
			out.SSHDir = append(out.SSHDir, f)
		}
	}
	api.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) serveShow(w http.ResponseWriter, r *http.Request) {
	k, err := s.m.Resolve(r.PathValue("ref"))
	if err != nil {
		fail(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, withHosts(k))
}

func (s *Service) servePub(w http.ResponseWriter, r *http.Request) {
	k, err := s.m.Resolve(r.PathValue("ref"))
	if err != nil {
		fail(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, map[string]string{"public_key": k.PublicKey})
}

// NewRequest is the body of POST /v1/keys.
type NewRequest struct {
	Name       string    `json:"name"`
	Type       keys.Type `json:"type"`
	Bits       int       `json:"bits"`
	Comment    string    `json:"comment"`
	Passphrase string    `json:"passphrase"`
	// File keeps the private key as a 0600 file in ~/.ssh/ferrybox/keys
	// instead of the secret store.
	File bool `json:"file"`
}

func (s *Service) serveNew(w http.ResponseWriter, r *http.Request) {
	var req NewRequest
	if err := decode(w, r, &req); err != nil {
		fail(w, err)
		return
	}
	if req.Type.SecurityKey() {
		// ssh-keygen needs the security key touched, with its own prompts.
		fail(w, badRequest("security keys are made with the CLI: %s", cli.Command("keys", "new", "-type", string(req.Type))))
		return
	}
	pass := []byte(req.Passphrase)
	defer store.Wipe(pass)
	k, err := s.m.New(r.Context(), keys.NewRequest{Name: req.Name, Type: req.Type, Bits: req.Bits, Comment: req.Comment,
		Passphrase: pass, File: req.File})
	if err != nil {
		fail(w, err)
		return
	}
	s.log.Info("key created", "key", k.Name, "type", k.Type, "fingerprint", k.Fingerprint)
	api.WriteJSON(w, http.StatusCreated, withHosts(k))
}

// ImportRequest is the body of POST /v1/keys/import: a dropped key file.
type ImportRequest struct {
	// Data is the file: a private key (OpenSSH or PEM) or a .pub line.
	Data string `json:"data"`
	// Pub is the .pub next to a private key, if the user dropped both.
	Pub        string `json:"pub"`
	FileName   string `json:"filename"`
	Name       string `json:"name"`
	Comment    string `json:"comment"`
	Passphrase string `json:"passphrase"`
}

func (s *Service) serveImport(w http.ResponseWriter, r *http.Request) {
	var req ImportRequest
	if err := decode(w, r, &req); err != nil {
		fail(w, err)
		return
	}
	if len(req.Data) == 0 {
		fail(w, badRequest("no key file"))
		return
	}
	if len(req.Data) > MaxUpload || len(req.Pub) > MaxUpload {
		api.WriteJSON(w, http.StatusRequestEntityTooLarge, api.Error{Error: fmt.Sprintf("a key file is at most %d bytes", MaxUpload)})
		return
	}
	data, pub, pass := []byte(req.Data), []byte(req.Pub), []byte(req.Passphrase)
	defer store.Wipe(data)
	defer store.Wipe(pass)
	k, err := s.m.ImportData(r.Context(), keys.ImportDataRequest{Data: data, PubData: pub, FileName: req.FileName,
		Name: req.Name, Comment: req.Comment, Passphrase: pass})
	if err != nil {
		fail(w, err)
		return
	}
	s.log.Info("key imported", "key", k.Name, "location", k.Location, "fingerprint", k.Fingerprint)
	api.WriteJSON(w, http.StatusCreated, withHosts(k))
}

// HideRequest is the body of POST /v1/keys/hide and /v1/keys/unhide. Key is
// a ferrybox key (name, ID or fingerprint), a key file in ~/.ssh (path or
// file name), or the "SHA256:…" fingerprint of any other key, e.g. an
// org-managed one in another agent. Hiding is display only: a hidden key
// still signs and stays on its hosts.
type HideRequest struct {
	Key string `json:"key"`
}

func (s *Service) serveHide(w http.ResponseWriter, r *http.Request) {
	var req HideRequest
	if err := decode(w, r, &req); err != nil {
		fail(w, err)
		return
	}
	if strings.TrimSpace(req.Key) == "" {
		fail(w, badRequest("no key"))
		return
	}
	hide := strings.HasSuffix(r.URL.Path, "/hide")
	var h keys.HiddenKey
	var err error
	if hide {
		h, err = s.m.Hide(req.Key)
	} else {
		h, err = s.m.Unhide(req.Key)
	}
	if err != nil {
		fail(w, err)
		return
	}
	if hide {
		s.log.Info("key hidden", "key", h.Label, "fingerprint", h.Fingerprint)
	} else {
		s.log.Info("key shown again", "key", h.Label, "fingerprint", h.Fingerprint)
	}
	api.WriteJSON(w, http.StatusOK, h)
}

// RemoveResponse is the 409 body of a first DELETE /v1/keys/{ref}: what
// would go, and the token that confirms it.
type RemoveResponse struct {
	Error   string    `json:"error"`
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
	Key     keys.Key  `json:"key"`
}

type confirmation struct {
	keyID   string
	expires time.Time
}

func (s *Service) serveRemove(w http.ResponseWriter, r *http.Request) {
	k, err := s.m.Resolve(r.PathValue("ref"))
	if err != nil {
		fail(w, err)
		return
	}
	now := s.Now()
	token := r.URL.Query().Get("confirm")
	s.mu.Lock()
	for t, c := range s.confirms {
		if !now.Before(c.expires) {
			delete(s.confirms, t)
		}
	}
	c, ok := s.confirms[token]
	if ok {
		delete(s.confirms, token) // one use, right or wrong key
	}
	s.mu.Unlock()

	if token == "" || !ok || c.keyID != k.ID {
		if token != "" {
			api.WriteJSON(w, http.StatusConflict, api.Error{Error: "that confirmation is unknown, used or expired: ask again"})
			return
		}
		b := make([]byte, 18)
		rand.Read(b)
		token = base64.RawURLEncoding.EncodeToString(b)
		expires := now.Add(ConfirmFor)
		s.mu.Lock()
		for len(s.confirms) >= maxConfirms {
			first := ""
			for t, c := range s.confirms {
				if first == "" || c.expires.Before(s.confirms[first].expires) {
					first = t
				}
			}
			delete(s.confirms, first)
		}
		s.confirms[token] = confirmation{keyID: k.ID, expires: expires}
		s.mu.Unlock()
		msg := fmt.Sprintf("removing %q deletes its private key, which cannot be recovered; a file it was imported from is not touched", k.Name)
		if len(k.Hosts) > 0 {
			msg += fmt.Sprintf(". It is used on %d hosts: %s", len(k.Hosts), strings.Join(k.Hosts, ", "))
		}
		api.WriteJSON(w, http.StatusConflict, RemoveResponse{Error: msg + ". Send the request again with ?confirm=<token>.",
			Confirm: token, Expires: expires.UTC(), Key: withHosts(k)})
		return
	}
	if err := s.m.Remove(k); err != nil {
		fail(w, err)
		return
	}
	s.log.Info("key removed", "key", k.Name, "fingerprint", k.Fingerprint)
	w.WriteHeader(http.StatusNoContent)
}

// Job is an install or uninstall on a server, as the API shows it.
type Job struct {
	ID     string `json:"id"`
	Action string `json:"action"` // install or uninstall
	Key    string `json:"key"`    // the key's name
	KeyID  string `json:"key_id"`
	Host   string `json:"host"`
	State  string `json:"state"`
	// Result is what changed on the server (keys.InstallResult) when done.
	Result   keys.InstallResult `json:"result,omitempty"`
	Error    string             `json:"error,omitempty"`
	Started  time.Time          `json:"started"`
	Finished *time.Time         `json:"finished,omitempty"`
	// HostKeyChanged is set when the server's host key differs from
	// known_hosts: nothing was changed.
	HostKeyChanged *keys.HostKeyChangedError `json:"host_key_changed,omitempty"`
	// LastKey is set when an uninstall was refused because no key would be
	// left in the host's authorized_keys: nothing was changed.
	LastKey bool `json:"last_key,omitempty"`
}

type job struct {
	Job
	ask *sshm.AskpassRun
}

// InstallRequest is the body of install and uninstall.
type InstallRequest struct {
	Host string `json:"host"`
	// Force (uninstall only) removes the key even when it is the last one
	// in authorized_keys.
	Force bool `json:"force"`
}

func (s *Service) serveInstall(w http.ResponseWriter, r *http.Request) {
	action := "install"
	if strings.HasSuffix(r.URL.Path, "/uninstall") {
		action = "uninstall"
	}
	var req InstallRequest
	if err := decode(w, r, &req); err != nil {
		fail(w, err)
		return
	}
	if req.Force && action == "install" {
		fail(w, badRequest("force is for uninstall"))
		return
	}
	host, err := destination(req.Host)
	if err != nil {
		fail(w, err)
		return
	}
	k, err := s.m.Resolve(r.PathValue("ref"))
	if err != nil {
		fail(w, err)
		return
	}
	if action == "uninstall" && api.ViaHTTP(r.Context()) {
		msg := fmt.Sprintf("this removes %q's line from ~/.ssh/authorized_keys of the user that %s logs in as; logins there with this key stop working", k.Name, host)
		if req.Force {
			msg += ", even when no key is left there"
		}
		if !s.hostConfirmed(w, r, fmt.Sprintf("uninstall %q %q %t", k.ID, host, req.Force), msg, k, host) {
			return
		}
	}
	j, err := s.startJob(action, k, host, req.Force)
	if err != nil {
		api.WriteJSON(w, http.StatusTooManyRequests, api.Error{Error: err.Error()})
		return
	}
	api.WriteJSON(w, http.StatusAccepted, j)
}

// destination checks a host as ssh takes it.
func destination(s string) (string, error) {
	host := strings.TrimSpace(s)
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, " \t\r\n") {
		return "", fmt.Errorf("%w: %q", keys.ErrBadDestination, s)
	}
	return host, nil
}

// HostConfirm is the 409 body of a first uninstall or forget from the
// dashboard: what it would do, and the token that confirms it.
type HostConfirm struct {
	Error   string    `json:"error"`
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
	Key     keys.Key  `json:"key"`
	Host    string    `json:"host"`
}

// hostConfirmed takes r's ?confirm= token and reports whether it allows
// target. If not, it has answered 409: with a new token when r had none.
func (s *Service) hostConfirmed(w http.ResponseWriter, r *http.Request, target, msg string, k keys.Key, host string) bool {
	now := s.Now()
	ok, err := s.hostConfirms.Take(now, r.URL.Query().Get("confirm"), target)
	switch {
	case err != nil:
		api.WriteJSON(w, http.StatusConflict, api.Error{Error: err.Error()})
	case !ok:
		token, expires := s.hostConfirms.Issue(now, target)
		api.WriteJSON(w, http.StatusConflict, HostConfirm{Error: msg + ". Send the request again with ?confirm=<token>.",
			Confirm: token, Expires: expires, Key: withHosts(k), Host: host})
	}
	return ok
}

// ForgetRequest is the body of POST /v1/keys/{ref}/forget.
type ForgetRequest struct {
	Host string `json:"host"`
}

// serveForget takes a host off the key's list without going there: for a
// host that is gone, where uninstall can never succeed.
func (s *Service) serveForget(w http.ResponseWriter, r *http.Request) {
	var req ForgetRequest
	if err := decode(w, r, &req); err != nil {
		fail(w, err)
		return
	}
	k, err := s.m.Resolve(r.PathValue("ref"))
	if err != nil {
		fail(w, err)
		return
	}
	if !slices.Contains(k.Hosts, req.Host) {
		api.WriteJSON(w, http.StatusNotFound, api.Error{Error: fmt.Sprintf("%q is not on the list of hosts of %q", req.Host, k.Name)})
		return
	}
	msg := fmt.Sprintf("this takes %s off the list of hosts of %q and changes nothing on it: if the host still runs, the key still logs in there", req.Host, k.Name)
	if !s.hostConfirmed(w, r, fmt.Sprintf("forget %q %q", k.ID, req.Host), msg, k, req.Host) {
		return
	}
	if err := s.m.Repo.RemoveHost(k.ID, req.Host); err != nil {
		fail(w, err)
		return
	}
	if k, err = s.m.Resolve(k.ID); err != nil {
		fail(w, err)
		return
	}
	s.log.Info("host taken off a key's list", "key", k.Name, "host", req.Host)
	api.WriteJSON(w, http.StatusOK, withHosts(k))
}

func newID() string {
	b := make([]byte, 9)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// startJob runs install or uninstall in the background and returns the job
// as it starts, or an error when MaxRunning jobs are running.
func (s *Service) startJob(action string, k keys.Key, host string, force bool) (Job, error) {
	j := &job{Job: Job{ID: newID(), Action: action, Key: k.Name, KeyID: k.ID, Host: host, State: JobRunning, Started: s.Now().UTC()}}
	s.mu.Lock()
	running := 0
	for _, o := range s.jobs {
		if o.Finished == nil {
			running++
		}
	}
	if running >= MaxRunning {
		s.mu.Unlock()
		return Job{}, fmt.Errorf("%d key jobs are running: wait for one to finish", running)
	}
	s.pruneJobs()
	j.ask = s.Askpass.Prepare(host, "key "+action+" "+k.Name)
	s.jobs[j.ID] = j
	view := j.Job
	s.mu.Unlock()

	remote := s.Remote
	remote.Stderr = nil
	remote.Env = j.ask.Env()
	remote.Started = j.ask.Started
	remote.Exited = func() { j.ask.Done(false) } // no login evidence read here: the saved password stays in use
	log := s.log.With("job", j.ID, "action", action, "key", k.Name, "host", host)
	log.Info("key job started")
	s.wg.Go(func() {
		var res keys.InstallResult
		var err error
		if action == "install" {
			res, err = s.m.Install(s.ctx, k, host, remote)
		} else {
			res, err = s.m.Uninstall(s.ctx, k, host, force, remote)
		}
		now := s.Now().UTC()
		s.mu.Lock()
		j.Finished, j.Result = &now, res
		if err != nil {
			j.State, j.Error = JobFailed, err.Error()
			var hk *keys.HostKeyChangedError
			if errors.As(err, &hk) {
				j.HostKeyChanged = hk
			}
			j.LastKey = errors.Is(err, keys.ErrLastKey)
		} else {
			j.State = JobDone
		}
		s.mu.Unlock()
		if err != nil {
			log.Warn("key job failed", "err", err)
		} else {
			log.Info("key job done", "result", res)
		}
		s.notifyJob(action, k, host, res, err)
		if s.History != nil && s.ctx.Err() == nil {
			s.History.Record(jobLine(action, k, host, res, err))
		}
	})
	return view, nil
}

// jobLine is how a job ended, for the timeline. Why it failed is on the
// key's page: ssh's words do not go in there.
func jobLine(action string, k keys.Key, host string, res keys.InstallResult, err error) history.Event {
	e := history.Event{Kind: history.Key, Object: k.Name, Result: history.OK, Link: "/keys/" + url.PathEscape(k.ID)}
	switch {
	case action == "install" && err != nil:
		e.Result, e.Text = history.Failed, "Key not installed on "+host
	case action == "install":
		e.Text = "Key installed on " + host
		if res == keys.Present {
			e.Detail = "It was there already"
		}
	case err != nil:
		e.Result, e.Text = history.Failed, "Key not removed from "+host
	default:
		e.Text = "Key removed from " + host
		if res == keys.Absent {
			e.Detail = "It was not there"
		}
	}
	return e
}

func (s *Service) notifyJob(action string, k keys.Key, host string, res keys.InstallResult, err error) {
	if s.Notify == nil || action != "install" || s.ctx.Err() != nil {
		return
	}
	e := notify.Event{Key: "key-install:" + k.ID + "@" + host, Link: "/keys/" + url.PathEscape(k.ID)}
	if err != nil {
		e.Kind, e.Severity, e.Title = notify.KeyInstallFailed, notify.Error, "ferrybox: installing "+k.Name+" on "+host+" failed"
		e.Body = err.Error()
	} else {
		e.Kind, e.Severity, e.Title = notify.KeyInstalled, notify.Success, "ferrybox: "+k.Name+" is on "+host
		e.Body = k.Fingerprint
		if res == keys.Present {
			e.Body += " (it was there already)"
		}
	}
	if err := s.Notify.Post(context.WithoutCancel(s.ctx), e); err != nil {
		s.log.Warn("notification failed", "err", err)
	}
}

// pruneJobs forgets finished jobs after keepJobs, and the oldest past
// maxJobs. The caller holds s.mu.
func (s *Service) pruneJobs() {
	now := s.Now()
	for id, j := range s.jobs {
		if j.Finished != nil && now.Sub(*j.Finished) > keepJobs {
			delete(s.jobs, id)
		}
	}
	for len(s.jobs) >= maxJobs {
		var oldest *job
		for _, j := range s.jobs {
			if j.Finished != nil && (oldest == nil || j.Started.Before(oldest.Started)) {
				oldest = j
			}
		}
		if oldest == nil {
			return
		}
		delete(s.jobs, oldest.ID)
	}
}

// view is j as the API shows it now. Waiting takes the askpass lock, so
// it is called without s.mu.
func (s *Service) view(j *job) Job {
	s.mu.Lock()
	v := j.Job
	s.mu.Unlock()
	if v.State == JobRunning && j.ask.Waiting() {
		v.State = JobWaiting
	}
	return v
}

func (s *Service) serveJobs(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	jobs := make([]*job, 0, len(s.jobs))
	for _, j := range s.jobs {
		jobs = append(jobs, j)
	}
	s.mu.Unlock()
	out := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, s.view(j))
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Started.After(out[b].Started) })
	api.WriteJSON(w, http.StatusOK, map[string][]Job{"jobs": out})
}

func (s *Service) serveJob(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	j, ok := s.jobs[r.PathValue("id")]
	s.mu.Unlock()
	if !ok {
		api.WriteJSON(w, http.StatusNotFound, api.Error{Error: "no such job"})
		return
	}
	api.WriteJSON(w, http.StatusOK, s.view(j))
}

// Busy lists the install and uninstall jobs at work (selfupdate.Busy). A
// job waiting for a password is left out: its prompt is listed by the
// askpass service, which a restart waits for only so long.
func (s *Service) Busy() []string {
	s.mu.Lock()
	var running []*job
	for _, j := range s.jobs {
		if j.Finished == nil {
			running = append(running, j)
		}
	}
	s.mu.Unlock()
	var out []string
	for _, j := range running {
		if j.ask != nil && j.ask.Waiting() {
			continue
		}
		out = append(out, fmt.Sprintf("key %s of %s on %s", j.Action, j.Key, j.Host))
	}
	slices.Sort(out)
	return out
}
