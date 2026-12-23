package sqlitecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"
)

// Limits of one check.
const (
	DefaultMemory = 512 << 20
	// maxAnswer is the most a Report may be: 500 names of 200 runes, and
	// room.
	maxAnswer = 4 << 20
)

var (
	// ErrTooSlow, ErrTooBig and ErrCrashed: the process ended without an
	// answer. They say nothing certain about the database.
	ErrTooSlow = errors.New("checking the database took too long")
	ErrTooBig  = errors.New("checking the database needed too much memory")
	ErrCrashed = errors.New("the process that checks the database ended unexpectedly")
)

// Checker starts the processes.
type Checker struct {
	// Program and Args start Main; the daemon's are itself and Command.
	Program string
	Args    []string
	// Env is the process's whole environment: it needs none.
	Env    []string
	Memory int64 // DefaultMemory
	// Stderr gets what the process says when it crashes. For tests only:
	// it can hold contents, so the daemon leaves it nil and it is dropped.
	Stderr io.Writer
}

// Run checks the database at path, for at most limit.
func (k *Checker) Run(ctx context.Context, path string, limit time.Duration) (*Report, error) {
	memory := k.Memory
	if memory == 0 {
		memory = DefaultMemory
	}
	req, err := json.Marshal(request{V: version, Path: path, Memory: memory, CPU: uint64(limit/time.Second) + 1})
	if err != nil {
		return nil, err
	}
	tctx, cancel := context.WithTimeoutCause(ctx, limit, ErrTooSlow)
	defer cancel()
	rctx, stop := context.WithCancelCause(tctx)
	defer stop(nil)

	cmd := exec.CommandContext(rctx, k.Program, k.Args...)
	cmd.Env = append([]string{}, k.Env...)
	cmd.Dir = "/"
	cmd.WaitDelay = 5 * time.Second
	alone(cmd)
	cmd.Cancel = func() error { return kill(cmd) }
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out := &capped{over: func() { stop(ErrCrashed) }}
	said := &lastWords{to: k.Stderr}
	cmd.Stdout, cmd.Stderr = out, said
	if err := cmd.Start(); err != nil {
		in.Close()
		return nil, fmt.Errorf("could not start the process that checks databases: %w", err)
	}
	watched := make(chan struct{})
	go func() {
		// The process watches itself too, and faster; this holds even if
		// the database took it over.
		defer close(watched)
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-rctx.Done():
				return
			case <-t.C:
				if used, err := memoryOf(rctx, cmd.Process.Pid); err == nil && used > memory+memory/4 {
					stop(ErrTooBig)
				}
			}
		}
	}()
	in.Write(append(req, '\n')) // stays open: its end ends the process
	err = cmd.Wait()
	in.Close()
	cause := context.Cause(rctx)
	stop(nil)
	<-watched
	switch {
	case cause != nil:
		return nil, cause
	case cmd.ProcessState.ExitCode() == exitMemory:
		return nil, ErrTooBig
	case outOfTime(cmd.ProcessState):
		return nil, ErrTooSlow
	case err != nil && said.outOfMemory():
		return nil, ErrTooBig
	case err != nil:
		return nil, fmt.Errorf("%w (%s)", ErrCrashed, cmd.ProcessState)
	}
	r, err := read(out.b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrCrashed, err)
	}
	return r, nil
}

// read takes a Report as what it is: words of a process that had a hostile
// file open.
func read(b []byte) (*Report, error) {
	r := &Report{}
	if err := json.Unmarshal(b, r); err != nil || r.V != version {
		return nil, errors.New("its answer cannot be read")
	}
	switch r.Status {
	case OK, Damaged, Unchecked:
	default:
		return nil, errors.New("its answer makes no sense")
	}
	if r.Check != Full && r.Check != Quick {
		r.Check = ""
	}
	if r.Check == "" && r.Status == OK || len(r.Tables) > MaxTables || r.TableCount < len(r.Tables) {
		return nil, errors.New("its answer makes no sense")
	}
	r.Problems = append([]string{}, r.Problems[:min(len(r.Problems), MaxProblems)]...)
	for i := range r.Problems {
		r.Problems[i] = Clean(r.Problems[i])
	}
	if r.Tables == nil {
		r.Tables = []Table{}
	}
	for i := range r.Tables {
		t := &r.Tables[i]
		t.Name = Clean(t.Name)
		if t.Rows != nil && *t.Rows < 0 {
			return nil, errors.New("its answer makes no sense")
		}
	}
	return r, nil
}

// lastWords looks for one thing in what a process says when it crashes:
// that it ran out of memory. On Linux Go can reach the system's limit before
// the process sees that it is over its own, and then ends itself with these
// words. The text goes no further than here: it can hold contents.
type lastWords struct {
	start []byte
	to    io.Writer // tests
}

func (l *lastWords) Write(p []byte) (int, error) {
	l.start = append(l.start, p[:min(len(p), 4096-len(l.start))]...)
	if l.to != nil {
		l.to.Write(p)
	}
	return len(p), nil
}

func (l *lastWords) outOfMemory() bool {
	return bytes.Contains(l.start, []byte("out of memory")) || bytes.Contains(l.start, []byte("cannot allocate memory"))
}

// capped keeps at most maxAnswer bytes.
type capped struct {
	b    bytes.Buffer
	over func()
}

func (c *capped) Write(p []byte) (int, error) {
	if c.b.Len()+len(p) > maxAnswer {
		c.over()
		return 0, errors.New("too long")
	}
	return c.b.Write(p)
}
