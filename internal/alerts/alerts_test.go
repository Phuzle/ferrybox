package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

type testHost struct {
	d   *db.DB
	log *slog.Logger
}

func (h testHost) Workspace() daemon.Workspace              { return daemon.Workspace{Dir: "/nowhere"} }
func (h testHost) DB() *db.DB                               { return h.d }
func (h testHost) Logger() *slog.Logger                     { return h.log }
func (testHost) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// screen is the desktop.
type screen struct {
	mu   sync.Mutex
	seen []string
}

func (a *screen) Alert(_ context.Context, title, body string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen = append(a.seen, title)
	return nil
}

func (a *screen) take(t *testing.T) []string {
	t.Helper()
	time.Sleep(20 * time.Millisecond) // they are shown in the background
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.seen
	a.seen = nil
	return out
}

type sent struct {
	channel, title, body string
	urgent               bool
	key                  string
}

type fakeDocker struct {
	mu     sync.Mutex
	places map[string]*docker.PlaceAlerts
	quiet  map[string]docker.QuietHours
	did    []string
}

func (d *fakeDocker) AllAlerts(_ context.Context, before time.Time, ended int) []docker.PlaceAlerts {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []docker.PlaceAlerts
	for _, at := range sorted(d.places) {
		p := *d.places[at]
		p.At = at
		p.EndedTotal = len(p.Ended)
		p.Ended = slices.DeleteFunc(slices.Clone(p.Ended), func(a docker.Alert) bool { return !before.IsZero() && !a.Ended.Before(before) })
		p.Ended = p.Ended[:min(ended, len(p.Ended))]
		out = append(out, p)
	}
	return out
}

func (d *fakeDocker) OneAlert(_ context.Context, at, id string) (docker.AlertDetail, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.places[at]; p != nil {
		for _, a := range append(slices.Clone(p.Open), p.Ended...) {
			if fmt.Sprint(a.ID) == id {
				return docker.AlertDetail{Alert: a, Todo: []docker.AlertTodo{{Text: "Give it more"}}}, nil
			}
		}
	}
	return docker.AlertDetail{}, errors.New("none")
}

func (d *fakeDocker) SnoozeAlert(_ context.Context, at, id, length string) (docker.Alert, error) {
	d.did = append(d.did, "snooze "+at+" "+id+" "+length)
	return docker.Alert{}, nil
}
func (d *fakeDocker) WakeAlert(_ context.Context, at, id string) (docker.Alert, error) {
	d.did = append(d.did, "wake "+at+" "+id)
	return docker.Alert{}, nil
}
func (d *fakeDocker) QuietAt() map[string]docker.QuietHours {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]docker.QuietHours{}
	for k, v := range d.quiet {
		out[k] = v
	}
	return out
}
func (d *fakeDocker) SetQuiet(_ context.Context, at string, q docker.QuietHours) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	q.Urgent = d.quiet[at].Urgent
	d.quiet[at] = q
	return nil
}

// env is the service with all around it, and a clock that only moves when it
// is told to.
type env struct {
	*Service
	t       *testing.T
	ctx     context.Context
	d       *db.DB
	n       *notify.Service
	screen  *screen
	dock    *fakeDocker
	secrets *store.Memory
	log     *bytes.Buffer

	mu      sync.Mutex
	clock   time.Time
	servers []Server
	visits  []string
	checks  int
	sent    []sent
	fail    map[string]error // by channel
	jobs    map[string]bool
}

func (e *env) time() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.clock }

func (e *env) pass(d time.Duration) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clock = e.clock.Add(d)
	return e.clock
}

type syncBuffer struct {
	mu sync.Mutex
	*bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func openDB(t *testing.T) *db.DB {
	t.Helper()
	r := db.NewRegistry()
	notify.RegisterMigrations(r)
	docker.RegisterAlertMigrations(r)
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "meta.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// noon is a time without quiet hours.
var noon = time.Date(2026, 6, 10, 12, 0, 0, 0, time.Local)

func newEnv(t *testing.T, d *db.DB) *env {
	t.Helper()
	if d == nil {
		d = openDB(t)
	}
	e := &env{Service: &Service{}, t: t, ctx: context.Background(), d: d, screen: &screen{}, secrets: store.NewMemory(), log: &bytes.Buffer{}, clock: noon, fail: map[string]error{}, jobs: map[string]bool{},
		dock: &fakeDocker{places: map[string]*docker.PlaceAlerts{}, quiet: map[string]docker.QuietHours{"": {From: "22:00", To: "08:00", Urgent: true}}}}
	log := slog.New(slog.NewTextHandler(&syncBuffer{Buffer: e.log}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.n = &notify.Service{Alerter: e.screen, Now: e.time, AlertsPerMinute: 100}
	stop, err := e.n.Start(e.ctx, testHost{d, log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(context.Background()) })
	e.start(log)
	return e
}

// start is Start without the loops: the tests turn them by hand.
func (e *env) start(log *slog.Logger) {
	e.t.Helper()
	s := e.Service
	s.Notify, s.Docker, s.Now = e.n, e.dock, e.time
	s.OpenSecrets = func(string) (store.Store, error) { return e.secrets, nil }
	s.Servers = func() ([]Server, bool) { e.mu.Lock(); defer e.mu.Unlock(); return slices.Clone(e.servers), true }
	s.Visit = func(h string) { e.mu.Lock(); defer e.mu.Unlock(); e.visits = append(e.visits, h) }
	s.CheckHosts = func() { e.mu.Lock(); defer e.mu.Unlock(); e.checks++ }
	s.HasJob = func(_ context.Context, app, job string) (bool, error) { return !e.jobs["gone "+app+"/"+job], nil }
	if s.Send == nil {
		s.Send = func(_ context.Context, c send.Channel, m send.Message) error {
			e.mu.Lock()
			defer e.mu.Unlock()
			if err := e.fail[c.ID]; err != nil {
				return err
			}
			title := m.Title
			if m.Host != "" {
				title = m.Host + ": " + title
			}
			e.sent = append(e.sent, sent{c.ID, title, m.Body, m.Urgent, m.Key})
			return nil
		}
	}
	e.n.Hook = s.Hook
	ctx, cancel := context.WithCancel(e.ctx)
	e.t.Cleanup(func() { cancel(); s.wg.Wait() })
	if err := s.init(ctx, e.d.DB, "/nowhere", log); err != nil {
		e.t.Fatal(err)
	}
}

// restart is ferrybox stopped and started again.
func (e *env) restart() {
	old := e.Service
	old.started.Store(false)
	e.Service = &Service{Send: old.Send, Relay: old.Relay}
	e.start(old.log)
}

// turn lets time go by, and has all loops run once.
func (e *env) turn(d time.Duration) {
	e.t.Helper()
	now := e.pass(d)
	for _, do := range []func(context.Context, time.Time) error{e.look, e.upkeep, e.deliver} {
		if err := do(e.ctx, now); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) took() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []string{}
	for _, s := range e.sent {
		kind, _, _ := strings.Cut(s.channel, "-")
		out = append(out, kind+" "+s.title)
	}
	e.sent = nil
	return out
}

func (e *env) wants(what string, want ...string) {
	e.t.Helper()
	got := e.took()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.t.Fatalf("%s: sent\n%q\nwant\n%q", what, got, want)
	}
}

// add makes a channel.
func (e *env) add(kind string) string {
	e.t.Helper()
	in := ChannelInput{Kind: kind}
	switch kind {
	case send.Slack:
		in.URL = "https://hooks.slack.com/services/T/B/slack-secret"
	case send.Ntfy:
		in.URL, in.Secret = "https://ntfy.sh/ntfy-secret-topic", "ntfy-secret-token"
	case send.Webhook:
		in.URL, in.Secret = "https://example.com/hook", "webhook-secret-of-length"
	case send.Email:
		in.Secret, in.Mail = "mail-secret", &send.Mail{Server: "smtp.example.com:465", User: "u", From: "a@example.com", To: "b@example.com"}
	}
	c, err := e.addChannel(e.ctx, "", in)
	if err != nil {
		e.t.Fatal(err)
	}
	return c.ID
}

// use has rules of these kinds tell in a channel too.
func (e *env) use(id string, kinds ...string) {
	e.t.Helper()
	e.Service.mu.Lock()
	rules := slices.Clone(e.rules)
	e.Service.mu.Unlock()
	for _, r := range rules {
		if slices.Contains(kinds, r.Kind) && !slices.Contains(r.Channels, id) {
			r.Channels = append(slices.Clone(r.Channels), id)
			if _, err := e.saveRule(e.ctx, r); err != nil {
				e.t.Fatal(err)
			}
		}
	}
}

func (e *env) check(states ...string) {
	var list []history.HostCheck
	for i := 0; i < len(states); i += 2 {
		c := history.HostCheck{Host: states[i], State: states[i+1]}
		if c.State == "silent" {
			c.State, c.Silent = history.HostDown, true
		}
		list = append(list, c)
	}
	e.HostChecks(e.time(), list)
}

func (e *env) open() []Alert {
	e.t.Helper()
	l, err := e.list(e.ctx, time.Time{})
	if err != nil {
		e.t.Fatal(err)
	}
	return l.Open
}

func TestHostDown(t *testing.T) {
	e := newEnv(t, nil)
	slack := e.add(send.Slack)
	e.check("web", "up", "db", "up")
	e.turn(0)
	e.pass(5 * time.Minute)
	e.check("web", "down", "db", "up")
	e.turn(time.Second)
	e.turn(4 * time.Minute)
	e.wants("before its time is up")
	// Only one check says so far: another is asked for, and once.
	e.turn(time.Minute)
	e.turn(10 * time.Second)
	if e.checks != 1 {
		t.Errorf("%d checks were asked for", e.checks)
	}
	e.wants("before another check")
	e.check("web", "down", "db", "up")
	e.turn(time.Second)
	e.turn(time.Minute)
	e.wants("down", "slack web: Does not answer")
	open := e.open()
	if len(open) != 1 || open[0].Where != "web" || !open[0].Urgent || len(open[0].Told) != 2 || !strings.HasPrefix(open[0].ID, "host:web:") {
		t.Fatalf("%+v", open)
	}

	// A start of ferrybox does not tell it again.
	e.restart()
	e.turn(time.Second)
	if a := e.open(); len(a) != 1 || a[0].Waiting {
		t.Errorf("after a restart: %+v", a)
	}
	e.check("web", "down", "db", "up")
	e.turn(6 * time.Minute)
	e.check("web", "down", "db", "up")
	e.turn(time.Second)
	e.wants("after a restart")

	e.check("web", "slow", "db", "up")
	e.turn(time.Second)
	e.wants("up again", "slack web: Answers again")
	l, _ := e.list(e.ctx, time.Time{})
	if len(l.Open) != 0 || len(l.Ended) != 1 || l.EndedTotal != 1 || l.Ended[0].Fix != nil {
		t.Errorf("%+v", l)
	}
	_ = slack
}

func TestHostsAndThisNetwork(t *testing.T) {
	e := newEnv(t, nil)
	e.add(send.Slack)
	all := func(state string) {
		var l []string
		for _, h := range []string{"a", "b", "c", "d"} {
			l = append(l, h, state)
		}
		e.check(l...)
	}
	all("up")
	// All silent at once: this computer's network.
	for range 5 {
		e.turn(5 * time.Minute)
		all("silent")
	}
	e.turn(time.Second)
	e.wants("this computer's network")
	// Three at once, and others answer: one message.
	e.check("a", "down", "b", "down", "c", "down", "d", "up")
	e.turn(5 * time.Minute)
	e.check("a", "down", "b", "down", "c", "down", "d", "up")
	e.turn(time.Second)
	e.wants("three", "slack 3 hosts do not answer")
	all("up")
	e.turn(time.Second)
	e.wants("back", "slack 3 hosts answer again")
	// A host that is removed is over without a word.
	e.check("a", "down", "b", "up")
	e.turn(5 * time.Minute)
	e.check("a", "down", "b", "up")
	e.turn(time.Second)
	e.wants("a", "slack a: Does not answer")
	e.check("b", "up")
	e.turn(time.Second)
	e.wants("removed")
	if a := e.open(); len(a) != 0 {
		t.Errorf("%+v", a)
	}
	// One that this computer slept through is not counted.
	e.check("b", "down")
	e.pass(8 * time.Hour)
	e.check("b", "down")
	e.turn(time.Second)
	e.wants("after sleep")
}

func TestQuietHours(t *testing.T) {
	zone := time.Local
	t.Cleanup(func() { time.Local = zone })
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	time.Local = berlin
	q := Quiet{On: true, From: "22:00", To: "07:30"}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 6, 1, 21, 59, 59, 0, berlin), false},
		{time.Date(2026, 6, 1, 22, 0, 0, 0, berlin), true},
		{time.Date(2026, 6, 2, 0, 0, 0, 0, berlin), true},
		{time.Date(2026, 6, 2, 7, 29, 59, 0, berlin), true},
		{time.Date(2026, 6, 2, 7, 30, 0, 0, berlin), false},
		// The night in March is an hour shorter, the one in October longer.
		{time.Date(2026, 3, 29, 5, 29, 0, 0, time.UTC), true},
		{time.Date(2026, 3, 29, 5, 30, 0, 0, time.UTC), false},
		{time.Date(2026, 10, 25, 6, 29, 0, 0, time.UTC), true},
		{time.Date(2026, 10, 25, 6, 30, 0, 0, time.UTC), false},
	} {
		if got := q.at(c.at); got != c.want {
			t.Errorf("%s: %v", c.at, got)
		}
	}

	// A probe gets the changes of the clock, and goes by those.
	off := offsets(berlin, time.Date(2026, 6, 10, 12, 0, 0, 5, time.UTC))
	want := []probe.Offset{{At: time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC), Seconds: 7200}, {At: time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC), Seconds: 3600}, {At: time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC), Seconds: 7200}}
	if !slices.Equal(off, want) {
		t.Errorf("%v", off)
	}
	if later := offsets(berlin, time.Date(2026, 9, 1, 3, 7, 0, 0, time.UTC)); !slices.Equal(later, want) {
		t.Errorf("they changed: %v", later)
	}
	if o := offsets(time.UTC, noon); len(o) != 1 || !o[0].At.IsZero() || o[0].Seconds != 0 {
		t.Errorf("%v", o)
	}

	// What is not urgent waits for the morning.
	e := newEnv(t, nil)
	e.clock = time.Date(2026, 10, 24, 23, 0, 0, 0, berlin) // the night of the change
	e.add(send.Slack)
	e.use(e.add(send.Ntfy), RuleDown)
	if err := e.setQuiet(e.ctx, q); err != nil {
		t.Fatal(err)
	}
	fail := notify.Event{Kind: notify.SyncBackupFailed, Severity: notify.Error, Title: "Backup of shop/db failed", Key: "sync:shop/db", Link: "/sync/apps/shop"}
	_ = e.n.Post(e.ctx, fail)
	fail.Key, fail.Title = "sync:shop/files", "Backup of shop/files failed"
	_ = e.n.Post(e.ctx, fail)
	e.check("web", "down", "db", "up")
	e.pass(5 * time.Minute)
	e.check("web", "down", "db", "up")
	e.turn(time.Second)
	e.wants("urgent at night", "slack web: Does not answer", "ntfy web: Does not answer")
	e.check("web", "up", "db", "up")
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupRecovered, Title: "Backup of shop/files works again", Key: "sync:shop/files"})
	e.turn(time.Second)
	e.wants("good news at night")
	e.clock = time.Date(2026, 10, 25, 7, 29, 0, 0, berlin)
	e.turn(0)
	e.wants("just before the morning")
	// What began and ended at night nobody hears of.
	e.turn(time.Minute)
	e.wants("in the morning", "slack Backup of shop/db failed", "slack web: Answers again", "ntfy web: Answers again")
	if q := e.dock.quiet[""]; !q.On || q.To != "07:30" || !q.Urgent {
		t.Errorf("Docker's quiet hours are %+v", q)
	}
}

func TestChannelFailsForAnHour(t *testing.T) {
	e := newEnv(t, nil)
	slack, ntfy := e.add(send.Slack), e.add(send.Ntfy)
	e.use(ntfy, RuleDown, RuleBackup)
	e.fail[slack] = errors.New("Slack answers 500")
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupFailed, Title: "Backup of shop/db failed", Key: "sync:shop/db"})
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncTestFailed, Severity: notify.Error, Title: "Test restore of shop/db failed", Key: "sync-test:shop/db"})
	for range 4 * 60 { // an hour
		e.turn(15 * time.Second)
	}
	got := e.took()
	slices.Sort(got)
	if !slices.Equal(got, []string{"ntfy Backup of shop/db failed", "ntfy Slack takes no messages", "ntfy Test restore of shop/db failed"}) {
		t.Fatalf("%q", got)
	}
	list, _ := e.channelList(e.ctx)
	f := list[0].Failed
	// The test was over at once, so it is given up after half an hour.
	if f == nil || f.Lost != 1 || f.Since.Sub(noon) > time.Minute || f.Why != "Slack answers 500." || f.Fix == "" {
		t.Fatalf("%+v", f)
	}
	var told []Told
	for _, a := range e.open() {
		if a.ID[:7] == "backup:" {
			told = a.Told
		}
	}
	if len(told) != 2 { // the desktop and ntfy; Slack still waits
		t.Errorf("%+v", told)
	}
	// The backup still fails, so it is told once Slack works again.
	e.mu.Lock()
	delete(e.fail, slack)
	e.mu.Unlock()
	for range 80 {
		e.turn(15 * time.Second)
	}
	e.wants("works again", "slack Backup of shop/db failed", "ntfy Messages arrive again")
	if list, _ = e.channelList(e.ctx); list[0].Failed != nil || list[0].Last == nil {
		t.Errorf("%+v", list[0])
	}

	// Refused for good: not tried again.
	e.fail[slack] = fmt.Errorf("gone (%w)", send.ErrNever)
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupFailed, Title: "Backup of a/b failed", Key: "sync:a/b"})
	e.turn(time.Second)
	if list, _ = e.channelList(e.ctx); list[0].Failed == nil || list[0].Failed.Lost != 1 {
		t.Errorf("%+v", list[0])
	}
	e.mu.Lock()
	delete(e.fail, slack)
	e.sent = nil
	e.mu.Unlock()
	e.turn(time.Hour)
	for _, m := range e.took() {
		if strings.HasPrefix(m, "slack") {
			t.Errorf("told later: %s", m)
		}
	}
	// Asked to wait, it waits.
	e.fail[slack] = &wait{}
	e.turn(0)
}

type wait struct{}

func (*wait) Error() string { return "wait" }

func at(min int) *time.Time { t := noon.Add(time.Duration(min) * time.Minute); return &t }

func TestProbeAlerts(t *testing.T) {
	e := newEnv(t, nil)
	e.servers = []Server{{Host: "web", On: true, Answers: true}}
	slack := e.add(send.Slack)
	a := probe.Alert{ID: "disk-1", Rule: "disk", Kind: probe.RuleDisk, Mount: "/", At: *at(-10), Changed: *at(-10), Urgent: true, Title: "Disk 93%\x1b[31m full", Body: "17 GB left.", Told: []probe.Told{{Channel: slack, At: at(-9)}}}
	b := probe.Alert{ID: "cpu-1", Rule: "cpu", Kind: probe.RuleCPU, At: *at(-90), Ended: at(-50), Changed: *at(-50), Title: "CPU busy"}
	head := probe.Head{Protocol: 1}
	e.Heard("web", e.time(), head, []probe.Alert{a, b}, nil)
	e.turn(time.Second)
	e.wants("the probe told it itself")
	if s := e.screen.take(t); !slices.Equal(s, []string{"web: Disk 93% [31m full"}) {
		t.Errorf("desktop %q", s)
	}
	// The same once more, as after a crash.
	e.Heard("web", e.time(), head, []probe.Alert{a, b}, nil)
	open := e.open()
	if len(open) != 1 || open[0].ID != "probe:web:disk-1" || open[0].By != "server" || open[0].Metric != "disk" || len(open[0].Told) != 2 {
		t.Fatalf("%+v", open)
	}
	d, err := e.detail(e.ctx, open[0].ID)
	if err != nil || d.Chart == nil || d.Chart.Host != "web" || len(d.Todo) == 0 {
		t.Errorf("%+v %v", d, err)
	}
	e.servers[0].Answers = false
	if a := e.open(); !a[0].Waiting {
		t.Error("it is not said that nobody knows")
	}
	e.servers[0].Answers = true

	// A snooze goes to the server.
	e.visits = nil
	if _, err := e.snooze(e.ctx, "probe:web:disk-1", SnoozeRequest{Hours: 1}); err != nil {
		t.Fatal(err)
	}
	c, err := e.Config("web")
	if err != nil || len(c.Snoozes) != 1 || c.Snoozes[0].Rule != "disk" || c.Snoozes[0].About != "/" || !c.Snoozes[0].Until.Equal(e.time().Add(time.Hour)) || !slices.Contains(e.visits, "web") {
		t.Fatalf("%+v %v %v", c.Snoozes, err, e.visits)
	}
	e.turn(61 * time.Minute)
	if c, _ := e.Config("web"); len(c.Snoozes) != 0 {
		t.Errorf("%+v", c.Snoozes)
	}

	a.Ended, a.Changed = at(65), *at(65)
	e.Heard("web", e.time(), head, []probe.Alert{a}, nil)
	if o := e.open(); len(o) != 0 {
		t.Errorf("%+v", o)
	}
	// Not monitored any more: what goes on there nobody can say.
	a.ID, a.Ended, a.Changed = "disk-2", nil, *at(66)
	e.Heard("web", e.time(), head, []probe.Alert{a}, nil)
	e.servers[0].On = false
	e.turn(time.Second)
	if o := e.open(); len(o) != 0 {
		t.Errorf("%+v", o)
	}
}

// TestOneVoice has the same thing seen by a server's probe and by Docker.
func TestOneVoice(t *testing.T) {
	oom := docker.Alert{ID: 7, Kind: docker.AlertOOM, Tone: "bad", Container: "worker", Title: "worker ran out of memory", At: *at(0)}
	fromDocker := notify.Event{Kind: notify.DockerAlert, Severity: notify.Error, Title: "worker ran out of memory on web", Key: "docker-alert:7@web", Link: "/docker/alerts/7?at=web"}
	fromProbe := probe.Alert{ID: "oom-1", Rule: "oom", Kind: probe.RuleOOM, Container: "worker", At: *at(0), Changed: *at(0), Title: "worker was ended for lack of memory"}
	setup := func(t *testing.T) *env {
		e := newEnv(t, nil)
		e.servers = []Server{{Host: "web", On: true, Answers: true}}
		slack := e.add(send.Slack)
		fromProbe.Told = []probe.Told{{Channel: slack, At: at(0)}}
		e.Heard("web", e.time(), probe.Head{Config: "x"}, nil, nil)
		return e
	}
	one := func(e *env) {
		e.t.Helper()
		e.turn(time.Second)
		e.wants("only the probe tells")
		if s := e.screen.take(t); len(s) != 1 {
			e.t.Errorf("desktop %q", s)
		}
		open := e.open()
		if len(open) != 1 || open[0].ID != "probe:web:oom-1" {
			e.t.Fatalf("%+v", open)
		}
		// Its old address leads there too.
		if d, err := e.detail(e.ctx, "docker:web:7"); err != nil || d.ID != "probe:web:oom-1" {
			e.t.Errorf("%+v %v", d, err)
		}
	}
	t.Run("Docker first", func(t *testing.T) {
		e := setup(t)
		e.dock.places["web"] = &docker.PlaceAlerts{Open: []docker.Alert{oom}}
		_ = e.n.Post(e.ctx, fromDocker)
		if !slices.Contains(e.visits, "web") {
			t.Error("the probe is not asked")
		}
		e.turn(time.Second)
		e.wants("Docker's is left to the probe")
		e.Heard("web", e.time(), probe.Head{Config: "x"}, []probe.Alert{fromProbe}, nil)
		one(e)
		// Both end.
		done := oom
		done.Ended = at(3)
		e.dock.places["web"] = &docker.PlaceAlerts{Ended: []docker.Alert{done}}
		over := fromProbe
		over.Ended, over.Changed = at(3), *at(3)
		e.Heard("web", e.time(), probe.Head{Config: "x"}, []probe.Alert{over}, nil)
		if l, _ := e.list(e.ctx, time.Time{}); len(l.Open) != 0 || len(l.Ended) != 1 || l.EndedTotal != 1 {
			t.Errorf("%+v", l)
		}
	})
	t.Run("the probe first", func(t *testing.T) {
		e := setup(t)
		e.Heard("web", e.time(), probe.Head{Config: "x"}, []probe.Alert{fromProbe}, nil)
		e.dock.places["web"] = &docker.PlaceAlerts{Open: []docker.Alert{oom}}
		_ = e.n.Post(e.ctx, fromDocker)
		one(e)
	})
	t.Run("without a probe", func(t *testing.T) {
		e := setup(t)
		e.servers = nil
		e.dock.places["web"] = &docker.PlaceAlerts{Open: []docker.Alert{oom}}
		_ = e.n.Post(e.ctx, fromDocker)
		_ = e.n.Post(e.ctx, notify.Event{Kind: notify.DockerRecovered, Title: "worker has memory again on web", Key: "docker-alert:7@web"})
		e.turn(time.Second)
		e.wants("over before it was sent")
		_ = e.n.Post(e.ctx, fromDocker)
		e.turn(time.Second)
		e.wants("Docker's", "slack web: worker ran out of memory")
		_ = e.n.Post(e.ctx, notify.Event{Kind: notify.DockerRecovered, Title: "worker has memory again on web", Key: "docker-alert:7@web"})
		e.turn(time.Second)
		e.wants("Docker's end", "slack web: worker has memory again")
		if _, err := e.snooze(e.ctx, "docker:web:7", SnoozeRequest{Hours: 2}); err != nil || !slices.Equal(e.dock.did, []string{"snooze web 7 2h0m0s"}) {
			t.Errorf("%v %q", err, e.dock.did)
		}
	})
}

// TestDockerAgain has an alert of Docker's that was over go on again, which
// Docker says quietly.
func TestDockerAgain(t *testing.T) {
	e := newEnv(t, nil)
	e.add(send.Slack)
	e.dock.places[""] = &docker.PlaceAlerts{Open: []docker.Alert{{ID: 7, Kind: docker.AlertHealth, Tone: "warn", Container: "db", Title: "db fails its health check", At: *at(0)}}}
	post := func(kind notify.Kind, title string, quiet bool) {
		t.Helper()
		if err := e.n.Post(e.ctx, notify.Event{Kind: kind, Title: title, Key: "docker-alert:7", Quiet: quiet}); err != nil {
			t.Fatal(err)
		}
	}
	begin := func(quiet bool) { t.Helper(); post(notify.DockerAlert, "db fails its health check", quiet) }
	over := func(quiet bool) { t.Helper(); post(notify.DockerRecovered, "db is healthy again", quiet) }
	begin(false)
	e.turn(time.Second)
	e.wants("it begins", "slack db fails its health check")
	// It is back before its end was sent: that is not said any more.
	over(false)
	begin(true)
	e.turn(time.Second)
	e.wants("it goes on")
	over(true)
	e.turn(time.Second)
	e.wants("it is over", "slack db is healthy again")
	// Back and over again: nobody is told.
	begin(true)
	e.turn(time.Second)
	over(true)
	e.turn(time.Second)
	e.wants("again")
	// Told once more after a snooze, and so is its end.
	begin(true)
	begin(false)
	e.turn(time.Second)
	e.wants("after a snooze", "slack db fails its health check")
	over(false)
	e.turn(time.Second)
	e.wants("over", "slack db is healthy again")
}

func TestSnoozedBackup(t *testing.T) {
	e := newEnv(t, nil)
	e.add(send.Slack)
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupFailed, Title: "Backup of a/b failed", Body: "No route.", Key: "sync:a/b"})
	e.turn(time.Second)
	e.wants("failed", "slack Backup of a/b failed")
	// Late as well: the same alert.
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupLate, Title: "Backup of a/b is late", Key: "sync:a/b"})
	e.turn(time.Second)
	e.wants("late")
	id := e.open()[0].ID
	if a, err := e.snooze(e.ctx, id, SnoozeRequest{Hours: 1}); err != nil || a.Snoozed == nil || a.Snoozed.Until == nil {
		t.Fatalf("%+v %v", a, err)
	}
	e.turn(30 * time.Minute)
	e.wants("snoozed")
	e.turn(31 * time.Minute)
	e.turn(time.Minute)
	e.wants("it goes on", "slack Backup of a/b is late")
	if a, err := e.snooze(e.ctx, id, SnoozeRequest{Always: true}); err != nil || !a.Snoozed.Always {
		t.Fatalf("%+v %v", a, err)
	}
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupRecovered, Title: "Backup of a/b works again", Key: "sync:a/b"})
	e.turn(time.Second)
	e.wants("works", "slack Backup of a/b works again") // they heard that it did not
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupFailed, Title: "Backup of a/b failed", Key: "sync:a/b"})
	e.turn(time.Second)
	e.wants("never told")
	if a, err := e.wake(e.ctx, e.open()[0].ID); err != nil || a.Snoozed != nil {
		t.Fatalf("%+v %v", a, err)
	}
	e.jobs["gone a/b"] = true
	e.turn(time.Second)
	e.took()
	e.turn(3 * time.Minute)
	if a := e.open(); len(a) != 0 {
		t.Errorf("%+v", a)
	}
	e.wants("a backup that is not set up any more")
}

// TestUpgrade opens the database of a ferrybox that had Docker's alerts, and
// no channels.
func TestUpgrade(t *testing.T) {
	r := db.NewRegistry()
	notify.RegisterMigrations(r)
	docker.RegisterAlertMigrations(r)
	path := filepath.Join(t.TempDir(), "meta.db")
	old, err := db.OpenFile(t.Context(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO docker_alert_settings (id, value) VALUES (1, '{"kinds":{"busy":true},"quiet":{"on":true,"from":"21:30","to":"06:45","urgent":false},"muted":null}')`,
		`INSERT INTO notify_prefs (kind, mode) VALUES ('host.down', 'in-app'), ('docker.alert', 'off')`,
		`INSERT INTO notifications (kind, severity, title, dedupe_key, created_at, updated_at) VALUES ('sync.backup.failed', 'error', 'Backup of shop/db failed', 'sync:shop/db', 1780000000000, 1780000000000)`,
		`INSERT INTO notifications (kind, severity, title, dedupe_key, created_at, updated_at, dismissed_at) VALUES ('sync.backup.late', 'error', 'Backup of x/y is late', 'sync:x/y', 1780000000000, 1780000000000, 1780000000001)`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()
	RegisterMigrations(r)
	d, err := db.OpenFile(t.Context(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	e := newEnv(t, d)
	if q := e.quiet(); q != (Quiet{true, "21:30", "06:45"}) {
		t.Errorf("quiet hours %+v", q)
	}
	rules, err := e.ruleList(e.ctx)
	if err != nil || len(rules) != len(defaultRules()) {
		t.Fatal(rules, err)
	}
	for _, r := range rules {
		want := map[string]bool{RuleBackup: true}[r.Kind]
		if slices.Contains(r.Channels, Desktop) != want {
			t.Errorf("%s on the desktop: %v", r.Kind, !want)
		}
	}
	open := e.open()
	if len(open) != 1 || open[0].Title != "Backup of shop/db failed" || open[0].Fix.Href != "/sync/apps/shop" {
		t.Fatalf("%+v", open)
	}
	e.add(send.Slack)
	e.turn(time.Second)
	e.wants("what they know already")
	if s := e.screen.take(t); len(s) != 0 {
		t.Errorf("desktop %q", s)
	}
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupRecovered, Title: "Backup of shop/db works again", Key: "sync:shop/db"})
	if a := e.open(); len(a) != 0 {
		t.Errorf("%+v", a)
	}
	e.restart()
	if l, _ := e.ruleList(e.ctx); len(l) != len(rules) {
		t.Errorf("%d rules after a restart", len(l))
	}
}

func TestDesktopIsOneSwitch(t *testing.T) {
	e := newEnv(t, nil)
	mode := func(k notify.Kind) notify.Mode {
		list, _ := e.n.Prefs(e.ctx)
		for _, p := range list {
			if p.Kind == k {
				return p.Mode
			}
		}
		return ""
	}
	rule := func() Rule {
		list, _ := e.ruleList(e.ctx)
		return list[slices.IndexFunc(list, func(r Rule) bool { return r.ID == "down" })]
	}
	r := rule()
	if !slices.Contains(r.Channels, Desktop) {
		t.Fatal("not on the desktop at first")
	}
	r.Channels = nil
	if _, err := e.saveRule(e.ctx, r); err != nil || mode(notify.HostDown) != notify.InApp {
		t.Errorf("%v %s", err, mode(notify.HostDown))
	}
	_ = e.n.SetPrefs(e.ctx, map[notify.Kind]notify.Mode{notify.HostDown: notify.Alert})
	if r = rule(); !slices.Contains(r.Channels, Desktop) {
		t.Error("the settings of notifications are not followed")
	}
	// A second rule of the kind keeps them.
	r2 := r
	r2.ID, r2.Minutes = "", 30
	if r2, err := e.saveRule(e.ctx, r2); err != nil || mode(notify.HostDown) != notify.Alert {
		t.Errorf("%v %s", err, mode(notify.HostDown))
	} else if err := e.removeRule(e.ctx, r2.ID); err != nil || mode(notify.HostDown) != notify.Alert {
		t.Errorf("%v %s", err, mode(notify.HostDown))
	}
	r.On = false
	if _, err := e.saveRule(e.ctx, r); err != nil || mode(notify.HostDown) != notify.InApp {
		t.Errorf("%v %s", err, mode(notify.HostDown))
	}
}

func TestConfig(t *testing.T) {
	e := newEnv(t, nil)
	e.servers = []Server{{Host: "a", On: true, Answers: true}, {Host: "b", On: true, Answers: true}, {Host: "c", On: true, Answers: true}}
	slack, ntfy := e.add(send.Slack), e.add(send.Ntfy)
	r := defaultRules()[0]
	r.Hosts, r.Channels = Hosts{Names: []string{"b"}}, []string{ntfy}
	if _, err := e.saveRule(e.ctx, r); err != nil {
		t.Fatal(err)
	}
	get := func(host string) *probe.Config {
		t.Helper()
		c, err := e.Config(host)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a, b := get("a"), get("b")
	if len(a.Rules) != 7 || len(b.Rules) != 8 || len(a.Channels) != 1 || len(b.Channels) != 2 || a.Alive != nil || a.Quiet != nil {
		t.Errorf("%d and %d rules, %d and %d channels", len(a.Rules), len(b.Rules), len(a.Channels), len(b.Channels))
	}
	if a.Channels[0].ID != slack || a.Channels[0].URL != "https://hooks.slack.com/services/T/B/slack-secret" {
		t.Errorf("%+v", a.Channels[0])
	}
	e.pass(time.Hour)
	if again := get("a"); again.ID != a.ID || !again.Made.After(a.Made) {
		t.Error("the ID depends on more than the contents")
	}
	if n := e.settingsNow().Sending; n["a"] != "waiting" {
		t.Errorf("%v", n)
	}
	e.Heard("a", e.time(), probe.Head{Protocol: 1, Config: a.ID}, nil, map[string]string{"0123456789ab": "shop"})
	if n := e.settingsNow().Sending; n["a"] != "ok" || n["b"] != "waiting" {
		t.Errorf("%v", n)
	}
	if c := get("a"); c.ID == a.ID || c.Names["0123456789ab"] != "shop" {
		t.Errorf("%+v", c)
	}
	// It is looked again whether a server took it.
	e.visits = nil
	e.turn(30 * time.Second)
	if !slices.Contains(e.visits, "a") {
		t.Errorf("%v", e.visits)
	}
	// Servers that check each other.
	e.Address = func(h string) string { return map[string]string{"a": "10.0.0.1:22", "c": "10.0.0.3:2222"}[h] }
	yes := true
	if err := e.setSettings(e.ctx, func(s *settings) { s.Peers = yes }); err != nil {
		t.Fatal(err)
	}
	if a, b, c := get("a"), get("b"), get("c"); len(a.Peers) != 1 || a.Peers[0] != (probe.Peer{Host: "c", Address: "10.0.0.3:2222"}) || b.Peers[0].Host != "c" || c.Peers[0].Host != "a" || a.Rules[len(a.Rules)-1].Kind != probe.RulePeer {
		t.Errorf("%+v %+v %+v", a.Peers, b.Peers, c.Peers)
	}
	// Both see that c does not answer: one alert.
	e.Heard("a", e.time(), probe.Head{}, []probe.Alert{{ID: "peer-c", Rule: peerRule, Kind: probe.RulePeer, Peer: "c", At: e.time(), Changed: e.time(), Title: "c does not answer", Told: []probe.Told{{Channel: slack, At: at(90)}}}}, nil)
	e.check("a", "up", "c", "down")
	e.pass(5 * time.Minute)
	e.check("a", "up", "c", "down")
	e.turn(time.Second)
	if o := e.open(); len(o) != 1 || o[0].Where != "c" || !strings.HasPrefix(o[0].ID, "host:c") {
		t.Errorf("%+v", o)
	}
	// A locked secret store: the server keeps what it has.
	e.restart()
	e.OpenSecrets = func(string) (store.Store, error) { return nil, errors.New("locked") }
	if c, err := e.Config("a"); err == nil {
		t.Errorf("%+v", c)
	}
}

func TestRenamedHost(t *testing.T) {
	e := newEnv(t, nil)
	e.servers = []Server{{Host: "old", On: true, Answers: true}}
	r := defaultRules()[0]
	r.Hosts = Hosts{Names: []string{"db", "old"}}
	if _, err := e.saveRule(e.ctx, r); err != nil {
		t.Fatal(err)
	}
	a := probe.Alert{ID: "disk-1", Rule: "disk", Kind: probe.RuleDisk, Mount: "/", At: e.time(), Changed: e.time(), Title: "Disk 93% full"}
	e.Heard("old", e.time(), probe.Head{}, []probe.Alert{a}, nil)
	if _, err := e.snooze(e.ctx, "probe:old:disk-1", SnoozeRequest{Always: true}); err != nil {
		t.Fatal(err)
	}
	e.screen.take(t)
	e.Renamed("old", "new")
	e.servers[0].Host = "new"
	e.Heard("new", e.time(), probe.Head{}, []probe.Alert{a}, nil)
	e.turn(time.Second)
	if o := e.open(); len(o) != 1 || o[0].ID != "probe:new:disk-1" || o[0].Host != "new" || o[0].Snoozed == nil || len(o[0].Told) != 1 {
		t.Errorf("%+v", o)
	}
	if s := e.screen.take(t); len(s) != 0 {
		t.Errorf("told again: %q", s)
	}
	if len(e.rulesFor(probe.RuleDisk, "new")) != 1 || len(e.rulesFor(probe.RuleDisk, "old")) != 0 {
		t.Errorf("%+v", e.rules[0])
	}
	e.restart()
	if len(e.rulesFor(probe.RuleDisk, "new")) != 1 {
		t.Error("the rule is not saved")
	}
}

// ---- over HTTP

func (e *env) serve() *httptest.Server {
	mux := http.NewServeMux()
	for _, r := range e.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	s := httptest.NewServer(mux)
	e.t.Cleanup(s.Close)
	return s
}

func ask(t *testing.T, s *httptest.Server, method, path string, in, out any) (int, string) {
	t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, s.URL+path, body)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s %s: %s %v", method, path, b, err)
		}
	}
	return res.StatusCode, string(b)
}

// TestSecretsStay looks for every secret everywhere but in the secret store.
func TestSecretsStay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meta.db")
	r := db.NewRegistry()
	notify.RegisterMigrations(r)
	docker.RegisterAlertMigrations(r)
	RegisterMigrations(r)
	d, err := db.OpenFile(t.Context(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, d)
	s := e.serve()
	var said strings.Builder
	call := func(method, path string, in any, want int) string {
		t.Helper()
		code, body := ask(t, s, method, path, in, nil)
		if code != want {
			t.Fatalf("%s %s: %d %s", method, path, code, body)
		}
		said.WriteString(body)
		return body
	}
	for _, kind := range []string{send.Slack, send.Ntfy, send.Webhook, send.Email} {
		id := e.add(kind)
		e.fail[id] = errors.New("it is out of order")
		call("POST", "/v1/alerts/channels/"+id+"/test", nil, 200)
		call("PUT", "/v1/alerts/channels/"+id, ChannelInput{Name: "My " + kind}, 200)
	}
	_ = e.n.Post(e.ctx, notify.Event{Kind: notify.SyncBackupFailed, Title: "Backup of a/b failed", Key: "sync:a/b"})
	for range 20 {
		e.turn(time.Minute)
	}
	list := call("GET", "/v1/alerts/channels", nil, 200)
	for _, p := range []string{"", "/rules", "/settings"} {
		call("GET", "/v1/alerts"+p, nil, 200)
	}
	if !strings.Contains(list, "ntfy.sh/ntf…") || !strings.Contains(list, "A webhook at hooks.slack.com") || !strings.Contains(list, "b@example.com") {
		t.Errorf("%s", list)
	}
	said.WriteString(e.log.String())
	d.Close()
	for _, end := range []string{"", "-wal"} {
		b, _ := os.ReadFile(path + end)
		said.Write(b)
	}
	for _, secret := range []string{"slack-secret", "ntfy-secret", "webhook-secret", "mail-secret"} {
		if i := strings.Index(said.String(), secret); i >= 0 {
			t.Errorf("%q is in %q", secret, said.String()[max(0, i-80):i+40])
		}
	}
	if ids, _ := e.secrets.List(); len(ids) != 4 {
		t.Errorf("%v", ids)
	}
}

func TestRoutes(t *testing.T) {
	e := newEnv(t, nil)
	s := e.serve()
	var no Refusal
	for _, c := range []struct {
		method, path string
		in           any
		status       int
		code         string
	}{
		{"GET", "/v1/alerts/probe:x:1", nil, 404, "not_found"},
		{"GET", "/v1/alerts/docker::1", nil, 500, "failed"},
		{"GET", "/v1/alerts?ended_before=yesterday", nil, 400, "bad"},
		{"POST", "/v1/alerts/host:x:1/snooze", map[string]any{"hours": 0}, 400, "bad"},
		{"POST", "/v1/alerts/host:x:1/snooze", map[string]any{"hours": 1}, 404, "not_found"},
		{"POST", "/v1/alerts/rules", map[string]any{"kind": "moon", "hosts": "all"}, 400, "bad"},
		{"POST", "/v1/alerts/rules", map[string]any{"kind": "disk", "value": 101, "minutes": 1, "hosts": "all"}, 400, "bad"},
		{"POST", "/v1/alerts/rules", map[string]any{"kind": "cpu", "value": 90, "minutes": 1, "hosts": "all", "channels": []string{"slack-x"}}, 400, "bad"},
		{"PUT", "/v1/alerts/rules/none", map[string]any{"kind": "oom", "hosts": "all"}, 404, "not_found"},
		{"POST", "/v1/alerts/rules", map[string]any{"kind": "oom", "command": "rm"}, 400, "bad"},
		{"POST", "/v1/alerts/channels", map[string]any{"kind": "relay"}, 400, "connect"},
		{"POST", "/v1/alerts/channels", map[string]any{"kind": "slack", "url": "http://evil.example/x"}, 400, "bad"},
		{"POST", "/v1/alerts/channels", map[string]any{"kind": "webhook", "url": "https://example.com/x"}, 400, "secret_needed"},
		{"PUT", "/v1/alerts/channels/none", map[string]any{"name": "x"}, 404, "not_found"},
		{"DELETE", "/v1/alerts/channels/none", nil, 404, "not_found"},
		{"GET", "/v1/alerts/channels/relay/connect/none", nil, 404, "not_found"},
		{"PUT", "/v1/alerts/settings", map[string]any{"quiet": map[string]any{"on": true, "from": "8", "to": "9"}}, 400, "bad"},
		{"PUT", "/v1/alerts/settings", map[string]any{"quiet": map[string]any{"on": true, "from": "08:00", "to": "08:00"}}, 400, "bad"},
	} {
		no = Refusal{}
		if status, body := ask(t, s, c.method, c.path, c.in, &no); status != c.status || no.Code != c.code || no.Error == "" {
			t.Errorf("%s %s: %d %s", c.method, c.path, status, body)
		}
	}
	var r Rule
	if code, body := ask(t, s, "POST", "/v1/alerts/rules", map[string]any{"kind": "disk", "value": 95, "minutes": 1, "hosts": []string{"web"}, "channels": []string{"desktop"}, "on": true}, &r); code != 200 || r.By != "server" || len(r.Channels) != 0 || !slices.Equal(r.Hosts.Names, []string{"web"}) {
		t.Errorf("%d %s", code, body)
	}
	if code, _ := ask(t, s, "DELETE", "/v1/alerts/rules/"+r.ID, nil, nil); code != 204 {
		t.Errorf("%d", code)
	}
	var set Settings
	if ask(t, s, "PUT", "/v1/alerts/settings", map[string]any{"silent": false}, &set); *set.Silent || *set.Peers || set.Quiet.From != "22:00" {
		t.Errorf("%+v", set)
	}

	// Removing asks first, from the dashboard.
	id := e.add(send.Webhook)
	h := api.NewHTTPHandler(noBackend{}, e.Routes()...)
	del := func(q string) (int, Confirm) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("DELETE", "/v1/alerts/channels/"+id+q, nil))
		var c Confirm
		_ = json.Unmarshal(w.Body.Bytes(), &c)
		return w.Code, c
	}
	code, c := del("")
	if code != 409 || c.Code != "confirm_needed" || c.Confirm == "" {
		t.Fatalf("%d %+v", code, c)
	}
	if code, _ = del("?confirm=" + c.Confirm); code != 204 {
		t.Errorf("%d", code)
	}
	if ids, _ := e.secrets.List(); len(ids) != 0 {
		t.Errorf("%v", ids)
	}
	for _, r := range e.rules {
		if slices.Contains(r.Channels, id) {
			t.Errorf("%s still tells there", r.ID)
		}
	}

	// A secret does not go to another server.
	id = e.add(send.Webhook)
	if code, body := ask(t, s, "PUT", "/v1/alerts/channels/"+id, ChannelInput{URL: "https://evil.example/x"}, &no); code != 400 || no.Code != "secret_needed" {
		t.Errorf("%d %s", code, body)
	}
	if code, body := ask(t, s, "PUT", "/v1/alerts/channels/"+id, ChannelInput{URL: "https://example.com/other"}, nil); code != 200 {
		t.Errorf("%d %s", code, body)
	}
}

type noBackend struct{}

func (noBackend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

func TestEndedPages(t *testing.T) {
	e := newEnv(t, nil)
	e.dock.places[""] = &docker.PlaceAlerts{}
	for i := range 130 {
		end := noon.Add(-time.Duration(i) * time.Minute)
		if i%2 == 0 {
			e.dock.places[""].Ended = append(e.dock.places[""].Ended, docker.Alert{ID: int64(i), Kind: "logs", Title: fmt.Sprint(i), At: end, Ended: &end})
		} else if err := e.keep(e.ctx, &item{id: fmt.Sprintf("host:h:%d", i), source: sourceHost, host: "h", title: fmt.Sprint(i), at: end, ended: end, changed: end}); err != nil {
			t.Fatal(err)
		}
	}
	var titles []string
	before := time.Time{}
	for range 5 {
		l, err := e.list(e.ctx, before)
		if err != nil || l.EndedTotal != 130 {
			t.Fatal(l.EndedTotal, err)
		}
		if len(l.Ended) == 0 {
			break
		}
		for _, a := range l.Ended {
			titles = append(titles, a.Title)
		}
		before = *l.Ended[len(l.Ended)-1].Ended
	}
	for i, s := range titles {
		if s != fmt.Sprint(i) {
			t.Fatalf("%d is %s", i, s)
		}
	}
	if len(titles) != 130 {
		t.Errorf("%d", len(titles))
	}
}
