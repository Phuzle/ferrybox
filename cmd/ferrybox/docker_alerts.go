package main

import (
	"errors"
	"io"
)

func dockerAlerts(_ []string, _, stderr io.Writer) int {
	return dockerFail(stderr, "alerts", errors.New("not here yet"))
}
