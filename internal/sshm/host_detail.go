package sshm

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// LoginCheck is a login check's result and when it ran.
type LoginCheck struct {
	HandshakeResult
	CheckedAt time.Time `json:"checked_at"`
}

// maxLoginChecks caps the login checks running at once (each is an ssh
// process for up to handshakeTimeout).
const maxLoginChecks = 4

// loginRun is a login check running now.
type loginRun struct {
	started   time.Time
	cancel    context.CancelFunc // set by loginContext
	cancelled bool
}

// checkCancelled is the message of a login check cancelled from Activity.
const checkCancelled = "the check was cancelled"

// startLogin marks a login check of name as running: false when one is
// running for it, or maxLoginChecks are.
func (hc *HealthChecker) startLogin(name string) bool {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if hc.checking == nil {
		hc.checking = map[string]*loginRun{}
	}
	if hc.checking[name] != nil || len(hc.checking) >= maxLoginChecks {
		return false
	}
	hc.checking[name] = &loginRun{started: time.Now()}
	return true
}

// loginContext is ctx, ended also when the running check of name is
// cancelled (Act); call release when the check is over.
func (hc *HealthChecker) loginContext(ctx context.Context, name string) (_ context.Context, release func()) {
	ctx, cancel := context.WithCancel(ctx)
	hc.mu.Lock()
	if c := hc.checking[name]; c != nil {
		c.cancel = cancel
	}
	hc.mu.Unlock()
	return ctx, cancel
}

// endLogin records res as name's last login check.
func (hc *HealthChecker) endLogin(name string, res HandshakeResult) LoginCheck {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if c := hc.checking[name]; c != nil && c.cancelled {
		res = HandshakeResult{Result: "error", Message: checkCancelled, DurationMS: res.DurationMS}
	}
	delete(hc.checking, name)
	if hc.logins == nil {
		hc.logins = map[string]LoginCheck{}
	}
	lc := LoginCheck{HandshakeResult: res, CheckedAt: time.Now().UTC()}
	hc.logins[name] = lc
	return lc
}

func (hc *HealthChecker) loginOf(name string) *LoginCheck {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	lc, ok := hc.logins[name]
	if !ok {
		return nil
	}
	return &lc
}

// HostKnownHosts is the body of GET /v1/hosts/{name}/known-hosts: the
// known_hosts entries ssh checks the host's key against.
type HostKnownHosts struct {
	// Name and Port are how known_hosts names the host (HostKeyAlias, else
	// HostName, as ssh -G says).
	Name string `json:"name"`
	Port int    `json:"port"`
	// Proxied: reached through ProxyJump or ProxyCommand (ssh still checks
	// the host's own key under Name).
	Proxied bool `json:"proxied,omitempty"`
	// Files are the known_hosts files ssh reads for it, user's first.
	Files   []string    `json:"files"`
	Entries []KnownHost `json:"entries"`
}

// KnownHostsFor reads the known_hosts entries for host, as ssh would look
// it up.
func (hc *HealthChecker) KnownHostsFor(ctx context.Context, host string) (HostKnownHosts, error) {
	settings := hc.Settings
	if settings == nil {
		settings = func(ctx context.Context, host string) (map[string]string, error) {
			return SSHSettings(ctx, hc.SSH, host)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cfg, err := settings(ctx, host)
	if err != nil {
		return HostKnownHosts{}, err
	}
	out := HostKnownHosts{Name: cfg["hostkeyalias"], Entries: []KnownHost{}}
	hostname := cfg["hostname"]
	if hostname == "" {
		hostname = host
	}
	if out.Name == "" || out.Name == "none" {
		out.Name = hostname
	}
	out.Port, _ = strconv.Atoi(cfg["port"])
	if out.Port == 0 {
		out.Port = 22
	}
	set := func(k string) bool { return cfg[k] != "" && cfg[k] != "none" }
	out.Proxied = set("proxyjump") || set("proxycommand")
	user, global := KnownHostsFiles(cfg, hc.Watcher.Paths.Home)
	out.Files = append(append([]string{}, user...), global...)
	entries, err := ReadKnownHosts(out.Files...)
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		if e.Names(out.Name, out.Port) {
			out.Entries = append(out.Entries, e)
		}
	}
	return out, nil
}

func (hc *HealthChecker) serveKnownHosts(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	c, _ := hc.Watcher.Config()
	if c == nil {
		api.WriteJSON(w, http.StatusServiceUnavailable, api.Error{Error: "the ssh config has not been read yet"})
		return
	}
	if _, ok := c.Host(name, LocalUser()); !ok {
		api.WriteJSON(w, http.StatusNotFound, api.Error{Error: fmt.Sprintf("no host named %q", name)})
		return
	}
	resp, err := hc.KnownHostsFor(r.Context(), name)
	if err != nil {
		api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
		return
	}
	api.WriteJSON(w, http.StatusOK, resp)
}
