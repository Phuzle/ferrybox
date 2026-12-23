//go:build unix && !linux

package sqlitecheck

import (
	"runtime"
	"syscall"
)

const dataLimit = false

// memoryUsed is the most this process had in memory so far.
func memoryUsed() (int64, error) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, err
	}
	if runtime.GOOS == "darwin" {
		return int64(ru.Maxrss), nil
	}
	return int64(ru.Maxrss) << 10, nil
}
