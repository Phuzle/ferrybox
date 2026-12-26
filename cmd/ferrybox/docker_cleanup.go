package main

import (
	"errors"
	"io"
)

func dockerCleanup(_ []string, _, stderr io.Writer) int {
	return dockerFail(stderr, "cleanup", errors.New("not here yet"))
}
