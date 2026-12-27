package docker

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// A place is one Docker: "" is this computer's, else it is the one of a
// server, by the server's name in the ssh settings.

const (
	mostServers = 20
	// watchNetEvery is how often this computer's network is compared.
	watchNetEvery = 5 * time.Second
	// firstLook is how long an answer waits for the first list of a new server.
	firstLook = 5 * time.Second
)

// here is what a sentence calls the computer that Docker runs on.
func here(host string) string { return cmp.Or(host, "this computer") }

// onHost is " on <server>", and nothing for this computer.
func onHost(host string) string {
	if host == "" {
		return ""
	}
	return " on " + host
}

// atLink has a page of the dashboard show the place.
func atLink(link, host string) string {
	if host == "" || link == "" || strings.Contains(link, "?at=") || strings.Contains(link, "&at=") {
		return link
	}
	sep := "?"
	if strings.Contains(link, "?") {
		sep = "&"
	}
	return link + sep + "at=" + url.QueryEscape(host)
}

// Parts are what looks after one Docker. Each place has its own.
type Parts struct {
	// At is the place.
	At      string
	Service *Service
	Control *Control
	Alerts  *Alerts
	Rules   *Rules
	Cleanup *Cleanup
	// Colima is nil for a server.
	Colima *Colima
	// More are those of Places.With.
	More []daemon.Service
}

// services are the parts in the order they start: alerts and rules listen to
// the Service.
func (p *Parts) services() []daemon.Service {
	out := []daemon.Service{p.Alerts, p.Rules, p.Service, p.Control, p.Cleanup}
	if p.Colima != nil {
		// What is left of a job is known before alerts and rules begin.
		out = append(append([]daemon.Service{colimaFirst{p.Colima}}, out...), p.Colima)
	}
	return append(out, p.More...)
}

// Places is the daemon service for Docker: on this computer, and on the
// servers that the user added. Every route takes ?at=<server>.
type Places struct {
	// Known says whether a host is in the ssh settings. nil: all are.
	Known func(host string) bool
	// Unlocked is Control's.
	Unlocked func(*http.Request) bool
	History  history.Recorder
	Notify   notify.Poster
	// OnQuiet hears of quiet hours that the user changed for one place.
	OnQuiet func(QuietHours)
	// With makes more parts for a place. They start after the others, and
	// their routes are the same in each place.
	With func(*Parts) []daemon.Service
	// SSH is the ssh program ("": the one on the PATH), and SSHArgs go before
	// ferrybox's own arguments.
	SSH     string
	SSHArgs []string
	// Network is "" while this computer has none, and changes when it does.
	// nil: sshm.NetworkState.
	Network func() string
	Now     func() time.Time

	once    sync.Once
	local   *Parts
	host    daemon.Host
	log     *slog.Logger
	store   placeStore
	dir     string // of the servers' databases
	sockets string // of the near ends of the connections
	ctx     context.Context
	stop    context.CancelFunc
	wg      sync.WaitGroup
	tokens  confirm.Tokens

	started atomic.Bool // this computer's parts are

	mu      sync.Mutex
	stopped bool
	servers map[string]*placeSet
	broken  map[string]error // could not be started
	adding  map[string]bool
}

// placeSet is one server's Parts while they run.
type placeSet struct {
	*Parts
	server *server
	file   string // its database
	db     *db.DB
	routes map[string]http.Handler
	stops  []func(context.Context) error
	// hangUp ends the connection, and hungUp is closed once it did.
	hangUp context.CancelFunc
	hungUp chan struct{}
}

var (
	_ daemon.Service  = (*Places)(nil)
	_ daemon.Router   = (*Places)(nil)
	_ activity.Source = (*Places)(nil)
)

// Name implements daemon.Service.
func (p *Places) Name() string { return "docker" }

func (p *Places) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Places) network() string {
	if p.Network != nil {
		return p.Network()
	}
	return sshm.NetworkState()
}

func (p *Places) tool() sshTool { return sshTool{prog: p.SSH, args: p.SSHArgs} }

// Local are the parts for this computer.
func (p *Places) Local() *Parts {
	p.once.Do(func() { p.local = p.parts("", nil) })
	return p.local
}

func (p *Places) parts(at string, sv *server) *Parts {
	s := &Service{server: sv, Now: p.Now}
	c := &Control{Engine: s, Reconnect: s.Reconnect, Unlocked: p.Unlocked, Hide: HideText, Host: at, Now: p.Now}
	a := &Alerts{Engine: s, Control: c, Now: p.Now}
	r := &Rules{Engine: s, Control: c, Alerted: a.ToldAway, Now: p.Now}
	out := &Parts{At: at, Service: s, Control: c, Alerts: a, Rules: r, Cleanup: &Cleanup{Engine: s, Control: c, StartsAgain: r.StartsAgain}}
	if sv == nil {
		out.Colima = &Colima{Engine: s, Control: c, Now: p.Now}
	}
	if p.With != nil {
		out.More = p.With(out)
	}
	return out
}

// hear gives parts who to tell. It is not known before Start.
func (p *Places) hear(x *Parts) {
	x.Control.History, x.Alerts.Notify, x.Rules.Notify = p.History, p.Notify, p.Notify
	x.Alerts.OnQuiet = p.OnQuiet
	if x.Colima != nil {
		x.Colima.Notify = p.Notify
	}
	if x.At == "" {
		return
	}
	if p.History != nil {
		x.Control.History = hostHistory{x.At, p.History}
	}
	if p.Notify != nil {
		n := hostNotify{x.At, p.Notify}
		x.Alerts.Notify, x.Rules.Notify = n, n
	}
}

// names says whether a text says where it is about. A container can have the
// server's name, so the name alone is not enough.
func names(text, host string) bool {
	text += " "
	return strings.Contains(text, " on "+host+" ") || strings.Contains(text, " to "+host+" ")
}

// dropFiles removes a server's database.
func (p *Places) dropFiles(host string) error {
	var errs []error
	for _, end := range []string{"-wal", "-shm", ""} {
		if err := os.Remove(filepath.Join(p.dir, fileOf(host)+end)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// hostHistory has every line of the timeline name the server.
type hostHistory struct {
	host string
	to   history.Recorder
}

func (h hostHistory) Record(e history.Event) {
	if !names(e.Text, h.host) {
		e.Text += onHost(h.host)
	}
	e.Link = atLink(e.Link, h.host)
	h.to.Record(e)
}

// hostNotify has every notification name the server. Two places can have an
// alert with the same number, so the key names it too.
type hostNotify struct {
	host string
	to   notify.Poster
}

func (h hostNotify) Post(ctx context.Context, e notify.Event) error {
	if !names(e.Title, h.host) {
		e.Title += onHost(h.host)
	}
	e.Link = atLink(e.Link, h.host)
	if e.Key != "" {
		e.Key += "@" + h.host
	}
	return h.to.Post(ctx, e)
}

// placeHost is the daemon as one server's parts see it.
type placeHost struct {
	daemon.Host
	db  *db.DB
	log *slog.Logger
}

func (h placeHost) DB() *db.DB           { return h.db }
func (h placeHost) Logger() *slog.Logger { return h.log }

// Closing is the daemon's (see daemon.Daemon.Closing).
func (h placeHost) Closing() <-chan struct{} {
	if d, ok := h.Host.(interface{ Closing() <-chan struct{} }); ok {
		return d.Closing()
	}
	return make(chan struct{})
}

// Start implements daemon.Service.
func (p *Places) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if h.DB() == nil {
		return nil, errors.New("docker: no database")
	}
	p.host, p.log, p.store = h, h.Logger().With("service", p.Name()), placeStore{h.DB().DB}
	p.dir = filepath.Join(h.Workspace().Dir, "docker")
	p.ctx, p.stop = context.WithCancel(context.WithoutCancel(ctx))
	p.mu.Lock()
	p.servers, p.broken, p.adding = map[string]*placeSet{}, map[string]error{}, map[string]bool{}
	p.mu.Unlock()

	local := p.Local()
	p.hear(local)
	stops, err := startAll(ctx, local, h)
	if err != nil {
		p.stop()
		return nil, err
	}
	p.started.Store(true)
	saved, err := p.store.list(ctx)
	if err != nil {
		p.stop()
		_ = stopAll(ctx, stops)
		return nil, err
	}
	p.stopLeftOvers(ctx)
	p.dropStrays(saved)
	for _, r := range saved {
		if err := p.open(ctx, r, nil); err != nil {
			// The others are not to suffer for it.
			p.log.Error("docker: a server cannot be looked after", "server", r.host, "err", err)
			p.mu.Lock()
			p.broken[r.host] = err
			p.mu.Unlock()
		}
	}
	p.wg.Go(p.watchNetwork)
	return func(ctx context.Context) error {
		p.mu.Lock()
		p.stopped = true
		p.mu.Unlock()
		p.stop()
		p.wg.Wait() // one that is being added or removed
		p.mu.Lock()
		sets := slices.Collect(maps.Values(p.servers))
		p.mu.Unlock()
		var wg sync.WaitGroup
		errs := make([]error, len(sets)+1)
		for i, s := range sets {
			wg.Go(func() { errs[i] = s.close(ctx) })
		}
		errs[len(sets)] = stopAll(ctx, stops)
		wg.Wait()
		if p.sockets != "" {
			_ = os.Remove(p.sockets) // when it is empty
		}
		return errors.Join(errs...)
	}, nil
}

func startAll(ctx context.Context, x *Parts, h daemon.Host) (stops []func(context.Context) error, err error) {
	for _, s := range x.services() {
		stop, err := s.Start(ctx, h)
		if err != nil {
			_ = stopAll(ctx, stops)
			return nil, err
		}
		if stop != nil {
			stops = append(stops, stop)
		}
	}
	return stops, nil
}

func stopAll(ctx context.Context, stops []func(context.Context) error) error {
	var errs []error
	for _, stop := range slices.Backward(stops) {
		errs = append(errs, stop(ctx))
	}
	return errors.Join(errs...)
}

// stopLeftOvers ends the ssh of a ferrybox that was killed.
func (p *Places) stopLeftOvers(ctx context.Context) {
	procs, err := p.store.procs(ctx)
	if err != nil {
		p.log.Warn("docker: the connections of the last run are not known", "err", err)
		return
	}
	for _, pid := range sshm.StopLeftOvers(ctx, procs) {
		p.log.Warn("docker: stopped an ssh that the last ferrybox left running", "pid", pid)
	}
	for _, r := range procs {
		_ = p.store.ended(ctx, r.PID)
	}
}

// placeFile is the name of a server's database.
var placeFile = regexp.MustCompile(`^[0-9a-f]{12}\.db(?:-wal|-shm)?$`)

func fileOf(host string) string {
	sum := sha256.Sum256([]byte(host))
	return hex.EncodeToString(sum[:6]) + ".db"
}

// dropStrays removes the databases of servers that were taken away while
// their file could not be.
func (p *Places) dropStrays(saved []placeRow) {
	entries, _ := os.ReadDir(p.dir)
	for _, e := range entries {
		if !placeFile.MatchString(e.Name()) || slices.ContainsFunc(saved, func(r placeRow) bool { return strings.HasPrefix(e.Name(), r.file) }) {
			continue
		}
		_ = os.Remove(filepath.Join(p.dir, e.Name()))
	}
}

// socketFor is where the connection to host has its near end: a short path,
// as a socket's can have about 100 bytes, in a folder that is ours alone.
func (p *Places) socketFor(host string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name := strings.TrimSuffix(fileOf(host), ".db") + ".sock"
	if p.sockets == "" {
		dir := filepath.Join(p.dir, "s")
		// ssh reads some characters in the path as its own.
		if len(dir)+1+len(name) > 96 || !plainPath.MatchString(dir) {
			var err error
			if dir, err = os.MkdirTemp("", "fbx-"); err != nil {
				return "", err
			}
			if len(dir)+1+len(name) > 96 || !plainPath.MatchString(dir) {
				_ = os.Remove(dir)
				return "", errors.New("the path of ferrybox's folder is too long for a socket")
			}
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", err
		}
		p.sockets = dir
	}
	return filepath.Join(p.sockets, name), nil
}

// connect makes the connection to a server and keeps it until hangUp.
func (p *Places) connect(host, remote string) (sv *server, hangUp context.CancelFunc, hungUp chan struct{}, err error) {
	local, err := p.socketFor(host)
	if err != nil {
		return nil, nil, nil, err
	}
	t := newTunnel(host, local, remote, p.tool(), p.log)
	bg := context.WithoutCancel(p.ctx)
	t.started = func(pid int, command string) {
		if err := p.store.started(bg, pid, host, command); err != nil {
			p.log.Warn("docker: an ssh process is not noted", "err", err)
		}
	}
	t.ended = func(pid int) { _ = p.store.ended(bg, pid) }
	// Not the daemon's end but hangUp ends it: a container that is being made
	// gets the time to be made.
	ctx, cancel := context.WithCancel(bg)
	hungUp = make(chan struct{})
	go func() { defer close(hungUp); t.run(ctx) }()
	return &server{host: host, ssh: p.tool(), tunnel: t, network: p.network}, cancel, hungUp, nil
}

// placeMigrations are those of a server's database: the same as in the main
// one.
var placeMigrations = []func(*db.Registry){RegisterMigrations, RegisterAlertMigrations, RegisterRulesMigrations}

// open starts the parts of a server that is saved. made is its connection,
// when there is one already.
func (p *Places) open(ctx context.Context, r placeRow, made *placeSet) error {
	reg := db.NewRegistry()
	for _, register := range placeMigrations {
		register(reg)
	}
	path := filepath.Join(p.dir, r.file)
	d, err := db.OpenFile(ctx, path, reg)
	if err != nil {
		return fmt.Errorf("its history cannot be opened: %w", err)
	}
	// It is one of several, and little is asked at the same time.
	d.SetMaxOpenConns(4)
	d.SetMaxIdleConns(1)
	set := made
	if set == nil {
		sv, hangUp, hungUp, err := p.connect(r.host, r.socket)
		if err != nil {
			d.Close()
			return err
		}
		set = &placeSet{server: sv, hangUp: hangUp, hungUp: hungUp}
	}
	set.file, set.db = path, d
	set.Parts = p.parts(r.host, set.server)
	p.hear(set.Parts)
	set.stops, err = startAll(ctx, set.Parts, placeHost{Host: p.host, db: d, log: p.host.Logger().With("server", r.host)})
	if err != nil {
		set.hangUp()
		<-set.hungUp
		d.Close()
		return err
	}
	s := set.Service
	set.server.tunnel.setMoved(func() { wake(s.looks) })
	wake(s.looks)
	set.routes = map[string]http.Handler{}
	for _, route := range routesOf(set.Parts) {
		set.routes[route.Pattern] = route.Handler
	}
	p.mu.Lock()
	p.servers[r.host] = set
	delete(p.broken, r.host)
	p.mu.Unlock()
	return nil
}

func routesOf(x *Parts) []api.Route {
	var out []api.Route
	for _, s := range x.services() {
		if r, ok := s.(daemon.Router); ok {
			out = append(out, r.Routes()...)
		}
	}
	return out
}

// close stops everything of a server here. Nothing there notices.
func (s *placeSet) close(ctx context.Context) error {
	err := stopAll(ctx, s.stops)
	s.hangUp()
	<-s.hungUp
	return errors.Join(err, s.db.Close())
}

// watchNetwork has every connection made anew when this computer's network
// changed, or it slept: ssh itself would notice much later.
func (p *Places) watchNetwork() {
	last, at := p.network(), p.now().Round(0)
	tick := time.NewTicker(watchNetEvery)
	defer tick.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-tick.C:
		}
		net, now := p.network(), p.now().Round(0) // by the wall clock: the other one can stand still in sleep
		slept := now.Sub(at) > 6*watchNetEvery
		at = now
		if net == last && !slept {
			continue
		}
		last = net
		if net == "" {
			continue // it can only fail
		}
		p.mu.Lock()
		for _, s := range p.servers {
			s.server.tunnel.kick()
		}
		n := len(p.servers)
		p.mu.Unlock()
		if n > 0 {
			p.log.Info("docker: the network changed: connecting to the servers anew", "slept", slept)
		}
	}
}

// At are the parts of a place, nil when there is no such place.
func (p *Places) At(at string) *Parts {
	if at == "" {
		return p.Local()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.servers[at]; s != nil {
		return s.Parts
	}
	return nil
}

// Servers are the names of the servers, in order.
func (p *Places) Servers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.servers)+len(p.broken))
	for host := range p.servers {
		out = append(out, host)
	}
	for host := range p.broken {
		out = append(out, host)
	}
	slices.Sort(out)
	return out
}

func (p *Places) all() []*Parts {
	out := []*Parts{p.Local()}
	for _, host := range p.Servers() {
		if x := p.At(host); x != nil {
			out = append(out, x)
		}
	}
	return out
}

// Busy says what a restart of ferrybox would cut off (selfupdate.Busy).
func (p *Places) Busy() []string {
	var out []string
	for _, x := range p.all() {
		for _, s := range x.services() {
			if b, ok := s.(interface{ Busy() []string }); ok {
				for _, what := range b.Busy() {
					out = append(out, what+onHost(x.At))
				}
			}
		}
	}
	return out
}

// Activity implements activity.Source: what goes on in all places. The IDs of
// a server's end with its name.
func (p *Places) Activity() []activity.Item {
	out := []activity.Item{}
	for _, x := range p.all() {
		out = append(out, x.activity()...)
	}
	return out
}

func (x *Parts) activity() []activity.Item {
	var out []activity.Item
	for _, s := range x.services() {
		src, ok := s.(activity.Source)
		if !ok {
			continue
		}
		for _, it := range src.Activity() {
			if x.At != "" {
				it.ID += "@" + x.At
				it.Title += onHost(x.At)
				it.Link = atLink(it.Link, x.At)
			}
			out = append(out, it)
		}
	}
	return out
}

// Act implements activity.Source.
func (p *Places) Act(ctx context.Context, id, action string) error {
	own, at, _ := strings.Cut(id, "@")
	x := p.At(at)
	if x == nil {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	for _, s := range x.services() {
		if src, ok := s.(activity.Source); ok {
			if err := src.Act(ctx, own, action); !errors.Is(err, activity.ErrUnknown) {
				return err
			}
		}
	}
	return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
}

// localName is what this computer is called in a list of places.
func localName() string {
	if runtime.GOOS == "darwin" {
		return "This Mac"
	}
	return "This computer"
}
