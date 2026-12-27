// Package activity lists what the daemon is doing in the background: AWS
// sign-ins waiting on the browser, tunnels starting or retrying, login
// checks, AWS profile checks. Each subsystem is a Source that reports its
// own jobs from its own state when asked (nothing is pushed, so the list
// cannot drift from what runs); the Registry merges them, keeps finished
// jobs for a while so a failure can be read, and serves GET /v1/activity
// and POST /v1/activity/{id}/{action}.
package activity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

// State is how a job is doing.
type State string

const (
	Running  State = "running"  // working on it
	Waiting  State = "waiting"  // waiting for the user (the browser, a prompt, a sign-in)
	Retrying State = "retrying" // failed; tries again by itself
	Up       State = "up"       // long-lived and healthy (a connected tunnel)
	Failed   State = "failed"   // ended with an error, or gave up
	Done     State = "done"     // ended and worked
	Stopped  State = "stopped"  // cancelled or stopped by the user
)

// Busy reports whether s is work in flight: what the count and the
// dashboard's spinner show. Up is not: a tunnel that is up just runs.
func (s State) Busy() bool { return s == Running || s == Waiting || s == Retrying }

// Finished reports whether the job has ended.
func (s State) Finished() bool { return s == Failed || s == Done || s == Stopped }

// Actions an item can offer.
const (
	Cancel  = "cancel"  // end a job that runs once (a sign-in, a check)
	Stop    = "stop"    // switch off something long-lived (a tunnel)
	Retry   = "retry"   // try again now
	Dismiss = "dismiss" // hide a finished job (the Registry does it)
)

// Kinds of items.
const (
	KindSSOLogin  = "sso-login"
	KindForward   = "forward"
	KindHostCheck = "host-check"
	KindAWSCheck  = "aws-check"
	KindDrop      = "drop"    // files sent to a host from the dashboard (sshm.Drops)
	KindUpgrade   = "upgrade" // a brew upgrade, or a restart into a new version (internal/selfupdate)
	// A snapshot restored to a folder, or read and checked
	// (internal/sync/api).
	KindSyncRestore = "sync-restore"
	KindSyncVerify  = "sync-verify"
	KindSyncPull    = "sync-pull" // a backup pulled from a server (internal/sync/pull)
	KindSyncTest    = "sync-test" // a backup restored to see whether it works (internal/sync/drill)
	// A key replaced on its servers (internal/keys/rotate).
	KindKeyRotation = "key-rotation"
	// A server being set up (internal/serversetup).
	KindServerSetup = "server-setup"
	// A new container (internal/docker).
	KindDockerRun = "docker-run"
	// What Docker keeps and nothing uses, being freed (internal/docker).
	KindDockerCleanup = "docker-cleanup"
	// Monitoring being switched on or off on a server (internal/monitor).
	KindMonitor = "monitor"
	// A project from a compose file (internal/docker).
	KindDockerCompose = "docker-compose"
	// Colima's virtual machine being started, stopped or restarted
	// (internal/docker).
	KindDockerColima = "docker-colima"
)

// Item is one background job.
type Item struct {
	// ID is stable for the job's subject: "sso-login:<session>",
	// "forward:<id>", "host-check:<host>", "aws-check:<profile>".
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Ref is the subject in its own subsystem: the SSO session, forward
	// id, host or profile.
	Ref    string `json:"ref"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	State  State  `json:"state"`
	// Started is when the job began; Updated when its state last moved
	// (a finished job's end).
	Started time.Time `json:"started"`
	Updated time.Time `json:"updated"`
	// Link is the dashboard page of the subject.
	Link    string   `json:"link,omitempty"`
	Actions []string `json:"actions"`
}

// Source is a subsystem that runs background jobs. Activity reports them
// as they are now, finished ones too for as long as it remembers them (the
// Registry drops those older than Keep). Act runs one of an item's
// Actions (never Dismiss); an id it does not know is ErrUnknown.
type Source interface {
	Activity() []Item
	Act(ctx context.Context, id, action string) error
}

var (
	// ErrUnknown: no job has that id (it ended and was forgotten).
	ErrUnknown = errors.New("no such activity")
	// ErrAction: the job does not offer that action now.
	ErrAction = errors.New("that action is not available")
)

// Response is the body of GET /v1/activity.
type Response struct {
	Items []Item `json:"items"`
	// Running counts the busy items (State.Busy).
	Running int `json:"running"`
}

// Defaults for Registry.
const (
	DefaultKeep = 10 * time.Minute
	DefaultMax  = 50
)

// Registry merges the Sources. It is a daemon service only for its
// routes; it starts nothing.
type Registry struct {
	Sources []Source
	// Keep is how long a finished job is listed (DefaultKeep); Max caps
	// how many are (DefaultMax), newest first.
	Keep time.Duration
	Max  int
	Now  func() time.Time

	mu sync.Mutex
	// dismissed maps an id to the Updated of the finished item that was
	// dismissed: a later job with the same id shows again.
	dismissed map[string]time.Time
}

var (
	_ daemon.Service = (*Registry)(nil)
	_ daemon.Router  = (*Registry)(nil)
)

// Name implements daemon.Service.
func (r *Registry) Name() string { return "activity" }

// Start implements daemon.Service.
func (r *Registry) Start(context.Context, daemon.Host) (func(context.Context) error, error) {
	return nil, nil
}

func (r *Registry) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Registry) keep() time.Duration {
	if r.Keep > 0 {
		return r.Keep
	}
	return DefaultKeep
}

func (r *Registry) max() int {
	if r.Max > 0 {
		return r.Max
	}
	return DefaultMax
}

// rank orders the groups: what waits for the user first, then work in
// flight, then what just runs; finished jobs after.
func rank(s State) int {
	switch s {
	case Waiting:
		return 0
	case Running:
		return 1
	case Retrying:
		return 2
	case Up:
		return 3
	}
	return 4
}

// Sort orders items as the list shows them: live ones by rank, then
// newest started; finished ones newest first.
func Sort(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if ra, rb := rank(a.State), rank(b.State); ra != rb {
			return ra < rb
		}
		if a.State.Finished() {
			if !a.Updated.Equal(b.Updated) {
				return a.Updated.After(b.Updated)
			}
		} else if !a.Started.Equal(b.Started) {
			return a.Started.After(b.Started)
		}
		return a.ID < b.ID
	})
}

// shown is it as listed, with Dismiss added to a finished one, and
// whether it is listed at all (a finished one older than Keep, or
// dismissed, is not). r.mu is held.
func (r *Registry) shown(it Item, now time.Time) (Item, bool) {
	if it.Actions == nil {
		it.Actions = []string{}
	}
	if !it.State.Finished() {
		return it, true
	}
	if now.Sub(it.Updated) > r.keep() {
		return it, false
	}
	if at, ok := r.dismissed[it.ID]; ok && !it.Updated.After(at) {
		return it, false
	}
	if !slices.Contains(it.Actions, Dismiss) {
		it.Actions = append(slices.Clip(it.Actions), Dismiss)
	}
	return it, true
}

// List is every live job and the finished ones not yet dropped or
// dismissed, sorted.
func (r *Registry) List() Response {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, at := range r.dismissed {
		if now.Sub(at) > r.keep() {
			delete(r.dismissed, id)
		}
	}
	out := Response{Items: []Item{}}
	var finished []Item
	for _, src := range r.Sources {
		for _, it := range src.Activity() {
			it, ok := r.shown(it, now)
			switch {
			case !ok:
			case it.State.Finished():
				finished = append(finished, it)
			default:
				out.Items = append(out.Items, it)
				if it.State.Busy() {
					out.Running++
				}
			}
		}
	}
	Sort(finished)
	if len(finished) > r.max() {
		finished = finished[:r.max()]
	}
	Sort(out.Items)
	out.Items = append(out.Items, finished...)
	return out
}

// find is the listed item with id, and its source.
func (r *Registry) find(id string) (Item, Source, bool) {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, src := range r.Sources {
		for _, it := range src.Activity() {
			if it.ID == id {
				it, ok := r.shown(it, now)
				return it, src, ok
			}
		}
	}
	return Item{}, nil, false
}

// Act runs action on the job id: Dismiss hides a finished job here; the
// rest go to the job's source.
func (r *Registry) Act(ctx context.Context, id, action string) error {
	it, src, ok := r.find(id)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknown, id)
	}
	if !slices.Contains(it.Actions, action) {
		if action == Dismiss {
			return fmt.Errorf("%w: %s is still running; cancel or stop it first", ErrAction, it.Title)
		}
		return fmt.Errorf("%w: %s cannot be %s now", ErrAction, it.Title, pastTense(action))
	}
	if action == Dismiss {
		r.mu.Lock()
		if r.dismissed == nil {
			r.dismissed = map[string]time.Time{}
		}
		r.dismissed[id] = it.Updated
		r.mu.Unlock()
		return nil
	}
	return src.Act(ctx, id, action)
}

func pastTense(action string) string {
	switch action {
	case Cancel:
		return "cancelled"
	case Stop:
		return "stopped"
	case Retry:
		return "retried"
	}
	return action + "ed"
}

// Routes implements daemon.Router: on the socket and, behind the
// dashboard session, on HTTP, like the routes the actions stand for.
//
//	GET  /v1/activity                 Response
//	POST /v1/activity/{id}/{action}   run an action (id URL-escaped): 200
//	                                  with the new Response, 404 for an
//	                                  unknown id, 409 for an action the
//	                                  job does not offer now
func (r *Registry) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/activity", Handler: http.HandlerFunc(r.handleList)},
		{Pattern: "POST /v1/activity/{id}/{action}", Handler: http.HandlerFunc(r.handleAct)},
	}
}

func (r *Registry) handleList(w http.ResponseWriter, req *http.Request) {
	api.WriteJSON(w, http.StatusOK, r.List())
}

func (r *Registry) handleAct(w http.ResponseWriter, req *http.Request) {
	id, action := req.PathValue("id"), req.PathValue("action")
	switch action {
	case Cancel, Stop, Retry, Dismiss:
	default:
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: fmt.Sprintf("unknown action %q: cancel, stop, retry or dismiss", action)})
		return
	}
	err := r.Act(req.Context(), id, action)
	switch {
	case errors.Is(err, ErrUnknown):
		api.WriteJSON(w, http.StatusNotFound, api.Error{Error: err.Error()})
	case errors.Is(err, ErrAction):
		api.WriteJSON(w, http.StatusConflict, api.Error{Error: err.Error()})
	case err != nil:
		api.WriteJSON(w, http.StatusInternalServerError, api.Error{Error: err.Error()})
	default:
		api.WriteJSON(w, http.StatusOK, r.List())
	}
}
