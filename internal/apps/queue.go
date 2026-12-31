package apps

import (
	"slices"
	"sync"
)

// Queue holds the deployments that wait for their host: one deployment at a
// time per host (the host's lock is the last word, this keeps ferrybox from
// starting helpers that would only wait). Production goes before other
// environments, then the oldest first. A running deployment is never
// interrupted. A newer waiting deployment of an environment takes the place
// of an older waiting one, which ends as stopped with CodeReplaced.
type Queue struct {
	mu      sync.Mutex
	running map[string]int64
	waiting map[string][]Queued
}

// Queued is a deployment in the queue.
type Queued struct {
	ID          int64
	App         string
	Environment string
}

func (q Queued) production() bool { return q.Environment == DefaultEnvironment }

// Add puts d in host's queue and gives the ids it replaced.
func (q *Queue) Add(host string, d Queued) (replaced []int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.waiting == nil {
		q.waiting, q.running = map[string][]Queued{}, map[string]int64{}
	}
	list := q.waiting[host]
	list = slices.DeleteFunc(list, func(o Queued) bool {
		if o.App == d.App && o.Environment == d.Environment && o.ID < d.ID {
			replaced = append(replaced, o.ID)
			return true
		}
		return false
	})
	list = append(list, d)
	slices.SortStableFunc(list, func(a, b Queued) int {
		if a.production() != b.production() {
			if a.production() {
				return -1
			}
			return 1
		}
		return int(a.ID - b.ID)
	})
	q.waiting[host] = list
	return replaced
}

// Next gives the deployment to start on host, if the host runs none, and
// marks it running.
func (q *Queue) Next(host string) (Queued, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, busy := q.running[host]; busy || len(q.waiting[host]) == 0 {
		return Queued{}, false
	}
	d := q.waiting[host][0]
	q.waiting[host] = q.waiting[host][1:]
	q.running[host] = d.ID
	return d, true
}

// Running marks a deployment as running on host without going through the
// queue: one found running after ferrybox started again.
func (q *Queue) Running(host string, id int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running == nil {
		q.waiting, q.running = map[string][]Queued{}, map[string]int64{}
	}
	q.running[host] = id
}

// Done frees host after deployment id ended.
func (q *Queue) Done(host string, id int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running[host] == id {
		delete(q.running, host)
	}
}

// Remove takes a waiting deployment out (stopped by the user); false when it
// is not waiting.
func (q *Queue) Remove(id int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for host, list := range q.waiting {
		if i := slices.IndexFunc(list, func(d Queued) bool { return d.ID == id }); i >= 0 {
			q.waiting[host] = slices.Delete(list, i, i+1)
			return true
		}
	}
	return false
}

// Busy says which deployment runs on host, if any.
func (q *Queue) Busy(host string) (int64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	id, ok := q.running[host]
	return id, ok
}
