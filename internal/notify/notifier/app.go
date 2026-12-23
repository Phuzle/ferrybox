package notifier

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
)

// Request is one notification, as the daemon sends it on stdin to
// "__notifier post".
type Request struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	// URL is opened when the notification is clicked: only the dashboard,
	// http on 127.0.0.1, localhost or [::1] with a port, or https on a
	// .localhost name (DashboardURL).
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
	if req.URL != "" && !DashboardURL(req.URL) {
		return req, fmt.Errorf("bad request: url %q is not the dashboard (http on 127.0.0.1, localhost or [::1] with a port, or https on a .localhost name)", req.URL)
	}
	return req, nil
}

// proxyHost is a lowercase name under .localhost, and an optional port.
var proxyHost = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+localhost(:[0-9]+)?$`)

// DashboardURL reports whether s may be opened by a click: the local
// dashboard, either http with host exactly 127.0.0.1, localhost or [::1] and
// a port, or https with a lowercase name under .localhost (a local proxy,
// config.json's dashboard_url; .localhost names are always this machine,
// RFC 6761); and no user info. The click handler (app_darwin.go, fbOpen) checks the
// same again before opening anything.
func DashboardURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Opaque != "" {
		return false
	}
	switch u.Scheme {
	case "http":
		switch u.Hostname() {
		case "127.0.0.1", "localhost", "::1":
		default:
			return false
		}
	case "https":
		if !proxyHost.MatchString(u.Host) {
			return false
		}
		if u.Port() == "" {
			return true
		}
	default:
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port <= 65535
}
