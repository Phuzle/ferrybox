package pull

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Error is why a pull failed.
type Error struct {
	Code    string // one of the Code constants
	Message string
}

func (e *Error) Error() string { return e.Message }

func failure(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// clientConfig is PullConfig in clients/js/src/pull.ts.
type clientConfig struct {
	Tenant      string   `json:"tenant"`
	Job         string   `json:"job"`
	Sources     []Source `json:"sources"`
	ReceiptKeys []string `json:"receiptKeys"`
	IdleSeconds float64  `json:"idleSeconds"`
	Check       bool     `json:"check,omitempty"`
}

// session is one run of the client: ssh (or a local sh) with the push API
// on its stdin and stdout.
type session struct {
	p       *Puller
	app     App
	cfg     clientConfig
	handler http.Handler
	// ask: the user may be asked for a password or about a new host key.
	// Without it ssh never asks, and takes no key it does not know.
	ask bool
	// what names the session for the user.
	what string
	log  func(string)
	// asking hears of the ssh's questions; it may be nil.
	asking func(*sshm.AskpassRun)
	// onStream hears that the daemon reads the data itself (stream.go); it
	// may be nil.
	onStream func()
	// mux is the socket over which more commands share the run's login.
	mux string
}

const (
	readyLine  = "FBX:ready"
	markerLine = "FBXPULL1" // PULL_MARKER in pull.ts
	lineMax    = 2000
	stopGrace  = 3 * time.Second
)

// sshArgs are ssh's arguments to run command on host for a pull: nothing
// forwarded, no shared connection, and a dead one noticed within a minute.
func (p *Puller) sshArgs(host, command string, ask bool) []string {
	args := slices.Clone(p.SSHArgs)
	opt := func(kv ...string) {
		for _, o := range kv {
			args = append(args, "-o", o)
		}
	}
	args = append(args, "-T")
	opt("ClearAllForwardings=yes", "RemoteCommand=none", "RequestTTY=no", "ForwardAgent=no", "ForwardX11=no", "Tunnel=no",
		"PermitLocalCommand=no", "ControlMaster=no", "ControlPath=none", "ControlPersist=no", "ServerAliveInterval=15", "ServerAliveCountMax=3",
		"ConnectTimeout=20", "LogLevel=VERBOSE")
	if !ask {
		opt("BatchMode=yes", "StrictHostKeyChecking=yes", "UpdateHostKeys=no", "VerifyHostKeyDNS=no")
	}
	return append(args, "--", host, command)
}

func (p *Puller) command(host, script string, ask bool) (*exec.Cmd, error) {
	if host == "" {
		return exec.Command("/bin/sh", "-c", script), nil
	}
	if err := sshm.ValidHost(host); err != nil {
		return nil, err
	}
	remote, err := remotesh.Command(script)
	if err != nil {
		return nil, err
	}
	return exec.Command(p.SSH, p.sshArgs(host, remote, ask)...), nil
}

// environ is the daemon's environment without an askpass program of its own,
// which would answer for the user.
func environ() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "SSH_ASKPASS") })
}

// gate counts requests, so that none is still at work when a run's end is
// judged: a commit may finish after the connection has gone.
type gate struct {
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
	h      http.Handler
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	g.wg.Add(1)
	g.mu.Unlock()
	defer g.wg.Done()
	g.h.ServeHTTP(w, r)
}

func (g *gate) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.wg.Wait()
}

// run starts the client and serves it until it has ended. nil means that it
// got to work and exited by itself with status 0; the caller knows from the
// handler what it did.
func (s *session) run(ctx context.Context) error {
	p := s.p
	script, err := clientScript(s.app)
	if err != nil {
		return failure(CodeConfig, "%v", err)
	}
	cmd, err := p.command(s.app.Host, script, s.ask)
	if err != nil {
		return failure(CodeConfig, "%v", err)
	}
	if s.app.Host != "" && s.app.Node == "" {
		if dir := muxDir(); dir != "" {
			defer os.RemoveAll(dir)
			s.mux = dir + "/s"
			// ssh takes the first of two values.
			cmd.Args = slices.Insert(cmd.Args, 1+len(p.SSHArgs), "-o", "ControlMaster=yes", "-o", "ControlPath="+s.mux)
		}
	}
	ownGroup(cmd)
	cmd.Env = environ()
	var ask *sshm.AskpassRun
	if s.app.Host != "" {
		if s.ask {
			ask = p.Askpass.Prepare(s.app.Host, s.what)
			cmd.Env = append(cmd.Env, ask.Env()...)
			if s.asking != nil {
				s.asking(ask)
			}
		} else {
			cmd.Env = append(cmd.Env, "SSH_ASKPASS_REQUIRE=never")
		}
	}

	var files []*os.File
	closeAll := func() {
		for _, f := range files {
			f.Close()
		}
	}
	pipe := func() (r, w *os.File) {
		if err == nil {
			if r, w, err = os.Pipe(); err == nil {
				files = append(files, r, w)
			}
		}
		return r, w
	}
	inR, inW := pipe()
	outR, outW := pipe()
	errR, errW := pipe()
	if err != nil {
		closeAll()
		return failure(CodeInternal, "%v", err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	if err := cmd.Start(); err != nil {
		closeAll()
		return failure(CodeConfig, "cannot start %s: %v", cmd.Path, err)
	}
	inR.Close()
	outW.Close()
	errW.Close()
	defer errR.Close()
	pid := cmd.Process.Pid
	ask.Started(pid)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	br := bufio.NewReaderSize(outR, 64<<10)
	conn := &pipeConn{r: br, out: outR, in: inW, done: make(chan struct{})}
	defer conn.Close()

	// stderr: ssh's own words until the client is ready, then the client's.
	said := &stderrLines{log: s.log}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		said.read(errR)
	}()

	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		ask.Done(said.refused())
		close(exited)
	}()
	go func() {
		select {
		case <-ctx.Done():
			conn.Close() // the client stops when its stdin ends
			stopGroup(pid, stopGrace, exited)
		case <-exited:
			// Whatever is left of its group would keep the pipes open.
			stopGroup(pid, 0, exited)
			select {
			case <-conn.done:
			case <-time.After(time.Second): // what it wrote last is still being read
				conn.Close()
			}
		}
	}()
	started := make(chan struct{})
	go func() {
		const tick = 200 * time.Millisecond
		t := time.NewTicker(tick)
		defer t.Stop()
		for left := p.ReadyTimeout; left > 0; {
			select {
			case <-started:
				return
			case <-exited:
				return
			case <-t.C:
				if !ask.Waiting() {
					left -= tick
				}
			}
		}
		cancel(failure(CodeUnreachable, "the server did not start the backup client within %s", p.ReadyTimeout))
	}()

	startErr := s.start(br, conn, said)
	close(started)
	var lacking *noRuntime
	streamed := errors.As(startErr, &lacking) && s.app.Node == ""
	var streamErr error
	if streamed {
		streamErr = s.stream(ctx, lacking.what)
	}
	if startErr == nil {
		g := &gate{h: s.handler}
		servePipe(conn, g, p.Ping)
		g.close()
	}
	conn.Close()
	select {
	case <-exited:
	case <-time.After(stopGrace):
		cancel(errors.New("done"))
		<-exited
	}
	select {
	case <-stderrDone:
	case <-time.After(time.Second):
		errR.Close()
		<-stderrDone
	}
	// The caller's or a timeout's reason comes before what it led to.
	if cause := context.Cause(ctx); cause != nil && cause.Error() != "done" {
		return cause
	}
	if streamed {
		return streamErr
	}
	if lacking != nil {
		return failure(CodeNoRuntime, "%s", lacking.what)
	}
	var known *Error
	if errors.As(startErr, &known) {
		return known
	}
	return s.verdict(startErr == nil, cmd.ProcessState.ExitCode(), said)
}

// start waits for the remote side, sends it the client, and returns once the
// client has said that HTTP/2 follows.
func (s *session) start(br *bufio.Reader, w io.Writer, said *stderrLines) error {
	budget := bannerMax
	for {
		line, err := readLine(br, &budget)
		if err != nil {
			if errors.Is(err, errBanner) {
				return failure(CodeConfig, "%v", err)
			}
			return err
		}
		// A login message may end without a newline, so the tail counts.
		if i := strings.LastIndex(line, "FBX"); i >= 0 {
			line = line[i:]
		}
		switch {
		case line == readyLine:
			said.ready()
			sum := sha256.Sum256(s.p.Client)
			head, err := json.Marshal(map[string]any{"size": len(s.p.Client), "sha256": hex.EncodeToString(sum[:]), "config": s.cfg})
			if err != nil {
				return failure(CodeInternal, "%v", err)
			}
			if _, err := w.Write(append(append(head, '\n'), s.p.Client...)); err != nil {
				return err
			}
		case line == markerLine:
			return nil
		case line == "FBX:nodocker":
			return failure(CodeNoContainer, "docker was not found on %s", s.where())
		case line == "FBX:none" && s.app.Node != "":
			return &noRuntime{s.app.Node + " did not work as Node or bun there"}
		case line == "FBX:none":
			return &noRuntime{"there is no Node or bun where " + s.app.Tenant + " runs"}
		case line == "FBX:noshell":
			return &noRuntime{"container " + s.app.Target + " has no shell, so ferrybox cannot look for Node in it (-node sets its path, often /nodejs/bin/node)"}
		case strings.HasPrefix(line, "FBX:old "):
			return &noRuntime{"Node " + clean(strings.TrimPrefix(line, "FBX:old "), 40) + " where " + s.app.Tenant + " runs is too old for ferrybox's client"}
		}
	}
}

// noRuntime: the server cannot run the client.
type noRuntime struct{ what string }

func (e *noRuntime) Error() string { return e.what }

func (s *session) where() string {
	if s.app.Host == "" {
		return "this machine"
	}
	return s.app.Host
}

// verdict says why the client did not get to its end.
func (s *session) verdict(served bool, exit int, said *stderrLines) error {
	if served {
		switch {
		case exit == 0 || exit == 1: // 1: it has reported why
			return nil
		case exit == 255 || exit == 75 || exit < 0:
			return failure(CodeUnreachable, "the connection to %s was lost during the backup", s.where())
		}
		return failure(CodeClient, "the backup client ended with status %d: %s", exit, said.tail())
	}
	text := said.all()
	if s.app.Host != "" && exit == 255 {
		switch sshm.LoginError(text) {
		case "host_key":
			return failure(CodeHostKey, "%s's host key is new or has changed, so ferrybox did not log in. Check it with: %s", s.app.Host, cli.Command("knownhosts", "check", s.app.Host))
		case "auth_failed":
			return failure(CodeAuth, "%s refused the login: %s", s.app.Host, said.tail())
		}
		return failure(CodeUnreachable, "cannot connect to %s: %s", s.app.Host, said.tail())
	}
	if e := s.containerGone(text); e != nil {
		return e
	}
	if s.app.Runtime == RuntimeDocker && (exit == 126 || exit == 127) { // docker exec could not run it
		return failure(CodeNoRuntime, "container %s has no %s", s.app.Target, s.app.Node)
	}
	return failure(CodeClient, "the backup client did not start (status %d): %s", exit, said.tail())
}

// containerGone reads docker's words for a container that is not there.
func (s *session) containerGone(text string) *Error {
	low := strings.ToLower(text)
	if !strings.Contains(low, "no such container") && !strings.Contains(low, "is not running") {
		return nil
	}
	name := s.app.Target
	if s.app.Runtime != RuntimeDocker {
		name = "of the database"
	}
	return failure(CodeNoContainer, "container %s is not running on %s", name, s.where())
}

// stderrLines reads a session's stderr. The server writes it: it is cut,
// cleaned and shown, and believed only for how the login went.
type stderrLines struct {
	log func(string)

	mu      sync.Mutex
	isReady bool
	login   sshm.LoginLines
	last    []string // the newest lines
}

func (l *stderrLines) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 4096)
	for {
		b, more, err := br.ReadLine()
		if err != nil {
			return
		}
		line := string(b)
		for more && err == nil { // the rest of a long line is dropped
			_, more, err = br.ReadLine()
		}
		l.line(line)
	}
}

// sshNoise starts the lines LogLevel=VERBOSE adds that say nothing here.
var sshNoise = []string{"Transferred: ", "Bytes per second: "}

func (l *stderrLines) line(raw string) {
	text := clean(raw, lineMax)
	if text == "" || slices.ContainsFunc(sshNoise, func(p string) bool { return strings.HasPrefix(text, p) }) {
		return
	}
	l.mu.Lock()
	if !l.isReady {
		l.login.Line(raw)
	}
	l.last = append(l.last, text)
	if len(l.last) > 40 {
		l.last = l.last[1:]
	}
	l.mu.Unlock()
	if l.log != nil {
		l.log(text)
	}
}

// ready: the login is over, and what follows is the client's.
func (l *stderrLines) ready() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.isReady = true
}

func (l *stderrLines) refused() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.login.Refused()
}

func (l *stderrLines) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.last, "\n")
}

// tail is the newest line.
func (l *stderrLines) tail() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.last) == 0 {
		return "it said nothing"
	}
	return clean(l.last[len(l.last)-1], 300)
}

// What scrub in clients/js/src/command.ts hides of what a dump tool printed:
// logins in URLs, and password=….
var (
	urlLoginRE = regexp.MustCompile(`://\S*@`)
	secretRE   = regexp.MustCompile(`(?i)\b(pass(?:word|wd|phrase)?|pwd|secret|token)(["']?\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;)]+)`)
)

// clean makes text a server wrote safe to keep and show: one line without
// control or direction characters, no secrets, at most max bytes.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	s = aws.Scrub(strings.TrimSpace(s))
	s = urlLoginRE.ReplaceAllString(s, "://***@")
	s = secretRE.ReplaceAllStringFunc(s, func(m string) string {
		v := secretRE.FindStringSubmatch(m)
		if v[3] == "YES" || v[3] == "NO" { // MySQL's "using password: YES"
			return m
		}
		return v[1] + v[2] + "***"
	})
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "") + "…"
	}
	return s
}
