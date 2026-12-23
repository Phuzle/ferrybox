package sqlitecheck

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
)

const dataLimit = true

// memoryUsed is what this process has in memory now. Its peak would not do:
// on Linux that starts at what the parent had.
func memoryUsed() (int64, error) { return resident("self") }

// memoryOf is what another process has in memory. There may be no ps.
func memoryOf(_ context.Context, pid int) (int64, error) { return resident(strconv.Itoa(pid)) }

func resident(pid string) (int64, error) {
	b, err := os.ReadFile("/proc/" + pid + "/statm")
	if err != nil {
		return 0, err
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0, errors.New("/proc/<pid>/statm is not as expected")
	}
	pages, err := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize()), err
}
