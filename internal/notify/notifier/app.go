package notifier

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
)

// Request is one notification, as the daemon sends it on stdin to
// "__notifier post".
type Request struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	// URL is opened when the notification is clicked: http or https only.
	URL string `json:"url,omitempty"`
	// ID replaces an earlier notification with the same ID (the event's
	// dedupe key); "" makes a new one.
	ID string `json:"id,omitempty"`
}

// Exit codes of a notifier run.
const (
	ExitPosted    = 0 // posted (post), or allowed (authorize)
	ExitError     = 1
	ExitUsage     = 2
	ExitDenied    = 3 // notifications for the app are off in System Settings
	ExitUndecided = 4 // the user has not answered the permission prompt yet
)

// maxRequest caps what post reads from stdin.
const maxRequest = 64 << 10

// Main runs the notifier: args are the process's arguments without the
// program name.
//
//	__notifier post        post the Request on stdin (never asks for permission)
//	__notifier authorize   ask for permission, waiting for the answer
//	(anything else)        started by macOS for a click: open its URL; or by
//	                       hand: open the dashboard (Info.plist's FerryboxDashboardURL)
func Main(args []string, stdin io.Reader, stderr io.Writer) int {
	if len(args) >= 2 && args[0] == Arg {
		switch args[1] {
		case "post":
			req, err := ReadRequest(stdin)
			if err != nil {
				fmt.Fprintln(stderr, "notifier:", err)
				return ExitUsage
			}
			return post(req, stderr)
		case "authorize":
			return authorize(stderr)
		}
	}
	return launched(stderr)
}

// ReadRequest reads and checks a Request.
func ReadRequest(r io.Reader) (Request, error) {
	var req Request
	data, err := io.ReadAll(io.LimitReader(r, maxRequest+1))
	if err != nil {
		return req, err
	}
	if len(data) > maxRequest {
		return req, fmt.Errorf("request over %d bytes", maxRequest)
	}
	if err := json.Unmarshal(data, &req); err != nil {
		return req, fmt.Errorf("bad request: %w", err)
	}
	if req.Title == "" {
		return req, fmt.Errorf("bad request: no title")
	}
	if req.URL != "" && !webURL(req.URL) {
		return req, fmt.Errorf("bad request: url %q is not http or https", req.URL)
	}
	return req, nil
}

// webURL reports whether s is an absolute http or https URL.
func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
