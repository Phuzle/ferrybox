// Package ns is ferrybox's namespace: one name that every name ferrybox shares
// with other programs on the machine is derived from, so a development build
// never touches the installed ferrybox.
//
// Release builds (GoReleaser) are "ferrybox"; every other build (go build,
// go run, go test) is "ferrybox-dev". $FERRYBOX_NAMESPACE picks another one.
//
//	                  ferrybox                  ferrybox-dev
//	workspace         ~/ferrybox                ~/ferrybox-dev
//	ssh folder        ~/.ssh/ferrybox           ~/.ssh/ferrybox-dev
//	aws folder        ~/.aws/ferrybox           ~/.aws/ferrybox-dev
//	Keychain service  dev.phuzle.ferrybox       dev.phuzle.ferrybox-dev
//	launchd label     dev.phuzle.ferrybox       dev.phuzle.ferrybox-dev
//	notifier app      dev.phuzle.ferrybox.notifier  dev.phuzle.ferrybox-dev.notifier
//	systemd unit      ferrybox.service          ferrybox-dev.service
//	ports             7319, 7320                7419, 7420
//	session cookie    ferrybox_session          ferrybox-dev_session
//	alert title       ferrybox                  ferrybox (dev)
//
// Any other name, ferrybox-<suffix>, gets ports 7500-7999 from a hash of the
// name (PortsFor); config.json's http_addr and push_addr override them.
package ns

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"regexp"
	"strings"
)

const (
	// Release is the installed ferrybox's namespace.
	Release = "ferrybox"
	// Dev is the namespace of every build that is not a release.
	Dev = "ferrybox-dev"
	// Env names the environment variable that picks the namespace.
	Env = "FERRYBOX_NAMESPACE"
	// MaxLen is the longest namespace.
	MaxLen = 32
)

// buildDefault is the namespace when $FERRYBOX_NAMESPACE is unset. Release
// builds set it with -ldflags "-X github.com/Phuzle/ferrybox/internal/ns.buildDefault=ferrybox".
var buildDefault = Dev

var nameRE = regexp.MustCompile(`^ferrybox(-[a-z0-9]+)*$`)

// Valid reports why name cannot be a namespace, or nil.
func Valid(name string) error {
	if len(name) > MaxLen || !nameRE.MatchString(name) {
		return fmt.Errorf("%s=%q is not a namespace: use ferrybox or ferrybox-<name> (lowercase letters, digits and hyphens, at most %d characters)", Env, name, MaxLen)
	}
	return nil
}

// Default is this build's namespace: "ferrybox" for a release build,
// "ferrybox-dev" for any other.
func Default() string { return buildDefault }

// Check reports an invalid $FERRYBOX_NAMESPACE. Commands call it first and
// stop on an error.
func Check() error {
	if v, ok := os.LookupEnv(Env); ok {
		return Valid(v)
	}
	if err := Valid(buildDefault); err != nil {
		return errors.New("this build's namespace is invalid: " + err.Error())
	}
	return nil
}

// Name is the namespace: $FERRYBOX_NAMESPACE if it is set and valid, else
// Default. (An invalid one is refused by Check before anything runs.)
func Name() string {
	if v, ok := os.LookupEnv(Env); ok && Valid(v) == nil {
		return v
	}
	return buildDefault
}

// Overridden reports whether $FERRYBOX_NAMESPACE picks a namespace other
// than this build's default, so programs ferrybox starts later (its
// service) must be given it.
func Overridden() bool { return Name() != buildDefault }

// DevAsRelease reports whether a development build runs as the installed
// ferrybox: allowed only with $FERRYBOX_NAMESPACE=ferrybox, and loudly.
func DevAsRelease() bool { return buildDefault != Release && Name() == Release }

// Warning is the warning a development build prints when it runs as the
// installed ferrybox, or "".
func Warning() string {
	if !DevAsRelease() {
		return ""
	}
	return "WARNING: this is a development build running as the installed ferrybox (" + Env + "=" + Release + "):\n" +
		"it uses ~/" + Release + ", ~/.ssh/" + Release + ", the Keychain items, ports and service of the real install.\n" +
		"Unset " + Env + " to run as " + buildDefault + ".\n"
}

// Label is the reverse-DNS name of name: the Keychain service and the
// launchd label, e.g. dev.phuzle.ferrybox-dev.
func Label(name string) string { return "dev.phuzle." + name }

// Suffix is what follows "ferrybox-" in name ("dev" for ferrybox-dev), or
// "" for ferrybox.
func Suffix(name string) string { return strings.TrimPrefix(strings.TrimPrefix(name, Release), "-") }

// Title is how alerts and the dashboard name name: "ferrybox", or
// "ferrybox (dev)" for ferrybox-dev.
func Title(name string) string {
	if s := Suffix(name); s != "" {
		return Release + " (" + s + ")"
	}
	return Release
}

// PortsFor are name's default dashboard (HTTP) and push ports: 7319 and
// 7320 for ferrybox, 7419 and 7420 for ferrybox-dev, and for any other name
// a pair in 7500-7999 picked by a hash of the name (an even port and the
// next), so the same name always gets the same ports.
func PortsFor(name string) (http, push int) {
	switch name {
	case Release:
		return 7319, 7320
	case Dev:
		return 7419, 7420
	}
	h := fnv.New32a()
	h.Write([]byte(name))
	p := 7500 + 2*int(h.Sum32()%250)
	return p, p + 1
}

// CookieName is the dashboard's session cookie name over plain HTTP for
// name: ferrybox_session for ferrybox. Browsers keep cookies per host, not
// per port, so two daemons on 127.0.0.1 need different names.
func CookieName(name string) string { return name + "_session" }
