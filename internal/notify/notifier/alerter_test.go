package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeApp stands in for the bundle's executable.
type fakeApp struct {
	mu    sync.Mutex
	code  int
	err   error
	runs  [][]string
	stdin [][]byte
}

func (f *fakeApp) exec(_ context.Context, exe string, args []string, stdin []byte) (int, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, append([]string{exe}, args...))
	f.stdin = append(f.stdin, stdin)
	if f.code == ExitError {
		return f.code, []byte("notifier: boom"), f.err
	}
	return f.code, nil, f.err
}

type alertEnv struct {
	a        *Alerter
	app      *fakeApp
	tools    *fakeTools
	log      *bytes.Buffer
	fallback []string
}

func newAlertEnv(t *testing.T) *alertEnv {
	t.Helper()
	e := &alertEnv{app: &fakeApp{}, tools: &fakeTools{}, log: &bytes.Buffer{}}
	bin := writeBinary(t, t.TempDir(), "ferrybox")
	e.a = &Alerter{
		Bundle: For(t.TempDir(), "ferrybox-dev", "0.1.1", "http://127.0.0.1:7419"),
		Binary: func() (string, error) { return bin, nil },
		Fallback: func(_ context.Context, title, body string) error {
			e.fallback = append(e.fallback, title+": "+body)
			return nil
		},
		Log:  slog.New(slog.NewTextHandler(e.log, nil)),
		Tool: e.tools.run,
		Exec: e.app.exec,
	}
	return e
}

func (e *alertEnv) logLines() []string {
	s := strings.TrimSpace(e.log.String())
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

var req = Request{Title: "forward to db dropped", Body: "it broke", URL: "http://127.0.0.1:7419/aws/databases", ID: "forward:3"}

func TestPostThroughApp(t *testing.T) {
	e := newAlertEnv(t)
	ctx := context.Background()
	for range 2 {
		if err := e.a.Post(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.fallback) != 0 {
		t.Errorf("fell back: %q", e.fallback)
	}
	if len(e.app.runs) != 2 {
		t.Fatalf("runs = %q", e.app.runs)
	}
	if want := []string{e.a.Bundle.Executable(), "__notifier", "post"}; !slices.Equal(e.app.runs[0], want) {
		t.Errorf("run = %q, want %q", e.app.runs[0], want)
	}
	var got Request
	if err := json.Unmarshal(e.app.stdin[0], &got); err != nil || got != req {
		t.Errorf("stdin = %s (%v)", e.app.stdin[0], err)
	}
	// Written once, not per alert.
	if n := e.tools.names(); !slices.Equal(n, []string{"codesign", "lsregister"}) {
		t.Errorf("tools = %q", n)
	}
	if e.a.State() != "ok" {
		t.Errorf("state = %q", e.a.State())
	}
	lines := e.logLines()
	if len(lines) != 2 || !strings.Contains(lines[0], "wrote the notification app") || !strings.Contains(lines[1], "posting through ferrybox (dev).app") {
		t.Errorf("log = %q", lines)
	}
}

func TestPostFallsBack(t *testing.T) {
	for _, c := range []struct {
		name  string
		code  int
		err   error
		state string
		log   string
	}{
		{"denied", ExitDenied, nil, "denied", "off in System Settings > Notifications"},
		{"undecided", ExitUndecided, nil, "undecided", "permission prompt"},
		{"failed", ExitError, nil, "failed", "notifier: boom"},
		{"exec error", 0, errors.New("fork failed"), "failed", "fork failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAlertEnv(t)
			e.app.code, e.app.err = c.code, c.err
			for range 3 {
				if err := e.a.Post(context.Background(), req); err != nil {
					t.Fatal(err)
				}
			}
			if want := slices.Repeat([]string{req.Title + ": " + req.Body}, 3); !slices.Equal(e.fallback, want) {
				t.Errorf("fallback = %q", e.fallback)
			}
			if e.a.State() != c.state {
				t.Errorf("state = %q, want %q", e.a.State(), c.state)
			}
			var warns []string
			for _, l := range e.logLines() {
				if strings.Contains(l, "level=WARN") {
					warns = append(warns, l)
				}
			}
			if len(warns) != 1 || !strings.Contains(warns[0], c.log) {
				t.Errorf("want one warning with %q, got %q", c.log, warns)
			}
			// Allowed later: back to the app, logged once more.
			e.app.code, e.app.err = ExitPosted, nil
			e.fallback = nil
			if err := e.a.Post(context.Background(), req); err != nil || len(e.fallback) != 0 || e.a.State() != "ok" {
				t.Errorf("after allowing: err %v, fallback %q, state %q", err, e.fallback, e.a.State())
			}
		})
	}
}

func TestPostInstallFailure(t *testing.T) {
	for name, setup := range map[string]func(e *alertEnv){
		"codesign":  func(e *alertEnv) { e.tools.failSign = true },
		"no binary": func(e *alertEnv) { e.a.Binary = func() (string, error) { return "", errors.New("no self") } },
	} {
		t.Run(name, func(t *testing.T) {
			e := newAlertEnv(t)
			setup(e)
			for range 2 {
				if err := e.a.Post(context.Background(), req); err != nil {
					t.Fatal(err)
				}
			}
			if len(e.fallback) != 2 || len(e.app.runs) != 0 {
				t.Errorf("fallback %q, app runs %q", e.fallback, e.app.runs)
			}
			if lines := e.logLines(); len(lines) != 1 || !strings.Contains(lines[0], "cannot set up the notification app") {
				t.Errorf("log = %q", lines)
			}
			if e.a.State() != "install" {
				t.Errorf("state = %q", e.a.State())
			}
		})
	}
}

func TestPostCancelled(t *testing.T) {
	e := newAlertEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.app.err = context.Canceled
	if err := e.a.Post(ctx, req); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if len(e.fallback) != 0 {
		t.Errorf("fell back on shutdown: %q", e.fallback)
	}
}

func TestPrepare(t *testing.T) {
	e := newAlertEnv(t)
	e.a.Prepare(context.Background())
	n := e.tools.names()
	if !slices.Equal(n, []string{"codesign", "lsregister", "open"}) {
		t.Fatalf("tools = %q", n)
	}
	// Its own app, so the prompt outlives the daemon.
	want := []string{"open", "-g", "-a", e.a.Bundle.Path(), "--args", "__notifier", "authorize"}
	if got := e.tools.calls[2]; !slices.Equal(got, want) {
		t.Errorf("open = %q, want %q", got, want)
	}
	if len(e.app.runs) != 0 {
		t.Errorf("ran the app directly: %q", e.app.runs)
	}
	// A failed install asks nothing.
	e2 := newAlertEnv(t)
	e2.tools.failSign = true
	e2.a.Prepare(context.Background())
	if n := e2.tools.names(); !slices.Equal(n, []string{"codesign"}) {
		t.Errorf("tools after a failed install = %q", n)
	}
}

func TestReadRequest(t *testing.T) {
	good := `{"title":"t","body":"b","url":"http://127.0.0.1:7319/keys","id":"k"}`
	if r, err := ReadRequest(strings.NewReader(good)); err != nil || r.Title != "t" || r.URL != "http://127.0.0.1:7319/keys" {
		t.Errorf("good: %+v, %v", r, err)
	}
	for name, in := range map[string]string{
		"not json":   "title",
		"no title":   `{"body":"b"}`,
		"file url":   `{"title":"t","url":"file:///etc/passwd"}`,
		"js url":     `{"title":"t","url":"javascript:alert(1)"}`,
		"no host":    `{"title":"t","url":"http:///x"}`,
		"other site": `{"title":"t","url":"https://example.com"}`,
		"too big":    `{"title":"` + strings.Repeat("x", maxRequest) + `"}`,
		"empty body": "",
	} {
		if _, err := ReadRequest(strings.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var stderr bytes.Buffer
	if code := Main([]string{Arg, "post"}, strings.NewReader(`{"title":"t","url":"https://example.com"}`), &stderr); code != ExitUsage || !strings.Contains(stderr.String(), "not the dashboard") {
		t.Errorf("Main post with another site: %d, %q", code, stderr.String())
	}
	stderr.Reset()
	if code := Main([]string{Arg, "post"}, strings.NewReader("{}"), &stderr); code != ExitUsage || !strings.Contains(stderr.String(), "no title") {
		t.Errorf("Main post with a bad request: %d, %q", code, stderr.String())
	}
}

func TestDashboardURL(t *testing.T) {
	for _, u := range []string{
		"http://127.0.0.1:7319/", "http://127.0.0.1:7419/aws/databases", "http://localhost:7319/ssh/hosts",
		"http://[::1]:7319/keys", "https://ferrybox.localhost/ssh/hosts", "https://ferrybox-dev.localhost", "https://a.b.localhost:8443/keys",
	} {
		if !DashboardURL(u) {
			t.Errorf("DashboardURL(%q) = false", u)
		}
		if !opensOnClick(u) {
			t.Errorf("a click does not open %q", u)
		}
	}
	for _, u := range []string{
		"https://example.com", "https://127.0.0.1:7319/", "http://evil.localhost.example", "http://evil.localhost.example:7319/",
		"javascript:alert(1)", "file:///etc/passwd", "http://127.0.0.1.evil.com", "http://127.0.0.1.evil.com:7319/",
		"http://127.0.0.1/", "http://localhost/", "http://[::1]/", "http://127.0.0.1:0/", "http://127.0.0.1:99999/",
		"http://127.0.0.1:7319@evil.com/", "http://user@127.0.0.1:7319/", "http://ferrybox.localhost:7319/",
		"https://localhost/", "https://.localhost/", "https://a..localhost/", "https://ferrybox.localhost.evil.com/", "https://evil.com/.localhost",
		"https://evil.com#.localhost", "https://me@ferrybox.localhost/", "https://ferrybox.localhost@evil.com/", "https://ferrybox.localhost:0/",
		"https://ferrybox.localhost:99999/", "https://evil.com%2f.localhost/", "https://-a.localhost/", "https://a.localhost\n/", "ftp://ferrybox.localhost/",
		"http://0.0.0.0:7319/", "http://127.0.0.2:7319/", "http://LOCALHOST:7319/", "//127.0.0.1:7319/", "/ssh/hosts", "",
	} {
		if DashboardURL(u) {
			t.Errorf("DashboardURL(%q) = true", u)
		}
		if opensOnClick(u) {
			t.Errorf("a click opens %q", u)
		}
	}
}
