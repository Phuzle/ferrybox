//go:build unix

package store

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// LockMaintenance takes, without waiting, the lock that keeps a scrub,
// prune or sweep in one process from running while another process (the
// daemon, or `snapshots scrub -now` without it) does one on the same store.
// ok is false if another process holds it. A process that holds it must not
// take it again: flock locks conflict between open files of one process too.
func (s *Store) LockMaintenance() (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(filepath.Join(s.dir, "maintenance.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, true, nil
}
