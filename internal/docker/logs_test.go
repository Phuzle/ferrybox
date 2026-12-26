package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

const at = "2026-12-26T10:00:00.000000001Z "

func keep(s string) string { return s }

func readAll(t *testing.T, r io.Reader, tty bool, hide func(string) string) []string {
	t.Helper()
	var out []string
	if err := readLog(r, tty, hide, func(l LogLine) error {
		s := l.Stream + "|" + l.Text
		if l.Cut {
			s += "|cut"
		}
		out = append(out, s)
		return nil
	}); err != nil {
		t.Error(err)
	}
	return out
}

func TestReadLog(t *testing.T) {
	var log []byte
	for _, f := range [][]byte{logFrame(1, at+"one\n"), logFrame(2, at+"half "), logFrame(1, at+"two\n"), logFrame(2, "a line\n"), logFrame(1, ""), logFrame(1, at+"\n"), logFrame(1, at+"no end")} {
		log = append(log, f...)
	}
	want := []string{"stdout|one", "stdout|two", "stderr|half a line", "stdout|", "stdout|no end"}
	same(t, "whole", readAll(t, bytes.NewReader(log), false, keep), want)
	// Whatever the reads are cut into.
	same(t, "bytes", readAll(t, iotest.OneByteReader(bytes.NewReader(log)), false, keep), want)
	same(t, "halves", readAll(t, iotest.HalfReader(bytes.NewReader(log)), false, keep), want)
	same(t, "end with data", readAll(t, iotest.DataErrReader(bytes.NewReader(log)), false, keep), want)

	same(t, "terminal", readAll(t, iotest.OneByteReader(strings.NewReader(at+"10%\r20%\r\n"+at+"\x1b[32mok\x1b[0m\r\n")), true, keep),
		[]string{"stdout|10% 20%", "stdout|ok"})

	none := func(LogLine) error { return nil }
	if err := readLog(bytes.NewReader(logFrame(3, "the driver broke")), false, keep, none); err == nil || err.Error() != "the driver broke" {
		t.Errorf("Docker's own error: %v", err)
	}
	if err := readLog(strings.NewReader("just some text"), false, keep, none); err == nil {
		t.Error("text without frames was taken")
	}
	huge := make([]byte, 8)
	huge[0] = 1
	binary.BigEndian.PutUint32(huge[4:], 1<<32-1)
	if err := readLog(io.MultiReader(bytes.NewReader(huge), strings.NewReader("x")), false, keep, none); err != io.ErrUnexpectedEOF {
		t.Errorf("cut off: %v", err)
	}
}

func TestReadLogLines(t *testing.T) {
	// A line without an end takes no more memory than one that is shown.
	got := readAll(t, io.MultiReader(strings.NewReader(at), io.LimitReader(endless('x'), 5<<20), strings.NewReader("\n"+at+"next\n")), true, keep)
	same(t, "long", got, []string{"stdout|" + strings.Repeat("x", maxLine) + "|cut", "stdout|next"})

	// A secret on the edge is not cut in two and then missed.
	hide := func(s string) string { return strings.ReplaceAll(s, "secret-0123456789", "[hidden]") }
	got = readAll(t, strings.NewReader(at+strings.Repeat("x", maxLine-6)+"secret-0123456789\n"), true, hide)
	if strings.Contains(got[0], "secret") {
		t.Error("half a secret is shown")
	}
	// Nor is one with colours in it.
	same(t, "colours", readAll(t, strings.NewReader("sec\x1b[1mret-0123456789\n"), true, hide), []string{"stdout|[hidden]"})
	same(t, "a key", readAll(t, strings.NewReader("a\n-----BEGIN RSA PRIVATE KEY-----\nMIIE\nabcd\n-----END RSA PRIVATE KEY-----\nb\n"), true, keep),
		[]string{"stdout|a", "stdout|[hidden: a private key]", "stdout|[hidden]", "stdout|[hidden]", "stdout|[hidden]", "stdout|b"})
}

type endless byte

func (e endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(e)
	}
	return len(p), nil
}

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttext":                    "plain\ttext",
		"\x1b[1;31mred\x1b[0m":           "red",
		"\x1b]0;a title\x07rest":         "rest",
		"\x1b]8;;http://x\x1b\\link":     "link",
		"\x1b]0;never ends, so shown":    "0;never ends, so shown",
		"\x1bcreset":                     "reset",
		"a\x00b\x07":                     `a\x00b\x07`,
		"\u202egnp.exe":                  `\u202egnp.exe`,
		"\u009b31mred":                   `\x9b31mred`,
		"bad \xff byte":                  "bad \uFFFD byte",
		"é 世界 👩\u200d🚀":                  "é 世界 👩\u200d🚀",
		"<script>alert(1)</script> & so": "<script>alert(1)</script> & so",
	} {
		if got := cleanText(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestLogs(t *testing.T) {
	g := newCtlRig(t)
	g.docker.box[webID].log = append(logFrame(1, at+"password=hunter2\n"), logFrame(2, at+"oh\n")...)
	var l Logs
	g.ask(g.page, "GET", boxes+"web/logs?tail=50&since=2026-12-26T09:00:00.5Z", "", 200, &l)
	if len(l.Lines) != 2 || l.Lines[0].Text != "password=[hidden]" || l.Lines[1].Stream != "stderr" || l.Lines[0].At.Nanosecond() != 1 || l.Name != "web" {
		t.Errorf("%+v", l)
	}
	if last := g.docker.asks[len(g.docker.asks)-1]; last != "GET /containers/"+webID+"/logs?since=1798275600.500000000&stderr=1&stdout=1&tail=50&timestamps=1" {
		t.Error(last)
	}
	for _, q := range []string{"tail=-1", "tail=all", "tail=5001", "since=yesterday", "since=-5m"} {
		g.refused(g.page, "GET", boxes+"web/logs?"+q, "", 400, "bad_request")
	}
	// The newest lines are kept when all are too much.
	var log []byte
	for i := range 700 {
		log = append(log, logFrame(1, fmt.Sprintf("%s%d %s\n", at, i, strings.Repeat("x", maxLine)))...)
	}
	g.docker.box[webID].log = log
	g.ask(g.page, "GET", boxes+"web/logs", "", 200, &l)
	if n := len(l.Lines); n+l.Skipped != 700 || l.Skipped == 0 || !strings.HasPrefix(l.Lines[n-1].Text, "699 ") {
		t.Errorf("%d lines, %d skipped", n, l.Skipped)
	}
}

// logEvents reads a stream: "name data" for each event.
func logEvents(t *testing.T, h http.Handler, path string, header ...string) (<-chan string, func()) {
	t.Helper()
	srv := httptest.NewServer(h)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	if len(header) > 0 {
		req.Header.Set(header[0], header[1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); res.Body.Close(); srv.Close() })
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("%s %s %s", res.Status, ct, b)
	}
	out := make(chan string, 1000)
	go func() {
		defer close(out)
		in := bufio.NewScanner(res.Body)
		in.Buffer(nil, 8<<20)
		name := ""
		for in.Scan() {
			if v, ok := strings.CutPrefix(in.Text(), "event: "); ok {
				name = v
			}
			if v, ok := strings.CutPrefix(in.Text(), "data: "); ok {
				out <- name + " " + v
			}
		}
	}()
	return out, cancel
}

func nextEvent(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			return "closed"
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event came")
		return ""
	}
}

func TestLogStream(t *testing.T) {
	g := newCtlRig(t)
	more := make(chan string)
	g.docker.over["GET /containers/"+webID+"/logs"] = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") != "1" {
			t.Error("it does not follow")
		}
		for s := range more {
			w.Write(logFrame(1, s))
			w.(http.Flusher).Flush()
		}
	}
	ch, _ := logEvents(t, g.page, boxes+"web/logs/stream")
	same(t, "start", nextEvent(t, ch), `start {"name":"web","state":"running"}`)
	more <- at + "<b>hunter2</b>\n"
	same(t, "line", nextEvent(t, ch), `lines [{"at":"2026-12-26T10:00:00.000000001Z","stream":"stdout","text":"\u003cb\u003e[hidden]\u003c/b\u003e"}]`)
	g.docker.mu.Lock()
	g.docker.box[webID].status, g.docker.box[webID].exit = "exited", 1
	g.docker.mu.Unlock()
	close(more)
	if e := nextEvent(t, ch); !strings.HasPrefix(e, `end {"container":{"id":"aaaa`) || !strings.Contains(e, `"state":"stopped"`) || !strings.Contains(e, `"exit":1`) {
		t.Error(e)
	}
	same(t, "after it", nextEvent(t, ch), "closed")
}

// A container that starts again has its log go on, and no line comes twice.
func TestLogStreamGoesOn(t *testing.T) {
	g := newCtlRig(t)
	second := func(n int) string { return time.Date(2026, 12, 26, 10, 0, n, 0, time.UTC).Format(time.RFC3339Nano) }
	n := 0
	g.docker.over["GET /containers/"+webID+"/logs"] = func(w http.ResponseWriter, r *http.Request) {
		if n++; n == 2 && !strings.HasPrefix(r.URL.Query().Get("since"), "1798279202.") {
			t.Error("since", r.URL.Query())
		}
		for i := range n + 2 {
			w.Write(logFrame(1, fmt.Sprintf("%s line %d\n", second(i), i)))
		}
		if n == 2 {
			g.docker.mu.Lock()
			g.docker.box[webID].status = "exited"
			g.docker.mu.Unlock()
		}
	}
	ch, _ := logEvents(t, g.page, boxes+"web/logs/stream", "Last-Event-ID", second(0))
	var got []string
	for {
		e := nextEvent(t, ch)
		if data, ok := strings.CutPrefix(e, "lines "); ok {
			var lines []LogLine
			json.Unmarshal([]byte(data), &lines)
			for _, l := range lines {
				got = append(got, l.Text)
			}
		}
		if strings.HasPrefix(e, "end") || e == "closed" {
			break
		}
	}
	same(t, "lines", got, []string{"line 1", "line 2", "line 3"})
}

func TestLogStreamIsBounded(t *testing.T) {
	g := newCtlRig(t)
	old, oldTick := logBehind, logTick
	logBehind = 30 * time.Millisecond
	t.Cleanup(func() { logBehind, logTick = old, oldTick })
	g.docker.over["GET /containers/"+webID+"/logs"] = func(w http.ResponseWriter, r *http.Request) {
		for r.Context().Err() == nil {
			if _, err := w.Write(bytes.Repeat(logFrame(1, time.Now().UTC().Format(time.RFC3339Nano)+" y\n"), 100)); err != nil {
				return
			}
		}
	}
	ch, stop := logEvents(t, g.page, boxes+"web/logs/stream")
	for {
		e := nextEvent(t, ch)
		if e == "skipped {}" {
			break
		}
		if n := strings.Count(e, `"text"`); n > batchLines {
			t.Fatalf("%d lines at once", n)
		}
	}
	stop()
	for range ch {
	}
	for i := 0; ; i++ {
		g.Control.mu.Lock()
		n := g.streams
		g.Control.mu.Unlock()
		if n == 0 {
			break
		}
		if i > 500 {
			t.Fatal("the stream still runs")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLogStreamStops(t *testing.T) {
	g := newCtlRig(t)
	old := logTick
	logTick = 20 * time.Millisecond
	t.Cleanup(func() { logTick = old })
	g.docker.over["GET /containers/"+webID+"/logs"] = func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	// The session is over.
	signedIn := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.page.ServeHTTP(w, r.WithContext(api.WithStillAuthorized(r.Context(), func(context.Context) bool {
			select {
			case <-signedIn:
				return false
			default:
				return true
			}
		})))
	})
	ch, _ := logEvents(t, h, boxes+"web/logs/stream")
	nextEvent(t, ch)
	close(signedIn)
	same(t, "signed out", nextEvent(t, ch), "closed")
	// ferrybox stops.
	ch, _ = logEvents(t, g.page, boxes+"web/logs/stream")
	nextEvent(t, ch)
	close(g.closing)
	same(t, "stopping", nextEvent(t, ch), "closed")
}
