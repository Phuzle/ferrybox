//go:build !unix

package docker

import "errors"

func stopProcess(int) error { return errors.ErrUnsupported }
