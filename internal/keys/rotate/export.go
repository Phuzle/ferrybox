package rotate

import (
	"context"

	"github.com/Phuzle/ferrybox/internal/keys"
)

// Proof logs in to one server with one key and nothing else: no other key,
// agent, password or open connection of the user's can stand in for it
// (internal/serversetup proves a new user's login with it).
type Proof struct{ p *proof }

// NewProof prepares logins to dest as user ("" is the ssh configuration's)
// with only k. base says which ssh and which configuration show the way
// there. Close it.
func NewProof(ctx context.Context, m *keys.Manager, k keys.Key, dest, user string, base keys.Remote) (*Proof, error) {
	p, err := newProofAs(ctx, m, k, dest, user, base)
	if err != nil {
		return nil, err
	}
	return &Proof{p}, nil
}

// Remote is the way in with the key. Each use is a new connection.
func (p *Proof) Remote() keys.Remote { return p.p.remote }

// Used counts the signatures the key has made: a login that did not raise it
// got in without the key.
func (p *Proof) Used() int64 { return p.p.signed.Load() }

// Close ends the key's agent and removes its folder.
func (p *Proof) Close() { p.p.Close() }

// Settings are what ssh would use for a destination.
type Settings struct{ s settings }

// ReadSettings asks ssh (ssh -G) with remote's options.
func ReadSettings(ctx context.Context, remote keys.Remote, dest string) (Settings, error) {
	bin := remote.SSH
	if bin == "" {
		bin = "ssh"
	}
	s, err := readSettings(ctx, bin, remote.Args, dest)
	return Settings{s}, err
}

// Get is the first value of a keyword (in lower case); "" for none.
func (s Settings) Get(keyword string) string { return s.s.get(keyword) }

// All are the values of a keyword.
func (s Settings) All(keyword string) []string { return s.s[keyword] }
