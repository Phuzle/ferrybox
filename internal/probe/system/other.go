//go:build !linux

package system

import (
	"errors"
	"os"
	"time"
)

// Only Linux has a server to measure. Elsewhere this reads recorded trees.

func readInto(name string, _ *[]byte) ([]byte, error) { return os.ReadFile(name) }

func readDirs(name string) ([]string, error) {
	list, err := os.ReadDir(name)
	var out []string
	for _, d := range list {
		if d.IsDir() {
			out = append(out, d.Name())
		}
	}
	return out, err
}

func inode(string) uint64               { return 0 }
func space(string) (int64, int64, bool) { return 0, 0, false }
func usage() time.Duration              { return 0 }

type watch struct{}

func newWatch(string) (*watch, error) { return nil, errors.ErrUnsupported }
func (*watch) on([]string)            {}
func (*watch) take() map[string]int   { return nil }
