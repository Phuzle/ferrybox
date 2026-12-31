package dns

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
)

// States of a Help.
const (
	HelpAdd     = "add"
	HelpChange  = "change"
	HelpRemove  = "remove"
	HelpNothing = "nothing"
	HelpCannot  = "cannot"
)

// Help is what would make an app's domain lead to its host. It is a
// proposal: the change goes through the same plan and yes as any other.
type Help struct {
	Domain string       `json:"domain"`
	State  string       `json:"state"`
	Zone   *ZoneAnswer  `json:"zone,omitempty"`
	Was    *apps.Record `json:"was,omitempty"`
	Want   *apps.Record `json:"want,omitempty"`
	Why    string       `json:"why"`
}

// help looks at the domain's last check and at the records there.
func (s *Service) help(ctx context.Context, domain string) (Help, error) {
	check, _, err := s.Apps.Store().DomainCheck(ctx, domain)
	if err != nil {
		return Help{}, err
	}
	h := Help{Domain: domain}
	switch check.State {
	case proxy.CheckMissing, proxy.CheckWrong:
	case proxy.CheckOK, proxy.CheckNoPorts:
		h.State, h.Why = HelpNothing, "The record is right: the domain leads to this host."
		return h, nil
	case proxy.CheckNoAddress:
		h.State, h.Why = HelpCannot, "ferrybox does not know this host's public address. Type it on the host's page first."
		return h, nil
	default:
		h.State, h.Why = HelpCannot, "The domain was not looked at yet. Look again first."
		return h, nil
	}
	p, dns, z, why, err := s.zoneFor(ctx, domain)
	if err != nil {
		return Help{}, err
	}
	if why != "" {
		h.State, h.Why = HelpCannot, why
		return h, nil
	}
	a := zoneAnswer(p, z)
	h.Zone = &a
	records, err := s.records(ctx, p, dns, z)
	if err != nil {
		return Help{}, err
	}
	propose(&h, z, records, check)
	return h, nil
}

// zoneFor is the public zone with the longest name that domain is in; why
// says why there is none to use.
func (s *Service) zoneFor(ctx context.Context, domain string) (p Provider, dns provider, zone apps.Zone, why string, err error) {
	list, err := s.providers(ctx)
	if err != nil {
		return p, nil, zone, "", err
	}
	if len(list) == 0 {
		return p, nil, zone, "Connect your DNS provider first.", nil
	}
	found, note := 0, ""
	for _, o := range list {
		d, err := s.open(ctx, o)
		var zones []apps.Zone
		if err == nil {
			zones, err = s.zonesOf(ctx, o, d)
		}
		if err != nil {
			// This one may have a longer name: with it unknown, no zone is
			// surely the right one.
			return p, nil, zone, "", fmt.Errorf("%s: %w", o.Name, err)
		}
		for _, z := range zones {
			switch {
			case !inZone(z.Name, domain):
			case z.Note != "":
				note = z.Name + " at " + o.Name + ": " + z.Note
			case len(z.Name) > len(zone.Name):
				p, dns, zone, found = o, d, z, 1
			case len(z.Name) == len(zone.Name):
				found++
			}
		}
	}
	switch {
	case found == 1:
		return p, dns, zone, "", nil
	case found > 1:
		return p, nil, zone, "Two of your DNS providers have " + zone.Name + ", and ferrybox can't tell which one the internet asks. Change the record on its page.", nil
	case note != "":
		return p, nil, zone, note, nil
	}
	return p, nil, zone, "None of your DNS providers has a zone for " + domain + ".", nil
}

// propose finds the smallest change that makes the domain lead to its host.
func propose(h *Help, zone apps.Zone, records []apps.Record, check apps.DomainCheck) {
	cannot := func(why string) { h.State, h.Why = HelpCannot, why }
	want := apps.Record{Name: h.Domain, Type: check.Want.Type, Values: check.Want.Values, TTL: check.Want.TTL}
	for _, r := range records {
		if r.Type == "NS" && r.Name != zone.Name && inZone(r.Name, h.Domain) {
			cannot("Other name servers answer for " + r.Name + " (an NS record hands it on). Change the record there.")
			return
		}
	}
	was := at(records, h.Domain, want.Type)
	if c := at(records, h.Domain, "CNAME"); c != nil {
		was = c
	}
	other := at(records, h.Domain, map[string]string{"A": "AAAA", "AAAA": "A"}[want.Type])
	switch {
	case was == nil:
		h.State, h.Want = HelpAdd, &want
		h.Why = "There is no " + want.Type + " record for " + h.Domain + " yet."
		return
	case was.ReadOnly != "":
		cannot("There is a record that ferrybox does not change. " + was.ReadOnly)
		return
	}
	want.TTL = was.TTL
	if !like(*was, want) {
		h.State, h.Was, h.Want = HelpChange, was, &want
		switch {
		case was.Type == "CNAME":
			h.Why = h.Domain + " is a CNAME to " + was.Values[0] + "."
		case was.Proxied && slices.Equal(sorted(was.Values), sorted(want.Values)):
			h.Why = "Cloudflare's proxy is in front of it. ferrybox gets the certificate itself, so visitors have to reach the host."
		default:
			h.Why = "The record leads to " + strings.Join(was.Values, ", ") + "."
		}
		return
	}
	if other != nil && (other.ReadOnly != "" || other.Proxied || explained(check.Have, was, other)) {
		if other.ReadOnly != "" {
			cannot("The " + want.Type + " record is right, but there is " + article(other.Type) + " too that ferrybox does not change. " + other.ReadOnly)
			return
		}
		h.State, h.Was = HelpRemove, other
		h.Why = "The " + want.Type + " record is right, but " + article(other.Type) + " sends some visitors to " + strings.Join(other.Values, ", ") + "."
		return
	}
	h.State = HelpNothing
	h.Why = "The record is right. DNS servers may still have the old one: look again in a while."
}

// explained: what DNS answers is what both records say, so nothing old is
// still around and it is the second record that leads elsewhere.
func explained(have []string, a, b *apps.Record) bool {
	theirs := false
	for _, v := range have {
		if slices.Contains(b.Values, v) {
			theirs = true
		} else if !slices.Contains(a.Values, v) {
			return false
		}
	}
	return theirs
}
