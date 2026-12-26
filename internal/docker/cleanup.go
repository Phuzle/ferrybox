package docker

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
)

const (
	// cleanupKeep is how long a reading is good enough to show again. It is
	// dear for Docker, which walks through all of its files for it.
	cleanupKeep = 2 * time.Minute
	// cleanupLimit bounds one reading, and one thing that is removed.
	cleanupLimit = 10 * time.Minute
	cleanupJobs  = 10 // that ended, so that how can be read
	cleanupPlans = confirm.Max
)

// Cleanup is the daemon service that finds what Docker keeps and nothing uses, and frees it when asked.
type Cleanup struct {
	Engine *Service
	// Control does it, and writes it to the timeline.
	Control *Control
	// StartsAgain says whether a rule stopped a container for now only. nil:
	// there are no rules.
	StartsAgain func(id string) bool

	ctx  context.Context // ends when the daemon stops
	stop context.CancelFunc
	wg   sync.WaitGroup // of a reading, and of a job

	tokens confirm.Tokens

	mu      sync.Mutex
	stopped bool
	last    *cleanRead
	reading *cleanReading // the one that goes on
	plans   []cleanPlan   // what a token was given for, oldest first
	jobs    []*cleanJob   // oldest first; only the last can go on
}

var (
	_ daemon.Service  = (*Cleanup)(nil)
	_ daemon.Router   = (*Cleanup)(nil)
	_ activity.Source = (*Cleanup)(nil)
)

// Name implements daemon.Service.
func (x *Cleanup) Name() string { return "docker-cleanup" }

// Start implements daemon.Service. It reads nothing: that is only done when
// someone looks.
func (x *Cleanup) Start(ctx context.Context, _ daemon.Host) (func(context.Context) error, error) {
	x.ctx, x.stop = context.WithCancel(context.WithoutCancel(ctx))
	return func(ctx context.Context) error {
		x.mu.Lock()
		x.stopped = true
		x.mu.Unlock()
		x.stop()
		done := make(chan struct{})
		go func() { x.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("docker: %w", ctx.Err())
		}
	}, nil
}

// Groups of what can be freed, least risk first.
const (
	CleanCache      = "cache"
	CleanImages     = "images"
	CleanContainers = "containers"
	CleanVolumes    = "volumes"
)

var cleanGroups = []string{CleanCache, CleanImages, CleanContainers, CleanVolumes}

// CleanupItem is one thing that Docker keeps and nothing uses.
type CleanupItem struct {
	// ID is what to send to have it freed: "image:sha256:…", "volume:<name>",
	// "container:<id>" or "cache:<kind>".
	ID    string `json:"id"`
	Group string `json:"group"`
	Name  string `json:"name"`
	Note  string `json:"note,omitempty"`
	// Project is Compose's.
	Project string `json:"project,omitempty"`
	// Size is what comes free. About: layers are shared between images and
	// the build cache, so it can be more or less.
	Size  int64 `json:"size"`
	About bool  `json:"about,omitempty"`
	// Unknown: Docker did not say how big it is, and Size is 0.
	Unknown bool `json:"unknown,omitempty"`
	// Shared is what an image has in common with others. It is not in Size.
	Shared int64 `json:"shared,omitempty"`
	// Used is when it was last used, where that is known, and Made when it
	// was made.
	Used *time.Time `json:"used,omitempty"`
	Made *time.Time `json:"made,omitempty"`
	// Probably is a guess at what is in a volume, from its name.
	Probably string `json:"probably,omitempty"`
	// Kept is why it does not go together with the others of its group, but
	// only when it is asked for by itself.
	Kept string `json:"kept,omitempty"`
	// Final: what is in it cannot be made or downloaded again.
	Final bool `json:"final"`
}

// CleanupGroup are the items of one kind, the biggest first.
type CleanupGroup struct {
	ID    string        `json:"id"`
	Size  int64         `json:"size"`
	About bool          `json:"about,omitempty"`
	Items []CleanupItem `json:"items"`
}

// CleanupList is the body of GET /v1/docker/cleanup. A group without anything
// in it is left out.
type CleanupList struct {
	// At is when Docker was asked.
	At     time.Time      `json:"at"`
	Groups []CleanupGroup `json:"groups"`
	// Job is the one that goes on now.
	Job string `json:"job,omitempty"`
}

// CleanupRequest is the body of POST /v1/docker/cleanup.
type CleanupRequest struct {
	IDs []string `json:"ids"`
}

// ConfirmCleanup is the 409 body of a CleanupRequest that was not confirmed
// yet. Confirm is good for exactly these items.
type ConfirmCleanup struct {
	Error   string        `json:"error"`
	Code    string        `json:"code"` // confirm_needed
	Confirm string        `json:"confirm"`
	Expires time.Time     `json:"expires"`
	Items   []CleanupItem `json:"items"`
	Size    int64         `json:"size"`
	About   bool          `json:"about,omitempty"`
	// Lost says what cannot be brought back, a sentence each.
	Lost []string `json:"lost"`
}

// cleanPlan is what somebody was asked about.
type cleanPlan struct {
	token string
	items []cleanItem
}

// sumOf adds up what items free.
func sumOf[T any](items []T, of func(T) CleanupItem) (size int64, about bool) {
	for _, i := range items {
		it := of(i)
		size, about = size+it.Size, about || it.About || it.Unknown
	}
	return size, about
}

func (r *cleanRead) list() CleanupList {
	out := CleanupList{At: r.at.UTC(), Groups: []CleanupGroup{}}
	for _, id := range cleanGroups {
		g := CleanupGroup{ID: id}
		for _, i := range r.items {
			if i.Group == id {
				g.Items = append(g.Items, i.CleanupItem)
			}
		}
		if len(g.Items) == 0 {
			continue
		}
		g.Size, g.About = sumOf(g.Items, func(i CleanupItem) CleanupItem { return i })
		out.Groups = append(out.Groups, g)
	}
	return out
}

// ask answers a request without a token: what goes, and the token for it. It
// changes nothing.
func (x *Cleanup) ask(ctx context.Context, ids []string) (*ConfirmCleanup, error) {
	if err := checkIDs(ids); err != nil {
		return nil, err
	}
	r, err := x.read(ctx, readKept)
	if err != nil {
		return nil, err
	}
	p := cleanPlan{}
	for _, group := range freeOrder {
		for _, i := range r.items {
			if i.Group == group && slices.Contains(ids, i.ID) {
				p.items = append(p.items, i)
			}
		}
	}
	if missing := len(ids) - len(p.items); missing > 0 {
		return nil, ctlRefuse(http.StatusConflict, "changed", "%d of these cannot be freed any more: something uses it by now, or it is gone. Look at the list again.", missing)
	}
	out := &ConfirmCleanup{Code: "confirm_needed", Lost: []string{}}
	for _, i := range p.items {
		out.Items = append(out.Items, i.CleanupItem)
	}
	out.Size, out.About = sumOf(out.Items, func(i CleanupItem) CleanupItem { return i })
	if n := countOf(p.items, CleanContainers); n > 0 {
		out.Lost = append(out.Lost, map[bool]string{true: "What the container wrote inside itself, and its log.", false: "What the containers wrote inside themselves, and their logs."}[n == 1])
	}
	for _, i := range p.items {
		if i.Group == CleanVolumes {
			out.Lost = append(out.Lost, "All data in the volume "+i.volume+".")
		}
	}
	out.Error = fmt.Sprintf("This frees %s%s. Send the same list again with ?confirm=<token>.", amountText(out.Size, out.About), onHost(x.Control.Host))
	if len(out.Lost) > 0 {
		out.Error = fmt.Sprintf("This frees %s%s, and some of it cannot be brought back. Send the same list again with ?confirm=<token>.", amountText(out.Size, out.About), onHost(x.Control.Host))
	}
	out.Confirm, out.Expires = x.tokens.Issue(x.Control.Now(), cleanTarget(ids))
	p.token = out.Confirm
	x.mu.Lock()
	defer x.mu.Unlock()
	x.plans = append(x.plans, p)
	if n := len(x.plans) - cleanupPlans; n > 0 {
		x.plans = slices.Delete(x.plans, 0, n)
	}
	return out, nil
}

// confirmed takes a token and starts what it was given for.
func (x *Cleanup) confirmed(ids []string, token, by string) (CleanupJob, error) {
	if err := checkIDs(ids); err != nil {
		return CleanupJob{}, err
	}
	if _, err := x.Control.client(); err != nil {
		return CleanupJob{}, err // the token stays good
	}
	ok, err := x.tokens.Take(x.Control.Now(), token, cleanTarget(ids))
	x.mu.Lock()
	defer x.mu.Unlock()
	at := slices.IndexFunc(x.plans, func(p cleanPlan) bool { return p.token == token })
	var p cleanPlan
	if at >= 0 {
		p = x.plans[at]
		x.plans = slices.Delete(x.plans, at, at+1)
	}
	if err != nil || !ok || at < 0 {
		return CleanupJob{}, confirm.ErrStale
	}
	return x.begin(p.items, by)
}

// cleanTarget names exactly these ids, in any order.
func cleanTarget(ids []string) string {
	return fmt.Sprintf("cleanup %q", slices.Sorted(slices.Values(ids)))
}

func checkIDs(ids []string) error {
	if len(ids) == 0 {
		return ctlBad("What should be freed? Send the ids from the list.")
	}
	sorted := slices.Sorted(slices.Values(ids))
	if len(slices.Compact(sorted)) != len(ids) {
		return ctlBad("One of the ids is there twice.")
	}
	return nil
}

func countOf(items []cleanItem, group string) int {
	n := 0
	for _, i := range items {
		if i.Group == group {
			n++
		}
	}
	return n
}

func amountText(size int64, about bool) string {
	if about {
		return "about " + bytesText(size)
	}
	return bytesText(size)
}

// Routes implements daemon.Router: on the socket and, behind the dashboard's
// session, on HTTP.
//
//	GET  /v1/docker/cleanup                    CleanupList; ?fresh=1 asks Docker again.
//	                                           It can take many seconds
//	POST /v1/docker/cleanup                    CleanupRequest: 409 with a ConfirmCleanup, then
//	                                           with ?confirm=<token> 202 with a CleanupJob
//	GET  /v1/docker/cleanup/jobs/{id}          CleanupJob
//	POST /v1/docker/cleanup/jobs/{id}/cancel   CleanupJob; what is being removed now still goes
//
// Errors are a Refusal, as those of Control.
func (x *Cleanup) Routes() []api.Route {
	on := func(pattern string, status int, h func(http.ResponseWriter, *http.Request) (any, error)) api.Route {
		return api.Route{Pattern: pattern, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := h(w, r)
			if err != nil {
				x.Control.answer(w, err)
				return
			}
			code := status
			if _, ask := body.(*ConfirmCleanup); ask {
				code = http.StatusConflict
			}
			api.WriteJSON(w, code, body)
		})}
	}
	return []api.Route{
		on("GET /v1/docker/cleanup", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			how := readKept
			switch v := r.URL.Query().Get("fresh"); v {
			case "":
			case "1":
				how = readFresh
			default:
				return nil, ctlBad("fresh is 1 or not there.")
			}
			read, err := x.read(r.Context(), how)
			if err != nil {
				return nil, err
			}
			list := read.list()
			x.mu.Lock()
			defer x.mu.Unlock()
			if j := x.going(); j != nil {
				list.Job = j.ID
			}
			return list, nil
		}),
		on("POST /v1/docker/cleanup", http.StatusAccepted, func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q CleanupRequest
			if err := readControl(w, r, &q); err != nil {
				return nil, err
			}
			if token := r.URL.Query().Get("confirm"); token != "" {
				return x.confirmed(q.IDs, token, asker(r))
			}
			ask, err := x.ask(r.Context(), q.IDs)
			if err != nil {
				return nil, err
			}
			return ask, nil
		}),
		on("GET /v1/docker/cleanup/jobs/{id}", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return x.job(r.PathValue("id"))
		}),
		on("POST /v1/docker/cleanup/jobs/{id}/cancel", http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			return x.cancel(r.PathValue("id"))
		}),
	}
}
