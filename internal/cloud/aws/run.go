package aws

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
)

// sessionLocks hold one lock per SSO token (Paths.Home + sso-session or
// start URL): the aws processes ferrybox runs for profiles of one token
// take turns. With an expired access token every aws renews it from the
// cached refresh token, and botocore has no lock between processes: two
// at once both send the same refresh token, the service rotates it, and
// the loser's renewal fails. Profiles of different tokens still run in
// parallel.
var sessionLocks sync.Map // string → chan struct{} (one slot)

// lockSession waits for key's lock (or for ctx to end).
func lockSession(ctx context.Context, key string) (func(), error) {
	v, _ := sessionLocks.LoadOrStore(key, make(chan struct{}, 1))
	ch := v.(chan struct{})
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// tokenOf is the SSO token aws uses for profile: its own sso_session (or
// legacy start URL), or that of the profile it takes its credentials from
// (source_profile, a few hops). "" when it uses none, or the config cannot
// be read (aws will say why).
func (a *CLI) tokenOf(profile string) string {
	c, err := Load(a.Paths)
	if err != nil {
		return ""
	}
	for range 5 {
		p, ok := c.Profile(profile)
		if !ok {
			return ""
		}
		if k := p.TokenKey(); k != "" {
			return k
		}
		if p.Config == nil {
			return ""
		}
		src, _ := p.Config.Get("source_profile")
		if src == "" || src == profile {
			return ""
		}
		profile = src
	}
	return ""
}

// NoAnswerError says aws did not finish within its time; it unwraps to
// context.DeadlineExceeded.
type NoAnswerError struct {
	After time.Duration
	// Said is the last line aws wrote to stderr (secrets hidden), or "".
	Said string
}

func (e *NoAnswerError) Error() string {
	d := e.After.String()
	if e.After >= time.Second && e.After%time.Second == 0 {
		d = fmt.Sprintf("%d s", e.After/time.Second)
	}
	msg := "aws did not answer within " + d
	if e.Said != "" {
		msg += " (it last said: " + e.Said + ")"
	}
	return msg
}

func (e *NoAnswerError) Unwrap() error { return context.DeadlineExceeded }

// call is one aws run ferrybox makes without a terminal.
type call struct {
	// profile: while aws runs, the lock of the SSO token it may renew is
	// held ("" takes none). The wait for it does not count against
	// timeout.
	profile string
	timeout time.Duration
	args    []string
	// hide are strings (tokens) never logged or returned.
	hide []string
	// env is added to aws's environment.
	env []string
}

// runAWS runs c. aws runs in its own process group: when the time is up (or
// ctx ends) the whole group is killed, so no child of it lingers, and
// Wait gives up on its pipes after WaitDelay. A failure is logged at WARN
// (INFO when it says the sign-in is gone) with the end of aws's stderr,
// secrets hidden. The error on a timeout is a *NoAnswerError; when ctx
// itself ends it is ctx.Err(). stderr comes back with secrets hidden.
func (a *CLI) runAWS(ctx context.Context, c call) (stdout []byte, stderr string, err error) {
	if c.profile != "" {
		if key := a.tokenOf(c.profile); key != "" {
			unlock, err := lockSession(ctx, a.Paths.Home+"\x00"+key)
			if err != nil {
				return nil, "", err
			}
			defer unlock()
		}
	}
	tctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	cmd, err := a.command(tctx, c.args...)
	if err != nil {
		return nil, "", err
	}
	cmd.Env = append(cmd.Env, c.env...)
	ownGroup(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	runErr := cmd.Run()
	stderr = scrub(errb.String(), c.hide)
	clear(errb.Bytes())
	if runErr == nil {
		return out.Bytes(), stderr, nil
	}
	clear(out.Bytes())
	switch {
	case ctx.Err() != nil:
		return nil, stderr, ctx.Err() // the caller gave up: not aws's fault
	case tctx.Err() != nil:
		err = &NoAnswerError{After: c.timeout, Said: lastLine(stderr)}
	default:
		err = runErr
	}
	level := slog.LevelWarn
	if signedOutRE.MatchString(stderr) {
		level = slog.LevelInfo
	}
	a.logger().Log(ctx, level, "aws failed", "cmd", callName(c.args), "profile", c.profile,
		"err", err.Error(), "took", time.Since(start).Round(time.Millisecond).String(), "stderr", tail(stderr))
	return nil, stderr, err
}

func (a *CLI) logger() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.New(slog.DiscardHandler)
}

// callName is "aws <service> <operation>".
func callName(args []string) string {
	n := "aws"
	for i := 0; i < len(args) && i < 2; i++ {
		n += " " + args[i]
	}
	return n
}

// secretRE matches what may follow a secret's name in aws's output (a
// debug line, a presigned URL, a JSON field): its value is hidden.
// TokenValue is the Session Manager session's token (start-session's
// answer, handed to session-manager-plugin).
var secretRE = regexp.MustCompile(`(?i)((?:access_?token|refresh_?token|client_?secret|session_?token|token_?value|secret_?access_?key|aws_secret_access_key|X-Amz-Security-Token|X-Amz-Signature|X-Amz-Credential|Authorization)["']?\s*[:=]\s*["']?)[^\s"'&,;}]+`)

// keyIDRE matches AWS access key ids.
var keyIDRE = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)

// Scrub hides anything in s that looks like a secret (a token, a secret
// key, a signed URL's credential): what ferrybox keeps of aws's and
// session-manager-plugin's output, such as a tunnel's log (T-66), goes
// through it.
func Scrub(s string) string { return scrub(s, nil) }

// scrub hides the strings in hide and anything that looks like a secret.
func scrub(s string, hide []string) string {
	for _, h := range hide {
		if h != "" {
			s = strings.ReplaceAll(s, h, Hidden)
		}
	}
	s = secretRE.ReplaceAllString(s, "${1}"+Hidden)
	return keyIDRE.ReplaceAllString(s, Hidden)
}

// tail is the last lines of s, at most 2 KB: what a log line keeps of
// aws's stderr.
func tail(s string) string {
	s = strings.TrimSpace(s)
	lines := strings.Split(s, "\n")
	if len(lines) > 10 {
		lines = lines[len(lines)-10:]
	}
	s = strings.Join(lines, "\n")
	if len(s) > 2048 {
		s = "…" + s[len(s)-2048:]
	}
	return s
}

// errNoAnswer reports whether err is aws not answering in time.
func errNoAnswer(err error) bool {
	var na *NoAnswerError
	return errors.As(err, &na)
}
