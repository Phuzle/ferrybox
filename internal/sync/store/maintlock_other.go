//go:build !unix

package store

// LockMaintenance is a no-op where flock does not exist.
func (s *Store) LockMaintenance() (unlock func(), ok bool, err error) { return func() {}, true, nil }
