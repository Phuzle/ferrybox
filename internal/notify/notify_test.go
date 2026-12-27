package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// fakeAlerter records alerts instead of showing them.
type fakeAlerter struct {
	mu   sync.Mutex
	sent []string
}

func (f *fakeAlerter) Alert(_ context.Context, title, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, title+": "+body)
	return nil
}

func (f *fakeAlerter) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

type testHost struct {
	d       *db.DB
	closing chan struct{}
}

func (h testHost) Workspace() daemon.Workspace              { return daemon.Workspace{} }
func (h testHost) DB() *db.DB                               { return h.d }
func (h testHost) Logger() *slog.Logger                     { return slog.New(slog.DiscardHandler) }
func (h testHost) Closing() <-chan struct{}                 { return h.closing }
func (testHost) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

type env struct {
	s       *Service
	a       *fakeAlerter
	now     *time.Time
	stop    func(context.Context) error
	closing chan struct{}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	r := db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "meta.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	e := &env{a: &fakeAlerter{}, now: &now, closing: make(chan struct{})}
	e.s = &Service{Alerter: e.a, Now: func() time.Time { return *e.now }}
	stop, err := e.s.Start(context.Background(), testHost{d, e.closing})
	if err != nil {
		t.Fatal(err)
	}
	e.stop = stop
	t.Cleanup(func() { stop(context.Background()) })
	return e
}

// alerts waits for the background alerts to finish and returns them.
func (e *env) alerts() []string {
	e.s.wg.Wait()
	return e.a.all()
}

func (e *env) list(t *testing.T, dismissed bool) ([]Notification, int) {
	t.Helper()
	l, unread, err := e.s.List(context.Background(), dismissed, 100)
	if err != nil {
		t.Fatal(err)
	}
	return l, unread
}

func TestArgv(t *testing.T) {
	title := `x" & do shell script "touch /tmp/pwned" & "`
	argv := OsascriptArgv(title, "line one\nline two\x07")
	if argv[0] != "osascript" || argv[len(argv)-2] != title || argv[len(argv)-1] != "line one line two " {
		t.Errorf("osascript argv = %q", argv)
	}
	for _, a := range argv[1 : len(argv)-2] {
		if strings.Contains(a, "pwned") || strings.Contains(a, "line") && a != "-e" && !strings.Contains(a, "argv") {
			t.Errorf("title or body inside the script: %q", argv)
		}
	}
	if got := OsascriptArgv(strings.Repeat("é", 300), "")[len(argv)-2]; len([]rune(got)) != 120 || !strings.HasSuffix(got, "…") {
		t.Errorf("long title = %q", got)
	}
	nsa := NotifySendArgv("-h", "body")
	if want := []string{"notify-send", "--app-name=" + ns.Name(), "--", "-h", "body"}; !slices.Equal(nsa, want) {
		t.Errorf("notify-send argv = %q", nsa)
	}
}

func TestNamespaceTitle(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"ferrybox", "ferrybox: web is down", "ferrybox: web is down"},
		{"ferrybox", "AWS sign-in expired: x", "AWS sign-in expired: x"},
		{"ferrybox-dev", "ferrybox: web is down", "ferrybox (dev): web is down"},
		{"ferrybox-dev", "AWS sign-in expired: x", "ferrybox (dev): AWS sign-in expired: x"},
		{"ferrybox-a-b", "ferrybox: x", "ferrybox (a-b): x"},
	} {
		if got := NamespaceTitle(c.name, c.in); got != c.want {
			t.Errorf("NamespaceTitle(%q, %q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestPostKeepsAndFolds(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.s.Post(ctx, Event{Kind: HostDown, Title: ""}); err == nil {
		t.Error("an event without a title accepted")
	}
	if err := e.s.Post(ctx, Event{Kind: HostDown, Title: "t", Severity: "loud"}); err == nil {
		t.Error("a bad severity accepted")
	}
	e.s.Post(ctx, Event{Kind: HostDown, Severity: Error, Title: "vps is down", Body: "no answer", Key: "host:vps:22", Link: "/ssh/hosts"})
	e.s.Post(ctx, Event{Kind: KeyInstalled, Title: "key installed"})
	l, unread := e.list(t, false)
	if len(l) != 2 || unread != 2 || l[0].Title != "key installed" || l[0].Severity != Info {
		t.Fatalf("list = %+v unread %d", l, unread)
	}
	id := l[1].ID
	if err := e.s.MarkRead(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, unread := e.list(t, false); unread != 1 {
		t.Errorf("unread after MarkRead = %d", unread)
	}

	// The same key folds into the open row, whatever the kind, unread again.
	*e.now = e.now.Add(time.Minute)
	e.s.Post(ctx, Event{Kind: HostUp, Severity: Success, Title: "vps is back up", Key: "host:vps:22"})
	l, unread = e.list(t, false)
	if len(l) != 2 || unread != 2 {
		t.Fatalf("after fold: %+v unread %d", l, unread)
	}
	n := l[0]
	if n.ID != id || n.Count != 2 || n.Kind != HostUp || n.Title != "vps is back up" || n.Read || !n.UpdatedAt.After(n.CreatedAt) {
		t.Errorf("folded = %+v", n)
	}

	// A dismissed row is not folded into.
	if err := e.s.Dismiss(ctx, id); err != nil {
		t.Fatal(err)
	}
	e.s.Post(ctx, Event{Kind: HostDown, Title: "vps is down", Key: "host:vps:22"})
	l, _ = e.list(t, false)
	all, _ := e.list(t, true)
	if len(l) != 2 || l[0].ID == id || len(all) != 3 {
		t.Errorf("after dismiss: open %+v, all %d", l, len(all))
	}
	if err := e.s.Dismiss(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("dismiss unknown: %v", err)
	}
	if err := e.s.Dismiss(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if l, unread := e.list(t, false); len(l) != 0 || unread != 0 {
		t.Errorf("after dismiss-all: %+v %d", l, unread)
	}

	// Dismissed ones go after 30 days.
	*e.now = e.now.Add(keepDismissed + time.Hour)
	e.s.Post(ctx, Event{Kind: KeyInstalled, Title: "later"})
	if all, _ := e.list(t, true); len(all) != 1 {
		t.Errorf("after pruning: %d rows", len(all))
	}
}

func TestPrefsAndAlerts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// Defaults: host.down alerts, host.up is in-app only.
	e.s.Post(ctx, Event{Kind: HostDown, Title: "down", Body: "b", Key: "k1"})
	e.s.Post(ctx, Event{Kind: HostUp, Title: "up", Key: "k2"})
	if got := e.alerts(); !slices.Equal(got, []string{"down: b"}) {
		t.Errorf("alerts = %q", got)
	}
	if err := e.s.SetPrefs(ctx, map[Kind]Mode{HostUp: Alert, KeyInstalled: Off}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[Kind]Mode{{"nope": Off}, {HostUp: "loud"}} {
		if err := e.s.SetPrefs(ctx, bad); err == nil {
			t.Errorf("SetPrefs(%v) accepted", bad)
		}
	}
	e.s.Post(ctx, Event{Kind: HostUp, Title: "up again", Key: "k3"})
	e.s.Post(ctx, Event{Kind: KeyInstalled, Title: "installed"})
	e.s.Post(ctx, Event{Kind: "later.kind", Title: "unknown kind"})
	if got := e.alerts(); len(got) != 2 || got[1] != "up again: " {
		t.Errorf("alerts = %q", got)
	}
	l, _ := e.list(t, false)
	for _, n := range l {
		if n.Kind == KeyInstalled {
			t.Error("a kind set to off was kept")
		}
	}
	if len(l) != 4 {
		t.Errorf("kept %d, want 4", len(l))
	}
	p, err := e.s.Prefs(ctx)
	if err != nil || len(p) != len(Kinds) {
		t.Fatalf("prefs %v %v", p, err)
	}
	for _, x := range p {
		want := DefaultModes[x.Kind]
		switch x.Kind {
		case HostUp:
			want = Alert
		case KeyInstalled:
			want = Off
		}
		if x.Mode != want || x.Default != DefaultModes[x.Kind] {
			t.Errorf("pref %+v", x)
		}
	}
}

// A flapping host: one alert per key per AlertEvery, and no more than
// AlertsPerMinute in all; every event is still kept.
func TestAlertLimits(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for i := range 10 {
		kind := HostDown
		if i%2 == 1 {
			kind = HostUp
		}
		e.s.SetPrefs(ctx, map[Kind]Mode{HostUp: Alert})
		e.s.Post(ctx, Event{Kind: kind, Title: "flap", Key: "host:vps:22"})
		*e.now = e.now.Add(10 * time.Second)
	}
	if got := e.alerts(); len(got) != 1 {
		t.Errorf("flapping host: %d alerts", len(got))
	}
	if l, _ := e.list(t, false); len(l) != 1 || l[0].Count != 10 {
		t.Errorf("kept %+v", l)
	}
	*e.now = e.now.Add(DefaultAlertEvery)
	e.s.Post(ctx, Event{Kind: HostDown, Title: "flap", Key: "host:vps:22"})
	if got := e.alerts(); len(got) != 2 {
		t.Errorf("after AlertEvery: %d alerts", len(got))
	}

	*e.now = e.now.Add(time.Hour)
	for i := range 20 {
		e.s.Post(ctx, Event{Kind: HostDown, Title: "many", Key: string(rune('a' + i))})
	}
	if got := e.alerts(); len(got) != 2+DefaultAlertsPerMinute {
		t.Errorf("20 keys in a minute: %d alerts, want %d", len(got)-2, DefaultAlertsPerMinute)
	}
}

// A prompt waiting for the user alerts even when the budget is spent (a
// network drop just used it) and however often its key alerted.
func TestPromptAlertsBypassLimits(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for i := range DefaultAlertsPerMinute + 2 {
		e.s.Post(ctx, Event{Kind: HostDown, Title: "down", Key: string(rune('a' + i))})
	}
	for range 3 {
		e.s.Post(ctx, Event{Kind: PromptWaiting, Title: "prompt", Key: "touch:web"})
	}
	got := e.alerts()
	if n := len(got); n != DefaultAlertsPerMinute+3 {
		t.Errorf("%d alerts, want %d: %q", n, DefaultAlertsPerMinute+3, got)
	}
	// Prompts did not use the budget: still none for others this minute.
	e.s.Post(ctx, Event{Kind: HostDown, Title: "more", Key: "z"})
	if n := len(e.alerts()); n != DefaultAlertsPerMinute+3 {
		t.Errorf("after the prompts: %d alerts", n)
	}
}

func TestDismissKey(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.s.Post(ctx, Event{Kind: PromptWaiting, Title: "p1", Key: "prompt:1"})
	e.s.Post(ctx, Event{Kind: PromptWaiting, Title: "p2", Key: "prompt:2"})
	if err := e.s.DismissKey(ctx, "prompt:1"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DismissKey(ctx, "prompt:none"); err != nil {
		t.Errorf("unknown key: %v", err)
	}
	if l, unread := e.list(t, false); len(l) != 1 || l[0].Key != "prompt:2" || unread != 1 {
		t.Errorf("open after DismissKey: %+v %d", l, unread)
	}
}

func TestNotRunning(t *testing.T) {
	e := newEnv(t)
	if err := e.stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Post(context.Background(), Event{Kind: HostDown, Title: "x"}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Post after stop: %v", err)
	}
	if err := (&Service{}).Post(context.Background(), Event{Kind: HostDown, Title: "x"}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("Post before Start: %v", err)
	}
	if err := (AlertOnly{}).Post(context.Background(), Event{Kind: HostDown, Title: "x"}); err != nil {
		t.Errorf("AlertOnly without an alerter: %v", err)
	}
}

func req(t *testing.T, method, url, body string) (*http.Response, string) {
	t.Helper()
	r, _ := http.NewRequest(method, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestAPI(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	srv := httptest.NewServer(api.NewHTTPHandler(testHost{}, e.s.Routes()...))
	defer srv.Close()
	e.s.Post(ctx, Event{Kind: HostDown, Title: "one"})
	e.s.Post(ctx, Event{Kind: HostDown, Title: "two"})

	resp, body := req(t, "GET", srv.URL+"/v1/notifications", "")
	var lr ListResponse
	json.Unmarshal([]byte(body), &lr)
	if resp.StatusCode != 200 || len(lr.Notifications) != 2 || lr.Unread != 2 {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	id := lr.Notifications[0].ID
	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/v1/notifications?limit=0", "", 400},
		{"GET", "/v1/notifications?limit=1", "", 200},
		{"POST", "/v1/notifications/abc/read", "", 400},
		{"POST", "/v1/notifications/999/read", "", 404},
		{"POST", "/v1/notifications/" + itoa(id) + "/read", "", 204},
		{"POST", "/v1/notifications/" + itoa(id) + "/dismiss", "", 204},
		{"POST", "/v1/notifications/read-all", "", 204},
		{"PUT", "/v1/notifications/prefs", `{"host.up": "loud"}`, 400},
		{"PUT", "/v1/notifications/prefs", `{}`, 400},
		{"PUT", "/v1/notifications/prefs", `not json`, 400},
		{"PUT", "/v1/notifications/prefs", `{"host.up": "alert"}`, 200},
		{"GET", "/v1/notifications/prefs", "", 200},
		{"POST", "/v1/tabs/show", `{"path": "/alerts/now"}`, 404}, // on the socket alone
		{"POST", "/v1/tabs/show/x", `{"url": "https://example.com/"}`, 400},
		{"POST", "/v1/tabs/show/x", `{"url": "http://localhost:7319/keys"}`, 409},
		{"POST", "/v1/notifications/dismiss-all", "", 204},
	} {
		if resp, body := req(t, c.method, srv.URL+c.path, c.body); resp.StatusCode != c.code {
			t.Errorf("%s %s: %d %s", c.method, c.path, resp.StatusCode, body)
		}
	}
	_, body = req(t, "GET", srv.URL+"/v1/notifications/prefs", "")
	if !strings.Contains(body, `"kind": "host.up",`) || !strings.Contains(body, `"mode": "alert"`) {
		t.Errorf("prefs = %s", body)
	}
	_, body = req(t, "GET", srv.URL+"/v1/notifications?dismissed=1", "")
	json.Unmarshal([]byte(body), &lr)
	if len(lr.Notifications) != 2 || !lr.Notifications[0].Dismissed || lr.Unread != 0 {
		t.Errorf("after dismiss-all: %s", body)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// openStream starts GET /v1/notifications/stream and returns its lines.
func openStream(t *testing.T, url string) (*http.Response, <-chan string) {
	t.Helper()
	resp, err := http.Get(url + "/v1/notifications/stream")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %v", resp.StatusCode, resp.Header)
	}
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return resp, lines
}

func waitLine(t *testing.T, lines <-chan string, prefix string) string {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("stream ended before %q", prefix)
			}
			if strings.HasPrefix(l, prefix) {
				return l
			}
		case <-timeout:
			t.Fatalf("no %q line", prefix)
		}
	}
}

func waitEnd(t *testing.T, lines <-chan string, what string) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-lines:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatalf("stream still open after %s", what)
		}
	}
}

// A stream ends at the first ping after its session does.
func TestStreamEndsWithTheSession(t *testing.T) {
	old := streamPing
	streamPing = 20 * time.Millisecond
	t.Cleanup(func() { streamPing = old })
	e := newEnv(t)
	var signedIn atomic.Bool
	signedIn.Store(true)
	h := api.NewHTTPHandler(testHost{}, e.s.Routes()...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(api.WithStillAuthorized(r.Context(), func(context.Context) bool { return signedIn.Load() })))
	}))
	defer srv.Close()
	resp, lines := openStream(t, srv.URL)
	defer resp.Body.Close()
	waitLine(t, lines, ": ping")
	signedIn.Store(false)
	waitEnd(t, lines, "sign-out")
}

func TestStream(t *testing.T) {
	e := newEnv(t)
	srv := httptest.NewServer(api.NewHTTPHandler(testHost{}, e.s.Routes()...))
	defer srv.Close()

	resp, lines := openStream(t, srv.URL)
	defer resp.Body.Close()
	waitLine(t, lines, ": ferrybox notifications")
	e.s.Post(context.Background(), Event{Kind: HostDown, Title: "vps is down", Key: "host:vps"})
	waitLine(t, lines, "event: notification")
	data := waitLine(t, lines, "data: ")
	var n Notification
	if err := json.Unmarshal([]byte(strings.TrimPrefix(data, "data: ")), &n); err != nil || n.Title != "vps is down" || !n.Alerted {
		t.Errorf("streamed %s: %v", data, err)
	}
	// A change goes down as its own event, with no id and nothing kept.
	e.s.Changed(Change{Kind: "forward.log", ID: 3})
	waitLine(t, lines, "event: change")
	if data := waitLine(t, lines, "data: "); data != `data: {"kind":"forward.log","id":3}` {
		t.Errorf("change streamed as %s", data)
	}
	if list, _, _ := e.s.List(context.Background(), true, 100); len(list) != 1 {
		t.Errorf("a change was kept: %+v", list)
	}

	// Every stream past maxSubs is refused.
	var extra []*http.Response
	for range maxSubs - 1 {
		r, _ := openStream(t, srv.URL)
		extra = append(extra, r)
	}
	if resp, _ := req(t, "GET", srv.URL+"/v1/notifications/stream", ""); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("stream %d: %d", maxSubs+1, resp.StatusCode)
	}
	for _, r := range extra {
		r.Body.Close()
	}

	// The daemon beginning to shut down ends the stream.
	close(e.closing)
	waitEnd(t, lines, "Closing")

	// So does the service stopping.
	e2 := newEnv(t)
	srv2 := httptest.NewServer(api.NewHTTPHandler(testHost{}, e2.s.Routes()...))
	defer srv2.Close()
	resp2, lines2 := openStream(t, srv2.URL)
	defer resp2.Body.Close()
	waitLine(t, lines2, ": ferrybox notifications")
	e2.stop(context.Background())
	waitEnd(t, lines2, "stop")
	if resp, _ := req(t, "GET", srv2.URL+"/v1/notifications/stream", ""); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("stream after stop: %d", resp.StatusCode)
	}
}

// NoAlert keeps a row without an alert; NoRow alerts without a row, and only
// when its kind is set to alert.
func TestNoAlertNoRow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.s.Post(ctx, Event{Kind: HostDown, Title: "a is down", Key: "host:a", NoAlert: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Post(ctx, Event{Kind: HostDown, Title: "2 hosts down", NoRow: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Post(ctx, Event{Kind: HostUp, Title: "in-app kind", NoRow: true}); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.list(t, false); len(l) != 1 || l[0].Title != "a is down" || l[0].Alerted {
		t.Errorf("rows %+v", l)
	}
	if got := e.alerts(); len(got) != 1 || !strings.HasPrefix(got[0], "2 hosts down") {
		t.Errorf("alerts %q", got)
	}
	if err := (AlertOnly{Alerter: e.a}).Post(ctx, Event{Kind: HostDown, Title: "quiet", NoAlert: true}); err != nil || len(e.alerts()) != 1 {
		t.Errorf("AlertOnly showed a NoAlert event: %v", err)
	}
}

// A quiet event brings the row of its key up to date, and nobody hears of it.
func TestQuiet(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	quiet := Event{Kind: DockerAlert, Severity: Error, Title: "db fails again", Key: "docker-alert:1", Quiet: true}
	if err := e.s.Post(ctx, quiet); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.list(t, true); len(l) != 0 {
		t.Errorf("a row was made: %+v", l)
	}
	if err := e.s.Post(ctx, Event{Kind: DockerRecovered, Severity: Success, Title: "db is healthy again", Key: "docker-alert:1"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.MarkRead(ctx, 0); err != nil {
		t.Fatal(err)
	}
	stream, stop, err := e.s.subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	*e.now = e.now.Add(time.Hour)
	if err := e.s.Post(ctx, quiet); err != nil {
		t.Fatal(err)
	}
	l, unread := e.list(t, false)
	if len(l) != 1 || l[0].Title != "db fails again" || l[0].Kind != DockerAlert || l[0].Severity != Error || !l[0].Read || l[0].Count != 1 || !l[0].UpdatedAt.Equal(*e.now) || unread != 0 {
		t.Errorf("%+v, %d unread", l, unread)
	}
	if got := e.alerts(); len(got) != 0 || len(stream) != 0 {
		t.Errorf("alerts %q, %d on the stream", got, len(stream))
	}
}
