// Package storetest is the behaviour every store.Store backend must have.
// Each backend's tests call Run with a function that returns an empty store.
package storetest

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Run tests the store that open returns. open is called once per subtest and
// must return an empty store; Run removes what it adds.
func Run(t *testing.T, open func(t *testing.T) store.Store) {
	t.Run("RoundTrip", func(t *testing.T) {
		s := open(t)
		secrets := map[string][]byte{
			"key:a":        []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nfake\n-----END OPENSSH PRIVATE KEY-----\n"),
			"binary":       {0, 1, 2, 0xff, 0, 0xfe},
			"empty":        {},
			"passphrase.b": []byte("correct horse"),
		}
		for id, v := range secrets {
			put(t, s, id, v)
		}
		for id, want := range secrets {
			if got := get(t, s, id); !bytes.Equal(got, want) {
				t.Errorf("Get(%q) = %q, want %q", id, got, want)
			}
		}
		ids, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"binary", "empty", "key:a", "passphrase.b"}
		if !slices.Equal(ids, want) {
			t.Errorf("List = %q, want %q", ids, want)
		}
	})

	t.Run("AddOnly", func(t *testing.T) {
		s := open(t)
		put(t, s, "k", []byte("one"))
		if err := s.Put("k", []byte("two")); !errors.Is(err, store.ErrExists) {
			t.Fatalf("Put over an existing id = %v, want ErrExists", err)
		}
		if got := get(t, s, "k"); string(got) != "one" {
			t.Errorf("a refused Put changed the secret: %q", got)
		}
		// Replacing is Delete, then Put.
		if err := s.Delete("k"); err != nil {
			t.Fatal(err)
		}
		put(t, s, "k", []byte("two"))
		if got := get(t, s, "k"); string(got) != "two" {
			t.Errorf("after Delete and Put: %q, want %q", got, "two")
		}
		if ids, _ := s.List(); !slices.Equal(ids, []string{"k"}) {
			t.Errorf("List = %q, want one id", ids)
		}
	})

	t.Run("Copies", func(t *testing.T) {
		s := open(t)
		in := []byte("secret")
		put(t, s, "k", in)
		in[0] = 'X'
		out := get(t, s, "k")
		if string(out) != "secret" {
			t.Fatalf("store kept the caller's slice: %q", out)
		}
		store.Wipe(out)
		if got := get(t, s, "k"); string(got) != "secret" {
			t.Fatalf("Wipe on a Get result changed the store: %q", got)
		}
	})

	t.Run("NotFound", func(t *testing.T) {
		s := open(t)
		if _, err := s.Get("missing"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get(missing) = %v, want ErrNotFound", err)
		}
		if err := s.Delete("missing"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Delete(missing) = %v, want ErrNotFound", err)
		}
		if ids, err := s.List(); err != nil || len(ids) != 0 {
			t.Errorf("List on an empty store = %q, %v", ids, err)
		}
	})

	t.Run("Delete", func(t *testing.T) {
		s := open(t)
		put(t, s, "a", []byte("1"))
		put(t, s, "b", []byte("2"))
		if err := s.Delete("a"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get("a"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get after Delete = %v, want ErrNotFound", err)
		}
		if ids, _ := s.List(); !slices.Equal(ids, []string{"b"}) {
			t.Errorf("List = %q, want [b]", ids)
		}
		if err := s.Delete("a"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("second Delete = %v, want ErrNotFound", err)
		}
	})

	t.Run("InvalidID", func(t *testing.T) {
		s := open(t)
		long := string(bytes.Repeat([]byte("a"), 129))
		for _, id := range []string{"", "Key", "-a", ".a", "a/b", "../a", "a b", "é", "a\x00", long} {
			if err := s.Put(id, []byte("x")); !errors.Is(err, store.ErrInvalidID) {
				t.Errorf("Put(%q) = %v, want ErrInvalidID", id, err)
			}
			if _, err := s.Get(id); !errors.Is(err, store.ErrInvalidID) {
				t.Errorf("Get(%q) = %v, want ErrInvalidID", id, err)
			}
			if err := s.Delete(id); !errors.Is(err, store.ErrInvalidID) {
				t.Errorf("Delete(%q) = %v, want ErrInvalidID", id, err)
			}
		}
	})

	t.Run("TooLarge", func(t *testing.T) {
		s := open(t)
		if err := s.Put("big", make([]byte, store.MaxSecretSize+1)); !errors.Is(err, store.ErrTooLarge) {
			t.Errorf("Put over the limit = %v, want ErrTooLarge", err)
		}
		put(t, s, "max", bytes.Repeat([]byte{7}, store.MaxSecretSize))
		if got := get(t, s, "max"); len(got) != store.MaxSecretSize {
			t.Errorf("Get(max) has %d bytes", len(got))
		}
	})

	t.Run("Concurrent", func(t *testing.T) {
		s := open(t)
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				id := fmt.Sprintf("c%d", i)
				for j := range 5 {
					if err := s.Put(id, []byte(fmt.Sprint(j))); err != nil {
						t.Error(err)
						return
					}
					if _, err := s.Get(id); err != nil {
						t.Error(err)
						return
					}
					if j < 4 {
						if err := s.Delete(id); err != nil {
							t.Error(err)
							return
						}
					}
				}
			})
		}
		wg.Wait()
		if ids, _ := s.List(); len(ids) != 8 {
			t.Errorf("List has %d ids, want 8", len(ids))
		}
	})

	t.Run("Describe", func(t *testing.T) {
		s := open(t)
		if s.Backend() == "" {
			t.Error("Backend() is empty")
		}
	})
}

func put(t *testing.T, s store.Store, id string, v []byte) {
	t.Helper()
	if err := s.Put(id, v); err != nil {
		t.Fatalf("Put(%q): %v", id, err)
	}
}

func get(t *testing.T, s store.Store, id string) []byte {
	t.Helper()
	b, err := s.Get(id)
	if err != nil {
		t.Fatalf("Get(%q): %v", id, err)
	}
	return b
}
