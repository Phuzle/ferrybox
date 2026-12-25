package keys

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// What a server can answer that a rotation cannot go on from by itself.
var (
	// ErrLinked: authorized_keys is a symlink, which ferrybox does not replace.
	ErrLinked = errors.New("keys: ~/.ssh/authorized_keys is a symlink there; ferrybox does not replace it")
	// ErrForced: the old key's line has command=.
	ErrForced = errors.New("keys: the old key's line has command= there, which only you can judge for the new key")
	// ErrMixed: the old key has several lines with different options.
	ErrMixed = errors.New("keys: the old key has several lines with different options there")
	// ErrOwner: the file belongs to another user or group than a new one would.
	ErrOwner = errors.New("keys: ~/.ssh/authorized_keys has another owner there, which ferrybox cannot keep")
	// ErrNoNewLine: the new key's line is not in the file, although it logs in.
	ErrNoNewLine = errors.New("keys: the new key is not in ~/.ssh/authorized_keys there")
	// ErrPutBack: the old key's line was removed and is back.
	ErrPutBack = errors.New("keys: the old key's line was put back")
	// ErrUnknownEnd: the connection ended without an answer. The server puts
	// the line back by itself; look again before relying on either.
	ErrUnknownEnd = errors.New("keys: the connection ended before the server said how the removal ended")
	// ErrUnproved: the server let us in without using the new key.
	ErrUnproved = errors.New("keys: the server let ferrybox in without using that key, so it proves nothing")
)

// RotateFacts is what a server says about the old and the new key.
type RotateFacts struct {
	// Old and New are how many lines of ~/.ssh/authorized_keys hold them
	// (before the change, for RotateAdd).
	Old, New int
	Linked   bool
	// Options is none, some, forced (command=) or mixed: the old line's.
	Options string
	// FileID is the same for two destinations that share one
	// authorized_keys: the user's id, the file's inode, and a checksum of
	// it without the new key.
	FileID string
}

// answer finds the last "ferrybox:<word> k=v..." line in out.
func parseAnswer(out string) (word string, f RotateFacts) {
	for _, l := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(l), "ferrybox:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		word, f = fields[0], RotateFacts{}
		for _, kv := range fields[1:] {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "old":
				f.Old, _ = strconv.Atoi(v)
			case "new":
				f.New, _ = strconv.Atoi(v)
			case "link":
				f.Linked = v == "1"
			case "opts":
				f.Options = v
			case "id":
				f.FileID = v
			}
		}
	}
	return word, f
}

func rotateInput(oldKey, newKey Key) (string, error) {
	o := strings.Fields(oldKey.PublicKey)
	n := strings.TrimSpace(newKey.PublicKey)
	if len(o) < 2 || n == "" || strings.ContainsAny(n, "\r\n") {
		return "", errors.New("keys: a key has no usable public key")
	}
	return o[0] + " " + o[1] + "\n" + n + "\n", nil
}

// RotateLook logs in to host and says how both keys stand there. It changes
// nothing.
func (r Remote) RotateLook(ctx context.Context, oldKey, newKey Key, host string) (RotateFacts, error) {
	word, f, err := r.rotate(ctx, "look", oldKey, newKey, host)
	if err == nil && word != "look" {
		err = fmt.Errorf("keys: %s: unexpected answer %q", host, word)
	}
	return f, err
}

// RotateAdd adds newKey's line next to oldKey's, with the old line's options.
// It answers Added, Present (newKey was there; nothing changed) or Absent
// (neither key is there; nothing changed).
func (r Remote) RotateAdd(ctx context.Context, oldKey, newKey Key, host string) (InstallResult, RotateFacts, error) {
	word, f, err := r.rotate(ctx, "add", oldKey, newKey, host)
	if err != nil {
		return "", f, err
	}
	switch res := InstallResult(word); res {
	case Added, Present, Absent:
		return res, f, nil
	}
	return "", f, fmt.Errorf("keys: %s: unexpected answer %q", host, word)
}

func (r Remote) rotate(ctx context.Context, mode string, oldKey, newKey Key, host string) (string, RotateFacts, error) {
	if err := checkDestination(host); err != nil {
		return "", RotateFacts{}, err
	}
	in, err := rotateInput(oldKey, newKey)
	if err != nil {
		return "", RotateFacts{}, err
	}
	stdout, stderr, runErr := r.ssh(ctx, host, rotateCommand(mode, guardSeconds), in)
	word, f := parseAnswer(stdout)
	if err := answerError(word); err != nil {
		return word, f, err
	}
	if word != "" && runErr == nil {
		return word, f, nil
	}
	return "", f, r.failure(ctx, host, stderr, runErr)
}

// Run runs a POSIX sh script on host, whatever the login shell there, and
// returns what it wrote. The script must be fixed text.
func (r Remote) Run(ctx context.Context, host, script string) (string, error) {
	if err := checkDestination(host); err != nil {
		return "", err
	}
	cmd, err := remotesh.Command(script)
	if err != nil {
		return "", err
	}
	stdout, stderr, err := r.ssh(ctx, host, cmd, "")
	if err != nil {
		return "", r.failure(ctx, host, stderr, err)
	}
	return stdout, nil
}

func answerError(word string) error {
	switch word {
	case "link":
		return ErrLinked
	case "forced":
		return ErrForced
	case "mixed":
		return ErrMixed
	case "owner":
		return ErrOwner
	case "nonew":
		return ErrNoNewLine
	case "badkey":
		return errors.New("keys: the server did not accept a public key line")
	}
	return nil
}

// failure is what went wrong with an ssh that gave no answer.
func (r Remote) failure(ctx context.Context, host, stderr string, runErr error) error {
	if hk := r.hostKeyChanged(ctx, host, stderr); hk != nil {
		return hk
	}
	msg := lastLines(stderr, 3)
	if runErr == nil {
		return fmt.Errorf("keys: %s: no answer from the server's script (is sh there?)%s", host, msg)
	}
	return fmt.Errorf("keys: ssh %s: %w%s", host, runErr, msg)
}

// Guard is how RotateRemove decides, while the server waits.
type Guard struct {
	// Proved reports whether this very login used the key that stays, and
	// nothing else. It is asked before anything changes.
	Proved func() bool
	// Fresh makes another login with the key that stays, after the other's
	// line is gone. An error puts the line back.
	Fresh func(ctx context.Context) error
	// Seconds is how long the server waits before it puts the line back by
	// itself; 0 means guardSeconds.
	Seconds int
}

// GuardTime is how long after a removal the server may still put the line
// back, when its guard waits seconds (0 means guardSeconds). The guard counts
// sleeps, which take longer on a busy server, and gives a stuck shell five
// more.
func GuardTime(seconds int) time.Duration {
	if seconds <= 0 {
		seconds = guardSeconds
	}
	return time.Duration(seconds+15) * time.Second
}

// RotateRemove takes gone's line out of host's authorized_keys, over a login
// (r's options) that must have used stays and only stays. The server puts the
// line back unless g.Fresh works and it is told so. It answers Removed, or
// Absent when gone was not there.
//
// Any error means the line is there, or will be again within the guard's
// time; with ErrUnknownEnd that is not certain, as the last answer may have
// been lost on the way. Until GuardTime is over, a line that is gone, or a
// second RotateRemove's Absent, does not mean that it stays so.
func (r Remote) RotateRemove(ctx context.Context, gone, stays Key, host string, g Guard) (InstallResult, error) {
	if err := checkDestination(host); err != nil {
		return "", err
	}
	in, err := rotateInput(gone, stays)
	if err != nil {
		return "", err
	}
	secs := g.Seconds
	if secs <= 0 {
		secs = guardSeconds
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(secs+60)*time.Second)
	defer cancel()
	cmd := r.command(ctx, host, rotateCommand("remove", secs))
	cmd.WaitDelay = 5 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	pr, pw := io.Pipe()
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = pw, &stderr
	wait, err := r.start(cmd)
	if err != nil {
		return "", fmt.Errorf("keys: ssh %s: %w", host, err)
	}
	var runErr error
	ended := make(chan struct{})
	go func() {
		runErr = wait()
		pw.Close()
		close(ended)
	}()
	words := make(chan string, 16)
	go func() {
		defer close(words)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			if w, _ := parseAnswer(sc.Text()); w != "" {
				select {
				case words <- w:
				default: // more answers than the script has
				}
			}
		}
		io.Copy(io.Discard, pr) // a line too long for the scanner
	}()
	// Whatever happens below, the server sees its input end.
	defer func() {
		stdin.Close()
		cancel()
		<-ended
	}()
	send := func(s string) { io.WriteString(stdin, s) } // a dead ssh shows in the next answer
	noAnswer := func() error {
		stdin.Close()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			cancel()
			<-ended
		}
		return r.failure(ctx, host, stderr.String(), runErr)
	}

	send(in)
	if w := <-words; w != "ready" {
		if err := answerError(w); err != nil {
			return "", err
		}
		return "", noAnswer()
	}
	if g.Proved == nil || !g.Proved() {
		return "", ErrUnproved // closing stdin: the server changes nothing
	}
	send("go\n")
	switch w := <-words; w {
	case "removed":
	case "gone":
		return Absent, nil
	case "restored":
		return "", ErrPutBack
	default:
		if err := answerError(w); err != nil {
			return "", err
		}
		return "", fmt.Errorf("%w: %w", ErrUnknownEnd, noAnswer())
	}

	// B must end well before the server's own limit.
	fctx, fcancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second*3/4)
	ferr := errors.New("no check")
	if g.Fresh != nil {
		ferr = g.Fresh(fctx)
	}
	fcancel()
	if ferr == nil {
		send("keep\n")
	} else {
		stdin.Close()
	}
	select {
	case w := <-words:
		switch {
		case w == "kept":
			return Removed, nil
		case w == "restored" && ferr != nil:
			return "", fmt.Errorf("%w, because a login with the other key failed after it was removed: %w", ErrPutBack, ferr)
		case w == "restored":
			return "", ErrPutBack
		}
	case <-time.After(20 * time.Second):
	}
	return "", errors.Join(ErrUnknownEnd, ferr)
}
