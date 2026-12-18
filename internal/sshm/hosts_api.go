package sshm

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
)

const (
	// maxHostBody caps a JSON request to the hosts routes.
	maxHostBody = 16 << 10
	// IncludeConfirmFor is how long a POST /v1/ssh/include token stays
	// good; maxIncludeConfirms caps tokens not yet used or expired.
	IncludeConfirmFor  = 2 * time.Minute
	maxIncludeConfirms = 16
)

// HostEditor is the daemon service that adds, changes and removes
// ferrybox's own hosts (~/.ssh/ferrybox/config) and adds the Include line
// to ~/.ssh/config, for the dashboard. It goes through the same code as
// `ferrybox hosts add|edit|rm|link`: File.SetHost and RemoveHost validate,
// Config.SaveFerrybox and AddInclude write (with the lock, and a backup of
// ~/.ssh/config). It never edits a host of the user's own config.
//
// Routes: POST /v1/hosts, PUT and DELETE /v1/hosts/{name}, GET and POST
// /v1/ssh/include. GET /v1/hosts is HealthChecker's.
type HostEditor struct {
	// Paths default to the current user's home folder.
	Paths Paths
	// Keys resolves the key a host logs in with (default: the workspace
	// database's keys).
	Keys *keys.Manager
	// AgentSocket is the ferrybox agent written as IdentityAgent (default
	// the workspace's).
	AgentSocket string
	// Now is the clock for tokens and backup names (default time.Now).
	Now func() time.Time

	log      *slog.Logger
	meta     *MetaStore
	logins   *LoginStore
	mu       sync.Mutex // one write at a time
	confirms map[string]time.Time
}

// Name implements daemon.Service.
func (e *HostEditor) Name() string { return "ssh-hosts" }

// Start implements daemon.Service.
func (e *HostEditor) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if e.Paths.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("ssh hosts: %w", err)
		}
		e.Paths.Home = home
	}
	if e.AgentSocket == "" {
		e.AgentSocket = h.Workspace().AgentSocketPath()
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if d := h.DB(); d != nil {
		if e.Keys == nil {
			e.Keys = &keys.Manager{Repo: keys.NewSQLRepo(d.DB)}
		}
		e.meta = NewMetaStore(d.DB)
		e.logins = NewLoginStore(d.DB)
	}
	e.log = h.Logger().With("service", e.Name())
	e.confirms = map[string]time.Time{}
	return func(context.Context) error { return nil }, nil
}

// Routes implements daemon.Router. They are on HTTP behind the dashboard
// session, like the other dashboard writes.
func (e *HostEditor) Routes() []api.Route {
	return []api.Route{
		{Pattern: "POST /v1/hosts", Handler: http.HandlerFunc(e.serveAdd)},
		{Pattern: "PUT /v1/hosts/{name}", Handler: http.HandlerFunc(e.serveEdit)},
		{Pattern: "DELETE /v1/hosts/{name}", Handler: http.HandlerFunc(e.serveRemove)},
		{Pattern: "GET /v1/ssh/include", Handler: http.HandlerFunc(e.serveLink)},
		{Pattern: "POST /v1/ssh/include", Handler: http.HandlerFunc(e.serveAddInclude)},
	}
}

// HostRequest is the body of POST /v1/hosts and PUT /v1/hosts/{name}
// (where Name is left out: the path names the host).
type HostRequest struct {
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
	User    string `json:"user,omitempty"`
	Port    int    `json:"port,omitempty"`
	// Key is a ferrybox key (name or ID): the host then logs in with that
	// key only (IdentityFile its .pub, IdentitiesOnly yes).
	Key string `json:"key,omitempty"`
}

// HostResponse is the body of a host that was added or changed.
type HostResponse struct {
	Host Host      `json:"host"`
	Link LinkState `json:"link"`
}

// managedKeywords are the options PUT replaces; the host's others stay.
var managedKeywords = []string{"HostName", "User", "Port", "IdentityFile", "IdentitiesOnly"}

var errBadHost = errors.New("bad request")

func badHost(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errBadHost, fmt.Sprintf(format, args...))
}

// hostFail answers with err as JSON.
func hostFail(w http.ResponseWriter, code int, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		code = http.StatusRequestEntityTooLarge
		err = fmt.Errorf("the request is larger than %d bytes", tooBig.Limit)
	case errors.Is(err, errBadHost), errors.Is(err, keys.ErrNoPrivate):
		code = http.StatusBadRequest
	case errors.Is(err, keys.ErrNotFound):
		code = http.StatusBadRequest
		err = fmt.Errorf("no such ferrybox key: %w", err)
	case errors.Is(err, keys.ErrAmbiguous), errors.Is(err, ErrChanged):
		code = http.StatusConflict
	}
	api.WriteJSON(w, code, api.Error{Error: err.Error()})
}

func decodeHost(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxHostBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return badHost("the body is not the JSON this route takes")
	}
	return nil
}

// options turns a request into the lines to write, checking what SetHost
// does not: an address, a user and a port that ssh reads as one value.
// SetHost still checks the name and every option.
func (e *HostEditor) options(req HostRequest) (set []Option, unset []string, err error) {
	if req.Address == "" {
		return nil, nil, badHost("a host needs an address")
	}
	for field, v := range map[string]string{"address": req.Address, "user": req.User} {
		if strings.HasPrefix(v, "-") || strings.ContainsAny(v, " \t\"'\\#%=,") || hasControl(v) {
			return nil, nil, badHost("the %s %q has a space, quote, %%, comma, = or # in it, or starts with -", field, v)
		}
	}
	if req.Port != 0 && (req.Port < 1 || req.Port > 65535) {
		return nil, nil, badHost("port %d: use 1 to 65535", req.Port)
	}
	add := func(kw, v string) { set = append(set, Option{Keyword: kw, Args: []string{v}}) }
	add("HostName", req.Address)
	if req.User != "" {
		add("User", req.User)
	} else {
		unset = append(unset, "User")
	}
	if req.Port != 0 {
		add("Port", strconv.Itoa(req.Port))
	} else {
		unset = append(unset, "Port")
	}
	if req.Key != "" {
		if e.Keys == nil {
			return nil, nil, badHost("there are no ferrybox keys yet")
		}
		k, err := e.Keys.Resolve(req.Key)
		if err != nil {
			return nil, nil, err
		}
		file, err := keys.IdentityFile(e.Paths.Home, k)
		if err != nil {
			return nil, nil, fmt.Errorf("key %s: %w", k.Name, err)
		}
		// As `hosts add -key`: the key's lines without IdentityAgent, which
		// comes next for every host.
		o, err := IdentityOptions(file, "")
		if err != nil {
			return nil, nil, err
		}
		set = append(set, o...)
	} else {
		unset = append(unset, "IdentityFile", "IdentitiesOnly")
	}
	a, err := AgentOption(e.AgentSocket)
	if err != nil {
		return nil, nil, err
	}
	return append(set, a), unset, nil
}

func (e *HostEditor) serveAdd(w http.ResponseWriter, r *http.Request) {
	var req HostRequest
	if err := decodeHost(w, r, &req); err != nil {
		hostFail(w, http.StatusBadRequest, err)
		return
	}
	if err := validName(req.Name); err != nil {
		hostFail(w, http.StatusBadRequest, badHost("%v", err))
		return
	}
	set, _, err := e.options(req)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	c, err := Load(e.Paths)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	for _, h := range c.Hosts(LocalUser()) {
		if h.Name != req.Name {
			continue
		}
		if h.Source == FromFerrybox {
			hostFail(w, http.StatusConflict, fmt.Errorf("ferrybox already has a host named %s; change it with PUT /v1/hosts/%s", req.Name, req.Name))
			return
		}
		hostFail(w, http.StatusConflict, fmt.Errorf("%s is already in your config (%s:%d); ferrybox does not edit that file", req.Name, h.File, h.Line))
		return
	}
	nf, err := c.Ferrybox.SetHost(req.Name, set, nil)
	if err != nil {
		hostFail(w, http.StatusBadRequest, badHost("%v", err))
		return
	}
	if err := c.SaveFerrybox(nf); err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	e.log.Info("host added", "host", req.Name)
	e.answerHost(w, http.StatusCreated, c, req.Name)
}

// ownHost finds name and refuses a host that is not ferrybox's.
func ownHost(w http.ResponseWriter, c *Config, name string) bool {
	h, found := c.Host(name, LocalUser())
	if !found {
		hostFail(w, http.StatusNotFound, fmt.Errorf("no host named %q (names are case-sensitive)", name))
		return false
	}
	if h.Source != FromFerrybox {
		hostFail(w, http.StatusForbidden, fmt.Errorf("%s is in your config (%s:%d), which ferrybox does not edit", name, h.File, h.Line))
		return false
	}
	return true
}

// serveEdit replaces the host's address, user, port and key (a field left
// out removes that line); its other options stay.
func (e *HostEditor) serveEdit(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req HostRequest
	if err := decodeHost(w, r, &req); err != nil {
		hostFail(w, http.StatusBadRequest, err)
		return
	}
	if req.Name != "" && req.Name != name {
		hostFail(w, http.StatusBadRequest, badHost("a host cannot be renamed here"))
		return
	}
	set, unset, err := e.options(req)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	c, err := Load(e.Paths)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	if !ownHost(w, c, name) {
		return
	}
	nf, err := c.Ferrybox.SetHost(name, set, unset)
	if err != nil {
		hostFail(w, http.StatusBadRequest, badHost("%v", err))
		return
	}
	if err := c.SaveFerrybox(nf); err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	e.log.Info("host changed", "host", name)
	e.answerHost(w, http.StatusOK, c, name)
}

func (e *HostEditor) serveRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	e.mu.Lock()
	defer e.mu.Unlock()
	c, err := Load(e.Paths)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	if !ownHost(w, c, name) {
		return
	}
	nf, err := c.Ferrybox.RemoveHost(name)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	if err := c.SaveFerrybox(nf); err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	// As `hosts rm`: its group, container and login go with it.
	if e.meta != nil {
		e.meta.Delete(r.Context(), name)
		e.logins.DeleteHost(r.Context(), name)
	}
	e.log.Info("host removed", "host", name)
	w.WriteHeader(http.StatusNoContent)
}

func (e *HostEditor) answerHost(w http.ResponseWriter, code int, c *Config, name string) {
	h, _ := c.Host(name, LocalUser())
	api.WriteJSON(w, code, HostResponse{Host: h, Link: c.Link()})
}

// IncludeResponse is the body of GET and POST /v1/ssh/include.
type IncludeResponse struct {
	Link LinkState `json:"link"`
	// Line is what POST puts at the top of File.
	Line string `json:"line"`
	File string `json:"file"`
	// Backup is the copy of File made before the change ("" if there was
	// no file, or nothing changed).
	Backup string `json:"backup,omitempty"`
	// Changed: this request added the line.
	Changed bool `json:"changed"`
}

// IncludeConfirm is the 409 body of a first POST /v1/ssh/include: what it
// would do, and the token that confirms it.
type IncludeConfirm struct {
	Error   string    `json:"error"`
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
	Line    string    `json:"line"`
	File    string    `json:"file"`
}

func (e *HostEditor) serveLink(w http.ResponseWriter, r *http.Request) {
	c, err := Load(e.Paths)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, IncludeResponse{Link: c.Link(), Line: IncludeLine, File: e.Paths.UserConfig()})
}

// serveAddInclude adds IncludeLine to ~/.ssh/config. The first request
// changes nothing and answers 409 with a token; sending it again with
// ?confirm=<token> (one use, IncludeConfirmFor) makes the change, after a
// backup of the file.
func (e *HostEditor) serveAddInclude(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, err := Load(e.Paths)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	file := e.Paths.UserConfig()
	st := c.Link()
	if st.Linked {
		if st.Problem != "" {
			hostFail(w, http.StatusConflict, errors.New(st.Problem))
			return
		}
		api.WriteJSON(w, http.StatusOK, IncludeResponse{Link: st, Line: IncludeLine, File: file})
		return
	}
	now := e.Now()
	for t, exp := range e.confirms {
		if !now.Before(exp) {
			delete(e.confirms, t)
		}
	}
	token := r.URL.Query().Get("confirm")
	if token != "" {
		if _, ok := e.confirms[token]; !ok {
			hostFail(w, http.StatusConflict, errors.New("that confirmation is unknown, used or expired: ask again"))
			return
		}
		delete(e.confirms, token)
		backup, err := c.AddInclude(now)
		if err != nil {
			hostFail(w, http.StatusInternalServerError, err)
			return
		}
		e.log.Info("ssh config linked", "file", file, "backup", backup)
		api.WriteJSON(w, http.StatusOK, IncludeResponse{Link: c.Link(), Line: IncludeLine, File: file, Backup: backup, Changed: true})
		return
	}
	b := make([]byte, 18)
	rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	for len(e.confirms) >= maxIncludeConfirms {
		first := ""
		for t, exp := range e.confirms {
			if first == "" || exp.Before(e.confirms[first]) {
				first = t
			}
		}
		delete(e.confirms, first)
	}
	expires := now.Add(IncludeConfirmFor)
	e.confirms[token] = expires
	api.WriteJSON(w, http.StatusConflict, IncludeConfirm{
		Error:   fmt.Sprintf("this puts %q at the top of %s, after copying it to a backup next to it. Send the request again with ?confirm=<token>.", IncludeLine, file),
		Confirm: token, Expires: expires.UTC(), Line: IncludeLine, File: file,
	})
}
