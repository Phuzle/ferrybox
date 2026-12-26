//go:build !unix

package docker

import "os/exec"

func setLeftOver(*exec.Cmd) {}
