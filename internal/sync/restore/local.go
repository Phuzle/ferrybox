package restore

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// Local is the Source of the store on this machine.
func Local(st *store.Store) Source { return localSource{st} }

type localSource struct{ st *store.Store }

func (s localSource) Snapshot(ctx context.Context, tenant, job, tag string) ([]byte, error) {
	return s.st.Snapshot(ctx, tenant, job, tag)
}

func (s localSource) Blob(ctx context.Context, tenant, digest string) ([]byte, error) {
	return s.st.ReadBlob(ctx, tenant, digest)
}

// LocalKeys are the public halves of every receipt key st holds: what to
// trust when reading st itself.
func LocalKeys(ctx context.Context, st *store.Store) ([]ed25519.PublicKey, error) {
	keys, err := st.ReceiptKeys(ctx)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errors.New("no receipt keys yet: nothing has been committed")
	}
	out := make([]ed25519.PublicKey, len(keys))
	for i, k := range keys {
		if out[i], err = protocol.ParseKeyID(k.Key); err != nil {
			return nil, fmt.Errorf("receipt key %q: %w", k.Key, err)
		}
	}
	return out, nil
}
