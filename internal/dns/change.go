package dns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// plan is a change that may be done: checked against what is there now.
type plan struct {
	p    Provider
	dns  provider
	zone apps.Zone
	// was is what is there now, whole; want what will be. nil: nothing.
	was, want *apps.Record
	undoOf    int64
	warnings  []string
}

func (p plan) name() string {
	if p.want != nil {
		return p.want.Name
	}
	return p.was.Name
}

// careful: one side is a type that needs a second yes.
func (p plan) careful() bool { return careful[typeOf(p.was)] || careful[typeOf(p.want)] }

// target is all a yes is for: the zone, exactly what is there (its sum) and
// exactly what will be.
func (p plan) target() string {
	type side struct {
		Name, Type, Sum string
		Values          []string
		TTL             int
		Proxied         bool
		Exactly         string // a way back: what the provider had
	}
	of := func(r *apps.Record) *side {
		if r == nil {
			return nil
		}
		d := &side{Name: r.Name, Type: r.Type, Sum: r.Sum, Values: r.Values, TTL: r.TTL, Proxied: r.Proxied}
		if r == p.want && r.Raw != nil {
			d.Exactly = sumOf(r.Raw)
		}
		return d
	}
	b, _ := json.Marshal(struct {
		Zone      string
		Was, Want *side
		Undo      int64
	}{zoneKey(p.p.ID, p.zone.ID), of(p.was), of(p.want), p.undoOf})
	return "dns-change " + string(b)
}

// plan checks a change and reads what is there. want with Raw is a way back
// to what the provider had: it is written as it was, unchecked but for guard.
func (s *Service) plan(ctx context.Context, key string, was, want *apps.Record, undoOf int64) (plan, error) {
	p := plan{undoOf: undoOf}
	if want != nil && want.Raw == nil {
		w, err := cleanWant(*want)
		if err != nil {
			// "SOA" has no values ferrybox checks: say what matters.
			if typ := strings.ToUpper(want.Type); typ == "SOA" {
				err = ErrProtected
			}
			return p, err
		}
		want = &w
	}
	if was != nil {
		w := *was
		w.Name = strings.ToLower(strings.TrimSuffix(w.Name, "."))
		if w.Sum == "" {
			return p, fmt.Errorf("%w: say which record it was (its sum)", ErrBad)
		}
		was = &w
	}
	var err error
	if p.p, p.dns, p.zone, err = s.zone(ctx, key); err != nil {
		return p, err
	}
	if err := guard(p.zone, was, want); err != nil {
		return p, err
	}
	name := (plan{was: was, want: want}).name()
	if err := s.settled(ctx, p.p.ID, p.zone.ID, name); err != nil {
		return p, err
	}
	records, err := s.records(ctx, p.p, p.dns, p.zone)
	if err != nil {
		return p, err
	}
	if p.was, err = compare(records, was, want); err != nil {
		return p, err
	}
	p.want = want
	if want != nil && want.Raw == nil {
		if err := p.dns.fits(want, p.was); err != nil {
			return p, err
		}
		if p.was != nil && like(*p.was, *want) {
			return p, ErrSame
		}
	}
	p.warnings = p.warn()
	return p, nil
}

// warn says what a person should know before a yes.
func (p plan) warn() []string {
	w := []string{}
	has := func(typ string) bool { return typeOf(p.was) == typ || typeOf(p.want) == typ }
	if p.was != nil && !p.was.Ours {
		w = append(w, "ferrybox did not make this record. Be sure that nothing else needs it as it is.")
	}
	if has("MX") {
		w = append(w, "It says where mail for "+p.name()+" goes. A mistake loses mail.")
	}
	if has("TXT") {
		w = append(w, "Texts prove who owns a domain and which servers may send its mail (SPF, DKIM, DMARC). A mistake sends mail to spam.")
	}
	if has("NS") {
		w = append(w, "It hands "+p.name()+" and all names below it to other name servers.")
	}
	if p.was != nil && p.want != nil && p.was.Type != p.want.Type {
		w = append(w, "The "+p.was.Type+" record goes and "+article(p.want.Type)+" takes its place, in one step.")
	}
	if p.was != nil && p.was.Proxied && (p.want == nil || !p.want.Proxied) {
		w = append(w, "Cloudflare's proxy no longer stands in front: visitors see the host's own address.")
	}
	if strings.HasPrefix(p.name(), "*.") {
		w = append(w, "It stands for every name below "+strings.TrimPrefix(p.name(), "*.")+" that has no record of its own.")
	}
	if p.zone.Note != "" {
		w = append(w, p.zone.Note)
	}
	return w
}

func article(typ string) string {
	if typ == "A" || typ == "AAAA" || typ == "MX" || typ == "NS" {
		return "an " + typ + " record"
	}
	return "a " + typ + " record"
}

// writeTime is how long a write and the looks after it may take.
const writeTime = 2 * time.Minute

// run does a plan that has its yes: keeps it, sends it once, looks again.
// The error is of a change that was certainly not done; how a sent one went
// is in the Change.
func (s *Service) run(ctx context.Context, p plan) (Change, error) {
	// The browser may go: what was sent is followed to its end.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTime)
	defer cancel()
	s.writing.Lock()
	defer s.writing.Unlock()
	if err := s.settled(ctx, p.p.ID, p.zone.ID, p.name()); err != nil {
		return Change{}, err
	}
	if p.undoOf != 0 {
		// Two yeses for one way back: the first was enough.
		if u, err := s.change(ctx, p.undoOf); err != nil || !u.CanUndo {
			return Change{}, errors.Join(apps.ErrChanged, err)
		}
	}
	c, err := s.addChange(ctx, Change{provider: p.p.ID, zoneID: p.zone.ID, ZoneName: p.zone.Name, Name: p.name(), Was: p.was, Want: p.want,
		State: StateWriting, UndoOf: p.undoOf, Made: s.now()})
	if err != nil {
		return c, err
	}
	defer s.changed()
	if p.want == nil {
		err = p.dns.Delete(ctx, p.zone, *p.was)
	} else {
		err = p.dns.Set(ctx, p.zone, p.was, *p.want)
	}
	var maybe errMaybe
	if err != nil && !errors.As(err, &maybe) {
		s.log.Warn("dns: a change was not done", "change", c.ID, "zone", c.ZoneName, "err", err)
		c.State, c.Error = StateNotDone, apps.Sentence(err.Error())
		return s.end(ctx, c), err
	}
	c = s.look(ctx, p, c, err)
	s.log.Info("dns: change", "change", c.ID, "zone", c.ZoneName, "name", c.Name, "type", c.fill().Type, "state", c.State)
	return s.end(ctx, c), nil
}

// end keeps c. A change whose end can't be kept stays "writing", which is
// unknown at the next start.
func (s *Service) end(ctx context.Context, c Change) Change {
	if c.State != StateUnknown {
		now := s.now()
		c.Ended = &now
	}
	if err := s.endChange(context.WithoutCancel(ctx), c); err != nil {
		s.log.Error("dns: keep a change", "change", c.ID, "err", err)
	}
	if kept, err := s.change(context.WithoutCancel(ctx), c.ID); err == nil {
		return kept
	}
	return c.fill()
}

// look reads the zone after a write until it shows what was wanted, or
// something else, or the looks are over. sent is the write's lost answer.
func (s *Service) look(ctx context.Context, p plan, c Change, sent error) Change {
	var failed error
	for _, wait := range s.waits {
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		records, err := s.records(ctx, p.p, p.dns, p.zone)
		if failed = err; err != nil {
			continue
		}
		if state := judge(records, &c); state != StateUnknown {
			c.State, c.Error = state, ""
			if state == StateOther {
				c.Error = "Something else is there now than ferrybox wrote: someone changed it at the same time. Look at the record."
			}
			return c
		}
	}
	c.State = StateUnknown
	switch {
	case failed != nil:
		c.Error = "ferrybox sent the change, but can't see whether it was done: " + apps.Sentence(failed.Error())
	case sent != nil:
		c.Error = "ferrybox sent the change and got no answer, and it is not there yet: " + apps.Sentence(sent.Error())
	default:
		c.Error = "The provider took the change, but still shows the record as before. Look again in a moment."
	}
	return c
}

// judge says what became of c by what is there now: done, other, or unknown
// while everything is as before. It keeps what is there in c.Now.
func judge(records []apps.Record, c *Change) string {
	var was, want *apps.Record // of the old type, of the new one
	if c.Was != nil {
		was = at(records, c.Name, c.Was.Type)
	}
	if c.Want != nil {
		want = at(records, c.Name, c.Want.Type)
	}
	twoTypes := c.Was != nil && c.Want != nil && c.Was.Type != c.Want.Type
	if c.Want == nil {
		c.Now = was
		switch {
		case was == nil:
			return StateDone
		case was.Sum == c.Was.Sum:
			return StateUnknown
		}
		return StateOther
	}
	c.Now = want
	if want != nil && like(*want, *c.Want) && want.ReadOnly == "" && !(twoTypes && was != nil) {
		return StateDone
	}
	before := want == nil
	if twoTypes {
		before = want == nil && was != nil && was.Sum == c.Was.Sum
	} else if c.Was != nil {
		before = was != nil && was.Sum == c.Was.Sum
	}
	if before {
		return StateUnknown
	}
	if c.Now == nil {
		c.Now = was
	}
	return StateOther
}

// late is how long after a change was made nothing of it can arrive any
// more: writeTime, and a minute.
const late = writeTime + time.Minute

// checkAgain looks at a change whose end is not known. It never writes.
func (s *Service) checkAgain(ctx context.Context, id int64) (Change, error) {
	s.writing.Lock()
	defer s.writing.Unlock()
	c, err := s.change(ctx, id)
	if err != nil || c.State != StateUnknown {
		return c, err
	}
	p, dns, zone, err := s.zone(ctx, c.Zone)
	if err != nil {
		return c, err
	}
	records, err := s.records(ctx, p, dns, zone)
	if err != nil {
		return c, err
	}
	defer s.changed()
	switch state := judge(records, &c); {
	case state == StateDone:
		c.State, c.Error = state, ""
	case state == StateOther:
		c.State, c.Error = state, "Something else is there now than ferrybox wrote: someone changed it since. Look at the record."
	case s.now().Sub(c.Made) >= late:
		c.State, c.Error = StateNotDone, "The change never arrived: the record is as before."
	default:
		c.Error = "It is not there yet. A request without an answer can still arrive: look again in a few minutes."
	}
	return s.end(ctx, c), nil
}

// undo plans the way back of a change: what is there must be what the
// change left, and it becomes what was there before, exactly.
func (s *Service) undo(ctx context.Context, id int64) (plan, error) {
	c, err := s.change(ctx, id)
	if err != nil {
		return plan{}, err
	}
	switch {
	case c.UndoneBy != 0:
		return plan{}, fmt.Errorf("%w: this change was undone already", ErrSame)
	case c.State != StateDone:
		return plan{}, fmt.Errorf("%w: only a change that was done can be undone", ErrBad)
	}
	return s.plan(ctx, c.Zone, c.Now, c.Was, c.ID)
}

// Own is the DNS of a provider for ferrybox's own work, without a person:
// it makes records, and changes or deletes only those that ferrybox made
// and nobody changed since. MX, TXT and NS are always a person's.
func (s *Service) Own(ctx context.Context, provider int64) (apps.DNS, error) {
	p, err := s.providerByID(ctx, provider)
	if err != nil {
		return nil, err
	}
	dns, err := s.open(ctx, p)
	if err != nil {
		return nil, err
	}
	return own{dns, s, p}, nil
}

type own struct {
	provider
	s *Service
	p Provider
}

func (o own) Records(ctx context.Context, zone apps.Zone) ([]apps.Record, error) {
	return o.s.records(ctx, o.p, o.provider, zone)
}

func (o own) Set(ctx context.Context, zone apps.Zone, was *apps.Record, want apps.Record) error {
	want.Raw = nil
	return o.do(ctx, zone, was, &want)
}

func (o own) Delete(ctx context.Context, zone apps.Zone, r apps.Record) error {
	return o.do(ctx, zone, &r, nil)
}

func (o own) do(ctx context.Context, zone apps.Zone, was, want *apps.Record) error {
	if careful[typeOf(was)] || careful[typeOf(want)] {
		return ErrNotOurs
	}
	p, err := o.s.plan(ctx, zoneKey(o.p.ID, zone.ID), was, want, 0)
	if err != nil {
		return err
	}
	if p.was != nil && !p.was.Ours {
		return ErrNotOurs
	}
	c, err := o.s.run(ctx, p)
	if err == nil && c.State != StateDone {
		err = errors.New(c.Error)
	}
	return err
}
