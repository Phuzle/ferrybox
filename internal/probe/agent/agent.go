// Package agent is the running probe: every 15 seconds it reads the server,
// writes the figures down, judges them and sends what is to be told. The
// files it leaves are for `ferrybox-probe read` (Answer), which is another
// process with another user.
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/judge"
	"github.com/Phuzle/ferrybox/internal/probe/store"
	"github.com/Phuzle/ferrybox/internal/probe/system"
	"github.com/Phuzle/ferrybox/internal/send"
)

const (
	every  = 15 * time.Second
	minute = 60 // seconds
	// jump: a clock that is this far from where it should be was set.
	jump = 5 * time.Second

	// The files: 9.7 MB together, with the sealed Config below 10.2. A day
	// and a week fit with store.MaxContainers in every sample.
	fineBlocks   = 360
	minuteBlocks = 640
	eventBlocks  = 64
	alertBlocks  = 64
)

// Names in the data folder.
const (
	fineFile   = "seconds"
	minuteFile = "minutes"
	eventFile  = "events"
	alertFile  = "alerts"
	stateFile  = "state"
	configFile = "config" // sealed, as it came
	nowFile    = "now"    // in the run folder, which is in memory
)

// Source is the server; system.Reader is the real one.
type Source interface {
	Facts() system.Facts
	Started() map[string]int
	Read(now time.Time) system.Reading
	Own() (cpu time.Duration, memory int64)
}

// Options says where everything is.
type Options struct {
	Data    string // its files
	Run     string // a folder in memory, for the last minute; "" for none
	Inbox   string // the file in which ferrybox leaves a Config
	Health  string // what the health part writes
	Key     string // private
	Sealed  bool   // the key is encrypted on the disk
	Version string
	Source  Source

	Send   func(context.Context, send.Channel, send.Message) error
	Alive  func(context.Context, send.Channel, string, time.Duration, send.Message) error
	Forget func(context.Context, send.Channel, string) error
	// RetryAfter is how long the service of an error asked to be left alone;
	// nil: nobody knows.
	RetryAfter func(error) time.Duration
	Dial       func(ctx context.Context, address string) error
	Log        func(format string, v ...any)
	Ready      func(state string) // tells systemd
	Now        func() time.Time
	// Elapsed is a clock that nobody can set.
	Elapsed func() time.Duration
}

// saved is what is in the state file.
type saved struct {
	Head    probe.Head        `json:"head"`
	Stopped bool              `json:"stopped,omitempty"` // it was told to stop, not cut off
	Judge   judge.State       `json:"judge"`
	Sum     string            `json:"sum,omitempty"` // of the last sealed Config that was looked at
	Made    time.Time         `json:"made,omitzero"`
	Fill    map[string][]fill `json:"fill,omitempty"`
	Tested  time.Time         `json:"tested,omitzero"` // At of the last Test that was sent
}

// current is the now file: what is not in the others yet.
type current struct {
	Head probe.Head     `json:"head"`
	Fine []probe.Sample `json:"fine,omitempty"`
}

// logged is a record of the events' and alerts' rings. At is when it was
// written.
type logged struct {
	At    int64        `json:"w"`
	Event *probe.Event `json:"e,omitempty"`
	Alert *probe.Alert `json:"a,omitempty"`
}

type sentMessage struct {
	m    judge.Message
	err  error
	test bool
}

// Agent is a probe. Everything but the network happens in one goroutine.
type Agent struct {
	o     Options
	facts system.Facts
	saved saved
	judge *judge.Judge

	fine, minutes  *store.Series
	events, alerts *store.Ring
	state          *store.Slots

	last     system.Reading
	lastRan  time.Duration // Elapsed at the last reading
	lastAt   int64
	recent   []probe.Sample // of 15 seconds, for the now file
	part     []probe.Sample // of this minute
	rebooted bool
	health   map[string]judge.Health
	peers    map[string]bool
	asked    map[string]time.Time // peers: when next
	fills    fills
	used     []spent
	inbox    os.FileInfo
	troubled map[string]string // by what: the last error that was logged

	busy     map[string]bool // channels that a message is on its way to
	test     *send.Channel   // that a test message waits for
	trying   string          // the channel that one is on its way to
	working  int
	sent     chan sentMessage
	answered chan map[string]bool
	alive    chan error
	calling  bool
}

type spent struct {
	at  time.Time
	cpu time.Duration
}

// New opens the files and takes up where the last one ended.
func New(o Options) (*Agent, error) {
	public, err := probe.PublicKey(o.Key)
	if err != nil {
		return nil, err
	}
	a := &Agent{
		o: o, facts: o.Source.Facts(), peers: map[string]bool{}, asked: map[string]time.Time{}, busy: map[string]bool{}, troubled: map[string]string{},
		sent: make(chan sentMessage), answered: make(chan map[string]bool), alive: make(chan error),
	}
	path := func(name string) string { return filepath.Join(o.Data, name) }
	var errs [5]error
	var last []byte
	a.state, last, errs[0] = store.OpenSlots(path(stateFile))
	a.fine, errs[1] = store.OpenSeries(path(fineFile), fineBlocks)
	a.minutes, errs[2] = store.OpenSeries(path(minuteFile), minuteBlocks)
	a.events, errs[3] = store.OpenRing(path(eventFile), eventBlocks, nil)
	a.alerts, errs[4] = store.OpenRing(path(alertFile), alertBlocks, nil)
	a.trouble("files", errors.Join(errs[:]...))
	if last != nil && json.Unmarshal(last, &a.saved) != nil {
		a.saved = saved{} // of another version
	}

	now := a.now()
	was := a.saved.Head
	a.saved.Head = probe.Head{
		Protocol: probe.Protocol, Version: o.Version, Started: now.UTC().Truncate(time.Second),
		Boot: a.facts.Boot.UTC(), BootID: a.facts.BootID, OS: a.facts.OS, Kernel: a.facts.Kernel, Arch: runtime.GOARCH,
		Key: public, Encrypted: o.Sealed, Tests: true,
	}
	a.judge = judge.New(a.saved.Judge, nil)
	a.fills = newFills(a.saved.Fill)
	a.loadConfig(now)
	switch {
	case was.Alive.IsZero():
		a.judge.Event(now, probe.Event{Kind: probe.EventStart})
	case was.BootID != a.facts.BootID:
		a.rebooted = true
		a.judge.Booted(now, a.facts.Boot, was.Alive, a.saved.Stopped)
	default:
		a.judge.Event(now, probe.Event{Kind: probe.EventStart, From: &was.Alive, Clean: a.saved.Stopped})
	}
	a.saved.Stopped = false

	a.lastRan = o.Elapsed()
	a.last = o.Source.Read(now)
	a.describe(now)
	a.write(now, true)
	return a, nil
}

// now is the time that people see. What lies between two moments is reckoned
// by Elapsed.
func (a *Agent) now() time.Time { return a.o.Now().Round(0) }

// trouble logs an error once, until it is another or over.
func (a *Agent) trouble(what string, err error) {
	text := ""
	if err != nil {
		text = err.Error()
	}
	if a.troubled[what] == text {
		return
	}
	a.troubled[what] = text
	if err != nil {
		a.o.Log("%s: %s", what, text)
	} else {
		a.o.Log("%s: works again", what)
	}
}

// Run goes on until ctx is over.
func (a *Agent) Run(ctx context.Context) error {
	a.o.Ready("READY=1")
	a.dispatch(ctx)
	next := func() time.Duration {
		now := a.now()
		return now.Truncate(every).Add(every).Sub(now)
	}
	timer := time.NewTimer(next())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return a.stop()
		case <-timer.C:
			a.tick(ctx)
			a.o.Ready("WATCHDOG=1")
			timer.Reset(next())
		case s := <-a.sent:
			a.delivered(ctx, s)
		case p := <-a.answered:
			for peer, ok := range p {
				a.peers[peer] = ok
			}
			a.done()
		case err := <-a.alive:
			a.calling = false
			if c := a.judge.Config; c != nil && c.Alive != nil {
				a.judge.Reached(a.now(), c.Alive.Channel, err)
			}
			a.done()
		}
	}
}

// done gives back the memory that TLS took, when nothing is on its way.
func (a *Agent) done() {
	if a.working--; a.working == 0 {
		if _, memory := a.o.Source.Own(); memory > 14<<20 {
			debug.FreeOSMemory()
		}
	}
}

func (a *Agent) stop() error {
	now := a.now()
	a.saved.Stopped = true
	a.describe(now)
	a.write(now, true)
	return errors.Join(a.fine.Close(), a.minutes.Close(), a.events.Close(), a.alerts.Close(), a.state.Close())
}

// tick is one look at the server.
func (a *Agent) tick(ctx context.Context) {
	now := a.now()
	a.clock(now)
	a.takeConfig(ctx, now)

	started := a.o.Source.Started()
	ran := a.o.Elapsed()
	r := a.o.Source.Read(now)
	at := now.Add(every/2).Unix() / 15 * 15
	if r.At.Sub(a.last.At) < every/3 || at == a.lastAt {
		return // just started: too short to say anything
	}
	s := system.Between(a.last, r, at, int(every/time.Second))
	killed := int(min(r.Kills-min(a.last.Kills, r.Kills), 1000))
	a.lastAt, a.last, a.lastRan = at, r, ran

	a.trouble("figures", a.fine.Add(store.Point{Sample: s, Mounts: system.Mounts(r.Disks)}))
	a.recent = append(a.recent, s)
	a.part = append(a.part, s)

	for _, f := range a.fills.add(at, r.Disks) {
		a.judge.Event(now, probe.Event{Kind: probe.EventFreed, Mount: f.mount, Bytes: f.bytes})
	}
	a.readHealth(now)
	in := judge.Input{
		Now: now, Sample: s, Disks: r.Disks, Memory: r.Memory, Pace: a.fills.pace(), Containers: make(map[string]judge.Seen, len(r.Containers)),
		Started: started, Killed: killed, Rebooted: a.rebooted, Peers: a.peers, Health: a.health,
	}
	for id, c := range r.Containers {
		in.Containers[id] = judge.Seen{Use: s.Containers[id], Inode: c.Inode, Kills: c.Kills}
	}
	a.judge.Tick(in)
	a.rebooted = false

	whole := at%minute == 0
	if whole {
		a.trouble("figures", a.minutes.Add(store.Point{Sample: average(a.part, at), Mounts: system.Mounts(r.Disks)}))
		a.part = nil
	}
	a.describe(now)
	a.write(now, whole)
	if whole {
		a.askPeers(ctx, now)
		a.sayAlive(ctx)
	}
	a.dispatch(ctx)
}

// clock notices that the clock was set, and puts the last reading where it
// would be by the new one.
func (a *Agent) clock(now time.Time) {
	was := now.Add(a.lastRan - a.o.Elapsed())
	d := was.Sub(a.last.At)
	seen := a.last.At
	a.last.At = was
	if d.Abs() < jump {
		return
	}
	from := seen.UTC().Truncate(time.Second)
	a.judge.Shift(d)
	a.fills.shift(d)
	for i := range a.used {
		a.used[i].at = a.used[i].at.Add(d)
	}
	a.judge.Event(now, probe.Event{Kind: probe.EventClock, From: &from})
	a.lastAt = 0
	a.part = nil
}

// average makes a minute of its quarters.
func average(list []probe.Sample, at int64) probe.Sample {
	last := list[len(list)-1]
	out := probe.Sample{At: at, Step: minute, Disks: last.Disks}
	n := float64(len(list))
	var mem, swap, read, write, in, sent float64
	type sum struct {
		cpu, mem float64
		n        int
		limit    int64
	}
	per := map[string]sum{}
	for _, s := range list {
		out.CPU += s.CPU / n
		out.CPUMax = max(out.CPUMax, s.CPU)
		out.Load += s.Load / n
		mem += float64(s.Memory) / n
		swap += float64(s.Swap) / n
		read += float64(s.Read) / n
		write += float64(s.Write) / n
		in += float64(s.NetIn) / n
		sent += float64(s.NetOut) / n
		for id, u := range s.Containers {
			p := per[id]
			p.cpu, p.mem, p.n, p.limit = p.cpu+u.CPU, p.mem+float64(u.Memory), p.n+1, u.Limit
			per[id] = p
		}
	}
	out.Memory, out.Swap = int64(mem), int64(swap)
	out.Read, out.Write, out.NetIn, out.NetOut = int64(read), int64(write), int64(in), int64(sent)
	if len(per) > 0 {
		out.Containers = make(map[string]probe.Use, len(per))
	}
	for id, p := range per {
		// CPU of the whole minute, memory while it was there.
		out.Containers[id] = probe.Use{CPU: p.cpu / n, Memory: int64(p.mem / float64(p.n)), Limit: p.limit}
	}
	return out
}

// describe brings the Head up to date.
func (a *Agent) describe(now time.Time) {
	h := &a.saved.Head
	h.Alive = now.UTC().Truncate(time.Second)
	h.Cores, h.Memory, h.Swap, h.Disks = a.last.Cores, a.last.Memory, a.last.Swap, a.last.Disks
	if !a.last.Boot.IsZero() {
		h.Boot = a.last.Boot.UTC()
	}
	h.Channels = a.channels()
	h.Health = a.health != nil

	cpu, memory := a.o.Source.Own()
	h.Own.Memory = memory
	if n := len(a.used); n == 0 || now.Sub(a.used[n-1].at) >= time.Minute-every/2 {
		a.used = append(a.used, spent{now, cpu})
		if len(a.used) > 61 {
			a.used = slices.Delete(a.used, 0, 1)
		}
	}
	if d := now.Sub(a.used[0].at); d >= every/2 {
		h.Own.CPU = float64(int(1e5*float64(cpu-a.used[0].cpu)/float64(d))) / 1e3
	}
	if h.Own.Disk == 0 || now.Minute() == 0 {
		h.Own.Disk = 0
		list, _ := os.ReadDir(a.o.Data)
		for _, f := range list {
			if st, err := f.Info(); err == nil {
				h.Own.Disk += st.Size()
			}
		}
	}
}

// write puts down what is new. The figures and the state go to the disk once
// a minute (all), what happened at once. For the time between there is the
// now file, in memory.
func (a *Agent) write(now time.Time, all bool) {
	w := now.Unix()
	put := func(r *store.Ring, x logged) {
		b, err := json.Marshal(x)
		if err == nil && len(b) > store.MaxRecord && x.Alert != nil {
			// Many channels with much to say: that they failed is enough.
			for i := range x.Alert.Told {
				x.Alert.Told[i].Error = x.Alert.Told[i].Error[:min(len(x.Alert.Told[i].Error), 20)]
			}
			b, err = json.Marshal(x)
		}
		if err == nil {
			err = r.Append(w, b)
		}
		if err != nil {
			a.trouble("events", err)
		}
	}
	events, alerts := a.judge.Events(), a.judge.Changed()
	for i := range events {
		put(a.events, logged{At: w, Event: &events[i]})
	}
	for i := range alerts {
		put(a.alerts, logged{At: w, Alert: &alerts[i]})
	}
	var errs []error
	if len(events) > 0 || len(alerts) > 0 || all {
		// Before the figures: who reads the figures of a minute has all that
		// happened in it.
		errs = append(errs, a.events.Flush(), a.alerts.Flush())
	}
	if all {
		errs = append(errs, a.fine.Flush(), a.minutes.Flush())
	}
	if len(alerts) > 0 || all {
		errs = append(errs, a.save())
	}
	err := errors.Join(errs...)
	if len(errs) > 0 {
		a.trouble("disk", err)
	}
	if a.o.Run == "" {
		return
	}
	// What is on the disk since the last minute stays here until the next
	// one, for a reader that comes between the two.
	if n := 8; len(a.recent) > n {
		a.recent = slices.Delete(a.recent, 0, len(a.recent)-n)
	}
	b, err := json.Marshal(current{Head: a.saved.Head, Fine: a.recent})
	if err == nil {
		err = store.WriteWhole(filepath.Join(a.o.Run, nowFile), b, 0o644, false)
	}
	a.trouble("run folder", err)
}

func (a *Agent) save() error {
	a.saved.Judge = a.judge.State
	a.saved.Fill = a.fills.kept
	b, err := json.Marshal(a.saved)
	if err != nil {
		return err
	}
	err = a.state.Write(b)
	if errors.Is(err, store.ErrTooLarge) {
		// What is open and told matters more than which containers there were.
		s := a.saved
		s.Judge.Lines, s.Judge.Looked = nil, false
		if b, err = json.Marshal(s); err == nil {
			err = a.state.Write(b)
		}
	}
	return err
}

// loadConfig takes up the Config of the last run.
func (a *Agent) loadConfig(now time.Time) {
	b, err := store.ReadPlain(filepath.Join(a.o.Data, configFile), probe.MaxSealed)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.trouble("settings", err)
		}
		a.saved.Sum = "" // the inbox may still have it
		return
	}
	c, err := probe.Open(a.o.Key, b)
	if err != nil {
		a.saved.Sum = ""
		a.saved.Made = time.Time{}
		a.saved.Head.ConfigError = "The settings on the server are for another key: " + err.Error() + "."
		return
	}
	a.useConfig(tidyConfig(c), now)
}

func (a *Agent) useConfig(c probe.Config, now time.Time) {
	a.saved.Made = c.Made
	a.saved.Head.Config, a.saved.Head.ConfigError = c.ID, ""
	a.judge.SetConfig(&c, now)
	a.test = nil
	if t := c.Test; t != nil && !t.At.Equal(a.saved.Tested) && now.Sub(t.At) <= testKept {
		if i := slices.IndexFunc(c.Channels, func(x send.Channel) bool { return x.ID == t.Channel }); i >= 0 {
			a.test = &c.Channels[i]
		}
	}
	for peer := range a.peers {
		if !slices.ContainsFunc(c.Peers, func(p probe.Peer) bool { return p.Host == peer }) {
			delete(a.peers, peer)
			delete(a.asked, peer)
		}
	}
}

// takeConfig looks into the inbox. The folder belongs to another user, so
// nothing in it is trusted before it opens with our key, and even then it is
// only settings.
func (a *Agent) takeConfig(ctx context.Context, now time.Time) {
	st, err := os.Lstat(a.o.Inbox)
	if err != nil {
		return
	}
	if a.inbox != nil && a.saved.Sum != "" && os.SameFile(st, a.inbox) && st.ModTime().Equal(a.inbox.ModTime()) && st.Size() == a.inbox.Size() {
		return
	}
	b, err := store.ReadPlain(a.o.Inbox, probe.MaxSealed)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.refuse("The file in the inbox cannot be read.")
		}
		return
	}
	a.inbox = st
	h := sha256.Sum256(b)
	if sum := hex.EncodeToString(h[:]); sum == a.saved.Sum {
		return
	} else {
		a.saved.Sum = sum
	}
	c, err := probe.Open(a.o.Key, b)
	if err != nil {
		a.refuse(strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + ".")
		return
	}
	// An older one is a copy that somebody kept. But a clock that was wrong
	// once must not lock everything out for ever.
	if c.Made.Before(a.saved.Made) && a.saved.Made.Before(now.Add(time.Hour)) {
		a.refuse("These settings are older than those in use.")
		return
	}
	old := a.judge.Config
	c = tidyConfig(c)
	a.trouble("settings", store.WriteWhole(filepath.Join(a.o.Data, configFile), b, 0o600, true))
	a.useConfig(c, now)
	a.o.Log("new settings: %d rules, %d channels", len(c.Rules), len(c.Channels))
	a.forget(ctx, old, &c)
}

func (a *Agent) refuse(why string) {
	a.saved.Head.ConfigError = why
	a.trouble("settings", errors.New(why))
}

const (
	maxRules    = 200
	maxChannels = 50
	maxPeers    = 50
	maxSnoozes  = 1000
	maxText     = 128
)

// tidyConfig leaves out what makes no sense, and keeps the rest in bounds.
func tidyConfig(c probe.Config) probe.Config {
	plain := func(s string) string {
		s = strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f || r == '\u2028' || r == '\u2029' {
				return -1
			}
			return r
		}, strings.ToValidUTF8(s, ""))
		if len(s) > maxText {
			s = strings.ToValidUTF8(s[:maxText], "")
		}
		return s
	}
	id := func(s string) bool { return s != "" && s == plain(s) && !strings.Contains(s, "|") }
	c.Host = plain(c.Host)
	c.Rules = slices.DeleteFunc(c.Rules[:min(len(c.Rules), maxRules)], func(r probe.Rule) bool { return !id(r.ID) })
	for i := range c.Rules {
		r := &c.Rules[i]
		r.Value = min(max(r.Value, 0), 1e6)
		r.Minutes = min(max(r.Minutes, 0), 7*24*60)
		r.Days = min(max(r.Days, 0), 3650)
	}
	c.Channels = slices.DeleteFunc(c.Channels[:min(len(c.Channels), maxChannels)], func(x send.Channel) bool { return !id(x.ID) })
	c.Peers = slices.DeleteFunc(c.Peers[:min(len(c.Peers), maxPeers)], func(p probe.Peer) bool { return !id(p.Host) || p.Address == "" })
	c.Snoozes = c.Snoozes[:min(len(c.Snoozes), maxSnoozes)]
	names := make(map[string]string, len(c.Names))
	for k, n := range c.Names {
		if len(k) >= 12 && len(names) < 2*store.MaxContainers*4 {
			names[k[:12]] = plain(n)
		}
	}
	c.Names = names
	return c
}

// healthy is what the health part writes.
type healthy struct {
	At         time.Time               `json:"at"`
	Containers map[string]judge.Health `json:"containers"`
}

func (a *Agent) readHealth(now time.Time) {
	a.health = nil
	b, err := store.ReadPlain(a.o.Health, 1<<20)
	if err != nil {
		return
	}
	var h healthy
	if json.Unmarshal(b, &h) != nil || h.Containers == nil || now.Sub(h.At).Abs() > 3*time.Minute {
		return
	}
	for id, c := range h.Containers {
		if len(c.Name) > maxText {
			c.Name = c.Name[:maxText]
			h.Containers[id] = c
		}
	}
	a.health = h.Containers
}

// ---- the network

const (
	sendLimit = 25 * time.Second
	testLimit = 20 * time.Second // the user waits for it
	testKept  = 10 * time.Minute // an older one is not wanted any more
	dialLimit = 5 * time.Second
	atOnce    = 4
)

// dispatch sends what is due, one message at a time to each channel.
func (a *Agent) dispatch(ctx context.Context) {
	now := a.now()
	if a.test != nil && !a.busy[a.test.ID] && a.trying == "" {
		a.sendTest(ctx, now)
	}
	for _, m := range a.judge.Due(now) {
		if !a.busy[m.Channel.ID] && len(a.busy) < atOnce {
			a.send(ctx, sentMessage{m: m}, sendLimit)
		}
	}
}

func (a *Agent) send(ctx context.Context, s sentMessage, limit time.Duration) {
	a.busy[s.m.Channel.ID] = true
	a.working++
	go func() {
		call, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		s.err = a.o.Send(call, s.m.Channel, s.m.Message)
		select {
		case a.sent <- s:
		case <-ctx.Done():
			// Too late for this run: it is sent again, with the same ID.
		}
	}()
}

// sendTest sends the Config's Test. That it was sent is written down before:
// rather none than two, as the user can ask again.
func (a *Agent) sendTest(ctx context.Context, now time.Time) {
	c, to := a.judge.Config, *a.test
	a.test = nil
	if now.Sub(c.Test.At) > testKept {
		return
	}
	a.saved.Tested = c.Test.At
	a.trouble("disk", a.save())
	a.trying = to.ID
	a.saved.Head.Channels = a.channels()
	a.send(ctx, sentMessage{test: true, m: judge.Message{Channel: to, Message: send.Message{
		ID: "test " + c.Host + " " + c.Test.At.UTC().Format(time.RFC3339Nano), Tone: send.OK, Host: c.Host,
		Title: "This is a test", Body: "Alerts from this server arrive here.", At: now,
	}}}, testLimit)
}

// channels is how each channel did. While a test is on its way to one, there
// is no error there: ferrybox would take an older one for the test's.
func (a *Agent) channels() map[string]probe.ChannelState {
	out := maps.Clone(a.judge.Channels)
	hide := func(id string) {
		if state, ok := out[id]; ok {
			state.Error = ""
			out[id] = state
		}
	}
	hide(a.trying)
	if a.test != nil {
		hide(a.test.ID)
	}
	return out
}

func (a *Agent) delivered(ctx context.Context, s sentMessage) {
	now := a.now()
	delete(a.busy, s.m.Channel.ID)
	if s.test {
		a.trying = ""
		a.judge.Tried(now, s.m.Channel.ID, s.err)
	} else {
		wait := time.Duration(0)
		if a.o.RetryAfter != nil && s.err != nil {
			wait = a.o.RetryAfter(s.err)
		}
		a.judge.Done(now, s.m, s.err, wait)
	}
	a.trouble("channel "+s.m.Channel.Kind, s.err)
	a.saved.Head.Channels = a.channels()
	a.write(now, false)
	a.done()
	a.dispatch(ctx)
}

// askPeers looks whether the other servers' ssh ports answer: every two
// minutes while they do, as each look is a line in their logs, and every
// minute when one does not.
func (a *Agent) askPeers(ctx context.Context, now time.Time) {
	c := a.judge.Config
	if c == nil || !slices.ContainsFunc(c.Rules, func(r probe.Rule) bool { return r.Kind == probe.RulePeer }) {
		return
	}
	var ask []probe.Peer
	for _, p := range c.Peers {
		if ok, known := a.peers[p.Host]; known && ok && now.Before(a.asked[p.Host]) {
			continue
		}
		a.asked[p.Host] = now.Add(2*time.Minute - every)
		ask = append(ask, p)
	}
	if len(ask) == 0 {
		return
	}
	a.working++
	go func() {
		out := map[string]bool{}
		type answer struct {
			host string
			ok   bool
		}
		got := make(chan answer)
		slots := make(chan struct{}, 8)
		for _, p := range ask {
			go func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				ctx, cancel := context.WithTimeout(ctx, dialLimit)
				defer cancel()
				got <- answer{p.Host, a.o.Dial(ctx, p.Address) == nil}
			}()
		}
		for range ask {
			x := <-got
			out[x.host] = x.ok
		}
		select {
		case a.answered <- out:
		case <-ctx.Done():
		}
	}()
}

// Dial is Options.Dial for real.
func Dial(ctx context.Context, address string) error {
	c, err := new(net.Dialer).DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return c.Close()
}

func aliveChannel(c *probe.Config) (send.Channel, bool) {
	if c == nil || c.Alive == nil {
		return send.Channel{}, false
	}
	i := slices.IndexFunc(c.Channels, func(x send.Channel) bool { return x.ID == c.Alive.Channel })
	if i < 0 {
		return send.Channel{}, false
	}
	return c.Channels[i], true
}

func (a *Agent) sayAlive(ctx context.Context) {
	c := a.judge.Config
	to, ok := aliveChannel(c)
	if !ok || a.calling {
		return
	}
	name, after := c.Alive.Name, time.Duration(max(c.Alive.After, 2*minute))*time.Second
	m := send.Message{
		ID: "silent|" + name, Key: "silent|" + name, Tone: send.Bad, Urgent: true, Host: c.Host, Title: "The server is silent",
		Body: fmt.Sprintf("No sign of life for %d min: it is off, has no network, or its probe does not run.", int(after.Minutes())),
	}
	a.calling = true
	a.working++
	go func() {
		ctx, cancel := context.WithTimeout(ctx, sendLimit)
		defer cancel()
		err := a.o.Alive(ctx, to, name, after, m)
		select {
		case a.alive <- err:
		case <-ctx.Done():
			if context.Cause(ctx) == context.DeadlineExceeded {
				a.alive <- err
			}
		}
	}()
}

// forget ends the watch of the settings before, if these have another or none.
func (a *Agent) forget(ctx context.Context, old, now *probe.Config) {
	was, ok := aliveChannel(old)
	if !ok {
		return
	}
	if is, ok := aliveChannel(now); ok && is.URL == was.URL && old.Alive.Name == now.Alive.Name {
		return
	}
	name := old.Alive.Name
	go func() {
		for range 3 {
			call, cancel := context.WithTimeout(ctx, sendLimit)
			err := a.o.Forget(call, was, name)
			cancel()
			if err == nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
}
