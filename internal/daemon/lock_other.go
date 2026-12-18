//go:build !unix

package daemon

import "errors"

// ErrLocked means another daemon holds the workspace.
var ErrLocked = errors.New("another ferrybox is already running in this workspace")

// Lock is not available on this platform; ferrybox runs on macOS and Linux.
type Lock struct{}

func AcquireLock(path string) (*Lock, error) {
	return nil, errors.New("lock: ferrybox serve runs on macOS and Linux only")
}

func (l *Lock) Release() error { return nil }
