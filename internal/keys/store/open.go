package store

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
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

// ErrNotYourHome means $HOME is not the user's home folder from the password
// database. On macOS the Keychain is then refused: Security.framework looks
// for the login keychain under $HOME/Library/Keychains, and with a different
// HOME it shows a "keychain cannot be found" dialog that offers to reset the
// user's real login keychain.
var ErrNotYourHome = errors.New("secret store: HOME is not your home folder, so ferrybox will not use the macOS Keychain")

// Open returns the store o asks for. It never falls back silently: asking for
// "keychain" where there is none fails with ErrUnavailable, and "" picks the
// file backend only off macOS (Encrypted() and `ferrybox doctor` make that
// visible). On macOS a build without the Keychain fails with ErrNoKeychain
// unless "file" is asked for by name. On macOS the Keychain is refused with
// ErrNotYourHome when $HOME is not the user's home folder.
func Open(o Options) (Store, error) {
	return open(o, runtime.GOOS, keychainBuilt, currentHomes())
}

// homes are $HOME and the current user's home folder from the password
// database (err when that lookup failed).
type homes struct {
	env, passwd string
	err         error
}

func currentHomes() homes {
	h := homes{env: os.Getenv("HOME")}
	if u, err := user.Current(); err != nil {
		h.err = err
	} else {
		h.passwd = u.HomeDir
	}
	return h
}

// CheckHome reports whether the macOS Keychain may be used with this
// process's $HOME: nil off macOS, else ErrNotYourHome (wrapped) when $HOME is
// not the user's home folder or that folder cannot be looked up.
// `ferrybox doctor` shows it.
func CheckHome() error { return checkHome(runtime.GOOS, currentHomes()) }

func checkHome(goos string, h homes) error {
	if goos != "darwin" {
		return nil
	}
	const fix = "; run ferrybox with your own HOME, or set FERRYBOX_SECRET_STORE=file to keep secrets in unencrypted files (0600)"
	switch {
	case h.err != nil:
		return fmt.Errorf("%w (cannot look up your home folder: %v)%s", ErrNotYourHome, h.err, fix)
	case h.env == "" || h.passwd == "":
		return fmt.Errorf("%w (HOME is %q, your home folder is %q)%s", ErrNotYourHome, h.env, h.passwd, fix)
	case samePath(h.env, h.passwd):
		return nil
	default:
		return fmt.Errorf("%w (HOME is %s, your home folder is %s)%s", ErrNotYourHome, h.env, h.passwd, fix)
	}
}

// samePath compares a and b cleaned and with symlinks resolved where they
// exist (macOS /var is /private/var, for instance).
func samePath(a, b string) bool {
	resolve := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	return resolve(a) == resolve(b)
}

func open(o Options, goos string, haveKeychain bool, h homes) (Store, error) {
	switch o.Backend {
	case "keychain":
		if err := checkHome(goos, h); err != nil {
			return nil, err
		}
		return NewKeychain(o.Service)
	case "file":
		return NewFile(o.Dir)
	case "":
		if haveKeychain {
			if err := checkHome(goos, h); err != nil {
				return nil, err
			}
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
