package dns

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
)

// ErrTaken: another provider has the name.
var ErrTaken = errors.New("there is a DNS provider of that name already")

// addProvider reads the zones and one zone's records with a new token or
// profile, and keeps it only when that worked.
func (s *Service) addProvider(ctx context.Context, kind, name, profile string, token []byte) (Provider, []apps.Zone, error) {
	p := Provider{Kind: kind, Name: strings.TrimSpace(name), Profile: profile, Created: s.now().UTC()}
	none := func(err error) (Provider, []apps.Zone, error) { return Provider{}, nil, err }
	if p.Name == "" || len(p.Name) > 60 || clip(p.Name, 60) != p.Name {
		return none(fmt.Errorf("%w: a name is 1 to 60 characters", ErrBad))
	}
	list, err := s.providers(ctx)
	if err != nil {
		return none(err)
	}
	for _, o := range list {
		if strings.EqualFold(o.Name, p.Name) {
			return none(fmt.Errorf("%w: %s", ErrTaken, o.Name))
		}
	}
	var dns provider
	switch kind {
	case KindCloudflare:
		token = bytes.TrimSpace(token)
		if !tokenRE.Match(token) {
			return none(fmt.Errorf("%w: that is not a Cloudflare API token", ErrBad))
		}
		dns = newCloudflare(s.cloudflare, token)
	case KindRoute53:
		if len(token) > 0 {
			return none(fmt.Errorf("%w: Route 53 takes an AWS profile, not a token", ErrBad))
		}
		if dns, err = s.route53(profile); err != nil {
			return none(err)
		}
	default:
		return none(fmt.Errorf("%w: a provider is cloudflare or route53", ErrBad))
	}
	zones, err := dns.Zones(ctx)
	if err != nil {
		return none(err)
	}
	if len(zones) == 0 {
		return none(fmt.Errorf("%w: it has no domain (zone) that ferrybox may see", ErrBad))
	}
	if _, err := dns.Records(ctx, zones[0]); err != nil {
		return none(fmt.Errorf("the records of %s can't be read: %w", zones[0].Name, err))
	}
	res, err := s.db().ExecContext(ctx, `INSERT INTO dns_providers (kind, name, profile, created_at) VALUES (?, ?, ?, ?)`, p.Kind, p.Name, p.Profile, stamp(p.Created))
	if err != nil {
		return none(fmt.Errorf("dns: %w", err))
	}
	if p.ID, err = res.LastInsertId(); err != nil {
		return none(err)
	}
	if kind == KindCloudflare {
		inst, err := s.Apps.Store().Installation(ctx)
		if err == nil {
			err = s.Apps.Store().Secrets.Put(secretID(inst, p.ID), token)
		}
		if err != nil {
			_, del := s.db().ExecContext(context.WithoutCancel(ctx), `DELETE FROM dns_providers WHERE id = ?`, p.ID)
			return none(fmt.Errorf("the token could not be kept: %w", errors.Join(err, del)))
		}
	}
	s.changed()
	return p, zones, nil
}

// removeProvider: the token goes first, so no failure leaves one that
// nothing names.
func (s *Service) removeProvider(ctx context.Context, p Provider) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	if p.Kind == KindCloudflare {
		inst, err := s.Apps.Store().Installation(ctx)
		if err != nil {
			return err
		}
		if err := s.Apps.Store().Secrets.Delete(secretID(inst, p.ID)); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return fmt.Errorf("the token could not be removed: %w", err)
		}
	}
	if _, err := s.db().ExecContext(ctx, `DELETE FROM dns_providers WHERE id = ?`, p.ID); err != nil {
		return fmt.Errorf("dns: %w", err)
	}
	s.forgetZones()
	s.changed()
	return nil
}
