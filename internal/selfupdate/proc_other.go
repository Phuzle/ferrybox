//go:build !unix

package selfupdate

import "os/exec"

// There is no Homebrew here; the default cancellation is enough.
func ownGroup(*exec.Cmd)  {}
func killGroup(*exec.Cmd) {}
