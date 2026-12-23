//go:build !unix

package history

import "errors"

func diskSpace(string) (free, size int64, err error) {
	return 0, 0, errors.New("not supported on this system")
}
