package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Alerter posts notifications through the bundle, and through Fallback
// (osascript) whenever it cannot: the bundle could not be written or
// signed, notifications for it are off, the permission prompt is not
// answered yet, or a post failed. Each change of that state is logged once.
type Alerter struct {
	Bundle Bundle
	// Binary is the ferrybox binary copied into the bundle (setup.Self).
	Binary func() (string, error)
	// Fallback shows an alert another way.
	Fallback func(ctx context.Context, title, body string) error
	// Log gets one line per change of state; nil logs nothing.
	Log *slog.Logger
	// Tool runs codesign, lsregister and open; nil runs them.
	Tool Runner
	// Exec runs the bundle's executable with stdin and returns its exit
	// code and output; nil runs it (no shell).
	Exec func(ctx context.Context, exe string, args []string, stdin []byte) (code int, out []byte, err error)
	// PostTimeout caps one post; 0 means 30 s.
	PostTimeout time.Duration

	once       sync.Once
	installErr error
	mu         sync.Mutex
	state      string
}

// Prepare writes or updates the bundle, then has it ask for permission to
// post. The daemon runs it in the background when it starts, so the prompt
// shows then, not at the first alert. The request runs as its own app
// (open -g -a): the prompt goes away, and macOS counts it as a no, when the
// process that asked quits, so it must not die with the daemon. open reuses
// a copy already running, and a decided request ends at once.
func (a *Alerter) Prepare(ctx context.Context) {
	if err := a.install(ctx); err != nil {
		return
	}
	if out, err := a.tool()(ctx, "open", "-g", "-a", a.Bundle.Path(), "--args", Arg, "authorize"); err != nil && ctx.Err() == nil {
		a.note("failed", "notifier: asking for permission failed; using osascript", "err", errText(err, out))
	}
}

// Post shows req through the bundle, or through Fallback.
func (a *Alerter) Post(ctx context.Context, req Request) error {
	if err := a.install(ctx); err != nil {
		return a.fallback(ctx, req)
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	timeout := a.PostTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	code, out, err := a.exec(pctx, a.Bundle.Executable(), []string{Arg, "post"}, data)
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.note("failed", "notifier: posting failed; using osascript", "err", errText(err, out))
	case code == ExitPosted:
		a.note("ok", "notifier: posting through "+a.Bundle.Name()+".app", "app", a.Bundle.Path())
		return nil
	case code == ExitDenied:
		a.note("denied", "notifier: notifications for "+a.Bundle.Name()+" are off in System Settings > Notifications; using osascript")
	case code == ExitUndecided:
		a.note("undecided", "notifier: waiting for an answer to the notification permission prompt; using osascript meanwhile")
	default:
		a.note("failed", "notifier: posting failed; using osascript", "exit", code, "out", strings.TrimSpace(string(out)))
	}
	return a.fallback(ctx, req)
}

func (a *Alerter) fallback(ctx context.Context, req Request) error {
	if a.Fallback == nil {
		return errors.New("notifier: no fallback")
	}
	return a.Fallback(ctx, req.Title, req.Body)
}

// install writes or updates the bundle once per Alerter.
func (a *Alerter) install(ctx context.Context) error {
	a.once.Do(func() {
		a.installErr = func() error {
			if a.Binary == nil {
				return errors.New("notifier: no binary")
			}
			bin, err := a.Binary()
			if err != nil {
				return fmt.Errorf("notifier: %w", err)
			}
			wrote, err := a.Bundle.Install(ctx, bin, a.tool())
			if wrote && err == nil && a.Log != nil {
				a.Log.Info("notifier: wrote the notification app", "app", a.Bundle.Path(), "from", bin)
			}
			return err
		}()
		if a.installErr != nil {
			a.note("install", "notifier: cannot set up the notification app; using osascript", "err", a.installErr)
		}
	})
	return a.installErr
}

// note logs msg when the state changes.
func (a *Alerter) note(state, msg string, args ...any) {
	a.mu.Lock()
	changed := a.state != state
	a.state = state
	a.mu.Unlock()
	if !changed || a.Log == nil {
		return
	}
	if state == "ok" {
		a.Log.Info(msg, args...)
	} else {
		a.Log.Warn(msg, args...)
	}
}

// State is the last state noted: "", "ok", "denied", "undecided",
// "failed" or "install".
func (a *Alerter) State() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *Alerter) exec(ctx context.Context, exe string, args []string, stdin []byte) (int, []byte, error) {
	if a.Exec != nil {
		return a.Exec(ctx, exe, args, stdin)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.Exited() {
		return ee.ExitCode(), out, nil
	}
	if err != nil {
		return -1, out, err
	}
	return 0, out, nil
}

func (a *Alerter) tool() Runner {
	if a.Tool != nil {
		return a.Tool
	}
	return runTool
}

func runTool(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func errText(err error, out []byte) string {
	if o := strings.TrimSpace(string(out)); o != "" {
		return err.Error() + ": " + o
	}
	return err.Error()
}
