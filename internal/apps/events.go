package apps

import (
	"fmt"

	"github.com/Phuzle/ferrybox/internal/notify"
)

// Changes of Apps (notify.Change kinds): the dashboard asks again when one
// comes. Notifications are notify.Apps* kinds. Docs: apps-api section 2.
const (
	ChangeApps          = "apps"                // id: app id, 0 = the list. An app or environment made, changed, removed
	ChangeDeployment    = "apps.deployment"     // id: deployment id. A state or step; at most once a second per deployment
	ChangeDeploymentLog = "apps.deployment.log" // id: deployment id. New lines in its log; at most every 500 ms
	ChangeVariables     = "apps.variables"      // id: environment id. A new revision
	ChangeDomains       = "apps.domains"        // id 0. A domain, its check or certificate
	ChangeHosts         = "apps.hosts"          // id 0. A host switched on or off, or its job moved
	ChangeBuild         = "apps.build"          // id: build id. State or log of a build
	ChangeDNS           = "dns"                 // id 0. Zones, records or a change
)

// Kinds lists the Apps notification kinds (notify.Apps*).
var Kinds = []notify.Kind{notify.AppsDeployLive, notify.AppsDeployWentBack, notify.AppsDeployStopped,
	notify.AppsDeployBroken, notify.AppsDeployUnknown, notify.AppsVersionNew, notify.AppsCertRenewFail,
	notify.AppsCertExpiring, notify.AppsLoginExpiring}

// Keys that fold repeats of one thing (notify.Event.Key).

// DeployKey is the key of an environment's deployment events.
func DeployKey(app, env string) string { return fmt.Sprintf("app:%s:%s", app, env) }

// NewVersionKey is the key of "the source has something new".
func NewVersionKey(app, env string) string { return fmt.Sprintf("app:%s:%s:new", app, env) }

// CertKey is the key of a domain's certificate events.
func CertKey(domain string) string { return "cert:" + domain }

// LoginKey is the key of an image login's events.
func LoginKey(id int64) string { return fmt.Sprintf("login:%d", id) }

// Secret store ids (internal/keys/store). Names go by number, because ids
// are lower case only. installation is this installation's id
// (Store.Installation): the secret store is shared by every workspace of a
// namespace, and two workspaces both have an environment 1.

// EnvSecretID is the id of an environment's secret values at a revision: one
// JSON object of name to value.
func EnvSecretID(installation string, environment int64, revision int) string {
	return fmt.Sprintf("app-env:%s:%d:%d", installation, environment, revision)
}

// AuthSecretID is the id of the password hash in front of a domain.
func AuthSecretID(installation string, domain int64) string {
	return fmt.Sprintf("app-auth:%s:%d", installation, domain)
}
