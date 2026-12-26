package alerts

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

// Alert is one thing that is wrong, or was, wherever it was noticed.
type Alert struct {
	// ID begins with its source: probe, docker, host, backup, channel.
	ID     string     `json:"id"`
	Tone   string     `json:"tone"` // bad, warn
	Urgent bool       `json:"urgent"`
	Where  string     `json:"where"` // the host; "" is this computer
	Title  string     `json:"title"`
	Body   string     `json:"body"`
	At     time.Time  `json:"at"`
	Ended  *time.Time `json:"ended"`
	Told   []Told     `json:"told"`
	By     string     `json:"by"` // who noticed it: server, mac
	Kind   string     `json:"kind"`
	Host   string     `json:"host"`
	// Container it is about, if it is about one.
	Container string `json:"container,omitempty"`
	// Metric is what to show a chart of: disk, memory, cpu.
	Metric  string  `json:"metric,omitempty"`
	Fix     *Fix    `json:"fix"`
	Snoozed *Snooze `json:"snoozed"`
	// Waiting: nobody can say now whether it goes on.
	Waiting bool `json:"waiting,omitempty"`
}

// Told is a channel that was told. Error is why it was not.
type Told struct {
	Channel string     `json:"channel"`
	At      *time.Time `json:"at"`
	Error   string     `json:"error,omitempty"`
}

type Fix struct {
	Label string `json:"label"`
	Href  string `json:"href"`
}

type Snooze struct {
	Until  *time.Time `json:"until,omitempty"`
	Always bool       `json:"always,omitempty"`
}

// List is the body of GET /v1/alerts.
type List struct {
	Open       []Alert `json:"open"`
	Ended      []Alert `json:"ended"` // the newest first
	EndedTotal int     `json:"ended_total"`
}

// Detail is the body of GET /v1/alerts/{id}.
type Detail struct {
	Alert
	Todo  []string `json:"todo"`
	Chart *Chart   `json:"chart"`
}

// Chart is what GET /v1/monitor/{host}/history shows of it.
type Chart struct {
	Metric    string `json:"metric"`
	Host      string `json:"host"`
	Container string `json:"container,omitempty"`
}

const endedShown = 50

// view is all that is asked once for a list.
type view struct {
	told    map[string][]Told
	snoozed map[snoozeKey]time.Time
	answers map[string]bool // monitored servers
	peers   map[string][]string
}

func (s *Service) viewOf(ctx context.Context) (*view, error) {
	v := &view{told: map[string][]Told{}, answers: map[string]bool{}, peers: map[string][]string{}}
	var err error
	if v.snoozed, err = s.snoozes(ctx, s.now()); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT alert, channel, at, error FROM alert_told WHERE what != 'end' ORDER BY at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var t Told
		var at int64
		if err := rows.Scan(&id, &t.Channel, &at, &t.Error); err != nil {
			return nil, err
		}
		t.At = ptr(ofMS(at))
		v.told[id] = addTold(v.told[id], t)
	}
	list, _ := s.servers()
	for _, h := range list {
		v.answers[h.Host] = h.Answers
	}
	return v, rows.Err()
}

// addTold has each channel once, with its last word; that it arrived counts
// more than that it did not.
func addTold(list []Told, t Told) []Told {
	i := slices.IndexFunc(list, func(o Told) bool { return o.Channel == t.Channel })
	switch {
	case i < 0:
		return append(list, t)
	case t.Error == "" || list[i].Error != "":
		list[i] = t
	}
	return list
}

func (v *view) snooze(k snoozeKey, open bool) *Snooze {
	until, ok := v.snoozed[k]
	switch {
	case !ok || !open && !until.IsZero():
		return nil
	case until.IsZero():
		return &Snooze{Always: true}
	}
	return &Snooze{Until: ptr(until)}
}

func (v *view) item(a *item) Alert {
	o := Alert{ID: a.id, Tone: a.tone, Urgent: a.urgent, Where: a.host, Host: a.host, Title: a.title, Body: a.body, At: a.at.UTC(), Ended: ptr(a.ended), Told: slices.Clone(v.told[a.id]), By: byMac, Kind: a.kind,
		Container: a.more.Container, Snoozed: v.snooze(a.snoozeKey(), a.open()), Waiting: a.open() && a.more.Unknown}
	host := "/ssh/hosts/" + url.PathEscape(a.host)
	switch a.source {
	case sourceProbe:
		o.By = byServer
		for _, t := range a.more.Told {
			if t.At != nil || t.Error != "" {
				o.Told = addTold(o.Told, Told{Channel: t.Channel, At: t.At, Error: t.Error})
			}
		}
		o.Waiting = a.open() && !v.answers[a.host]
		switch a.kind {
		case probe.RuleDisk, probe.RuleDiskSoon:
			o.Metric = "disk"
		case probe.RuleMemory, probe.RuleOOM:
			o.Metric = "memory"
		case probe.RuleCPU:
			o.Metric = "cpu"
		}
		o.Fix = &Fix{"See its usage", host + "?tab=usage"}
		if a.kind == probe.RulePeer {
			o.Fix = &Fix{"Open " + a.about, "/ssh/hosts/" + url.PathEscape(a.about)}
		}
	case sourceHost:
		o.Fix = &Fix{"Open the host", host}
		if a.kind == "stopped" {
			o.Fix.Href += "?tab=usage"
		}
	case sourceBackup:
		o.Fix = &Fix{"Open the backup", a.more.Link}
	case sourceChannel:
		o.Fix = &Fix{"See the channels", a.more.Link}
	}
	if o.Told == nil {
		o.Told = []Told{}
	}
	if !a.open() {
		o.Fix = nil
	}
	return o
}

func placeLink(link, host string) string {
	if host == "" {
		return link
	}
	return link + "?at=" + url.QueryEscape(host)
}

func (v *view) docker(host string, a docker.Alert) Alert {
	o := Alert{ID: dockerID(host, a.ID), Tone: a.Tone, Urgent: a.Urgent, Where: host, Host: host, Title: a.Title, Body: a.Body, At: a.At, Ended: a.Ended, By: byMac, Kind: a.Kind, Container: a.Container, Waiting: a.Waiting}
	o.Told = append([]Told{}, v.told[o.ID]...)
	if a.Snoozed != nil {
		o.Snoozed = &Snooze{Until: a.Snoozed.Until, Always: a.Snoozed.Always}
	}
	switch a.Kind {
	case docker.AlertOOM, docker.AlertLowMemory:
		o.Metric = "memory"
	case docker.AlertDisk:
		o.Metric = "disk"
	case docker.AlertBusy:
		o.Metric = "cpu"
	}
	if f := a.Fix; f != nil {
		o.Fix = dockerFix(f, host)
	}
	return o
}

func dockerFix(f *docker.AlertFix, host string) *Fix {
	c := placeLink("/docker/containers/"+url.PathEscape(f.Container), host)
	switch f.Do {
	case docker.FixLimits:
		return &Fix{"Change its limits", c}
	case docker.FixRestart:
		return &Fix{"Restart it", c}
	case docker.FixLogs:
		return &Fix{"See its log", c}
	case docker.FixCleanup:
		return &Fix{"See what can be freed", placeLink("/docker/cleanup", host)}
	case docker.FixRules:
		return &Fix{"See the automation", placeLink("/docker/rules", host)}
	}
	return &Fix{"See how Docker is", placeLink("/docker/overview", host)}
}

// list is one list of all: what goes on, the worst first, and what was over
// before then.
func (s *Service) list(ctx context.Context, before time.Time) (List, error) {
	s.work.Lock()
	err := s.merge(ctx)
	s.work.Unlock()
	if err != nil {
		return List{}, err
	}
	out := List{Open: []Alert{}, Ended: []Alert{}}
	v, err := s.viewOf(ctx)
	if err != nil {
		return out, err
	}
	same, err := s.sames(ctx)
	if err != nil {
		return out, err
	}
	most := before
	if before.IsZero() {
		most = s.now().AddDate(1, 0, 0) // a server's clock may be ahead
	}
	open, err := s.items(ctx, `WHERE ended IS NULL`)
	if err != nil {
		return out, err
	}
	// More than are shown, as some are shown as others.
	ended, err := s.items(ctx, `WHERE ended < ? AND id NOT IN (SELECT other FROM alert_same) ORDER BY ended DESC, id DESC LIMIT ?`, ms(most), endedShown)
	if err != nil {
		return out, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alerts WHERE ended IS NOT NULL AND id NOT IN (SELECT other FROM alert_same)`).Scan(&out.EndedTotal); err != nil {
		return out, err
	}
	at := map[string]int{}
	for _, a := range open {
		if same[a.id] == "" {
			out.Open = append(out.Open, v.item(a))
			at[a.id] = len(out.Open) - 1
		}
	}
	for _, a := range ended {
		out.Ended = append(out.Ended, v.item(a))
	}
	// Whom another server told that this one does not answer.
	for _, a := range open {
		if i, ok := at[same[a.id]]; ok {
			for _, t := range v.item(a).Told {
				out.Open[i].Told = addTold(out.Open[i].Told, t)
			}
		}
	}
	if s.Docker != nil {
		for _, p := range s.Docker.AllAlerts(ctx, before, endedShown) {
			for _, a := range p.Open {
				if same[dockerID(p.At, a.ID)] == "" {
					out.Open = append(out.Open, v.docker(p.At, a))
				}
			}
			for _, a := range p.Ended {
				if same[dockerID(p.At, a.ID)] == "" {
					out.Ended = append(out.Ended, v.docker(p.At, a))
				}
			}
			out.EndedTotal += p.EndedTotal
			for other := range same {
				if strings.HasPrefix(other, sourceDocker+":"+p.At+":") && !slices.ContainsFunc(p.Open, func(a docker.Alert) bool { return dockerID(p.At, a.ID) == other }) {
					out.EndedTotal--
				}
			}
		}
	}
	rank := func(a Alert) int {
		switch {
		case a.Waiting:
			return 3
		case a.Urgent:
			return 0
		case a.Tone == send.Bad:
			return 1
		}
		return 2
	}
	slices.SortFunc(out.Open, func(a, b Alert) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), b.At.Compare(a.At), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(out.Ended, func(a, b Alert) int { return cmp.Or(b.Ended.Compare(*a.Ended), cmp.Compare(a.ID, b.ID)) })
	if len(out.Ended) > endedShown {
		// None is left out: the next page begins before the last one here,
		// so that one goes with all that ended with it.
		last := out.Ended[endedShown-1].Ended
		n := endedShown
		for n < len(out.Ended) && out.Ended[n].Ended.Equal(*last) {
			n++
		}
		out.Ended = out.Ended[:n]
	}
	out.EndedTotal = max(out.EndedTotal, len(out.Ended))
	return out, nil
}

// dockerPart takes an id of Docker's apart.
func dockerPart(id string) (host, n string, ok bool) {
	rest, ok := strings.CutPrefix(id, sourceDocker+":")
	i := strings.LastIndexByte(rest, ':')
	if !ok || i < 0 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

func dockerErr(err error) error {
	if status, r, ok := docker.AlertRefusal(err); ok {
		if status == 404 {
			return noAlert()
		}
		return refuse(status, r.Code, "%s", r.Error)
	}
	return err
}

func noAlert() error {
	return refuse(404, "not_found", "This alert is not here any more. ferrybox keeps them for a year.")
}

func (s *Service) detail(ctx context.Context, id string) (Detail, error) {
	same, err := s.sames(ctx)
	if err != nil {
		return Detail{}, err
	}
	if to := same[id]; to != "" {
		id = to
	}
	v, err := s.viewOf(ctx)
	if err != nil {
		return Detail{}, err
	}
	if host, n, ok := dockerPart(id); ok {
		if s.Docker == nil {
			return Detail{}, noAlert()
		}
		a, err := s.Docker.OneAlert(ctx, host, n)
		if err != nil {
			return Detail{}, dockerErr(err)
		}
		d := Detail{Alert: v.docker(host, a.Alert), Todo: []string{}}
		for _, t := range a.Todo {
			d.Todo = append(d.Todo, sentence(t.Text))
		}
		return d, nil
	}
	a, err := s.one(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	if a == nil {
		return Detail{}, noAlert()
	}
	d := Detail{Alert: v.item(a), Todo: []string{}}
	if a.open() {
		d.Todo = todo(a)
	}
	if a.source == sourceProbe && d.Metric != "" {
		d.Chart = &Chart{Metric: d.Metric, Host: a.host, Container: a.more.Container}
	}
	for other, to := range same {
		if to == id {
			if o, err := s.one(ctx, other); err == nil && o != nil {
				for _, t := range v.item(o).Told {
					d.Told = addTold(d.Told, t)
				}
			}
		}
	}
	return d, nil
}

// todo is what helps, in the order to try it.
func todo(a *item) []string {
	switch a.source + " " + a.kind {
	case "probe " + probe.RuleDisk, "probe " + probe.RuleDiskSoon:
		return []string{"See what takes the room: Docker's old images and logs often do.", "Have ferrybox clean up once in a while: Docker, Automation.", "Or give the server a larger disk."}
	case "probe " + probe.RuleMemory:
		return []string{"See which container takes the most, on the page of its usage.", "Give that one a limit, so that it cannot take the others down.", "Or give the server more memory."}
	case "probe " + probe.RuleCPU:
		return []string{"See which container is busy, on the page of its usage.", "If it should be, change this rule."}
	case "probe " + probe.RuleOOM:
		return []string{"See whether it hit its own limit, or the server had no memory left.", "Give it more, or find out in its log why it grows."}
	case "probe " + probe.RuleContainer:
		return []string{"Read its log: it says why it ends.", "If you removed it yourself, there is nothing to do."}
	case "probe " + probe.RuleHealth:
		return []string{"Read its log.", "Restart it, if that helped before."}
	case "probe " + probe.RuleRestart:
		return []string{"If you did not restart it, look in its log for updates or a power cut."}
	case "probe " + probe.RulePeer:
		return []string{"Look at " + a.about + " in your provider's console."}
	case "host down":
		return []string{"Look at it in your provider's console.", "If it was moved, change its address in Hosts."}
	case "host stopped":
		return []string{"Open its usage, and switch monitoring on again: that starts the probe."}
	case "host silent":
		return []string{"See whether the server reaches the internet, and whether a firewall lets it out to Relay."}
	case "backup " + RuleBackup, "backup test":
		return []string{"See what its last run says.", "Run it again."}
	}
	return []string{}
}

// ---- snoozing

// SnoozeRequest is the body of POST …/snooze: one of both.
type SnoozeRequest struct {
	Hours  float64 `json:"hours"`
	Always bool    `json:"always"`
}

const longestSnooze = 30 * 24

// snooze has an alert not told for a time, or never. It goes to where the
// alert is made: Docker's stay there, and a probe gets it with its Config.
func (s *Service) snooze(ctx context.Context, id string, q SnoozeRequest) (Alert, error) {
	if !q.Always && !(q.Hours >= 1.0/60 && q.Hours <= longestSnooze) {
		return Alert{}, bad("Say for how many hours, up to 30 days, or for always.")
	}
	same, err := s.sames(ctx)
	if err != nil {
		return Alert{}, err
	}
	if to := same[id]; to != "" {
		id = to
	}
	length := "always"
	d := time.Duration(q.Hours * float64(time.Hour)).Round(time.Minute)
	if !q.Always {
		length = d.String()
	}
	if host, n, ok := dockerPart(id); ok {
		if s.Docker == nil {
			return Alert{}, noAlert()
		}
		if _, err := s.Docker.SnoozeAlert(ctx, host, n, length); err != nil {
			return Alert{}, dockerErr(err)
		}
		return s.after(ctx, id)
	}
	a, err := s.one(ctx, id)
	switch {
	case err != nil:
		return Alert{}, err
	case a == nil:
		return Alert{}, noAlert()
	case a.source == sourceChannel:
		return Alert{}, bad("This cannot be snoozed: nothing would say that a channel does not work.")
	case !a.open() && !q.Always:
		return Alert{}, refuse(409, "over", "This alert is over.")
	}
	until := int64(0)
	if !q.Always {
		until = ms(s.now().Add(d))
	}
	s.work.Lock()
	k := a.snoozeKey()
	_, err = s.db.ExecContext(ctx, `INSERT INTO alert_snoozes (host, rule, about, until) VALUES (?, ?, ?, ?) ON CONFLICT (host, rule, about) DO UPDATE SET until = excluded.until`, k.host, k.rule, k.about, until)
	if err == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM alert_out WHERE alert = ? AND what != 'end'`, a.id)
	}
	s.work.Unlock()
	if err != nil {
		return Alert{}, err
	}
	if a.source == sourceProbe {
		s.visit(a.host)
	}
	return s.after(ctx, id)
}

func (s *Service) wake(ctx context.Context, id string) (Alert, error) {
	same, err := s.sames(ctx)
	if err != nil {
		return Alert{}, err
	}
	if to := same[id]; to != "" {
		id = to
	}
	if host, n, ok := dockerPart(id); ok {
		if s.Docker == nil {
			return Alert{}, noAlert()
		}
		if _, err := s.Docker.WakeAlert(ctx, host, n); err != nil {
			return Alert{}, dockerErr(err)
		}
		return s.after(ctx, id)
	}
	a, err := s.one(ctx, id)
	if err != nil {
		return Alert{}, err
	}
	if a == nil {
		return Alert{}, noAlert()
	}
	k := a.snoozeKey()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM alert_snoozes WHERE host = ? AND rule = ? AND about = ?`, k.host, k.rule, k.about); err != nil {
		return Alert{}, err
	}
	if a.source == sourceProbe {
		s.visit(a.host)
	}
	s.kick(0)
	return s.after(ctx, id)
}

func (s *Service) after(ctx context.Context, id string) (Alert, error) {
	s.changed()
	d, err := s.detail(ctx, id)
	return d.Alert, err
}

var _ notify.Poster = (Notifier)(nil)
