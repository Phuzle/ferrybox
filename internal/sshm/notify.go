package sshm

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Notifier shows the user a desktop notification.
type Notifier interface {
	Notify(ctx context.Context, title, body string) error
}

// NotifyFunc makes a function a Notifier.
type NotifyFunc func(ctx context.Context, title, body string) error

func (f NotifyFunc) Notify(ctx context.Context, title, body string) error { return f(ctx, title, body) }

// notifyScript shows a macOS notification. The title and text arrive as
// arguments (item 1 and 2 of argv), never inside the AppleScript.
var notifyScript = []string{
	"on run argv",
	"display notification (item 2 of argv) with title (item 1 of argv)",
	"end run",
}

// NotifyArgv is the osascript command line that shows title and body.
// Control characters are replaced by spaces and both are cut to a length
// a notification can show.
func NotifyArgv(title, body string) []string {
	clean := func(s string, max int) string {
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
	argv := []string{"osascript"}
	for _, l := range notifyScript {
		argv = append(argv, "-e", l)
	}
	return append(argv, clean(title, 120), clean(body, 400))
}

// Osascript is the macOS Notifier: osascript's display notification.
type Osascript struct{}

func (Osascript) Notify(ctx context.Context, title, body string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	argv := NotifyArgv(title, body)
	if out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("notification: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
