package sshm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/fsperm"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Limits of a dashboard drop.
const (
	MaxDropBytes = 2 << 30 // all files together
	MaxDropFiles = 100
	// maxDrops caps the drops at once: each holds a copy of its files on
	// disk, and an ssh.
	maxDrops = 4
	// dropStall is how long an upload may bring nothing before it fails.
	dropStall = 60 * time.Second
	// maxDropHead caps the JSON before the files, and dropOverhead the
	// multipart lines around them.
	maxDropHead  = 128 << 10
	dropOverhead = 1 << 20
	keepDrops    = 20 // finished ones, for Activity
)

// Drops is the daemon service behind the dashboard's Drop section. The
// browser sends the files' contents, never a path on this machine; they are
// kept in a private temporary folder until they are on the host, and the
// folder is removed however the drop ends (Start removes what a killed
// daemon left). Each drop is an Activity item that can be cancelled.
//
// Routes, on HTTP behind the dashboard session:
//
//	GET  /v1/hosts/{name}/drop   DropInfo
//	POST /v1/hosts/{name}/drop   multipart/form-data: a "drop" field with a
//	                             DropRequest, then a "file" part for each of
//	                             its files, in order (the part's own file
//	                             name is ignored). 202 with a DropStarted
//	                             once the files are here; sending them to
//	                             the host goes on in Activity
type Drops struct {
	Watcher *Watcher
	// Askpass holds ssh's questions for the user; nil means none is asked
	// (BatchMode).
	Askpass *Askpass
	SSH     string // the ssh to run (default "ssh")
	// MaxBytes and Stall default to MaxDropBytes and dropStall.
	MaxBytes int64
	Stall    time.Duration

	ctx  context.Context
	log  *slog.Logger
	db   *db.DB
	base string // the folder of the drops' temporary folders
	wg   sync.WaitGroup

	mu     sync.Mutex
	closed bool
	seq    int64
	jobs   []*dropJob // oldest first
}

var (
	_ daemon.Service  = (*Drops)(nil)
	_ daemon.Router   = (*Drops)(nil)
	_ activity.Source = (*Drops)(nil)
)

// DropInfo is the body of GET /v1/hosts/{name}/drop.
type DropInfo struct {
	Folder   string `json:"folder"` // the host's drop folder
	MaxBytes int64  `json:"max_bytes"`
	MaxFiles int    `json:"max_files"`
}

// DropRequest is the first field of POST /v1/hosts/{name}/drop.
type DropRequest struct {
	// Folder on the host; "" is the host's drop folder. Save makes it the
	// host's drop folder from now on.
	Folder string     `json:"folder,omitempty"`
	Save   bool       `json:"save,omitempty"`
	Files  []DropFile `json:"files"`
}

// DropStarted answers POST /v1/hosts/{name}/drop.
type DropStarted struct {
	Activity string `json:"activity"` // the id of its Activity item
	Host     string `json:"host"`
	Folder   string `json:"folder"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
}

type dropPhase int

const (
	dropReceiving  dropPhase = iota // from the browser
	dropConnecting                  // ssh logs in
	dropSending
	dropFinished
)

type dropJob struct {
	id     string
	drop   Drop
	files  []DropFile
	total  int64
	ask    *AskpassRun
	ctx    context.Context
	cancel context.CancelCauseFunc

	// Under Drops.mu:
	phase            dropPhase
	moved            int64 // bytes received, or sent
	state            activity.State
	detail           string
	started, updated time.Time
}

var (
	errDropCancelled = errors.New("cancelled")
	errDropStopping  = errors.New("ferrybox stopped before the files were sent")
)

// Name implements daemon.Service.
func (s *Drops) Name() string { return "drops" }

// Start implements daemon.Service.
func (s *Drops) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if s.MaxBytes <= 0 {
		s.MaxBytes = MaxDropBytes
	}
	if s.Stall <= 0 {
		s.Stall = dropStall
	}
	s.log, s.db = h.Logger().With("service", s.Name()), h.DB()
	tmp := filepath.Join(h.Workspace().Dir, "tmp")
	s.base = filepath.Join(tmp, "drops")
	// Only this daemon uses the folder (it holds the workspace's lock).
	if err := os.RemoveAll(s.base); err != nil {
		return nil, fmt.Errorf("drops: %w", err)
	}
	for _, dir := range []string{tmp, s.base} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("drops: %w", err)
		}
		if _, err := fsperm.PrivateDir(dir); err != nil {
			return nil, fmt.Errorf("drops: %w", err)
		}
	}
	sctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	s.ctx = sctx
	end := func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		cancel(errDropStopping)
	}
	// An upload must not hold the daemon's shutdown up: it waits for the
	// requests in flight before it stops the services.
	if c, ok := h.(interface{ Closing() <-chan struct{} }); ok {
		go func() {
			select {
			case <-c.Closing():
				end()
			case <-sctx.Done():
			}
		}()
	}
	return func(ctx context.Context) error {
		end()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		var err error
		select {
		case <-done:
		case <-ctx.Done():
			err = errors.New("a drop did not stop in time")
		}
		return errors.Join(err, os.RemoveAll(s.base))
	}, nil
}

// Routes implements daemon.Router.
func (s *Drops) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/hosts/{name}/drop", Handler: http.HandlerFunc(s.serveInfo)},
		{Pattern: "POST /v1/hosts/{name}/drop", Handler: http.HandlerFunc(s.serveDrop)},
	}
}

// dropError is an error with its HTTP status.
type dropError struct {
	code int
	err  error
}

func (e *dropError) Error() string { return e.err.Error() }
func (e *dropError) Unwrap() error { return e.err }

func dropErr(code int, format string, args ...any) error {
	return &dropError{code, fmt.Errorf(format, args...)}
}

func dropFail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var de *dropError
	if errors.As(err, &de) {
		code = de.code
	}
	api.WriteJSON(w, code, api.Error{Error: err.Error()})
}

// host checks that the ssh config has the host a request names.
func (s *Drops) host(r *http.Request) (string, error) {
	name := r.PathValue("name")
	c, _ := s.Watcher.Config()
	if c == nil {
		return "", dropErr(http.StatusServiceUnavailable, "the ssh config has not been read yet")
	}
	if _, ok := c.Host(name, LocalUser()); !ok {
		return "", dropErr(http.StatusNotFound, "no host named %q", name)
	}
	if err := validHost(name); err != nil {
		return "", dropErr(http.StatusBadRequest, "%w", err)
	}
	return name, nil
}

func (s *Drops) serveInfo(w http.ResponseWriter, r *http.Request) {
	host, err := s.host(r)
	if err != nil {
		dropFail(w, err)
		return
	}
	folder, err := DropFolder(r.Context(), s.db.DB, host)
	if err != nil {
		dropFail(w, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, DropInfo{Folder: folder, MaxBytes: s.MaxBytes, MaxFiles: MaxDropFiles})
}

func (s *Drops) serveDrop(w http.ResponseWriter, r *http.Request) {
	host, err := s.host(r)
	if err != nil {
		dropFail(w, err)
		return
	}
	if r.ContentLength > s.MaxBytes+dropOverhead {
		dropFail(w, s.tooBig())
		return
	}
	// The body is read under a deadline that moves with every read, and
	// passes at once when the drop is cancelled.
	body := &dropBody{rc: http.NewResponseController(w), stall: s.Stall, ctx: s.ctx}
	body.r = http.MaxBytesReader(w, r.Body, s.MaxBytes+dropOverhead)
	r.Body = io.NopCloser(body)
	refuse := func(err error) { body.giveUp(); dropFail(w, err) }
	mr, err := r.MultipartReader()
	if err != nil {
		refuse(dropErr(http.StatusBadRequest, "the body must be multipart/form-data: %w", err))
		return
	}
	undo := body.cancelReads(s.ctx)
	req, total, err := s.readRequest(mr)
	undo()
	if err != nil {
		refuse(s.readErr(body, err))
		return
	}
	if req.Folder == "" {
		if req.Folder, err = DropFolder(r.Context(), s.db.DB, host); err != nil {
			refuse(err)
			return
		}
	}
	d := Drop{Host: host, Folder: req.Folder}
	for _, f := range req.Files {
		d.Files = append(d.Files, f.Name)
	}
	if _, err := remotesh.Command(d.receiveScript(req.Files)); err != nil {
		refuse(dropErr(http.StatusBadRequest, "too many long file names for one drop: send fewer at a time"))
		return
	}
	j, err := s.begin(d, req.Files, total)
	if err != nil {
		refuse(err)
		return
	}
	dir, err := s.receive(j, body, mr)
	if err == nil && req.Save {
		err = SetDropFolder(r.Context(), s.db.DB, host, req.Folder)
	}
	if err != nil {
		err = s.readErr(body, err)
		body.giveUp() // before finish ends the drop's context
		s.finish(j, dir, err)
		dropFail(w, err)
		return
	}
	go s.send(j, dir)
	api.WriteJSON(w, http.StatusAccepted, DropStarted{Activity: j.id, Host: host, Folder: req.Folder, Files: len(req.Files), Bytes: total})
}

func (s *Drops) tooBig() error {
	return dropErr(http.StatusRequestEntityTooLarge, "a drop is at most %s: copy bigger files with scp", sizeText(s.MaxBytes))
}

// readRequest reads and checks the first field.
func (s *Drops) readRequest(mr *multipart.Reader) (req DropRequest, total int64, err error) {
	p, err := mr.NextPart()
	if err != nil {
		return req, 0, badDrop(err)
	}
	if p.FormName() != "drop" {
		return req, 0, dropErr(http.StatusBadRequest, "the first field must be drop")
	}
	head, err := io.ReadAll(io.LimitReader(p, maxDropHead+1))
	if err != nil {
		return req, 0, badDrop(err)
	}
	if len(head) > maxDropHead {
		return req, 0, dropErr(http.StatusBadRequest, "the drop field is too long: send fewer files at a time")
	}
	dec := json.NewDecoder(strings.NewReader(string(head)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, 0, dropErr(http.StatusBadRequest, "the drop field is not the JSON this route takes")
	}
	if req.Folder != "" {
		if err := ValidDropFolder(req.Folder); err != nil {
			return req, 0, dropErr(http.StatusBadRequest, "%w", err)
		}
	}
	switch n := len(req.Files); {
	case n == 0:
		return req, 0, dropErr(http.StatusBadRequest, "which files?")
	case n > MaxDropFiles:
		return req, 0, dropErr(http.StatusBadRequest, "%d files: a drop is at most %d", n, MaxDropFiles)
	}
	seen := map[string]bool{}
	for _, f := range req.Files {
		if err := ValidDropName(f.Name); err != nil {
			return req, 0, dropErr(http.StatusBadRequest, "%w", err)
		}
		if seen[f.Name] {
			return req, 0, dropErr(http.StatusBadRequest, "two files are named %q", f.Name)
		}
		seen[f.Name] = true
		if f.Size < 0 {
			return req, 0, dropErr(http.StatusBadRequest, "file %q has no size", f.Name)
		}
		if f.Size > s.MaxBytes-total {
			return req, 0, s.tooBig()
		}
		total += f.Size
	}
	return req, total, nil
}

// badDrop is an error reading the upload.
func badDrop(err error) error {
	return dropErr(http.StatusBadRequest, "the upload was cut off: %w", err)
}

// readErr is err as the user should read it: why the reading stopped, if
// it was stopped from this side.
func (s *Drops) readErr(b *dropBody, err error) error {
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(context.Cause(b.ctx), errDropCancelled):
		return dropErr(http.StatusConflict, "%w", errDropCancelled)
	case b.ctx.Err() != nil:
		return dropErr(http.StatusServiceUnavailable, "%w", context.Cause(b.ctx))
	case errors.As(err, &tooBig):
		return s.tooBig()
	case errors.Is(err, os.ErrDeadlineExceeded):
		return dropErr(http.StatusRequestTimeout, "the upload stopped: nothing came for %s", s.Stall)
	}
	return err
}

// dropBody reads a request's body, giving each read stall, and none once
// ctx has ended.
type dropBody struct {
	r     io.Reader
	rc    *http.ResponseController
	stall time.Duration
	ctx   context.Context
}

func (b *dropBody) Read(p []byte) (int, error) {
	b.rc.SetReadDeadline(time.Now().Add(b.stall))
	// Checked after the deadline is set: cancelReads sets its own after
	// ctx has ended, so one of the two stops the read.
	if b.ctx.Err() != nil {
		return 0, context.Cause(b.ctx)
	}
	return b.r.Read(p)
}

// giveUp is called before an answer that comes with the body unread: the
// server first reads some of what is left, so that the browser gets to see
// the answer, and must not wait long for an upload that has stalled.
func (b *dropBody) giveUp() {
	wait := 2 * time.Second
	if b.ctx.Err() != nil {
		wait = 0 // cancelled, or stopping
	}
	b.rc.SetReadDeadline(time.Now().Add(wait))
}

// cancelReads makes ctx's end stop a read that waits. The returned func
// undoes it, and must be called before the handler returns.
func (b *dropBody) cancelReads(ctx context.Context) (undo func()) {
	b.ctx = ctx
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		b.rc.SetReadDeadline(time.Now())
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}

// begin adds a drop, which counts as running until finish.
func (s *Drops) begin(d Drop, files []DropFile, total int64) (*dropJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, dropErr(http.StatusServiceUnavailable, "ferrybox is stopping")
	}
	running, finished := 0, 0
	for _, o := range s.jobs {
		if o.phase == dropFinished {
			finished++
		} else {
			running++
		}
	}
	if running >= maxDrops {
		return nil, dropErr(http.StatusTooManyRequests, "%d drops are running: wait for one to finish, or cancel one in Activity", running)
	}
	kept := s.jobs[:0:0]
	for _, o := range s.jobs {
		if o.phase == dropFinished && finished >= keepDrops {
			finished--
			continue
		}
		kept = append(kept, o)
	}
	s.seq++
	now := time.Now()
	j := &dropJob{id: dropPrefix + strconv.FormatInt(s.seq, 10), drop: d, files: files, total: total, state: activity.Running, started: now, updated: now}
	j.ctx, j.cancel = context.WithCancelCause(s.ctx)
	j.ask = s.Askpass.Prepare(d.Host, "drop")
	s.jobs = append(kept, j)
	s.wg.Add(1)
	return j, nil
}

// dropPart is where the contents of file i are kept: never under a name
// the browser sent.
func dropPart(dir string, i int) string { return filepath.Join(dir, strconv.Itoa(i+1)) }

// receive saves the files in a new private folder, which it returns even
// when it fails.
func (s *Drops) receive(j *dropJob, body *dropBody, mr *multipart.Reader) (dir string, err error) {
	defer body.cancelReads(j.ctx)()
	if dir, err = os.MkdirTemp(s.base, "drop-"); err != nil { // 0700
		return "", err
	}
	for i, f := range j.files {
		p, err := mr.NextPart()
		if err != nil {
			return dir, badDrop(err)
		}
		if p.FormName() != "file" {
			return dir, dropErr(http.StatusBadRequest, "the field after drop must be file, once for each file")
		}
		out, err := os.OpenFile(dropPart(dir, i), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return dir, err
		}
		// One byte more than the file says it has: more than that is wrong.
		var readErr error
		n, err := io.Copy(out, io.LimitReader(readerFunc(func(b []byte) (int, error) {
			n, err := p.Read(b)
			if err != nil && err != io.EOF {
				readErr = err
			}
			s.move(j, int64(n))
			return n, err
		}), f.Size+1))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		switch {
		case readErr != nil:
			return dir, badDrop(readErr)
		case err != nil:
			return dir, dropErr(http.StatusInsufficientStorage, "keeping %s on this computer until it is sent: %w", f.Name, err)
		case n != f.Size:
			return dir, dropErr(http.StatusBadRequest, "%s is not the %d bytes it was when the drop started", f.Name, f.Size)
		}
	}
	switch _, err := mr.NextPart(); {
	case err == nil:
		return dir, dropErr(http.StatusBadRequest, "more files than the drop field names")
	case err != io.EOF:
		return dir, badDrop(err)
	}
	return dir, nil
}

func (s *Drops) move(j *dropJob, n int64) {
	s.mu.Lock()
	j.moved += n
	s.mu.Unlock()
}

func (s *Drops) setPhase(j *dropJob, p dropPhase) {
	s.mu.Lock()
	j.phase, j.moved, j.updated = p, 0, time.Now()
	s.mu.Unlock()
}

// send sends a received drop to its host.
func (s *Drops) send(j *dropJob, dir string) {
	s.setPhase(j, dropConnecting)
	_, err := dropSend{Drop: j.drop, Sizes: j.files, Dir: dir, SSH: s.SSH, Ask: j.ask,
		OnReady: func() { s.setPhase(j, dropSending) },
		OnSent: func(n int64) {
			s.mu.Lock()
			j.moved = n
			s.mu.Unlock()
		},
	}.run(j.ctx)
	s.finish(j, dir, err)
}

// finish removes the drop's temporary folder and ends it with err, or as
// done.
func (s *Drops) finish(j *dropJob, dir string, err error) {
	defer s.wg.Done()
	if dir != "" {
		if rerr := os.RemoveAll(dir); rerr != nil {
			s.log.Error("removing a drop's temporary folder", "dir", dir, "err", rerr)
		}
	}
	s.mu.Lock()
	allSent := j.phase == dropSending && j.moved == j.total
	switch {
	case err == nil:
		j.state, j.detail = activity.Done, fmt.Sprintf("%s sent to %s", j.drop.What(), j.drop.Where())
	case errors.Is(err, errDropCancelled), errors.Is(err, errDropStopping):
		j.state, j.detail = activity.Stopped, "Cancelled"
		if errors.Is(err, errDropStopping) {
			j.detail = "ferrybox stopped before it was done"
		}
		if allSent {
			j.detail += ", when everything had been sent: the files may be in " + j.drop.Where()
		}
	default:
		j.state, j.detail = activity.Failed, err.Error()
	}
	j.phase, j.updated = dropFinished, time.Now()
	state := j.state
	s.mu.Unlock()
	j.cancel(nil)
	// Not the files' names: a log is kept longer than a drop.
	log := s.log.With("drop", j.id, "host", j.drop.Host, "files", len(j.files), "bytes", j.total, "state", state)
	if state == activity.Failed {
		log.Warn("drop failed")
	} else {
		log.Info("drop ended")
	}
}

const dropPrefix = activity.KindDrop + ":"

// Activity implements activity.Source.
func (s *Drops) Activity() []activity.Item {
	s.mu.Lock()
	out := make([]activity.Item, 0, len(s.jobs))
	var ask []*AskpassRun // of the items that connect, by index
	for _, j := range s.jobs {
		what := j.drop.What()
		if len(j.files) == 1 {
			what = j.files[0].Name
		}
		it := activity.Item{ID: j.id, Kind: activity.KindDrop, Ref: j.drop.Host, Title: "Drop " + what + " on " + j.drop.Host,
			State: j.state, Detail: j.detail, Started: j.started, Updated: j.updated, Link: "/ssh/hosts/" + url.PathEscape(j.drop.Host)}
		if j.phase != dropFinished {
			it.Actions = []string{activity.Cancel}
		}
		var run *AskpassRun
		switch j.phase {
		case dropReceiving:
			it.Detail = "Uploading to ferrybox: " + progressText(j.moved, j.total)
		case dropConnecting:
			it.Detail, run = "Connecting", j.ask
		case dropSending:
			it.Detail = "Sending to " + j.drop.Where() + ": " + progressText(j.moved, j.total)
			if j.moved == j.total {
				it.Detail = "Putting the files in " + j.drop.Where()
			}
		}
		out, ask = append(out, it), append(ask, run)
	}
	s.mu.Unlock()
	for i, run := range ask { // takes the askpass lock
		if run.Waiting() {
			out[i].State, out[i].Detail = activity.Waiting, "ssh asked a question: answer it on Home or with "+cli.Command("prompts")
		}
	}
	return out
}

// Act implements activity.Source: cancel stops a running drop.
func (s *Drops) Act(_ context.Context, id, action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.id != id {
			continue
		}
		if action != activity.Cancel || j.phase == dropFinished {
			return fmt.Errorf("%w: %s", activity.ErrAction, action)
		}
		j.cancel(errDropCancelled)
		return nil
	}
	return fmt.Errorf("%w: %s", activity.ErrUnknown, id)
}

func progressText(n, total int64) string {
	if total == 0 {
		return "0 bytes"
	}
	return fmt.Sprintf("%s of %s (%d%%)", sizeText(min(n, total)), sizeText(total), min(n, total)*100/total)
}

// sizeText is a size as people read it: "812 bytes", "3.4 MB", "2 GB"
// (1024-based, as the dashboard's).
func sizeText(n int64) string {
	if n == 1 {
		return "1 byte"
	}
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	v, unit := float64(n)/1024, "KB"
	for _, u := range []string{"MB", "GB", "TB"} {
		if v < 1024 {
			break
		}
		v, unit = v/1024, u
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " " + unit
}
