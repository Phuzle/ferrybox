package sqlitecheck

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

const dataLimit = true

// memoryUsed is what this process has in memory now. Its peak would not do:
// on Linux that starts at what the parent had.
func memoryUsed() (int64, error) {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, err
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0, errors.New("/proc/self/statm is not as expected")
	}
	pages, err := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize()), err
}
