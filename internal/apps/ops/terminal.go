package ops

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/history"
)

// Terminals opens a terminal in the dashboard: webterm's, with its unlock,
// its "only on this computer" rule and its limits. webterm.Service does not
// have this method yet (said on the board): until it does, the terminal
// route answers 501.
type Terminals interface {
	// OpenRemote opens a terminal for r's page, as POST /v1/terminals does,
	// that logs in to host and runs remote there, and writes the answer:
	// 201 with the terminal, or webterm's own error. remote is one line
	// for the host's shell with every word quoted (Quote).
	OpenRemote(w http.ResponseWriter, r *http.Request, host, remote string, cols, rows int)
}

const (
	maxWords    = 64
	maxWordSize = 4 << 10
)

// AsRoot runs what follows as root, as the other commands on the host run:
// itself when the login is root, else through sudo without a password. A
// login in the docker group alone is not enough for the rest of ferrybox.
var AsRoot = []string{"sh", "-c", `if [ "$(id -u)" = 0 ]; then exec "$@"; fi; exec sudo -n -- "$@"`, "sh"}

// DefaultCommand is what a terminal in a container runs when no command is
// given: a shell.
var DefaultCommand = []string{"sh"}

// Quote makes one line for a POSIX shell of words: each in single quotes, so
// nothing in them is read by the shell.
func Quote(words []string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

// checkCommand says what is wrong with a command, if anything.
func checkCommand(words []string) error {
	if len(words) > maxWords {
		return refuse(http.StatusBadRequest, "bad_request", "A command has at most %d words.", maxWords)
	}
	for _, w := range words {
		if len(w) > maxWordSize || strings.ContainsRune(w, 0) {
			return refuse(http.StatusBadRequest, "bad_request", "A word of the command is too long or holds a zero byte.")
		}
	}
	return nil
}

// serveTerminal opens a terminal in a running container of a service,
// {service, command, cols, rows}: the command, or a shell. Unlocked pages
// only. What is typed and shown is webterm's: never logged or stored; the
// activity line says only that a command ran, not which.
func (s *Service) serveTerminal(w http.ResponseWriter, r *http.Request) error {
	if s.Terminals == nil {
		return refuse(http.StatusNotImplemented, "not_offered", "Terminals are not offered here.")
	}
	if !s.unlocked(r) {
		return errLocked
	}
	var req struct {
		Service string   `json:"service"`
		Command []string `json:"command"`
		Cols    int      `json:"cols"`
		Rows    int      `json:"rows"`
	}
	if err := decode(w, r, &req); err != nil {
		return err
	}
	if err := checkCommand(req.Command); err != nil {
		return err
	}
	ctx := r.Context()
	e, host, err := s.environment(r)
	if err != nil {
		return err
	}
	h, err := s.link(ctx, host)
	if err != nil {
		return err
	}
	cs, err := s.ofService(ctx, h, e, req.Service)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(cs, func(c Owned) bool {
		return c.State == "running" && (c.Kind == apps.KindData || e.Current == 0 || c.Version == e.Current)
	})
	if i < 0 {
		i = slices.IndexFunc(cs, func(c Owned) bool { return c.State == "running" })
	}
	if i < 0 {
		return refuse(http.StatusConflict, "not_running", "%s is not running: start it first.", req.Service)
	}
	cmd := req.Command
	if len(cmd) == 0 {
		cmd = DefaultCommand
	}
	argv := append(append(slices.Clone(AsRoot), "docker", "exec", "--interactive", "--tty", cs[i].ID), cmd...)
	text := "Opened a shell in " + req.Service
	if len(req.Command) > 0 {
		text = "Ran a command in " + req.Service
	}
	s.logger().Info("apps: terminal in a container", "app", e.App, "environment", e.Name, "service", req.Service)
	s.record(history.Event{Kind: history.Change, Object: e.App + "/" + e.Name, Result: history.Info,
		Text: text, Detail: "on " + host, Link: appLink(e.App, e.Name)})
	s.Terminals.OpenRemote(w, r, host, Quote(argv), req.Cols, req.Rows)
	return nil
}
