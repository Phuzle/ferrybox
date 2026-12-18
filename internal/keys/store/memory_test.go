package store_test

import (
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/keys/store/storetest"
)

func TestMemory(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.NewMemory() })
}

func TestValidID(t *testing.T) {
	for _, id := range []string{"a", "0", "key:01jfd3k2m8", "passphrase.x_y-z"} {
		if !store.ValidID(id) {
			t.Errorf("ValidID(%q) = false", id)
		}
	}
}
