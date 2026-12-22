package api

import (
	"net/http"
	"sync"
)

// uses keeps removals and running work apart: a tenant or snapshot that
// something works on cannot be removed, and nothing starts on one that is
// being removed. Both claims are made under one lock, so whichever comes
// first wins and the other gets 409 in_use. The zero value is ready.
type uses struct {
	mu       sync.Mutex
	held     map[*use]bool // running work
	removing map[*use]bool
}

// use is what a claim covers: a tenant, one of its jobs, or one snapshot.
// An empty job or tag means all of them.
type use struct {
	tenant, job, tag string
	what             string // for the message: "a restore", "a pull run"
}

func (u use) String() string {
	switch {
	case u.job == "":
		return u.tenant
	case u.tag == "":
		return u.tenant + "/" + u.job
	}
	return u.tenant + "/" + u.job + "@" + u.tag
}

func (u use) overlaps(o use) bool {
	same := func(a, b string) bool { return a == "" || b == "" || a == b }
	return u.tenant == o.tenant && same(u.job, o.job) && same(u.tag, o.tag)
}

func overlapping(in map[*use]bool, u use) *use {
	for o := range in {
		if o.overlaps(u) {
			return o
		}
	}
	return nil
}

// claim adds u to m; the function it returns takes it out again, once.
func (s *uses) claim(m *map[*use]bool, u use) (release func()) {
	if *m == nil {
		*m = map[*use]bool{}
	}
	in, p := *m, &u
	in[p] = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(in, p)
	}
}

func inUse(target, by use) error {
	return refuse(http.StatusConflict, "in_use", "%s of %s is running: cancel it first", by.what, target)
}

// hold claims u for work that runs until release is called. It is refused
// while u, or what holds it, is being removed.
func (s *uses) hold(u use) (release func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := overlapping(s.removing, u); r != nil {
		return nil, refuse(http.StatusConflict, "in_use", "%s is being removed", r)
	}
	return s.claim(&s.held, u), nil
}

// free is an in_use error while something works on u.
func (s *uses) free(u use) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := overlapping(s.held, u); h != nil {
		return inUse(u, *h)
	}
	return nil
}

// remove claims u for its removal, which ends when release is called. It is
// refused as free is.
func (s *uses) remove(u use) (release func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := overlapping(s.held, u); h != nil {
		return nil, inUse(u, *h)
	}
	return s.claim(&s.removing, u), nil
}

// Hold keeps a tenant's job from being removed while work on it runs, such
// as a pull: removing the tenant, or a snapshot of the job, answers 409
// in_use until release is called. An empty job means every job. what names
// the work in that answer ("a pull run"). Hold fails when the tenant is
// being removed now, so check that the tenant exists after Hold, not before.
func (s *Service) Hold(tenant, job, what string) (release func(), err error) {
	return s.uses.hold(use{tenant: tenant, job: job, what: what})
}
