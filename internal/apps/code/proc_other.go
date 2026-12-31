//go:build !unix

package code

import "os/exec"

func ownGroup(*exec.Cmd) {}
