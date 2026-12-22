package pull

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Phuzle/ferrybox/internal/remotesh"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// Stream mode: the server has no Node or bun for the client, so the daemon
// reads the data itself. It runs tar, sqlite3 or a dump tool there, one
// command per source, and cuts what they print into blobs here. Everything
// crosses the network on every run, though only new blobs are stored.
//
// Nothing of the app's own process is used: the programs are those of the
// login (or of the container), so what a broken-into app can write is read as
// data and never run.

// streamNotice tells the user what they pay for having no Node there.
const streamNotice = "sent in full"

const (
	// streamStop is how long a stopped command gets to clean up: more than
	// the 5 s the guard gives it.
	streamStop = 8 * time.Second
	// trailerMax is what may follow an archive's end.
	trailerMax = 1 << 20
	// exitRefused is the status of ferrybox's own scripts when they say why.
	exitRefused = 3
)

// sourceScript is the script that writes src to its stdout; check only looks.
// Values are single words of sh, quoted; the guard ends the command when the
// connection does.
func sourceScript(app App, src Source, check bool) (string, error) {
	if err := checkTarget(app.Runtime, app.Target); err != nil {
		return "", err
	}
	container := src.Container
	if app.Runtime == RuntimeDocker {
		container = app.Target
	}
	guarded := func(argv ...string) string {
		words := []string{"sh", "-c", remotesh.Quote(dumpScripts.Guard), "ferrybox-guard"}
		for _, a := range argv {
			words = append(words, remotesh.Quote(a))
		}
		return strings.Join(words, " ")
	}
	docker := stripComments(dockerSh, "#")
	inside := func(argv ...string) string {
		if container == "" {
			return "exec " + guarded(argv...) + "\n"
		}
		return docker + `exec "$D" exec -i -w / ` + remotesh.Quote(container) + " sh -c " + remotesh.Quote(stripComments(innerSh, "#")) + " ferrybox " + guarded(argv...) + "\n"
	}
	script := func(text string, args ...string) string {
		return inside(append([]string{"sh", "-c", stripComments(text, "#"), "ferrybox"}, args...)...)
	}
	if isDatabase(src.Kind) {
		return inside(append([]string{"sh", "-c", dumpScripts.Scripts[src.Kind], "ferrybox-dump"}, dumpArgs(src)...)...), nil
	}
	if app.Runtime == RuntimeDocker && src.Kind != "sqlite" {
		if strings.HasPrefix(src.Path, "~/") {
			return "", fmt.Errorf("source %s: give the full path: ~ is not known in a container without Node", src.Name)
		}
		// docker reads the files itself: the image needs no tar, not even sh.
		cp := ` cp -- ` + remotesh.Quote(container+":"+strings.TrimRight(src.Path, "/")+"/.") + " -\n"
		if src.Kind == "file" {
			cp = ` cp -L -- ` + remotesh.Quote(container+":"+src.Path) + " -\n"
		}
		return docker + "exec sh -c " + remotesh.Quote(dumpScripts.Guard) + ` ferrybox-guard "$D"` + cp, nil
	}
	switch src.Kind {
	case "folder":
		return script(folderSh, src.Path), nil
	case "file":
		return script(fileSh, path.Dir(src.Path), path.Base(src.Path)), nil
	case "sqlite":
		only := ""
		if check {
			only = "check"
		}
		return script(sqliteSh, src.Path, only), nil
	}
	return "", fmt.Errorf("source %s: %q is not a kind of source", src.Name, src.Kind)
}

// muxDir makes the folder of the socket over which a run's later commands
// share its one login. Short, as a socket's path must be, and this user's only.
func muxDir() string {
	if runtime.GOOS == "windows" {
		return "" // its ssh cannot; each command logs in
	}
	d, err := os.MkdirTemp("/tmp", "ferrybox-ssh-")
	if err != nil {
		return ""
	}
	return d
}

// streamCommand is the command that runs script on the server over the
// session's login. If that cannot be shared, ssh logs in again, and then asks
// nothing and takes no new host key.
func (s *session) streamCommand(script string) (*exec.Cmd, error) {
	if s.app.Host == "" {
		return exec.Command("/bin/sh", "-c", script), nil
	}
	remote, err := remotesh.Command(script)
	if err != nil {
		return nil, err
	}
	mux := []string{"-o", "LogLevel=ERROR"}
	if s.mux != "" {
		mux = append(mux, "-o", "ControlMaster=no", "-o", "ControlPath="+s.mux)
	}
	args := s.p.sshArgs(s.app.Host, remote, false)
	return exec.Command(s.p.SSH, slices.Insert(args, len(s.p.SSHArgs), mux...)...), nil
}

// waitReader gives up on a server that sends nothing for limit while it is
// being waited for; time spent storing does not count.
type waitReader struct {
	r     io.Reader
	limit time.Duration
	quiet func()
	n     atomic.Int64
	ended atomic.Bool // the server closed the stream
}

func (w *waitReader) Read(b []byte) (int, error) {
	t := time.AfterFunc(w.limit, w.quiet)
	n, err := w.r.Read(b)
	t.Stop()
	w.n.Add(int64(n))
	if err != nil {
		w.ended.Store(true)
	}
	return n, err
}

// errEnough: use has read all it wants.
var errEnough = errors.New("enough")

// reading is what to do with a command's output.
type reading struct {
	// use reads stdout.
	use func(io.Reader) error
	// heard hears each line of stderr; nil means the run's log.
	heard func(string)
	// explain words a failed status; it may be nil.
	explain func(exit int, text string) *Error
}

// remote runs script and reads its output. It returns nil only when the
// command ended by itself with status 0 after all its output was read, or
// use returned errEnough.
func (s *session) remote(ctx context.Context, script string, do reading) (sent int64, err error) {
	cmd, err := s.streamCommand(script)
	if err != nil {
		return 0, failure(CodeConfig, "%v", err)
	}
	ownGroup(cmd)
	cmd.Env = append(environ(), "SSH_ASKPASS_REQUIRE=never")
	var files []*os.File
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
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	if err != nil {
		return 0, failure(CodeInternal, "%v", err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	if err := cmd.Start(); err != nil {
		return 0, failure(CodeConfig, "cannot start %s: %v", cmd.Path, err)
	}
	inR.Close()
	outW.Close()
	errW.Close()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if do.heard == nil {
		do.heard = s.log
	}
	said := &stderrLines{log: do.heard}
	heard := make(chan struct{})
	go func() { defer close(heard); said.read(errR) }()
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-exited:
		case <-ctx.Done():
			inW.Close() // the guard ends the command, which then cleans up
			select {
			case <-exited:
			case <-time.After(streamStop):
			}
		}
		stopGroup(cmd.Process.Pid, 0, exited)
	}()

	out := &waitReader{r: outR, limit: s.p.Stall,
		quiet: func() {
			cancel(failure(CodeUnreachable, "the server sent nothing for %s", s.p.Stall))
			outR.SetReadDeadline(time.Now())
		}}
	defer context.AfterFunc(ctx, func() { outR.SetReadDeadline(time.Now()) })()
	br := bufio.NewReaderSize(out, 256<<10)
	err = do.use(br)
	if err == nil {
		if n, cerr := io.Copy(io.Discard, io.LimitReader(br, trailerMax)); cerr == nil && n == trailerMax {
			err = failure(CodeClient, "the server went on sending after the end of its archive")
		}
	}
	cause := context.Cause(ctx)
	if cause == nil && out.ended.Load() {
		// How it ended counts more than what was wrong with its output.
		select {
		case <-exited:
		case <-time.After(streamStop):
			err = failure(CodeClient, "the command did not end after its output did")
		case <-ctx.Done():
			cause = context.Cause(ctx)
		}
	}
	cancel(errEnough)
	// Read on, or ssh could not finish what it has for us and exit.
	go func() {
		for {
			outR.SetReadDeadline(time.Time{})
			if _, err := io.Copy(io.Discard, outR); !errors.Is(err, os.ErrDeadlineExceeded) {
				return
			}
		}
	}()
	<-stopped
	<-exited
	select {
	case <-heard:
	case <-time.After(time.Second):
		errR.Close()
		<-heard
	}
	switch {
	case cause != nil:
		return out.n.Load(), cause
	case errors.Is(err, errEnough):
		return out.n.Load(), nil
	}
	if exit := cmd.ProcessState.ExitCode(); exit != 0 && out.ended.Load() {
		return out.n.Load(), s.streamVerdict(exit, said, do.explain)
	}
	return out.n.Load(), err
}

// streamVerdict says why a command failed.
func (s *session) streamVerdict(exit int, said *stderrLines, explain func(int, string) *Error) error {
	text := said.all()
	if i := strings.LastIndex(text, "ferrybox: "); exit == exitRefused && i >= 0 {
		return failure(CodeConfig, "%s", clean(text[i+len("ferrybox: "):], 500))
	}
	if s.app.Host != "" && exit == 255 || exit < 0 {
		return failure(CodeUnreachable, "the connection to %s was lost during the backup", s.where())
	}
	if e := s.containerGone(text); e != nil {
		return e
	}
	if explain != nil {
		return explain(exit, strings.ReplaceAll(text, "\n", " "))
	}
	return failure(CodeClient, "the command on %s failed (status %d): %s", s.where(), exit, said.tail())
}

// stream backs the job up, or checks its sources, without the client. why
// says what the server lacks.
func (s *session) stream(ctx context.Context, why string) error {
	if s.onStream != nil {
		s.onStream()
	}
	sink := newSink(ctx, s.handler, s.cfg.Tenant, s.cfg.Job)
	if s.cfg.Check {
		return s.streamCheck(ctx, sink, why)
	}
	s.log(fmt.Sprintf("%s. So ferrybox reads the data itself and everything is %s on each run, though only what is new is stored. Snapshots waiting in the app's outbox there are not fetched. Node 20 or newer, or bun, there avoids both", why, streamNotice))
	started := time.Now()
	var warnings atomic.Int64
	l := &listing{warn: func(text string) { warnings.Add(1); s.log(clean(text, lineMax)) }}
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: chunk.ID,
		Created: protocol.FormatTime(started), Client: protocol.Client{Name: "ferrybox", Version: s.p.version()}}
	var sent int64
	for _, src := range s.cfg.Sources {
		m.Sources = append(m.Sources, protocol.Source{Name: src.Name, Kind: src.Kind})
		n, err := s.streamSource(ctx, src, l, sink)
		sent += n
		if err != nil {
			return err
		}
	}
	// Nothing is committed unless every command ended well.
	slices.SortFunc(m.Sources, func(a, b protocol.Source) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(l.entries, func(a, b protocol.Entry) int { return strings.Compare(a.Path, b.Path) })
	m.Entries = l.entries
	if m.Entries == nil {
		m.Entries = []protocol.Entry{}
	}
	if err := sink.commit(m, started); err != nil {
		return err
	}
	s.log(fmt.Sprintf("%s: %d bytes came over the network", streamNotice, sent))
	return sink.report(syncapi.PullReport{Runtime: modeStream, WarningCount: warnings.Load()})
}

func (s *session) streamSource(ctx context.Context, src Source, l *listing, sink *sink) (int64, error) {
	script, err := sourceScript(s.app, src, false)
	if err != nil {
		return 0, failure(CodeConfig, "%v", err)
	}
	var do reading
	do.use = func(r io.Reader) error {
		switch {
		case src.Kind == "folder":
			return readFolder(r, src.Name, l, sink.store)
		case src.Kind == "file":
			return readFile(r, src.Name, path.Base(src.Path), l, sink.store)
		case src.Kind == "sqlite":
			return readStream(&sqliteHead{r: r}, src.Name, path.Base(src.Path), l, sink.store)
		}
		return readStream(&dumpReader{r: r, kind: src.Kind, warn: l.warn}, src.Name, dumpFile(src), l, sink.store)
	}
	if isDatabase(src.Kind) {
		do.explain = func(exit int, text string) *Error { return explainDump(src, exit, text) }
	} else if src.Kind != "sqlite" {
		do.heard = l.warn // tar's words for what it could not read
	}
	n, err := s.remote(ctx, script, do)
	return n, inSource(src, err)
}

// inSource names the source in an error, once.
func inSource(src Source, err error) error {
	var known *Error
	var dump *dumpError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &dump):
		code := CodeConfig
		if dump.code == dumpIncomplete {
			code = CodeClient
		}
		return failure(code, "source %s: %s", src.Name, dump.msg)
	case errors.As(err, &known):
		if known.Code != CodeConfig && known.Code != CodeClient || strings.HasPrefix(known.Message, "source ") {
			return known
		}
		return failure(known.Code, "source %s: %s", src.Name, known.Message)
	case errors.Is(err, errCancelled), errors.Is(err, errStopping), errors.Is(err, context.Canceled):
		return err
	}
	return failure(CodeClient, "source %s: %s", src.Name, clean(strings.TrimPrefix(err.Error(), "source "+src.Name+": "), 400))
}

// sqliteHead refuses a copy that is not a database.
type sqliteHead struct {
	r    io.Reader
	seen bool
}

var sqliteMagic = []byte("SQLite format 3\x00")

func (h *sqliteHead) Read(p []byte) (int, error) {
	if h.seen {
		return h.r.Read(p)
	}
	h.seen = true
	b := make([]byte, len(sqliteMagic))
	n, err := io.ReadFull(h.r, b)
	if err == io.EOF {
		return 0, io.EOF // a new database is an empty file
	}
	if n < len(b) || !bytes.Equal(b, sqliteMagic) {
		return 0, &dumpError{dumpIncomplete, "what sqlite3 copied is not a SQLite database"}
	}
	h.r = io.MultiReader(bytes.NewReader(b), h.r)
	return h.r.Read(p)
}

// streamCheck looks at each source as a backup would start on it, and stops
// there.
func (s *session) streamCheck(ctx context.Context, sink *sink, why string) error {
	rep := syncapi.PullReport{Runtime: why + ", so everything is " + streamNotice + " on each run"}
	for _, src := range s.cfg.Sources {
		c := syncapi.PullChecked{Name: src.Name, OK: true, Detail: src.What()}
		if isDatabase(src.Kind) {
			c.Detail += " (tried at the first backup)"
			rep.Sources = append(rep.Sources, c)
			continue
		}
		script, err := sourceScript(s.app, src, true)
		if err == nil {
			_, err = s.remote(ctx, script, reading{use: func(r io.Reader) error {
				if src.Kind == "sqlite" {
					return nil
				}
				return checkArchive(r, src.Kind)
			}})
		}
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		var known *Error
		if errors.As(err, &known) && (known.Code == CodeUnreachable || known.Code == CodeNoContainer) {
			return known
		}
		if err != nil {
			c.OK, c.Detail = false, clean(err.Error(), 400)
		}
		rep.Sources = append(rep.Sources, c)
	}
	return sink.report(rep)
}

// version is this ferrybox's, for the manifests it writes.
func (p *Puller) version() string {
	if p.Version == "" {
		return "dev"
	}
	return p.Version
}
