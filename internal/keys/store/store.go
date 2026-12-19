// Package store keeps ferrybox's secrets (private keys, passphrases, tokens)
// as opaque bytes by id.
//
// Backends:
//   - Keychain (macOS): generic password items in the login keychain, service
//     "dev.phuzle.ferrybox", one item per id. Needs cgo.
//   - File: one 0600 file per id in a 0700 folder. Not encrypted; it is the
//     fallback where there is no Keychain, and `ferrybox doctor` warns about it.
//   - Memory: for tests.
//
// Every backend is safe for concurrent use and passes the same tests
// (package storetest).
package store

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// Store holds secret bytes by id.
type Store interface {
	// Put stores secret under a new id. If the id is taken it returns
	// ErrExists and changes nothing: a store never writes into an existing
	// entry, which on macOS may be a Keychain item another program made in
	// order to read what ferrybox writes. To replace a secret, Delete it first.
	Put(id string, secret []byte) error
	// Get returns a copy of the secret stored under id, or ErrNotFound.
	// Callers should Wipe it when done.
	Get(id string) ([]byte, error)
	// Delete removes the secret stored under id, or returns ErrNotFound.
	Delete(id string) error
	// List returns every id in the store, sorted.
	List() ([]string, error)
	// Backend names the backend ("keychain", "file", "memory") for logs and
	// `ferrybox doctor`.
	Backend() string
	// Encrypted reports whether secrets are encrypted at rest. The file
	// backend is not; doctor warns about it.
	Encrypted() bool
}

// Errors. Backends wrap them, so test with errors.Is.
var (
	// ErrNotFound: no secret under that id.
	ErrNotFound = errors.New("secret not found")
	// ErrExists: Put found an entry under that id already. On the Keychain
	// another program may have created it.
	ErrExists = errors.New("secret already exists")
	// ErrInvalidID: the id breaks the grammar of ValidID.
	ErrInvalidID = errors.New("invalid secret id")
	// ErrTooLarge: the secret is over MaxSecretSize.
	ErrTooLarge = errors.New("secret too large")
	// ErrDenied: the user or the system refused access (a Keychain prompt was
	// cancelled, or this build is not allowed to read the item).
	ErrDenied = errors.New("access to the secret store denied")
	// ErrUnavailable: the backend cannot be used now (Keychain locked with no
	// way to prompt, no Keychain in this build or session).
	ErrUnavailable = errors.New("secret store unavailable")
)

// MaxSecretSize is the largest secret a store accepts: 1 MiB, far more than
// any SSH private key.
const MaxSecretSize = 1 << 20

// Service is the Keychain service name of ferrybox's items:
// dev.phuzle.<namespace>, so dev.phuzle.ferrybox, or dev.phuzle.ferrybox-dev
// for a development build (internal/ns).
var Service = ns.Label(ns.Name())

// Ids are lowercase so they are safe as file names on case-insensitive file
// systems (APFS by default).
var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,127}$`)

// ValidID reports whether id can name a secret: 1 to 128 characters of
// a-z 0-9 . _ : -, starting with a letter or digit. For example
// "key:01jfd3k2m8" or "passphrase:01jfd3k2m8".
func ValidID(id string) bool { return idRe.MatchString(id) }

func checkID(id string) error {
	if !ValidID(id) {
		return fmt.Errorf("%w: %q", ErrInvalidID, id)
	}
	return nil
}

func checkPut(id string, secret []byte) error {
	if err := checkID(id); err != nil {
		return err
	}
	if len(secret) > MaxSecretSize {
		return fmt.Errorf("%w: %d bytes, at most %d", ErrTooLarge, len(secret), MaxSecretSize)
	}
	return nil
}

// Wipe overwrites b with zeros. Use it on secrets from Get once done.
func Wipe(b []byte) { clear(b) }
