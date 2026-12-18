package sshm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// State is a host's health.
type State string

const (
	Up      State = "up"      // the SSH port answered within SlowAfter
	Slow    State = "slow"    // it answered, but slowly
	Down    State = "down"    // it did not answer
	Unknown State = "unknown" // not checked (yet), or not checkable directly
)

const (
	// SlowAfter is the connect time above which a host is Slow.
	SlowAfter = 500 * time.Millisecond
	// DefaultCheckInterval is how often every host is checked.
	DefaultCheckInterval = 60 * time.Second
	// MaxChecks is how many connects run at once.
	MaxChecks = 8
	// checkTimeout bounds one connect.
	checkTimeout = 5 * time.Second
)

// Health is the result of the light check: a TCP connect to the SSH port.
type Health struct {
	State     State     `json:"state"`
	LatencyMS int64     `json:"latency_ms,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Error     string    `json:"error,omitempty"`
	// Via is the first jump host of a host reached through ProxyJump. That
	// host is checked instead (its health is in Jump); the host itself is
	// Unknown, since only ssh can reach it.
	Via  string  `json:"via,omitempty"`
	Jump *Health `json:"jump,omitempty"`
}

// target is what checking one host means.
type target struct {
	addr   string // host:port to connect to ("" if not checkable)
	via    string // first jump host, if any
	reason string // why it is not checkable
}

// planChecks works out, for every host, what to connect to.
func planChecks(c *Config, localUser string) map[string]target {
	out := map[string]target{}
	for _, h := range c.Hosts(localUser) {
		if h.Shadowed {
			continue
		}
		r := c.resolveListed(h.Name, localUser)
		if pc, ok := r.Get("proxycommand"); ok && !strings.EqualFold(pc.String(), "none") {
			out[h.Name] = target{reason: "reached through a ProxyCommand; only ssh can check it"}
			continue
		}
		if pj := r.ProxyJump(); pj != "" && !strings.EqualFold(pj, "none") {
			hop := strings.Split(pj, ",")[0]
			_, host, port := splitJump(hop)
			hr := c.resolveListed(host, localUser)
			if port == 0 {
				port = hr.Port()
			}
			out[h.Name] = target{addr: net.JoinHostPort(hr.HostName(), strconv.Itoa(port)), via: host}
			continue
		}
		out[h.Name] = target{addr: net.JoinHostPort(h.HostName, strconv.Itoa(h.Port))}
	}
	return out
}

// splitJump reads one ProxyJump hop: [user@]host[:port] or
// ssh://[user@]host[:port] (port 0: not given).
func splitJump(hop string) (user, host string, port int) {
	hop = strings.TrimPrefix(hop, "ssh://")
	if i := strings.LastIndex(hop, "@"); i >= 0 {
		user, hop = hop[:i], hop[i+1:]
	}
	if h, p, err := net.SplitHostPort(hop); err == nil {
		if n, err := strconv.Atoi(p); err == nil {
			return user, h, n
		}
	}
	return user, strings.Trim(hop, "[]"), 0
}

// HealthChecker is the daemon service that checks every host's SSH port in
// the background and serves GET /v1/hosts.
type HealthChecker struct {
	// Watcher supplies the configuration (required).
	Watcher *Watcher
	// Interval defaults to DefaultCheckInterval; each round waits it ±10%.
	Interval time.Duration
	// Dial defaults to a net.Dialer; tests replace it.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// SSH is the ssh binary for handshake checks (default "ssh").
	SSH string

	log     *slog.Logger
	meta    *MetaStore
	wake    chan struct{}
	mu      sync.Mutex
	results map[string]Health // by address
	plan    map[string]target // by host name
}

// Name implements daemon.Service.
func (hc *HealthChecker) Name() string { return "ssh-health" }

// Start implements daemon.Service.
func (hc *HealthChecker) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if hc.Watcher == nil {
		return nil, errors.New("no Watcher")
	}
	if hc.Interval <= 0 {
		hc.Interval = DefaultCheckInterval
	}
	if hc.Dial == nil {
		d := &net.Dialer{Timeout: checkTimeout}
		hc.Dial = d.DialContext
	}
	hc.log = h.Logger().With("service", hc.Name())
	if d := h.DB(); d != nil {
		hc.meta = NewMetaStore(d.DB)
	}
	hc.results = map[string]Health{}
	hc.wake = make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		hc.loop(ctx)
	}()
	return func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}, nil
}

// loop runs a round now, then every Interval (±10%), and early when the
// configuration changes or CheckNow is called.
func (hc *HealthChecker) loop(ctx context.Context) {
	var last *Config
	poll := time.NewTicker(DefaultPollInterval)
	defer poll.Stop()
	next := time.Now()
	for {
		cfg, _ := hc.Watcher.Config()
		if cfg != nil && (cfg != last || !time.Now().Before(next)) {
			last = cfg
			hc.round(ctx, cfg)
			jitter := time.Duration((rand.Float64()*0.2 - 0.1) * float64(hc.Interval))
			next = time.Now().Add(hc.Interval + jitter)
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		case <-hc.wake:
			next = time.Now()
		}
	}
}

// CheckNow asks for a round as soon as possible.
func (hc *HealthChecker) CheckNow() {
	select {
	case hc.wake <- struct{}{}:
	default:
	}
}

// round checks every address once, at most MaxChecks at a time.
func (hc *HealthChecker) round(ctx context.Context, c *Config) {
	plan := planChecks(c, LocalUser())
	addrs := map[string]bool{}
	for _, t := range plan {
		if t.addr != "" {
			addrs[t.addr] = true
		}
	}
	hc.mu.Lock()
	hc.plan = plan
	hc.mu.Unlock()

	sem := make(chan struct{}, MaxChecks)
	var wg sync.WaitGroup
	for addr := range addrs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			h := hc.check(ctx, addr)
			if ctx.Err() != nil {
				return
			}
			hc.mu.Lock()
			hc.results[addr] = h // shown as soon as it is known
			hc.mu.Unlock()
		}()
	}
	wg.Wait()
	// Forget addresses no host uses any more.
	hc.mu.Lock()
	for addr := range hc.results {
		if !addrs[addr] {
			delete(hc.results, addr)
		}
	}
	hc.mu.Unlock()
	hc.log.Debug("health round", "addresses", len(addrs))
}

// check connects to addr once.
func (hc *HealthChecker) check(ctx context.Context, addr string) Health {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	start := time.Now()
	conn, err := hc.Dial(ctx, "tcp", addr)
	took := time.Since(start)
	h := Health{CheckedAt: start.UTC(), LatencyMS: took.Milliseconds()}
	if err != nil {
		h.State, h.LatencyMS = Down, 0
		h.Error = dialError(err)
		return h
	}
	conn.Close()
	h.State = Up
	if took > SlowAfter {
		h.State = Slow
	}
	return h
}

// dialError is a short reason for a failed connect.
func dialError(err error) string {
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr):
		return "cannot resolve " + dnsErr.Name
	case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
		return "timed out"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Err != nil {
		return opErr.Err.Error()
	}
	return err.Error()
}

func isTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

// HealthOf returns a host's latest health.
func (hc *HealthChecker) HealthOf(name string) Health {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	t, ok := hc.plan[name]
	switch {
	case !ok:
		return Health{State: Unknown}
	case t.reason != "":
		return Health{State: Unknown, Error: t.reason}
	}
	r, checked := hc.results[t.addr]
	if !checked {
		r = Health{State: Unknown}
	}
	if t.via != "" {
		return Health{State: Unknown, Via: t.via, Jump: &r}
	}
	return r
}

// HostStatus is one host as GET /v1/hosts gives it.
type HostStatus struct {
	Host
	Group     string `json:"group,omitempty"`
	Container string `json:"container,omitempty"`
	Health    Health `json:"health"`
}

// HostsResponse is the body of GET /v1/hosts.
type HostsResponse struct {
	Hosts []HostStatus `json:"hosts"`
	Link  LinkState    `json:"link"`
	// Warnings are things in the config ferrybox could not follow exactly.
	Warnings []string `json:"warnings,omitempty"`
	// ConfigError is set when the config on disk does not parse; the hosts
	// are then from the last version that did.
	ConfigError string `json:"config_error,omitempty"`
}

// Routes implements daemon.Router.
func (hc *HealthChecker) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/hosts", Handler: http.HandlerFunc(hc.serveHosts)},
		{Pattern: "GET /v1/hosts/{name}", Handler: http.HandlerFunc(hc.serveHost)},
		{Pattern: "POST /v1/hosts/{name}/check", Handler: http.HandlerFunc(hc.serveHandshake), SocketOnly: true},
	}
}

// Hosts is the current list with metadata and health.
func (hc *HealthChecker) Hosts(ctx context.Context) (HostsResponse, error) {
	resp := HostsResponse{Hosts: []HostStatus{}}
	c, err := hc.Watcher.Config()
	if err != nil {
		resp.ConfigError = err.Error()
	}
	if c == nil {
		return resp, nil
	}
	meta := map[string]Meta{}
	if hc.meta != nil {
		if meta, err = hc.meta.All(ctx); err != nil {
			return resp, err
		}
	}
	for _, h := range c.Hosts(LocalUser()) {
		s := HostStatus{Host: h, Group: meta[h.Name].Group, Container: meta[h.Name].Container, Health: Health{State: Unknown}}
		if !h.Shadowed {
			s.Health = hc.HealthOf(h.Name)
		}
		resp.Hosts = append(resp.Hosts, s)
	}
	resp.Link, resp.Warnings = c.Link(), c.Warnings
	return resp, nil
}

func (hc *HealthChecker) serveHosts(w http.ResponseWriter, r *http.Request) {
	resp, err := hc.Hosts(r.Context())
	if err != nil {
		api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
		return
	}
	api.WriteJSON(w, http.StatusOK, resp)
}

func (hc *HealthChecker) serveHost(w http.ResponseWriter, r *http.Request) {
	resp, err := hc.Hosts(r.Context())
	if err != nil {
		api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
		return
	}
	for _, h := range resp.Hosts {
		if h.Name == r.PathValue("name") && !h.Shadowed {
			api.WriteJSON(w, http.StatusOK, h)
			return
		}
	}
	api.WriteJSON(w, http.StatusNotFound, api.Error{Error: fmt.Sprintf("no host named %q", r.PathValue("name"))})
}

func (hc *HealthChecker) serveHandshake(w http.ResponseWriter, r *http.Request) {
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
	api.WriteJSON(w, http.StatusOK, Handshake(r.Context(), hc.SSH, name))
}
