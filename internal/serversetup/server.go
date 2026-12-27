package serversetup

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// server is a login on a server that takes a run's commands. An error for
// which isLost holds means that what the server did is not known; after one,
// the login is of no use.
type server interface {
	// root: the commands run as root.
	root() bool
	probe(ctx context.Context, c catalog, now time.Time) (Look, error)
	start(ctx context.Context, u unitOf, p Plugin, inputs map[string]string, login string) (started, error)
	follow(ctx context.Context, u unitOf, off int64) (part, error)
	facts(ctx context.Context, u unitOf) (map[string]string, error)
	guard(ctx context.Context, u unitOf, cmd string) (guardSaid, error)
	readState(ctx context.Context) (serverState, error)
	writeState(ctx context.Context, st serverState) error
	Close()
}

// started is the answer to a start: started, busy, full, noroot, nosystemd,
// nowrite or nostart. FreeMB goes with full.
type started struct {
	word   string
	freeMB int
}

// part is how a step goes, and the next piece of its log.
type part struct {
	there   bool // the server has the step's files
	begun   bool // its scripts were started
	active  bool // its unit runs, as far as systemd says anything
	size    int64
	state   string // new, running, busy, "end done", "end check N", "end install N"
	content []byte
}

func (p part) ended() bool { return p.state == "busy" || strings.HasPrefix(p.state, "end ") }

// guardSaid is an answer of lib/guard.sh.
type guardSaid struct {
	state string
	left  int
	why   string
}

type sshServer struct {
	*session
	done func() // after Close
	// guardSeconds is a test's shorter wait of the guard; 0: its own.
	guardSeconds int
}

func (s *sshServer) Close() {
	s.session.Close()
	if s.done != nil {
		s.done()
		s.done = nil
	}
}

func (s *sshServer) probe(ctx context.Context, c catalog, now time.Time) (Look, error) {
	return c.probe(ctx, s.session, "", now)
}

// firstAnswer is the first line of ferrybox's in out, without its mark, and
// what comes after it.
func firstAnswer(out string) (line, rest string, err error) {
	line, rest, _ = strings.Cut(out, "\n")
	line, ok := strings.CutPrefix(line, "ferrybox:")
	if !ok {
		return "", "", errGarbage
	}
	return line, rest, nil
}

func (s *sshServer) start(ctx context.Context, u unitOf, p Plugin, inputs map[string]string, login string) (started, error) {
	limit := stepLimit
	if p.Guarded {
		limit = guardLimit
	}
	env := stepEnv(p, inputs, s.conn, login, u.guard())
	if p.Guarded && s.guardSeconds > 0 {
		env["FB_GUARD_SECONDS"] = strconv.Itoa(s.guardSeconds)
	}
	script, err := u.launch(p, env, limit)
	if err != nil {
		return started{}, err
	}
	out, _, err := s.do(ctx, script, 2*time.Minute)
	if err != nil {
		return started{}, err
	}
	line, _, err := firstAnswer(out)
	if err != nil {
		return started{}, err
	}
	word, n, _ := strings.Cut(line, " ")
	switch word {
	case "started", "busy", "noroot", "nosystemd", "nowrite", "nostart":
		return started{word: word}, nil
	case "full":
		mb, _ := strconv.Atoi(n)
		return started{word: word, freeMB: max(0, mb)}, nil
	}
	return started{}, errGarbage
}

var stepPattern = regexp.MustCompile(`^step unit=([a-z]*) started=(yes|no) size=([0-9]{1,15}) state=(new|running|busy|end done|end (?:check|install) [0-9]{1,3}|) *$`)

func (s *sshServer) follow(ctx context.Context, u unitOf, off int64) (part, error) {
	script, err := u.fill(followScript, "@OFF@", strconv.FormatInt(off, 10), "@WAIT@", strconv.Itoa(followFor), "@PART@", strconv.Itoa(partSize))
	if err != nil {
		return part{}, err
	}
	out, _, err := s.do(ctx, script, time.Minute)
	if err != nil {
		return part{}, err
	}
	return parsePart(out, off)
}

func parsePart(out string, off int64) (part, error) {
	line, rest, err := firstAnswer(out)
	if err != nil {
		return part{}, err
	}
	if line == "none" {
		return part{}, nil
	}
	m := stepPattern.FindStringSubmatch(line)
	if m == nil {
		return part{}, errGarbage
	}
	p := part{there: true, begun: m[2] == "yes", state: m[4]}
	switch m[1] {
	case "inactive", "failed", "unknown":
	default: // no answer is no end
		p.active = true
	}
	p.size, _ = strconv.ParseInt(m[3], 10, 64)
	p.content = []byte(rest)
	if len(p.content) > partSize || p.size < off {
		return part{}, errGarbage
	}
	return p, nil
}

func (s *sshServer) facts(ctx context.Context, u unitOf) (map[string]string, error) {
	script, err := u.fill(factsScript)
	if err != nil {
		return nil, err
	}
	out, _, err := s.do(ctx, script, time.Minute)
	if err != nil {
		return nil, err
	}
	return parseFacts(u.step, out), nil
}

// loginHosts are where a plugin's login_url may lead. The server prints that
// address and the user clicks on it, so a server must not be able to send
// them anywhere else.
var loginHosts = map[string]string{"tailscale": "login.tailscale.com"}

// parseFacts takes the facts that ferrybox knows, and only with values that
// make sense.
func parseFacts(step, out string) map[string]string {
	facts := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		kv, ok := strings.CutPrefix(strings.TrimRight(l, "\r"), "FERRYBOX_FACT ")
		if !ok {
			continue
		}
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "login_url":
			want := loginHosts[step]
			u, err := url.Parse(v)
			if err != nil || want == "" || u.Scheme != "https" || u.Host != want || u.User != nil || len(v) > 300 || !urlPattern.MatchString(v) {
				continue
			}
		case "reboot_needed":
			if v != "yes" {
				continue
			}
		case factAdminPage, factAdminPorts:
			if !adminFact(step, k, v) {
				continue
			}
		default:
			continue
		}
		facts[k] = v
	}
	return facts
}

var urlPattern = regexp.MustCompile(`^https://[a-z0-9.-]+/[A-Za-z0-9/_?=&.~-]*$`)

func (s *sshServer) guard(ctx context.Context, u unitOf, cmd string) (guardSaid, error) {
	switch cmd {
	case "state", "keep", "put-back":
	default:
		return guardSaid{}, fmt.Errorf("bad guard command %q", cmd)
	}
	script, err := u.fill(guardScript, "@CMD@", cmd, "@ID@", u.guard())
	if err != nil {
		return guardSaid{}, err
	}
	// put-back answers when everything is back, which may restart sshd.
	out, _, err := s.do(ctx, script, 90*time.Second)
	if err != nil {
		return guardSaid{}, err
	}
	return parseGuard(u, out)
}

func parseGuard(u unitOf, out string) (guardSaid, error) {
	var said guardSaid
	for _, l := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(l, "ferrybox:")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		g := guardSaid{state: f[0]}
		id := ""
		for _, kv := range f[1:] {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "id":
				id = v
			case "left":
				g.left, _ = strconv.Atoi(v)
			case "why":
				g.why = v
			}
		}
		if id != u.guard() {
			continue // another guard's
		}
		said = g
	}
	switch said.state {
	case "none", "changing", "waiting", "kept", "putting_back", "put_back", "stuck":
		return said, nil
	}
	return guardSaid{}, errGarbage
}

func (s *sshServer) readState(ctx context.Context) (serverState, error) {
	out, _, err := s.do(ctx, readStateScript, time.Minute)
	if err != nil {
		return serverState{}, err
	}
	line, rest, err := firstAnswer(out)
	if err != nil {
		return serverState{}, err
	}
	if line == "none" {
		rest = ""
	}
	return parseState([]byte(rest))
}

func (s *sshServer) writeState(ctx context.Context, st serverState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	text := string(b) + "\n"
	script := strings.NewReplacer("@SIZE@", strconv.Itoa(len(text)), "@TEXT@", quote(text)).Replace(writeStateScript)
	_, code, err := s.do(ctx, script, time.Minute)
	if err == nil && code != 0 {
		err = fmt.Errorf("the server could not write %s", stateFile)
	}
	return err
}
