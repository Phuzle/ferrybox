//go:build unix

package store

import (
	"context"
	"errors"
	"testing"
)

// While another process holds the maintenance lock (as the daemon does for
// a prune and sweep, or `scrub -now` run without the daemon), a scrub does
// not start. flock conflicts between two open files of one process too,
// so one process stands in for two here.
func TestScrubWaitsForMaintenanceLock(t *testing.T) {
	f := newFixture(t)
	f.tenant(t, "acme")
	f.put(t, "acme", []byte("x"))
	unlock, ok, err := f.s.LockMaintenance()
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if _, ok, _ := f.s.LockMaintenance(); ok {
		t.Error("the lock was taken twice")
	}
	if _, err := f.s.Scrub(context.Background(), ScrubOptions{Rate: -1}); !errors.Is(err, ErrScrubRunning) {
		t.Errorf("scrub under the lock: %v", err)
	}
	unlock()
	if rep, err := f.s.Scrub(context.Background(), ScrubOptions{Rate: -1}); err != nil || rep.Blobs != 1 {
		t.Errorf("scrub after: %+v %v", rep, err)
	}
}
