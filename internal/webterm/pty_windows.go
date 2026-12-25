package webterm

import (
	"errors"
	"os"
	"os/exec"
)

const supported = false

var errNoPTY = errors.New("terminals in the dashboard do not work on Windows")

func startPTY(*exec.Cmd, winsize) (*os.File, error) { return nil, errNoPTY }
func setSize(*os.File, winsize) error               { return errNoPTY }
func hangUp(p *os.Process)                          { p.Kill() }
