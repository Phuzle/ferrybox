//go:build !unix

package pull

import (
	"errors"
	"os"
	"os/exec"
	"time"
)

func ownGroup(*exec.Cmd) {}

func stopGroup(pid int, _ time.Duration, _ <-chan struct{}) {
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}

func diskFree(string) (int64, error) { return 0, errors.New("not supported on this system") }
