package sshm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// dashboardEnv serves the askpass routes as the daemon does: the socket
// handler and the HTTP one (behind ForHTTP; the dashboard session is
// internal/web's and tested there).
type dashboardEnv struct {
	*askpassEnv
	http, sock http.Handler
}

func startDashboard(t *testing.T) *dashboardEnv {
	e := startAskpass(t, time.Hour)
	return &dashboardEnv{
		askpassEnv: e,
		http:       api.ForHTTP(api.NewHTTPHandler(statusBackend{}, e.a.Routes()...), nil),
		sock:       api.NewHandler(statusBackend{}, e.a.Routes()...),
	}
}

// do sends a request the way the dashboard's page does (same origin),
// unless headers say otherwise; a "" header value deletes it.
func (d *dashboardEnv) do(h http.Handler, method, path, body string, headers map[string]string) (int, string) {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, "http://localhost:7319"+path, rd)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func (d *dashboardEnv) ask(t *testing.T, host, prompt string) AskResponse {
	t.Helper()
	pid, _ := d.register(host, "key install k")
	res, err := d.a.Ask(pid, true, AskRequest{Prompt: prompt})
	if err != nil || res.State != StatePending {
		t.Fatalf("Ask: %+v %v", res, err)
	}
	return res
}

func (d *dashboardEnv) listHTTP(t *testing.T) []PromptView {
	t.Helper()
	code, body := d.do(d.http, "GET", "/v1/prompts", "", nil)
	if code != 200 {
		t.Fatalf("GET /v1/prompts over HTTP: %d %s", code, body)
	}
	var resp PromptsResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Prompts
}

func TestDashboardAnswersAPassword(t *testing.T) {
	d := startDashboard(t)
	q := d.ask(t, "web", "me@web.example.net's password: ")

	ps := d.listHTTP(t)
	if len(ps) != 1 || ps[0].ID != q.ID || ps[0].Kind != KindPassword {
		t.Fatalf("listed %+v", ps)
	}
	// Held for an hour, but the dashboard's window is 2 minutes.
	if !ps[0].Expires.Equal(ps[0].Created.Add(DashboardWindow)) {
		t.Errorf("expires %v, created %v", ps[0].Expires, ps[0].Created)
	}

	got := make(chan AskResponse)
	go func() {
		res, _ := d.a.Wait(context.Background(), q.ID, q.Token, time.Minute)
		got <- res
	}()
	const pw = "hunter2-dashboard"
	code, body := d.do(d.http, "POST", "/v1/prompts/"+q.ID+"/answer", `{"answer":"`+pw+`"}`, nil)
	if code != 200 || strings.Contains(body, pw) {
		t.Fatalf("answer: %d %s", code, body)
	}
	if res := <-got; res.State != StateAnswered || res.Answer != pw {
		t.Errorf("ssh got %+v", res)
	}
	if hosts, _ := PasswordHosts(d.st); len(hosts) != 0 {
		t.Errorf("the dashboard saved a password: %v", hosts)
	}
	for _, n := range d.n.all() {
		if strings.Contains(n, pw) {
			t.Errorf("password in a notification: %q", n)
		}
	}
	if len(d.listHTTP(t)) != 0 {
		t.Error("answered prompt still listed")
	}
	// One use: a second answer, from the dashboard or the CLI, finds no
	// prompt.
	if code, body := d.do(d.http, "POST", "/v1/prompts/"+q.ID+"/answer", `{"answer":"again"}`, nil); code != 404 {
		t.Errorf("second answer over HTTP: %d %s", code, body)
	}
	if code, body := d.do(d.sock, "POST", "/v1/prompts/"+q.ID+"/answer", `{"answer":"again"}`, map[string]string{"Sec-Fetch-Site": ""}); code != 404 {
		t.Errorf("second answer on the socket: %d %s", code, body)
	}
}

// The CLI and the dashboard answering at once: exactly one answer reaches
// ssh, and the other is told the prompt is gone.
func TestDashboardAndCLIRace(t *testing.T) {
	for i := 0; i < 20; i++ {
		d := startDashboard(t)
		q := d.ask(t, "web", "me@web.example.net's password: ")
		got := make(chan AskResponse, 1)
		go func() {
			res, _ := d.a.Wait(context.Background(), q.ID, q.Token, time.Minute)
			got <- res
		}()
		codes := make(chan int, 2)
		go func() {
			code, _ := d.do(d.http, "POST", "/v1/prompts/"+q.ID+"/answer", `{"answer":"from-dashboard"}`, nil)
			codes <- code
		}()
		go func() {
			code, _ := d.do(d.sock, "POST", "/v1/prompts/"+q.ID+"/answer", `{"answer":"from-cli"}`, map[string]string{"Sec-Fetch-Site": ""})
			codes <- code
		}()
		a, b := <-codes, <-codes
		if !(a == 200 && b == 404 || a == 404 && b == 200) {
			t.Fatalf("answers: %d and %d, want one 200 and one 404", a, b)
		}
		if res := <-got; res.State != StateAnswered || (res.Answer != "from-dashboard" && res.Answer != "from-cli") {
			t.Fatalf("ssh got %+v", res)
		}
	}
}

func TestDashboardPromptRules(t *testing.T) {
	d := startDashboard(t)
	pw := d.ask(t, "web", "me@web.example.net's password: ")
	hk := d.ask(t, "db", "Are you sure you want to continue connecting (yes/no/[fingerprint])? ")
	pp := d.ask(t, "app", "Enter passphrase for key '/x/id': ")
	answer := `{"answer":"s3cret-not-echoed"}`

	cases := []struct {
		name    string
		id      string
		body    string
		headers map[string]string
		code    int
	}{
		{"no origin headers", pw.ID, answer, map[string]string{"Sec-Fetch-Site": ""}, 403},
		{"cross-site", pw.ID, answer, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"same-site, other origin", pw.ID, answer, map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		{"other Origin", pw.ID, answer, map[string]string{"Sec-Fetch-Site": "", "Origin": "http://evil.localhost:7319"}, 403},
		{"save", pw.ID, `{"answer":"s3cret-not-echoed","save":true}`, nil, 400},
		{"host key", hk.ID, `{"answer":"yes"}`, nil, 403},
		{"passphrase", pp.ID, answer, nil, 403},
		{"unknown id", "nope", answer, nil, 404},
		{"unknown field", pw.ID, `{"answer":"s3cret-not-echoed","x":1}`, nil, 400},
		{"Sec-Fetch-Site none", pw.ID, answer, map[string]string{"Sec-Fetch-Site": "none"}, 403},
		{"Origin null", pw.ID, answer, map[string]string{"Sec-Fetch-Site": "", "Origin": "null"}, 403},
		{"bad JSON", pw.ID, `{"answer":"s3cret-not-echoed"s}`, nil, 400},
		{"bad escape", pw.ID, `{"answer":"s3cret\s"}`, nil, 400},
		{"over 64 KiB", pw.ID, `{"answer":"s3cret` + strings.Repeat("s", 64<<10) + `"}`, nil, 400},
	}
	for _, c := range cases {
		code, body := d.do(d.http, "POST", "/v1/prompts/"+c.id+"/answer", c.body, c.headers)
		if code != c.code {
			t.Errorf("%s: %d %s, want %d", c.name, code, body, c.code)
		}
		// The decoder's own errors quote a character of the body.
		if strings.Contains(body, "s3cret") || strings.Contains(body, "'s'") || strings.Contains(body, "invalid character") {
			t.Errorf("%s: the answer is echoed: %s", c.name, body)
		}
	}
	// None of that answered anything.
	if n := len(d.a.Prompts()); n != 3 {
		t.Fatalf("%d prompts pending, want 3", n)
	}
	if hosts, _ := PasswordHosts(d.st); len(hosts) != 0 {
		t.Errorf("saved: %v", hosts)
	}

	// An Origin naming the dashboard's own host passes without
	// Sec-Fetch-Site (an older browser).
	code, body := d.do(d.http, "POST", "/v1/prompts/"+pw.ID+"/answer", answer,
		map[string]string{"Sec-Fetch-Site": "", "Origin": "http://localhost:7319"})
	if code != 200 {
		t.Errorf("same Origin: %d %s", code, body)
	}

	// Dismiss: same origin needed; any kind is fine.
	if code, _ := d.do(d.http, "POST", "/v1/prompts/"+hk.ID+"/dismiss", "", map[string]string{"Sec-Fetch-Site": "cross-site"}); code != 403 {
		t.Errorf("cross-site dismiss: %d", code)
	}
	if code, body := d.do(d.http, "POST", "/v1/prompts/"+hk.ID+"/dismiss", "", nil); code != 200 {
		t.Errorf("dismiss: %d %s", code, body)
	}

	// The socket keeps its rules: a host key and a saved password are
	// answered there, with no origin headers.
	sockHeaders := map[string]string{"Sec-Fetch-Site": ""}
	if code, body := d.do(d.sock, "POST", "/v1/prompts/"+pp.ID+"/answer", `{"answer":"pp"}`, sockHeaders); code != 200 {
		t.Errorf("socket passphrase: %d %s", code, body)
	}
}

func TestDashboardWindow(t *testing.T) {
	d := startDashboard(t)
	old := d.ask(t, "web", "me@web.example.net's password: ")
	d.advance(DashboardWindow - time.Second)
	fresh := d.ask(t, "db", "me@db.example.net's password: ")
	if ps := d.listHTTP(t); len(ps) != 2 {
		t.Fatalf("listed %d, want 2", len(ps))
	}
	d.advance(time.Second)

	// Past 2 minutes: gone from the dashboard, still held for the CLI.
	ps := d.listHTTP(t)
	if len(ps) != 1 || ps[0].ID != fresh.ID {
		t.Fatalf("listed %+v, want only %s", ps, fresh.ID)
	}
	if code, body := d.do(d.http, "POST", "/v1/prompts/"+old.ID+"/answer", `{"answer":"x"}`, nil); code != 410 {
		t.Errorf("old answer: %d %s", code, body)
	}
	if code, body := d.do(d.http, "POST", "/v1/prompts/"+old.ID+"/dismiss", "", nil); code != 410 {
		t.Errorf("old dismiss: %d %s", code, body)
	}
	if n := len(d.a.Prompts()); n != 2 {
		t.Fatalf("%d held, want 2", n)
	}
	var resp PromptsResponse
	code, body := d.do(d.sock, "GET", "/v1/prompts", "", map[string]string{"Sec-Fetch-Site": ""})
	if json.Unmarshal([]byte(body), &resp); code != 200 || len(resp.Prompts) != 2 {
		t.Errorf("socket list: %d %s", code, body)
	}
	if code, body := d.do(d.sock, "POST", "/v1/prompts/"+old.ID+"/answer", `{"answer":"x"}`, map[string]string{"Sec-Fetch-Site": ""}); code != 200 {
		t.Errorf("socket answer of an old prompt: %d %s", code, body)
	}
}

// No log line the askpass service writes holds a dashboard answer.
func TestDashboardAnswerNotLogged(t *testing.T) {
	d := startDashboard(t)
	var logs bytes.Buffer
	d.a.mu.Lock()
	d.a.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d.a.mu.Unlock()
	q := d.ask(t, "web", "me@web.example.net's password: ")
	const pw = "never-in-a-log-9f2"
	if code, body := d.do(d.http, "POST", "/v1/prompts/"+q.ID+"/answer", `{"answer":"`+pw+`"}`, nil); code != 200 {
		t.Fatalf("answer: %d %s", code, body)
	}
	if strings.Contains(logs.String(), pw) {
		t.Errorf("logged: %s", logs.String())
	}
}
