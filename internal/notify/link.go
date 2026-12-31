package notify

import (
	"context"
	"log/slog"
	"regexp"
	"runtime"
	"strings"

	"github.com/Phuzle/ferrybox/internal/notify/notifier"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// LinkAlerter is an Alerter whose alerts open url when clicked. id is the
// event's dedupe key: an alert with the id of one still shown replaces it.
type LinkAlerter interface {
	Alerter
	AlertLink(ctx context.Context, title, body, url, id string) error
}

// Preparer is an Alerter with work to do in the background when the service
// starts (the macOS notifier writes its app and asks for permission).
type Preparer interface {
	Prepare(ctx context.Context)
}

// pages are the dashboard's pages (web/src/lib/nav.ts).
var pages = map[string]bool{
	"/": true, "/keys": true, "/ssh/hosts": true, "/aws/sso": true, "/aws/profiles": true, "/aws/databases": true,
	"/settings": true, "/settings/general": true, "/settings/notifications": true, "/settings/updates": true, "/settings/shortcuts": true,
	"/activity": true, "/settings/about": true, "/aws/history": true, "/tunnels": true,
	"/aws/clusters": true, "/aws/contexts": true,
	"/sync/apps": true, "/sync/connections": true, "/sync/runs": true, "/sync/snapshots": true, "/sync/tasks": true, "/sync/integrity": true,
	"/sync/storage": true, "/sync/tests": true, "/sync/new": true, "/timeline": true,
	"/docker/overview": true, "/docker/containers": true, "/docker/colima": true,
	"/docker/alerts": true, "/docker/rules": true, "/docker/cleanup": true,
	"/alerts/now": true, "/alerts/earlier": true, "/alerts/rules": true, "/alerts/channels": true,
	"/aws/sessions": true, // the address of /aws/profiles before: the dashboard leads on
	"/apps":         true, "/apps/new": true, "/apps/domains": true, "/apps/hosts": true, "/apps/code": true,
}

// details are the dashboard's detail pages (detailRoutes in
// web/src/lib/nav.ts) by the path they sit under: "/keys/<id>" is a key's
// own page, "/ssh/hosts/<name>" a host's, "/tunnels/<id>" a
// forward's, "/aws/sso/<name>" an SSO session's,
// "/aws/profiles/<profile>" a profile's ("/aws/sessions/<profile>" before), "/sync/apps/<app>" an app's,
// "/sync/connections/<name>" a connection's, "/sync/runs/<id>" a run's,
// "/sync/snapshots/<tag>?app=<app>&job=<job>" a snapshot's,
// "/sync/tasks/<id>" a restore's or backup check's, "/sync/tests/<id>" a
// test restore's and "/docker/containers/<name>" a container's, "/docker/alerts/<id>" an
// alert's, "/docker/rules/<id>" a rule's and "/alerts/<id>" one alert of any kind. "/ssh/hosts/<name>/setup?run=<id>" is a host's setup.
// "/apps/<app>" is an app's page, "/apps/deployments/<id>" a deployment's,
// "/apps/domains/<zone>" a DNS zone's and "/apps/hosts/<name>" a host's place
// for apps.
var details = []string{
	"/keys/", "/ssh/hosts/", "/tunnels/", "/aws/sso/", "/aws/profiles/", "/aws/sessions/", "/aws/databases/", "/aws/clusters/",
	"/sync/apps/", "/sync/connections/", "/sync/runs/", "/sync/snapshots/", "/sync/tasks/", "/sync/tests/",
	"/docker/containers/", "/docker/alerts/", "/docker/rules/", "/alerts/",
	"/apps/", "/apps/deployments/", "/apps/domains/", "/apps/hosts/",
}

// detailSegment matches one escaped path segment (url.PathEscape's output).
var detailSegment = regexp.MustCompile(`^[A-Za-z0-9._~%@+-]+$`)

// known says whether the dashboard has link's page: a page, or a detail
// page (one plain segment under a details path: no "/", "..", or
// fragment), with any query.
func known(link string) bool {
	path, _, _ := strings.Cut(link, "?")
	if pages[path] {
		return true
	}
	if name, ok := strings.CutSuffix(path, "/setup"); ok && strings.HasPrefix(name, "/ssh/hosts/") {
		path = name // a host's setup: its name is checked like that of its own page
	}
	for _, d := range details {
		if rest, ok := strings.CutPrefix(path, d); ok && rest != ".." && rest != "." && detailSegment.MatchString(rest) {
			return true
		}
	}
	return false
}

// Page is the dashboard path a click on e's desktop alert opens: e.Link when
// the dashboard has that page (or that object's page), else the page for
// e's kind, else home. The dashboard's notificationPage
// (web/src/lib/links.ts) is the same mapping for the bell and the toasts:
// keep the two in step.
func Page(e Event) string {
	if known(e.Link) {
		return e.Link
	}
	switch e.Kind {
	case HostDown, HostUp, SetupFailed, SetupDone:
		return "/ssh/hosts"
	case ForwardDropped, ForwardBack:
		// Every forward's event links its own page (an ssh forward's, or
		// an SSM tunnel's database); one without a link is most likely an
		// SSM tunnel's (the databases page lists them).
		return "/aws/databases"
	case AWSSessionExpiring, AWSSessionExpired:
		return "/aws/profiles"
	case KeyInstalled, KeyInstallFailed:
		return "/keys"
	case SyncBackupFailed, SyncBackupLate, SyncBackupRecovered, SyncTestFailed:
		return "/sync/apps"
	case DockerAlert, DockerRecovered:
		return "/docker/alerts"
	case DockerRule:
		return "/docker/rules"
	case ServerAlert, ServerRecovered:
		return "/alerts/now"
	case AppsLoginExpiring:
		return "/apps/code"
	case Update:
		return "/settings/updates"
	}
	// Apps (apps-api section 2): certificates open Domains, the rest (but
	// for image logins) the Apps list.
	switch k := string(e.Kind); {
	case strings.HasPrefix(k, "apps.cert."):
		return "/apps/domains"
	case strings.HasPrefix(k, "apps."):
		return "/apps"
	}
	return "/" // PromptWaiting: home lists waiting prompts
}

// PageURL is the address of e's page on the dashboard at base, e.g.
// "http://127.0.0.1:7319/ssh/hosts"; "" when base is "".
func PageURL(base string, e Event) string {
	if base == "" {
		return ""
	}
	return strings.TrimSuffix(base, "/") + Page(e)
}

// AppTitle is title as the macOS notifier shows it: the app's name
// (ferrybox, ferrybox (dev)) already heads the notification, so a leading
// "ferrybox: " goes.
func AppTitle(title string) string {
	if rest, ok := strings.CutPrefix(title, ns.Release+": "); ok && rest != "" {
		title = rest
	}
	return clean(title, 120)
}

// appAlerter posts through the macOS notifier app.
type appAlerter struct{ n *notifier.Alerter }

func (a appAlerter) Alert(ctx context.Context, title, body string) error {
	return a.AlertLink(ctx, title, body, "", "")
}

func (a appAlerter) AlertLink(ctx context.Context, title, body, url, id string) error {
	return a.n.Post(ctx, notifier.Request{Title: AppTitle(title), Body: clean(body, 400), URL: url, ID: id})
}

func (a appAlerter) Prepare(ctx context.Context) { a.n.Prepare(ctx) }

// serviceAlerter is the Alerter the daemon's service uses when none is set:
// on macOS the notifier app in the workspace (falling back to Desktop),
// elsewhere Desktop. A variable for tests.
var serviceAlerter = func(workspace, version, homeURL string, log *slog.Logger) Alerter {
	if runtime.GOOS != "darwin" {
		return Desktop()
	}
	return NewAppAlerter(workspace, version, homeURL, log)
}

// NewAppAlerter is the macOS notifier app of this namespace in workspace,
// falling back to Desktop.
func NewAppAlerter(workspace, version, homeURL string, log *slog.Logger) Alerter {
	return appAlerter{&notifier.Alerter{
		Bundle:   notifier.For(workspace, ns.Name(), version, homeURL),
		Binary:   setup.Self,
		Fallback: Desktop().Alert,
		Log:      log,
	}}
}
