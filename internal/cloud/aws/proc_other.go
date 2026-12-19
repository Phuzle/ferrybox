//go:build !unix

package aws

import "os/exec"

// ownGroup leaves cmd as it is where process groups do not exist: its
// cancellation kills aws itself.
func ownGroup(*exec.Cmd) {}
