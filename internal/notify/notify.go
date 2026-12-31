// Package notify is ferrybox's one notification service. Every event is kept
// in the metadata database (the dashboard's bell, list and toasts, with read
// and dismissed), and, per the user's settings for its kind, also shown as a
// desktop alert: on macOS through the notifier app in the workspace (package
// notifier: ferrybox's name and icon, a click opens the alert's dashboard
// page), else osascript's display notification; notify-send on Linux. Events with the same dedupe key are folded together and alerts are
// rate limited, so a flapping host does not flood the user.
package notify

import (
	"context"
	"fmt"
	"strings"
)

// Kind says what an event is about. Settings are per kind.
type Kind string

// The kinds of v0.1 (plan 12a).
const (
	AWSSessionExpiring Kind = "aws.session.expiring"
	AWSSessionExpired  Kind = "aws.session.expired"
	HostDown           Kind = "host.down"
	HostUp             Kind = "host.up"
	PromptWaiting      Kind = "prompt.waiting" // a password or host-key question held for the user
	KeyInstalled       Kind = "key.installed"
	KeyInstallFailed   Kind = "key.install_failed"
	ForwardDropped     Kind = "forward.dropped" // a saved forward or SSM tunnel went down
	ForwardBack        Kind = "forward.back"
	Update             Kind = "ferrybox.update" // a new version installed, restarting, or updated

	SyncBackupFailed    Kind = "sync.backup.failed"    // a scheduled backup failed, and is not tried again before its next time
	SyncBackupLate      Kind = "sync.backup.late"      // no good backup of a job for too long
	SyncBackupRecovered Kind = "sync.backup.recovered" // a failing or late job has a new backup
	SyncTestFailed      Kind = "sync.test.failed"      // a test restore found that a backup does not work, or something odd

	SetupFailed Kind = "setup.failed" // a server's setup failed, was interrupted, or ended in an unknown state
	SetupDone   Kind = "setup.done"

	DockerAlert     Kind = "docker.alert"     // something is wrong with Docker or a container
	DockerRecovered Kind = "docker.recovered" // and it is over
	DockerRule      Kind = "docker.rule"      // a rule did something, or tells what it was made to tell
)

// The kinds of what a monitored server's probe found (internal/alerts).
const (
	ServerAlert     Kind = "server.alert"     // a server needs a look, or a channel does not work
	ServerRecovered Kind = "server.recovered" // and it is over
)

// The kinds of Apps (internal/apps). The deploy kinds fold by key
// "app:<app>:<env>" and link the deployment.
const (
	AppsDeployLive     Kind = "apps.deploy.live"      // a deployment ended live
	AppsDeployWentBack Kind = "apps.deploy.went_back" // it failed after the switch and went back
	AppsDeployStopped  Kind = "apps.deploy.stopped"   // it stopped before the switch (in-app only when by_user or replaced: the caller posts it NoAlert)
	AppsDeployBroken   Kind = "apps.deploy.broken"    // going back failed too: a person must look
	AppsDeployUnknown  Kind = "apps.deploy.unknown"   // the host has not answered for 10 min, or the helper is gone
	AppsVersionNew     Kind = "apps.version.new"      // the source has something new ("tell me")
	AppsCertRenewFail  Kind = "apps.cert.renew_failed"
	AppsCertExpiring   Kind = "apps.cert.expiring"  // a certificate ends in less than 14 days
	AppsLoginExpiring  Kind = "apps.login.expiring" // an image login ends in less than 14 days
)

// Kinds lists every kind, in the order settings show them.
var Kinds = []Kind{PromptWaiting, HostDown, HostUp, ForwardDropped, ForwardBack, AWSSessionExpiring,
	AWSSessionExpired, KeyInstalled, KeyInstallFailed, SyncBackupFailed, SyncBackupLate, SyncBackupRecovered, SyncTestFailed,
	SetupFailed, SetupDone, DockerAlert, DockerRecovered, DockerRule, ServerAlert, ServerRecovered,
	AppsDeployLive, AppsDeployWentBack, AppsDeployStopped, AppsDeployBroken, AppsDeployUnknown, AppsVersionNew,
	AppsCertRenewFail, AppsCertExpiring, AppsLoginExpiring, Update}

// Severity is how much an event matters.
type Severity string

const (
	Info    Severity = "info"
	Success Severity = "success"
	Warning Severity = "warning"
	Error   Severity = "error"
)

// Mode is the setting for a kind.
type Mode string

const (
	Off   Mode = "off"    // neither kept nor shown
	InApp Mode = "in-app" // kept for the dashboard only
	Alert Mode = "alert"  // kept, and shown as a desktop alert
)

// DefaultModes are the settings until the user changes them: what needs the
// user, or went wrong, is an alert; good news is in-app only.
var DefaultModes = map[Kind]Mode{
	PromptWaiting: Alert, HostDown: Alert, HostUp: InApp, ForwardDropped: Alert, ForwardBack: InApp,
	AWSSessionExpiring: Alert, AWSSessionExpired: Alert, KeyInstalled: InApp, KeyInstallFailed: Alert,
	Update: Alert, SyncBackupFailed: Alert, SyncBackupLate: Alert, SyncBackupRecovered: InApp,
	SyncTestFailed: Alert, SetupFailed: Alert, SetupDone: InApp,
	DockerAlert: Alert, DockerRecovered: InApp, DockerRule: Alert,
	ServerAlert: Alert, ServerRecovered: InApp,
	AppsDeployLive: InApp, AppsDeployWentBack: Alert, AppsDeployStopped: Alert, AppsDeployBroken: Alert,
	AppsDeployUnknown: Alert, AppsVersionNew: InApp, AppsCertRenewFail: Alert, AppsCertExpiring: Alert,
	AppsLoginExpiring: Alert,
}

// Event is what a caller posts.
type Event struct {
	Kind     Kind
	Severity Severity // "" means Info
	Title    string
	Body     string
	// Link is a dashboard path to open, e.g. "/ssh/hosts/vps".
	Link string
	// Key folds events about one thing together, e.g. "host:vps": an event
	// with the key of one not yet dismissed updates it instead of adding a
	// row, and alerts for a key are rate limited. "" never folds.
	Key string
	// NoAlert keeps the event (the dashboard's list) but never shows it as
	// a desktop alert, e.g. one host's row when a summary alerts for many.
	NoAlert bool
	// Quiet only brings the row of Key up to date, if one is still open: it
	// does not become unread, and there is no toast and no desktop alert.
	Quiet bool
	// NoRow shows the event only as a desktop alert (if its kind is set to
	// alert and the limits allow) and keeps nothing, e.g. a summary of rows
	// posted with NoAlert.
	NoRow bool
}

// Poster takes events. *Service is one; so is AlertOnly.
type Poster interface {
	Post(ctx context.Context, e Event) error
}

// PostFunc makes a function a Poster.
type PostFunc func(ctx context.Context, e Event) error

func (f PostFunc) Post(ctx context.Context, e Event) error { return f(ctx, e) }

// AlertOnly is a Poster that keeps nothing: it shows each event as a desktop
// alert, for code running without the daemon's service.
type AlertOnly struct{ Alerter Alerter }

func (a AlertOnly) Post(ctx context.Context, e Event) error {
	if a.Alerter == nil || e.NoAlert || e.Quiet {
		return nil
	}
	return a.Alerter.Alert(ctx, e.Title, e.Body)
}

func (e Event) check() error {
	if e.Kind == "" || e.Title == "" {
		return fmt.Errorf("notify: an event needs a kind and a title")
	}
	if strings.ContainsAny(string(e.Kind), " \t\n") {
		return fmt.Errorf("notify: bad kind %q", e.Kind)
	}
	switch e.Severity {
	case "", Info, Success, Warning, Error:
	default:
		return fmt.Errorf("notify: bad severity %q", e.Severity)
	}
	return nil
}
