package sshm

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// A dashboard drop is sent with one ssh, not with scp as the CLI's is
// (Drop.Copy): scp overwrites what is there, shows progress only on a
// terminal, and a second login would ask an unsaved password again. The ssh
// runs a script on the server (receiveScript) that
//
//  1. makes the folder and refuses names that are taken, before anything is
//     sent;
//  2. unpacks a tar stream into a private folder inside it. The entries are
//     called 1, 2, 3...: no name chosen by the user is in the stream;
//  3. once every file is there whole, gives each its name with a hard link,
//     which fails, never overwrites, if the name was taken meanwhile;
//  4. removes the private folder, however it ends.

// DropFile is a file of a dashboard drop: its name on the host, and its
// size in bytes.
type DropFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// ValidDropName checks a file name a browser sent, which becomes the
// file's name in the drop folder: one path part, with nothing a terminal
// or a command there could misread.
func ValidDropName(name string) error {
	bad := func(why string) error { return fmt.Errorf("file name %q: %s", name, why) }
	switch {
	case name == "":
		return errors.New("a file has no name")
	case len(name) > 255:
		return fmt.Errorf("file name %q...: longer than 255 bytes", strings.ToValidUTF8(name[:40], ""))
	case !utf8.ValidString(name):
		return bad("not UTF-8")
	case name == "." || name == "..":
		return bad("not a file name")
	case strings.ContainsAny(name, `/\`):
		return bad("no slashes")
	case name[0] == '-':
		return bad("it starts with -")
	}
	for _, r := range name {
		// Cc control, Cf format (bidi marks), Zl and Zp line breaks.
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return bad("it has a control character")
		}
	}
	return nil
}

// dropMark starts the lines the script writes for ferrybox, which a login
// shell's own output is told apart by.
const dropMark = "ferrybox-drop: "

// receiveScript is the script (for remotesh) that takes files on the host.
func (d Drop) receiveScript(files []DropFile) string {
	names, sizes := make([]string, len(files)), make([]string, len(files))
	for i, f := range files {
		names[i], sizes[i] = remotesh.Quote(f.Name), strconv.FormatInt(f.Size, 10)
	}
	dir := d.remotePath()
	if !strings.HasPrefix(dir, "/") {
		dir = "./" + dir // never read as an option, or as cd's "-"
	}
	return "set -- " + strings.Join(names, " ") + "\ndir=" + remotesh.Quote(dir) + "\nsizes='" + strings.Join(sizes, " ") + "'\n" + receiveBody
}

const receiveBody = `LC_ALL=C; export LC_ALL; unset CDPATH
say() { printf 'ferrybox-drop: %s\n' "$*"; }
die() { printf 'ferrybox-drop: %s\n' "$*" >&2; exit 1; }
taken() { [ -e "$1" ] || [ -L "$1" ]; }
command -v tar >/dev/null 2>&1 || die "the server has no tar, which a drop from the dashboard needs"
mkdir -p "$dir" && cd "$dir" || die "the folder cannot be used"
i=0; bad=
for n do i=$((i+1)); if taken "./$n"; then say "exists $i"; bad=1; fi; done
[ -z "$bad" ] || exit 1
t=
trap '[ -z "$t" ] || rm -rf "$t"' EXIT
trap 'exit 1' HUP INT TERM
trap '' PIPE
t=$(mktemp -d ./.ferrybox-drop.XXXXXX) || die "the folder cannot be written to"
say ready
tar -xof - -C "$t" || die "the files could not be written, or did not arrive whole"
i=0
for s in $sizes; do
  i=$((i+1))
  [ -f "$t/$i" ] && [ "$(($(wc -c < "$t/$i")))" -eq "$s" ] || die "the files did not arrive whole"
done
i=0; rc=0
for n do
  i=$((i+1))
  if taken "./$n"; then say "exists $i"; rc=1
  elif ln "$t/$i" "./$n" 2>/dev/null; then say "placed $i"
  elif taken "./$n"; then say "exists $i"; rc=1
  elif mv -n "$t/$i" "./$n" && [ ! -e "$t/$i" ]; then say "placed $i"
  else rc=1; fi
done
exit $rc
`

// dropSend sends files, saved as Dir/1, Dir/2..., to Drop's folder.
type dropSend struct {
	Drop
	Sizes []DropFile
	Dir   string // the private temporary folder with their contents
	SSH   string // the ssh to run ("" is ssh)
	Ask   *AskpassRun
	// OnReady is called when the host takes the files, OnSent with the
	// bytes of file contents sent so far.
	OnReady func()
	OnSent  func(int64)
}

// dropResult is what the host said about each file, by index.
type dropResult struct {
	placed, exists []bool
}

func (r dropResult) names(files []DropFile, which []bool) []string {
	var out []string
	for i, ok := range which {
		if ok {
			out = append(out, files[i].Name)
		}
	}
	return out
}

func (s dropSend) args() ([]string, error) {
	if err := validHost(s.Host); err != nil {
		return nil, err
	}
	if err := ValidDropFolder(s.folder()); err != nil {
		return nil, err
	}
	cmd, err := remotesh.Command(s.receiveScript(s.Sizes))
	if err != nil {
		return nil, err
	}
	var args []string
	if s.Ask == nil {
		args = append(args, "-o", "BatchMode=yes") // never wait on a prompt nobody sees
	}
	// As a forward's ssh: the options win over what the user's config has
	// for the host, so the connection does this one thing.
	return append(args, "-T",
		"-o", "RemoteCommand=none",
		"-o", "ClearAllForwardings=yes",
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "Tunnel=no",
		"-o", "PermitLocalCommand=no",
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ConnectTimeout=20",
		"-o", "LogLevel=VERBOSE", // LoginLines reads it
		"--", s.Host, cmd), nil
}

// run sends the files. When ctx ends, ssh is stopped and the script on the
// host, whose input ends short, removes what it had.
func (s dropSend) run(ctx context.Context) (dropResult, error) {
	res := dropResult{placed: make([]bool, len(s.Sizes)), exists: make([]bool, len(s.Sizes))}
	args, err := s.args()
	if err != nil {
		return res, err
	}
	if ctx.Err() != nil {
		return res, context.Cause(ctx)
	}
	bin := s.SSH
	if bin == "" {
		bin = "ssh"
	}
	cmd := exec.Command(bin, args...)
	if env := s.Ask.Env(); env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	// A ProxyCommand that outlives ssh keeps its output open; do not wait on it.
	cmd.WaitDelay = 2 * time.Second
	setProcessGroup(cmd)

	ready := make(chan struct{})
	var once sync.Once
	cmd.Stdout = &lineWriter{line: func(l string) {
		msg, ok := strings.CutPrefix(l, dropMark)
		if !ok {
			return // the login shell's own output
		}
		word, n, _ := strings.Cut(msg, " ")
		i, err := strconv.Atoi(n)
		inRange := err == nil && i >= 1 && i <= len(s.Sizes)
		switch {
		case msg == "ready":
			once.Do(func() { close(ready) })
		case word == "placed" && inRange:
			res.placed[i-1] = true
		case word == "exists" && inRange:
			res.exists[i-1] = true
		}
	}}
	var login LoginLines
	why := &dropWhy{}
	loggedIn := false
	cmd.Stderr = &lineWriter{line: func(l string) {
		// After the login, a "Permission denied" is about a file there: it
		// must not mark the saved password as refused.
		if loggedIn = loggedIn || strings.HasPrefix(l, "Authenticated to "); !loggedIn {
			login.Line(l)
		}
		why.line(l)
	}}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return res, err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return res, fmt.Errorf("starting ssh: %w", err)
	}
	pid := cmd.Process.Pid
	s.Ask.Started(pid)

	exited := make(chan struct{})
	var sendErr error
	var sending sync.WaitGroup
	sending.Go(func() {
		defer stdin.Close()
		select {
		case <-ready:
			if s.OnReady != nil {
				s.OnReady()
			}
			sendErr = s.stream(ctx, stdin)
		case <-exited:
		case <-ctx.Done():
		}
	})
	waitc := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		s.Ask.Done(login.Refused())
		close(exited)
		waitc <- err
	}()
	select {
	case err = <-waitc:
	case <-ctx.Done():
		signalGroup(pid, sigTerm)
		killCmd(cmd)
		select {
		case err = <-waitc:
		case <-time.After(3 * time.Second):
			signalGroup(pid, sigKill)
			err = <-waitc
		}
	}
	if groupAlive(pid) { // ssh is gone; a ProxyCommand child may not be
		signalGroup(pid, sigTerm)
	}
	sending.Wait()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	placed := res.names(s.Sizes, res.placed)
	if len(placed) == len(s.Sizes) {
		return res, nil
	}
	if ctx.Err() != nil {
		return res, context.Cause(ctx)
	}
	return res, s.failure(res, why, err, sendErr)
}

// stream writes the files as a tar stream.
func (s dropSend) stream(ctx context.Context, w io.Writer) error {
	tw := tar.NewWriter(w)
	var sent int64
	buf := make([]byte, 128<<10)
	for i, f := range s.Sizes {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: strconv.Itoa(i + 1), Size: f.Size,
			Mode: 0o644, ModTime: time.Now(), Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		in, err := os.Open(dropPart(s.Dir, i))
		if err != nil {
			return err
		}
		_, err = io.CopyBuffer(tw, readerFunc(func(p []byte) (int, error) {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			n, err := in.Read(p)
			// Counted as it is read: at most one buffer ahead of ssh.
			if sent += int64(n); n > 0 && s.OnSent != nil {
				s.OnSent(sent)
			}
			return n, err
		}), buf)
		in.Close()
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// failure is why not every file is in place.
func (s dropSend) failure(res dropResult, why *dropWhy, err, sendErr error) error {
	var msg string
	exists := res.names(s.Sizes, res.exists)
	switch {
	case why.full:
		msg = "the disk on " + s.Host + " is full (or you are over your quota there)"
	case len(exists) > 0:
		msg = "already in " + s.Where() + ", and not overwritten: " + someNames(exists)
	case len(why.lines) > 0:
		msg = strings.Join(why.lines, "; ")
	case err != nil:
		msg = "ssh: " + err.Error()
	case sendErr != nil:
		msg = sendErr.Error()
	default:
		msg = "the host did not say that the files arrived"
	}
	if placed := res.names(s.Sizes, res.placed); len(placed) > 0 {
		return fmt.Errorf("%d of %d files sent; %s", len(placed), len(s.Sizes), msg)
	}
	return errors.New(msg)
}

// someNames lists names, the first few of many.
func someNames(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
}

// dropWhy keeps the end of ssh's stderr that explains a failure, without
// ssh's own chatter, safe to show.
type dropWhy struct {
	full  bool
	lines []string
}

func (w *dropWhy) line(l string) {
	if strings.Contains(l, "No space left on device") || strings.Contains(l, "uota exceeded") {
		w.full = true
	}
	for _, p := range []string{"debug", "Authenticated ", "Transferred: ", "Bytes per second: ", "tar: Exiting", "tar: Error is not recoverable"} {
		if strings.HasPrefix(l, p) {
			return
		}
	}
	if l = strings.TrimSpace(cleanPrompt(strings.TrimPrefix(l, dropMark))); l == "" {
		return
	}
	if len(l) > 300 {
		l = strings.ToValidUTF8(l[:300], "") + "..."
	}
	if w.lines = append(w.lines, l); len(w.lines) > 3 {
		w.lines = w.lines[1:]
	}
}

// lineWriter calls line with each line written to it, without its end. A
// line is cut at maxLine, so a server cannot fill the memory with one.
type lineWriter struct {
	line func(string)
	part []byte
}

const maxLine = 4096

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		l, rest, end := bytes.Cut(p, []byte("\n"))
		if room := maxLine - len(w.part); room > 0 {
			w.part = append(w.part, l[:min(room, len(l))]...)
		}
		if end {
			w.line(strings.TrimRight(string(w.part), "\r"))
			w.part = w.part[:0]
		}
		p = rest
	}
	return n, nil
}
