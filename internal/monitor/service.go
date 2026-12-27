package monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

const (
	mostHosts = 50
	// mostAtOnce is how many servers are visited at the same time.
	mostAtOnce = 4
	// watchedFor is how long after a page asked for a server it is visited
	// every 15 seconds.
	watchedFor = time.Minute

	visitEvery = 10 * time.Minute
	watchEvery = 15 * time.Second
	tickEvery  = 5 * time.Second
	// deadAfter is how old the last word of a probe that runs can be.
	deadAfter = 2*time.Minute + 30*time.Second
)

// Change is the kind of notify.Change that is sent when something about a
// server changed.
const Change = "monitor"

// Service is the daemon service behind server monitoring.
type Service struct {
	// Version is this ferrybox's, which its probe has too.
	Version string
	// Scripts and Binary are the probe's: what root runs, and the program for
	// an architecture (packed with gzip or not) with its SHA-256. Seal closes
	// a Config for the key of one probe.
	Scripts Scripts
	Binary  func(arch string) (data []byte, sha256 string, ok bool)
	Seal    func(key string, c probe.Config) ([]byte, error)
	// SSHHosts are the hosts of the ssh settings, each with user@name:port,
	// by which one that was renamed is known again. false: not read yet. nil:
	// every name is one.
	SSHHosts func() (map[string]string, bool)
	Askpass  Asker
	History  history.Recorder
	Changes  notify.Changer
	// SSH is the ssh program ("": the one on the PATH), and SSHArgs go before
	// ferrybox's own arguments.
	SSH     string
	SSHArgs []string
	// Network is "" while this computer has none, and changes when it does.
	// nil: sshm.NetworkState.
	Network func() string
	Now     func() time.Time

	onReport []func(host string, r Report)
	onRename []func(from, to string)
	config   func(host string) (*probe.Config, error)

	log    *slog.Logger
	list   hostList
	seat   string // this ferrybox's name at the probes
	dir    string
	ctx    context.Context
	stop   context.CancelFunc
	wg     sync.WaitGroup
	wake   chan struct{}
	room   chan struct{} // mostAtOnce of them
	tokens confirm.Tokens
	still  bool // tests: nothing goes on by itself

	mu      sync.Mutex
	stopped bool
	loaded  bool // the servers were read
	boxes   map[string]*box
	jobs    map[string]*job          // the last one of each host
	gates   map[string]chan struct{} // one ssh at a time for each host
	lastNet string
	ticked  time.Time
}

var (
	_ daemon.Service  = (*Service)(nil)
	_ daemon.Router   = (*Service)(nil)
	_ activity.Source = (*Service)(nil)
)

// OnReport has do called after every visit that got an answer, before the
// Config is asked for. Call it before Start. do must not wait for long: the
// next visit to that host waits for it.
func (s *Service) OnReport(do func(host string, r Report)) { s.onReport = append(s.onReport, do) }

// OnRename has do called when a monitored host has another name in the ssh
// settings: everything here goes on under the new one. Call it before Start.
func (s *Service) OnRename(do func(from, to string)) { s.onRename = append(s.onRename, do) }

// SetConfig sets who makes a server's Config. It is asked at every visit, and
// what it gives is sent, sealed, when its ID is not the one the probe works
// by. nil: nothing to send. Call it before Start.
func (s *Service) SetConfig(make func(host string) (*probe.Config, error)) { s.config = make }

// Name implements daemon.Service.
func (s *Service) Name() string { return "monitor" }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) network() string {
	if s.Network != nil {
		return s.Network()
	}
	return sshm.NetworkState()
}

func (s *Service) ssh() sshTool { return sshTool{prog: s.SSH, args: s.SSHArgs} }

func (s *Service) binary(arch string) ([]byte, string, bool) {
	if s.Binary == nil || s.Scripts == nil {
		return nil, "", false
	}
	return s.Binary(arch)
}

// trouble is why a server's figures are not the newest.
type trouble struct {
	state             State
	code, reason, fix string
}

// box is one server while ferrybox runs.
type box struct {
	mu   sync.Mutex
	row  row
	path string
	db   interface{ Close() error }
	st   store

	known    known
	names    map[string]name
	kills    map[string]int
	paces    map[string]int64
	pacesAt  time.Time
	prunedAt time.Time
	namesAt  time.Time // when Docker was asked
	noNames  bool      // it did not answer this user

	trouble *trouble
	gone    bool // not in the ssh settings
	fails   int
	next    time.Time
	asked   time.Time // when a page last showed it
	flight  *flight
	again   bool // visit once more when this one is over

	told   map[string]time.Time // alerts, with when they changed
	sentID string               // of the Config that was left there last
	sentAt time.Time
}

// flight is a visit that goes on. Whoever wants one meanwhile waits for it.
type flight struct {
	done   chan struct{}
	err    error
	cancel context.CancelCauseFunc
}

func (b *box) host() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.row.host
}

func (b *box) off() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.row.off != nil
}

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if h.DB() == nil {
		return nil, errors.New("monitor: no database")
	}
	s.log, s.list = h.Logger().With("service", s.Name()), hostList{h.DB().DB}
	s.dir = filepath.Join(h.Workspace().Dir, "monitor")
	s.ctx, s.stop = context.WithCancel(context.WithoutCancel(ctx))
	s.wake, s.room = make(chan struct{}, 1), make(chan struct{}, mostAtOnce)
	rows, err := s.list.all(ctx)
	if err == nil {
		s.seat, err = s.list.seat(ctx)
	}
	if err != nil {
		s.stop()
		return nil, fmt.Errorf("monitor: %w", err)
	}
	s.mu.Lock()
	s.stopped = false
	s.boxes, s.jobs, s.gates = map[string]*box{}, map[string]*job{}, map[string]chan struct{}{}
	s.lastNet, s.ticked = s.network(), s.now().Round(0)
	s.mu.Unlock()
	s.dropStrays(rows)
	for _, r := range rows {
		b, err := s.open(ctx, r)
		if err != nil {
			// The others are not to suffer for it.
			s.log.Error("monitor: a server's history cannot be used", "host", r.host, "err", err)
			continue
		}
		s.boxes[r.host] = b
	}
	s.mu.Lock()
	s.loaded = true
	s.mu.Unlock()
	if !s.still {
		s.wg.Go(s.loop)
	}
	return func(ctx context.Context) error {
		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()
		s.stop()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		var errs []error
		for _, b := range s.all() {
			errs = append(errs, b.db.Close())
		}
		return errors.Join(errs...)
	}, nil
}

// open opens a server's history. One that is damaged is put aside: the probe
// still has the last days.
func (s *Service) open(ctx context.Context, r row) (*box, error) {
	path := filepath.Join(s.dir, r.file)
	d, err := openHostDB(ctx, path)
	if err != nil {
		aside := path + ".broken"
		_ = os.Remove(aside)
		if os.Rename(path, aside) != nil {
			return nil, err
		}
		_ = os.Remove(path + "-wal")
		_ = os.Remove(path + "-shm")
		s.log.Error("monitor: a server's history was damaged, and a new one is begun", "host", r.host, "old", aside, "err", err)
		if d, err = openHostDB(ctx, path); err != nil {
			return nil, err
		}
	}
	b := &box{row: r, path: path, db: d, st: store{d.DB}}
	if b.known, err = b.st.known(ctx); err != nil {
		s.log.Warn("monitor: what was known of a server cannot be read", "host", r.host, "err", err)
		b.known = known{}
	}
	if b.names, err = b.st.names(ctx); err != nil {
		d.Close()
		return nil, err
	}
	s.refresh(ctx, b, s.now())
	return b, nil
}

// refresh works out what is shown of a server beside its last figures.
func (s *Service) refresh(ctx context.Context, b *box, now time.Time) {
	kills, err := b.st.kills(ctx, now.Add(-24*time.Hour).Unix())
	b.mu.Lock()
	sizes, old := map[string]int64{}, now.Sub(b.pacesAt).Abs() >= time.Hour || len(b.paces) == 0
	if b.known.Head != nil {
		for _, d := range b.known.Head.Disks {
			sizes[d.Mount] = d.Size
		}
	}
	b.mu.Unlock()
	var paces map[string]int64
	if err == nil && old {
		paces, err = b.st.paces(ctx, sizes, now.Unix())
	}
	if err != nil {
		s.log.Warn("monitor: a server's history cannot be read", "host", b.host(), "err", err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.kills = kills
	if old {
		b.paces, b.pacesAt = paces, now
	}
}

func newFile() string {
	n := make([]byte, 6)
	rand.Read(n)
	return hex.EncodeToString(n) + ".db"
}

var hostFile = regexp.MustCompile(`^[0-9a-f]{12}\.db(?:-wal|-shm)?$`)

// dropFile removes a server's database.
func dropFile(path string) error {
	var errs []error
	for _, end := range []string{"-wal", "-shm", "", ".broken"} {
		if err := os.Remove(path + end); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// dropStrays removes the databases that no server in the list has.
func (s *Service) dropStrays(rows []row) {
	entries, _ := os.ReadDir(s.dir)
	for _, e := range entries {
		if hostFile.MatchString(e.Name()) && !slices.ContainsFunc(rows, func(r row) bool { return strings.HasPrefix(e.Name(), r.file) }) {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
}

func (s *Service) box(host string) *box {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boxes[host]
}

// all are the servers by name.
func (s *Service) all() []*box {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*box, 0, len(s.boxes))
	for _, host := range slices.Sorted(maps.Keys(s.boxes)) {
		out = append(out, s.boxes[host])
	}
	return out
}

func (s *Service) changed() {
	if s.Changes != nil {
		s.Changes.Changed(notify.Change{Kind: Change})
	}
}

func (s *Service) record(e history.Event) {
	if s.History != nil {
		s.History.Record(e)
	}
}

// Monitors says whether a host is monitored now.
func (s *Service) Monitors(host string) bool {
	b := s.box(host)
	return b != nil && !b.off()
}

func pageOf(host string) string { return "/ssh/hosts/" + url.PathEscape(host) + "?tab=usage" }

// Known says whether Hosts has all of them: not before Start is done.
func (s *Service) Known() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loaded
}

// Hosts are the monitored servers, and those whose history is kept, by name.
func (s *Service) Hosts() []Host {
	out := []Host{}
	for _, b := range s.all() {
		out = append(out, s.view(b))
	}
	return out
}

// view is a server as it is shown.
func (s *Service) view(b *box) Host {
	now := s.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	out := Host{Host: b.row.host, Since: b.row.since, Off: b.row.off, Containers: []Container{}}
	s.mu.Lock()
	if j := s.jobs[b.row.host]; j != nil && j.State == StepRunning {
		out.Job = true
	}
	s.mu.Unlock()
	if b.known.Heard != 0 {
		out.Heard = whenPtr(b.known.Heard)
	}
	if h := b.known.Head; h != nil {
		out.OS, out.Cores, out.Version, out.Encrypted, out.Health = h.OS, h.Cores, h.Version, h.Encrypted, h.Health
		own := h.Own
		out.Own = &own
		if s.outdated(h, b.known.Sum) && b.row.off == nil {
			out.Outdated, out.Latest = true, s.Version
		}
		if b.row.off == nil {
			out.Others = othersOf(h.Others, b.known.Offset)
		}
		if l := b.known.Last; l != nil && l.Sample != nil {
			out.Now = b.figures(h, l)
			out.Containers = b.containers(l.Sample)
		}
	}
	switch {
	case b.row.off != nil:
		out.State = StateOff
		return out
	case b.gone:
		out.State, out.Code = StateQuiet, CodeUnknown
		out.Reason = b.row.host + " is not in your ssh settings any more, so ferrybox cannot reach it. Its probe may still run there."
		out.Fix = "Add the host again, or forget it here: `ferrybox hosts monitor " + b.row.host + " off -forget`."
		return out
	case b.trouble != nil:
		t := b.trouble
		out.State, out.Code, out.Reason, out.Fix = t.state, t.code, t.reason, t.fix
	case out.Now == nil:
		out.State = StateStarting
	default:
		out.State = StateOK
	}
	if next := b.next; next.After(now) {
		next = next.UTC()
		out.Next = &next
	}
	return out
}

// othersOf are the other ferryboxes at a probe, with the times by this
// computer's clock.
func othersOf(list []probe.Other, off float64) []Other {
	var out []Other
	for _, o := range list {
		x := Other{User: o.User, Old: o.Old}
		if o.Seen != nil && !o.Seen.IsZero() {
			seen := o.Seen.Add(-time.Duration(off * float64(time.Second))).UTC().Truncate(time.Second)
			x.Seen = &seen
		}
		out = append(out, x)
	}
	return out
}

func (b *box) figures(h *probe.Head, l *lastSample) *Now {
	x := l.Sample
	out := &Now{At: when(l.At), CPU: x.CPU, Load: x.Load, Memory: x.Memory, MemoryTotal: h.Memory, Swap: x.Swap, SwapTotal: h.Swap,
		Read: x.Read, Write: x.Write, NetIn: x.NetIn, NetOut: x.NetOut, Disks: []Disk{}}
	for i, d := range h.Disks {
		v := Disk{Mount: d.Mount, Size: d.Size, Used: d.Used}
		if len(x.Disks) == len(h.Disks) && x.Disks[i] > 0 {
			v.Used = x.Disks[i]
		}
		if p, ok := b.paces[d.Mount]; ok {
			v.PerDay = &p
			if days, ok := fullIn(v.Size, v.Used, p); ok {
				v.FullInDays = &days
			}
		}
		out.Disks = append(out.Disks, v)
	}
	return out
}

// containers are those that run, and those that Docker says are there but do
// not, if they were ended for lack of memory lately.
func (b *box) containers(x *probe.Sample) []Container {
	by := map[string]*Container{}
	for id, u := range x.Containers {
		n := id
		if k, ok := b.names[id]; ok {
			n = k.name
		}
		c := by[n]
		if c == nil {
			c = &Container{Name: n, Running: true, Kills: b.kills[n]}
			by[n] = c
		}
		c.CPU += u.CPU
		c.Memory += u.Memory
		c.Limit = max(c.Limit, u.Limit)
	}
	for _, k := range b.names {
		if by[k.name] == nil && b.kills[k.name] > 0 {
			by[k.name] = &Container{Name: k.name, Kills: b.kills[k.name]}
		}
	}
	out := make([]Container, 0, len(by))
	for _, n := range slices.Sorted(maps.Keys(by)) {
		out = append(out, *by[n])
	}
	return out
}

// refusal is an error with its answer.
type refusal struct {
	status int
	Refusal
}

func (e *refusal) Error() string { return e.Refusal.Error }

func refuse(status int, code, format string, a ...any) *refusal {
	return &refusal{status, Refusal{Error: fmt.Sprintf(format, a...), Code: code}}
}
