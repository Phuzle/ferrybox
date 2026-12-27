package alerts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe"
)

// Kinds of rules that this computer works by. The others are probe.Rule….
const (
	RuleDown   = "down"   // a host does not answer for Minutes
	RuleBackup = "backup" // a backup fails or is late
	RuleDocker = "docker" // an alert of Docker's that docker's own settings tell
)

const (
	byServer = "server"
	byMac    = "mac"

	mostRules = 100
)

// Rule says when to tell, and where.
type Rule struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	By   string `json:"by"` // who works by it: server (its probe), mac (this computer)
	// Value is percent, or how often.
	Value   float64 `json:"value,omitempty"`
	Minutes int     `json:"minutes,omitempty"`
	Days    int     `json:"days,omitempty"`
	Hosts   Hosts   `json:"hosts"`
	// Channels it tells in. Desktop is one for a rule by this computer: it is
	// the same switch as the kind's in the settings of notifications.
	Channels []string `json:"channels"`
	Urgent   bool     `json:"urgent"` // in quiet hours too
	On       bool     `json:"on"`
	// Last is when it last told. It is not kept here.
	Last *Last `json:"last,omitempty"`
}

type Last struct {
	At   time.Time `json:"at"`
	Host string    `json:"host,omitempty"`
}

// Hosts are the ones a rule is about: "all", or a list. "" is this computer.
type Hosts struct {
	All   bool
	Names []string
}

func (h Hosts) MarshalJSON() ([]byte, error) {
	if h.All {
		return []byte(`"all"`), nil
	}
	if h.Names == nil {
		return []byte(`[]`), nil
	}
	return json.Marshal(h.Names)
}

func (h *Hosts) UnmarshalJSON(b []byte) error {
	*h = Hosts{}
	if string(b) == `"all"` {
		h.All = true
		return nil
	}
	return json.Unmarshal(b, &h.Names)
}

func (h Hosts) has(host string) bool { return h.All || slices.Contains(h.Names, host) }

// notices are the kinds of notifications of a rule by this computer.
var notices = map[string][]notify.Kind{
	RuleDown:   {notify.HostDown},
	RuleBackup: {notify.SyncBackupFailed, notify.SyncBackupLate, notify.SyncTestFailed},
	RuleDocker: {notify.DockerAlert},
}

// serverKinds are those that a probe works by, with what each takes.
var serverKinds = map[string]struct{ value, minutes, days bool }{
	probe.RuleDisk:      {value: true, minutes: true},
	probe.RuleDiskSoon:  {days: true},
	probe.RuleMemory:    {value: true, minutes: true},
	probe.RuleCPU:       {value: true, minutes: true},
	probe.RuleOOM:       {},
	probe.RuleRestart:   {},
	probe.RuleContainer: {value: true, minutes: true},
	probe.RuleHealth:    {},
}

func defaultRules() []Rule {
	all, none := Hosts{All: true}, []string{}
	mac := []string{Desktop}
	return []Rule{
		{ID: "disk", Kind: probe.RuleDisk, Value: 85, Minutes: 10, Urgent: true, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "disk_soon", Kind: probe.RuleDiskSoon, Days: 14, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "oom", Kind: probe.RuleOOM, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "memory", Kind: probe.RuleMemory, Value: 92, Minutes: 10, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "cpu", Kind: probe.RuleCPU, Value: 90, Minutes: 30, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "restart", Kind: probe.RuleRestart, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "container", Kind: probe.RuleContainer, Value: 3, Minutes: 10, Urgent: true, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "health", Kind: probe.RuleHealth, By: byServer, Hosts: all, Channels: none, On: true},
		{ID: "down", Kind: RuleDown, Minutes: 5, Urgent: true, By: byMac, Hosts: all, Channels: mac, On: true},
		{ID: "backup", Kind: RuleBackup, By: byMac, Hosts: all, Channels: mac, On: true},
		{ID: "docker", Kind: RuleDocker, By: byMac, Hosts: all, Channels: mac, On: true},
	}
}

// check puts r right, or says what is wrong with it.
func (s *Service) check(r *Rule) error {
	takes, server := serverKinds[r.Kind]
	r.By = byMac
	switch {
	case server:
		r.By = byServer
	case r.Kind == RuleDown:
		takes.minutes = true
	case r.Kind == RuleBackup, r.Kind == RuleDocker:
	default:
		return bad("There is no kind of rule %q.", clean(r.Kind, 40))
	}
	most := 99.0
	if r.Kind == probe.RuleContainer {
		most = 100
	}
	switch {
	case takes.value && (r.Value < 1 || r.Value > most):
		return bad("The figure is from 1 to %.0f.", most)
	case takes.minutes && (r.Minutes < 1 || r.Minutes > 24*60):
		return bad("The time is from 1 minute to a day.")
	case takes.days && (r.Days < 1 || r.Days > 365):
		return bad("The time is from 1 day to 365.")
	case !r.Hosts.All && len(r.Hosts.Names) > 500:
		return bad("That is too many hosts.")
	}
	if !takes.value {
		r.Value = 0
	}
	if !takes.minutes {
		r.Minutes = 0
	}
	if !takes.days {
		r.Days = 0
	}
	if r.Kind == RuleBackup {
		r.Hosts = Hosts{All: true}
	}
	for _, h := range r.Hosts.Names {
		if len(h) > 255 || clean(h, 255) != h {
			return bad("That is not the name of a host.")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []string{}
	for _, id := range r.Channels {
		switch {
		case slices.Contains(list, id), id == Desktop && server: // those are shown there anyway
		case id != Desktop && s.channel(id) == nil:
			return bad("There is no channel %q.", clean(id, 60))
		default:
			list = append(list, id)
		}
	}
	r.Channels, r.Last = list, nil
	return nil
}

// rulesFor are the rules of a kind that are on and about host.
func (s *Service) rulesFor(kind, host string) []Rule {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Rule
	for _, r := range s.rules {
		if r.On && r.Kind == kind && r.Hosts.has(host) {
			out = append(out, r)
		}
	}
	return out
}

// alerting are the kinds of notifications that are shown on the desktop.
func (s *Service) alerting(ctx context.Context) map[notify.Kind]bool {
	out := map[notify.Kind]bool{}
	if s.Notify == nil {
		return out
	}
	list, err := s.Notify.Prefs(ctx)
	if err != nil {
		return out
	}
	for _, p := range list {
		out[p.Kind] = p.Mode == notify.Alert
	}
	return out
}

// desktopOf says whether a rule of this computer is told on the desktop.
func desktopOf(kind string, on map[notify.Kind]bool) bool {
	return slices.ContainsFunc(notices[kind], func(k notify.Kind) bool { return on[k] })
}

// ruleList are the rules as others see them.
func (s *Service) ruleList(ctx context.Context) ([]Rule, error) {
	last := map[string]*Last{}
	rows, err := s.db.QueryContext(ctx, `SELECT rule, host, MAX(at) FROM alerts GROUP BY rule`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rule, host string
		var at int64
		if err := rows.Scan(&rule, &host, &at); err != nil {
			return nil, err
		}
		last[rule] = &Last{At: ofMS(at), Host: host}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if s.Docker != nil {
		var l *Last
		for _, p := range s.Docker.AllAlerts(ctx, time.Time{}, 1) {
			for _, a := range append(p.Open, p.Ended...) {
				if l == nil || a.At.After(l.At) {
					l = &Last{At: a.At, Host: p.At}
				}
			}
		}
		last["docker"] = l
	}
	on := s.alerting(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Rule{}
	for _, r := range s.rules {
		out = append(out, asShown(r, on))
		out[len(out)-1].Last = last[r.ID]
	}
	return out, nil
}

// asShown has Desktop in the channels as the settings of notifications say.
func asShown(r Rule, on map[notify.Kind]bool) Rule {
	r.Channels = slices.Clone(r.Channels)
	if r.By == byMac && r.On {
		r.Channels = slices.DeleteFunc(r.Channels, func(id string) bool { return id == Desktop })
		if desktopOf(r.Kind, on) {
			r.Channels = append(r.Channels, Desktop)
		}
	}
	if r.Channels == nil {
		r.Channels = []string{}
	}
	return r
}

// saveRule adds r, or with an ID changes that one.
func (s *Service) saveRule(ctx context.Context, r Rule) (Rule, error) {
	if err := s.check(&r); err != nil {
		return r, err
	}
	s.edit.Lock()
	defer s.edit.Unlock()
	s.mu.Lock()
	i := slices.IndexFunc(s.rules, func(o Rule) bool { return o.ID == r.ID })
	many := len(s.rules)
	s.mu.Unlock()
	switch {
	case r.ID == "" && many >= mostRules:
		return r, bad("ferrybox keeps at most %d rules.", mostRules)
	case r.ID == "":
		r.ID = r.Kind + "-" + strings.ToLower(rand.Text()[:8])
	case i < 0:
		return r, noSuch("rule")
	}
	if err := put(ctx, s.db, "alert_rules", r.ID, r); err != nil {
		return r, err
	}
	s.mu.Lock()
	was := Rule{Kind: r.Kind}
	if i >= 0 {
		was = s.rules[i]
		s.rules = slices.Clone(s.rules)
		s.rules[i] = r
	} else {
		s.rules = append(slices.Clip(s.rules), r)
	}
	s.mu.Unlock()
	if was.Kind != r.Kind {
		s.setDesktop(ctx, was.Kind, false, "")
	}
	s.setDesktop(ctx, r.Kind, r.On && slices.Contains(r.Channels, Desktop), r.ID)
	s.touched()
	return asShown(r, s.alerting(ctx)), nil
}

func (s *Service) removeRule(ctx context.Context, id string) error {
	s.edit.Lock()
	defer s.edit.Unlock()
	s.mu.Lock()
	i := slices.IndexFunc(s.rules, func(o Rule) bool { return o.ID == id })
	var was Rule
	if i >= 0 {
		was = s.rules[i]
	}
	s.mu.Unlock()
	if i < 0 {
		return noSuch("rule")
	}
	if err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = ?`, id)
		_, err2 := tx.ExecContext(ctx, `DELETE FROM alert_snoozes WHERE rule = ?`, id)
		return errors.Join(err, err2)
	}); err != nil {
		return err
	}
	s.mu.Lock()
	s.rules = slices.Delete(slices.Clone(s.rules), i, i+1)
	s.mu.Unlock()
	s.setDesktop(ctx, was.Kind, false, "")
	s.touched()
	return nil
}

// setDesktop has the notifications of a rule's kind on the desktop or not.
// They stay there while another rule of the kind is on. one is the rule that
// was saved.
func (s *Service) setDesktop(ctx context.Context, kind string, on bool, one string) {
	if s.Notify == nil || len(notices[kind]) == 0 {
		return
	}
	now := s.alerting(ctx)
	if on == desktopOf(kind, now) {
		return
	}
	if !on {
		s.mu.Lock()
		other := slices.ContainsFunc(s.rules, func(r Rule) bool { return r.Kind == kind && r.On && r.ID != one })
		saved := slices.ContainsFunc(s.rules, func(r Rule) bool { return r.ID == one && r.On })
		s.mu.Unlock()
		if other && !saved {
			return
		}
	}
	modes := map[notify.Kind]notify.Mode{}
	for _, k := range notices[kind] {
		switch {
		case on:
			modes[k] = notify.Alert
		case now[k]:
			modes[k] = notify.InApp
		}
	}
	if err := s.Notify.SetPrefs(ctx, modes); err != nil {
		s.log.Warn("alerts: the settings of notifications are not saved", "err", err)
	}
}

// touched is after a change of rules, channels or settings. No server works
// by them until it was seen with a Config from after this.
func (s *Service) touched() {
	s.mu.Lock()
	s.edition++
	for _, h := range s.heads {
		h.built = ""
	}
	s.mu.Unlock()
	s.kick(0, 1, 2)
	s.visitAll()
	s.changed()
}

// ---- quiet hours

// dockerQuiet reads the quiet hours of Docker's settings; nil when they were
// never on.
func dockerQuiet(value string) *Quiet {
	var v struct {
		Quiet *docker.QuietHours `json:"quiet"`
	}
	if json.Unmarshal([]byte(value), &v) != nil || v.Quiet == nil || !v.Quiet.On {
		return nil
	}
	return &Quiet{On: true, From: v.Quiet.From, To: v.Quiet.To}
}

func clockMinutes(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), err == nil && len(s) == 5
}

// at says whether t is in the quiet hours. They go by what a clock on the
// wall shows, so a night with a change of the clock is just longer or
// shorter.
func (q Quiet) at(t time.Time) bool {
	from, ok1 := clockMinutes(q.From)
	to, ok2 := clockMinutes(q.To)
	if !q.On || !ok1 || !ok2 {
		return false
	}
	t = t.Local()
	now := t.Hour()*60 + t.Minute()
	if from < to {
		return now >= from && now < to
	}
	return now >= from || now < to // over midnight
}

func (q Quiet) check() error {
	from, ok1 := clockMinutes(q.From)
	to, ok2 := clockMinutes(q.To)
	switch {
	case !ok1 || !ok2:
		return bad("Quiet hours are from and to a time like 22:00.")
	case q.On && from == to:
		return bad("Quiet hours cannot begin and end at the same time.")
	}
	return nil
}

func (s *Service) quiet() Quiet {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set.Quiet
}

// offsets are the hours from UTC of loc: the one that holds at now, and the
// next changes. They stay the same until the clock is changed the next time.
func offsets(loc *time.Location, now time.Time) []probe.Offset {
	at := func(t time.Time) int { _, n := t.In(loc).Zone(); return n }
	// change is when the clock is changed between a and b.
	change := func(a, b time.Time) time.Time {
		for b.Sub(a) > time.Second {
			if mid := a.Add(b.Sub(a) / 2).Truncate(time.Second); at(mid) == at(a) {
				a = mid
			} else {
				b = mid
			}
		}
		return b.UTC()
	}
	now = now.Truncate(time.Second)
	const step = 24 * time.Hour
	day := now.UTC().Truncate(step)
	out := []probe.Offset{{Seconds: at(now)}}
	for t := now; t.After(day.Add(-400 * step)); t = t.Add(-step) {
		if at(t.Add(-step)) != at(t) {
			out[0] = probe.Offset{At: change(t.Add(-step), t), Seconds: at(t)}
			break
		}
	}
	for t := now; t.Before(day.Add(550*step)) && len(out) < 3; t = t.Add(step) {
		if at(t.Add(step)) != at(t) {
			out = append(out, probe.Offset{At: change(t, t.Add(step)), Seconds: at(t.Add(step))})
		}
	}
	return out
}
