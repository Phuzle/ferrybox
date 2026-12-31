package ops

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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

// Hider hides an environment's secret values in log text: an app that
// prints its own password does not show it on a page. One for the live logs
// here and the deployment logs (HiderFor). The zero Hider hides nothing.
type Hider struct{ r *strings.Replacer }

// Hide gives s with every secret value, in each form that forms finds,
// replaced by Hidden. Give it whole lines: a value split between two calls
// is not found.
func (h Hider) Hide(s string) string {
	if h.r == nil {
		return s
	}
	return h.r.Replace(s)
}

// Secrets is what HiderFor reads; *apps.Store is one.
type Secrets interface {
	Variables(ctx context.Context, environment int64) ([]apps.Variable, int, error)
	Version(ctx context.Context, environment int64, number int) (apps.Version, error)
	VariableHistory(ctx context.Context, environment int64) ([]apps.VariableRevision, error)
	Values(ctx context.Context, environment int64, revision int) ([]apps.EnvEntry, error)
}

// HiderFor gives the Hider of an environment's logs: the secret values of
// its variables now, of its live version and of each version named (the
// one whose log is read; a deployment's from and to). Any revision or
// version it can't read is an error: show the log then not at all, rather
// than without hiding.
func HiderFor(ctx context.Context, rec Secrets, e apps.Environment, versions ...int) (Hider, error) {
	_, rev, err := rec.Variables(ctx, e.ID)
	if err != nil {
		return Hider{}, err
	}
	revs := []int{rev}
	for _, n := range append([]int{e.Current}, versions...) {
		if n <= 0 {
			continue
		}
		v, err := rec.Version(ctx, e.ID, n)
		if err != nil {
			return Hider{}, err
		}
		if !slices.Contains(revs, v.Variables) {
			revs = append(revs, v.Variables)
		}
	}
	hist, err := rec.VariableHistory(ctx, e.ID)
	if err != nil {
		return Hider{}, err
	}
	var values []string
	for _, r := range revs {
		secret := map[string]bool{}
		for n, sec := range at(hist, r) {
			if sec {
				secret[n] = true
			}
		}
		if len(secret) == 0 {
			continue
		}
		entries, err := rec.Values(ctx, e.ID, r)
		if err != nil {
			return Hider{}, err
		}
		for _, v := range entries {
			if secret[v.Name] {
				values = append(values, forms(v.Value)...)
			}
		}
	}
	return newHider(values), nil
}

// forms are the ways a secret value can show in a log line: the value, the
// value without its line end, each line of a value of several lines, and
// the value as JSON writes it. Forms under 4 characters are left out: they
// would hide parts of every line. Base64 and other encodings are not found
// (the guide says so).
func forms(v string) []string {
	cands := []string{v, strings.TrimRight(v, "\r\n")}
	if strings.ContainsAny(v, "\r\n") {
		for _, l := range strings.Split(v, "\n") {
			cands = append(cands, strings.TrimRight(l, "\r"))
		}
	}
	for _, c := range slices.Clone(cands) {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false) // as most programs write JSON
		enc.Encode(c)
		j := strings.TrimSpace(b.String())
		cands = append(cands, j[1:len(j)-1])
	}
	var out []string
	for _, c := range cands {
		if len(c) >= 4 && !strings.ContainsAny(c, "\n") {
			out = append(out, c)
		}
	}
	return out
}

func newHider(values []string) Hider {
	if len(values) == 0 {
		return Hider{}
	}
	// Longest first, so that a value inside another is not half hidden.
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	values = slices.Compact(values)
	pairs := make([]string, 0, 2*len(values))
	for _, v := range values {
		pairs = append(pairs, v, Hidden)
	}
	return Hider{strings.NewReplacer(pairs...)}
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
	hide, err := HiderFor(ctx, s.Record, e, c.Version)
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
	pr, pw := io.Pipe()
	go func() {
		// A reader that stops closes the pipe, so Stream's next write
		// fails instead of waiting for ever.
		err := readLines(ctx, pr, since, hide, lines)
		pr.CloseWithError(errStopped)
		done <- err
	}()
	go func() { pw.CloseWithError(h.Stream(ctx, logArgv(c.ID, tail, since), pw)) }()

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
		case <-s.closing:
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

var errStopped = errors.New("the log was closed")

// heartbeat is how often the host writes an empty line while a log is open:
// the reader drops it (Docker's lines all start with a time). When the login
// is gone, the write fails and docker logs is stopped, so a quiet
// container's log does not stay open on the host.
const heartbeat = "2"

// logScript follows a container's log with its times, stderr with stdout,
// until it ends or the login goes. Every value is an argument of its own.
const logScript = `docker logs --follow --timestamps --tail "$1" ${2:+--since "$2"} -- "$3" 2>&1 &
p=$!
( trap '' PIPE; while kill -0 "$p" 2>/dev/null; do sleep "$4"; printf '\n' || { kill "$p" 2>/dev/null; exit 0; }; done ) &
w=$!
wait "$p"; s=$?
kill "$w" 2>/dev/null
exit "$s"`

// logArgv reads the log of the container id.
func logArgv(id string, tail int, since time.Time) []string {
	at := ""
	if !since.IsZero() {
		at = since.UTC().Format(time.RFC3339Nano)
	}
	return []string{"sh", "-c", logScript, "sh", strconv.Itoa(tail), at, id, heartbeat}
}

// readLines reads `docker logs --timestamps` into lines: each starts with
// its time. Lines at or before since were seen.
func readLines(ctx context.Context, r io.Reader, since time.Time, hide Hider, out chan<- LogLine) error {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		raw, err := readLine(br)
		if len(raw) > 0 && strings.TrimRight(string(raw), "\r\n") != "" { // not a heartbeat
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

func parseLine(raw []byte, hide Hider) LogLine {
	s := strings.TrimRight(string(raw), "\r\n")
	l := LogLine{Stream: "stdout"}
	if t, rest, ok := strings.Cut(s, " "); ok {
		if at, err := time.Parse(time.RFC3339Nano, t); err == nil {
			l.At, s = at, rest
		}
	}
	s = hide.Hide(s)
	if len(s) > maxLine {
		s, l.Cut = s[:maxLine], true
		for len(s) > 0 && !utf8.RuneStart(s[len(s)-1]) {
			s = s[:len(s)-1]
		}
	}
	l.Text = strings.ToValidUTF8(s, "\uFFFD")
	return l
}
