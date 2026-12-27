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

// hasApp says whether this binary can be the app.
const hasApp = false

func scriptFor(string, string) string { return "" }

// opensOnClick: there is no click handler here, so the shared check is all.
func opensOnClick(s string) bool { return DashboardURL(s) }
