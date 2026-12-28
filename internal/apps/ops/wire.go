package ops

// What changes once T-113 (the apps store, PR 77) is merged: these two
// become errors.Is(err, apps.ErrNotFound) and errors.Is(err, apps.ErrBadName),
// and cmd/ferrybox/serve.go adds this service after apps.Daemon with
// Record: the daemon's Store(), Secrets: its secret store, Link: the
// engine's ssh link, Unlocked and Terminals: the webterm service.

func isNotFound(error) bool { return false }

func isBadName(error) bool { return false }

// Change kinds (apps.ChangeApps and apps.ChangeVariables once T-113 is
// merged).
const (
	changeApps      = "apps"
	changeVariables = "apps.variables"
)
