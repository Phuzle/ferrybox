//go:build !darwin || !cgo

package notifier

import (
	"fmt"
	"io"
)

func post(_ Request, stderr io.Writer) int { return unsupported(stderr) }

func authorize(stderr io.Writer) int { return unsupported(stderr) }

func launched(stderr io.Writer) int { return unsupported(stderr) }

func unsupported(stderr io.Writer) int {
	fmt.Fprintln(stderr, "notifier: needs macOS and a build with cgo")
	return ExitError
}
