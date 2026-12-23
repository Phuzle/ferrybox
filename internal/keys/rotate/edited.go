package rotate

import (
	"maps"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/sshm"
)

// editWait is how long an answer waits for a check of the ssh configuration.
// A slower one is in the next answer.
const editWait = time.Second

// editCheck says which servers of a rotation no longer wait for the user's
// edit, for one state of the configuration files.
type editCheck struct {
	stamps map[string]sshm.Stamp
	done   chan struct{}
	edited map[int]bool // read it after done
}

// markEdited sets Edited on the servers of rot that a resume can finish now.
// ssh is only asked again when a configuration file has changed: the
// dashboard asks for rotations every few seconds, and a "Match exec" runs a
// command each time. It is a hint; a resume checks again.
func (s *Service) markEdited(rot *Rotation) {
	if !slices.ContainsFunc(rot.Servers, func(sv Server) bool { return sv.State == NeedsEdit }) {
		return
	}
	c, err := sshm.Load(s.Paths)
	if err != nil {
		return // a file that is being written, or broken: nothing to say
	}
	s.mu.Lock()
	chk := s.edits[rot.ID]
	if chk == nil || !maps.Equal(chk.stamps, c.Stamps) {
		if s.ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		chk = &editCheck{stamps: c.Stamps, done: make(chan struct{}), edited: map[int]bool{}}
		s.edits[rot.ID] = chk
		servers := slices.Clone(rot.Servers)
		s.wg.Go(func() {
			defer close(chk.done)
			s.checkEdited(rot.Old, servers, chk.edited)
		})
	}
	s.mu.Unlock()
	t := time.NewTimer(editWait)
	defer t.Stop()
	select {
	case <-chk.done:
	case <-t.C:
		return
	}
	for i := range rot.Servers {
		sv := &rot.Servers[i]
		sv.Edited = sv.State == NeedsEdit && chk.edited[sv.ID]
	}
}

func (s *Service) checkEdited(oldID string, servers []Server, edited map[int]bool) {
	old, err := s.m.Resolve(oldID)
	if err != nil {
		return
	}
	hosts, err := s.names()
	if err != nil {
		return
	}
	f, err := newFinder(s.Remote, s.Paths.Home, old)
	if err != nil {
		return
	}
	for i := range servers {
		if servers[i].State != NeedsEdit {
			continue
		}
		own, users, err := usingOld(s.ctx, f, hosts, &servers[i])
		edited[servers[i].ID] = err == nil && len(own)+len(users) == 0
	}
}
