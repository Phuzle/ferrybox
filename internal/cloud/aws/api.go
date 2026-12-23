package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// ProfileJSON is a profile as the CLI's -json and the API show it.
type ProfileJSON struct {
	Profile
	Settings []Setting `json:"settings,omitempty"`
	Files    []string  `json:"files"`
}

// JSON describes p for output; settings adds its settings (secrets hidden).
func (c *Config) JSON(p Profile, settings bool) ProfileJSON {
	v := ProfileJSON{Profile: p, Files: []string{}}
	if p.Config != nil {
		v.Files = append(v.Files, fmt.Sprintf("%s:%d", c.Config.Path, p.Config.Line))
	}
	if p.Credentials != nil {
		v.Files = append(v.Files, fmt.Sprintf("%s:%d", c.Credentials.Path, p.Credentials.Line))
	}
	if settings {
		v.Settings = p.Settings()
	}
	return v
}

// SessionJSON is an SSO session with its sign-in state. Login is the
// last sign-in the daemon ran for it (running, or how it ended), so the
// dashboard finds it again after a reload.
type SessionJSON struct {
	SSOSession
	Token        TokenStatus `json:"token"`
	LoginRunning bool        `json:"login_running"`
	Login        *LoginJSON  `json:"login,omitempty"`
}

// EditResult answers a request to change a file: the Diff, and once
// applied, where the backup went.
type EditResult struct {
	File    string `json:"file"`
	Diff    string `json:"diff"`
	Applied bool   `json:"applied"`
	Backup  string `json:"backup,omitempty"`
	// History is the id of the change's history entry, once applied.
	History string `json:"history,omitempty"`
}

// loginState is one `aws sso login` the daemon runs (logins.go has the
// list and cancel). It stays in Watcher.logins after it ends, so its
// error shows, until the next sign-in of that session replaces it.
type loginState struct {
	Session   string      `json:"session"`
	Running   bool        `json:"running"`
	Output    string      `json:"output"`
	Error     string      `json:"error,omitempty"`
	Started   time.Time   `json:"started"`
	Ended     time.Time   `json:"ended,omitzero"`
	Cancelled bool        `json:"cancelled,omitempty"`
	Token     TokenStatus `json:"token"`

	cancel context.CancelFunc // stops aws (its process group); nil once ended
	done   chan struct{}      // closed when it ended
}

// maxLoginOutput caps what is kept of aws sso login's output.
const maxLoginOutput = 8 << 10

type capWriter struct {
	mu  *sync.Mutex
	dst *loginState
}

func (w capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if room := maxLoginOutput - len(w.dst.Output); room > 0 {
		w.dst.Output += string(p[:min(len(p), room)])
	}
	return len(p), nil
}

// loginTimeout bounds one sign-in (the user approving in the browser).
var loginTimeout = 10 * time.Minute

// Routes implements daemon.Router. Every route is on HTTP too, behind the
// dashboard session, for the AWS Sessions screen: edits still preview
// first and apply only with the diff that was shown (and back up
// ~/.aws/config), and no answer carries a token.
func (w *Watcher) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/aws/profiles", Handler: http.HandlerFunc(w.handleProfiles)},
		{Pattern: "GET /v1/aws/sso", Handler: http.HandlerFunc(w.handleSessions)},
		{Pattern: "POST /v1/aws/sso", Handler: http.HandlerFunc(w.handleAddSession)},
		{Pattern: "POST /v1/aws/sso/{name}/login", Handler: http.HandlerFunc(w.handleLogin)},
		{Pattern: "GET /v1/aws/sso/{name}/login", Handler: http.HandlerFunc(w.handleLoginState)},
		{Pattern: "POST /v1/aws/sso/{name}/login/cancel", Handler: http.HandlerFunc(w.handleCancelLogin)},
		{Pattern: "GET /v1/aws/sso/logins", Handler: http.HandlerFunc(w.handleLogins)},
		{Pattern: "POST /v1/aws/sso/{name}/logout", Handler: http.HandlerFunc(w.handleLogout)},
		{Pattern: "GET /v1/aws/sso/{name}/accounts", Handler: http.HandlerFunc(w.handleAccounts)},
		{Pattern: "POST /v1/aws/profiles", Handler: http.HandlerFunc(w.handleAddProfiles)},
		{Pattern: "GET /v1/aws/sso/{name}/delete", Handler: http.HandlerFunc(w.handleDeletePreview)},
		{Pattern: "DELETE /v1/aws/sso/{name}", Handler: http.HandlerFunc(w.handleDelete)},
		{Pattern: "GET /v1/aws/config/history", Handler: http.HandlerFunc(w.handleHistory)},
		{Pattern: "GET /v1/aws/config/history/{id}/revert", Handler: http.HandlerFunc(w.handleRevertPreview)},
		{Pattern: "POST /v1/aws/config/history/{id}/revert", Handler: http.HandlerFunc(w.handleRevert)},
		{Pattern: "GET /v1/aws/profiles/{name}/keys/move", Handler: http.HandlerFunc(w.handleKeysPreview)},
		{Pattern: "POST /v1/aws/profiles/{name}/keys/move", Handler: http.HandlerFunc(w.handleKeys)},
		{Pattern: "GET /v1/aws/profiles/{name}/keys/restore", Handler: http.HandlerFunc(w.handleKeysPreview)},
		{Pattern: "POST /v1/aws/profiles/{name}/keys/restore", Handler: http.HandlerFunc(w.handleKeys)},
	}
}

// CodeSignedOut is the "code" of an answer whose AWS sign-in is gone. It
// is a 409, never a 401: 401 means the dashboard session ended.
const CodeSignedOut = "aws_signed_out"

func apiErr(rw http.ResponseWriter, code int, err error) {
	if errors.Is(err, ErrSignedOut) {
		api.WriteJSON(rw, http.StatusConflict, map[string]string{"error": err.Error(), "code": CodeSignedOut})
		return
	}
	api.WriteJSON(rw, code, map[string]string{"error": err.Error()})
}

// current is the config as last read, or a 503 before the first read. A
// file changed since (two stats to know) is read again first, so an answer
// never trails an edit by a poll interval.
func (w *Watcher) current(rw http.ResponseWriter) (*Config, bool) {
	c, err := w.Config()
	if c != nil && c.Changed() {
		if fresh, _ := w.reload(); fresh != nil {
			c = fresh
		}
	}
	if c == nil {
		if err == nil {
			err = errors.New("not read yet")
		}
		apiErr(rw, http.StatusServiceUnavailable, fmt.Errorf("aws config: %w", err))
		return nil, false
	}
	return c, true
}

// session finds SSO session name, reading the files again when the copy
// in memory lacks it (an edit made a moment ago), else a 404.
func (w *Watcher) session(rw http.ResponseWriter, name string) (*Config, bool) {
	c, ok := w.current(rw)
	if !ok {
		return nil, false
	}
	if _, ok := c.SSOSession(name); ok {
		return c, true
	}
	if fresh, err := w.reload(); err == nil && fresh != nil {
		if _, ok := fresh.SSOSession(name); ok {
			return fresh, true
		}
	}
	apiErr(rw, http.StatusNotFound, fmt.Errorf("no sso-session %q", name))
	return nil, false
}

func (w *Watcher) handleProfiles(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.current(rw)
	if !ok {
		return
	}
	out := struct {
		Profiles []ProfileJSON `json:"profiles"`
		Warnings []string      `json:"warnings"`
	}{Profiles: []ProfileJSON{}, Warnings: c.Warnings()}
	for _, p := range c.Profiles() {
		out.Profiles = append(out.Profiles, c.JSON(p, true))
	}
	api.WriteJSON(rw, http.StatusOK, out)
}

func (w *Watcher) handleSessions(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.current(rw)
	if !ok {
		return
	}
	out := []SessionJSON{}
	now := time.Now()
	for _, s := range c.SSOSessions() {
		st, _ := w.Paths.Token(s.Name, now)
		w.mu.Lock()
		var login *LoginJSON
		if l := w.logins[s.Name]; l != nil {
			v := l.summary()
			login = &v
		}
		w.mu.Unlock()
		out = append(out, SessionJSON{SSOSession: s, Token: st, LoginRunning: login != nil && login.Running, Login: login})
	}
	api.WriteJSON(rw, http.StatusOK, map[string]any{"sessions": out})
}

// editRequest is the common part of a change: without apply, the answer is
// the Diff only; with apply, Diff must be the diff the user saw (else 409,
// with the new one) and the file is saved.
type editRequest struct {
	Apply bool   `json:"apply"`
	Diff  string `json:"diff"`
}

func (w *Watcher) edit(rw http.ResponseWriter, req editRequest, action string, change func(*Config, *File) error) {
	w.editMu.Lock()
	defer w.editMu.Unlock()
	c, err := Load(w.Paths)
	if err != nil {
		apiErr(rw, http.StatusInternalServerError, err)
		return
	}
	f := c.Config.Clone()
	if err := change(c, f); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrYours) || errors.Is(err, ErrRepoint) {
			code = http.StatusConflict
		}
		apiErr(rw, code, err)
		return
	}
	res := EditResult{File: f.Path, Diff: Diff(c.Config, f)}
	if !req.Apply || res.Diff == "" {
		api.WriteJSON(rw, http.StatusOK, res)
		return
	}
	if req.Diff != res.Diff {
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": "the change is no longer the one shown; look again", "result": res})
		return
	}
	saved, err := c.SaveChange(f, time.Now(), Change{Action: action})
	if errors.Is(err, ErrChanged) {
		apiErr(rw, http.StatusConflict, err)
		return
	}
	if err != nil {
		apiErr(rw, http.StatusInternalServerError, err)
		return
	}
	w.historyWarn(saved)
	res.Applied, res.Backup = true, saved.Backup
	if saved.Entry != nil {
		res.History = saved.Entry.ID
	}
	// The next request (the dashboard signs in to the session it just
	// added) must see the change, not the copy from before it.
	w.reload()
	api.WriteJSON(rw, http.StatusOK, res)
}

func decode(rw http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apiErr(rw, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return false
	}
	return true
}

func (w *Watcher) handleAddSession(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		editRequest
		Session SSOSession `json:"session"`
	}
	if !decode(rw, r, &req) {
		return
	}
	action := "sso.add"
	if c, err := w.Config(); err == nil && c != nil {
		if _, ok := c.SSOSession(req.Session.Name); ok {
			action = "sso.edit"
		}
	}
	w.edit(rw, req.editRequest, action, func(_ *Config, f *File) error { return f.SetSSOSession(req.Session) })
}

func (w *Watcher) handleAddProfiles(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		editRequest
		Profiles []RoleProfile `json:"profiles"`
		// Repoint allows giving an existing ferrybox profile another
		// account or role (the user picked that name on purpose).
		Repoint bool `json:"repoint"`
	}
	if !decode(rw, r, &req) {
		return
	}
	if len(req.Profiles) == 0 {
		apiErr(rw, http.StatusBadRequest, errors.New("no profiles"))
		return
	}
	w.edit(rw, req.editRequest, "profiles.add", func(c *Config, f *File) error {
		if err := c.CheckRoleProfiles(req.Profiles, req.Repoint); err != nil {
			return err
		}
		for _, p := range req.Profiles {
			if err := f.SetRoleProfile(p); err != nil {
				return err
			}
		}
		return nil
	})
}

// cli runs AWSPath, or the aws found on $PATH or in Homebrew's folders
// (the daemon under launchd has neither on its PATH).
func (w *Watcher) cli() *CLI {
	path := w.AWSPath
	if path == "" {
		path = ToolPath("aws")
	}
	w.mu.Lock()
	log, tmp := w.log, w.tempDir
	w.mu.Unlock()
	return &CLI{Paths: w.Paths, Path: path, Log: log, TempDir: tmp}
}

func (w *Watcher) handleLogin(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := w.session(rw, name); !ok {
		return
	}
	if code, err := w.startLogin(name); err != nil {
		apiErr(rw, code, err)
		return
	}
	api.WriteJSON(rw, http.StatusAccepted, map[string]bool{"started": true})
}

// ErrLoginCancelled is the error of a sign-in CancelLogin ended.
var ErrLoginCancelled = errors.New("sign-in cancelled")

// startLogin starts `aws sso login` for the SSO session name in the
// background; on failure, the HTTP status says why (404, 409, 503). The
// files are read again when the copy in memory lacks name.
func (w *Watcher) startLogin(name string) (int, error) {
	c, err := w.Config()
	if c == nil {
		if err == nil {
			err = errors.New("not read yet")
		}
		return http.StatusServiceUnavailable, fmt.Errorf("aws config: %w", err)
	}
	if _, ok := c.SSOSession(name); !ok {
		fresh, _ := w.reload()
		if fresh == nil {
			return http.StatusNotFound, fmt.Errorf("no sso-session %q", name)
		}
		if _, ok := fresh.SSOSession(name); !ok {
			return http.StatusNotFound, fmt.Errorf("no sso-session %q", name)
		}
	}
	w.mu.Lock()
	if l := w.logins[name]; l != nil && l.Running {
		w.mu.Unlock()
		return http.StatusConflict, errors.New("a sign-in for this session is already running")
	}
	if w.logins == nil {
		w.logins = map[string]*loginState{}
	}
	base := w.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, loginTimeout)
	l := &loginState{Session: name, Running: true, Started: time.Now(), cancel: cancel, done: make(chan struct{})}
	w.logins[name] = l
	w.mu.Unlock()
	go func() {
		defer close(l.done)
		defer cancel()
		st, err := w.cli().login(ctx, name, capWriter{&w.mu, l}, true)
		w.mu.Lock()
		l.Running, l.Token, l.Ended, l.cancel = false, st, time.Now(), nil
		switch {
		case l.Cancelled:
			l.Error = ErrLoginCancelled.Error()
		case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
			l.Error = fmt.Sprintf("the sign-in was not approved within %s", loginTimeout)
		case err != nil:
			l.Error = err.Error()
		}
		cancelled := l.Cancelled
		w.mu.Unlock()
		w.accounts.forget(name) // a new sign-in: ask aws again
		if w.History != nil && !cancelled && base.Err() == nil {
			w.History.Record(loginLine(name, st, err, errors.Is(ctx.Err(), context.DeadlineExceeded)))
		}
	}()
	return http.StatusAccepted, nil
}

// handleLogout signs out of one SSO session on this machine: it removes
// the session's token from the AWS CLI's cache and the cached role
// credentials of its profiles, as `aws sso logout` does for every session.
// Neither file is read (the token is not revoked at AWS); a sign-in that
// is running is left to finish first (409).
func (w *Watcher) handleLogout(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, ok := w.session(rw, name)
	if !ok {
		return
	}
	w.mu.Lock()
	l := w.logins[name]
	running := l != nil && l.Running
	w.mu.Unlock()
	if running {
		apiErr(rw, http.StatusConflict, errors.New("a sign-in for this session is running; wait for it to end"))
		return
	}
	removed, err := w.signOut(c, name)
	if err != nil {
		apiErr(rw, http.StatusInternalServerError, err)
		return
	}
	w.accounts.forget(name)
	api.WriteJSON(rw, http.StatusOK, map[string]any{"signed_out": true, "removed": removed})
}

// signOut removes SSO session name's cached token and the cached role
// credentials of its profiles in c, and says how many files went.
func (w *Watcher) signOut(c *Config, name string) (int, error) {
	files := []string{w.Paths.TokenPath(name)}
	for _, p := range c.Profiles() {
		if p.SSOSession != name {
			continue
		}
		if path := w.Paths.RoleCachePath(p); path != "" {
			files = append(files, path)
		}
	}
	removed := 0
	for _, path := range files {
		switch err := os.Remove(path); {
		case err == nil:
			removed++
		case !errors.Is(err, fs.ErrNotExist):
			return removed, fmt.Errorf("sign out of %s: %w", name, err)
		}
	}
	return removed, nil
}

func (w *Watcher) handleLoginState(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := w.logins[r.PathValue("name")]
	if l == nil {
		apiErr(rw, http.StatusNotFound, errors.New("no sign-in started"))
		return
	}
	api.WriteJSON(rw, http.StatusOK, *l)
}

// AccountsJSON is what an SSO session can reach, next to the profiles that
// exist for it.
type AccountsJSON struct {
	Accounts []Account `json:"accounts"`
	// Profiles maps "<account id>/<role>" to the profile already set up.
	Profiles map[string]string `json:"profiles"`
	// Stale are profiles of this session whose role is gone. Flagged only.
	Stale []string `json:"stale"`
}

// Accounts lists what session can reach, with existing and stale profiles.
func (a *CLI) AccountsJSON(ctx context.Context, session string) (AccountsJSON, error) {
	accts, err := a.Accounts(ctx, session)
	if err != nil {
		return AccountsJSON{}, err
	}
	return accountsJSON(a.Paths, session, accts)
}

// accountsJSON puts the profiles in ~/.aws/config next to accts.
func accountsJSON(paths Paths, session string, accts []Account) (AccountsJSON, error) {
	c, err := Load(paths)
	if err != nil {
		return AccountsJSON{}, err
	}
	out := AccountsJSON{Accounts: accts, Profiles: map[string]string{}, Stale: []string{}}
	for _, p := range c.Profiles() {
		if p.SSOSession == session && p.AccountID != "" {
			if _, dup := out.Profiles[p.AccountID+"/"+p.RoleName]; !dup {
				out.Profiles[p.AccountID+"/"+p.RoleName] = p.Name
			}
		}
	}
	for _, p := range c.Stale(session, accts) {
		out.Stale = append(out.Stale, p.Name)
	}
	return out, nil
}

func (w *Watcher) handleAccounts(rw http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	// What aws answers is shared and kept a little (1 + N aws calls per
	// question); the profiles next to it are read fresh each time.
	session := r.PathValue("name")
	accts, err := w.accounts.do(ctx, session, func(ctx context.Context) ([]Account, error) {
		return w.cli().Accounts(ctx, session)
	})
	var out AccountsJSON
	if err == nil {
		out, err = accountsJSON(w.Paths, session, accts)
	}
	switch {
	case errors.Is(err, ErrSignedOut):
		apiErr(rw, http.StatusConflict, err) // code aws_signed_out, never 401
	case err != nil && strings.Contains(err.Error(), "no sso-session"):
		apiErr(rw, http.StatusNotFound, err)
	case err != nil:
		apiErr(rw, http.StatusBadGateway, err)
	default:
		api.WriteJSON(rw, http.StatusOK, out)
	}
}
