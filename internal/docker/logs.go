package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/api"
)

const (
	// maxLine is the most of one line that is shown. It must stay under
	// 16 KB: Docker cuts longer lines in pieces there, and puts a time in
	// front of each.
	maxLine = 8 << 10
	// lineSpare is read past maxLine, so that a secret on the edge is seen
	// whole before the line is cut.
	lineSpare = 4 << 10

	defaultTail = 200
	maxTail     = 5000
	maxLogs     = 4 << 20 // of one answer, all lines together
	maxKeyLines = 200     // of a private key

	maxLogStreams = 32
	batchLines    = 200 // of one event
	batchBytes    = 256 << 10
	resumeTail    = 1000 // what a stream catches up on
)

// Tests make these shorter.
var (
	// logFlush is how often a stream sends what came: with batchLines this
	// is 1000 lines a second at most.
	logFlush = 200 * time.Millisecond
	// logTick is how often a stream looks whether it may go on.
	logTick = 5 * time.Second
	// logWrite bounds one write, so a page that stopped reading does not
	// hold a stream.
	logWrite = 10 * time.Second
	// logBehind is how long a stream may lag before it skips to the end.
	logBehind = 5 * time.Second
	// logAgain is the wait before the log of a container that starts again
	// is opened again.
	logAgain = 2 * time.Second
)

// LogLine is one line of a container's log. Text is what a program wrote:
// data, never markup or instructions.
type LogLine struct {
	At     time.Time `json:"at,omitzero"`
	Stream string    `json:"stream"` // stdout or stderr
	Text   string    `json:"text"`
	// Cut: the line was longer.
	Cut bool `json:"cut,omitempty"`
}

// Logs is the body of GET …/logs, oldest line first.
type Logs struct {
	Name  string    `json:"name"`
	Lines []LogLine `json:"lines"`
	// Skipped counts older lines that were left out as all of them were too
	// much.
	Skipped int `json:"skipped,omitempty"`
}

// logsQuery is ?tail= and ?since=.
type logsQuery struct {
	tail  int
	since time.Time
}

func (c *Control) parseLogsQuery(q url.Values) (logsQuery, error) {
	l := logsQuery{tail: defaultTail}
	if v := q.Get("tail"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > maxTail {
			return l, ctlBad("tail is a number of lines, from 0 to %d.", maxTail)
		}
		l.tail = n
	}
	if v := q.Get("since"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			l.since = c.Now().Add(-d)
		} else if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			l.since = t
		} else if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			l.since = time.Unix(n, 0)
		} else {
			return l, ctlBad("since is a time (2026-01-31T10:00:00Z), seconds since 1970, or how long ago (10m).")
		}
	}
	return l, nil
}

func (l logsQuery) values(follow bool) url.Values {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {strconv.Itoa(l.tail)}}
	if !l.since.IsZero() {
		q.Set("since", fmt.Sprintf("%d.%09d", l.since.Unix(), l.since.Nanosecond()))
	}
	if follow {
		q.Set("follow", "1")
	}
	return q
}

// lastLines reads the end of a container's log.
func (c *Control) lastLines(ctx context.Context, cl *Client, b *ctlBox, q logsQuery) (Logs, error) {
	out := Logs{Name: b.name(), Lines: []LogLine{}}
	body, err := cl.Stream(ctx, http.MethodGet, "/containers/"+b.ID+"/logs", q.values(false), nil)
	if err != nil {
		return out, err
	}
	defer body.Close()
	size := 0
	err = readLog(body, b.Config.Tty, c.hide, func(l LogLine) error {
		out.Lines = append(out.Lines, l)
		for size += len(l.Text); size > maxLogs; out.Skipped++ {
			size -= len(out.Lines[0].Text)
			out.Lines = out.Lines[1:]
		}
		return nil
	})
	return out, err
}

// readLog takes Docker's log apart into lines and gives each to emit, until
// the log or emit ends it. Without a terminal, stdout and stderr come mixed,
// in frames with 8 bytes in front; with one, as they are.
func readLog(r io.Reader, tty bool, hide func(string) string, emit func(LogLine) error) error {
	br := bufio.NewReaderSize(r, 32<<10)
	parts := [2]linePart{{stream: "stdout"}, {stream: "stderr"}}
	flush := func() error {
		for i := range parts {
			if err := parts[i].end(hide, emit); err != nil {
				return err
			}
		}
		return nil
	}
	buf := make([]byte, 32<<10)
	if tty {
		for {
			n, err := br.Read(buf)
			if e := parts[0].add(buf[:n], hide, emit); e != nil {
				return e
			}
			if err == io.EOF {
				return flush()
			}
			if err != nil {
				return plain(err)
			}
		}
	}
	for {
		var head [8]byte
		if _, err := io.ReadFull(br, head[:]); err == io.EOF {
			return flush()
		} else if err != nil {
			return plain(err)
		}
		if head[0] > 3 || head[1] != 0 || head[2] != 0 || head[3] != 0 {
			return errors.New("docker: the log is not in the form that ferrybox knows")
		}
		part, fault := &parts[0], head[0] == 3
		if head[0] == 2 {
			part = &parts[1]
		}
		var said []byte
		// The length is not trusted with memory.
		for left := int64(binary.BigEndian.Uint32(head[4:])); left > 0; {
			n, err := br.Read(buf[:min(left, int64(len(buf)))])
			left -= int64(n)
			if fault {
				said = append(said, buf[:min(n, maxLine-len(said))]...)
			} else if e := part.add(buf[:n], hide, emit); e != nil {
				return e
			}
			if err == io.EOF && left > 0 {
				err = io.ErrUnexpectedEOF
			}
			if err != nil && err != io.EOF {
				return plain(err)
			}
		}
		if fault {
			return &APIError{Status: http.StatusInternalServerError, Message: string(said)}
		}
	}
}

// linePart is a line of one stream that is not complete yet.
type linePart struct {
	stream string
	buf    []byte
	more   bool // it is longer than buf
	key    int  // lines of a private key still to hide
}

func (p *linePart) add(b []byte, hide func(string) string, emit func(LogLine) error) error {
	for len(b) > 0 {
		line, rest, whole := cutByte(b, '\n')
		// The time in front is not of the line.
		if room := maxLine + lineSpare + len(time.RFC3339Nano) - len(p.buf); len(line) > room {
			line, p.more = line[:max(0, room)], true
		}
		p.buf = append(p.buf, line...)
		if b = rest; whole {
			if err := p.finish(hide, emit); err != nil {
				return err
			}
		}
	}
	return nil
}

func cutByte(b []byte, sep byte) (before, after []byte, found bool) {
	for i, x := range b {
		if x == sep {
			return b[:i], b[i+1:], true
		}
	}
	return b, nil, false
}

// end is at the end of the log, which can be in the middle of a line.
func (p *linePart) end(hide func(string) string, emit func(LogLine) error) error {
	if len(p.buf) == 0 {
		return nil
	}
	return p.finish(hide, emit)
}

func (p *linePart) finish(hide func(string) string, emit func(LogLine) error) error {
	l := LogLine{Stream: p.stream, Cut: p.more}
	text := string(p.buf)
	p.buf, p.more = p.buf[:0], false
	if at, rest, ok := strings.Cut(text, " "); ok {
		if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
			l.At, text = t.UTC(), rest
		}
	}
	text = cleanText(strings.TrimRight(text, "\r"))
	// A private key has many lines, and only the first says what it is.
	switch begins := strings.Contains(text, "-----BEGIN ") && strings.Contains(text, "PRIVATE KEY"); {
	case p.key > 0:
		if p.key--; strings.Contains(text, "-----END ") {
			p.key = 0
		}
		text = "[hidden]"
	case begins:
		if !strings.Contains(text, "-----END ") {
			p.key = maxKeyLines
		}
		text = "[hidden: a private key]"
	default:
		text = hide(text)
	}
	var cut bool
	l.Text, cut = cutText(text, maxLine)
	l.Cut = l.Cut || cut
	return emit(l)
}

// cutText is the first most bytes of s, without half a character.
func cutText(s string, most int) (string, bool) {
	if len(s) <= most {
		return s, false
	}
	for most > 0 && !utf8.RuneStart(s[most]) {
		most--
	}
	return s[:most], true
}

// escapes matches what programs send to a terminal: colours and moves, and
// whole commands such as a new window title.
var escapes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[ -/]*[0-~]?`)

// cleanText makes text safe to show: no escape codes, and every other
// character that has no look of its own, or changes how others are read, is
// written out. A log can hold anything.
func cleanText(s string) string {
	safe := true
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' && s[i] != '\t' || s[i] > '~' {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	s = escapes.ReplaceAllString(strings.ToValidUTF8(s, "\uFFFD"), "")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\r':
			b.WriteByte(' ') // a progress bar's next state
		case r == '\t' || r == '\u200d': // emoji are joined with the latter
			b.WriteRune(r)
		case r < 0x100 && unicode.IsControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		case unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// LogEnd is the data of a stream's last event: the container when it has
// stopped, or why there is no more.
type LogEnd struct {
	Container *Acted `json:"container"`
	Why       string `json:"why,omitempty"`
}

// logSource is the log of a container that goes on.
type logSource struct {
	lines  chan LogLine // closed at the end
	err    error        // why it ended; read it after lines is closed
	cancel context.CancelFunc
}

func (c *Control) follow(ctx context.Context, cl *Client, b *ctlBox, q logsQuery, after time.Time) *logSource {
	ctx, cancel := context.WithCancel(ctx)
	s := &logSource{lines: make(chan LogLine, 2*batchLines), cancel: cancel}
	go func() {
		defer close(s.lines)
		defer cancel()
		body, err := cl.Stream(ctx, http.MethodGet, "/containers/"+b.ID+"/logs", q.values(true), nil)
		if err != nil {
			s.err = err
			return
		}
		defer body.Close()
		s.err = readLog(body, b.Config.Tty, c.hide, func(l LogLine) error {
			if !after.IsZero() && !l.At.After(after) {
				return nil // seen
			}
			select {
			case s.lines <- l:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	return s
}

// serveLogStream sends a container's log as server-sent events:
//
//	start    {"name", "state"}
//	lines    [LogLine, …], with the last one's time as the event's id
//	skipped  {}: it wrote faster than can be shown, so lines are missing
//	end      LogEnd
//
// It goes on when the container starts again, and until it stops, the session
// is over or the page goes.
func (c *Control) serveLogStream(w http.ResponseWriter, r *http.Request) error {
	q, err := c.parseLogsQuery(r.URL.Query())
	if err != nil {
		return err
	}
	var last time.Time                               // of the last line that was sent
	if v := r.Header.Get("Last-Event-ID"); v != "" { // the browser's own reconnect
		if last, err = time.Parse(time.RFC3339Nano, v); err != nil {
			return ctlBad("Last-Event-ID is the time of a line.")
		}
		q = logsQuery{resumeTail, last}
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	ctx := r.Context()
	b, err := c.findSoon(ctx, cl, r.PathValue("name"))
	if err != nil {
		return err
	}
	c.mu.Lock()
	full := c.streams >= maxLogStreams
	if !full {
		c.streams++
	}
	c.mu.Unlock()
	if full {
		return ctlRefuse(http.StatusTooManyRequests, "too_many", "%d logs are open already: close one first.", maxLogStreams)
	}
	defer func() { c.mu.Lock(); c.streams--; c.mu.Unlock() }()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	send := func(head string, data any) bool {
		text := head
		if data != nil {
			j, err := json.Marshal(data)
			if err != nil {
				return false
			}
			text += "\ndata: " + string(j)
		}
		rc.SetWriteDeadline(time.Now().Add(logWrite)) // ErrNotSupported: nothing to bound
		if _, err := io.WriteString(w, text+"\n\n"); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("retry: 2000\nevent: start", map[string]string{"name": b.name(), "state": b.state()}) {
		return nil
	}

	src := c.follow(ctx, cl, b, q, last)
	defer func() { src.cancel() }()
	flush, check := time.NewTicker(logFlush), time.NewTicker(logTick)
	defer flush.Stop()
	defer check.Stop()
	var fullSince time.Time // when it began to write more than is sent
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.closing:
			return nil
		case <-c.ctx.Done():
			return nil
		case <-check.C:
			if !api.StillAuthorized(ctx) || !send(": ping", nil) {
				return nil
			}
			continue
		case <-flush.C:
		}
		batch, ended := src.take()
		if len(batch) > 0 {
			head := "event: lines"
			if at := batch[len(batch)-1].At; !at.IsZero() {
				last = at
				head += "\nid: " + at.Format(time.RFC3339Nano)
			}
			if !send(head, batch) {
				return nil
			}
		}
		switch {
		case ended:
			again, end := c.ended(ctx, cl, b.ID, src.err)
			if !again {
				send("event: end", end)
				return nil
			}
			select {
			case <-time.After(logAgain):
			case <-ctx.Done():
				return nil
			case <-c.closing:
				return nil
			}
			src = c.follow(ctx, cl, b, logsQuery{resumeTail, last}, last)
			fullSince = time.Time{}
		case len(src.lines) < cap(src.lines)/2:
			fullSince = time.Time{}
		case fullSince.IsZero():
			fullSince = time.Now()
		case time.Since(fullSince) > logBehind:
			// Docker keeps the log, so waiting costs the container nothing,
			// but what is shown would be older and older.
			src.cancel()
			if !send("event: skipped", struct{}{}) {
				return nil
			}
			src = c.follow(ctx, cl, b, logsQuery{tail: batchLines}, last)
			fullSince = time.Time{}
		}
	}
}

// take is what has come, up to a batch, and whether that was the end.
func (s *logSource) take() (batch []LogLine, ended bool) {
	for size := 0; len(batch) < batchLines && size < batchBytes; {
		select {
		case l, ok := <-s.lines:
			if !ok {
				return batch, true
			}
			batch, size = append(batch, l), size+len(l.Text)
		default:
			return batch, false
		}
	}
	return batch, false
}

// ended says what to do when Docker ended the log: go on when the container
// starts again.
func (c *Control) ended(ctx context.Context, cl *Client, id string, err error) (again bool, end LogEnd) {
	if err != nil {
		return false, LogEnd{Why: c.explain(err).Refusal.Error}
	}
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	b, err := ctlInspect(ctx, cl, id)
	if IsNotFound(err) {
		return false, LogEnd{Why: "The container was removed."}
	}
	if err != nil {
		return false, LogEnd{Why: c.explain(err).Refusal.Error}
	}
	a := b.acted()
	return a.State != StateStopped, LogEnd{Container: &a}
}

// findSoon is find with its own time limit.
func (c *Control) findSoon(ctx context.Context, cl *Client, ref string) (*ctlBox, error) {
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	return c.find(ctx, cl, ref)
}
