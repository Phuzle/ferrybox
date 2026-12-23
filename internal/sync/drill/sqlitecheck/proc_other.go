//go:build !unix

package sqlitecheck

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

var errNoLimits = errors.New("not supported on this system")

func alone(*exec.Cmd) {}

func kill(cmd *exec.Cmd) error { return cmd.Process.Kill() }

func outOfTime(*os.ProcessState) bool { return false }

// Without limits nothing is opened.
func limitSelf(request) error { return errNoLimits }

func memoryUsed() (int64, error) { return 0, errNoLimits }

func memoryOf(context.Context, int) (int64, error) { return 0, errNoLimits }
