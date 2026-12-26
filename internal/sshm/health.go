package sshm

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// State is a host's health.
type State string

const (
	Up      State = "up"      // the SSH server answered within SlowAfter
	Slow    State = "slow"    // it answered, but slowly
	Down    State = "down"    // it did not answer, or not as an SSH server
	Unknown State = "unknown" // not checked (yet), or not checkable directly
)

const (
	// SlowAfter is the connect time above which a host is Slow.
	SlowAfter = 500 * time.Millisecond
	// DefaultCheckInterval is how often every host is checked. Each check
	// is a short visit to the SSH port (see check), which the server logs;
	// every 5 minutes keeps that well below what fail2ban or sshguard count.
	// `ferrybox hosts check` checks at once.
	DefaultCheckInterval = 5 * time.Minute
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

	// silent: nothing at the address answered at all, so it may as well be
	// this machine's network.
	silent bool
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
	// Notify, when set, gets notify.HostDown and notify.HostUp when an
	// address checked before changes between down and up (or slow). The
	// first result of an address is not news.
	Notify notify.Poster
	// History, when set, gets the results of each round. While the machine
	// is offline a host that does not answer is "not known" there, not
	// down.
	History history.HostRecorder
	// Heard, when set, gets the same as History, for the alerts.
	Heard func(at time.Time, checks []history.HostCheck)
	// Network returns "" while the machine has no network; nil means its
	// interfaces (networkState).
	Network func() string
	// Settings is `ssh -G host` for a host's known_hosts entries (default
	// SSHSettings with SSH); tests replace it.
	Settings func(ctx context.Context, host string) (map[string]string, error)

	log     *slog.Logger
	meta    *MetaStore
	wake    chan struct{}
	mu      sync.Mutex
	results map[string]Health // by address
	plan    map[string]target // by host name
	// logins are the last login checks (POST /v1/hosts/{name}/check), by
	// host name, and checking the ones running now.
	logins   map[string]LoginCheck
	checking map[string]*loginRun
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

	began, offline := time.Now(), hc.offline()
	sem := make(chan struct{}, MaxChecks)
	var wg sync.WaitGroup
	var chMu sync.Mutex
	var changes []hostChange
	var fresh []string // addresses whose first result is not down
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
			prev, had := hc.results[addr]
			hc.results[addr] = h // shown as soon as it is known
			names := directHosts(hc.plan, addr)
			hc.mu.Unlock()
			if had && len(names) > 0 && prev.State != Unknown && h.State != Unknown && (prev.State == Down) != (h.State == Down) {
				chMu.Lock()
				changes = append(changes, hostChange{addr, names, h})
				chMu.Unlock()
			} else if !had && h.State != Down && h.State != Unknown {
				chMu.Lock()
				fresh = append(fresh, addr)
				chMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ctx.Err() == nil {
		hc.mu.Lock()
		stillDown := hc.downBefore(changes)
		hc.mu.Unlock()
		// A down row left from before a restart: its host's first result
		// here is not news, so no change would ever dismiss it.
		hc.dismissDown(ctx, fresh)
		hc.notifyChanges(ctx, changes, stillDown)
		hc.record(plan, began, offline || hc.offline())
	}
	// Forget addresses no host uses any more, and their down rows (no
	// round would dismiss those either).
	var gone []string
	hc.mu.Lock()
	for addr := range hc.results {
		if !addrs[addr] {
			delete(hc.results, addr)
			gone = append(gone, addr)
		}
	}
	hc.mu.Unlock()
	if ctx.Err() == nil {
		hc.dismissDown(ctx, gone)
	}
	hc.log.Debug("health round", "addresses", len(addrs))
}

func (hc *HealthChecker) offline() bool {
	network := hc.Network
	if network == nil {
		network = networkState
	}
	return (hc.History != nil || hc.Heard != nil) && network() == ""
}

// Address is where a host's ssh is, for one that is reached without another
// host or a ProxyCommand; else "".
func (hc *HealthChecker) Address(host string) string {
	c, _ := hc.Watcher.Config()
	if c == nil {
		return ""
	}
	if t := planChecks(c, LocalUser())[host]; t.via == "" {
		return t.addr
	}
	return ""
}

// record hands the round that began then to History. No answer says nothing
// about a host when the machine was offline or slept during the round. When
// nothing at all answered, jump hosts included, it may be this machine's
// network: History decides (HostCheck.Silent), as it knows which hosts
// answered before, also before a restart.
func (hc *HealthChecker) record(plan map[string]target, began time.Time, offline bool) {
	if hc.History == nil && hc.Heard == nil {
		return
	}
	now := time.Now()
	// The monotonic clock stands still while the machine sleeps.
	asleep := now.Round(0).Sub(began.Round(0))-now.Sub(began) > 2*time.Second
	hc.mu.Lock()
	silent := true
	for _, t := range plan {
		if h, ok := hc.results[t.addr]; ok && !h.silent {
			silent = false
		}
	}
	var checks []history.HostCheck
	for name, t := range plan {
		h, ok := hc.results[t.addr]
		if t.addr == "" || t.via != "" || !ok {
			continue
		}
		c := history.HostCheck{Host: name, Addr: t.addr, State: string(h.State), LatencyMS: h.LatencyMS, Reason: h.Error, Silent: silent}
		if h.State == Down && (asleep || h.silent && offline) {
			c.State, c.Reason, c.Silent = history.HostUnknown, "", false
		}
		checks = append(checks, c)
	}
	hc.mu.Unlock()
	sort.Slice(checks, func(i, j int) bool { return checks[i].Host < checks[j].Host })
	if hc.Heard != nil {
		hc.Heard(began, append([]history.HostCheck(nil), checks...))
	}
	if hc.History != nil {
		hc.History.HostChecks(began, checks)
	}
}

// directHosts are the names of the hosts checked at addr itself, not
// through a jump host, sorted.
func directHosts(plan map[string]target, addr string) []string {
	var out []string
	for name, t := range plan {
		if t.addr == addr && t.via == "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// hostChange is an address that went down or came back in a round.
type hostChange struct {
	addr  string
	names []string
	h     Health
}

// notifyChanges posts a round's changes.
//
// Every host that went down keeps its own open row (key "host:<addr>")
// until it comes back, when that row is dismissed, so a later round never
// hides a host that is still down. When several go down in one round, their
// rows do not alert one by one: one summary alert (kept nowhere, keyed by
// the round's addresses, so only the same group again waits) names them and
// every host still down from earlier rounds. A network drop is one alert,
// not one per host.
// Hosts that came back get one row for the round ("3 hosts back up"), which
// folds with the same hosts' last one; down and up are never folded together.
//
// stillDown are the addresses down before this round and still down.
func (hc *HealthChecker) notifyChanges(ctx context.Context, changes, stillDown []hostChange) {
	if hc.Notify == nil || len(changes) == 0 {
		return
	}
	sortChanges(changes)
	sortChanges(stillDown)
	var down, up []hostChange
	for _, c := range changes {
		if c.h.State == Down {
			down = append(down, c)
		} else {
			up = append(up, c)
		}
	}
	post := func(e notify.Event) {
		if err := hc.Notify.Post(ctx, e); err != nil {
			hc.log.Warn("notification failed", "err", err)
		}
	}
	names := func(cs []hostChange) string {
		var all []string
		for _, c := range cs {
			all = append(all, strings.Join(c.names, ", "))
		}
		return strings.Join(all, "; ")
	}

	// Up first: dismiss each host's down row (in this goroutine, so it
	// cannot pass the Post that made it).
	back := addrsOf(up)
	hc.dismissDown(ctx, back)
	// Keyed by the addresses, so a flapping host's (or group's) "back up"
	// rows fold.
	switch {
	case len(up) == 1:
		post(notify.Event{Kind: notify.HostUp, Severity: notify.Success, Title: "ferrybox: " + names(up) + " is back up",
			Body: up[0].addr + " answers again.", Key: "up:" + up[0].addr, Link: hostsLink(up[0].names)})
	case len(up) > 1:
		post(notify.Event{Kind: notify.HostUp, Severity: notify.Success, Title: fmt.Sprintf("ferrybox: %d hosts back up", len(up)),
			Body: names(up) + " answer again.", Key: "up:" + strings.Join(back, ","), Link: "/ssh/hosts"})
	}

	still := ""
	if len(stillDown) > 0 {
		still = " Still down: " + names(stillDown) + "."
	}
	for _, c := range down {
		body := c.addr + " did not answer"
		if c.h.Error != "" {
			body += ": " + c.h.Error
		}
		body += "."
		if len(down) == 1 {
			body += still
		}
		// One host: its row is the alert (rate limited per host, so a
		// flapping host does not flood). Several: the summary alerts.
		post(notify.Event{Kind: notify.HostDown, Severity: notify.Error, Title: "ferrybox: " + strings.Join(c.names, ", ") + " is down",
			Body: body, Key: "host:" + c.addr, Link: hostsLink(c.names), NoAlert: len(down) > 1})
	}
	if len(down) > 1 {
		// Keyed by the round's addresses: the same group flapping waits
		// like one host does, while other hosts going down still alert.
		post(notify.Event{Kind: notify.HostDown, Severity: notify.Error, Title: fmt.Sprintf("ferrybox: %d hosts down", len(down)),
			Body: names(down) + " did not answer." + still, Key: "hosts:" + strings.Join(addrsOf(down), ","), Link: "/ssh/hosts", NoRow: true})
	}
}

// hostsLink is the dashboard page for a change at an address: the host's
// own page when one host is there, else the Hosts list.
func hostsLink(names []string) string {
	if len(names) == 1 {
		return "/ssh/hosts/" + url.PathEscape(names[0])
	}
	return "/ssh/hosts"
}

// dismissDown dismisses the down rows ("host:<addr>") of addrs.
func (hc *HealthChecker) dismissDown(ctx context.Context, addrs []string) {
	d, ok := hc.Notify.(interface {
		DismissKey(ctx context.Context, key string) error
	})
	if !ok {
		return
	}
	for _, addr := range addrs {
		if err := d.DismissKey(ctx, "host:"+addr); err != nil {
			hc.log.Warn("dismissing a host's notification", "err", err)
		}
	}
}

func addrsOf(cs []hostChange) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.addr)
	}
	return out
}

func sortChanges(cs []hostChange) {
	sort.Slice(cs, func(i, j int) bool { return cs[i].names[0] < cs[j].names[0] })
}

// downBefore lists the addresses that are down now, have hosts checked at
// them directly, and did not change in this round. The caller holds hc.mu.
func (hc *HealthChecker) downBefore(changes []hostChange) []hostChange {
	changed := map[string]bool{}
	for _, c := range changes {
		changed[c.addr] = true
	}
	var out []hostChange
	for addr, h := range hc.results {
		if h.State != Down || changed[addr] {
			continue
		}
		if names := directHosts(hc.plan, addr); len(names) > 0 {
			out = append(out, hostChange{addr, names, h})
		}
	}
	return out
}

// check visits addr once, the way a polite SSH client that changes its mind
// would: it sends its version line, reads the server's, then says goodbye
// with SSH_MSG_DISCONNECT ("by application") and closes. sshd logs that as
// "Received disconnect … 11: ferrybox health check" and "Disconnected
// from …", as for any ssh that quits, rather than the "Did not receive
// identification string" or "kex_exchange_identification" lines a bare
// connect leaves, which fail2ban's aggressive mode and sshguard count as
// attacks. The latency is the TCP connect time.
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
		h.silent = !errors.Is(err, syscall.ECONNREFUSED)
		return h
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	if err := sshHello(conn); err != nil {
		h.State = Down
		h.Error = err.Error()
		return h
	}
	h.State = Up
	if took > SlowAfter {
		h.State = Slow
	}
	return h
}

// probeVersion is the version line check sends (RFC 4253 section 4.2).
const probeVersion = "SSH-2.0-ferrybox_health\r\n"

// sshHello exchanges version lines on conn and sends a disconnect.
func sshHello(conn net.Conn) error {
	if _, err := io.WriteString(conn, probeVersion); err != nil {
		return fmt.Errorf("the port closed before SSH started: %s", dialError(err))
	}
	// The server may send other lines before its version line, which starts
	// with "SSH-". 4 KiB is plenty.
	r := bufio.NewReaderSize(io.LimitReader(conn, 4096), 4096)
	for {
		line, err := r.ReadString('\n')
		if strings.HasPrefix(line, "SSH-") {
			break
		}
		if err != nil {
			if isTimeout(err) {
				return errors.New("the port answers, but no SSH greeting came")
			}
			return errors.New("the port answers, but not as an SSH server")
		}
	}
	conn.Write(disconnectPacket)
	return nil
}

// disconnectPacket is SSH_MSG_DISCONNECT, reason 11 (by application), in the
// unencrypted binary packet format used before key exchange.
var disconnectPacket = func() []byte {
	const desc = "ferrybox health check"
	payload := []byte{1, 0, 0, 0, 11} // SSH_MSG_DISCONNECT, uint32 11
	payload = binary.BigEndian.AppendUint32(payload, uint32(len(desc)))
	payload = append(payload, desc...)
	payload = binary.BigEndian.AppendUint32(payload, 0) // language tag ""
	// packet_length (4) + padding_length (1) + payload + padding is a
	// multiple of 8, with at least 4 bytes of padding.
	pad := 8 - (5+len(payload))%8
	if pad < 4 {
		pad += 8
	}
	pkt := binary.BigEndian.AppendUint32(nil, uint32(1+len(payload)+pad))
	pkt = append(pkt, byte(pad))
	pkt = append(pkt, payload...)
	return append(pkt, make([]byte, pad)...)
}()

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
	// LoginCheck is the last login check since the daemon started, if any.
	LoginCheck *LoginCheck `json:"login_check,omitempty"`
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
		{Pattern: "GET /v1/hosts/{name}/known-hosts", Handler: http.HandlerFunc(hc.serveKnownHosts)},
		// The dashboard's "Test connection" (T-68): ssh in BatchMode, so it
		// never asks anything and changes nothing.
		{Pattern: "POST /v1/hosts/{name}/check", Handler: http.HandlerFunc(hc.serveHandshake)},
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
			s.LoginCheck = hc.loginOf(h.Name)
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
	if !hc.startLogin(name) {
		api.WriteJSON(w, http.StatusTooManyRequests, api.Error{Error: fmt.Sprintf("a check of %s is running already", name)})
		return
	}
	ctx, release := hc.loginContext(r.Context(), name)
	res := Handshake(ctx, hc.SSH, name)
	release()
	api.WriteJSON(w, http.StatusOK, hc.endLogin(name, res))
}
