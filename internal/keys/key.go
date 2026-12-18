package keys

import (
	"errors"
	"time"
)

// Type is an SSH key algorithm as ferrybox names it.
type Type string

// Key types ferrybox can generate or import.
const (
	Ed25519   Type = "ed25519"
	RSA       Type = "rsa"
	ECDSA     Type = "ecdsa"
	Ed25519SK Type = "ed25519-sk"
	ECDSASK   Type = "ecdsa-sk"
)

// SecurityKey reports whether keys of type t live on a hardware security key.
func (t Type) SecurityKey() bool { return t == Ed25519SK || t == ECDSASK }

// Location says where a key's private half lives.
type Location string

const (
	// InStore: the private key is in the secret store (the Keychain on macOS).
	InStore Location = "store"
	// InFile: the private key is a 0600 file in ~/.ssh/ferrybox/keys, kept
	// there because the user asked for one other tools can read.
	InFile Location = "file"
	// OnSecurityKey: the private key is on a hardware security key; the store
	// holds only the key handle ssh-keygen wrote.
	OnSecurityKey Location = "security-key"
	// PublicOnly: only the public key was imported (a .pub file), e.g. to
	// install on servers a key that lives on another machine.
	PublicOnly Location = "public-only"
)

// Key is the metadata ferrybox keeps about one key pair. It never holds
// private key material.
type Key struct {
	// ID is stable for a key pair: the first 12 hex digits of the SHA-256 of
	// the public key's wire form, so importing the same key twice is caught.
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Type        Type      `json:"type"`
	Bits        int       `json:"bits"`
	Fingerprint string    `json:"fingerprint"` // "SHA256:…", as ssh-keygen -l prints it
	Comment     string    `json:"comment"`
	PublicKey   string    `json:"public_key"` // one authorized_keys line, with the comment
	Created     time.Time `json:"created"`
	Location    Location  `json:"location"`
	// Path is the private key file of an InFile key; for an imported key, the
	// file it came from (informational: ferrybox does not read it again).
	Path string `json:"path,omitempty"`
	// Encrypted is true when the private key is stored passphrase protected.
	Encrypted bool `json:"encrypted"`
	// Hosts are the SSH hosts that use this key. Filled in by the SSH pillar.
	Hosts []string `json:"hosts"`
}

// RSA sizes: ferrybox refuses RSA keys under RSAMinBits and warns under
// RSAWarnBits (it only generates 3072 and 4096).
const (
	RSAMinBits  = 2048
	RSAWarnBits = 3072
)

// Errors returned by this package. Match them with errors.Is.
var (
	ErrNotFound         = errors.New("keys: no such key")
	ErrAmbiguous        = errors.New("keys: more than one key matches")
	ErrExists           = errors.New("keys: key already exists")
	ErrNameTaken        = errors.New("keys: name already in use")
	ErrPassphraseNeeded = errors.New("keys: the private key is passphrase protected")
	ErrWrongPassphrase  = errors.New("keys: wrong passphrase")
	ErrUnsupported      = errors.New("keys: unsupported key")
	ErrNoPrivateKey     = errors.New("keys: no private key held for this key")
	ErrWeakKey          = errors.New("keys: key too weak")
	ErrNotAKey          = errors.New("keys: not a key file we can read")
	ErrInvalidName      = errors.New("keys: invalid name")
)
