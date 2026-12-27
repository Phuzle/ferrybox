package alerts

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

// Sources: what an alert's id begins with.
const (
	sourceProbe   = "probe"
	sourceDocker  = "docker"
	sourceHost    = "host"
	sourceBackup  = "backup"
	sourceChannel = "channel"
)

func idOf(source, about string, at time.Time) string {
	return source + ":" + about + ":" + strconv.FormatInt(at.UnixMilli(), 10)
}

const (
	// checkGap is a time without checks after which nobody can say how long
	// a host was down.
	checkGap = 20 * time.Minute
	// endsSoon is how long before the end of a key the user hears of it.
	endsSoon = 14 * 24 * time.Hour
)

// hostState is a host by its last checks.
type hostState struct {
	state  string // history's; what the last check that could say it says
	since  time.Time
	last   time.Time
	sure   bool // the last check could say it
	reason string
}

// HostChecks takes the results of a round, as history.HostRecorder. It does
// not wait.
func (s *Service) HostChecks(at time.Time, checks []history.HostCheck) {
	if !s.started.Load() {
		return
	}
	at = at.Round(0)
	s.mu.Lock()
	// When several hosts go silent together and nothing else answers, it is
	// this computer's network.
	went := 0
	for _, c := range checks {
		if h := s.hosts[c.Host]; c.Silent && h != nil && h.state != history.HostDown {
			went++
		}
	}
	next := map[string]*hostState{}
	for _, c := range checks {
		h := s.hosts[c.Host]
		if h == nil {
			h = &hostState{}
		}
		if at.Sub(h.last) > checkGap && h.state == history.HostDown {
			h = &hostState{}
		}
		state := c.State
		if c.Silent && (went > 1 || h.last.IsZero()) {
			state = history.HostUnknown
		}
		n := *h
		if n.sure = state != history.HostUnknown; n.sure {
			if state == history.HostSlow {
				state = history.HostUp
			}
			if state != n.state {
				n.since = at
			}
			n.state, n.last, n.reason = state, at, clean(c.Reason, 200)
		}
		next[c.Host] = &n
	}
	s.hosts, s.round = next, true
	s.mu.Unlock()
	s.kick(0)
}

// down is why a host needs a look.
type down struct {
	since time.Time
	// seen is until when that is known for sure.
	seen        time.Time
	kind        string // down, stopped, silent
	title, body string
}

// downs are the hosts that need a look, and those that are well.
func (s *Service) downs(now time.Time) (bad map[string]down, well map[string]bool, known map[string]bool) {
	list, _ := s.servers()
	s.mu.Lock()
	defer s.mu.Unlock()
	bad, well, known = map[string]down{}, map[string]bool{}, map[string]bool{}
	for name, h := range s.hosts {
		known[name] = true
		switch {
		case !h.sure:
		case h.state == history.HostDown:
			body := cmp.Or(h.reason, "Nothing answers at its ssh port")
			bad[name] = down{since: h.since, seen: h.last, kind: "down", title: "Does not answer", body: sentence(body)}
		case h.state == history.HostUp:
			well[name] = true
		}
	}
	// first is since when something is so; zero when it is not.
	first := func(key string, is bool) time.Time {
		if !is {
			delete(s.since, key)
		} else if s.since[key].IsZero() {
			s.since[key] = now
		}
		return s.since[key]
	}
	for _, h := range list {
		known[h.Host] = true
		_, isDown := bad[h.Host]
		own := s.hosts[h.Host]
		// One behind another server cannot be checked from here, but ssh
		// says whether it gets there.
		unreached := first("ssh "+h.Host, h.On && h.Unreached && !isDown && !well[h.Host] && (own == nil || !own.sure))
		stopped := first("probe "+h.Host, h.On && h.Stopped)
		quiet, silent := s.silences[h.Host]
		switch {
		case isDown:
			if h.On {
				d := bad[h.Host]
				d.body += " If the server runs, its probe goes on measuring."
				bad[h.Host] = d
			}
			continue
		case !unreached.IsZero():
			bad[h.Host] = down{since: unreached, seen: now, kind: "down", title: "Does not answer", body: "ssh does not get there. If the server runs, its probe goes on measuring."}
		case !stopped.IsZero():
			bad[h.Host] = down{since: stopped, seen: now, kind: "stopped", title: "Is not measured any more", body: "The server answers, but its probe does not run. Until it does, nobody hears of a full disk or a container that is gone."}
		case h.On && silent && h.Answers:
			bad[h.Host] = down{since: quiet, seen: now, kind: "silent", title: "Relay does not hear from it", body: "This computer reaches the server, but its probe does not reach Relay. Its alerts may not arrive."}
		case h.On && h.Answers && own == nil:
			well[h.Host] = true
		}
		if _, is := bad[h.Host]; is {
			delete(well, h.Host)
		}
	}
	return bad, well, known
}

func sentence(s string) string {
	if s == "" || strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

// look finds what began and what is over, of what this computer sees.
func (s *Service) look(ctx context.Context, now time.Time) error {
	s.work.Lock()
	defer s.work.Unlock()
	now = now.Round(0)
	errs := []error{s.snoozesOver(ctx, now), s.lookHosts(ctx, now), s.lookBackups(ctx, now), s.lookChannels(ctx, now), s.lookServers(ctx, now)}
	if s.Docker != nil {
		s.shareQuiet(ctx)
	}
	if now.Sub(s.tidied) > time.Hour {
		s.tidied = now
		errs = append(errs, s.tidy(ctx, now))
	}
	return errors.Join(errs...)
}

func (s *Service) lookHosts(ctx context.Context, now time.Time) error {
	s.mu.Lock()
	round := s.round
	s.mu.Unlock()
	_, monitored := s.servers()
	if !round && !monitored {
		return nil
	}
	open, err := s.items(ctx, `WHERE source = ? AND ended IS NULL`, sourceHost)
	if err != nil {
		return err
	}
	bad, well, known := s.downs(now)
	was := map[string]*item{}
	var errs []error
	for _, a := range open {
		was[a.host] = a
		switch d, is := bad[a.host]; {
		case is:
			if a.more.Unknown || a.kind != d.kind || a.title != d.title || a.body != d.body {
				a.more.Unknown, a.kind, a.title, a.body = false, d.kind, d.title, d.body
				errs = append(errs, s.keep(ctx, a))
			}
		case well[a.host]:
			title := "Answers again"
			if a.kind == "stopped" {
				title = "Is measured again"
			} else if a.kind == "silent" {
				title = "Relay hears from it again"
			}
			errs = append(errs, s.end(ctx, a, now, title, true))
		case !known[a.host] && round && monitored:
			errs = append(errs, s.end(ctx, a, now, "", false)) // it was removed
		case !a.more.Unknown && (known[a.host] || round):
			a.more.Unknown = true
			errs = append(errs, s.keep(ctx, a))
		}
	}
	on := s.alerting(ctx)
	for _, host := range sorted(bad) {
		d, a := bad[host], was[host]
		ask := false
		for _, r := range s.rulesFor(RuleDown, host) {
			wait := time.Duration(r.Minutes) * time.Minute
			due := d.since.Add(wait)
			if now.Before(due) {
				continue
			}
			if d.seen.Before(due.Add(-10 * time.Second)) {
				ask = true // only one check so far
				continue
			}
			if a == nil {
				a = &item{id: idOf(sourceHost, host, d.since), source: sourceHost, host: host, rule: r.ID, kind: d.kind, tone: send.Bad, urgent: r.Urgent, title: d.title, body: d.body, at: d.since, changed: now}
				errs = append(errs, s.keep(ctx, a))
				if d.kind == "down" && on[notify.HostDown] {
					errs = append(errs, s.told(ctx, a.id, Desktop, "begin", now, "", false))
				} else if d.kind != "down" {
					errs = append(errs, s.desktop(ctx, a, r.Urgent, now))
				}
				s.changed()
			}
			if d.kind == "silent" {
				// Relay has told it already.
				if c := s.relay(); c != nil && slices.Contains(r.Channels, c.ID) {
					errs = append(errs, s.told(ctx, a.id, c.ID, "begin", d.since, "", true))
				}
			}
			errs = append(errs, s.enqueue(ctx, a, r, due, now))
		}
		if ask && s.CheckHosts != nil {
			s.mu.Lock()
			again := now.Sub(s.asked[host]) > time.Minute
			if again {
				s.asked[host] = now
			}
			s.mu.Unlock()
			if again {
				s.CheckHosts()
			}
		}
	}
	return errors.Join(errs...)
}

// lookBackups ends the alerts of backups that are not set up any more.
func (s *Service) lookBackups(ctx context.Context, now time.Time) error {
	open, err := s.items(ctx, `WHERE source = ? AND ended IS NULL`, sourceBackup)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range open {
		app, job, ok := strings.Cut(a.about, "/")
		if s.HasJob != nil && ok {
			if has, err := s.HasJob(ctx, app, job); err == nil && !has {
				// It may only not be known yet.
				s.mu.Lock()
				gone := s.since["job "+a.about]
				if gone.IsZero() {
					s.since["job "+a.about] = now
				}
				s.mu.Unlock()
				if !gone.IsZero() && now.Sub(gone) > 2*time.Minute {
					errs = append(errs, s.end(ctx, a, now, "", false))
				}
				continue
			}
			s.mu.Lock()
			delete(s.since, "job "+a.about)
			s.mu.Unlock()
		}
		for _, r := range s.rulesFor(RuleBackup, "") {
			errs = append(errs, s.enqueue(ctx, a, r, a.at, now))
		}
	}
	return errors.Join(errs...)
}

// lookChannels tells of a channel that takes nothing, and of a key that ends
// soon: in the other channels, and here.
func (s *Service) lookChannels(ctx context.Context, now time.Time) error {
	list, err := s.channelList(ctx)
	if err != nil {
		return err
	}
	open, err := s.items(ctx, `WHERE source = ? AND ended IS NULL`, sourceChannel)
	if err != nil {
		return err
	}
	was := map[string]*item{}
	for _, a := range open {
		was[a.kind+" "+a.about] = a
	}
	var errs []error
	others := func(id string, itself bool) (out []string) {
		for _, c := range list {
			if c.Kind != Desktop && c.Failed == nil && (c.ID != id || itself) {
				out = append(out, c.ID)
			}
		}
		return out
	}
	begin := func(c Channel, kind, tone string, at time.Time, title, body string, to []string) {
		a := was[kind+" "+c.ID]
		delete(was, kind+" "+c.ID)
		if a != nil {
			if a.title != title || a.body != body {
				a.title, a.body = title, body
				errs = append(errs, s.keep(ctx, a))
			}
			return
		}
		a = &item{id: idOf(sourceChannel, c.ID+"-"+kind, at), source: sourceChannel, kind: kind, about: c.ID, tone: tone, title: title, body: body, at: at, changed: now, more: kept{Link: "/alerts/channels"}}
		errs = append(errs, s.keep(ctx, a), s.desktop(ctx, a, false, now), s.enqueue(ctx, a, Rule{Channels: to}, now, now))
		s.changed()
	}
	for _, c := range list {
		if f := c.Failed; f != nil {
			begin(c, "failed", send.Bad, f.Since, c.Name+" takes no messages", sentence(f.Why)+" "+f.Fix, others(c.ID, false))
		}
		if c.Ends != nil && c.Ends.Sub(now) < endsSoon {
			body := "After that, nothing arrives there. Connect Relay again, and choose a key without an end."
			title := c.Name + "'s key ends on " + c.Ends.Local().Format("2 January")
			tone := send.Warn
			if !c.Ends.After(now) {
				title, body, tone = c.Name+"'s key has ended", "Nothing arrives there any more. Connect Relay again.", send.Bad
			}
			begin(c, "ends", tone, c.Ends.Add(-endsSoon), title, body, others(c.ID, true))
		}
	}
	for _, a := range was {
		title := "Messages arrive again"
		if a.kind == "ends" {
			title = "" // a new key: nothing to tell
		}
		errs = append(errs, s.end(ctx, a, now, title, title != ""))
	}
	return errors.Join(errs...)
}

// lookServers ends the alerts of servers that are not monitored any more, and
// has those visited again that just got a new Config.
func (s *Service) lookServers(ctx context.Context, now time.Time) error {
	list, ok := s.servers()
	if !ok {
		return nil
	}
	on := map[string]bool{}
	for _, h := range list {
		on[h.Host] = h.On
	}
	open, err := s.items(ctx, `WHERE source = ? AND ended IS NULL`, sourceProbe)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range open {
		if !on[a.host] {
			errs = append(errs, s.end(ctx, a, now, "", false))
		}
	}
	var again []string
	s.mu.Lock()
	for host, h := range s.heads {
		if !on[host] {
			delete(s.heads, host)
			delete(s.silences, host)
			continue
		}
		if age := now.Sub(h.builtAt); h.built != "" && h.head.Config != h.built && !h.revisited && age > 20*time.Second && age < 10*time.Minute {
			h.revisited = true
			again = append(again, host)
		}
	}
	s.mu.Unlock()
	for _, host := range again {
		s.visit(host)
	}
	return errors.Join(errs...)
}

// snoozesOver has what still goes on told again once its snooze is over. A
// probe does that itself.
func (s *Service) snoozesOver(ctx context.Context, now time.Time) error {
	open, err := s.items(ctx, `WHERE source IN (?, ?) AND ended IS NULL AND EXISTS (SELECT 1 FROM alert_snoozes AS z
		WHERE z.host = alerts.host AND z.rule = alerts.rule AND z.about = alerts.about AND z.until != 0 AND z.until <= ?)`, sourceHost, sourceBackup, ms(now))
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range open {
		a.more.Again++
		errs = append(errs, s.keep(ctx, a))
	}
	if errors.Join(errs...) != nil {
		return errors.Join(errs...)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM alert_snoozes WHERE until != 0 AND until <= ?`, ms(now))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.visitAll() // the snooze is not in their Config any more
		s.changed()
	}
	return nil
}

// shareQuiet gives every Docker the quiet hours of all.
func (s *Service) shareQuiet(ctx context.Context) {
	q := s.quiet()
	for at, has := range s.Docker.QuietAt() {
		if (Quiet{has.On, has.From, has.To}) == q {
			continue
		}
		if err := s.Docker.SetQuiet(ctx, at, docker.QuietHours{On: q.On, From: q.From, To: q.To}); err != nil {
			s.log.Warn("alerts: Docker's quiet hours are not saved", "server", at, "err", err)
		}
	}
}

// DockerQuiet takes over quiet hours that the user changed for Docker.
func (s *Service) DockerQuiet(q docker.QuietHours) {
	if !s.started.Load() {
		return
	}
	next := Quiet{q.On, q.From, q.To}
	if next == s.quiet() {
		return
	}
	if err := s.setQuiet(s.ctx, next); err != nil {
		s.log.Warn("alerts: the quiet hours are not saved", "err", err)
	}
}

// setQuiet saves the quiet hours. It waits for no Docker.
func (s *Service) setQuiet(ctx context.Context, q Quiet) error {
	return s.setSettings(ctx, func(set *settings) { set.Quiet = q })
}

func (s *Service) setSettings(ctx context.Context, do func(*settings)) error {
	s.edit.Lock()
	defer s.edit.Unlock()
	s.mu.Lock()
	set := s.set
	s.mu.Unlock()
	do(&set)
	if err := saveSettings(ctx, s.db, set); err != nil {
		return err
	}
	s.mu.Lock()
	s.set = set
	s.mu.Unlock()
	s.touched()
	return nil
}

// ---- what probes say

// Heard takes what a visit to a server brought. Times are by this computer's
// clock. It comes after every visit that got an answer, before the Config is
// asked for.
func (s *Service) Heard(host string, at time.Time, head probe.Head, list []probe.Alert, names map[string]string) {
	if !s.started.Load() {
		return
	}
	s.mu.Lock()
	h := s.heads[host]
	if h == nil {
		h = &heard{}
		s.heads[host] = h
	}
	h.head, h.at = head, at
	if names != nil {
		h.names = names
	}
	taken := h.built != "" && head.Config == h.built
	s.mu.Unlock()
	if err := s.takeAlerts(s.ctx, host, at, list, taken); err != nil {
		s.log.Warn("alerts: a server's alerts are not saved", "server", host, "err", err)
	}
	s.kick(0, 2)
	if len(list) > 0 {
		s.changed()
	}
}

func (s *Service) takeAlerts(ctx context.Context, host string, at time.Time, list []probe.Alert, taken bool) error {
	s.work.Lock()
	defer s.work.Unlock()
	var errs []error
	type news struct {
		a     *item
		ended bool
	}
	var tell []news
	for _, p := range list {
		if p.ID == "" || len(p.ID) > 300 {
			continue
		}
		id := sourceProbe + ":" + host + ":" + clean(p.ID, 300)
		was, err := s.one(ctx, id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if was != nil && !p.Changed.Round(time.Millisecond).After(was.changed) {
			continue
		}
		a := &item{id: id, source: sourceProbe, host: host, rule: clean(p.Rule, 80), kind: clean(p.Kind, 40), tone: toneOf(p), urgent: p.Urgent,
			title: clean(p.Title, 200), body: clean(p.Body, 1500), at: p.At.UTC(), changed: p.Changed.UTC().Round(time.Millisecond)}
		a.more = kept{Container: clean(p.Container, 255), Mount: clean(p.Mount, 255), Peer: clean(p.Peer, 255), Quiet: p.Quiet}
		a.about = cmp.Or(a.more.Container, a.more.Mount, a.more.Peer)
		if len(p.Told) > 50 {
			p.Told = p.Told[:50]
		}
		for _, t := range p.Told {
			a.more.Told = append(a.more.Told, probe.Told{Channel: clean(t.Channel, 80), At: t.At, Error: clean(t.Error, 200)})
		}
		if p.Ended != nil {
			a.ended = p.Ended.UTC()
		}
		if a.changed.IsZero() {
			a.changed = at.UTC()
		}
		if err := s.keep(ctx, a); err != nil {
			errs = append(errs, err)
			continue
		}
		switch {
		case was == nil:
			tell = append(tell, news{a, false})
		case was.open() && !a.open():
			tell = append(tell, news{a, true})
		}
	}
	if taken {
		// An alert whose rule is gone is not ended by the probe that had it.
		open, err := s.items(ctx, `WHERE source = ? AND host = ? AND ended IS NULL`, sourceProbe, host)
		errs = append(errs, err)
		s.mu.Lock()
		rules := slices.Clone(s.rules)
		s.mu.Unlock()
		for _, a := range open {
			if a.kind != probe.RulePeer && !slices.ContainsFunc(rules, func(r Rule) bool { return r.ID == a.rule && r.On && r.Hosts.has(host) }) {
				errs = append(errs, s.end(ctx, a, at, "", false))
			}
		}
	}
	// Docker's that are the same are not told on the desktop a second time.
	errs = append(errs, s.merge(ctx))
	same, err := s.sames(ctx)
	errs = append(errs, err)
	twice := map[string]bool{}
	for _, id := range same {
		twice[id] = true
	}
	now := s.now()
	for _, n := range tell {
		switch {
		case n.ended:
			errs = append(errs, s.desktopOver(ctx, n.a, "", now))
		case !twice[n.a.id] && same[n.a.id] == "":
			errs = append(errs, s.desktop(ctx, n.a, n.a.urgent, now))
		}
	}
	return errors.Join(errs...)
}

// toneOf: what is urgent or stopped something is bad, a forecast is not.
func toneOf(p probe.Alert) string {
	if p.Urgent || p.Kind == probe.RuleOOM || p.Kind == probe.RuleContainer || p.Kind == probe.RuleHealth || p.Kind == probe.RulePeer {
		return send.Bad
	}
	return send.Warn
}

// ---- one voice

// probeKind is the kind of a probe's rule that sees the same as a kind of
// Docker's alert.
var probeKind = map[string]string{
	docker.AlertOOM: probe.RuleOOM, docker.AlertCrashLoop: probe.RuleContainer, docker.AlertHealth: probe.RuleHealth,
	docker.AlertDisk: probe.RuleDisk, docker.AlertLowMemory: probe.RuleMemory,
}

// near is how far apart two sources may see the same.
const near = 15 * time.Minute

func overlap(at, ended, at2, ended2 time.Time) bool {
	return (ended2.IsZero() || !at.After(ended2.Add(near))) && (ended.IsZero() || !at2.After(ended.Add(near)))
}

func dockerID(at string, id int64) string {
	return sourceDocker + ":" + at + ":" + strconv.FormatInt(id, 10)
}

// merge finds the alerts that two sources made of one thing: Docker's and
// the probe's on a server, and a host that does not answer as another server
// sees it.
func (s *Service) merge(ctx context.Context) error {
	recent := `ended IS NULL OR ended > ?`
	since := ms(s.now().Add(-7 * 24 * time.Hour))
	probes, err := s.items(ctx, `WHERE source = ? AND (`+recent+`) ORDER BY at`, sourceProbe, since)
	if err != nil || len(probes) == 0 {
		return err
	}
	same, err := s.sames(ctx)
	if err != nil {
		return err
	}
	hosts, err := s.items(ctx, `WHERE source = ? AND (`+recent+`)`, sourceHost, since)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range probes {
		if p.kind != probe.RulePeer || same[p.id] != "" {
			continue
		}
		for _, h := range hosts {
			if h.host == p.about && overlap(p.at, p.ended, h.at, h.ended) {
				errs = append(errs, s.same(ctx, p.id, h.id))
				break
			}
		}
	}
	if s.Docker == nil {
		return errors.Join(errs...)
	}
	for _, d := range s.Docker.AllAlerts(ctx, time.Time{}, 100) {
		if d.At == "" {
			continue
		}
		for _, a := range append(slices.Clone(d.Open), d.Ended...) {
			id := dockerID(d.At, a.ID)
			if same[id] != "" {
				continue
			}
			if p := matching(probes, d.At, a); p != nil {
				errs = append(errs, s.same(ctx, id, p.id))
			}
		}
	}
	return errors.Join(errs...)
}

func matching(probes []*item, at string, a docker.Alert) *item {
	kind := probeKind[a.Kind]
	var end time.Time
	if a.Ended != nil {
		end = *a.Ended
	}
	for _, p := range probes {
		if kind != "" && p.host == at && p.kind == kind && p.more.Container == a.Container && overlap(a.At, end, p.at, p.ended) {
			return p
		}
	}
	return nil
}

// probeTells says whether the probe of a server tells such an alert of
// Docker's itself.
func (s *Service) probeTells(host, kind string) bool {
	rule := probeKind[kind]
	list, _ := s.servers()
	if rule == "" || !slices.ContainsFunc(list, func(h Server) bool { return h.Host == host && h.On && !h.Stopped && !h.Old && !h.Left }) {
		return false
	}
	s.mu.Lock()
	h := s.heads[host]
	works := h != nil && h.head.Config != "" && (rule != probe.RuleHealth || h.head.Health)
	s.mu.Unlock()
	return works && slices.ContainsFunc(s.rulesFor(rule, host), func(r Rule) bool { return len(r.Channels) > 0 })
}

// ---- what other parts of ferrybox notify of

// Hook is notify.Service's: what Docker and the backups tell comes through
// there. It says whether the notification is to be shown.
func (s *Service) Hook(ctx context.Context, e notify.Event) (bool, func()) {
	if !s.started.Load() {
		return true, nil
	}
	do := func(f func(ctx context.Context, e notify.Event) error) func() {
		return func() {
			s.work.Lock()
			err := f(ctx, e)
			s.work.Unlock()
			if err != nil {
				s.log.Warn("alerts: this was not sent to the channels", "kind", e.Kind, "err", err)
			}
			s.kick(0, 1)
			s.changed()
		}
	}
	switch e.Kind {
	case notify.DockerAlert, notify.DockerRecovered:
		at, id, ok := dockerKey(e.Key)
		if !ok || s.Docker == nil {
			return true, nil
		}
		show, f := s.hearDocker(ctx, e, at, id)
		if f == nil {
			return show, nil
		}
		return show, do(f)
	case notify.SyncBackupFailed, notify.SyncBackupLate:
		return true, do(s.backupFailed)
	case notify.SyncBackupRecovered:
		return true, do(s.backupWorks)
	case notify.SyncTestFailed:
		if e.Severity == notify.Error {
			return true, do(s.testFailed)
		}
	}
	return true, nil
}

// dockerKey reads "docker-alert:12@host".
func dockerKey(key string) (at, id string, ok bool) {
	rest, ok := strings.CutPrefix(key, "docker-alert:")
	if !ok {
		return "", "", false
	}
	id, at, _ = strings.Cut(rest, "@")
	_, err := strconv.ParseInt(id, 10, 64)
	return at, id, err == nil
}

func (s *Service) hearDocker(ctx context.Context, e notify.Event, at, id string) (bool, func(context.Context, notify.Event) error) {
	d, err := s.Docker.OneAlert(ctx, at, id)
	if err != nil {
		return true, nil
	}
	key := sourceDocker + ":" + at + ":" + id
	same, _ := s.sames(ctx)
	if e.Kind == notify.DockerRecovered {
		if same[key] != "" {
			return false, nil
		}
		// In quiet hours it waits; for what is never told it is not sent.
		if e.NoAlert && !s.quiet().at(s.now()) {
			return true, nil
		}
		return true, func(ctx context.Context, e notify.Event) error {
			return s.over(ctx, key, send.Message{Host: at, Title: hereTitle(e.Title, at), Body: e.Body})
		}
	}
	if e.Quiet {
		// It is back, and nobody is told: only that it is over is not to be
		// sent any more.
		return same[key] == "", func(ctx context.Context, _ notify.Event) error {
			_, err := s.db.ExecContext(ctx, `DELETE FROM alert_out WHERE alert = ? AND what = 'end'`, key)
			return err
		}
	}
	if at != "" && s.probeTells(at, d.Kind) {
		if same[key] != "" {
			return false, nil
		}
		if probes, err := s.items(ctx, `WHERE source = ? AND host = ? AND (ended IS NULL OR ended > ?)`, sourceProbe, at, ms(s.now().Add(-24*time.Hour))); err == nil {
			if p := matching(probes, at, d.Alert); p != nil {
				s.work.Lock()
				defer s.work.Unlock()
				_ = s.same(ctx, key, p.id)
				return false, nil
			}
		}
		// The probe tells it, and is asked what it says.
		s.visit(at)
		return true, nil
	}
	return true, func(ctx context.Context, e notify.Event) error {
		now := s.now()
		// Docker tells one again only after a snooze.
		what := "begin"
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT what) FROM (SELECT what FROM alert_told WHERE alert = ? AND channel != ? UNION SELECT what FROM alert_out WHERE alert = ?) WHERE what != 'end'`, key, Desktop, key).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			what = "again" + strconv.Itoa(n)
			// It may have been over in between, and will be again.
			if _, err := s.db.ExecContext(ctx, `DELETE FROM alert_told WHERE alert = ? AND what = 'end'`, key); err != nil {
				return err
			}
		}
		m := send.Message{ID: key + " " + what, Tone: d.Tone, Urgent: d.Urgent, Host: at, Title: hereTitle(e.Title, at), Body: e.Body, At: d.At, Key: key}
		var errs []error
		if s.alerting(ctx)[notify.DockerAlert] && !e.NoAlert {
			errs = append(errs, s.told(ctx, key, Desktop, "begin", now, "", false))
		}
		for _, r := range s.rulesFor(RuleDocker, at) {
			for _, c := range r.Channels {
				// Docker's own alerts look at the quiet hours themselves.
				errs = append(errs, s.queue(ctx, key, c, what, m, true, now))
			}
		}
		return errors.Join(errs...)
	}
}

// hereTitle is a title without the server's name, which a message has
// already.
func hereTitle(title, at string) string {
	if at == "" {
		return title
	}
	return strings.TrimSuffix(title, " on "+at)
}

func backupLink(about string) string {
	app, _, _ := strings.Cut(about, "/")
	return "/sync/apps/" + url.PathEscape(app)
}

func (s *Service) backupFailed(ctx context.Context, e notify.Event) error {
	about, ok := strings.CutPrefix(e.Key, "sync:")
	if !ok {
		return nil
	}
	open, err := s.items(ctx, `WHERE source = ? AND about = ? AND ended IS NULL`, sourceBackup, about)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if len(open) > 0 {
		a := open[0]
		a.title, a.body = e.Title, e.Body
		return s.keep(ctx, a)
	}
	rules := s.rulesFor(RuleBackup, "")
	a := &item{id: idOf(sourceBackup, about, now), source: sourceBackup, rule: "backup", kind: RuleBackup, about: about, tone: send.Bad, title: e.Title, body: e.Body, at: now, changed: now, more: kept{Link: backupLink(about)}}
	if len(rules) > 0 {
		a.rule, a.urgent = rules[0].ID, rules[0].Urgent
	}
	errs := []error{s.keep(ctx, a)}
	if s.alerting(ctx)[e.Kind] {
		errs = append(errs, s.told(ctx, a.id, Desktop, "begin", now, "", false))
	}
	for _, r := range rules {
		errs = append(errs, s.enqueue(ctx, a, r, now, now))
	}
	return errors.Join(errs...)
}

func (s *Service) backupWorks(ctx context.Context, e notify.Event) error {
	open, err := s.items(ctx, `WHERE source = ? AND about = ? AND ended IS NULL`, sourceBackup, strings.TrimPrefix(e.Key, "sync:"))
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range open {
		errs = append(errs, s.end(ctx, a, s.now().UTC(), e.Title, true))
	}
	return errors.Join(errs...)
}

// testFailed: a test that failed is over at once, and stays in the list.
func (s *Service) testFailed(ctx context.Context, e notify.Event) error {
	now := s.now().UTC()
	about := strings.TrimPrefix(e.Key, "sync-test:")
	a := &item{id: idOf(sourceBackup, "test-"+about, now), source: sourceBackup, rule: "backup", kind: "test", about: about, tone: send.Bad, title: e.Title, body: e.Body, at: now, ended: now, changed: now, more: kept{Link: cmp.Or(e.Link, backupLink(about))}}
	rules := s.rulesFor(RuleBackup, "")
	if len(rules) > 0 {
		a.rule, a.urgent = rules[0].ID, rules[0].Urgent
	}
	errs := []error{s.keep(ctx, a)}
	if s.alerting(ctx)[e.Kind] {
		errs = append(errs, s.told(ctx, a.id, Desktop, "begin", now, "", false))
	}
	for _, r := range rules {
		errs = append(errs, s.enqueue(ctx, a, r, now, now))
	}
	return errors.Join(errs...)
}

// ---- beginning and ending

// end is the end of a. title says so to those who heard of the beginning;
// without tell nobody hears of it.
func (s *Service) end(ctx context.Context, a *item, at time.Time, title string, tell bool) error {
	at = at.UTC()
	a.ended, a.more.Unknown = at, false
	if a.ended.Before(a.at) {
		a.ended = a.at
	}
	if err := s.keep(ctx, a); err != nil {
		return err
	}
	s.changed()
	if !tell {
		_, err := s.db.ExecContext(ctx, `DELETE FROM alert_out WHERE alert = ?`, a.id)
		if s.Notify != nil && (a.source == sourceProbe || a.source == sourceChannel || a.kind != "down") {
			err = errors.Join(err, s.Notify.DismissKey(ctx, deskKey(a.id)))
		}
		return err
	}
	m := send.Message{Host: a.host, Title: title, Body: "It lasted " + long(a.ended.Sub(a.at)) + "."}
	err := s.over(ctx, a.id, m)
	if a.source == sourceChannel || a.source == sourceHost && a.kind != "down" {
		err = errors.Join(err, s.desktopOver(ctx, a, title, s.now()))
	}
	return err
}

// over has everybody who heard of the beginning hear of the end. What was
// not sent yet is not sent any more.
func (s *Service) over(ctx context.Context, id string, m send.Message) error {
	now := s.now()
	m.ID, m.Key, m.Tone, m.At = id+" end", id, send.OK, now.UTC()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM alert_out WHERE alert = ? AND what != 'end'`, id); err != nil {
			return err
		}
		raw, err := messageJSON(m)
		if err != nil {
			return err
		}
		// Relay itself says that a server that it told of is back.
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO alert_out (alert, channel, what, message, urgent, made, first, due, tries)
			SELECT DISTINCT alert, channel, 'end', ?, 0, ?, 0, ?, 0 FROM alert_told AS t WHERE alert = ? AND channel != ? AND what != 'end' AND error = '' AND relay = 0
				AND NOT EXISTS (SELECT 1 FROM alert_told WHERE alert = t.alert AND channel = t.channel AND (what = 'end' OR relay = 1))`,
			raw, ms(now), ms(now), id, Desktop)
		return err
	})
}

func deskKey(id string) string { return "alert:" + id }

// alertLink is the page of an alert. notify.Page takes no colon.
func alertLink(id string) string {
	return "/alerts/" + strings.ReplaceAll(url.PathEscape(id), ":", "%3A")
}

// desktop shows a here.
func (s *Service) desktop(ctx context.Context, a *item, urgent bool, now time.Time) error {
	if s.Notify == nil {
		return nil
	}
	e := notify.Event{Kind: notify.ServerAlert, Severity: notify.Warning, Title: withHost(a.host, a.title), Body: a.body, Link: alertLink(a.id), Key: deskKey(a.id)}
	if a.tone == send.Bad {
		e.Severity = notify.Error
	}
	if a.source == sourceChannel {
		e.Link = "/alerts/channels"
	}
	snoozed, err := s.snoozes(ctx, now)
	if err != nil {
		return err
	}
	_, held := snoozed[a.snoozeKey()]
	// What is over already is in the list.
	e.NoAlert = held || !a.open() || s.quiet().at(now) && !urgent
	if err := s.Notify.Post(ctx, e); err != nil {
		return err
	}
	if !e.NoAlert && s.alerting(ctx)[notify.ServerAlert] {
		return s.told(ctx, a.id, Desktop, "begin", now, "", false)
	}
	return nil
}

func (s *Service) desktopOver(ctx context.Context, a *item, title string, now time.Time) error {
	if s.Notify == nil {
		return nil
	}
	if title == "" {
		title = "Over: " + a.title
	}
	return s.Notify.Post(ctx, notify.Event{Kind: notify.ServerRecovered, Severity: notify.Success, Title: withHost(a.host, title), Body: "It lasted " + long(a.ended.Sub(a.at)) + ".",
		Link: alertLink(a.id), Key: deskKey(a.id), NoAlert: s.quiet().at(now)})
}

func withHost(host, title string) string {
	if host == "" {
		return title
	}
	return host + ": " + title
}

// long is a time for people.
func long(d time.Duration) string {
	many := func(n int, what string) string {
		if n == 1 {
			return "1 " + what
		}
		return fmt.Sprintf("%d %ss", n, what)
	}
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < 2*time.Hour:
		return many(int(d.Minutes()), "minute")
	case d < 48*time.Hour:
		return many(int(d.Hours()), "hour")
	}
	return many(int(d.Hours()/24), "day")
}

// Renamed is for a host that has another name in the ssh settings: its
// alerts, snoozes and rules go on under the new one. Relay makes it a key of
// its own again.
func (s *Service) Renamed(from, to string) {
	if !s.started.Load() || from == to {
		return
	}
	s.edit.Lock()
	defer s.edit.Unlock()
	s.mu.Lock()
	rules := slices.Clone(s.rules)
	s.mu.Unlock()
	was, now := sourceProbe+":"+from+":", sourceProbe+":"+to+":"
	s.work.Lock()
	err := s.inTx(s.ctx, func(tx *sql.Tx) error {
		var errs []error
		do := func(q string, args ...any) {
			_, err := tx.ExecContext(s.ctx, q, args...)
			errs = append(errs, err)
		}
		for _, c := range [][2]string{{"alerts", "id"}, {"alert_told", "alert"}, {"alert_out", "alert"}, {"alert_same", "id"}} {
			do(`UPDATE OR REPLACE `+c[0]+` SET `+c[1]+` = ? || substr(`+c[1]+`, length(?) + 1) WHERE substr(`+c[1]+`, 1, length(?)) = ?`, now, was, was, was)
		}
		do(`UPDATE alerts SET host = ? WHERE host = ? AND source = ?`, to, from, sourceProbe)
		do(`UPDATE OR REPLACE alert_snoozes SET host = ? WHERE host = ?`, to, from)
		for i := range rules {
			if n := slices.Index(rules[i].Hosts.Names, from); n >= 0 {
				rules[i].Hosts.Names = slices.Clone(rules[i].Hosts.Names)
				rules[i].Hosts.Names[n] = to
				errs = append(errs, put(s.ctx, tx, "alert_rules", rules[i].ID, rules[i]))
			}
		}
		return errors.Join(errs...)
	})
	s.work.Unlock()
	if err != nil {
		s.log.Warn("alerts: a renamed host is not followed", "from", from, "to", to, "err", err)
		return
	}
	s.mu.Lock()
	s.rules = rules
	delete(s.heads, from)
	s.mu.Unlock()
	s.touched()
}
