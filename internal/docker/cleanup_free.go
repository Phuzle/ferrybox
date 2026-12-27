package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/history"
)

// freeOrder is the order in which things go. The build cache is last: what it
// has in common with an image comes free only once the image is gone.
var freeOrder = []string{CleanContainers, CleanImages, CleanVolumes, CleanCache}

// States of a CleanupJob.
const (
	CleanChecking  = "checking"  // reads again what there is
	CleanFreeing   = "freeing"   // removes one after the other
	CleanMeasuring = "measuring" // asks Docker what came free
	CleanDone      = "done"      // the end, also when some was skipped or failed
	CleanCancelled = "cancelled" // the end: the rest stays
	CleanFailed    = "failed"    // the end: it could not go on, see error
)

// States of a CleanupResult.
const (
	ItemWaiting = "waiting"
	ItemFreeing = "freeing"
	ItemRemoved = "removed"
	ItemSkipped = "skipped" // left alone, see why
	ItemFailed  = "failed"  // Docker did not do it, see why
	ItemLeft    = "left"    // not reached
)

// CleanupResult is what became of one item.
type CleanupResult struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
}

// CleanupJob is the body of GET /v1/docker/cleanup/jobs/{id}.
type CleanupJob struct {
	ID    string          `json:"id"`
	State string          `json:"state"`
	Items []CleanupResult `json:"items"`
	// Size is what was expected to come free, and Freed what did. Measured:
	// Docker was asked for it again; else it is what the removed items took.
	Size        int64      `json:"size"`
	Freed       int64      `json:"freed"`
	Measured    bool       `json:"measured"`
	Started     time.Time  `json:"started"`
	Ended       *time.Time `json:"ended"`
	Cancellable bool       `json:"cancellable"`
	Error       string     `json:"error,omitempty"`
}

// count is how many items ended like that.
func (j *CleanupJob) count(state string) int {
	n := 0
	for _, i := range j.Items {
		if i.State == state {
			n++
		}
	}
	return n
}

// cleanJob is a CleanupJob and what is needed to do it. Its CleanupJob is
// guarded by Cleanup.mu.
type cleanJob struct {
	CleanupJob
	by        string
	cancelled bool
}

// view is a copy that does not change any more. Callers hold mu.
func (j *cleanJob) view() CleanupJob {
	out := j.CleanupJob
	out.Items = slices.Clone(j.Items)
	return out
}

// going is the job that goes on, if any. Callers hold mu.
func (x *Cleanup) going() *cleanJob {
	if n := len(x.jobs); n > 0 && x.jobs[n-1].Ended == nil {
		return x.jobs[n-1]
	}
	return nil
}

// begin starts to free items. Callers hold mu.
func (x *Cleanup) begin(items []cleanItem, by string) (CleanupJob, error) {
	if x.stopped {
		return CleanupJob{}, errStopping()
	}
	if x.going() != nil {
		return CleanupJob{}, ctlRefuse(http.StatusConflict, "busy", "ferrybox is freeing space already. Wait until it is done.")
	}
	leave, err := x.Control.turns.join("space on Docker's disk is being freed")
	if err != nil {
		return CleanupJob{}, err
	}
	id := make([]byte, 8)
	rand.Read(id)
	j := &cleanJob{by: by, CleanupJob: CleanupJob{ID: hex.EncodeToString(id), State: CleanChecking, Started: x.Control.Now().UTC(), Cancellable: true}}
	for _, i := range items {
		j.Items = append(j.Items, CleanupResult{ID: i.ID, Group: i.Group, Name: i.Name, Size: i.Size, State: ItemWaiting})
		j.Size += i.Size
	}
	x.jobs = append(x.jobs, j)
	if n := len(x.jobs) - cleanupJobs; n > 0 {
		x.jobs = slices.Delete(x.jobs, 0, n)
	}
	x.wg.Go(func() {
		defer leave()
		x.free(j, items)
	})
	return j.view(), nil
}

func (x *Cleanup) set(j *cleanJob, change func(*CleanupJob)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	change(&j.CleanupJob)
}

// free does a job.
func (x *Cleanup) free(j *cleanJob, items []cleanItem) {
	// Not the list that was shown: that can be minutes old.
	before, err := x.read(x.ctx, readNew)
	if err != nil {
		x.finish(j, items, before, err)
		return
	}
	for n, i := range items {
		x.mu.Lock()
		over := j.cancelled || x.stopped
		if !over {
			j.State, j.Items[n].State = CleanFreeing, ItemFreeing
		}
		x.mu.Unlock()
		if over {
			break
		}
		did, err := x.freeOne(before, i)
		x.set(j, func(c *CleanupJob) {
			c.Items[n].State, c.Items[n].Why = did.State, did.Why
			if did.Size > 0 {
				c.Items[n].Size = did.Size
			}
		})
		if err != nil {
			x.finish(j, items, before, err)
			return
		}
	}
	x.finish(j, items, before, nil)
}

// freeOne removes one thing, if it is still as it was shown and nothing uses
// it. The error is for when Docker is not there any more, so that there is no
// use in going on.
func (x *Cleanup) freeOne(before *cleanRead, i cleanItem) (CleanupResult, error) {
	skip := func(format string, a ...any) (CleanupResult, error) {
		return CleanupResult{State: ItemSkipped, Why: fmt.Sprintf(format, a...)}, nil
	}
	is := before.find(i.ID)
	if is == nil {
		if _, there := before.there[i.ID]; there || i.Group == CleanCache {
			return skip("It is in use now.")
		}
		return skip("It was gone already.")
	}
	if is.stamp != i.stamp {
		return skip("It changed since you saw it.")
	}
	if is.Kept != "" && i.Kept == "" {
		return skip("%s: it was not when you were asked.", is.Kept)
	}
	ctx, cancel := context.WithTimeout(x.ctx, cleanupLimit)
	defer cancel()
	size, off := int64(0), []string(nil)
	why, err := x.inUse(ctx, before.cl, i)
	if err == nil && why == "" {
		switch i.Group {
		case CleanContainers:
			// Neither its volumes nor by force: if it was started just now,
			// Docker says no.
			err = before.cl.Do(ctx, http.MethodDelete, "/containers/"+i.ref, url.Values{"v": {"0"}, "force": {"0"}}, nil, nil)
		case CleanImages:
			why, off, err = x.freeImage(ctx, before.cl, i)
		case CleanVolumes:
			err = before.cl.Do(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(i.ref), url.Values{"force": {"0"}}, nil, nil)
		case CleanCache:
			var did struct {
				CachesDeleted  []string
				SpaceReclaimed int64
			}
			err = before.cl.Do(ctx, http.MethodPost, "/build/prune", url.Values{"all": {"1"}, "filters": {pruneFilter(i.ref)}}, nil, &did)
			if size = did.SpaceReclaimed; err == nil && len(did.CachesDeleted) == 0 {
				why = "Docker kept it: a build or an image uses it."
			}
		}
	}
	var said *APIError
	switch {
	case len(off) > 0 && err == nil && why != "":
		return CleanupResult{State: ItemFailed, Why: withoutNames(why, off)}, nil // not skipped: something was done
	case err == nil && why == "":
		return CleanupResult{State: ItemRemoved, Size: size}, nil
	case err == nil:
		return skip("%s", why)
	case IsNotFound(err):
		return skip("It was gone already.")
	case IsConflict(err):
		return skip("%s", x.Control.explain(err).Refusal.Error)
	case errors.As(err, &said):
		return CleanupResult{State: ItemFailed, Why: x.Control.explain(err).Refusal.Error}, nil
	}
	// Docker did not answer, so it can have done it or not.
	lost := CleanupResult{State: ItemFailed, Why: "Docker did not answer, so it is not known whether it is gone."}
	if x.ctx.Err() != nil {
		lost.Why = "ferrybox was stopped, so it is not known whether it is gone."
		return lost, err
	}
	pctx, cancel := context.WithTimeout(x.ctx, 10*time.Second)
	defer cancel()
	if before.cl.Ping(pctx) != nil {
		return lost, err
	}
	return lost, nil
}

// inUse looks once more, right before i goes: why it has to stay, or "".
func (x *Cleanup) inUse(ctx context.Context, cl *Client, i cleanItem) (string, error) {
	const changed = "It changed since you saw it."
	if i.Group == CleanCache {
		return "", nil // Docker leaves out what is in use
	}
	if i.Group == CleanContainers {
		b, err := ctlInspect(ctx, cl, i.ref)
		switch {
		case err != nil:
			return "", err
		case b.state() != StateStopped:
			return "It is " + b.state() + " now.", nil
		case b.ID != i.ref || boxStamp(b) != i.stamp:
			return changed, nil
		}
		return "", nil
	}
	list, err := allBoxes(ctx, cl)
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(list, func(b cleanBox) bool {
		if i.Group == CleanVolumes {
			return b.hasVolume(i.ref)
		}
		return b.hasImage(i.known)
	})
	if at >= 0 {
		return fmt.Sprintf("The container %s uses it now.", x.Control.words(list[at].name())), nil
	}
	if x.Control.willUse(i) {
		return "A container that is being started will use it.", nil
	}
	if i.Group == CleanVolumes {
		var v struct{ Name, CreatedAt string }
		if err := cl.Get(ctx, "/volumes/"+url.PathEscape(i.ref), nil, &v); err != nil {
			return "", err
		}
		if v.Name != i.ref || !strings.HasPrefix(i.stamp, fmt.Sprintf("%q ", v.CreatedAt)) {
			return changed, nil
		}
		return "", nil
	}
	id, tags, err := imageNow(ctx, cl, i.ref)
	if err == nil && (id != i.ref || imageStamp(tags) != i.stamp) {
		return changed, nil
	}
	return "", err
}

func imageNow(ctx context.Context, cl *Client, ref string) (id string, tags []string, err error) {
	var m struct {
		ID       string `json:"Id"`
		RepoTags []string
	}
	err = cl.Get(ctx, "/images/"+url.PathEscape(ref)+"/json", nil, &m)
	return m.ID, m.RepoTags, err
}

// willUse says whether a container that ferrybox is starting needs i: until
// its image is downloaded, Docker does not know of it.
func (c *Control) willUse(i cleanItem) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.runs, func(j *runJob) bool {
		if j.over() {
			return false
		}
		if i.Group == CleanVolumes {
			return slices.ContainsFunc(j.mounts, func(m RunMount) bool { return m.Volume == i.ref })
		}
		return slices.Contains(i.known, withTag(j.Image))
	})
}

// freeImage takes an image's names off, all but one, and then removes it with
// that. By its ID Docker refuses while there are several, but for with force;
// and it refuses it, too, when it got another name meanwhile.
func (x *Cleanup) freeImage(ctx context.Context, cl *Client, i cleanItem) (why string, off []string, err error) {
	// Its parents stay: they were not in the list.
	q := url.Values{"force": {"0"}, "noprune": {"1"}}
	for n := 1; n < len(i.names); n++ {
		name := i.names[n]
		id, _, err := imageNow(ctx, cl, name)
		if IsNotFound(err) || err == nil && id != i.ref {
			err = nil
			why = "It changed since you saw it."
		} else if err == nil {
			err = cl.Do(ctx, http.MethodDelete, "/images/"+url.PathEscape(name), q, nil, nil)
		}
		if err != nil || why != "" {
			return why, off, x.namesOff(err, off)
		}
		off = append(off, name)
	}
	err = cl.Do(ctx, http.MethodDelete, "/images/"+url.PathEscape(i.ref), q, nil, nil)
	return "", off, x.namesOff(err, off)
}

func withoutNames(why string, off []string) string {
	if why != "" && len(off) > 0 {
		why += " It is not named " + strings.Join(off, ", ") + " any more."
	}
	return why
}

// namesOff says so when an image stays and lost names.
func (x *Cleanup) namesOff(err error, off []string) error {
	var said *APIError
	if len(off) == 0 || !errors.As(err, &said) {
		return err
	}
	return &APIError{Status: http.StatusInternalServerError, Message: withoutNames(strings.TrimSuffix(said.Error(), ".")+".", off)}
}

// finish asks Docker what came free and ends the job. broke is why it could
// not go on.
func (x *Cleanup) finish(j *cleanJob, items []cleanItem, before *cleanRead, broke error) {
	x.mu.Lock()
	j.Cancellable = false
	some := false
	for n := range j.Items {
		switch j.Items[n].State {
		case ItemWaiting:
			j.Items[n].State = ItemLeft
		case ItemRemoved, ItemFailed:
			some = true
		}
	}
	if some {
		x.last = nil // it is not so any more
	}
	measure := some && broke == nil && !x.stopped
	if measure {
		j.State = CleanMeasuring
	}
	x.mu.Unlock()
	if some {
		x.Control.Engine.Refresh()
	}
	var after *cleanRead
	if measure {
		after, _ = x.read(x.ctx, readNew)
	}

	x.mu.Lock()
	j.Freed, j.Measured = freed(j.Items, items, before, after)
	now := x.Control.Now().UTC()
	j.Ended = &now
	switch {
	case broke != nil:
		j.State, j.Error = CleanFailed, x.Control.explain(broke).Refusal.Error
	case x.stopped:
		j.State, j.Error = CleanFailed, "ferrybox was stopped before all of it was done."
	case j.cancelled && j.count(ItemLeft) > 0:
		j.State = CleanCancelled
	default:
		j.State = CleanDone
	}
	is, by := j.view(), j.by
	x.mu.Unlock()
	x.record(is, items, by)
}

// freed is what came free. Containers and volumes are what they were, once
// they are gone; images and the build cache share layers, so of them only
// what all of it took before and takes now can tell. What Docker still has is
// corrected in results.
func freed(results []CleanupResult, items []cleanItem, before, after *cleanRead) (n int64, measured bool) {
	layers := false
	for i := range results {
		r := &results[i]
		if after != nil && r.State != ItemSkipped && r.State != ItemLeft && r.Group != CleanCache {
			stamp, there := after.there[r.ID]
			switch again := before.there[r.ID] != stamp; {
			case there && !again && r.State == ItemRemoved:
				r.State, r.Why = ItemFailed, "Docker said yes, but it is still there."
			case !there && r.State == ItemFailed:
				r.State, r.Why = ItemRemoved, ""
			}
		}
		if r.State != ItemRemoved {
			continue
		}
		if r.Group == CleanImages || r.Group == CleanCache {
			layers = true
			if after == nil {
				n += r.Size
			}
			continue
		}
		size := items[i].Size
		if is := before.find(r.ID); is != nil {
			size = is.Size
		}
		n += size
	}
	if after == nil {
		return n, false
	}
	if layers {
		n += max(0, before.shared-after.shared)
	}
	return n, true
}

// record writes the one line of the timeline. Nothing is said when nothing
// was done.
func (x *Cleanup) record(j CleanupJob, items []cleanItem, by string) {
	removed, failed := j.count(ItemRemoved), j.count(ItemFailed)
	e := history.Event{Kind: history.Docker, Object: "Cleanup", Result: history.OK, Link: "/docker/cleanup",
		Text: "Freed " + amountText(j.Freed, !j.Measured) + " of Docker's disk" + onHost(x.Control.Host) + " " + by}
	parts := []string{}
	names := map[string][]string{}
	for n, r := range j.Items {
		if r.State != ItemRemoved {
			continue
		}
		name := r.Name
		if items[n].volume != "" {
			name = items[n].volume
		}
		names[r.Group] = append(names[r.Group], name)
	}
	// Those that cannot be brought back first, by name: it is cut if long.
	for _, k := range []struct{ group, one, many string }{{CleanVolumes, "volume", "volumes"}, {CleanContainers, "container", "containers"}, {CleanImages, "image", "images"}} {
		switch list := names[k.group]; {
		case len(list) == 0:
		case len(list) == 1:
			parts = append(parts, k.one+" "+list[0])
		case k.group == CleanImages:
			parts = append(parts, fmt.Sprintf("%d %s", len(list), k.many))
		default:
			parts = append(parts, fmt.Sprintf("%d %s (%s)", len(list), k.many, strings.Join(list, ", ")))
		}
	}
	if len(names[CleanCache]) > 0 {
		parts = append(parts, "build cache")
	}
	if n := j.count(ItemSkipped); n > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", n))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if n := j.count(ItemLeft); n > 0 {
		parts = append(parts, fmt.Sprintf("%d not reached", n))
	}
	e.Detail = strings.Join(parts, ", ")
	args := []any{"job", j.ID, "state", j.State, "freed", j.Freed, "removed", removed, "failed", failed}
	for _, r := range j.Items { // the timeline has no reasons
		if r.State == ItemFailed {
			x.Control.log.Warn("docker: could not free "+r.ID, "why", r.Why)
		}
	}
	if j.Error != "" {
		args = append(args, "err", j.Error)
	}
	x.Control.log.Info("docker: cleanup ended", args...)
	if removed == 0 {
		if failed == 0 && j.State != CleanFailed {
			return
		}
		e.Result, e.Text = history.Failed, "Could not free space on Docker's disk "+by
	}
	if x.Control.History != nil {
		x.Control.History.Record(e)
	}
}

var errNoCleanup = ctlRefuse(http.StatusNotFound, "not_found", "ferrybox does not know this cleanup. It forgets them when it starts again.")

func (x *Cleanup) named(id string) *cleanJob {
	at := slices.IndexFunc(x.jobs, func(j *cleanJob) bool { return j.ID == id })
	if at < 0 {
		return nil
	}
	return x.jobs[at]
}

func (x *Cleanup) job(id string) (CleanupJob, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if j := x.named(id); j != nil {
		return j.view(), nil
	}
	return CleanupJob{}, errNoCleanup
}

// cancel ends a job before its next item.
func (x *Cleanup) cancel(id string) (CleanupJob, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	j := x.named(id)
	if j == nil {
		return CleanupJob{}, errNoCleanup
	}
	if !j.Cancellable {
		return CleanupJob{}, ctlRefuse(http.StatusConflict, "too_late", "There is nothing left to cancel.")
	}
	j.cancelled, j.Cancellable = true, false
	return j.view(), nil
}

const cleanActivity = activity.KindDockerCleanup + ":"

// Activity implements activity.Source: the jobs. The one that goes on also
// holds an update back (selfupdate.ActivityBusy).
func (x *Cleanup) Activity() []activity.Item {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := []activity.Item{}
	for _, j := range x.jobs {
		it := activity.Item{ID: cleanActivity + j.ID, Kind: activity.KindDockerCleanup, Ref: j.ID, Title: "Free space on Docker's disk",
			State: activity.Running, Started: j.Started, Updated: j.Started, Link: "/docker/cleanup", Actions: []string{}}
		if j.Cancellable {
			it.Actions = append(it.Actions, activity.Cancel)
		}
		if j.Ended != nil {
			it.Updated = *j.Ended
		}
		switch j.State {
		case CleanChecking:
			it.Detail = "Looking at what is still unused"
		case CleanFreeing:
			gone := len(j.Items) - j.count(ItemWaiting) - j.count(ItemFreeing)
			it.Detail = fmt.Sprintf("%d of %d", min(gone+1, len(j.Items)), len(j.Items))
		case CleanMeasuring:
			it.Detail = "Asking Docker how much came free"
		case CleanDone:
			it.State, it.Detail = activity.Done, "Freed "+amountText(j.Freed, !j.Measured)
			if n := j.count(ItemFailed); n > 0 {
				it.State, it.Detail = activity.Failed, fmt.Sprintf("%s, %d failed", it.Detail, n)
			}
			if n := j.count(ItemSkipped); n > 0 {
				it.Detail += fmt.Sprintf(", %d skipped", n)
			}
		case CleanCancelled:
			it.State, it.Detail = activity.Stopped, "Freed "+amountText(j.Freed, !j.Measured)
		case CleanFailed:
			it.State, it.Detail = activity.Failed, j.Error
		}
		out = append(out, it)
	}
	return out
}

// Act implements activity.Source.
func (x *Cleanup) Act(_ context.Context, id, action string) error {
	job, ok := strings.CutPrefix(id, cleanActivity)
	if !ok {
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	}
	if action != activity.Cancel {
		return fmt.Errorf("%w: %s", activity.ErrAction, action)
	}
	switch _, err := x.cancel(job); err {
	case nil:
		return nil
	case error(errNoCleanup):
		return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
	default:
		return fmt.Errorf("%w: %v", activity.ErrAction, err)
	}
}
