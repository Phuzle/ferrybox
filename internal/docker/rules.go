package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Rules is the daemon service that does what the user's rules say, by itself.
// None is on until the user turns it on or adds it.
//
// It lives from what Engine tells after each round, and asks Docker only just
// before it does something: whether the container is still as it was. When it
// is not, or cannot be told, the rule does nothing and says so in its log.
type Rules struct {
	Engine *Service
	// Control does it, and writes it to the timeline.
	Control *Control
	// Notify tells the user. nil: nobody is told.
	Notify notify.Poster
	// Alerted says whether an alert told the user that Docker cannot be
	// reached. nil: there are no alerts.
	Alerted func() bool
	// Now is the clock and Zone the time zone; nil is this computer's.
	Now  func() time.Time
	Zone func() *time.Location

	log    *slog.Logger
	db     *ruleStore
	rounds chan Snapshot
	ctx    context.Context // ends when the daemon stops
	wg     sync.WaitGroup  // the loop, and what rules do now
	tryOut sync.Mutex      // held by the one dry run that goes on
	saving sync.Mutex      // held while a rule is written; taken before mu

	mu    sync.Mutex // guards the rest
	rules map[string]*rule
	acted map[actedKey]time.Time
	watch ruleWatch
	away  awayWatch
}

// Did is one line of what a rule did, or why it did not.
type Did struct {
	At time.Time `json:"at"`
	// Result is did, skipped or failed.
	Result string `json:"result"`
	Text   string `json:"text"`
}

const (
	ruleDid     = "did"
	ruleSkipped = "skipped"
	ruleFailed  = "failed"
)

// rule is a rule as the service has it.
type rule struct {
	id      string
	kind    RuleKind
	on      bool
	set     RuleSettings
	made    time.Time
	state   ruleState
	stopped map[string]stoppedBox // of a schedule, by container name
	last    *Did                  // the last time that it did something

	// stop ends what the rule does now: nothing more is begun. nil when it
	// does nothing.
	stop context.CancelFunc
	// again is when it may try again, after Docker went away in the middle.
	again time.Time
}

func (r *rule) builtIn() bool { return r.kind == RuleTests || r.kind == RuleRepair }

func (r *rule) hold(b stoppedBox) {
	if r.stopped == nil {
		r.stopped = map[string]stoppedBox{}
	}
	r.stopped[b.name] = b
}

var (
	_ daemon.Service = (*Rules)(nil)
	_ daemon.Router  = (*Rules)(nil)
)

// Name implements daemon.Service.
func (x *Rules) Name() string { return "docker-rules" }

// now is the wall clock: the monotonic one stands still while the computer
// sleeps.
func (x *Rules) now() time.Time {
	if x.Now != nil {
		return x.Now().Round(0)
	}
	return time.Now().Round(0)
}

func (x *Rules) zone() *time.Location {
	if x.Zone != nil {
		return x.Zone()
	}
	return localZone("/etc/localtime")
}

// Start implements daemon.Service. It comes before Engine's.
func (x *Rules) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if h.DB() == nil {
		return nil, errors.New("docker: no database")
	}
	x.log, x.db = h.Logger().With("service", x.Name()), &ruleStore{h.DB().DB}
	if err := x.load(); err != nil {
		return nil, fmt.Errorf("docker: the rules: %w", err)
	}
	var stop context.CancelFunc
	x.ctx, stop = context.WithCancel(context.WithoutCancel(ctx))
	// A round that nobody has time for is dropped: the collector never waits.
	x.rounds = make(chan Snapshot, 4)
	x.Engine.OnRound(func(s Snapshot) {
		select {
		case x.rounds <- s:
		default:
		}
	})
	x.wg.Go(func() {
		for {
			select {
			case <-x.ctx.Done():
				return
			case s := <-x.rounds:
				x.look(s)
			}
		}
	})
	return func(ctx context.Context) error {
		stop()
		done := make(chan struct{})
		go func() { x.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("docker: a rule is still at it: %w", ctx.Err())
		}
	}, nil
}

// load reads the rules and what is protected.
func (x *Rules) load() error {
	rules, broken, err := x.db.load()
	if err != nil {
		return err
	}
	for _, id := range broken {
		x.log.Warn("docker: a rule could not be read, so it does nothing", "rule", id)
	}
	for id, kind := range map[string]RuleKind{testsRule: RuleTests, repairRule: RuleRepair} {
		if id == repairRule && x.Engine.host() != "" {
			continue // the connection to a server is always made again
		}
		if rules[id] == nil {
			rules[id] = &rule{id: id, kind: kind, set: builtInSettings[kind]}
		}
	}
	acted, err := x.db.loadActed()
	if err != nil {
		return err
	}
	said, err := x.db.loadProtected()
	if err != nil {
		return err
	}
	x.Engine.keepBoxes(said)
	x.mu.Lock()
	defer x.mu.Unlock()
	x.rules, x.acted = rules, acted
	x.watch.boxes = map[string]*watched{}
	return nil
}

// Busy says what a restart of ferrybox would cut off (selfupdate.Busy).
func (x *Rules) Busy() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []string
	for _, r := range x.sorted() {
		if r.stop != nil {
			out = append(out, "the Docker rule: "+r.set.text(r.kind))
		}
	}
	return out
}

// StartsAgain says whether a rule stopped the container with this ID and will
// start it again.
func (x *Rules) StartsAgain(id string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.rules {
		for _, b := range r.stopped {
			if r.on && b.id == id {
				return true
			}
		}
	}
	return false
}

// sorted are the rules as they are shown: the user's own with the newest
// first, then the built-in ones.
func (x *Rules) sorted() []*rule {
	return slices.SortedFunc(maps.Values(x.rules), func(a, b *rule) int {
		if a.builtIn() != b.builtIn() {
			if a.builtIn() {
				return 1
			}
			return -1
		}
		if a.builtIn() {
			return -strings.Compare(a.id, b.id) // tests, then repair
		}
		if c := b.made.Compare(a.made); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
}

func newRuleID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Rule is a rule as it is shown.
type Rule struct {
	ID   string   `json:"id"`
	Kind RuleKind `json:"kind"`
	On   bool     `json:"on"`
	// BuiltIn ones can be turned off but not deleted.
	BuiltIn bool `json:"built_in"`
	// Text is the rule as a sentence.
	Text     string       `json:"text"`
	Settings RuleSettings `json:"settings"`
	// Last is the last time that it did something, nil when it never did.
	Last *Did `json:"last"`
	// Stopped are the containers that a schedule stopped and will start again.
	Stopped []string `json:"stopped"`
}

// RuleDetail is a rule with its log, the newest first.
type RuleDetail struct {
	Rule
	Log []Did `json:"log"`
}

func (r *rule) view() Rule {
	v := Rule{ID: r.id, Kind: r.kind, On: r.on, BuiltIn: r.builtIn(), Text: r.set.text(r.kind), Settings: r.set, Stopped: []string{}}
	if r.last != nil {
		d := *r.last
		v.Last = &d
	}
	if r.on {
		v.Stopped = append(v.Stopped, slices.Sorted(maps.Keys(r.stopped))...)
	}
	return v
}

// note writes a line into a rule's log.
func (x *Rules) note(r *rule, result, format string, a ...any) string {
	d := Did{At: x.now().UTC(), Result: result, Text: fmt.Sprintf(format, a...)}
	if result == ruleDid {
		x.mu.Lock()
		r.last = &d
		x.mu.Unlock()
	}
	x.write(r, "its log", func() error { return x.db.addLog(r.id, d) })
	return d.Text
}

// tell posts a notification. quiet: only in the dashboard's list.
func (x *Rules) tell(r *rule, sev notify.Severity, title, body, link string, quiet bool) {
	if x.Notify == nil {
		return
	}
	if link == "" {
		link = rulePath(r.id)
	}
	key := "docker-rule:" + r.id
	if strings.HasPrefix(link, "/docker/containers/") {
		key += ":" + link
	}
	err := x.Notify.Post(context.WithoutCancel(x.ctx), notify.Event{Kind: notify.DockerRule, Severity: sev, Title: title, Body: body, Link: link, Key: key, NoAlert: quiet})
	if err != nil {
		x.log.Warn("docker: a rule could not tell the user", "rule", r.id, "err", err)
	}
}

func rulePath(id string) string { return "/docker/rules/" + id }

// save writes a rule as it is now.
func (x *Rules) save(r *rule) {
	x.write(r, "it", func() error {
		x.mu.Lock()
		now := *r
		x.mu.Unlock()
		return x.db.save(&now)
	})
}

// write does one write about a rule, unless it was deleted. That it could not
// is only logged: what the rule does goes on.
func (x *Rules) write(r *rule, what string, do func() error) {
	x.saving.Lock()
	defer x.saving.Unlock()
	x.mu.Lock()
	gone := x.rules[r.id] != r
	x.mu.Unlock()
	if gone {
		return
	}
	if err := do(); err != nil {
		x.log.Warn("docker: a rule: "+what+" could not be saved", "rule", r.id, "err", err)
	}
}

// Routes implements daemon.Router.
func (x *Rules) Routes() []api.Route { return x.ruleRoutes() }
