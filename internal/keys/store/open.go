package store

import (
	"errors"
	"fmt"
	"runtime"
)

// Options choose a backend for Open.
type Options struct {
	// Backend is "keychain", "file", or "" for the best one this build has:
	// the Keychain on macOS, files elsewhere.
	Backend string
	// Dir is the file backend's folder (under the workspace, e.g.
	// <workspace>/secrets). Needed whenever the file backend is used.
	Dir string
	// Service is the Keychain service; "" means Service.
	Service string
}

// ErrNoKeychain means this is a macOS build without the Keychain (built
// without cgo): secrets would land in unencrypted files where the user
// expects the Keychain, so ferrybox asks them to say so first.
var ErrNoKeychain = errors.New("secret store: this ferrybox was built without cgo, so it cannot use the macOS Keychain. " +
	"Install a release build, or set FERRYBOX_SECRET_STORE=file to keep secrets in unencrypted files (0600)")

// Open returns the store o asks for. It never falls back silently: asking for
// "keychain" where there is none fails with ErrUnavailable, and "" picks the
// file backend only off macOS (Encrypted() and `ferrybox doctor` make that
// visible). On macOS a build without the Keychain fails with ErrNoKeychain
// unless "file" is asked for by name.
func Open(o Options) (Store, error) {
	return open(o, runtime.GOOS, keychainBuilt)
}

func open(o Options, goos string, haveKeychain bool) (Store, error) {
	switch o.Backend {
	case "keychain":
		return NewKeychain(o.Service)
	case "file":
		return NewFile(o.Dir)
	case "":
		if haveKeychain {
			return NewKeychain(o.Service)
		}
		if goos == "darwin" {
			return nil, ErrNoKeychain
		}
		return NewFile(o.Dir)
	default:
		return nil, fmt.Errorf("secret store: unknown backend %q (want keychain or file)", o.Backend)
	}
}

// Warning is what `ferrybox doctor` says about s: nothing for an encrypted
// store, a plain warning for the file backend.
func Warning(s Store) string {
	if s.Encrypted() {
		return ""
	}
	where := ""
	if f, ok := s.(*File); ok {
		where = " in " + f.Dir()
	}
	return "secrets are stored unencrypted" + where + " (files readable only by you, 0600). " +
		"Anyone with your user account or root can read them. On macOS, ferrybox uses the Keychain instead."
}

// KeychainBuilt reports whether this build has the Keychain backend (macOS
// with cgo).
func KeychainBuilt() bool { return keychainBuilt }
