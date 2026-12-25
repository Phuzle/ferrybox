// Package agent is the ferrybox agent: an ssh-agent that signs with the keys
// ferrybox holds (Keychain, file store or key files) and lists only those.
//
// The daemon serves it on <workspace>/agent.sock (0600). ssh, git, scp and
// Sync jobs reach it through SSH_AUTH_SOCK or IdentityAgent. Keys are managed
// with `ferrybox keys`, so the agent refuses add, remove and lock requests.
//
// Each signature goes through a Confirmer first. The default allows every
// use; the menu bar app (M6) will plug in Touch ID there.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"golang.org/x/crypto/ssh"
	sshagent "golang.org/x/crypto/ssh/agent"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/keys"
)

// Keys is what the agent needs from ferrybox's key manager; *keys.Manager
// implements it.
type Keys interface {
	List() ([]keys.Key, error)
	Signer(k keys.Key) (ssh.Signer, error)
}

// Request describes one signature the agent is about to make.
//
// TODO(M6): before a real prompt (Touch ID) uses this, add who is asking
// (the peer's pid and uid from the socket) and what is being signed (the
// session's user and host, parsed from data), so the prompt can say so.
type Request struct {
	Key keys.Key
	// Algorithm is the signature algorithm asked for, e.g. "ssh-ed25519" or
	// "rsa-sha2-512".
	Algorithm string
	// DataLen is the size of the data to sign (a session hash for logins).
	DataLen int
	Time    time.Time
}

// Confirmer decides whether a signature may be made. It returns nil to allow
// it; any error refuses it and is logged. Confirm may block (to show a
// prompt) until ctx ends.
type Confirmer interface {
	Confirm(ctx context.Context, r Request) error
}

// ConfirmFunc adapts a function to a Confirmer.
type ConfirmFunc func(ctx context.Context, r Request) error

// Confirm implements Confirmer.
func (f ConfirmFunc) Confirm(ctx context.Context, r Request) error { return f(ctx, r) }

// AllowAll is the default Confirmer: every use is allowed.
var AllowAll Confirmer = ConfirmFunc(func(context.Context, Request) error { return nil })

// ErrRefused is returned for requests the ferrybox agent does not serve:
// adding, removing and locking keys. ssh-add reports it as a failure.
var ErrRefused = cli.Error("ferrybox agent: keys are managed with `%[1]s keys`; add, remove and lock are refused")

// ErrDenied wraps a Confirmer's refusal.
var ErrDenied = errors.New("ferrybox agent: signature denied")

// ErrUnknownKey: the key asked for is not one ferrybox lists.
var ErrUnknownKey = errors.New("ferrybox agent: no such key")

// ConfirmTimeout bounds how long a Confirmer may take for one signature.
const ConfirmTimeout = 60 * time.Second

// Agent implements golang.org/x/crypto/ssh/agent.ExtendedAgent on Keys.
type Agent struct {
	keys    Keys
	confirm Confirmer
	log     *slog.Logger
	// ctx is cancelled by Stop (Server.Close), so a pending confirmation
	// ends at shutdown instead of holding the server open.
	ctx  context.Context
	stop context.CancelFunc
	now  func() time.Time
}

// New returns an agent on k. A nil confirm means AllowAll; a nil log
// discards.
func New(k Keys, confirm Confirmer, log *slog.Logger) *Agent {
	if confirm == nil {
		confirm = AllowAll
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Agent{keys: k, confirm: confirm, log: log, now: time.Now, ctx: ctx, stop: stop}
}

var _ sshagent.ExtendedAgent = (*Agent)(nil)

// Stop cancels pending and future confirmations; signing fails from then
// on. Server.Close calls it.
func (a *Agent) Stop() { a.stop() }

// ErrStopped: the agent is shutting down.
var ErrStopped = errors.New("ferrybox agent: shutting down")

// ErrSHA1 is returned for an ssh-rsa signature request without a SHA-2
// flag: ferrybox does not make SHA-1 signatures (OpenSSH 8.8+ always asks
// for rsa-sha2-256 or -512).
var ErrSHA1 = errors.New("ferrybox agent: refusing a SHA-1 (ssh-rsa) signature; use an ssh that asks for rsa-sha2-256 or rsa-sha2-512")

// usable reports whether the agent can sign with k: it needs the private key
// in ferrybox. Public-only keys have none, and ssh signs with security keys
// itself (through their handle file).
func usable(k keys.Key) bool {
	return k.Location == keys.InStore || k.Location == keys.InFile
}

// List returns the keys the agent can sign with. The comment is the key's
// ferrybox name, so `ssh-add -l` shows what `ferrybox keys ls` shows.
func (a *Agent) List() ([]*sshagent.Key, error) {
	all, err := a.keys.List()
	if err != nil {
		a.log.Error("agent: list keys", "err", err)
		return nil, err
	}
	out := []*sshagent.Key{}
	for _, k := range all {
		if !usable(k) {
			continue
		}
		pub, _, err := keys.ParsePublic([]byte(k.PublicKey))
		if err != nil {
			a.log.Warn("agent: skipping a key with a bad public key", "key", k.Name, "err", err)
			continue
		}
		out = append(out, &sshagent.Key{Format: pub.Type(), Blob: pub.Marshal(), Comment: k.Name})
	}
	return out, nil
}

// Sign signs data with the key whose public half is key.
func (a *Agent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return a.SignWithFlags(key, data, 0)
}

// SignWithFlags signs data, honouring the RSA SHA-2 flags of
// draft-miller-ssh-agent (rsa-sha2-256 and rsa-sha2-512).
func (a *Agent) SignWithFlags(key ssh.PublicKey, data []byte, flags sshagent.SignatureFlags) (*ssh.Signature, error) {
	k, err := a.find(key)
	if err != nil {
		return nil, err
	}
	algo := key.Type()
	if algo == ssh.KeyAlgoRSA {
		switch {
		case flags&sshagent.SignatureFlagRsaSha512 != 0:
			algo = ssh.KeyAlgoRSASHA512
		case flags&sshagent.SignatureFlagRsaSha256 != 0:
			algo = ssh.KeyAlgoRSASHA256
		default:
			a.log.Warn("agent: refused a SHA-1 signature", "key", k.Name, "fingerprint", k.Fingerprint)
			return nil, ErrSHA1
		}
	}
	if a.ctx.Err() != nil {
		return nil, ErrStopped
	}
	req := Request{Key: k, Algorithm: algo, DataLen: len(data), Time: a.now()}
	ctx, cancel := context.WithTimeout(a.ctx, ConfirmTimeout)
	err = a.confirm.Confirm(ctx, req)
	cancel()
	if err == nil && a.ctx.Err() != nil {
		err = ErrStopped // a confirmer that ignored its context
	}
	if err != nil {
		a.log.Warn("agent: signature denied", "key", k.Name, "fingerprint", k.Fingerprint, "err", err)
		return nil, fmt.Errorf("%w: %v", ErrDenied, err)
	}
	signer, err := a.keys.Signer(k)
	if err != nil {
		a.log.Error("agent: load key", "key", k.Name, "err", err)
		return nil, err
	}
	var sig *ssh.Signature
	if algo == key.Type() {
		sig, err = signer.Sign(nil, data)
	} else if as, ok := signer.(ssh.AlgorithmSigner); ok {
		sig, err = as.SignWithAlgorithm(nil, data, algo)
	} else {
		err = fmt.Errorf("ferrybox agent: %q cannot sign with %s", k.Name, algo)
	}
	if err != nil {
		a.log.Error("agent: sign", "key", k.Name, "err", err)
		return nil, err
	}
	a.log.Info("agent: signed", "key", k.Name, "fingerprint", k.Fingerprint, "algorithm", sig.Format)
	return sig, nil
}

func (a *Agent) find(key ssh.PublicKey) (keys.Key, error) {
	want := keys.Fingerprint(key)
	all, err := a.keys.List()
	if err != nil {
		return keys.Key{}, err
	}
	for _, k := range all {
		if k.Fingerprint == want && usable(k) {
			return k, nil
		}
	}
	return keys.Key{}, fmt.Errorf("%w: %s", ErrUnknownKey, want)
}

// Add is refused: keys are added with `ferrybox keys new` or `import`.
func (a *Agent) Add(sshagent.AddedKey) error { return ErrRefused }

// Remove is refused: keys are removed with `ferrybox keys rm`.
func (a *Agent) Remove(ssh.PublicKey) error { return ErrRefused }

// RemoveAll is refused.
func (a *Agent) RemoveAll() error { return ErrRefused }

// Lock is refused: the store guards the keys (Keychain, Touch ID in M6).
func (a *Agent) Lock([]byte) error { return ErrRefused }

// Unlock is refused.
func (a *Agent) Unlock([]byte) error { return ErrRefused }

// Signers is not offered: signing goes through Sign, past the Confirmer.
func (a *Agent) Signers() ([]ssh.Signer, error) { return nil, ErrRefused }

// Extension reports every extension as unsupported.
func (a *Agent) Extension(string, []byte) ([]byte, error) {
	return nil, sshagent.ErrExtensionUnsupported
}
