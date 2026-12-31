// Package dns shows and changes the DNS records of the user's own domains at
// Cloudflare and Route 53 (part 11 of Apps).
//
// A wrong write takes someone's mail or site down, so every change is a plan
// that a person says yes to, seeing old and new:
//
//   - A record is created, never upserted, where nothing is expected
//     (apps.ErrExists). A change names what was there; if that differs now,
//     nothing is written (apps.ErrChanged).
//   - MX, TXT and NS need a second yes. The zone's own NS and an SOA are
//     refused always.
//   - What could not be written back exactly is only shown (ErrReadOnly).
//   - A write is sent once. Then ferrybox looks again: a lost answer is
//     never read as "not done", nor as "done".
//   - The way back is itself a planned change with the same checks.
//   - Without a person's yes ferrybox changes only records it made (Own).
//
// Tokens are in the secret store, come in on an unlocked page only, and are
// in no answer, log line, argument or error. Where a provider's API is, is
// fixed here: no request or setting changes it.
package dns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
)

// Kinds of providers.
const (
	KindCloudflare = "cloudflare"
	KindRoute53    = "route53"
)

// Record is what the service needs of the apps daemon.
type Record interface {
	Store() *apps.Store
	Changed(kind string, id int64)
}

// Service is DNS in the daemon.
type Service struct {
	// Apps is the apps daemon, started before this one: the database, the
	// secret store and the domains' checks.
	Apps Record
	// Unlocked: the dashboard password was typed on the page (webterm); a
	// token comes in only then.
	Unlocked func(r *http.Request) bool
	Now      func() time.Time

	log *slog.Logger
	// cloudflare is cloudflareAPI but in tests; aws gives the aws CLI.
	cloudflare string
	aws        func() (*aws.CLI, error)
	// waits are the pauses before each look after a write.
	waits []time.Duration

	first, second confirm.Tokens // of the first yes, and of the second for MX, TXT, NS
	writing       sync.Mutex     // one change at a time
	mu            sync.Mutex
	zones         map[string]zoneAt // by zone key
}

type zoneAt struct {
	zone apps.Zone
	at   time.Time
}

// provider is a DNS with what a plan asks before it asks for a yes.
type provider interface {
	apps.DNS
	// fits says why want can't be made at this provider (and sets what the
	// provider itself would).
	fits(want, was *apps.Record) error
}

var (
	_ provider = (*cloudflare)(nil)
	_ provider = (*route53)(nil)
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "dns" }

// Start implements daemon.Service. A change that was being sent when
// ferrybox stopped may have been done: it is unknown until someone looks.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	s.log = h.Logger()
	if s.aws == nil {
		tmp := filepath.Join(h.Workspace().Dir, "tmp")
		s.aws = func() (*aws.CLI, error) {
			p, err := aws.DefaultPaths()
			return &aws.CLI{Paths: p, Path: aws.AWSPath(), Log: s.log, TempDir: tmp}, err
		}
	}
	s.setup()
	_, err := s.db().ExecContext(ctx, `UPDATE dns_changes SET state = ?, error = ? WHERE state = ?`,
		StateUnknown, "ferrybox stopped while it sent this. Look again to see whether it was done.", StateWriting)
	if err != nil {
		return nil, fmt.Errorf("dns: %w", err)
	}
	return nil, nil
}

func (s *Service) setup() {
	if s.cloudflare == "" {
		s.cloudflare = cloudflareAPI
	}
	if s.waits == nil {
		s.waits = []time.Duration{0, time.Second, 3 * time.Second}
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) changed() { s.Apps.Changed(apps.ChangeDNS, 0) }

// secretID is where a provider's token is. The installation is in it as in
// apps.AuthSecretID: the store is shared by every workspace.
func secretID(installation string, id int64) string {
	return fmt.Sprintf("dns:%s:%d", installation, id)
}

// open gives a provider ready to use, with its token read now.
func (s *Service) open(ctx context.Context, p Provider) (provider, error) {
	switch p.Kind {
	case KindCloudflare:
		inst, err := s.Apps.Store().Installation(ctx)
		if err != nil {
			return nil, err
		}
		tok, err := s.Apps.Store().Secrets.Get(secretID(inst, p.ID))
		if errors.Is(err, secrets.ErrNotFound) {
			return nil, fmt.Errorf("%w: it is not in the secret store any more; add the provider again", ErrToken)
		}
		if err != nil {
			return nil, err
		}
		defer secrets.Wipe(tok)
		return newCloudflare(s.cloudflare, tok), nil
	case KindRoute53:
		return s.route53(p.Profile)
	}
	return nil, fmt.Errorf("%w: provider kind %q", ErrBad, p.Kind)
}

func (s *Service) route53(profile string) (provider, error) {
	cli, err := s.aws()
	if err != nil {
		return nil, err
	}
	if err := cli.HasProfile(profile); err != nil {
		return nil, err
	}
	return &route53{run: cli.Route53, profile: profile}, nil
}

// ---- zones

// zoneKey is a zone's id in ferrybox: "<provider number>-<its id there>".
func zoneKey(provider int64, id string) string { return strconv.FormatInt(provider, 10) + "-" + id }

var zoneKeyRE = regexp.MustCompile(`^([1-9][0-9]{0,17})-([A-Za-z0-9]{1,32})$`)

// zoneAge is how long a zone's name is remembered between two requests. A
// zone keeps its id and name for good; only its note may be old.
const zoneAge = 5 * time.Minute

// zone finds a zone by its key, only among those its provider lists: what a
// request names never reaches a path or an argument by itself.
func (s *Service) zone(ctx context.Context, key string) (Provider, provider, apps.Zone, error) {
	none := func(err error) (Provider, provider, apps.Zone, error) {
		return Provider{}, nil, apps.Zone{}, err
	}
	m := zoneKeyRE.FindStringSubmatch(key)
	if m == nil {
		return none(fmt.Errorf("%w: zone %q", apps.ErrNotFound, clip(key, 60)))
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return none(fmt.Errorf("%w: zone", apps.ErrNotFound))
	}
	p, err := s.providerByID(ctx, id)
	if err != nil {
		return none(err)
	}
	dns, err := s.open(ctx, p)
	if err != nil {
		return none(err)
	}
	s.mu.Lock()
	z, ok := s.zones[key]
	s.mu.Unlock()
	if ok && s.now().Sub(z.at) < zoneAge {
		return p, dns, z.zone, nil
	}
	list, err := s.zonesOf(ctx, p, dns)
	if err != nil {
		return none(err)
	}
	for _, z := range list {
		if z.ID == m[2] {
			return p, dns, z, nil
		}
	}
	return none(fmt.Errorf("%w: %s lists no such zone", apps.ErrNotFound, p.Name))
}

func (s *Service) zonesOf(ctx context.Context, p Provider, dns provider) ([]apps.Zone, error) {
	list, err := dns.Zones(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.zones == nil {
		s.zones = map[string]zoneAt{}
	}
	for _, z := range list {
		s.zones[zoneKey(p.ID, z.ID)] = zoneAt{z, s.now()}
	}
	return list, nil
}

func (s *Service) forgetZones() {
	s.mu.Lock()
	s.zones = nil
	s.mu.Unlock()
}

// records reads a zone's records and marks those that are ours.
func (s *Service) records(ctx context.Context, p Provider, dns provider, z apps.Zone) ([]apps.Record, error) {
	list, err := dns.Records(ctx, z)
	if err != nil {
		return nil, err
	}
	return list, s.markOurs(ctx, p.ID, z.ID, list)
}
