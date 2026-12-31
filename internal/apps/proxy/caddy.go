package proxy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Caddy is the host's Caddy as ferrybox drives it. It implements
// apps.Proxy.
type Caddy struct {
	Run Runner
	// Owner is this installation (apps_owner).
	Owner func(ctx context.Context) (apps.Owner, error)
	// Password gives the password in front of a domain from the secret
	// store (app-auth:<domain id>); nil, nil when it has none.
	Password func(ctx context.Context, domain string) (*Password, error)
	// Served: the domain's check was ok once (the record keeps it). Such a
	// domain stays in the site file whatever a later check says; nil: only
	// the check in the site decides.
	Served func(ctx context.Context, domain string) (bool, error)
	// Addresses are a host's public addresses, as ferrybox reaches it (the
	// ssh configuration's HostName when it is an address). The host's own
	// public addresses are added to them.
	Addresses func(ctx context.Context, host string) ([]netip.Addr, error)
	Checker   *Checker
	// Drain is stream_close_delay of every reverse_proxy; 0 is DefaultDrain.
	Drain time.Duration
	Now   func() time.Time
}

var _ apps.Proxy = (*Caddy)(nil)

// Errors of Load.
var (
	// ErrNoProxy: the host has no Caddy of ferrybox's: "Use this host for
	// apps" is not on.
	ErrNoProxy = errors.New("this host is not set up for apps: switch on \"Use this host for apps\" first")
	// ErrRefused: Caddy refused the new config. The old one runs on, and
	// the old site files are back. The error that wraps it has Caddy's words.
	ErrRefused = errors.New("Caddy refused the new config; the old one runs on")
	// ErrStopped: ferrybox's Caddy is there but not running. Nothing was
	// changed.
	ErrStopped = errors.New("Caddy is not running on this host; nothing was changed. Switch \"Use this host for apps\" on again to start it")
	// ErrBusy: another change of Caddy's config holds its lock too long.
	ErrBusy = errors.New("another change of Caddy's config is under way; try again")
)

func (c *Caddy) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// SiteFile makes the site file of one environment. A domain goes in once
// its DNS check has passed, and stays in from then on, whatever a later
// check says: the check decides only the first time (HTTP domains need no
// check: Caddy asks no authority for them).
func (c *Caddy) SiteFile(ctx context.Context, s apps.Site) (string, []byte, error) {
	site := Site{App: s.App, Environment: s.Environment, Upstreams: s.Upstreams, Updating: s.Updating, Drain: c.Drain}
	for _, d := range s.Domains {
		pd := Domain{Name: d.Name, Service: d.Service, RedirectTo: d.RedirectTo, HTTP: d.HTTP, Ready: d.DNS.State == CheckOK}
		if !pd.Ready && !d.HTTP && c.Served != nil {
			once, err := c.Served(ctx, d.Name)
			if err != nil {
				return "", nil, err
			}
			pd.Ready = once
		}
		if d.Password {
			if c.Password == nil {
				return "", nil, fmt.Errorf("proxy: no password store")
			}
			p, err := c.Password(ctx, d.Name)
			if err != nil {
				return "", nil, err
			}
			if p == nil {
				// Never serve a site without the password it should have.
				return "", nil, fmt.Errorf("the password of %s is missing; set it again", d.Name)
			}
			pd.Auth = p
		}
		site.Domains = append(site.Domains, pd)
	}
	return BuildSite(site)
}

// Load writes site files into Caddy's sites folder on host and has Caddy
// load the whole config, under Caddy's lock there. A nil content removes
// that site file. When Caddy refuses, the old files are put back and the
// old config runs on (ErrRefused).
func (c *Caddy) Load(ctx context.Context, host apps.HostRef, files map[string][]byte) error {
	send := map[string][]byte{}
	var remove []string
	for name, content := range files {
		if !siteFilePattern.MatchString(name) {
			return fmt.Errorf("proxy: bad site file name %q", name)
		}
		if content == nil {
			remove = append(remove, name)
			continue
		}
		if len(content) > 1<<20 {
			return fmt.Errorf("proxy: site file %s is too big", name)
		}
		send[name] = content
	}
	if len(remove) > 0 {
		slices.Sort(remove)
		send[".remove"] = []byte(strings.Join(remove, "\n") + "\n")
	}
	tarball, err := packFiles(send)
	if err != nil {
		return err
	}
	out, status, err := c.Run.Run(ctx, host.Host, loadScript, tarball)
	if err != nil {
		return fmt.Errorf("Caddy on %s: %w", host.Host, err)
	}
	return loadResult(out, status)
}

func loadResult(out string, status int) error {
	word, rest, _ := strings.Cut(lastSaid(out), " ")
	switch {
	case status == 0 && word == "ok":
		return nil
	case word == "noproxy":
		return ErrNoProxy
	case word == "busy":
		return ErrBusy
	case word == "stopped":
		return ErrStopped
	case word == "refused":
		_, why, _ := strings.Cut(out, "fbx refused\n")
		return fmt.Errorf("%w. Caddy said: %s", ErrRefused, clean(caddyError(why), 600))
	case word == "fail":
		return fmt.Errorf("Caddy's files could not be changed: %s", clean(rest, 200))
	default:
		return fmt.Errorf("Caddy's files: the host's answer makes no sense (status %d)", status)
	}
}

// lastSaid is the last "fbx ..." line of a script's output, without "fbx ".
func lastSaid(out string) string {
	said := ""
	for _, l := range strings.Split(out, "\n") {
		if w, ok := strings.CutPrefix(l, "fbx "); ok {
			said = w
		}
	}
	return said
}

// caddyError takes the useful part of what caddy reload printed: its last
// JSON "error", or the last line.
func caddyError(out string) string {
	out = strings.TrimSpace(out)
	if i := strings.LastIndex(out, `"error":"`); i >= 0 {
		e := out[i+9:]
		if j := strings.Index(e, `"`); j >= 0 {
			return e[:j]
		}
	}
	if i := strings.LastIndex(out, "Error: "); i >= 0 {
		return out[i+7:]
	}
	if i := strings.LastIndex(out, "\n"); i >= 0 {
		return out[i+1:]
	}
	return out
}

// loadScript runs as root on the host with a tar of site files on stdin
// (and .remove, the names of site files to remove). Under Caddy's lock it
// first finishes a load that was cut off (a ".old" folder left: the files
// before it go back), and joins Caddy to the networks of the sites it gets.
// It then makes the new sites folder in a stage beside
// the live one, has the running Caddy validate it, swaps the folders and
// has Caddy reload. If Caddy refuses, the old folder goes back, so the files
// on disk are always what Caddy runs and a restart of Caddy starts from
// them. It goes on if the connection is lost on the way.
const loadScript = `set -u
umask 077
d=` + apps.CaddyDir + `
say() { printf 'fbx %s\n' "$*"; }
[ -d "$d/sites" ] || [ -d "$d/.old" ] || { say noproxy; exit 3; }
set -- $(docker inspect -f '{{index .Config.Labels "` + apps.LabelProxy + `"}} {{.State.Running}}' ` + apps.CaddyName + ` 2>/dev/null)
[ "${1:-}" = caddy ] || { say noproxy; exit 3; }
exec 9>>"$d/.lock"
flock -w 120 9 || { say busy; exit 4; }
trap '' HUP PIPE
if [ -d "$d/.old" ]; then
	rm -rf "$d/.cut"
	if [ -d "$d/sites" ]; then mv "$d/sites" "$d/.cut" || { say fail cannot undo a load that was cut off; exit 5; }; fi
	mv "$d/.old" "$d/sites" || { say fail cannot undo a load that was cut off; exit 5; }
	rm -rf "$d/.cut"
fi
rm -rf "$d"/.stage.* "$d"/.back.*
[ "${2:-}" = true ] || { say stopped; exit 7; }
st=$(mktemp -d "$d/.stage.XXXXXX") || { say fail cannot make a folder; exit 5; }
tidy() { rm -rf "$st"; }
mkdir "$st/in" "$st/sites" && chmod 0700 "$st/sites" || { tidy; say fail cannot make a folder; exit 5; }
tar -x -C "$st/in" -f - --no-same-owner --no-same-permissions 2>/dev/null || { tidy; say fail the files did not arrive whole; exit 5; }
# Caddy reaches each site's containers by name: it joins the environment's
# network (fbx_<app>_<env>) first, also for a domain added to an app that
# runs. A network not there yet is joined by the deployment that makes it.
for f in "$st"/in/*.caddy; do
	[ -f "$f" ] || continue
	n=${f##*/}; net=fbx_$(printf '%s' "${n%.caddy}" | tr . _)
	docker network inspect "$net" >/dev/null 2>&1 || continue
	docker inspect --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' ` + apps.CaddyName + ` 2>/dev/null | tr ' ' '\n' | grep -qx "$net" && continue
	docker network connect "$net" ` + apps.CaddyName + ` >/dev/null 2>&1 || { tidy; say fail Caddy could not join the network $net; exit 5; }
done
for f in "$d"/sites/*.caddy; do
	[ -f "$f" ] || continue
	cp -p "$f" "$st/sites/" || { tidy; say fail cannot copy the site files, is the disk full? Nothing was changed; exit 5; }
done
if [ -f "$st/in/.remove" ]; then
	while IFS= read -r n; do
		case "$n" in ""|.*|*[!a-z0-9.-]*) continue ;; *.caddy) rm -f "$st/sites/$n" ;; esac
	done < "$st/in/.remove"
fi
for f in "$st"/in/*.caddy; do
	[ -f "$f" ] || continue
	chmod 0600 "$f" && mv -f "$f" "$st/sites/" || { tidy; say fail cannot write a site file, is the disk full? Nothing was changed; exit 5; }
done
cp -p "$d/Caddyfile" "$st/Caddyfile" || { tidy; say fail cannot copy the Caddyfile, is the disk full? Nothing was changed; exit 5; }
if ! out=$(docker exec ` + apps.CaddyName + ` caddy validate --config "/etc/caddy/${st##*/}/Caddyfile" --adapter caddyfile 2>&1); then
	tidy
	say refused
	printf '%s\n' "$out" | tail -n 20
	exit 6
fi
mv "$d/sites" "$d/.old" || { tidy; say fail cannot swap the sites folder; exit 5; }
mv "$st/sites" "$d/sites" || { mv "$d/.old" "$d/sites"; tidy; say fail cannot swap the sites folder; exit 5; }
if out=$(docker exec ` + apps.CaddyName + ` caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile --address unix//run/caddy/admin.sock 2>&1); then
	rm -rf "$d/.old"; tidy; say ok; exit 0
fi
rm -rf "$d/sites" && mv "$d/.old" "$d/sites"
tidy
set -- $(docker inspect -f '{{index .Config.Labels "` + apps.LabelProxy + `"}} {{.State.Running}}' ` + apps.CaddyName + ` 2>/dev/null)
if [ "${2:-}" != true ]; then say stopped; exit 7; fi
say refused
printf '%s\n' "$out" | tail -n 20
exit 6
`

// Check looks whether domain leads to host and ports 80 and 443 there reach
// ferrybox's Caddy, before Caddy gets the name.
func (c *Caddy) Check(ctx context.Context, host apps.HostRef, domain string) (apps.DomainCheck, error) {
	return c.CheckDomain(ctx, host, domain, false)
}

// CheckDomain is Check; http: a plain HTTP domain, for which port 443 is
// not needed.
func (c *Caddy) CheckDomain(ctx context.Context, host apps.HostRef, domain string, http bool) (apps.DomainCheck, error) {
	o, err := c.Owner(ctx)
	if err != nil {
		return apps.DomainCheck{}, err
	}
	addrs, err := c.HostAddresses(ctx, host.Host)
	if err != nil {
		return apps.DomainCheck{}, err
	}
	ch := c.Checker
	if ch.Now == nil {
		cp := *ch
		cp.Now = c.now
		ch = &cp
	}
	return ch.Check(ctx, domain, addrs, CheckToken(o), http)
}

// HostAddresses are host's public addresses: those ferrybox reaches it by,
// and those on its own network interfaces.
func (c *Caddy) HostAddresses(ctx context.Context, host string) ([]netip.Addr, error) {
	var addrs []netip.Addr
	if c.Addresses != nil {
		a, err := c.Addresses(ctx, host)
		if err != nil {
			return nil, err
		}
		addrs = append(addrs, a...)
	}
	out, status, err := c.Run.Run(ctx, host, addressScript, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", host, err)
	}
	if status == 0 {
		addrs = append(addrs, parseAddresses(out)...)
	}
	var pub []netip.Addr
	for _, a := range addrs {
		if a = a.Unmap(); Public(a) && !slices.Contains(pub, a) {
			pub = append(pub, a)
		}
	}
	slices.SortFunc(pub, func(a, b netip.Addr) int { return a.Compare(b) })
	return pub, nil
}

const addressScript = `ip -o addr show scope global 2>/dev/null | awk '{print $4}' | head -n 64
[ -f ` + AddressFile + ` ] && head -c 64 ` + AddressFile + ` | head -n 1
set -- ${SSH_CONNECTION:-}
[ -n "${3:-}" ] && echo "$3"
exit 0
`

// AddressFile holds the host's public address as typed on its page.
const AddressFile = apps.ServerRoot + "/address"

// addressFileScript writes AddressFile with a, a public address; "" removes
// it.
func addressFileScript(a string) (string, error) {
	if a == "" {
		return scriptHead + `rm -f ` + AddressFile + ` || fail cannot remove the address
say ok the address is forgotten
`, nil
	}
	ip, err := netip.ParseAddr(a)
	if err != nil || !Public(ip.Unmap()) {
		return "", fmt.Errorf("%w: %q is not a public IPv4 or IPv6 address", ErrBadName, clean(a, 60))
	}
	return scriptHead + `umask 022
[ -d ` + apps.ServerRoot + ` ] || fail this host is not set up for apps
printf '%s\n' ` + remotesh.Quote(ip.Unmap().String()) + ` > ` + AddressFile + `.tmp && mv -f ` + AddressFile + `.tmp ` + AddressFile + ` || fail cannot write the address
say ok the address is kept
`, nil
}

// SSHAddresses are the public addresses ssh reaches host by: hostName
// gives its HostName, ProxyJump and ProxyCommand. Through a jump host or a
// proxy command there are none: that address is not the host's. r nil is
// the system's resolver.
func SSHAddresses(hostName func(host string) (name, jump, command string), r Resolver) func(ctx context.Context, host string) ([]netip.Addr, error) {
	if r == nil {
		r = net.DefaultResolver
	}
	return func(ctx context.Context, host string) ([]netip.Addr, error) {
		name, jump, command := hostName(host)
		if (jump != "" && !strings.EqualFold(jump, "none")) || (command != "" && !strings.EqualFold(command, "none")) || name == "" {
			return nil, nil
		}
		if a, err := netip.ParseAddr(name); err == nil {
			return []netip.Addr{a}, nil
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		as, err := r.LookupNetIP(ctx, "ip", name)
		if err != nil {
			return nil, nil // the host's own addresses, or a typed one, may still do
		}
		return as, nil
	}
}

func parseAddresses(out string) []netip.Addr {
	var as []netip.Addr
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if p, err := netip.ParsePrefix(l); err == nil {
			as = append(as, p.Addr())
		} else if a, err := netip.ParseAddr(l); err == nil {
			as = append(as, a)
		}
	}
	return as
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Public: a visitor on the internet could reach a. Private, shared (CGNAT,
// Tailscale), link-local and loopback addresses are not.
func Public(a netip.Addr) bool {
	return a.IsValid() && a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a) && a.Zone() == ""
}

// Certificates are the certificates Caddy holds on host, with the last
// failed renewal of each (from Caddy's log of the last 30 days).
func (c *Caddy) Certificates(ctx context.Context, host apps.HostRef) ([]apps.Certificate, error) {
	out, status, err := c.Run.Run(ctx, host.Host, certsScript, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", host.Host, err)
	}
	if status != 0 {
		return nil, ErrNoProxy
	}
	pems, log, _ := strings.Cut(out, "\nfbx-log\n")
	certs := parseCerts(pems)
	failed, _ := renewErrors(log)
	for i := range certs {
		certs[i].RenewError = failed[certs[i].Domain]
	}
	// A domain whose first certificate never came has no file, only errors.
	for _, d := range slices.Sorted(maps.Keys(failed)) {
		if !slices.ContainsFunc(certs, func(c apps.Certificate) bool { return c.Domain == d }) {
			certs = append(certs, apps.Certificate{Domain: d, RenewError: failed[d]})
		}
	}
	return certs, nil
}

const certsScript = `d=` + apps.CaddyDir + `/data/caddy/certificates
[ -d ` + apps.CaddySites + ` ] || exit 3
for f in "$d"/*/*/*.crt; do
	[ -f "$f" ] || continue
	printf '== %s\n' "${f#$d/}"
	head -c 65536 "$f"
	echo
done | head -c 3000000
printf '\nfbx-log\n'
docker logs --since 720h ` + apps.CaddyName + ` 2>&1 | grep '"logger":"tls' | tail -n 3000 | cut -c 1-4000
exit 0
`

var networkPattern = regexp.MustCompile(`^fbx_[a-z][a-z0-9-]{0,29}_[a-z][a-z0-9-]{0,29}$`)

// Join connects Caddy to an environment's network (apps.NetworkName), so it
// reaches the environment's web services by name. Joining twice is fine.
func (c *Caddy) Join(ctx context.Context, host apps.HostRef, network string) error {
	return c.network(ctx, host, network, true)
}

// Leave disconnects Caddy from an environment's network.
func (c *Caddy) Leave(ctx context.Context, host apps.HostRef, network string) error {
	return c.network(ctx, host, network, false)
}

func (c *Caddy) network(ctx context.Context, host apps.HostRef, network string, join bool) error {
	if !networkPattern.MatchString(network) {
		return fmt.Errorf("proxy: bad network name %q", network)
	}
	verb, already := "connect", "already exists"
	if !join {
		verb, already = "disconnect", "is not connected"
	}
	script := `out=$(docker network ` + verb + ` ` + remotesh.Quote(network) + ` ` + apps.CaddyName + ` 2>&1) && exit 0
case "$out" in *"` + already + `"*) exit 0 ;; esac
printf '%s\n' "$out" | tail -n 3
exit 1
`
	out, status, err := c.Run.Run(ctx, host.Host, script, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", host.Host, err)
	}
	if status != 0 {
		return fmt.Errorf("Caddy could not %s network %s: %s", verb, network, clean(out, 300))
	}
	return nil
}
