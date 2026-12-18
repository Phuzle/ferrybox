package keys

import (
	"fmt"
	"slices"
	"sort"
	"sync"
)

// Repo keeps key metadata (never private key material). The daemon's
// metadata database implements it; MemRepo is the in-memory version.
type Repo interface {
	// Add stores a new key. It returns ErrExists if the ID is taken and
	// ErrNameTaken if the name is.
	Add(k Key) error
	// Update replaces the key with k.ID, or returns ErrNotFound.
	Update(k Key) error
	// Get returns the key with id, or ErrNotFound.
	Get(id string) (Key, error)
	// List returns every key, sorted by name.
	List() ([]Key, error)
	// Delete removes the key with id, or returns ErrNotFound.
	Delete(id string) error
}

// MemRepo is a Repo in memory, safe for concurrent use.
type MemRepo struct {
	mu   sync.Mutex
	keys map[string]Key
}

// NewMemRepo returns an empty MemRepo.
func NewMemRepo() *MemRepo { return &MemRepo{keys: map[string]Key{}} }

func (r *MemRepo) Add(k Key) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.keys[k.ID]; ok {
		return fmt.Errorf("%w: %s", ErrExists, k.ID)
	}
	for _, o := range r.keys {
		if o.Name == k.Name {
			return fmt.Errorf("%w: %q", ErrNameTaken, k.Name)
		}
	}
	r.keys[k.ID] = clone(k)
	return nil
}

func (r *MemRepo) Update(k Key) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.keys[k.ID]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, k.ID)
	}
	for _, o := range r.keys {
		if o.ID != k.ID && o.Name == k.Name {
			return fmt.Errorf("%w: %q", ErrNameTaken, k.Name)
		}
	}
	r.keys[k.ID] = clone(k)
	return nil
}

func (r *MemRepo) Get(id string) (Key, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return Key{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return clone(k), nil
}

func (r *MemRepo) List() ([]Key, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Key, 0, len(r.keys))
	for _, k := range r.keys {
		out = append(out, clone(k))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (r *MemRepo) Delete(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.keys[id]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	delete(r.keys, id)
	return nil
}

// clone copies k so callers cannot change the stored key; hosts come back
// sorted, as SQLRepo returns them.
func clone(k Key) Key {
	k.Hosts = slices.Clone(k.Hosts)
	if k.Hosts == nil {
		k.Hosts = []string{}
	}
	slices.Sort(k.Hosts)
	return k
}
