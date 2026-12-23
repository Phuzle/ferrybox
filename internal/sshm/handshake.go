package sshm

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// HandshakeResult is what a real ssh login attempt showed.
type HandshakeResult struct {
	// Result is ok (logged in), auth_failed (the server refused every key),
	// host_key (the host key is unknown or changed: never accepted here),
	// unreachable (no connection) or error.
	Result     string `json:"result"`
	Message    string `json:"message,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// handshakeTimeout bounds the whole ssh run (ConnectTimeout is 5 s; key
// exchange and auth get the rest).
const handshakeTimeout = 20 * time.Second

// Handshake runs `ssh -o BatchMode=yes -o ConnectTimeout=5 <host> true` with
// the system ssh (sshBin, default "ssh"), so the user's whole config, agent
// and known_hosts apply. BatchMode means ssh never prompts: a password or an
// unknown host key is a failure, not a question.
func Handshake(ctx context.Context, sshBin, host string) HandshakeResult {
	if err := validName(host); err != nil {
		return HandshakeResult{Result: "error", Message: err.Error()}
	}
	if sshBin == "" {
		sshBin = "ssh"
	}
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, sshBin, "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "--", host, "true")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	start := time.Now()
	err := cmd.Run()
	res := HandshakeResult{DurationMS: time.Since(start).Milliseconds(), Message: lastLine(stderr.String())}
	var exit *exec.ExitError
	switch {
	case err == nil:
		res.Result = "ok"
	case ctx.Err() != nil:
		res.Result, res.Message = "unreachable", "timed out"
	case errors.As(err, &exit) && exit.ExitCode() != 255:
		// ssh exits 255 for its own errors; anything else came from the
		// remote command, so the login worked.
		res.Result = "ok"
	case errors.As(err, &exit):
		res.Result = classify(stderr.String())
	default:
		res.Result, res.Message = "error", err.Error()
	}
	return res
}

// Classify says what ssh's messages mean: auth_failed, host_key, unreachable
// or error (HandshakeResult.Result).
func Classify(stderr string) string { return classify(stderr) }

func classify(stderr string) string {
	s := strings.ToLower(stderr)
	has := func(subs ...string) bool {
		for _, sub := range subs {
			if strings.Contains(s, sub) {
				return true
			}
		}
		return false
	}
	switch {
	case has("host key verification failed", "remote host identification has changed", "no matching host key"):
		return "host_key"
	case has("permission denied", "too many authentication failures", "no supported authentication methods"):
		return "auth_failed"
	case has("connection refused", "timed out", "could not resolve", "name or service not known", "nodename nor servname",
		"no route to host", "network is unreachable", "connection reset"):
		return "unreachable"
	}
	return "error"
}

// lastLine is the last non-empty line of s, at most 300 bytes.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(s, "\r", "")), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if len(l) > 300 {
		l = l[:300]
	}
	return l
}
