package docker

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// The kinds of alerts, in the order settings show them.
const (
	AlertConnection = "connection"
	AlertLowMemory  = "low-memory"
	AlertOOM        = "oom"
	AlertCrashLoop  = "crash-loop"
	AlertHealth     = "health"
	AlertDisk       = "disk"
	AlertLogs       = "logs"
	AlertBusy       = "busy"
	AlertLeftovers  = "leftovers"
)

// AlertKind is a kind for people.
type AlertKind struct{ ID, Title, Text string }

// AlertKinds are all of them.
var AlertKinds = []AlertKind{
	{AlertConnection, "Docker can't be reached", "ferrybox lost its connection to Docker"},
	{AlertLowMemory, "Memory is running low", "Docker has little memory left for all containers together"},
	{AlertOOM, "Something was ended for memory", "Docker ran out of memory, or a container hit its own limit"},
	{AlertCrashLoop, "A container keeps restarting", "More than 5 times in 10 minutes"},
	{AlertHealth, "A health check fails", "Docker calls the container unhealthy"},
	{AlertDisk, "Disk space is running low", "Less than 10% left for Docker"},
	{AlertLogs, "A log is large", "More than 1 GB"},
	{AlertBusy, "A container is busy for long", "Over 80% of its CPU or memory for 15 minutes"},
	{AlertLeftovers, "Test containers are left behind", "10 or more run for 15 minutes without what removes them"},
}

func alertKind(id string) bool {
	for _, k := range AlertKinds {
		if k.ID == id {
			return true
		}
	}
	return false
}

// How bad an alert is, in the dashboard's words.
const (
	toneBad  = "bad"
	toneWarn = "warn"
)

// Alert is one thing that is wrong, or was.
type Alert struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	Tone string `json:"tone"` // bad, warn
	// Urgent ones may be told in quiet hours.
	Urgent bool `json:"urgent"`
	// Container it is about; "" is Docker as a whole.
	Container string     `json:"container,omitempty"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	At        time.Time  `json:"at"`
	Ended     *time.Time `json:"ended"`
	// Told: a notification was sent.
	Told    bool    `json:"told"`
	Snoozed *Snooze `json:"snoozed"`
	// Waiting: Docker does not answer, so nobody knows whether it goes on.
	Waiting bool `json:"waiting,omitempty"`
	// Fix is what helps most, while it goes on.
	Fix *AlertFix `json:"fix"`
}

// Snooze is until when an alert is not told, or that its kind never is for
// its container.
type Snooze struct {
	Until  *time.Time `json:"until,omitempty"`
	Always bool       `json:"always,omitempty"`
}

// Where a fix is.
const (
	FixLimits  = "limits"
	FixRestart = "restart"
	FixLogs    = "logs"
	FixCleanup = "cleanup"
	FixRules   = "rules"
	FixRepair  = "repair"
)

// AlertFix is something to do that ferrybox can.
type AlertFix struct {
	Do        string `json:"do"` // limits, restart, logs, cleanup, rules, repair
	Container string `json:"container,omitempty"`
}

// AlertList is the body of GET /v1/docker/alerts.
type AlertList struct {
	Health Health `json:"health"`
	// Open are the ones that go on, the worst first.
	Open []Alert `json:"open"`
	// Ended are the last ones that are over, the newest first; EndedTotal
	// counts all.
	Ended      []Alert `json:"ended"`
	EndedTotal int     `json:"ended_total"`
	// Waiting counts those from before that are about containers, while
	// Docker does not answer. They are not in Open.
	Waiting int `json:"waiting"`
}

// AlertDetail is the body of GET /v1/docker/alerts/{id}.
type AlertDetail struct {
	Alert
	Chart *AlertChart `json:"chart"`
	alertMore
	Todo []AlertTodo `json:"todo"`
}

// alertMore is what else is kept of an alert.
type alertMore struct {
	Steps []AlertStep `json:"steps"`
	Facts []AlertFact `json:"facts"`
	// Kernel says whether what was ended is in the kernel's own log. With
	// "unread" that could not be read. "" for alerts that are not about it.
	Kernel string        `json:"kernel,omitempty"`
	Killed []AlertKilled `json:"killed"`
	// Growing is measured. It is not proof of a cause.
	Growing []AlertGrowing `json:"growing"`
	// Possibly ended just after the kernel ended others, and is not in its log.
	Possibly []AlertPossibly `json:"possibly"`
	Output   *AlertOutput    `json:"output"`
}

const (
	kernelRead   = "read"
	kernelUnread = "unread"
)

// AlertStep is one thing that happened. Guess: it may have nothing to do
// with it.
type AlertStep struct {
	At    time.Time `json:"at"`
	Text  string    `json:"text"`
	Guess bool      `json:"guess,omitempty"`
}

type AlertFact struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// AlertKilled is a process that the kernel ended. Container is "" for one in
// none.
type AlertKilled struct {
	At        time.Time `json:"at"`
	Process   string    `json:"process"`
	PID       int       `json:"pid"`
	Container string    `json:"container,omitempty"`
	Memory    int64     `json:"memory"`
	// Gone: the container was removed since.
	Gone bool `json:"gone,omitempty"`
}

type AlertGrowing struct {
	Container string    `json:"container"`
	From      int64     `json:"from"`
	To        int64     `json:"to"`
	Since     time.Time `json:"since"`
	Until     time.Time `json:"until"`
	Limit     int64     `json:"limit,omitempty"` // 0: none
}

type AlertPossibly struct {
	Container string    `json:"container"`
	At        time.Time `json:"at"`
	Seconds   int       `json:"seconds"` // after the kernel's last one
	Exit      int       `json:"exit"`
}

// AlertOutput is what a program said: data, never markup or instructions.
type AlertOutput struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// AlertChart is what was measured before it and while it went on.
type AlertChart struct {
	Metric    string     `json:"metric"` // memory (bytes), cpu (percent of one core)
	Container string     `json:"container,omitempty"`
	From      time.Time  `json:"from"`
	Step      int64      `json:"step"` // seconds
	Values    []*float64 `json:"values"`
	// Level is the most there is: its limit, or the machine's.
	Level float64 `json:"level,omitempty"`
}

// AlertTodo is an advice. Fix is set when ferrybox can do it, Command when a
// terminal can.
type AlertTodo struct {
	Text    string    `json:"text"`
	Why     string    `json:"why,omitempty"`
	Fix     *AlertFix `json:"fix"`
	Command string    `json:"command,omitempty"`
}

// AlertSettings are the body of GET and PUT /v1/docker/alerts/settings. What
// a PUT leaves out stays.
type AlertSettings struct {
	// Kinds that are off are in the dashboard, and not told.
	Kinds map[string]bool `json:"kinds"`
	Quiet *QuietHours     `json:"quiet"`
	// Muted are never told.
	Muted []AlertMute `json:"muted"`
}

// QuietHours are by this computer's clock, and can go over midnight.
type QuietHours struct {
	On   bool   `json:"on"`
	From string `json:"from"` // 22:00
	To   string `json:"to"`
	// Urgent ones are told anyway.
	Urgent bool `json:"urgent"`
}

// AlertMute is a kind of alert that is never told for a container.
type AlertMute struct {
	Kind      string `json:"kind"`
	Container string `json:"container"`
}

// alertKey: there is one open alert for each.
type alertKey struct{ kind, object string }

// alert is one as Alerts keeps it.
type alert struct {
	id          int64
	key         alertKey
	tone        string
	urgent      bool
	title, body string
	at, ended   time.Time
	told        bool
	// pending: it is to be told, once nothing holds it back.
	pending bool
	until   time.Time // snoozed
	more    alertKept

	clear time.Time // since when it looks well; not kept
	// back: it was just opened again, which nobody hears of. Not kept.
	back bool
	said time.Time // when the body was written last
}

// alertKept is alertMore with what is not shown.
type alertKept struct {
	alertMore
	Chart *AlertChart `json:"chart,omitempty"`
	// Last is when the kernel last ended something, or when it last began
	// again.
	Last time.Time `json:"last,omitzero"`
	// Times is how often that was, and Seen when ferrybox heard of it, if that
	// was only later.
	Times int `json:"times,omitempty"`
	// Said is the body without how often.
	Said  string    `json:"said,omitempty"`
	Seen  time.Time `json:"seen,omitzero"`
	Limit int64     `json:"limit,omitempty"`
	Fault bool      `json:"fault,omitempty"`
	Host  string    `json:"host,omitempty"` // of a connection
	CPU   bool      `json:"cpu,omitempty"`
	Exit  *int      `json:"exit,omitempty"`
	// Began is when it last began again; zero if it never was over.
	Began time.Time `json:"began,omitzero"`
	// Back: it was told, was over, and goes on again without another word.
	Back bool `json:"back,omitempty"`
	// Held is the kind of the other alert that spoke for it when it began.
	Held string `json:"held,omitempty"`
	// Alone: its container hit its own limit while Docker had memory left.
	Alone bool `json:"alone,omitempty"`
	// Hit are the containers that this alert about Docker's memory speaks for.
	Hit []string `json:"hit,omitempty"`
}

func (a *alert) open() bool { return a.ended.IsZero() }

// began is when it began, or last began again.
func (a *alert) began() time.Time {
	if a.more.Began.IsZero() {
		return a.at
	}
	return a.more.Began
}

// Alerts is the daemon service that finds what is wrong with Docker and its containers, tells of it, and keeps what happened.
type Alerts struct {
	Engine *Service
	// Control reads the end of a container's log.
	Control *Control
	// Notify tells the user. nil: nobody is told.
	Notify notify.Poster
	// OnQuiet hears of quiet hours that the user changed here.
	OnQuiet func(QuietHours)
	// Now is the clock of the routes; nil means time.Now. The rounds have
	// their own.
	Now func() time.Time

	log    *slog.Logger
	rounds chan Snapshot // the last one only
	events chan Event

	mu       sync.Mutex // guards the rest
	db       *sql.DB
	open     map[alertKey]*alert
	settings AlertSettings
	muted    map[alertKey]bool
	watching
}

// eventsWaiting is how many events can wait for the worker; more are dropped.
const eventsWaiting = 512

var (
	_ daemon.Service = (*Alerts)(nil)
	_ daemon.Router  = (*Alerts)(nil)
)

// Name implements daemon.Service.
func (x *Alerts) Name() string { return "docker-alerts" }

func (x *Alerts) now() time.Time {
	if x.Now != nil {
		return x.Now()
	}
	return time.Now()
}

func (x *Alerts) init(ctx context.Context, conn *sql.DB, log *slog.Logger) error {
	x.log, x.db = log, conn
	x.rounds, x.events = make(chan Snapshot, 1), make(chan Event, eventsWaiting)
	x.open, x.muted = map[alertKey]*alert{}, map[alertKey]bool{}
	x.watching = newWatching()
	return x.load(ctx)
}

// Start implements daemon.Service. It must come before the engine's.
func (x *Alerts) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if h.DB() == nil {
		return nil, errors.New("docker alerts: no database")
	}
	if err := x.init(ctx, h.DB().DB, h.Logger().With("service", x.Name())); err != nil {
		return nil, err
	}
	x.Engine.OnRound(x.heardRound)
	x.Engine.OnEvent(x.heardEvent)
	bg, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() { defer close(done); x.work(bg) }()
	return func(ctx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, nil
}

// heardRound and heardEvent run in the collector, and only hand over.
func (x *Alerts) heardRound(s Snapshot) {
	select {
	case <-x.rounds: // the worker is behind: only the last one counts
	default:
	}
	select {
	case x.rounds <- s:
	default:
	}
}

func (x *Alerts) heardEvent(e Event) {
	select {
	case x.events <- e:
	default:
	}
}

// work is the one goroutine that finds and ends alerts.
func (x *Alerts) work(ctx context.Context) {
	var kernel <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case s := <-x.rounds:
			x.round(ctx, s)
		case e := <-x.events:
			if x.event(e) && kernel == nil {
				kernel = time.After(x.kernelWait(x.now()))
			}
		case <-kernel:
			kernel = nil
			x.kernel(ctx, x.now())
		}
	}
}

// ToldAway says whether the user was told that Docker cannot be reached, and
// so will be told when it can.
func (x *Alerts) ToldAway() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	a := x.open[alertKey{AlertConnection, ""}]
	return a != nil && a.told
}

// Routes implements daemon.Router.
func (x *Alerts) Routes() []api.Route { return x.alertRoutes() }

func (x *Alerts) settingsLocked() AlertSettings {
	q := *x.settings.Quiet
	s := AlertSettings{Kinds: maps.Clone(x.settings.Kinds), Quiet: &q, Muted: []AlertMute{}}
	for k := range x.muted {
		s.Muted = append(s.Muted, AlertMute{Kind: k.kind, Container: k.object})
	}
	return sortMuted(s)
}
