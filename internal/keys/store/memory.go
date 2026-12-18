package store

import (
	"fmt"
	"slices"
	"sync"
)

// Memory is an in-memory Store for tests. The zero value is not usable; call
// NewMemory.
type Memory struct {
	mu sync.Mutex
	m  map[string][]byte
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory { return &Memory{m: map[string][]byte{}} }

// Put implements Store.
func (s *Memory) Put(id string, secret []byte) error {
	if err := checkPut(id, secret); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[id]; ok {
		return fmt.Errorf("%w: %s", ErrExists, id)
	}
	s.m[id] = append([]byte{}, secret...)
	return nil
}

// Get implements Store.
func (s *Memory) Get(id string) ([]byte, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return append([]byte{}, b...), nil
}

// Delete implements Store.
func (s *Memory) Delete(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	Wipe(b)
	delete(s.m, id)
	return nil
}

// List implements Store.
func (s *Memory) List() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.m))
	for id := range s.m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

// Backend implements Store.
func (s *Memory) Backend() string { return "memory" }

// Encrypted implements Store. Memory is never written to disk.
func (s *Memory) Encrypted() bool { return true }
