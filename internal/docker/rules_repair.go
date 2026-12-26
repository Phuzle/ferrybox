package docker

import (
	"errors"
	"fmt"
	"time"

	"github.com/Phuzle/ferrybox/internal/notify"
)

// The automatic repair. It does what `ferrybox docker repair` does: a new
// connection to the virtual machine. It restarts nothing, and there is no
// other step after it: when it does not help, the user is told.

const (
	// awayFor is how long Docker is unreachable before it is repaired: a
	// connection can come back by itself.
	awayFor = 30 * time.Second
	// wellFor is how long Docker has to answer before a broken connection is
	// a new outage, with tries of its own.
	wellFor = 10 * time.Minute
	// roundsApart is more than there is between two rounds, unless this
	// computer slept.
	roundsApart = 45 * time.Second
)

// repairWaits are the pauses before each try, after the last one. There are no
// more tries than these.
var repairWaits = []time.Duration{0, 2 * time.Minute, 10 * time.Minute}

// awayWatch is what the rules saw of a broken connection.
type awayWatch struct {
	since, seen time.Time
	// kept: this outage is written down, for the dry run.
	kept bool
	// said: the log has it that it was outside of the hours.
	said bool
}

// lookAway watches the connection. Call it with mu held.
func (x *Rules) lookAway(s Snapshot, now time.Time) {
	r, a := x.rules[repairRule], &x.away
	if r == nil {
		return // a server
	}
	if s.Status.Health != Unreachable || s.Status.Provider != ProviderColima {
		if a.kept {
			began := a.since
			x.wg.Go(func() {
				if err := x.db.outageEnded(began, now); err != nil {
					x.log.Warn("docker: an outage could not be saved", "err", err)
				}
			})
		}
		*a = awayWatch{}
		if s.Status.Health == Healthy && r.stop == nil && (r.state.Tries > 0 || r.state.Told) && now.Sub(s.Status.Since) >= wellFor {
			r.state.Tries, r.state.Tried, r.state.Told = 0, time.Time{}, false
			x.wg.Go(func() { x.save(r) })
		}
		return
	}
	if gap := now.Sub(a.seen); a.since.IsZero() || gap > roundsApart || gap < 0 {
		// Broken from now on, as far as was seen: before that nobody looked.
		*a = awayWatch{since: now}
	}
	a.seen = now
	if now.Sub(a.since) < awayFor {
		return
	}
	if !a.kept {
		a.kept = true
		began := a.since
		x.wg.Go(func() {
			if err := x.db.outageBegan(began); err != nil {
				x.log.Warn("docker: an outage could not be saved", "err", err)
			}
		})
	}
	if !r.on || r.stop != nil || r.state.Told {
		return
	}
	if r.state.Tries >= len(repairWaits) {
		x.begin(r, func(j job) { j.giveUp("The connection to Docker keeps breaking") })
		return
	}
	if now.Sub(r.state.Tried) < repairWaits[r.state.Tries] {
		return
	}
	if from, ok := parseClock(r.set.From); ok {
		to, _ := parseClock(r.set.To)
		if !within(now.In(x.zone()), from, to) {
			if !a.said {
				a.said = true
				x.wg.Go(func() {
					x.note(r, ruleSkipped, "Did not repair the connection: it is outside of the hours you set")
				})
			}
			return
		}
	}
	x.begin(r, job.repair)
}

// repair is one try.
func (j job) repair() {
	// Counted first: ferrybox may end in the middle.
	j.mu.Lock()
	before := j.r.state
	j.r.state.Tries++
	j.r.state.Tried = j.now()
	n := j.r.state.Tries
	j.mu.Unlock()
	j.save(j.r)
	did, err := j.Control.repair(j.ctx, j.by())
	var no *ctlError
	if errors.As(err, &no) && no.Code != "failed" {
		// Docker answers already, or somebody repairs it now: that was no try.
		j.mu.Lock()
		if j.r.state.Tries == n {
			j.r.state = before
		}
		j.mu.Unlock()
		j.save(j.r)
		return
	}
	if err == nil {
		text := j.note(j.r, ruleDid, "Repaired the connection. No container was restarted%s", lostText(did))
		sev := notify.Success
		if len(did.Lost) > 0 {
			sev = notify.Warning
		}
		// Who was alerted hears from the alert that it is over.
		quiet := len(did.Lost) == 0 && j.Alerted != nil && j.Alerted()
		j.tell(j.r, sev, "Docker works again", text, "", quiet)
		return
	}
	j.note(j.r, ruleFailed, "Try %d of %d did not help: %s", n, len(repairWaits), j.Control.explain(err).Refusal.Error)
	if n >= len(repairWaits) {
		j.giveUp(fmt.Sprintf("ferrybox tried %d times to repair the connection to Docker, and could not", n))
	}
}

// giveUp tells the user, once.
func (j job) giveUp(what string) {
	j.mu.Lock()
	if j.r.state.Told {
		j.mu.Unlock()
		return
	}
	j.r.state.Told = true
	j.mu.Unlock()
	j.save(j.r)
	j.note(j.r, ruleFailed, "%s. It stops trying", what)
	j.tell(j.r, notify.Error, "Docker can't be reached", what+". Your containers may still run. Nothing was restarted.", "/docker/colima", false)
}
