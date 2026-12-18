//go:build !darwin || !cgo

package store

import "fmt"

// keychainBuilt reports whether this build has the Keychain backend: only
// darwin builds with cgo do.
const keychainBuilt = false

// NewKeychain returns ErrUnavailable: this build has no Keychain backend
// (not macOS, or built without cgo).
func NewKeychain(service string) (Store, error) {
	return nil, fmt.Errorf("%w: this build of ferrybox has no Keychain support (macOS with cgo only)", ErrUnavailable)
}
