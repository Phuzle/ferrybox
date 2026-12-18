package store

import "fmt"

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

// Open returns the store o asks for. It never falls back silently: asking for
// "keychain" where there is none fails with ErrUnavailable, and "" picks the
// file backend only on builds without a Keychain, which Encrypted() and
// `ferrybox doctor` make visible.
func Open(o Options) (Store, error) {
	switch o.Backend {
	case "keychain":
		return NewKeychain(o.Service)
	case "file":
		return NewFile(o.Dir)
	case "":
		if keychainBuilt {
			return NewKeychain(o.Service)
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
