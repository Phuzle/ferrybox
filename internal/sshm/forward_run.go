package sshm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Forward states, as ForwardStatus.State shows them.
const (
	StateOff       = "off"         // switched off
	StateStarting  = "starting"    // ssh is running, not yet logged in
	StateConnected = "connected"   // logged in; the forward is up
	StateRetrying  = "retrying"    // ssh ended; waiting to start it again
	StatePortInUse = "port-in-use" // another program has the local port; checked again with backoff
	// StateWaiting: ssh waits on a question held for the user (a password,
	// a new host key): `ferrybox prompts` answers it.
	StateWaiting    = "waiting-for-you"
	StateNotRunning = "not-running" // the daemon is not running (CLI only)
)

// ForwardStatus is a saved forward and how it is doing.
type ForwardStatus struct {
	Forward
	State string `json:"state"`
	// Since is when it connected (RFC 3339), while connected.
	Since string `json:"since,omitempty"`
	// Retries counts the failed starts since the last connection that
	// lasted (Forwards.StableAfter).
	Retries int `json:"retries"`
	// LastError is why ssh last ended or could not start.
	LastError   string `json:"lastError,omitempty"`
	LastErrorAt string `json:"lastErrorAt,omitempty"`
	// NextTry is when it starts again, while retrying.
	NextTry string `json:"nextTry,omitempty"`
	// Warning is about the host's ssh config: forwards of its own that run
	// alongside this one.
	Warning string `json:"warning,omitempty"`
	// NeedsTool is the program that is not installed and Install the
	// command that installs it, in StateNeedsTool.
	NeedsTool string `json:"needsTool,omitempty"`
	Install   string `json:"install,omitempty"`
	// ProfileMissing: an SSM forward whose AWS profile is no longer in the
	// AWS config (its SSO session was deleted). It cannot be switched on
	// until it is given another profile.
	ProfileMissing bool `json:"profileMissing,omitempty"`
	// AWSProfile and KubeCluster are, for a kubectl forward, the AWS
	// profile its context gets credentials from and the EKS cluster it
	// reaches, when the context says (KubeContext).
	AWSProfile  string `json:"awsProfile,omitempty"`
	KubeCluster string `json:"kubeCluster,omitempty"`
}

// Forwards is the daemon service that runs every enabled saved forward as a
// supervised `ssh -N -o ExitOnForwardFailure=yes` child: started again with
// backoff when it ends, and at once when the network changes.
type Forwards struct {
	// SSH is the ssh program; "" means "ssh" on PATH.
	SSH string
	// Args go before ferrybox's own (tests pass -F <config>).
	Args []string
	// Backoff between attempts: MinBackoff doubling to MaxBackoff, with
	// jitter. Defaults 1 s and 2 min.
	MinBackoff, MaxBackoff time.Duration
	// StableAfter is how long a connection must last for the backoff and
	// Retries to reset. Default 1 min.
	StableAfter time.Duration
	// ConnectGrace: an ssh that is still running this long after it started
	// counts as connected even if it never logged "Authenticated to" (an
	// older ssh). Default 15 s.
	ConnectGrace time.Duration
	// NetInterval is how often the network interfaces are compared.
	// Default 5 s.
	NetInterval time.Duration
	// Network returns a value that changes when the network does; nil means
	// the up, non-loopback interfaces and their addresses.
	Network func() string
	// PortFree reports whether a local forward's port can be bound; nil
	// means a real listen check.
	PortFree func(f Forward) error
	// Config returns the host's ssh configuration as `ssh -G` prints it
	// (lower-case keys); nil means running ssh -G.
	Config func(ctx context.Context, f Forward) (map[string][]string, error)
	// MaxStarting caps how many ssh may be logging in at once (after a
	// network change every forward starts again). Default 4.
	MaxStarting int
	// AWS returns the aws program for SSM forwards, looked up at each
	// start; nil means "aws" on PATH. AWSEnv, if set, is its environment.
	// serve.go finds both outside PATH too: a launchd PATH has neither aws
	// nor session-manager-plugin.
	AWS    func() string
	AWSEnv func() []string
	// SSMPluginPath returns session-manager-plugin's path, looked up at
	// each start of an SSM forward; "" means it is not installed, and the
	// forward waits in StateNeedsTool without running aws. nil skips the
	// check (aws then says so itself, which is treated the same).
	SSMPluginPath func() string
	// AWSProfileExists, if set, says whether an AWS profile is in the AWS
	// config (ForwardStatus.ProfileMissing).
	AWSProfileExists func(profile string) bool
	// Kubectl returns kubectl's path for kubectl forwards, looked up at
	// each start; "" means it is not installed (StateNeedsTool). nil means
	// "kubectl" on PATH. KubeEnv, if set, is its environment (aws must be
	// on its PATH for EKS contexts).
	Kubectl func() string
	KubeEnv func() []string
	// KubeContext, if set, says what a kubeconfig context gets from AWS
	// (ForwardStatus.AWSProfile, needs-aws-sign-in, the alert's page).
	KubeContext func(name string) (KubeInfo, bool)
	// Askpass, when set, sends ssh's questions (a password, a new host key)
	// to the user instead of failing them: ssh runs without BatchMode and
	// with Askpass.Env.
	Askpass *Askpass
	// Notify, when set, gets notify.ForwardDropped when a connected forward
	// goes down (not when it is restarted on purpose) and
	// notify.ForwardBack when it connects again.
	Notify notify.Poster
	// Changes, when set, hears when a forward's log or history grows
	// (notify.Change "forward.log" and "forward.history" with its id), so
	// the dashboard asks again at once. A burst sends one per kind.
	Changes notify.Changer
	// History, when set, hears when a forward connects and ends.
	History history.TunnelRecorder
	// Now is the clock for the dashboard's confirm tokens (default
	// time.Now).
	Now func() time.Time

	starting chan struct{} // MaxStarting slots
	confirms confirmTokens // DELETE /v1/forwards/{id} from the dashboard

	mu      sync.Mutex
	store   *ForwardStore
	log     *slog.Logger
	ctx     context.Context
	runners map[int64]*runner
	wg      sync.WaitGroup
	// stopWhy is why the next Reload stops a forward's runner, for its
	// history (set by the routes that switch it off or change it).
	stopWhy map[int64]HistoryEntry
	// restart are the forwards the next Reload stops and starts again even
	// though they have not changed (switched on again after AWS refused
	// them).
	restart map[int64]bool

	changeMu sync.Mutex
	changes  map[notify.Change]bool // sent within changeEvery
}

var _ daemon.Service = (*Forwards)(nil)

// Name implements daemon.Service.
func (s *Forwards) Name() string { return "forwards" }

func (s *Forwards) defaults() {
	if s.SSH == "" {
		s.SSH = "ssh"
	}
	if s.AWS == nil {
		s.AWS = func() string { return "aws" }
	}
	if s.MinBackoff <= 0 {
		s.MinBackoff = time.Second
	}
	if s.MaxBackoff <= 0 {
		s.MaxBackoff = 2 * time.Minute
	}
	if s.StableAfter <= 0 {
		s.StableAfter = time.Minute
	}
	if s.ConnectGrace <= 0 {
		s.ConnectGrace = 15 * time.Second
	}
	if s.NetInterval <= 0 {
		s.NetInterval = 5 * time.Second
	}
	if s.Network == nil {
		s.Network = networkState
	}
	if s.PortFree == nil {
		s.PortFree = portFree
	}
	if s.Config == nil {
		s.Config = s.sshConfig
	}
	if s.MaxStarting <= 0 {
		s.MaxStarting = 4
	}
	s.starting = make(chan struct{}, s.MaxStarting)
}

// Start implements daemon.Service: it starts the enabled forwards and
// watches the network.
func (s *Forwards) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.defaults()
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.store = NewForwardStore(h.DB().DB)
	s.log = h.Logger().With("service", s.Name())
	s.ctx = ctx
	s.runners = map[int64]*runner{}
	s.stopWhy = map[int64]HistoryEntry{}
	s.restart = map[int64]bool{}
	s.mu.Unlock()
	if err := s.store.PruneOld(ctx); err != nil {
		s.log.Warn("could not drop old forward logs", "err", err)
	}
	s.reapOrphans(ctx)
	if err := s.Reload(ctx); err != nil {
		cancel()
		return nil, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.watchNetwork(ctx)
	}()
	return func(stopCtx context.Context) error {
		s.mu.Lock()
		for _, r := range s.runners {
			r.setWhy(HistoryEntry{Event: HistStopped, Reason: "ferrybox stopped"})
		}
		s.mu.Unlock()
		cancel()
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

// started returns the store once Start has run.
func (s *Forwards) started() (*ForwardStore, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store, s.store != nil && s.ctx.Err() == nil
}

// Reload makes the running forwards match the saved ones: it starts the
// enabled ones that are not running and stops the rest.
func (s *Forwards) Reload(ctx context.Context) error {
	st, ok := s.started()
	if !ok {
		return errors.New("forwards: not running")
	}
	saved, err := st.List(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	want := map[int64]Forward{}
	for _, f := range saved {
		if f.Enabled {
			want[f.ID] = f
		}
	}
	stopped := map[int64]*runner{}
	for id, r := range s.runners {
		if f, ok := want[id]; !ok || !sameForward(f, r.f) || s.restart[id] {
			if why, ok := s.stopWhy[id]; ok {
				r.setWhy(why)
			}
			r.stop()
			delete(s.runners, id)
			stopped[id] = r
		}
	}
	clear(s.stopWhy)
	clear(s.restart)
	for id, f := range want {
		if s.runners[id] == nil {
			r := newRunner(f)
			if old := stopped[id]; old != nil {
				r.prev = old.done // let the old ssh free the port first
			}
			s.runners[id] = r
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				r.loop(s.ctx, s)
			}()
		}
	}
	return nil
}

func sameForward(a, b Forward) bool {
	a.Enabled, b.Enabled, a.Created, b.Created = true, true, "", ""
	return a == b
}

// Status returns every saved forward with its state.
func (s *Forwards) Status(ctx context.Context) ([]ForwardStatus, error) {
	st, ok := s.started()
	if !ok {
		return nil, errors.New("forwards: not running")
	}
	saved, err := st.List(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	out := make([]ForwardStatus, len(saved))
	for i, f := range saved {
		out[i] = ForwardStatus{Forward: f, State: StateOff}
		if r := s.runners[f.ID]; r != nil && f.Enabled {
			out[i] = r.status()
			out[i].Forward = f
		}
	}
	s.mu.Unlock()
	if s.AWSProfileExists != nil {
		for i := range out {
			out[i].ProfileMissing = out[i].Via == ViaSSM && !s.AWSProfileExists(out[i].Host)
		}
	}
	for i := range out {
		if out[i].Via == ViaKubectl {
			info := s.kubeInfo(out[i].Forward)
			out[i].AWSProfile, out[i].KubeCluster = info.Profile, info.Cluster
		}
	}
	return out, nil
}

// watchNetwork restarts every forward when the network changes (a new
// Wi-Fi, a VPN, waking up), instead of waiting for ssh's keep-alives to
// notice the old connection is dead.
func (s *Forwards) watchNetwork(ctx context.Context) {
	last := s.Network()
	t := time.NewTicker(s.NetInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := s.Network()
		if now == last {
			continue
		}
		last = now
		s.log.Info("network changed; restarting forwards")
		s.mu.Lock()
		for _, r := range s.runners {
			r.kick("the network changed")
		}
		s.mu.Unlock()
	}
}

// virtualIfaces are interface name prefixes whose churn says nothing about
// the route to a server: VPN and tunnel devices (utun, gif, stf, tun, tap),
// Apple peer-to-peer links (awdl, llw, ap, anpi, p2p), bridges and virtual
// machines' and containers' links.
var virtualIfaces = []string{"utun", "awdl", "llw", "ap", "anpi", "p2p", "gif", "stf", "bridge", "br-", "virbr",
	"docker", "veth", "vmnet", "vmenet", "vboxnet", "tun", "tap", "zt", "tailscale", "wg"}

// networkState describes the physical network: the up, non-loopback,
// non-virtual interfaces with their IPv4 addresses and IPv6 /64 prefixes,
// leaving out link-local addresses. A prefix, not the address, because
// macOS and Linux rotate temporary IPv6 addresses within it.
func networkState() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return "error: " + err.Error()
	}
	var parts []string
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || virtualIface(i.Name) {
			continue
		}
		addrs, _ := i.Addrs()
		var as []string
		for _, a := range addrs {
			if k := addrKey(a); k != "" && !slices.Contains(as, k) {
				as = append(as, k)
			}
		}
		if len(as) == 0 {
			continue
		}
		slices.Sort(as)
		parts = append(parts, i.Name+"="+strings.Join(as, ","))
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

func virtualIface(name string) bool {
	for _, p := range virtualIfaces {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// addrKey is what of an interface address counts: an IPv4 address, or an
// IPv6 /64; "" for link-local ones.
func addrKey(a net.Addr) string {
	ipn, ok := a.(*net.IPNet)
	if !ok {
		return a.String()
	}
	ip := ipn.IP
	if ip.IsLinkLocalUnicast() || ip.IsLoopback() {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return (&net.IPNet{IP: ip.Mask(net.CIDRMask(64, 128)), Mask: net.CIDRMask(64, 128)}).String()
}

// reapOrphans stops ssh processes a daemon that crashed left running: each
// was recorded with its command line when it started, and is stopped (its
// whole process group) only if that pid still runs that command.
func (s *Forwards) reapOrphans(ctx context.Context) {
	procs, err := s.store.procs(ctx)
	if err != nil {
		s.log.Warn("could not read the ssh processes of the last run", "err", err)
		return
	}
	var left []int
	for _, p := range procs {
		if sameCommand(commandOf(ctx, p.pid), p.command) {
			s.log.Warn("stopping an ssh left running by a daemon that did not stop cleanly", "pid", p.pid)
			signalGroup(p.pid, sigTerm)
			left = append(left, p.pid)
		}
		s.store.forgetProc(ctx, p.pid)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(left) > 0 && time.Now().Before(deadline) {
		left = slices.DeleteFunc(left, func(pid int) bool { return !groupAlive(pid) })
		time.Sleep(50 * time.Millisecond)
	}
	for _, pid := range left {
		signalGroup(pid, sigKill)
	}
}

// sshConfig runs `ssh -G` for the forward's host: what ssh will use,
// including forwards the user's config adds.
func (s *Forwards) sshConfig(ctx context.Context, f Forward) (map[string][]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := append(append([]string(nil), s.Args...), "-G", "--", f.Host)
	out, err := exec.CommandContext(ctx, s.SSH, args...).Output()
	if err != nil {
		return nil, err
	}
	cfg := map[string][]string{}
	for _, l := range strings.Split(string(out), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		if k != "" {
			cfg[strings.ToLower(k)] = append(cfg[strings.ToLower(k)], v)
		}
	}
	return cfg, nil
}

// configWarning names the forwards a host's ssh config opens by itself.
// They cannot be turned off for our ssh alone (ClearAllForwardings would
// clear ours too), so the user is told.
func configWarning(cfg map[string][]string) string {
	var fw []string
	for _, k := range [][2]string{{"localforward", "LocalForward"}, {"remoteforward", "RemoteForward"}, {"dynamicforward", "DynamicForward"}} {
		for _, v := range cfg[k[0]] {
			fw = append(fw, k[1]+" "+v)
		}
	}
	if len(fw) == 0 {
		return ""
	}
	return "the ssh config of this host opens forwards of its own (" + strings.Join(fw, ", ") +
		"); they run with this one, and when one fails ssh exits and this forward restarts. " +
		"Move them out of the Host block, or into a host alias used only by plain ssh."
}

// portFree checks that a local forward's port can be bound, by binding it
// for a moment.
func portFree(f Forward) error {
	if !f.Local() {
		return nil
	}
	for _, addr := range f.listenAddrs() {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			if errors.Is(err, syscall.EADDRNOTAVAIL) || strings.Contains(err.Error(), "cannot assign requested address") {
				continue // no such address here (e.g. no IPv6 loopback)
			}
			if errors.Is(err, syscall.EADDRINUSE) {
				return fmt.Errorf("%s is in use by another program", addr)
			}
			return err
		}
		ln.Close()
	}
	return nil
}

// runner supervises one forward.
type runner struct {
	f      Forward
	cancel context.CancelFunc
	ctx    context.Context
	// stopAsked: stop was called, maybe before loop set cancel (a forward
	// switched off right after it was switched on).
	stopAsked bool
	kickc     chan struct{}
	done      chan struct{} // closed when loop returns
	prev      chan struct{} // the previous runner of this forward, if any

	mu      sync.Mutex
	st      ForwardStatus
	dropped bool // a drop was posted and no "back" yet
	trouble bool // the timeline has a problem and no "back" yet
	kickWhy string
	// why is why the runner was stopped, for the history; nil means a
	// plain stop (the forward was deleted or changed).
	why *HistoryEntry

	lines lineBudget

	// started is when the runner began, and last its log's newest line,
	// for Activity.
	started time.Time
	last    string
}

func newRunner(f Forward) *runner {
	return &runner{f: f, kickc: make(chan struct{}, 1), done: make(chan struct{}), st: ForwardStatus{Forward: f, State: StateStarting},
		started: time.Now()}
}

func (r *runner) status() ForwardStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

func (r *runner) set(fn func(st *ForwardStatus)) {
	r.mu.Lock()
	fn(&r.st)
	r.mu.Unlock()
}

// post sends a drop (once until the forward is back) or a "back" (only
// after a drop) to s.Notify.
func (r *runner) post(ctx context.Context, s *Forwards, log *slog.Logger, kind notify.Kind, err error) {
	if s.Notify == nil {
		return
	}
	r.mu.Lock()
	send := (kind == notify.ForwardDropped) != r.dropped
	r.dropped = kind == notify.ForwardDropped
	r.mu.Unlock()
	if !send {
		return
	}
	e := notify.Event{Kind: kind, Key: "forward:" + strconv.FormatInt(r.f.ID, 10), Link: r.link()}
	if kind == notify.ForwardDropped {
		e.Severity, e.Title = notify.Warning, "ferrybox: forward to "+r.f.Host+" dropped"
		e.Body = r.f.String() + ": " + err.Error() + ". ferrybox keeps trying."
	} else {
		e.Severity, e.Title = notify.Success, "ferrybox: forward to "+r.f.Host+" is back"
		e.Body = r.f.String()
	}
	if err := s.Notify.Post(context.WithoutCancel(ctx), e); err != nil {
		log.Warn("notification failed", "err", err)
	}
}

// forwardLink is the dashboard page of f's alerts. An SSM tunnel's is the
// page of the database it goes to (the first label of its target, the
// database's endpoint), with its profile, as tunnelHref in
// web/src/lib/links.ts; any other forward's is its own page,
// /tunnels/<id> (forwardHref there).
func forwardLink(f Forward) string {
	if f.Via != ViaSSM && f.Via != ViaKubectl {
		return "/tunnels/" + strconv.FormatInt(f.ID, 10)
	}
	if f.Via == ViaKubectl {
		return "/aws/clusters" // runner.link knows the cluster
	}
	q := url.Values{"profile": {f.Host}}.Encode()
	id, _, _ := strings.Cut(f.TargetHost, ".")
	if id == "" {
		return "/aws/databases?" + q
	}
	return "/aws/databases/" + url.PathEscape(id) + "?" + q
}

// link is the dashboard page of r's alerts: forwardLink, or for a kubectl
// forward its EKS cluster's page as its context said at the last start.
func (r *runner) link() string {
	if r.f.Via == ViaKubectl {
		st := r.status()
		return kubeLink(KubeInfo{Profile: st.AWSProfile, Cluster: st.KubeCluster})
	}
	return forwardLink(r.f)
}

// refused records that AWS refused the forward (StateNotAllowed), posts
// one notification, and waits for the runner to be stopped: the forward
// starts again only when it is changed or switched on again (Forwards.retry),
// never by itself, a network change or a sign-in.
func (r *runner) refused(ctx context.Context, s *Forwards, log *slog.Logger, err error) {
	log.Warn("AWS did not allow the forward; not retrying it until it is changed or switched on again", "err", err)
	r.halt(ctx, s, log, StateNotAllowed, err, notify.Event{Key: "forward:" + strconv.FormatInt(r.f.ID, 10),
		Title: "ferrybox: AWS did not allow the tunnel through " + r.f.Host,
		Body:  err.Error() + " ferrybox does not retry it until you change its profile or switch it on again."})
}

// needsTool records that a program the forward needs is not installed
// (StateNeedsTool), posts one notification (one for all the forwards
// waiting on that program) and waits, as refused does: switching the
// forward on again looks for the program again.
func (r *runner) needsTool(ctx context.Context, s *Forwards, log *slog.Logger, err error) {
	var nt *NeedsToolError
	errors.As(err, &nt)
	r.set(func(st *ForwardStatus) { st.NeedsTool, st.Install = nt.Tool, nt.Install })
	log.Warn("a program the forward needs is not installed; not retrying it until it is switched on again", "tool", nt.Tool)
	what := "Tunnels through AWS Session Manager need it."
	if r.f.Via == ViaKubectl {
		what = "kubectl port-forwards need it."
	}
	r.halt(ctx, s, log, StateNeedsTool, err, notify.Event{Key: "tool:" + nt.Tool,
		Title: "ferrybox: " + nt.Tool + " is not installed",
		Body:  what + " Install it with: " + nt.Install + ", then press Try again on the tunnel."})
}

// halt puts the forward in state (not retried), posts e as an error
// notification about it and waits for the runner to be stopped.
func (r *runner) halt(ctx context.Context, s *Forwards, log *slog.Logger, state string, err error, e notify.Event) {
	now := time.Now()
	r.set(func(st *ForwardStatus) {
		st.Retries++
		st.State, st.Since, st.NextTry = state, "", ""
		st.LastError, st.LastErrorAt = err.Error(), now.UTC().Format(time.RFC3339)
	})
	if s.Notify != nil {
		e.Kind, e.Severity, e.Link = notify.ForwardDropped, notify.Error, r.link()
		if perr := s.Notify.Post(context.WithoutCancel(ctx), e); perr != nil {
			log.Warn("notification failed", "err", perr)
		}
	}
	<-ctx.Done()
}

// halted reports whether a forward in this state waits to be switched on
// again (it is not retried by itself).
func halted(state string) bool { return state == StateNotAllowed || state == StateNeedsTool }

// retry starts forward id again if it is not retried by itself (AWS refused
// it, or a program it needs is missing): it is what switching such a
// forward on (it is still enabled) means. The next
// Reload stops the old runner and starts a new one after it, as for a
// changed forward, so the old runner's "restarted" entry comes before the
// new one's "starting" (and its port is free first).
func (s *Forwards) retry(id int64, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runners[id]; r != nil && halted(r.status().State) {
		s.stopWhy[id] = HistoryEntry{Event: HistRestarted, Reason: why}
		s.restart[id] = true
	}
}

func (r *runner) stop() {
	r.mu.Lock()
	r.stopAsked = true
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// setWhy says why the runner is being stopped, for its history.
func (r *runner) setWhy(e HistoryEntry) {
	r.mu.Lock()
	r.why = &e
	r.mu.Unlock()
}

// kick ends the current ssh (or the wait) so the forward starts again now;
// why goes in its log and history.
func (r *runner) kick(why string) {
	r.mu.Lock()
	r.kickWhy = why
	r.mu.Unlock()
	select {
	case r.kickc <- struct{}{}:
	default:
	}
}

func (r *runner) loop(parent context.Context, s *Forwards) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	r.ctx, r.cancel = ctx, cancel
	if r.stopAsked {
		cancel()
	}
	r.mu.Unlock()
	defer cancel()
	defer close(r.done)
	if r.prev != nil {
		select {
		case <-r.prev:
		case <-ctx.Done():
			return
		}
	}
	log := s.log.With("forward", r.f.ID, "host", r.f.Host, "spec", r.f.String())
	start := HistoryEntry{Event: HistStarting, LocalPort: r.f.BindPort}
	if r.f.Via == ViaSSM {
		start.Profile = r.f.Host
	}
	if r.f.Via == ViaKubectl {
		info := s.kubeInfo(r.f)
		start.Profile = info.Profile
		r.set(func(st *ForwardStatus) { st.AWSProfile, st.KubeCluster = info.Profile, info.Cluster })
	}
	s.note(r, start, "Starting "+r.describe())
	defer func() { r.stopped(s) }()
	backoff := s.MinBackoff
	for try := 1; ctx.Err() == nil; try++ {
		var err error
		state := StateRetrying
		connectedFor := time.Duration(0)
		kicked := false
		if terr := s.preflight(r.f); terr != nil {
			err = terr
		} else if perr := s.PortFree(r.f); perr != nil {
			err, state = perr, StatePortInUse
		} else {
			r.set(func(st *ForwardStatus) {
				st.State, st.NextTry, st.Since, st.NeedsTool, st.Install = StateStarting, "", "", "", ""
			})
			if try > 1 {
				s.logLine(r, LogFerrybox, fmt.Sprintf("Starting again (try %d)", try))
			}
			connectedFor, kicked, err = r.runOnce(ctx, s, log)
			if errors.Is(err, ErrNeedsAWSSignIn) {
				state = StateNeedsAWSSignIn
			}
		}
		if ctx.Err() != nil {
			r.mu.Lock()
			if r.why != nil && connectedFor > 0 {
				r.why.DurationMs = connectedFor.Milliseconds()
			}
			r.mu.Unlock()
			return
		}
		if !kicked && errors.Is(err, ErrAWSNotAllowed) {
			s.note(r, HistoryEntry{Event: HistNotAllowed, Reason: err.Error()}, "Not allowed by AWS: "+err.Error()+" Not retried until it is changed or switched on again.")
			r.refused(ctx, s, log, err)
			return
		}
		if !kicked && errors.Is(err, ErrNeedsTool) {
			s.note(r, HistoryEntry{Event: HistNeedsTool, Reason: err.Error()}, "Cannot start: "+err.Error()+". Not retried until it is switched on again.")
			r.needsTool(ctx, s, log, err)
			return
		}
		if connectedFor >= s.StableAfter || kicked {
			backoff = s.MinBackoff
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		if kicked {
			wait = 0
		}
		now := time.Now()
		r.set(func(st *ForwardStatus) {
			if connectedFor >= s.StableAfter {
				st.Retries = 0
			}
			if !kicked {
				st.Retries++
			}
			st.State, st.Since = state, ""
			st.LastError, st.LastErrorAt = err.Error(), now.UTC().Format(time.RFC3339)
			st.NextTry = now.Add(wait).UTC().Format(time.RFC3339)
		})
		if !kicked {
			log.Warn("forward stopped", "err", err, "retry_in", wait.Round(time.Millisecond))
			if connectedFor > 0 {
				r.post(ctx, s, log, notify.ForwardDropped, err)
			}
		}
		switch {
		case kicked:
			why := strings.TrimPrefix(err.Error(), "restarted: ")
			s.note(r, HistoryEntry{Event: HistRestarted, Reason: why, DurationMs: connectedFor.Milliseconds()}, "Starting again: "+why)
		case connectedFor > 0:
			s.note(r, HistoryEntry{Event: HistDropped, Reason: err.Error(), DurationMs: connectedFor.Milliseconds()},
				fmt.Sprintf("Dropped after %s: %s. Trying again in %s.", roundDuration(connectedFor), clause(err), roundDuration(wait)))
		default:
			s.note(r, HistoryEntry{Event: HistFailed, Reason: err.Error()},
				fmt.Sprintf("Could not connect: %s. Trying again in %s.", clause(err), roundDuration(wait)))
		}
		select {
		case <-ctx.Done():
			return
		case <-r.kickc:
			backoff = s.MinBackoff
		case <-time.After(wait):
			backoff = min(backoff*2, s.MaxBackoff)
		}
	}
}

// askPoll is how often a starting forward checks for a held askpass question.
var askPoll = 250 * time.Millisecond

// sshArgs are the arguments of the ssh that runs f, for an ssh that knows
// ForkAfterAuthentication (OpenSSH 8.7 and later).
func (s *Forwards) sshArgs(f Forward) []string { return s.sshArgsFor(f, true) }

// sshArgsFor builds ssh's arguments. Options on the command line win over
// the user's ssh config (ssh takes the first value it reads), so these also
// undo settings a config may have for the host:
//   - GatewayPorts=no: a forward without a bind address listens on
//     loopback, never on every interface (a SOCKS proxy open to the LAN).
//     A bind address the user gave (-public) is still used as given.
//   - ForkAfterAuthentication=no: ssh stays the daemon's child.
//   - ClearAllForwardings=no, ExitOnForwardFailure=yes: the forward is set
//     up, or ssh exits and is started again.
//   - ForwardAgent, ForwardX11, Tunnel off: a long-lived connection made
//     for a port gives the server nothing else.
//   - BatchMode=yes, unless Askpass sends ssh's questions to the user.
func (s *Forwards) sshArgsFor(f Forward, fork bool) []string {
	args := append([]string(nil), s.Args...)
	args = append(args,
		"-N", "-T",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ClearAllForwardings=no",
		"-o", "GatewayPorts=no",
	)
	if fork {
		args = append(args, "-o", "ForkAfterAuthentication=no")
	}
	if s.Askpass == nil {
		args = append(args, "-o", "BatchMode=yes") // never wait on a prompt nobody sees
	}
	return append(args,
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "Tunnel=no",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ConnectTimeout=20",
		"-o", "ControlMaster=no", "-o", "ControlPath=none", // its own connection, not a shared master
		"-o", "PermitLocalCommand=no",
		"-o", "LogLevel=VERBOSE", // for "Authenticated to …"
		"-"+f.Kind, f.Spec(),
		"--", f.Host,
	)
}

// stderrLines reads ssh's stderr (and, for an SSM forward, the plugin's
// stdout) as it is written: it notices the login, hands every line to
// onLine (the forward's log), and keeps the last few lines that are not
// debug output, for the error.
type stderrLines struct {
	onAuth  func()
	onLine  func(stream, line string) // nil: lines are not logged
	via     string                    // Forward.Via: ssh (""), aws ssm and session-manager-plugin, or kubectl
	mu      sync.Mutex
	part    []byte // stderr's unfinished line
	outPart []byte // stdout's
	tail    []string
	login   LoginLines // evidence that the server refused the login
}

func (w *stderrLines) Write(p []byte) (int, error) { return w.write(&w.part, LogStderr, p) }

// stdout is a writer for the program's stdout, split into lines apart
// from stderr.
func (w *stderrLines) stdout() io.Writer {
	return writerFunc(func(p []byte) (int, error) { return w.write(&w.outPart, LogStdout, p) })
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func (w *stderrLines) write(part *[]byte, stream string, p []byte) (int, error) {
	w.mu.Lock()
	*part = append(*part, p...)
	var auth bool
	var logged []string
	for {
		i := slices.Index(*part, '\n')
		if i < 0 {
			break
		}
		l := strings.TrimSpace(string((*part)[:i]))
		*part = (*part)[i+1:]
		w.login.Line(l)
		if l != "" && !strings.HasPrefix(l, "debug") {
			logged = append(logged, l)
		}
		switch {
		case w.via == "" && strings.HasPrefix(l, "Authenticated to "):
			auth = true
		case w.via == ViaSSM && strings.HasPrefix(l, "Waiting for connections"):
			auth = true // session-manager-plugin has the port open
		case w.via == ViaSSM && ssmChatter(l):
		case w.via == ViaKubectl && strings.HasPrefix(l, "Forwarding from "):
			auth = true // kubectl has the port open
		case w.via == ViaKubectl && kubectlChatter(l):
		case l == "" || strings.HasPrefix(l, "debug") || strings.HasPrefix(l, "Authenticated using"):
		default:
			w.tail = append(w.tail, l)
			if len(w.tail) > 4 {
				w.tail = w.tail[1:]
			}
		}
	}
	w.mu.Unlock()
	if w.onLine != nil {
		for _, l := range logged {
			w.onLine(stream, l)
		}
	}
	if auth {
		w.onAuth()
	}
	return len(p), nil
}

// loginRefused reports whether ssh's stderr shows the server refused the
// login (see LoginLines).
func (w *stderrLines) loginRefused() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.login.Refused()
}

// lines is the tail, with the unfinished lines last.
func (w *stderrLines) lines() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := slices.Clone(w.tail)
	for _, p := range [][]byte{w.outPart, w.part} {
		if l := strings.TrimSpace(string(p)); l != "" && !strings.HasPrefix(l, "debug") {
			out = append(out, l)
		}
	}
	return out
}

// flush logs the unfinished lines, once the program has ended.
func (w *stderrLines) flush() {
	w.mu.Lock()
	var logged [][2]string
	for _, p := range []struct {
		b      *[]byte
		stream string
	}{{&w.outPart, LogStdout}, {&w.part, LogStderr}} {
		if l := strings.TrimSpace(string(*p.b)); l != "" && !strings.HasPrefix(l, "debug") {
			logged = append(logged, [2]string{p.stream, l})
		}
	}
	w.mu.Unlock()
	if w.onLine != nil {
		for _, l := range logged {
			w.onLine(l[0], l[1])
		}
	}
}

// runOnce runs ssh until it ends, ctx ends or the runner is kicked. It
// returns how long it was connected and why it ended.
func (r *runner) runOnce(ctx context.Context, s *Forwards, log *slog.Logger) (connected time.Duration, kicked bool, err error) {
	// What the user's ssh config adds for this host.
	// ForkAfterAuthentication=no is left out only for an ssh whose -G does
	// not know the option (before OpenSSH 8.7, which would refuse it).
	fork := true
	warning := ""
	if r.f.Via != "" {
		// not ssh: no ssh config to read
	} else if cfg, cerr := s.Config(ctx, r.f); cerr == nil {
		_, fork = cfg["forkafterauthentication"]
		warning = configWarning(cfg)
	}
	if prev := r.status().Warning; warning != prev && warning != "" {
		log.Warn("ssh config adds forwards", "warning", warning)
	}
	r.set(func(st *ForwardStatus) { st.Warning = warning })

	// At most MaxStarting logins at once.
	select {
	case s.starting <- struct{}{}:
	case <-ctx.Done():
		return 0, false, ctx.Err()
	case <-r.kickc:
		return 0, true, r.kickErr()
	}
	var once sync.Once
	release := func() { once.Do(func() { <-s.starting }) }
	defer release()

	var mu sync.Mutex
	var connectedAt time.Time
	markConnected := func() {
		release()
		mu.Lock()
		defer mu.Unlock()
		if !connectedAt.IsZero() {
			return
		}
		connectedAt = time.Now()
		r.set(func(st *ForwardStatus) {
			st.State, st.Since, st.NextTry = StateConnected, connectedAt.UTC().Format(time.RFC3339), ""
		})
		log.Info("forward connected")
		s.note(r, HistoryEntry{Event: HistConnected, LocalPort: r.f.BindPort}, "Connected: listening on "+r.local())
		r.post(ctx, s, log, notify.ForwardBack, nil)
	}
	out := &stderrLines{onAuth: markConnected, via: r.f.Via, onLine: func(stream, l string) { s.logLine(r, stream, l) }}
	cmd := s.command(r.f, fork)
	cmd.Stderr = out
	if r.f.Via != "" {
		cmd.Stdout = out.stdout() // session-manager-plugin and kubectl report on stdout
	}
	// A ProxyCommand that outlives ssh keeps stderr open; do not wait on it.
	cmd.WaitDelay = 2 * time.Second
	// Askpass answers only the helpers of ssh processes registered here.
	var ask *AskpassRun
	if r.f.Via == "" {
		ask = s.Askpass.Prepare(r.f.Host, fmt.Sprintf("forward %d", r.f.ID))
	}
	if env := ask.Env(); env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return 0, false, fmt.Errorf("starting %s: %w", cmd.Path, err)
	}
	pid := cmd.Process.Pid
	ask.Started(pid)
	bg := context.WithoutCancel(ctx)
	if err := s.store.recordProc(bg, pid, r.f.ID, strings.Join(cmd.Args, " ")); err != nil {
		log.Warn("could not record the ssh process", "err", err)
	}
	defer s.store.forgetProc(bg, pid)
	log.Debug("ssh started", "pid", pid)

	waitc := make(chan error, 1)
	go func() {
		werr := cmd.Wait()
		// At once: the pid is free from here on. A last stderr line without
		// a newline is not counted (ssh ends its lines).
		ask.Done(out.loginRefused())
		tail := out.lines()
		out.flush()
		if errors.Is(werr, exec.ErrWaitDelay) {
			werr = nil
		}
		if werr != nil && len(tail) > 0 {
			werr = fmt.Errorf("%w: %s", werr, strings.Join(tail, "; "))
		} else if werr == nil {
			what := "ssh exited"
			switch r.f.Via {
			case ViaSSM:
				what = "aws ssm exited"
			case ViaKubectl:
				what = "kubectl port-forward exited"
			}
			werr = errors.New(what)
			if len(tail) > 0 {
				werr = fmt.Errorf("%s: %s", what, strings.Join(tail, "; "))
			}
		}
		waitc <- werr
	}()
	// stop ends ssh and its group: SIGTERM, then SIGKILL after 3 s if ssh
	// has not exited. A group is signalled only while a process is left in
	// it, so its id cannot have been reused.
	stop := func() error {
		signalGroup(pid, sigTerm)
		killCmd(cmd)
		select {
		case e := <-waitc:
			if groupAlive(pid) {
				signalGroup(pid, sigKill)
			}
			return e
		case <-time.After(3 * time.Second):
			signalGroup(pid, sigKill)
			return <-waitc
		}
	}
	grace := time.NewTimer(s.ConnectGrace)
	defer grace.Stop()
	// With askpass, ssh may sit on a question for the user, so only
	// "Authenticated to" means connected: the grace period only gives the
	// login slot back. While a question is held the forward shows
	// waiting-for-you, and its slot goes to the next login.
	var askTick <-chan time.Time
	if ask != nil {
		t := time.NewTicker(askPoll)
		defer t.Stop()
		askTick = t.C
	}
	waiting := false
	for {
		select {
		case err = <-waitc:
			if groupAlive(pid) { // ssh is gone; a ProxyCommand child may not be
				signalGroup(pid, sigTerm)
			}
		case <-grace.C:
			if ask == nil {
				markConnected()
			} else {
				release()
			}
			continue
		case <-askTick:
			mu.Lock()
			up := !connectedAt.IsZero()
			mu.Unlock()
			if w := ask.Waiting(); !up && w != waiting {
				waiting = w
				state := StateStarting
				if w {
					release()
					state = StateWaiting
					log.Info("forward waits for an answer to an ssh question (" + cli.Command("prompts") + ")")
				}
				r.set(func(st *ForwardStatus) {
					if st.State != StateConnected {
						st.State = state
					}
				})
			}
			continue
		case <-ctx.Done():
			stop()
			mu.Lock()
			if !connectedAt.IsZero() {
				connected = time.Since(connectedAt)
			}
			mu.Unlock()
			return connected, false, ctx.Err()
		case <-r.kickc:
			stop()
			kicked = true
			err = r.kickErr()
		}
		break
	}
	mu.Lock()
	if !connectedAt.IsZero() {
		connected = time.Since(connectedAt)
	}
	mu.Unlock()
	switch r.f.Via {
	case ViaSSM:
		err = ssmError(r.f, err)
	case ViaKubectl:
		err = kubectlError(err)
	}
	return connected, kicked, err
}
