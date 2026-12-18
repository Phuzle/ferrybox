//go:build darwin && !cgo

package sshm

import "errors"

// Without cgo there is no proc_pidinfo: askpass refuses every client (as
// the Keychain store is unavailable without cgo).
func procInfo(int) (procStat, error) {
	return procStat{}, errors.New("checking askpass clients needs a cgo build on macOS")
}
