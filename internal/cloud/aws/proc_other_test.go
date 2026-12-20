//go:build !unix

package aws

import "time"

// processGone: the shell-script fakes that start processes do not run
// here (fakeAWS skips).
func processGone(int, time.Duration) bool { return true }
