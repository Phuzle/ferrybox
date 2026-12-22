//go:build !unix

package sshdtest

import "context"

// lockFile is a no-op where flock does not exist.
func lockFile(context.Context, string) (func(), error) { return func() {}, nil }
