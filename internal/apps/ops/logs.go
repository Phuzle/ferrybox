package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
)

const (
	maxStreams = 16       // logs open at once, all pages together
	logTail    = 200      // lines a new stream starts with
	resumeTail = 1000     // what a stream that comes back catches up on
	maxLine    = 16 << 10 // of one line; longer ones are cut
	batchLines = 200      // of one event
	// Hidden stands for a secret value of the environment in its log.
	Hidden = "[hidden]"
)

// Tests make these shorter.
var (
	logFlush = 200 * time.Millisecond
	logTick  = 5 * time.Second
	logWrite = 10 * time.Second
)

// LogLine is one line of a service's log, as Docker's page has it. Text is
// what a program wrote: data, never markup or instructions.
type LogLine struct {
	At     time.Time `json:"at,omitzero"`
	Stream string    `json:"stream"`
	Text   string    `json:"text"`
	Cut    bool      `json:"cut,omitempty"`
}

// LogEnd is the data of a stream's last event.
type LogEnd struct {
	Container *struct{} `json:"container"`
	Why       string    `json:"why,omitempty"`
}

// hider replaces the environment's secret values in log lines: an app that
// prints its own password does not show it on the page.
type hider struct{ r *strings.Replacer }

func (h hider) hide(s string) string {
	if h.r == nil {
		return s
	}
	return h.r.Replace(s)
}

// secretsOf builds a hider from the secret values of the environment now and
// of its live version. Values shorter than 4 characters are left: they would
// hide half of every line.
func (s *Service) secretsOf(ctx context.Context, e apps.Environment) (hider, error) {
	vars, rev, err := s.Record.Variables(ctx, e.ID)
	if err != nil {
		return hider{}, err
	}
	if !slices.ContainsFunc(vars, func(v apps.Variable) bool { return v.Secret }) && e.Current == 0 {
		return hider{}, nil
	}
	revs := []int{rev}
	if e.Current > 0 {
		if v, err := s.Record.Version(ctx, e.ID, e.Current); err == nil && v.Variables != rev {
			revs = append(revs, v.Variables)
		}
	}
	var values []string
	for _, r := range revs {
		secret, err := s.secretNames(ctx, e.ID, r)
		if err != nil {
			return hider{}, err
		}
		if len(secret) == 0 {
			continue
		}
		entries, err := s.Record.Values(ctx, e.ID, r)
		if err != nil {
			return hider{}, err
		}
		for _, v := range entries {
			if secret[v.Name] && len(v.Value) >= 4 {
				values = append(values, v.Value)
			}
		}
	}
	if len(values) == 0 {
		return hider{}, nil
	}
	// Longest first, so that a value inside another is not half hidden.
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, 2*len(values))
	for _, v := range slices.Compact(values) {
		pairs = append(pairs, v, Hidden)
	}
	return hider{strings.NewReplacer(pairs...)}, nil
}

// serveLogs sends a service's log as server-sent events, as Docker's log
// route does (internal/docker serveLogStream), so the page reads both alike:
//
//	start    {"name", "state"}
//	lines    [LogLine, …], with the last one's time as the event's id
//	end      LogEnd
//
// ?service= picks the service; ?since= (RFC 3339) or Last-Event-ID start
// later. The newest container of the service is read, running ones first.
func (s *Service) serveLogs(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	service := r.URL.Query().Get("service")
	if service == "" {
		return refuse(http.StatusBadRequest, "bad_request", "Say which service: ?service=")
	}
	tail, since := logTail, time.Time{}
	if v := r.URL.Query().Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return refuse(http.StatusBadRequest, "bad_request", "since is a time like 2026-12-29T10:00:00Z.")
		}
		since = t
	}
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return refuse(http.StatusBadRequest, "bad_request", "Last-Event-ID is the time of a line.")
		}
		tail, since = resumeTail, t
	}
	e, host, err := s.environment(r)
	if err != nil {
		return err
	}
	h, err := s.link(ctx, host)
	if err != nil {
		return err
	}
	cs, err := s.ofService(ctx, h, e, service)
	if err != nil {
		return err
	}
	slices.SortStableFunc(cs, func(a, b Owned) int { return b2i(a.State != "running") - b2i(b.State != "running") })
	c := cs[0]
	hide, err := s.secretsOf(ctx, e)
	if err != nil {
		return err
	}

	s.mu.Lock()
	full := s.streams >= maxStreams
	if !full {
		s.streams++
	}
	s.mu.Unlock()
	if full {
		return refuse(http.StatusTooManyRequests, "too_many", "%d logs are open already: close one first.", maxStreams)
	}
	defer func() { s.mu.Lock(); s.streams--; s.mu.Unlock() }()

	rc := http.NewResponseController(w)
	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Accel-Buffering", "no")
	hd.Set("X-Content-Type-Options", "nosniff")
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
		rc.SetWriteDeadline(time.Now().Add(logWrite))
		if _, err := io.WriteString(w, text+"\n\n"); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("retry: 2000\nevent: start", map[string]string{"name": c.Name, "state": c.State}) {
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines := make(chan LogLine, 4*batchLines)
	done := make(chan error, 1)
	go func() {
		pr, pw := io.Pipe()
		go func() { done <- readLines(ctx, pr, since, hide, lines) }()
		err := h.Stream(ctx, logArgv(c.Name, tail, since), pw)
		pw.CloseWithError(err)
	}()

	flush, check := time.NewTicker(logFlush), time.NewTicker(logTick)
	defer flush.Stop()
	defer check.Stop()
	var batch []LogLine
	put := func() bool {
		if len(batch) == 0 {
			return true
		}
		head := "event: lines"
		if at := batch[len(batch)-1].At; !at.IsZero() {
			head += "\nid: " + at.Format(time.RFC3339Nano)
		}
		ok := send(head, batch)
		batch = batch[:0]
		return ok
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-check.C:
			if !api.StillAuthorized(ctx) || !send(": ping", nil) {
				return nil
			}
		case l := <-lines:
			batch = append(batch, l)
			if len(batch) >= batchLines && !put() {
				return nil
			}
		case <-flush.C:
			if !put() {
				return nil
			}
		case err := <-done:
			for len(lines) > 0 {
				batch = append(batch, <-lines)
			}
			put()
			end := LogEnd{}
			if err != nil {
				end.Why = "The log ended: the host stopped answering."
			}
			send("event: end", end)
			return nil
		}
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// logArgv reads a container's log with its times, stderr with stdout. The
// shell only joins the two streams: every value is an argument of its own.
func logArgv(name string, tail int, since time.Time) []string {
	at := ""
	if !since.IsZero() {
		at = since.UTC().Format(time.RFC3339Nano)
	}
	return []string{"sh", "-c", `exec docker logs --follow --timestamps --tail "$1" ${2:+--since "$2"} -- "$3" 2>&1`,
		"sh", strconv.Itoa(tail), at, name}
}

// readLines reads `docker logs --timestamps` into lines: each starts with
// its time. Lines at or before since were seen.
func readLines(ctx context.Context, r io.Reader, since time.Time, hide hider, out chan<- LogLine) error {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		raw, err := readLine(br)
		if len(raw) > 0 {
			l := parseLine(raw, hide)
			if since.IsZero() || l.At.IsZero() || l.At.After(since) {
				select {
				case out <- l:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// keepLine is what is kept of a long line before secrets are hidden and it is
// cut to maxLine: a secret that crosses maxLine is still found.
const keepLine = maxLine + 4<<10

// readLine reads one line, of at most keepLine bytes kept (the rest is read
// and dropped).
func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		if len(line) < keepLine {
			line = append(line, part[:min(len(part), keepLine-len(line))]...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, err
	}
}

func parseLine(raw []byte, hide hider) LogLine {
	s := strings.TrimRight(string(raw), "\r\n")
	l := LogLine{Stream: "stdout"}
	if t, rest, ok := strings.Cut(s, " "); ok {
		if at, err := time.Parse(time.RFC3339Nano, t); err == nil {
			l.At, s = at, rest
		}
	}
	s = hide.hide(s)
	if len(s) > maxLine {
		s, l.Cut = s[:maxLine], true
		for len(s) > 0 && !utf8.RuneStart(s[len(s)-1]) {
			s = s[:len(s)-1]
		}
	}
	l.Text = strings.ToValidUTF8(s, "\uFFFD")
	return l
}
