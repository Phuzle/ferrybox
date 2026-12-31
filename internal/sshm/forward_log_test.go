package sshm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/notify"
)

func TestForwardLogStore(t *testing.T) {
	ctx := context.Background()
	d := testDB(t)
	st := NewForwardStore(d.DB)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return now }
	f, err := st.Add(ctx, mustParse(t, "web", "L", "8080:localhost:80"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.Add(ctx, mustParse(t, "web", "L", "8081:localhost:80"))
	if err != nil {
		t.Fatal(err)
	}

	// Secrets are hidden, control characters dropped, long lines cut; an
	// empty line is not kept.
	key := "ASIA" + strings.Repeat("Q", 16)
	l, err := st.AddLog(ctx, f.ID, LogStderr, "\x1b[31mX-Amz-Security-Token=IQoJsecret "+key+" refused\x1b[0m\r")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(l.Text, "IQoJsecret") || strings.Contains(l.Text, key) || strings.ContainsAny(l.Text, "\x1b\r") || !strings.Contains(l.Text, "refused") {
		t.Errorf("kept %q", l.Text)
	}
	if l.At != "2026-12-20T10:00:00.000Z" || l.ID == 0 {
		t.Errorf("line %+v", l)
	}
	long, _ := st.AddLog(ctx, f.ID, LogStdout, strings.Repeat("é", logLineMax))
	if len(long.Text) > logLineMax+len("…") || !strings.HasSuffix(long.Text, "…") || !strings.HasPrefix(long.Text, "éé") {
		t.Errorf("long line: %d bytes", len(long.Text))
	}
	if e, _ := st.AddLog(ctx, f.ID, LogStderr, " \t "); e.ID != 0 {
		t.Errorf("an empty line was kept: %+v", e)
	}
	if _, err := st.AddLog(ctx, f.ID, "elsewhere", "x"); err == nil {
		t.Error("an unknown stream was kept")
	}
	if _, err := st.AddLog(ctx, 999, LogFerrybox, "x"); err == nil {
		t.Error("a line for no forward was kept")
	}

	// Only the newest LogKeep lines stay; since and limit page through them.
	for i := range LogKeep + 10 {
		now = now.Add(time.Millisecond)
		if _, err := st.AddLog(ctx, f.ID, LogFerrybox, fmt.Sprintf("line %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	st.AddLog(ctx, other.ID, LogFerrybox, "the other one")
	all, err := st.Log(ctx, f.ID, 0, 0)
	if err != nil || len(all.Lines) != LogKeep || all.Lines[0].Text != "line 10" || all.Lines[LogKeep-1].Text != fmt.Sprintf("line %d", LogKeep+9) {
		t.Fatalf("log: %d lines (%v), first %+v", len(all.Lines), err, all.Lines[0])
	}
	if all.Next != all.Lines[LogKeep-1].ID {
		t.Errorf("next %d", all.Next)
	}
	last3, _ := st.Log(ctx, f.ID, 0, 3)
	if len(last3.Lines) != 3 || last3.Lines[2].ID != all.Next {
		t.Errorf("last 3: %+v", last3)
	}
	after, _ := st.Log(ctx, f.ID, all.Lines[LogKeep-3].ID, 0)
	if len(after.Lines) != 2 || after.Next != all.Next {
		t.Errorf("after: %+v", after)
	}
	none, _ := st.Log(ctx, f.ID, all.Next, 0)
	if len(none.Lines) != 0 || none.Next != all.Next {
		t.Errorf("nothing new: %+v", none)
	}

	// Failures with the same reason fold; others do not.
	add := func(e HistoryEntry) HistoryEntry {
		t.Helper()
		now = now.Add(time.Second)
		got, err := st.AddHistory(ctx, f.ID, e)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	add(HistoryEntry{Event: HistStarting, LocalPort: 8080})
	add(HistoryEntry{Event: HistFailed, Reason: "exit status 255: Connection refused"})
	folded := add(HistoryEntry{Event: HistFailed, Reason: "exit status 255: Connection refused"})
	if folded.Count != 2 || folded.LastAt == "" {
		t.Errorf("folded: %+v", folded)
	}
	add(HistoryEntry{Event: HistFailed, Reason: "token " + "aws_session_token=FwoGsecret"})
	add(HistoryEntry{Event: HistConnected, LocalPort: 8080})
	add(HistoryEntry{Event: HistDropped, Reason: "exit status 255", DurationMs: 61_000})
	h, err := st.History(ctx, f.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	events := []string{}
	for _, e := range h {
		events = append(events, fmt.Sprintf("%s/%d", e.Event, e.Count))
	}
	if want := []string{"dropped/1", "connected/1", "failed/1", "failed/2", "starting/1"}; !slices.Equal(events, want) {
		t.Errorf("history %v, want %v", events, want)
	}
	if h[0].DurationMs != 61_000 || h[1].LocalPort != 8080 || strings.Contains(h[2].Reason, "FwoGsecret") {
		t.Errorf("entries %+v", h)
	}
	for range HistoryKeep {
		add(HistoryEntry{Event: HistConnected})
	}
	if h, _ := st.History(ctx, f.ID, 0); len(h) != HistoryKeep {
		t.Errorf("%d history entries kept", len(h))
	}
	if h, _ := st.History(ctx, f.ID, 2); len(h) != 2 {
		t.Errorf("limit 2: %d", len(h))
	}

	// Nothing older than LogMaxAge: on the next write, or PruneOld.
	now = now.Add(LogMaxAge + time.Hour)
	st.AddLog(ctx, f.ID, LogFerrybox, "a month later")
	if got, _ := st.Log(ctx, f.ID, 0, 0); len(got.Lines) != 1 || got.Lines[0].Text != "a month later" {
		t.Errorf("after a month: %+v", got.Lines)
	}
	if err := st.PruneOld(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Log(ctx, other.ID, 0, 0); len(got.Lines) != 0 {
		t.Errorf("the other forward's old line stayed: %+v", got.Lines)
	}
	if h, _ := st.History(ctx, f.ID, 0); len(h) != 0 {
		t.Errorf("old history stayed: %d", len(h))
	}

	// Deleted with the forward.
	add(HistoryEntry{Event: HistStarting})
	if err := st.Remove(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	d.DB.QueryRow(`SELECT (SELECT count(*) FROM ssh_forward_log WHERE forward_id = ?) + (SELECT count(*) FROM ssh_forward_history WHERE forward_id = ?)`, f.ID, f.ID).Scan(&n)
	if n != 0 {
		t.Errorf("%d rows left of a deleted forward", n)
	}
}

// Every line goes to onLine with its stream, also an unfinished one when
// flushed; stdout and stderr are split apart.
func TestStderrLinesLog(t *testing.T) {
	var mu sync.Mutex
	var got []string
	w := &stderrLines{via: ViaSSM, onAuth: func() {}, onLine: func(stream, l string) {
		mu.Lock()
		got = append(got, stream+": "+l)
		mu.Unlock()
	}}
	out := w.stdout()
	io.WriteString(w, "aws: ")
	io.WriteString(out, "Port 1 opened for sessionId x.\nWaiting for ")
	io.WriteString(w, "[ERROR]: oops\n\ndebug: hidden\n")
	io.WriteString(out, "connections...\n")
	io.WriteString(w, "half")
	w.flush()
	want := []string{"stdout: Port 1 opened for sessionId x.", "stderr: aws: [ERROR]: oops", "stdout: Waiting for connections...", "stderr: half"}
	if !slices.Equal(got, want) {
		t.Errorf("lines\n%q\nwant\n%q", got, want)
	}
	if !slices.Equal(w.lines(), []string{"aws: [ERROR]: oops", "half"}) {
		t.Errorf("tail %q", w.lines())
	}
}

func TestLineBudget(t *testing.T) {
	var b lineBudget
	now := time.Now()
	for i := range linesPerMinute {
		if ok, _ := b.take(now); !ok {
			t.Fatalf("line %d refused", i)
		}
	}
	if ok, _ := b.take(now); ok {
		t.Error("one past the budget")
	}
	b.take(now)
	if ok, skipped := b.take(now.Add(time.Minute)); !ok || skipped != 2 {
		t.Errorf("next minute: %v %d", ok, skipped)
	}
}

type fakeChanges struct {
	mu  sync.Mutex
	got []notify.Change
}

func (f *fakeChanges) Changed(c notify.Change) {
	f.mu.Lock()
	f.got = append(f.got, c)
	f.mu.Unlock()
}

func (f *fakeChanges) count(c notify.Change) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, g := range f.got {
		if g == c {
			n++
		}
	}
	return n
}

// A burst of changes sends one at once and one after it.
func TestChangedBurst(t *testing.T) {
	ch := &fakeChanges{}
	s := &Forwards{Changes: ch}
	for range 50 {
		s.changed("forward.log", 7)
	}
	s.changed("forward.history", 7)
	c := notify.Change{Kind: "forward.log", ID: 7}
	if n := ch.count(c); n != 1 {
		t.Errorf("%d sent at once", n)
	}
	eventually(t, "the trailing change", func() bool { return ch.count(c) == 2 })
	time.Sleep(3 * changeEvery)
	if n := ch.count(c); n != 2 {
		t.Errorf("%d sent for one burst", n)
	}
	if n := ch.count(notify.Change{Kind: "forward.history", ID: 7}); n != 1 {
		t.Errorf("history: %d", n)
	}
}

// slowly is eventually with the patience of waitFor: these wait on fake
// aws processes, slow on a loaded machine.
func slowly(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func historyEvents(t *testing.T, svc *Forwards, id int64) []HistoryEntry {
	t.Helper()
	st, _ := svc.started()
	h, err := st.History(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(h) // oldest first
	return h
}

func eventList(h []HistoryEntry) string {
	var ev []string
	for _, e := range h {
		ev = append(ev, e.Event)
	}
	return strings.Join(ev, " ")
}

func logText(t *testing.T, svc *Forwards, id int64) string {
	t.Helper()
	st, _ := svc.started()
	l, err := st.Log(context.Background(), id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, x := range l.Lines {
		b.WriteString(x.Stream + ": " + x.Text + "\n")
	}
	return b.String()
}

// An SSM tunnel's log has ferrybox's lines and the programs' output,
// secrets hidden; its history the connection's life: started, connected,
// switched off, refused, run as another profile.
func TestSSMForwardLogAndHistory(t *testing.T) {
	t.Setenv("FB_FAKE_AWS_LEAK", "1")
	svc := fakeSSMSetup(t)
	ch := &fakeChanges{}
	svc.Changes = ch
	c := forwardsDaemon(t, svc)
	ctx := context.Background()
	port := freePort(t)
	var added AddForwardResponse
	req := AddForwardRequest{Host: "acme-dev", Spec: fmt.Sprintf("%d:db.internal:5432", port), Via: ViaSSM, Instance: "i-0123456789abcdef0"}
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", req, &added); err != nil {
		t.Fatal(err)
	}
	id := added.Forward.ID
	waitFor(t, svc, id, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	slowly(t, "the connected entry", func() bool { return strings.Contains(eventList(historyEvents(t, svc, id)), "connected") })
	h := historyEvents(t, svc, id)
	if eventList(h) != "starting connected" || h[0].Profile != "acme-dev" || h[0].LocalPort != port || h[1].LocalPort != port {
		t.Errorf("history %+v", h)
	}
	// noteID adds the history entry before the log line, and the program's two
	// outputs are read side by side: wait for all lines.
	wants := []string{
		fmt.Sprintf("ferrybox: Starting localhost:%d to db.internal:5432 through i-0123456789abcdef0 as AWS profile acme-dev", port),
		"stdout: Starting session with SessionId: fake-0123456789",
		"stdout: Waiting for connections...",
		fmt.Sprintf("ferrybox: Connected: listening on localhost:%d", port),
		"TokenValue",
	}
	log := ""
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		log = logText(t, svc, id)
		lacks := slices.DeleteFunc(slices.Clone(wants), func(want string) bool { return strings.Contains(log, want) })
		if len(lacks) == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("log lacks %q:\n%s", lacks, log)
		}
	}
	if strings.Contains(log, "AAEAAfakeToken0123") {
		t.Errorf("the session token is in the log:\n%s", log)
	}
	slowly(t, "changes", func() bool {
		return ch.count(notify.Change{Kind: "forward.log", ID: id}) > 0 && ch.count(notify.Change{Kind: "forward.history", ID: id}) > 0
	})

	// The routes (the socket here; HTTP in TestForwardsOverHTTP).
	var lr LogResponse
	if err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/v1/forwards/%d/log", id), nil, &lr); err != nil || len(lr.Lines) < 3 || lr.Next != lr.Lines[len(lr.Lines)-1].ID {
		t.Fatalf("log route: %+v %v", lr, err)
	}
	var more LogResponse
	if err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/v1/forwards/%d/log?since=%d&limit=1", id, lr.Lines[0].ID), nil, &more); err != nil ||
		len(more.Lines) != 1 || more.Lines[0].ID != lr.Lines[1].ID {
		t.Errorf("since: %+v %v", more, err)
	}
	var hr HistoryResponse
	if err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/v1/forwards/%d/history", id), nil, &hr); err != nil || len(hr.Entries) != 2 || hr.Entries[0].Event != HistConnected {
		t.Errorf("history route: %+v %v", hr, err)
	}
	for _, bad := range []struct {
		path string
		want string
	}{
		{"/v1/forwards/999/log", "no such forward"},
		{"/v1/forwards/999/history", "no such forward"},
		{fmt.Sprintf("/v1/forwards/%d/log?since=-1", id), "since"},
		{fmt.Sprintf("/v1/forwards/%d/log?limit=5000", id), "limit"},
		{"/v1/forwards/x/log", "positive number"},
	} {
		if err := c.Do(ctx, http.MethodGet, bad.path, nil, nil); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: %v", bad.path, err)
		}
	}

	// Switched off: stopped, by whom, how long it was up.
	time.Sleep(20 * time.Millisecond)
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/off", id), nil, nil); err != nil {
		t.Fatal(err)
	}
	slowly(t, "the stopped entry", func() bool { return strings.HasSuffix(eventList(historyEvents(t, svc, id)), "stopped") })
	h = historyEvents(t, svc, id)
	if last := h[len(h)-1]; last.Reason != "switched off from the CLI" || last.DurationMs <= 0 {
		t.Errorf("stopped: %+v", last)
	}

	// Off, run as a profile AWS refuses, then on: profile-changed at once,
	// then starting and not-allowed.
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/profile", id), SetProfileRequest{Profile: "readonly"}, nil); err != nil {
		t.Fatal(err)
	}
	h = historyEvents(t, svc, id)
	if last := h[len(h)-1]; last.Event != HistProfileChanged || last.Profile != "readonly" || last.Reason != "from acme-dev to readonly, from the CLI" {
		t.Errorf("profile changed while off: %+v", last)
	}
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/on", id), nil, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, svc, id, "not-allowed", func(f ForwardStatus) bool { return f.State == StateNotAllowed })
	slowly(t, "the not-allowed entry", func() bool { return strings.HasSuffix(eventList(historyEvents(t, svc, id)), "not-allowed") })
	h = historyEvents(t, svc, id)
	if !strings.HasSuffix(eventList(h), "stopped profile-changed starting not-allowed") || !strings.Contains(h[len(h)-1].Reason, "AWS did not allow profile readonly") {
		t.Errorf("history %s: %+v", eventList(h), h[len(h)-1])
	}
	slowly(t, "the not-allowed log line", func() bool {
		return strings.Contains(logText(t, svc, id), "ferrybox: Not allowed by AWS: AWS did not allow profile readonly")
	})
	if log := logText(t, svc, id); !strings.Contains(log, "ferrybox: Not allowed by AWS: AWS did not allow profile readonly") ||
		!strings.Contains(log, "stderr: aws: [ERROR]: An error occurred (AccessDeniedException)") {
		t.Errorf("log after the refusal:\n%s", log)
	}

	// Switching it on again restarts it; another profile changes it while
	// it runs: the old runner says so, the new one starts.
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/on", id), nil, nil); err != nil {
		t.Fatal(err)
	}
	slowly(t, "a restart and a new refusal", func() bool {
		return strings.HasSuffix(eventList(historyEvents(t, svc, id)), "restarted starting not-allowed")
	})
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/profile", id), SetProfileRequest{Profile: "acme-dev"}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, svc, id, "connected as acme-dev", func(f ForwardStatus) bool { return f.State == StateConnected && f.Host == "acme-dev" })
	slowly(t, "connected again", func() bool {
		return strings.HasSuffix(eventList(historyEvents(t, svc, id)), "profile-changed starting connected")
	})
	h = historyEvents(t, svc, id)
	if e := h[len(h)-3]; e.Reason != "from readonly to acme-dev, from the CLI" {
		t.Errorf("profile change while refused: %+v", e)
	}
	if e := h[len(h)-2]; e.Profile != "acme-dev" {
		t.Errorf("starting as: %+v", e)
	}

	// Deleting it deletes its log and history.
	if err := c.Do(ctx, http.MethodDelete, fmt.Sprintf("/v1/forwards/%d", id), nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // the runner's last words, if any, find no forward
	st, _ := svc.started()
	if l, _ := st.Log(ctx, id, 0, 0); len(l.Lines) != 0 {
		t.Errorf("log of a deleted forward: %+v", l.Lines)
	}
	if h, _ := st.History(ctx, id, 0); len(h) != 0 {
		t.Errorf("history of a deleted forward: %+v", h)
	}
	if err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/v1/forwards/%d/log", id), nil, nil); err == nil || !strings.Contains(err.Error(), "no such forward") {
		t.Errorf("log route of a deleted forward: %v", err)
	}
}

// A sign-in that keeps failing folds into one failed entry; the network
// changing restarts a connected one, with its reason.
func TestForwardHistoryFailsAndRestarts(t *testing.T) {
	svc := fakeSSMSetup(t)
	var network sync.Mutex
	net := "wifi-1"
	svc.Network = func() string { network.Lock(); defer network.Unlock(); return net }
	svc.NetInterval = 20 * time.Millisecond
	c := forwardsDaemon(t, svc)
	ctx := context.Background()
	var exp, ok AddForwardResponse
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "expired", Spec: fmt.Sprintf("%d:db.internal:5432", freePort(t)), Via: ViaSSM, Instance: "i-0123456789abcdef0"}, &exp); err != nil {
		t.Fatal(err)
	}
	slowly(t, "three failures", func() bool {
		h := historyEvents(t, svc, exp.Forward.ID)
		return len(h) == 2 && h[1].Event == HistFailed && h[1].Count >= 3
	})
	if h := historyEvents(t, svc, exp.Forward.ID); !strings.Contains(h[1].Reason, "needs AWS sign-in") {
		t.Errorf("failure reason %q", h[1].Reason)
	}
	if log := logText(t, svc, exp.Forward.ID); !strings.Contains(log, "ferrybox: Could not connect: needs AWS sign-in") || !strings.Contains(log, "Starting again (try 2)") {
		t.Errorf("log:\n%s", log)
	}

	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", AddForwardRequest{Host: "acme-dev", Spec: fmt.Sprintf("%d:db.internal:5432", freePort(t)), Via: ViaSSM, Instance: "i-0123456789abcdef0"}, &ok); err != nil {
		t.Fatal(err)
	}
	waitFor(t, svc, ok.Forward.ID, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	network.Lock()
	net = "wifi-2"
	network.Unlock()
	slowly(t, "a restart", func() bool { return strings.Contains(eventList(historyEvents(t, svc, ok.Forward.ID)), "restarted") })
	for _, e := range historyEvents(t, svc, ok.Forward.ID) {
		if e.Event == HistRestarted && (e.Reason != "the network changed" || e.DurationMs <= 0) {
			t.Errorf("restart: %+v", e)
		}
	}
}

func TestHistoryLine(t *testing.T) {
	for _, c := range []struct {
		e    HistoryEntry
		want string
	}{
		{HistoryEntry{Event: HistStopped, Reason: "ferrybox stopped", DurationMs: 90_500}, "Stopped: ferrybox stopped (connected for 1m31s)"},
		{HistoryEntry{Event: HistStopped}, "Stopped"},
		{HistoryEntry{Event: HistProfileChanged, Reason: "from a to b"}, "Profile changed: from a to b"},
	} {
		if got := historyLine(c.e); got != c.want {
			t.Errorf("%+v: %q, want %q", c.e, got, c.want)
		}
	}
}
