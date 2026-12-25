package notify

import (
	"context"
	"flag"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// Alerter shows a desktop alert.
type Alerter interface {
	Alert(ctx context.Context, title, body string) error
}

// AlertFunc makes a function an Alerter.
type AlertFunc func(ctx context.Context, title, body string) error

func (f AlertFunc) Alert(ctx context.Context, title, body string) error { return f(ctx, title, body) }

// Desktop is this system's Alerter: osascript on macOS, notify-send on Linux,
// nothing elsewhere. Outside the ferrybox namespace, titles name it (see
// NamespaceTitle), so a development build's alerts are told apart. Under go
// test it shows nothing: a test that forgets its own Alerter bothers nobody.
func Desktop() Alerter {
	var c Command
	switch runtime.GOOS {
	case "darwin":
		c = OsascriptArgv
	case "linux":
		c = NotifySendArgv
	default:
		return AlertFunc(func(context.Context, string, string) error { return nil })
	}
	return AlertFunc(func(ctx context.Context, title, body string) error {
		if flag.Lookup("test.v") != nil {
			return nil
		}
		return c.Alert(ctx, NamespaceTitle(ns.Name(), title), body)
	})
}

// NamespaceTitle is title as an alert of namespace name shows it: as is for
// ferrybox; for another namespace its leading "ferrybox" becomes
// "ferrybox (dev)" (ns.Title), or the title gets that prefix.
func NamespaceTitle(name, title string) string {
	if name == ns.Release {
		return title
	}
	if rest, ok := strings.CutPrefix(title, ns.Release+": "); ok {
		title = rest
	}
	return ns.Title(name) + ": " + title
}

// Command is an Alerter that runs the command line argv returns. The title
// and body are arguments, never part of a script or a shell line.
type Command func(title, body string) []string

func (c Command) Alert(ctx context.Context, title, body string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	argv := c(title, body)
	if out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("notification: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// osascriptLines show a macOS notification. The title and text arrive as
// arguments (item 1 and 2 of argv), never inside the AppleScript.
var osascriptLines = []string{
	"on run argv",
	"display notification (item 2 of argv) with title (item 1 of argv)",
	"end run",
}

// OsascriptArgv is the osascript command line that shows title and body.
func OsascriptArgv(title, body string) []string {
	argv := []string{"osascript"}
	for _, l := range osascriptLines {
		argv = append(argv, "-e", l)
	}
	return append(argv, clean(title, 120), clean(body, 400))
}

// NotifySendArgv is the notify-send command line that shows title and body.
// "--" ends the options, so a title that starts with "-" is not one.
func NotifySendArgv(title, body string) []string {
	return []string{"notify-send", "--app-name=" + ns.Name(), "--", clean(title, 120), clean(body, 400)}
}

// clean replaces control characters with spaces and cuts s to max
// characters, which is what an alert can show.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}
