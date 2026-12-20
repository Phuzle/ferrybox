package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/sshm"
)

// logPoll is how often `forwards log -f` asks for new lines.
var logPoll = time.Second

// logFollowContext ends `forwards log -f` (Ctrl-C; tests end it sooner).
var logFollowContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// forwardsLog prints a forward's log: what ferrybox did with it and what
// ssh, aws and session-manager-plugin said (secrets hidden), oldest first.
// -f keeps printing new lines until the forward is switched off (then
// "tunnel closed", exit 0) or Ctrl-C. With the daemon stopped it reads the
// saved log from the workspace database.
func forwardsLog(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("forwards log", stderr)
	follow := fs.Bool("f", false, "keep printing new lines until the forward is switched off (needs "+prog+" serve running)")
	n := fs.Int("n", 100, "print the last `n` lines (at most "+strconv.Itoa(sshm.LogKeep)+")")
	asJSON := fs.Bool("json", false, "print JSON, one line per log line")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" forwards log <id> [-f] [-n lines] [-json]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "  A forward's log: ferrybox's lines (starting, connected, dropped) and what ssh,")
		fmt.Fprintln(stderr, "  or aws and session-manager-plugin, wrote, secrets hidden. The newest "+strconv.Itoa(sshm.LogKeep)+" lines")
		fmt.Fprintln(stderr, "  of the last 30 days are kept.")
		fmt.Fprintln(stderr)
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	// The id may come first: `log 3 -f`.
	if fs.NArg() > 1 {
		id := fs.Arg(0)
		if code, ok := parse(fs, fs.Args()[1:]); !ok {
			return code
		}
		if fs.NArg() > 0 {
			fs.Usage()
			return exitUsage
		}
		args = []string{id}
	} else {
		args = fs.Args()
	}
	if len(args) != 1 {
		fs.Usage()
		return exitUsage
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id < 1 {
		fmt.Fprintf(stderr, prog+" forwards log: %q is not a forward id (see "+prog+" forwards ls)\n", args[0])
		return exitUsage
	}
	if *n < 1 || *n > sshm.LogKeep {
		fmt.Fprintf(stderr, prog+" forwards log: -n takes 1 to %d\n", sshm.LogKeep)
		return exitUsage
	}
	return withForwards(stderr, "log", func(ctx context.Context, fc *forwardsClient) error {
		get := func(ctx context.Context, since int64, limit int) (sshm.LogResponse, error) {
			if fc.offline != nil {
				f, err := fc.offline.Get(ctx, id)
				if err != nil {
					return sshm.LogResponse{}, err
				}
				lr, err := fc.offline.Log(ctx, id, since, limit)
				lr.Enabled = &f.Enabled
				return lr, err
			}
			var lr sshm.LogResponse
			path := fmt.Sprintf("/v1/forwards/%d/log?limit=%d", id, limit)
			if since > 0 {
				path += "&since=" + strconv.FormatInt(since, 10)
			}
			err := fc.c.Do(ctx, http.MethodGet, path, nil, &lr)
			return lr, err
		}
		print := func(lines []sshm.LogLine) error {
			for _, l := range lines {
				if *asJSON {
					b, _ := json.Marshal(l)
					fmt.Fprintf(stdout, "%s\n", b)
					continue
				}
				fmt.Fprintf(stdout, "%s  %-8s  %s\n", logTime(l.At), l.Stream, l.Text)
			}
			return nil
		}
		lr, err := get(ctx, 0, *n)
		if err != nil {
			return err
		}
		if len(lr.Lines) == 0 && !*asJSON {
			fmt.Fprintf(stdout, "Forward %d has nothing in its log yet.\n", id)
		}
		print(lr.Lines)
		if !*follow {
			return nil
		}
		if fc.offline != nil {
			fmt.Fprintln(stderr, "ferrybox is not running: no new lines will come (start it with "+prog+" serve).")
			return nil
		}
		fctx, stop := logFollowContext()
		defer stop()
		// It follows until the forward is switched off (T-78): a forward
		// that is off to start with is waited on until it is switched on.
		// A daemon older than that does not say (Enabled nil): Ctrl-C.
		wasOn := isOn(lr)
		if lr.Enabled != nil && !wasOn && !*asJSON {
			fmt.Fprintf(stderr, "Forward %d is off: waiting for it to be switched on (Ctrl-C to stop).\n", id)
		}
		next := lr.Next
		closed := 0 // polls since it was seen switched off
		for {
			select {
			case <-fctx.Done():
				return nil
			case <-time.After(logPoll):
			}
			more, err := get(fctx, next, sshm.LogKeep)
			if fctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			print(more.Lines)
			next = more.Next
			if closed > 0 {
				// The runner writes its last line (Stopped: …) just after
				// the switch: a few more looks for it.
				if closed >= closeDrain || hasStopped(more.Lines) {
					if !*asJSON {
						fmt.Fprintln(stdout, "tunnel closed")
					}
					return nil
				}
				closed++
				continue
			}
			on := isOn(more)
			if wasOn && more.Enabled != nil && !on {
				if hasStopped(more.Lines) {
					if !*asJSON {
						fmt.Fprintln(stdout, "tunnel closed")
					}
					return nil
				}
				closed = 1
			}
			wasOn = wasOn || on
		}
	})
}

// closeDrain is how many more polls `forwards log -f` makes for the last
// line of a forward switched off before it ends.
const closeDrain = 5

// hasStopped reports whether lines have ferrybox's line for a stop.
func hasStopped(lines []sshm.LogLine) bool {
	for _, l := range lines {
		if l.Stream == sshm.LogFerrybox && strings.HasPrefix(l.Text, "Stopped") {
			return true
		}
	}
	return false
}

// isOn reports whether lr says its forward is switched on.
func isOn(lr sshm.LogResponse) bool { return lr.Enabled != nil && *lr.Enabled }

// logTime shows a log time in local time: "2026-12-20 15:04:05".
func logTime(at string) string {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return at
	}
	return t.Local().Format("2006-01-02 15:04:05")
}
