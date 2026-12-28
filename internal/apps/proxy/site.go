// Package proxy is part 5 of Apps: the host's Caddy, "Use this host for
// apps", and domains.
//
// Every host that takes apps runs one Caddy container (apps.CaddyName). Its
// Caddyfile holds global options and imports one site file per environment
// from sites/. ferrybox writes those files and has Caddy load them through
// its admin socket, under Caddy's lock on the host. A config that Caddy
// refuses leaves the old one running, and the old files are put back, so a
// restart of Caddy starts from what runs.
//
// What a person types (a domain, a redirect, a user and password) is
// checked strictly before it can reach a file (names.go), and a domain is
// given to Caddy only after its DNS record and ports lead to the host
// (check.go): until then Caddy asks no certificate authority for it.
package proxy

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Settings of every web service's reverse_proxy (apps-api.md section 5;
// tested under load in T-110). No flush_interval: Caddy already sends event
// streams at once, and -1 would stop it cancelling requests of visitors who
// left.
const (
	TryDuration = 5 * time.Second
	TryInterval = 250 * time.Millisecond
	// DefaultDrain is how long the old copy of a web service may finish its
	// requests, and so Caddy's stream_close_delay, when none is given.
	DefaultDrain = 30 * time.Second
	// RetryAfter is what the "Updating" page tells browsers, in seconds.
	RetryAfter = 10
)

// CheckPath is where ferrybox's Caddy answers on port 80 for any name, so
// the port check can tell it from another web server.
const CheckPath = "/.well-known/ferrybox-check"

// Domain is one domain of a site as the site file needs it.
type Domain struct {
	Name       string `json:"name"`
	Service    string `json:"service,omitempty"`
	RedirectTo string `json:"redirect_to,omitempty"`
	HTTP       bool   `json:"http,omitempty"`
	// Auth is the password in front, if any.
	Auth *Password `json:"-"`
	// Ready: the DNS and port check passed. A domain that is neither ready
	// nor HTTP stays out of the site file, so Caddy never asks a
	// certificate authority for a name that does not lead to it.
	Ready bool `json:"ready"`
}

// Site is what one environment's site file says.
type Site struct {
	App         string
	Environment string
	Domains     []Domain
	// Upstreams are "<container>:<port>" per web service, on the
	// environment's network.
	Upstreams map[string][]string
	// Updating are web services in their gap: Caddy answers them with the
	// "Updating" page (503, Retry-After) instead of holding requests.
	Updating []string
	// Drain is stream_close_delay; 0 is DefaultDrain.
	Drain time.Duration
}

var namePattern = regexp.MustCompile(apps.NamePattern)

// SiteName is the file name of an environment's site in Caddy's sites
// folder.
func SiteName(app, env string) (string, error) {
	if !namePattern.MatchString(app) || !namePattern.MatchString(env) {
		return "", fmt.Errorf("%w: app or environment name", ErrBadName)
	}
	return app + "." + env + ".caddy", nil
}

var siteFilePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}\.[a-z][a-z0-9-]{0,29}\.caddy$`)

// BuildSite makes an environment's site file. It checks everything again
// that came from a person, so a file can only hold what passed.
func BuildSite(s Site) (name string, content []byte, err error) {
	name, err = SiteName(s.App, s.Environment)
	if err != nil {
		return "", nil, err
	}
	var services []string
	for svc, ups := range s.Upstreams {
		services = append(services, svc)
		for _, u := range ups {
			if err := checkUpstream(u); err != nil {
				return "", nil, err
			}
		}
	}
	for _, svc := range s.Updating {
		if !slices.Contains(services, svc) {
			services = append(services, svc)
		}
	}
	ds, err := CheckDomains(s.Domains, services)
	if err != nil {
		return "", nil, err
	}
	slices.SortFunc(ds, func(a, b Domain) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}
		return 0
	})
	drain := s.Drain
	if drain <= 0 {
		drain = DefaultDrain
	}
	scheme := map[string]string{}
	for _, d := range ds {
		scheme[d.Name] = "https"
		if d.HTTP {
			scheme[d.Name] = "http"
		}
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "# ferrybox: site of app %s, environment %s.\n# ferrybox writes this file; a change made here is lost.\n", s.App, s.Environment)
	for _, d := range ds {
		if !d.Ready && !d.HTTP {
			fmt.Fprintf(&b, "\n# %s waits for its DNS check.\n", d.Name)
			continue
		}
		addr := d.Name
		if d.HTTP {
			addr = "http://" + d.Name
		}
		fmt.Fprintf(&b, "\n%s {\n", addr)
		if d.RedirectTo != "" {
			fmt.Fprintf(&b, "\tredir %s://%s{uri} permanent\n}\n", scheme[d.RedirectTo], d.RedirectTo)
			continue
		}
		if d.Auth != nil {
			fmt.Fprintf(&b, "\tbasic_auth {\n\t\t%s %s\n\t}\n", d.Auth.User, d.Auth.Hash)
		}
		ups := s.Upstreams[d.Service]
		if slices.Contains(s.Updating, d.Service) || len(ups) == 0 {
			b.WriteString("\timport fbx_updating\n}\n")
			continue
		}
		ups = slices.Clone(ups)
		slices.Sort(ups)
		fmt.Fprintf(&b, "\treverse_proxy")
		for _, u := range ups {
			b.WriteString(" " + u)
		}
		fmt.Fprintf(&b, " {\n\t\tlb_try_duration %s\n\t\tlb_try_interval %s\n\t\tstream_close_delay %s\n\t}\n}\n",
			caddyDuration(TryDuration), caddyDuration(TryInterval), caddyDuration(drain))
	}
	return name, b.Bytes(), nil
}

// caddyDuration writes d the way Caddy reads it: 5s, 250ms.
func caddyDuration(d time.Duration) string {
	if d%time.Second == 0 {
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
	return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
}

// Options are the Caddyfile's global settings.
type Options struct {
	// Internal: every site gets a certificate from Caddy's own local
	// authority (tls internal), never from a public one. For tests and
	// private networks.
	Internal bool
	// CheckToken is what Caddy answers at CheckPath (CheckToken of the
	// owner).
	CheckToken string
}

var tokenPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

// Caddyfile is the host's Caddyfile: global options, the admin API on the
// socket in the mounted run folder, the "Updating" page, the port check's
// answer and the import of every site file.
func Caddyfile(o Options) ([]byte, error) {
	if !tokenPattern.MatchString(o.CheckToken) {
		return nil, fmt.Errorf("proxy: bad check token")
	}
	var b bytes.Buffer
	b.WriteString("# ferrybox: the host's Caddy. ferrybox writes this file; a change made here is lost.\n{\n")
	b.WriteString("\tadmin unix//run/caddy/admin.sock\n\tpersist_config off\n")
	if o.Internal {
		b.WriteString("\tlocal_certs\n\tskip_install_trust\n")
	}
	b.WriteString("}\n\n")
	fmt.Fprintf(&b, `(fbx_updating) {
	header Retry-After %d
	header Cache-Control no-store
	header Content-Type "text/html; charset=utf-8"
	respond <<HTML
		<!doctype html>
		<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
		<meta http-equiv="refresh" content="%d"><title>Updating</title></head>
		<body style="font-family: system-ui, sans-serif; margin: 4rem auto; max-width: 32rem; padding: 0 1rem; text-align: center">
		<h1>Updating</h1><p>This site is being updated. It is back in a moment; this page tries again by itself.</p>
		</body></html>
		HTML 503
}

http:// {
	handle %s {
		respond "%s" 200
	}
	handle {
		respond 404
	}
}

import sites/*.caddy
`, RetryAfter, RetryAfter, CheckPath, o.CheckToken)
	return b.Bytes(), nil
}
