package main

import (
	"errors"
	"io"
)

func dockerRules(_ []string, _, stderr io.Writer) int {
	return dockerFail(stderr, "rules", errors.New("not here yet"))
}
